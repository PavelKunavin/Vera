# Vera — Login DB Lookup Cancellation Investigation

**Date:** 2026-12-13
**Task:** Determine why the backend logs `login failed: find account by email: context canceled` on the Android login, even though `curl` login/register succeed in ~0.3 s, and deliver a findings report. Investigation only — **no code changes**.
**Scope:** read-only analysis of the login execution path (HTTP handler → identity service → store → `pgxpool` → PostgreSQL) plus live runtime probes against the running local backend and PostgreSQL.
**Related report:** `AI/reports/VERA_ANDROID_AUTH_NETWORK_INVESTIGATION.md` (the Android transport-side investigation). This report picks up where that one ends: the request **does** reach Go and the failure happens while the handler waits on the database layer.

---

## 1. Summary of the finding

The DB query at the centre of the error is **not** the problem: it is index-backed and executes in ~0.1 ms, with no lock waits. The error is a **client-initiated context cancellation**: the Android client (OkHttp read timeout 15 s) gave up and closed the connection while the handler was still blocked, and Go's `net/http` then cancelled the request context, which `pgx` surfaced to `findAccountByEmail` as `context canceled`.

The blocking happens **before** the query executes — i.e. during **`pgxpool` connection acquisition** (`s.pool.QueryRow(...)` must first take a pooled connection). The evidence for this is:

1. **The error type is `context canceled` (`context.Canceled`), not `context deadline exceeded`.** `context.Canceled` is produced only when a **parent context is cancelled** (the client disconnected); a server-side timeout would produce `context deadline exceeded`. This was confirmed with a direct `pgxpool` probe (§6.1).
2. **`handleLogin` passes `req.Context()` straight to the service and the store, with no per-request timeout** (`auth.go:98`, `service.go:93`, `store.go:96`). Nothing server-side imposes a deadline; the cancel must come from the client connection.
3. **`http.Server.ReadTimeout` does not cancel an in-flight handler.** A login that was blocked on a saturated pool kept running for the full 30 s client budget and only ended when the client gave up (§6.4). So the cancellation is the client's, not the server's read timeout.
4. **The exact error message was reproduced** by saturating the pool and aborting the client: with `MaxConns=1` (the outbox `LISTEN` listener holds the only slot), a login that the client aborted at 8 s produced verbatim `login failed  error="find account by email: context canceled"` (§6.3).

**Likely trigger (capacity/config, not a code defect).** The running dev server has `VERA_DB_MAX_CONNS=4` (well below the default 10). One pooled connection is permanently consumed by the outbox `LISTEN` listener (`outbox.go:198-208`, wired at `main.go:165`), leaving **three** slots for all HTTP queries. When the app issues a small burst of concurrent requests (e.g. the startup session check `/me` plus the login), a login can sit in the pool's acquire queue long enough for the 15 s client timeout to fire — and because the first DB call in `Login` is `findAccountByEmail`, that is precisely where the cancellation is reported.

The query, its index, and the connection/transaction lifecycle in the identity path are all correct; **no connection or transaction leak** was found. This is a *waiting* problem (a scarce resource), not a *wrong-answer* or *slow-query* problem.

---

## 2. Exact execution path (with source locations)

```
Android  POST /auth/login  (OkHttp read timeout 15 s, call timeout 30 s)
  └─ net/http ServeMux
       └─ [withAuthAccessLog wrapper]  httpserver.go:52
            └─ Router.handleLogin        identity/httpapi/auth.go:90-110
                 ├─ decodeJSON            (body {email,password})
                 └─ service.Login(req.Context(), email, password)   auth.go:98
                      └─ store.findAccountByEmail(ctx, normalized)   service.go:93
                           └─ pool.QueryRow(ctx, q, email).Scan(...) store.go:96   <-- FIRST DB call
                                └─ pgxpool.Pool.Acquire(ctx)  ---> blocks here until a slot frees
                                     └─ PostgreSQL  SELECT ... WHERE lower(email) = $1   (index scan, ~0.1 ms)
                      └─ (only after the lookup) verifyPasswordGuarded → acquireHashSlot  service.go:104
                      └─ issueSession → createSession                                       service.go:153
```

`Login` performs the DB lookup **before** any password hashing: `findAccountByEmail` is the very first DB interaction (`service.go:90-113`). Therefore the reported error string, which is wrapped at `store.go:102` (`"find account by email: %w"`), can only originate from that first call — it is not the hash path (which has its own distinct wrapper, `"wait for hashing slot: %w"`, `service.go:216`), and not from the session insert.

Key source references:

| Element | Location |
|---|---|
| Login handler; error log | `backend/internal/identity/httpapi/auth.go:90-110` (log at `:104`) |
| `Service.Login`; first DB call | `backend/internal/identity/service.go:90-113` (`:93`) |
| `findAccountByEmail`; query; error wrap | `backend/internal/identity/store.go:86-105` (`:96`, `:102`) |
| `SELECT … WHERE lower(email) = $1` | `backend/internal/identity/store.go:87-90` |
| Pool construction; limits/lifetimes | `backend/internal/platform/database/database.go:33-67` (`:43-45`, `:50-51`) |
| Config defaults | `backend/internal/platform/config/config.go:145-146,157-159,164` |
| HTTP server timeouts | `backend/internal/platform/httpserver/httpserver.go:55-63` (`:58-60`) |
| Outbox `LISTEN` listener (held slot) | `backend/internal/platform/outbox/outbox.go:198-208`; wired `cmd/vera-server/main.go:165-171` |
| Hash-slot semaphore | `backend/internal/identity/service.go:211-218` (`acquireHashSlot`) |
| Unique index used by the query | `backend/migrations/000002_identity.up.sql:20` — `accounts_email_lower_key ON accounts (lower(email))` |

---

## 3. Why each candidate cause is excluded

| Candidate | Verdict | Evidence |
|---|---|---|
| Wrong / slow SQL | **Excluded** | `EXPLAIN (ANALYZE, BUFFERS)` shows `Index Scan using accounts_email_lower_key … Execution Time: 0.118 ms`, 1 shared buffer hit (§6.2). Index exists (`000002_identity.up.sql:20`). |
| Lock contention | **Excluded** | No un-granted locks in `pg_stat_activity` at any sample; `wait_event_type` for the app's backends was `Client/ClientRead` (idle), never `Lock`. |
| Leaked / unreturned connections | **Excluded** | Every `Begin` in the identity path has a deferred `Rollback` (`store.go:45`, and elsewhere), and every `Acquire` is `Release`d (`outbox.go:204,222`). Live backend count to `vera_e2e` stayed at the pool's size and returned to idle after load. |
| Expensive query / table bloat / stats | **Excluded** | `accounts` = 8 kB table / 16 kB index, 3 live rows, 0 dead tuples; `sessions` = 80 kB, 17 rows. `pg_stat_statements` not installed; not needed given the plan. |
| PostgreSQL server misconfiguration | **Excluded** | `statement_timeout=0`, `idle_in_transaction_session_timeout=0`, `lock_timeout=0` (all default); `max_connections=100`. No server-side timeout could cancel the query. |
| Server-side HTTP deadline | **Excluded** | No `context.WithTimeout` anywhere between `handleLogin` and the DB. `ReadTimeout`/`WriteTimeout` are set but, proven by §6.4, `ReadTimeout` does **not** cancel an in-flight handler. |
| **`pgxpool` connection-acquisition wait** | **Leading cause** | `pool.QueryRow` must acquire a slot first; when none is free the caller blocks in `Acquire`, and a client disconnect cancels it as `context canceled` — reproduced exactly in §6.1/§6.3. |
| Argon2 hash-slot wait | **Not this error** | Real in bursts (proven, §6.5) but yields a *different* message (`wait for hashing slot: …`) and happens *after* the first DB call, so it cannot produce `find account by email:` on a normal login. |

---

## 4. Runtime state observed (live, read-only)

- Running server: `go run ./cmd/vera-server` (child binary in the Go build cache), `VERA_ENV=development`, `VERA_HTTP_ADDR=127.0.0.1:8080`, `VERA_DB_MAX_CONNS=4`, `VERA_DB_MIN_CONNS=1`. This `MaxConns=4` is an explicit override; the config default is **10** (`config.go:157`).
- `GET /health/ready` → 200 in ~0.09 s.
- `POST /auth/register` (new email) → **201 in 0.24–0.39 s**.
- `POST /auth/login` (correct password) → **200 in 0.24 s**; under 40-way concurrency, all 200, worst ≈ 3.8 s (no cancellations) — the pool is *not* saturated at idle.
- `pg_stat_activity` (datname `vera_e2e`): the outbox listener backend is permanently `idle` in `LISTEN vera_outbox`; other backends are `idle` in `ClientRead`. `max_connections=100`.
- PostgreSQL 18.7 (aarch64, Termux), single-user dev cluster.

So the DB layer is healthy and fast in isolation; the cancellation must occur in a **transient** window where the pool is briefly exhausted.

---

## 5. Root-cause statement

**Proven:** the error is a Go `context.Canceled` propagated from a **client disconnect** while `findAccountByEmail` was blocked **waiting for a `pgxpool` connection**, i.e. *before* the (fast, indexed) query could run. The query, index, transaction handling and connection lifecycle in the login path are correct.

**Most likely trigger (configuration/capacity):** `VERA_DB_MAX_CONNS=4` on the running server, minus one slot held for the process lifetime by the outbox `LISTEN` listener, leaves three slots. Around app startup the client typically issues more than one request (the stored-token check `GET /me` plus the login itself), and a login can be queued long enough for the 15 s OkHttp read timeout to abort the connection. `findAccountByEmail`, being the first DB call, is where that cancel surfaces.

**Residual uncertainty:** the live idle DB showed no sustained saturation, so the exact burst that exhausted the pool on the device was not captured in this session. The mechanism is proven; the specific contention window is inferred and can be pinned down with the diagnostics in §7.

---

## 6. Experiments performed (all live, all cleaned up)

### 6.1 `pgx` cancellation semantics (decisive)
A minimal `pgxpool` probe (same version, `jackc/pgx/v5 v5.13.0`) against the same database showed:

```
pre-canceled ctx        -> err=context canceled        type=*errors.errorString
healthy                 -> err=<nil>
canceled-while-exhausted-> err=context canceled        type=*errors.errorString  waited=301ms
blocked by deadline     -> err=context deadline exceeded type=context.deadlineExceededError
stat: max=4 emptyAcquireCount=3 canceledAcquireCount=2
```

Conclusion: **`context canceled` ⇔ parent (request) context cancelled by the client**; a timeout would read `context deadline exceeded`. This directly identifies the cancellation source.

### 6.2 The login query itself
```sql
EXPLAIN (ANALYZE, BUFFERS)
SELECT id, email, password_hash, created_at, updated_at
FROM accounts WHERE lower(email) = 'someone@example.com';
-- Index Scan using accounts_email_lower_key  Execution Time: 0.118 ms  Buffers: shared hit=1
```
Fast, indexed, uncached-table is irrelevant at this size.

### 6.3 Exact reproduction of the reported message
Built an unmodified server from the current tree with `VERA_DB_MAX_CONNS=1` (so the outbox listener holds the single slot) and fired a login whose client aborted at 8 s:

```
login(via 8098) http=000 time=8.001858s curl_exit=28
... level=ERROR msg="login failed" error="find account by email: context canceled"
```

This is the reported message, verbatim, reproduced by pool-acquisition wait + client cancel.

### 6.4 Cancellation source is the client, not `ReadTimeout`
With `MaxConns=1` and a **30 s** client budget, the request survived to 30 s and then failed only when the client gave up:

```
auth request received  ... 08:09:50.656Z
login failed  error="find account by email: context canceled"  ... 08:10:20.656Z
auth request completed ... duration_ms=29999
```
`http.Server.ReadTimeout` (10 s default) did **not** cancel the handler. The cancel is the client closing the connection.

### 6.5 Burst behaviour (separates the two waits)
250 concurrent logins against the diagnostic server (`MaxConns=4`, `MaxConcurrentHashes=2`) produced `p50 ≈ 13 s`, `p99 ≈ 25 s`, and the dominating error was **`wait for hashing slot: context canceled`** — a *different* wait (the 2-slot Argon2 semaphore). This confirms the two distinct bottleneck messages and shows that the reported `find account by email` message localises the wait to the **pool acquire**, not the hash semaphore.

### 6.6 Lifecycle audit
No leaked transactions or connections found: each `Begin` has a deferred `Rollback` (e.g. `store.go:45`, `playback_store.go:91-95`, `licensing/store.go:365`, `cinemaroom/store.go:178`); each `Acquire` is matched by `Release` (`outbox.go:204,222`). The identity path allocates no long-lived connection.

---

## 7. Runtime diagnostics needed to confirm the trigger

These are read-only observations and (optionally) minimal instrumentation; none change behaviour:

1. **`pgxpool.Stat()` at the moment of failure.** Log, on a failed login, the pool snapshot — `AcquiredConns`, `TotalConns`, `MaxConns`, `EmptyAcquireCount`, `CanceledAcquireCount`, `EmptyAcquireWaitTime`. A rising `CanceledAcquireCount` / non-zero `EmptyAcquireCount` at failure confirms acquire-queue waiting. (The §6.1 probe uses exactly this API.)
2. **Server-side per-request timing** (the temporary `withAuthAccessLog` middleware already present in the working tree logs `received`/`completed` + `duration_ms` for `/auth/*`). A `completed` line with `duration_ms` ≈ the client timeout and `status=500` confirms the handler was blocked the whole time.
3. **`pg_stat_activity` sampling during the failure window** for `datname='vera_e2e'`: count backends by `state` and `wait_event_type`. Sustained `acquire`-side starvation appears as all pooled backends `active`/`idle in transaction` while new requests wait.
4. **Connection inventory at idle:** confirm the permanently-held listener slot (`LISTEN vera_outbox`) plus the effective free slots (`MaxConns − 1 − steady-state`). Compare `VERA_DB_MAX_CONNS` in the running process environment against the config default (10).
5. *(Optional, to distinguish the two waits under burst.)* Temporarily raise `VERA_IDENTITY_MAX_CONCURRENT_HASHES` and re-run a burst: if `find account by email: context canceled` disappears but hashing-slot cancellations persist, the pool was the binding constraint for the reported error.
6. **SQL-level:** `log_min_duration_statement` is `-1` (off) and `log_statement=none`; the PG log holds no cancellation entries for today, so PG itself never cancelled anything — consistent with a purely Go-side context cancel.

---

## 8. Minimal corrective action (proposed; NOT implemented)

No change is made by this investigation. If the user decides to act, the smallest, lowest-risk options are, in order:

1. **Configuration (no code change):** raise `VERA_DB_MAX_CONNS` on the dev server from the overridden 4 back toward the default 10 (and/or size it as `expected concurrency + 1 for the outbox listener`). This directly removes the acquire-queue wait that produces the error. This is the minimal fix consistent with the evidence.
2. **Diagnosability (small code change, optional):** add a short `context.WithTimeout` around the DB call in the login path so a starved pool yields a controlled, classified error (`deadline exceeded` → e.g. `503`) instead of an opaque `500` with `context canceled`, and log a `pool.Stat()` snapshot on failure. This does not fix capacity but makes future occurrences self-explaining.
3. **Pool tuning (optional):** set a positive `HealthCheckPeriod` and/or adjust `MaxConnLifetime`/`MaxConnIdleTime` in `database.go`; not indicated by the evidence (fresh connects measured 14–27 ms) and therefore not recommended as a fix.

Option 1 is the minimal corrective action implied by the evidence; option 2 is the minimal change that would make the condition diagnosable. **Neither is implemented here** — this is an investigation only.

---

## 9. What was and was not done

- **Done:** full source trace of the login DB path; live query plans; live `pg_stat_activity`, role/DB settings and index inspection; a `pgx` semantics probe; two reproductions (unsaturate `MaxConns=1` and a 250-way burst); lifecycle/leak audit; cleanup of every probe process and scratch file.
- **Not done:** no code, schema, contract, or configuration changes; no commits, pushes, resets, checkouts or cleans; no credentials or personal data logged (passwords only ever read from the process env and never printed; email/password in probes were throwaway test values).
- **Not run:** the backend test suite and any build (not needed and not requested for a read-only investigation); the diagnostic servers used for probing were built from the current working tree and removed afterwards. The user's running server (pid 24296) was left untouched.
