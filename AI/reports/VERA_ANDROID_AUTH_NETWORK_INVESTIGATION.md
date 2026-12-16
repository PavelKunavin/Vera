# Vera — Android Auth Network Failure Investigation

**Date:** 2026-12-13
**Task:** Investigate why the Android app shows "Cannot reach the server. Check your connection and try again." on both register and login, even though the backend is reachable from the same device.
**Status:** Investigation complete; the minimal diagnostic fix described in §9 has been implemented, builds and unit-tests pass. Commit/push not performed.

> **Update (implementation):** Sections 0–8 are the original read-only investigation. Section 9 records the diagnostic fix that was subsequently implemented: the `IOException` cause is now preserved through `AuthError.Network`, a safe classification is produced and reported in debug builds, and the cause is observable on the device without Logcat. No secrets are emitted.

---

## 0. Summary of the finding

All **application-layer** contracts are correct: BASE_URL, endpoint paths, HTTP methods, headers, JSON field names, DTO shapes and the error envelope match the Go backend **exactly**, and response parsing cannot be the cause.

The user-visible text **"Cannot reach the server…" is produced by exactly one path**, and it can only be reached from an `IOException` raised by OkHttp at the **transport layer** (connect / policy / socket / body-read). Therefore the problem is **not** an incorrect URL, a malformed request, or response parsing.

Two conclusions follow:

1. **Category (established): transport-level failure.** The most consistent explanation, given that the *browser* (a system app) reaches `127.0.0.1:8080` but `com.vera` does not, is a **per-app Android network-security-policy (cleartext) rejection** of the loopback request, or a genuinely failed TCP connection at request time (connection refused / timeout). The application code cannot distinguish these.
2. **Aggravating defect (established): the real cause is discarded.** The `IOException` (including its message and cause) is collapsed into the field-less `AuthError.Network`, and the codebase contains **no logging at all**, so the exact `IOException` reason is unobservable after the fact. This is the "exception incorrectly converted into a generic network error" the task points at. It is also **why the precise root cause cannot be confirmed from the source alone** without changing this behaviour.

A code change **is** required — at minimum to surface the actual `IOException` — before the functional cause can be confirmed.

---

## 1. Method and evidence base

Traced the complete request path from the Compose button to the Go handler:

```
AuthScreen(Button.onClick = onSubmit)
  └── AuthViewModel.submit()                         presentation/AuthViewModel.kt
        └── viewModelScope.launch { }                (Main; repository switches to IO)
              └── DefaultAuthRepository.login/register   data/DefaultAuthRepository.kt
                    └── HttpAuthRemoteDataSource.login/register   data/HttpAuthRemoteDataSource.kt
                          └── HttpClient.newRequest()/execute()    core/network/HttpClient.kt
                                └── OkHttp Call.execute()   (blocking, now on Dispatchers.IO)
```

Compared against the backend handlers and DTOs:

- `backend/internal/identity/httpapi/auth.go`, `httpapi.go`
- `backend/internal/platform/httpserver/httpserver.go`, `platform/config/config.go`
- `backend/internal/health/health.go`

Inspected the built artifact:

- `android/app/build/outputs/apk/debug/app-debug.apk` — the **only** APK present under `android/` (`find . -name '*.apk'`).
- `$PREFIX/bin/aapt2 dump badging` and `dump xmltree --file res/xml/network_security_config.xml` on that APK.
- Generated `app/build/generated/source/buildConfig/debug/com/vera/BuildConfig.java`.
- Merged manifest `app/build/intermediates/merged_manifests/debug/processDebugManifest/AndroidManifest.xml`.

Environment note (not part of the diagnosis): the backend/PostgreSQL were **not running in this shell** during the read-only pass (`curl http://127.0.0.1:8080/health/ready` → HTTP 000). This does not contradict the reported device-side facts and was not treated as evidence.

---

## 2. The eight requested checks

### 2.1 Runtime `BASE_URL` resolution and `BuildConfig` usage — CORRECT

- `android/app/build.gradle.kts:26` — debug `buildConfigField("String", "BASE_URL", "\"http://127.0.0.1:8080\"")`; release is the placeholder `https://api.vera.example` (`:31`).
- Generated `BuildConfig.java:13` → `public static final String BASE_URL = "http://127.0.0.1:8080";` (confirmed inside the APK's classes/dex and in the generated source).
- `app/VeraApplication.kt:25` — `HttpClient(baseUrl = BuildConfig.BASE_URL)`.
- `core/network/HttpClient.kt:26` — `baseUrl.trimEnd('/')`; `newRequest` builds `baseUrl + path`.
- Effective URL: `http://127.0.0.1:8080/auth/register` and `…/auth/login`. **Correct for a same-device loopback backend.**

### 2.2 OkHttp client configuration — CORRECT, standard

`core/network/HttpClient.kt:57-63`: connect 10s, read 15s, write 15s, call 30s, `retryOnConnectionFailure(false)`. No custom `Dns`, `Proxy`, `Interceptor`, `SocketFactory` or `HostnameVerifier` anywhere (grep across `android/**/*.kt` → no matches). Nothing here is mis-configured.

### 2.3 Manifest and debug network security config — PRESENT AND CORRECT IN THE DEBUG APK

- `AndroidManifest.xml:4` — `android.permission.INTERNET` (confirmed in merged manifest and APK badging).
- `AndroidManifest.xml:10` — `android:networkSecurityConfig="@xml/network_security_config"` (confirmed in merged manifest).
- Debug override `app/src/debug/res/xml/network_security_config.xml`: `base-config cleartextTrafficPermitted="false"` + `domain-config cleartextTrafficPermitted="true"` for `127.0.0.1` and `localhost`.
- **Verified inside the built APK**: `aapt2 dump xmltree --file res/xml/network_security_config.xml app-debug.apk` shows the loopback `domain-config cleartextTrafficPermitted=true` with `<domain>127.0.0.1</domain>` and `<domain>localhost</domain>`.
- The main (release) config only forbids cleartext (correct; not present in the debug APK).
- Merge does not add a conflicting `android:usesCleartextTraffic` attribute (grep of merged manifest → absent).

So *if the installed app is this debug APK*, cleartext to the loopback host is permitted by policy. See §5 for the caveat.

### 2.4 Actual registration and login endpoint paths — EXACT MATCH

| Android call (`HttpAuthRemoteDataSource.kt`) | Backend route (`identity/httpapi/httpapi.go:47-52`) |
|---|---|
| `POST /auth/register` (`:29`) | `mux.HandleFunc("POST /auth/register", …)` |
| `POST /auth/login` (`:35`) | `mux.HandleFunc("POST /auth/login", …)` |
| `GET /me` (`:40`) | `mux.HandleFunc("GET /me", …)` |
| `POST /auth/logout` (`:49`) | `mux.HandleFunc("POST /auth/logout", …)` |

No path, prefix or version mismatch. A wrong path would surface as HTTP 404 → `ApiException.Server` → "The server is temporarily unavailable…", **not** the observed network message.

### 2.5 Method, headers, serialization, JSON field names — EXACT MATCH

- Method: `"POST"` (`HttpAuthRemoteDataSource.kt:29,35`).
- `Content-Type`/body media type: `application/json; charset=utf-8` (`HttpClient.kt:50`), applied to every body via `toRequestBody`.
- `Authorization: Bearer <token>` for protected calls (`HttpClient.kt:41`).
- Request body fields: see DTO table in §3.

The backend `decodeJSON` uses `DisallowUnknownFields` (`httpapi.go:88`); the Android body sends exactly `email` and `password`, so no unknown-field rejection.

### 2.6 Response handling and error classification — CORRECT (and this is the key to the diagnosis)

`HttpAuthRemoteDataSource.execute()` (`:65-87`) maps results as:

| Condition | Exception | Repository → `AuthError` | User message |
|---|---|---|---|
| `IOException` from connect/read (incl. cleartext rejection `UnknownServiceException`, `Connection refused`, `SocketTimeoutException`) | `ApiException.Network` (`:70`) | `AuthError.Network` | **"Cannot reach the server…"** |
| `IOException` while reading the body | `ApiException.Network` (`HttpClient.kt:72`) | `AuthError.Network` | **"Cannot reach the server…"** |
| `IllegalStateException` | `ApiException.Server` (`:74`) | `AuthError.Server` | "The server is temporarily unavailable…" |
| non-2xx: 401 | `ApiException.Unauthorized` | `AuthError.Unauthorized` | "Incorrect email or password." |
| non-2xx: 400–499 | `ApiException.Validation` | `AuthError.Validation` | per-code message |
| non-2xx: 5xx/other | `ApiException.Server` | `AuthError.Server` | "The server is temporarily unavailable…" |
| `JsonSyntaxException` on success body | `ApiException.Server` (`:84`) | `AuthError.Server` | "The server is temporarily unavailable…" |

**Therefore the observed message is reachable *only* from an `IOException`.** Every application-layer fault (bad URL, 404, malformed request, 400 validation, malformed JSON) would render a *different* message. This single fact locates the failure at the transport layer.

### 2.7 Coroutine dispatching and cancellation — CORRECT

`DefaultAuthRepository` runs every operation in `withContext(ioDispatcher)` with `ioDispatcher = Dispatchers.IO` (`:30,39,60,83`), so OkHttp's blocking `execute()` no longer runs on the main thread. `CancellationException` is rethrown on each path (`:43,66,74,88`) and is not swallowed. This confirms the previous crash fix is intact and is **not** the cause of the current symptom.

### 2.8 Exceptions incorrectly converted into a generic network error — **DEFECT FOUND**

The generic network error is produced by **lossy** conversion, not by misclassification:

- `ApiException.Network` retains the cause: `ApiException.Network(io.message ?: "network error", io)` (`HttpAuthRemoteDataSource.kt:70`).
- But `DefaultAuthRepository.toAuthError()` maps it to **`AuthError.Network`**, a `data object` with **no fields** (`DefaultAuthRepository.kt:101`; `domain/AuthError.kt:16`). The `IOException` message and its cause/stack **are discarded here**.
- `AuthErrorMessages.kt:16-17` then prints a single fixed sentence.
- There is **no logging anywhere in `src/main`** (grep for `android.util.Log` / `Log.` / `Timber` / `println` / `printStackTrace` → no matches).

Consequence: an `IOException` such as `CLEARTEXT communication to 127.0.0.1 not permitted by network security policy` or `Connection refused` / `connect timed out` is reduced to the same opaque text, with no way to tell them apart after the fact. This is the "exception handling that hides the actual error."

---

## 3. Android DTOs vs backend DTOs

Android wire DTOs — `core/network/dto/AuthDtos.kt`; backend — `identity/httpapi/auth.go`.

**`POST /auth/register` and `POST /auth/login` request**

| Android `CredentialsDto` (`AuthDtos.kt:27`) | Backend `registerRequest`/`loginRequest` (`auth.go:23,29`) | Match |
|---|---|---|
| `@SerializedName("email") email: String` | `Email string \`json:"email"\`` | ✅ |
| `@SerializedName("password") password: String` | `Password string \`json:"password"\`` | ✅ |

**Auth session response**

| Android `AuthSessionDto` (`AuthDtos.kt:20`) | Backend `authResponse` (`auth.go:45`) | Match |
|---|---|---|
| `@SerializedName("account") account: AccountDto` | `Account accountResponse \`json:"account"\`` | ✅ |
| `@SerializedName("token") token: String` | `Token string \`json:"token"\`` | ✅ |
| `@SerializedName("expiresAt") expiresAt: String` | `ExpiresAt string \`json:"expiresAt"\`` | ✅ |

**Account**

| Android `AccountDto` (`AuthDtos.kt:12`) | Backend `accountResponse` (`auth.go:36`) | Match |
|---|---|---|
| `id` | `ID \`json:"id"\`` | ✅ |
| `email` | `Email \`json:"email"\`` | ✅ |
| `createdAt` | `CreatedAt \`json:"createdAt"\`` | ✅ |
| `updatedAt` | `UpdatedAt \`json:"updatedAt"\`` | ✅ |

**Error envelope**

| Android `ErrorEnvelopeDto`/`ErrorBodyDto` (`AuthDtos.kt:33,37`) | Backend `errorResponse`/`errorBody` (`httpapi.go:55,59`) | Match |
|---|---|---|
| `error.code` | `code` | ✅ |
| `error.message` | `message` | ✅ |

Every field name, nesting and casing matches. **No serialization or deserialization mismatch exists.** Additionally, the app tolerates the extra `expiresAt` field, and the backend accepts only `email`/`password` — both consistent.

---

## 4. What is definitively ruled out

| Candidate | Verdict | Evidence |
|---|---|---|
| Incorrect URL / endpoint | **Ruled out** | Host+path identical to backend routes; would yield 404→Server, not Network |
| Malformed request | **Ruled out** | Body `{email,password}` matches `DisallowUnknownFields` decode; a 400 would be Validation, a different message |
| Response parsing / DTO mismatch | **Ruled out** | All DTO field names match; a parse error yields `ApiException.Server`, a different message |
| Main-thread I/O (`NetworkOnMainThreadException`) | **Ruled out** | Fixed previously; repository uses `Dispatchers.IO`; and that exception would map to `AuthError.Server`, not `Network` |
| Cancellation mishandling | **Ruled out** | `CancellationException` rethrown on every path |
| Wrong `BASE_URL` | **Ruled out** | BuildConfig (debug) = `http://127.0.0.1:8080`, confirmed in APK |

---

## 5. Root-cause determination

### 5.1 Category — established

The failure is a **transport-level `IOException`**. The application contract is provably correct, and only an `IOException` produces the observed message.

### 5.2 The one differentiating factor

From the device: the **browser** (a system app) reaches `http://127.0.0.1:8080/health/ready` → 200. The **app** does not, and fails identically for register and login. At the transport layer, the only per-application difference between the system browser and `com.vera` is **Android's per-app Network Security Config / cleartext policy**. (Loopback traffic is also exempt from VPN routing, so a VPN would not explain a loopback-only failure.)

### 5.3 Leading hypothesis

**Android's cleartext policy is rejecting the app's request to the loopback host**, producing `java.net.UnknownServiceException` ("CLEARTEXT communication to 127.0.0.1 not permitted by network security policy"), which extends `IOException` and is therefore mapped to `AuthError.Network`.

The static evidence on disk shows the debug NSC *should* permit this (see §2.3), so this hypothesis implies one of:

- (a) the **installed** on-device APK is not the current debug APK (e.g. a stale install, or a build whose effective NSC differs), or
- (b) the device/OS does not match the numeric-IP `<domain>127.0.0.1</domain>` entry and falls back to `base-config cleartextTrafficPermitted="false"`.

Neither can be confirmed from the source; see §5.5.

### 5.4 Alternative (also consistent)

A genuine **TCP connection failure at request time** — `Connection refused` (backend process not running/bound when the button is tapped) or `SocketTimeoutException` (backend alive but slow to respond; note Argon2id uses 32 MiB, and the architecture doc warns Android may terminate Termux processes in the background). These are also `IOException` → `AuthError.Network`. The static source cannot distinguish this from §5.3.

### 5.5 Limit of certainty

The precise `IOException` subclass **cannot be established from the code**, because §2.8 shows the reason is thrown away (`ApiException.Network → AuthError.Network`) and nothing is logged. This is not a gap in the investigation; it is a property of the current error handling that the task asks about explicitly.

---

## 6. Smallest recommended fix

Do **not** implement yet. Recommended order:

1. **Diagnostic (minimal, required to identify the exact cause).** Stop discarding the transport reason:
   - Give `AuthError.Network` a payload (e.g. the original message) **or** log the `IOException` at the `ApiException.Network` catch site (`HttpAuthRemoteDataSource.kt:70`) and in `bodyText()` (`HttpClient.kt:72`).
   - This makes the real reason (cleartext-policy text vs. "Connection refused" vs. "connect timed out") visible and immediately identifies the category in §5.3/§5.4. It also fixes the broader defect of hiding errors without weakening secure token storage or empty-catch rules.
2. **Functional fix — only after the reason is known:**
   - If the cause is the cleartext policy: ensure the effective debug Network Security Config matches the loopback host on the target device (e.g. add a debug-only manifest `android:usesCleartextTraffic="true"`, or confirm/adjust the loopback `<domain>`), and reinstall the freshly built debug APK.
   - If the cause is a dead/slow backend: confirm the Termux backend is running and bound (`VERA_HTTP_ADDR=127.0.0.1:8080`) at the moment of the request; consider whether the 15s read timeout is sufficient for a cold Argon2id hash on the device.

---

## 7. Is a code change necessary?

- **Yes, a (small) code change is necessary** — at minimum the diagnostic change in step 1, because the current handling makes the actual `IOException` unobservable. This is also a genuine correctness/observability defect, independent of the network issue.
- **No change to the backend is required or indicated** — every backend contract matches the client.
- **No change to BASE_URL is required** — `http://127.0.0.1:8080` is correct for a same-device loopback backend.

---

## 8. Confirmatory checks for the next (fix) step

When a fix is authorized, these are the decisive checks (none performed now, since no files may change and logcat is not the first step):

1. Reproduce once with the diagnostic build from §6.1 and read the surfaced `IOException` message.
2. If it names cleartext: reinstall the current debug APK and re-test (isolates hypothesis §5.3(a)).
3. If it says "Connection refused": verify the Termux backend is running at tap time (isolates §5.4).

---

## Appendix A — Exact source locations

| Concern | File:line |
|---|---|
| BASE_URL (debug) | `android/app/build.gradle.kts:26`; generated `app/build/generated/…/BuildConfig.java:13` |
| Client construction | `app/VeraApplication.kt:25` |
| Base URL join | `core/network/HttpClient.kt:26,33-44` |
| Timeouts / no proxy | `core/network/HttpClient.kt:57-63` |
| `IOException`→Network (connect) | `feature/auth/data/HttpAuthRemoteDataSource.kt:70` |
| `IOException`→Network (body read) | `core/network/HttpClient.kt:68-73` |
| Lossy Network→AuthError (cause dropped) | `feature/auth/data/DefaultAuthRepository.kt:101`; `feature/auth/domain/AuthError.kt:16` |
| Generic message | `feature/auth/presentation/AuthErrorMessages.kt:16-17` |
| No logging in main | grep of `android/app/src/main` → 0 matches |
| Endpoints | `feature/auth/data/HttpAuthRemoteDataSource.kt:29,35,40,49` ↔ `backend/internal/identity/httpapi/httpapi.go:47-52` |
| DTOs | `core/network/dto/AuthDtos.kt` ↔ `backend/internal/identity/httpapi/auth.go:23-62` |
| Manifest / NSC | `android/app/src/main/AndroidManifest.xml:4,10`; `android/app/src/debug/res/xml/network_security_config.xml` |

No files were modified by this investigation; this report is the only artifact created.

---

# 9. Implementation: preserve and surface the network exception cause

**Implemented:** 2026-12-13. This section records the minimal diagnostic fix required by the follow-up task. Commit/push not performed.

## 9.1 Goal

Preserve the original `IOException` through the transport → domain boundary, make the actual exception type and a safe description observable in debug builds, keep `CancellationException` behaviour and the user-facing message unchanged, and never log secrets.

## 9.2 Changed files

New files (main):

- `android/app/src/main/java/com/vera/feature/auth/domain/NetworkDiagnostic.kt` — safe classifier + `NetworkFailureKind` enum.
- `android/app/src/main/java/com/vera/feature/auth/domain/NetworkDiagnostics.kt` — a `fun interface` sink port (default `NoOp`), so the data layer reports diagnostics without depending on `android.util.Log`.
- `android/app/src/main/java/com/vera/core/network/LogcatNetworkDiagnostics.kt` — debug-only sink that writes the type/kind/description (+ the exception's own stack trace) to Logcat; a no-op in release.

Modified files (main):

- `android/app/src/main/java/com/vera/feature/auth/domain/AuthError.kt` — `Network` changed from a `data object` to `data class Network(diagnostic, cause)`.
- `android/app/src/main/java/com/vera/feature/auth/data/DefaultAuthRepository.kt` — classifies and preserves the cause, reports it to the sink.
- `android/app/src/main/java/com/vera/feature/auth/presentation/AuthErrorMessages.kt` — updated the `when` to `is AuthError.Network`; added `toDebugDiagnostic()` (debug-only).
- `android/app/src/main/java/com/vera/feature/auth/presentation/AuthScreen.kt` and `SessionStatusScreens.kt` — render the debug diagnostic line under the friendly message (debug builds only).
- `android/app/src/main/java/com/vera/app/VeraApplication.kt` — wires `LogcatNetworkDiagnostics()` into the repository.

Tests:

- New `android/app/src/test/java/com/vera/feature/auth/domain/NetworkDiagnosticTest.kt` — 8 tests.
- `android/app/src/test/java/com/vera/feature/auth/data/DefaultAuthRepositoryTest.kt` — updated + 5 new tests.
- `android/app/src/test/java/com/vera/feature/auth/presentation/AuthViewModelTest.kt` — updated one assertion for the new `Network` type.

Not changed: BASE_URL, endpoint paths, DTOs, backend, network policy, token storage, the user-facing message text.

## 9.3 Implementation details

**Cause preserved (requirement 1).** `ApiException.Network` already carried the original exception (`HttpAuthRemoteDataSource.kt:70` passes `io`). The lossy step was in the repository; it now builds `AuthError.Network(diagnostic = NetworkDiagnostic.from(cause), cause = cause)` (previously `DefaultAuthRepository.kt:101` discarded both). `HttpClient.kt:72` (`bodyText()`) already wrapped its `IOException` in `ApiException.Network` too, so body-read failures are covered by the same path.

**Classification (requirement 4).** `NetworkDiagnostic.from(cause)` switches on the exception type:

| Exception | `NetworkFailureKind` |
|---|---|
| `UnknownServiceException` with "CLEARTEXT" in its message | `CleartextBlocked` |
| `ConnectException` | `ConnectionRefused` |
| `SocketTimeoutException` | `Timeout` |
| `UnknownHostException` | `DnsFailure` |
| any other / null | `Unknown` (carrying the simple class name, e.g. `IOException`) |

The diagnostic stores only the exception **simple class name** and a fixed generic sentence.

**Cancellation (requirement 2).** Unchanged: `CancellationException` is caught first and rethrown on every path (`DefaultAuthRepository.kt` restore/logout/runAuth). It is never routed through `toAuthError()`, so it cannot become a `Network` diagnostic. Verified by tests.

**Observable in debug (requirement 3).** Two channels:
1. Logcat via `LogcatNetworkDiagnostics` (tag `VeraAuthNetwork`), guarded by `BuildConfig.DEBUG`.
2. A visible line under the error in the UI via `AuthError.toDebugDiagnostic()`, which returns non-null only when `BuildConfig.DEBUG`. This matters here because ADB/Logcat is not reliably reachable in the Termux environment.

**No sensitive data (requirement 5).** The diagnostic never reads exception **messages** (which could embed a URL, token or body) except to test the *presence* of the literal "CLEARTEXT" for `UnknownServiceException`; the message itself is never stored or logged. It has no access to passwords, tokens, headers or bodies — those live in `CredentialsDto`/`Request`/`Response` and are never passed to the classifier. `LogcatNetworkDiagnostics` logs only `exceptionType`, `kind`, `detail`. A test (`diagnostic never contains the raw exception message`) asserts a secret placed in an exception message does not appear in the diagnostic.

**Message unchanged (requirement 6).** `toUserMessage()` still returns exactly "Cannot reach the server. Check your connection and try again." for a network error. `toDebugDiagnostic()` returns null outside debug builds, so the released UI is unchanged.

**No policy/endpoint changes (requirement 7).** BASE_URL, routes, DTOs, backend, NSC and manifest are untouched; verified in the rebuilt APK (§9.5).

## 9.4 Test results

Command (as required):

```bash
cd android
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

Result: **BUILD SUCCESSFUL**. Unit tests: **41, 0 failures, 0 errors** (was 28; +13):

- `com.vera.feature.auth.domain.NetworkDiagnosticTest` — **8** tests: cleartext → `CleartextBlocked`; connection refused → `ConnectionRefused`; timeout → `Timeout`; unknown host → `DnsFailure`; generic `IOException` and null → `Unknown`; non-cleartext `UnknownServiceException` is not reported as cleartext; a secret in the exception message does not leak into the diagnostic.
- `com.vera.feature.auth.data.DefaultAuthRepositoryTest` — **19** tests (was 14; +5): the same `IOException` instance is preserved (asserted with `assertSame`); the diagnostics sink receives the classified kind/type on a network failure and is **not** called on success; network mapping still yields `AuthError.Network`; cancellation on login and on restore is rethrown (not mapped) and the token is kept.
- `com.vera.feature.auth.presentation.AuthViewModelTest` — **14** tests (updated one): the retryable network state still renders `AuthError.Network`.

Mapping/cancellation/auth behaviour otherwise unchanged, as required.

## 9.5 Rebuilt APK — config unchanged

`android/app/build/outputs/apk/debug/app-debug.apk` regenerated. Confirmed:

- `BuildConfig.BASE_URL = "http://127.0.0.1:8080"` (debug) — unchanged.
- `res/xml/network_security_config.xml` still `cleartextTrafficPermitted=false` + loopback-only `true` for `127.0.0.1`/`localhost`.
- `INTERNET` permission, `com.vera`, minSdk 23 / targetSdk 35 — unchanged.

## 9.6 How to obtain the diagnostic error from the debug build

Either channel works:

1. **On screen (no ADB needed).** Reproduce the failure; under "Cannot reach the server…" a small line appears, e.g.:
   `debug: ConnectionRefused (ConnectException) — the server refused the connection (nothing appears to be listening on this host and port)`
   or
   `debug: CleartextBlocked (UnknownServiceException) — the request was blocked by the app's network security policy (cleartext HTTP is not permitted for this host)`
   This line only appears in debug builds.
2. **Logcat** (when reachable):
   ```bash
   adb logcat -s VeraAuthNetwork
   # or, without adb:  logcat -s VeraAuthNetwork
   ```
   Each failure logs one line: `auth transport failure: exception=<Type> kind=<Kind> detail=<generic text>` plus the exception's own stack trace.

Interpretation: `CleartextBlocked` → the NSC is blocking the loopback call (reinstall the current debug APK / adjust debug NSC); `ConnectionRefused` → the Termux backend is not listening at request time; `Timeout` → backend too slow (e.g. cold Argon2id) or network stall; `DnsFailure` → host resolution (not expected for `127.0.0.1`).

## 9.7 Secret-safety confirmation

- The only log site in `src/main` is `LogcatNetworkDiagnostics.log`, and it emits only `exceptionType`, `kind`, `detail` (+ the exception's own stack trace); it never emits a message, header or body.
- The classifier stores no exception message text (it only string-tests for "CLEARTEXT").
- `toDebugDiagnostic()` returns only `kind`, `exceptionType` and the fixed description.
- A unit test asserts a password/token embedded in an exception message does not appear in the diagnostic.
- Token storage (Keystore AES/GCM) and the logging-free handling of tokens/passwords elsewhere are unchanged.

## 9.8 Remaining action (not performed here)

Run the debug build on the device, reproduce once, and read the surfaced diagnostic to confirm which of the §5.3/§5.4 categories is the actual cause; only then decide whether any network-policy change is warranted. No such change is made by this task.

---

# 10. Backend access diagnostics for the auth endpoints

**Implemented:** 2026-12-13. This section records the temporary, read-only access logging added to the Go HTTP server to locate where the Android auth request is lost. Commit/push not performed.

## 10.1 Diagnosis now in scope

The Android client reports a `SocketTimeoutException` while a local `curl` to the same endpoint returns `201` in ~0.31 s. That rules out a slow handler and points at *whether the app's request reaches the Go server at all*. Access logging on the two auth endpoints distinguishes the three cases:

- **No log line** → the request never reaches the Go HTTP server (client/transport/network-policy path).
- **"received" but no "completed"** → the request reached the server but the handler did not finish.
- **"received" + "completed" with a fast status** → the server answered; the problem is on the client response-reading path.

## 10.2 Changed files

- **New** `backend/internal/platform/httpserver/authlog.go` — the access-logging middleware and its status recorder.
- **Modified** `backend/internal/platform/httpserver/httpserver.go` — `New` now wraps the top-level handler with `withAuthAccessLog(logger, mux)`.
- **New** `backend/internal/platform/httpserver/authlog_test.go` — 6 tests.

No other backend file changed. Authentication logic, database logic, Android code, endpoint contracts, request/response bodies, and network configuration are unchanged.

## 10.3 Implementation details

**Scope — only the two auth endpoints.** The middleware acts only on `POST /auth/register` and `POST /auth/login` (method *and* path must match). Every other request — `/me`, `/auth/logout`, `/health/*`, and the hijackable `GET /realtime` WebSocket route — is forwarded with no wrapper and no logging.

**What is logged.** For a matched request:

```
INFO auth request received   method=POST path=/auth/register
INFO auth request completed  method=POST path=/auth/register status=201 duration_ms=312
```

Only four fields are emitted: `method`, `path`, `status`, `duration_ms`. Duration is `time.Since(start).Milliseconds()` measured across the handler call.

**Final status is recorded correctly.** `statusRecorder` wraps the `http.ResponseWriter`, captures the code on the first `WriteHeader`, and reports `200` if the handler writes a body without calling `WriteHeader` (the implicit-200 case). Repeated `WriteHeader` calls are ignored after the first, matching net/http semantics.

**No interference with handling.** The middleware never reads or buffers the body, only records status and timing, and delegates every write to the original writer. `statusRecorder.Unwrap()` exposes the underlying writer so `http.ResponseController` (Flush/Hijack/deadlines) keeps working through the wrapper — important even though the WebSocket route is not wrapped.

**What is never logged.** The middleware receives no bodies, email, password, token, `Authorization` header or cookie, and passes none to the logger; it logs the URL **path** only (never the query string). A test asserts that a request carrying a password, a token in the body, an `Authorization` header and a `Cookie` leaves none of those values in the log output.

**Temporary.** The comment in `httpserver.go` marks this as temporary diagnostics for the current investigation; it is trivially removable (drop the wrapper and the `authlog.go`/`authlog_test.go` files).

## 10.4 Test results

Commands:

```bash
cd backend
gofmt -l .            # clean
go vet ./...          # clean
go build ./...        # OK
go test ./internal/platform/httpserver/ -v
go test ./...         # full suite
```

`internal/platform/httpserver` — **6 tests, all pass**:

- `TestAuthAccessLogRecordsReceiptAndCompletion` — receipt and completion logs present with `method`, `path`, `status=201`, `duration_ms`.
- `TestAuthAccessLogCoversLogin` — `/auth/login` logged with `status=401`.
- `TestAuthAccessLogDefaultsImplicit200ToStatus200` — a body write without `WriteHeader` is reported as `status=200`.
- `TestAuthAccessLogIgnoresNonAuthPaths` — no logs for `/me`, `/auth/logout`, `/health/ready`, `/realtime`, and wrong-method requests on the watched paths.
- `TestAuthAccessLogNeverLogsCredentials` — the log output contains none of: the email, the password, a body token, the `Authorization` value, the `Cookie` value, or the literal `password`.
- `TestAuthAccessLogPreservesResponseThroughRecorder` — status, `Content-Type` and body pass through unchanged.

Full backend suite: **all packages `ok`** (no regressions). Integration tests requiring PostgreSQL were not re-run as part of this change beyond the standard suite.

## 10.5 How to read the diagnostic

Run the backend and watch its log (the server logs to stdout via `slog`; in `VERA_ENV=development` it is human-readable text):

```bash
cd backend
export VERA_ENV=development
export VERA_HTTP_ADDR=127.0.0.1:8080
# ... DB env ...
go run ./cmd/vera-server
```

Then tap **Sign in / Sign up** in the app and watch for the two lines:

- **No line at all** → the request never reaches Go → the failure is on the Android/transport side (matches the client's `SocketTimeoutException`); a client-side transport cause (e.g. proxy/VPN interception of the app's loopback connection, or DNS/route) should be investigated next. Note the device browser succeeding does not guarantee the app's socket path is identical.
- **"received" and no "completed"** → the handler did not return → investigate the backend handler for this request (context/deadline, pool wait).
- **"received" + "completed" with a status and small `duration_ms`** → the server answered promptly → investigate the Android response-reading path.

## 10.6 Secret-safety confirmation (backend)

- The middleware logs only `method`, `path`, `status`, `duration_ms`. It never reads the body and never touches `Authorization` or `Cookie`.
- It logs `r.URL.Path` (not `r.URL.String()`), so any query string is excluded.
- `TestAuthAccessLogNeverLogsCredentials` asserts the absence of an email, password, body token, `Authorization` value and cookie value in the output.
- No change was made to how the handlers log: they still never log bodies or credentials.
