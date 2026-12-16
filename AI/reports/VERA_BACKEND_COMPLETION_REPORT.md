# Vera — Отчёт о завершении backend (Backend Completion)

**Дата:** 2026-12-11
**Задача:** Закрыть три вопроса перед Android-клиентом: (1) полноценная
idempotency-key идемпотентность команд Playback, (2) проверка длительности
контента при Seek (фильм vs эпизод), (3) подтверждение ранее запрошенных
исправлений Identity (атомарность регистрации, строгая проверка Argon2id).
**Статус:** реализовано и проверено; commit/push не выполнялся.

---

## 1. Итог по трём вопросам

| Вопрос | Состояние | Что сделано |
|---|---|---|
| Playback idempotency-key | **реализовано** | новая миграция + store/service + проброс ключа через HTTP |
| Seek и длительность контента | **подтверждено и уточнено** | поведение задокументировано; добавлены тесты границ фильм/эпизод/неизвестная длительность |
| Identity 3.1 атомарность регистрации | **уже было реализовано** | подтверждено кодом и тестом, изменений не потребовалось |
| Identity 3.2 строгая проверка Argon2id | **уже было реализовано** | подтверждено кодом и тестами, политика хеширования не менялась |

---

## 2. Playback idempotency-key

### 2.1 Проблема

Существующая идемпотентность команд playback была построена **только** на
`expectedRevision`. Этого недостаточно для безопасного повтора после потерянного
ответа: если между исходной командой и повтором другая команда продвинула
ревизию, повтор получает `409 playback_conflict`, а не первоначальный результат.
`expectedRevision` защищает от lost-update, но не даёт настоящей идемпотентности
«одна логическая команда — один результат».

### 2.2 Решение

Переиспользован существующий архитектурный образец модуля billing
(`payment_idempotency`: отдельная таблица, PK `(scope, key)`, хранение
`request_hash`, повтор при совпадении → `Replayed`, иначе конфликт) и chat
(`unique index` + возврат существующей строки). Параллельный механизм не
создавался.

**Ключевое отличие от billing.** Строка playback-состояния
(`viewing_playback_states`) мутируется на месте более поздними командами, поэтому
перечитывать её для повтора нельзя — это вернёт *текущее*, а не первоначальное
состояние. Поэтому идемпотентность хранит **полный результат** команды,
зафиксированный в момент её выполнения.

### 2.3 Изменения

**Миграция `000012_playback_idempotency.up.sql`** — новая таблица
`viewing_playback_idempotency`:

- PK `(session_id, scope, key)`; `session_id REFERENCES viewing_sessions ON DELETE CASCADE`;
- `key` — 1..200 символов (CHECK);
- `scope IN ('play','pause','seek')` (CHECK);
- `request_hash` — sha256 канонического JSON параметров команды;
- полный результат: `result_status`, `result_position_ms`, `result_updated_at`,
  `result_revision`, `result_controller_id`, `result_created_at`;
- ограничения на корректность сохранённого результата.

Таблица принадлежит модулю `viewing`; других владельцев у неё нет. Ключ
пространственно scoped к `(сеанс, вид команды)` — совпадение ключей в разных
сеансах или для разных команд не конфликтует.

**Новый файл `internal/viewing/playback_idempotency.go`:**

- `validatePlaybackIdempotencyKey` — `TrimSpace`, пусто → обычная команда,
  длина ≤ 200 (иначе `ErrInvalidInput`);
- `playbackCommandRequestHash` — стабильный sha256 канонического JSON
  (`SessionID`, `Scope`, `ExpectedRevision`, `PositionMS`);
- `resolvePlaybackIdempotencyTx` — проверка ключа внутри транзакции;
- `insertPlaybackIdempotency` — запись результата;
- `resolvePlaybackReplay` — разрешение проигранной конкурентной вставки;
- `finishPlaybackCommand` — запись результата (при непустом ключе) + commit в
  одной транзакции.

**`internal/viewing/playback.go`:**

- добавлен публичный `ErrIdempotencyConflict`;
- добавлен внутренний `errIdempotencyClash`;
- добавлен тип `PlaybackResult{State PlaybackState; Replayed bool}`.

**`internal/viewing/playback_store.go`:**

- `beginPlaybackCommand` теперь принимает `scope, key, requestHash` и возвращает
  `(tx, current, *PlaybackResult, error)`;
- порядок внутри лока: lock сеанса → lock playback-строки → проверка
  «активный участник И контроллер» → **резолв идемпотентности** → проверки
  активного статуса и дедлайна;
- при найденной записи возвращается сохранённый результат (`Replayed=true`) и
  транзакция коммитится **без** изменений состояния и **без** события;
- `play`/`pause`/`seek` возвращают `PlaybackResult`; результат + изменение
  состояния + запись в outbox — в одной транзакции.

**`internal/viewing/playback_service.go`:**

- `Play/Pause/Seek` получили параметр `idempotencyKey string` и возвращают
  `PlaybackResult`;
- валидация ключа и трансляция `errIdempotencyClash → ErrIdempotencyConflict`;
- проверка длительности перенесена внутрь `playbackCommand` (после проверки
  доступа к сеансу).

**HTTP (`internal/viewing/httpapi/`):**

- интерфейс `Viewing` и фейки обновлены под новые сигнатуры;
- `idempotencyKey(req)` читает заголовок `Idempotency-Key` (`TrimSpace`);
- `handlers.go`: добавлен маппинг `ErrIdempotencyConflict → 409 idempotency_conflict`.

### 2.4 Гарантии

- **Повтор того же ключа/параметров** возвращает первоначальный результат, даже
  если ревизия изменилась другой командой; повтор не пишет состояние и событие.
- **Тот же ключ, другие параметры** → `409 idempotency_conflict`.
- **Разные сеансы / виды команд** не конфликтуют по совпадению ключа.
- **Конкурентные повторы** безопасны: строки сеанса и playback-строки
  блокируются `FOR UPDATE`, вставка идемпотентности защищена PK; проигравший
  гонку откатывает транзакцию и перечитывает сохранённый результат победителя.
- **Атомарность**: результат команды, изменение состояния и событие outbox
  фиксируются вместе либо не фиксируются вовсе.
- **Зафиксированная команда воспроизводима даже после завершения сеанса** —
  резолв идемпотентности выполняется до проверки активного статуса.
- **Обычная проверка `expectedRevision` сохраняется** для команд без ключа и для
  новых (неповторных) команд.

### 2.5 Тесты

`internal/viewing/playback_integration_test.go` (интеграционные, PostgreSQL):

- `TestPlayIdempotentReplayAfterRevisionAdvanced` — повтор после изменения ревизии
  возвращает исходный результат; число событий не растёт;
- `TestPlayIdempotencyKeyConflict` — тот же ключ, другие параметры → конфликт;
- `TestSeekIdempotencyKeyBoundToPosition` — валидный повтор → replay; другой
  `positionMs` с тем же ключом → конфликт;
- `TestIdempotencyKeyScopedToSession` — один ключ в двух сеансах не конфликтует;
- `TestConcurrentIdempotentPlayOneResult` — 4 конкурентных повтора: ровно 1 fresh
  + 3 replay, ровно одно событие `playback.started`, ревизия = 1;
- `TestRejectedIdempotentCommandRecordsNothing` — отклонённая команда не пишет
  записи, ключ можно переиспользовать с верными параметрами;
- `TestIdempotentReplayAfterSessionEnded` — повтор после завершения сеанса;
- `TestIdempotencySurvivesRestart` — повтор через новый экземпляр сервиса (тот же
  pool, как после перезапуска);
- `TestRejectedPlaybackWritesNoEvent` — отклонённая команда не пишет событие.

`internal/viewing/httpapi/playback_httpapi_test.go`:

- `TestPlayPassesIdempotencyKey` — заголовок доходит до сервиса с `TrimSpace`;
- `TestPlayIdempotencyConflict` — маппинг в `409 idempotency_conflict`.

---

## 3. Seek и длительность контента

### 3.1 Что установлено

- У фильмов длительности **нет**: `catalog_contents` не имеет колонки
  длительности (подтверждено миграцией `000004_catalog.up.sql`).
- У эпизодов длительность опциональна: `catalog_episodes.duration_seconds`,
  nullable, `CHECK (> 0)`.
- `viewing.validatePosition` применяет верхнюю границу **только** для
  сеанса-эпизода (`session.EpisodeID != nil → catalog.GetEpisode`).

### 3.2 Уточнение

Поведение для фильмов было неявным. Уточнена и задокументирована функция
`validatePosition` (в `playback_service.go`):

- длительность берётся ровно для **того** типа, что выбрал сеанс:
  эпизод → длительность эпизода; фильм/весь сериал → длительности в модели нет;
  эпизод с `NULL` → длительность неизвестна;
- при неизвестной длительности верхняя граница **не применяется** — модуль не
  выдумывает длительность и не заимствует длительность другого типа (в
  частности, не берёт длительность эпизода для фильма, не берёт
  `MaxSessionDurationSeconds` из снимка лицензии, т.к. тот ограничивает
  wall-clock окно сеанса, а не медиапозицию);
- отрицательная позиция отклоняется ранее, в `Seek`;
- общий временной коридор сеанса отдельно ограничен `watch_deadline`, поэтому
  неограниченная медиапозиция не продлевает сеанс.

**Обоснование безопасного поведения.** Предпочтительнее иметь длительность *до*
создания сеанса; в текущей модели каталога её для фильмов нет, а добавление
длительности в каталог — отдельное продуктово-архитектурное решение, выходящее
за рамки задачи. Поэтому зафиксировано безопасное поведение «нет данных → нет
верхней границы», без искусственных значений и без подмены типа.

### 3.3 Тесты

`internal/viewing/playback_integration_test.go`:

- `TestSeekBeyondDurationRejected` — эпизод 3000 с: `3_000_001` мс отклоняется,
  `2_999_000` мс принимается;
- `TestSeekNoBoundWhenEpisodeDurationUnknown` — эпизод с `duration_seconds NULL`:
  большая позиция принимается (граница не выдумывается);
- `TestSeekMovieHasNoDurationBound` — фильм: большая позиция принимается (не
  заимствуется длительность эпизода);
- `TestSeekNegativeRejected` — отрицательная позиция → `ErrPlaybackPositionInvalid`;
- `TestSeekWhilePaused`, `TestSeekWhilePlayingKeepsPlaying` — позиционирование и
  повторный якорь.

Границы 0 и «точно на границе» покрыты как принимаемые внутри эпизодного теста.

---

## 4. Identity 3.1 — атомарность регистрации (подтверждено)

Уже реализовано до этой задачи; изменений не потребовалось.

- `internal/identity/store.go` `createAccountWithSession`: вставка аккаунта и
  первой сессии — в **одной** транзакции; `defer tx.Rollback`; commit только
  после обеих вставок; duplicate `accounts.email` → `ErrEmailTaken` (не
  маскируется под ошибку сессии); duplicate `sessions.token_hash` не маскируется
  под `ErrEmailTaken`.
- `internal/identity/service.go` `Register`: токен генерируется **до** транзакции,
  хранится только его хеш; при ошибке транзакция откатывается, «полуаккаунт» не
  остаётся.

Тесты (`store_integration_test.go`):

- `TestCreateAccountWithSessionRollsBackOnSessionFailure` — при сбое создания
  сессии аккаунт не остаётся; регистрация повторяема;
- `TestCreateAccountWithSessionDuplicateEmailIsErrEmailTaken`.

---

## 5. Identity 3.2 — строгая проверка Argon2id (подтверждено)

Уже реализовано до этой задачи; политика хеширования не менялась, старые
корректные хеши продолжают работать.

`internal/identity/password.go` `decodeHash` строго валидирует **до** вызова
`argon2.IDKey`:

- ровно 6 частей, ведущий `$`, префикс `argon2id`;
- версия: синтаксис `v=<dec>` и точное равенство `argon2.Version`;
- параметры `m=,t=,p=` в **точном** порядке, без лишних/пропущенных полей;
- границы: `min/maxArgonMemoryKiB` (8..262144), `min/maxArgonIterations` (1..10),
  `min/maxArgonParallelism` (1..16), `memory ≥ parallelism*argonMinMemoryPerLane`;
- salt/key: длина в диапазонах `min/maxArgonSaltLen` (8..64) и
  `min/maxArgonKeyLen` (16..64), декодирование `base64.RawStdEncoding`;
- любое отклонение → `errInvalidHashFormat`, derived key не вычисляется
  (неконтролируемый расход памяти/CPU не допускается).

`verifyPassword` использует `subtle.ConstantTimeCompare`.

Тесты (`password_test.go`):

- `TestDecodeHashRejectsUnsafeParameters`, `...InvalidVersion`,
  `...InvalidFieldLengths`, `TestDecodeHashAcceptsKnownGoodHash`;
- `TestVerifyPasswordAcceptsKnownGoodHash`, `...RejectsMalformedHash`,
  `...RejectsWrongPassword`.

Пробелов не выявлено; новых тестов не добавлялось (повреждённый hash,
неверная версия, отсутствующие/чрезмерные параметры, неверные длины salt/key,
некорректный Base64, лишние части — покрыты существующими табличными тестами).

---

## 6. Изменённые контракты

Публичный HTTP-контракт playback **расширен необязательным** заголовком
`Idempotency-Key` и новым кодом ошибки; существующее поведение без заголовка
не изменилось (обратная совместимость сохранена).

- `POST .../playback/play`, `POST .../playback/pause`,
  `POST .../playback/seek`: необязательный заголовок `Idempotency-Key`.
- Новый код ответа: `409 idempotency_conflict`.
- Go-контракт модуля: `Play/Pause/Seek` возвращают `PlaybackResult` и принимают
  `idempotencyKey`; интерфейс `httpapi.Viewing` обновлён соответствующим образом.

Новых REST-эндпоинтов не добавлялось; бизнес-модель оплаты/лицензирования не
затрагивалась.

---

## 7. Миграции

- Добавлена `000012_playback_idempotency.up.sql` (следующая после `000011`;
  последовательность совместима — runner применяет `.up.sql` по порядку).
- Счётчики миграций в интеграционных тестах обновлены `want 11 → want 12`:
  `internal/viewing`, `internal/billing`, `internal/chat`, `internal/licensing`
  (в licensing также обновлён поясняющий комментарий).
- `TestAllMigrationsApply` (viewing) проверяет 12 последовательных версий 1..12.

---

## 8. Результаты проверок

Все команды — в `backend/`, PostgreSQL запущен локально (Unix-сокет).

| Проверка | Результат |
|---|---|
| `gofmt -l .` | чисто (пусто) |
| `go vet ./...` | без замечаний |
| `go build ./...` | успешно |
| `CGO_ENABLED=0 go build ./cmd/vera-server` | успешно |
| `go test -count=1 ./...` (с `VERA_TEST_DATABASE_URL`) | **все пакеты `ok`** |

Пакеты, затронутые изменениями (полный прогон с PostgreSQL):

- `internal/viewing` — `ok` (~88 c), включая новые idempotency/bounds тесты;
- `internal/viewing/httpapi` — `ok`;
- `internal/identity` — `ok` (атомарность регистрации, Argon2id);
- `internal/billing`, `internal/chat`, `internal/licensing` — `ok`
  (обновлённые счётчики миграций).

Точечно подтверждены PASS'ы новых тестов (не skipped): idempotency, границы
Seek, миграции. `TestAllMigrationsApply` — PASS.

### Не запускалось

- `go test -race` — **не поддерживается** на android/arm64
  (`-race is not supported on android/arm64`). Прогон гонок не выполнялся;
  отсутствие race-прогонов не выдаётся за проверку гонок. Конкурентность
  проверена функциональными конкурентными тестами с PostgreSQL.

---

## 9. Ограничения и допущения

- Верхняя граница Seek для фильмов/сериалов отсутствует, поскольку длительности
  в каталоге нет. Чтобы её ввести, требуется добавить длительность в каталог —
  это отдельное решение вне рамок задачи. Поведение выбрано безопасным и
  задокументировано.
- `controller_id` по-прежнему инициализируется организатором (временное правило
  первой версии); это не менялось.
- Идемпотентность playback — отдельный механизм с чётким владением данными
  (таблица модуля `viewing`); Outbox и billing/chat-идемпотентность не
  дублировались и не обходятся.

## 10. Невыполненное

- Нет. Все три пункта закрыты; commit/push не выполнялся.
