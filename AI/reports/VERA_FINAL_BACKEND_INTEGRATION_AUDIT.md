# Финальный аудит интеграции и архитектуры бэкенда Vera

Статус: аудит (только чтение и анализ исходного кода).
Дата: 2026-12-11.
Область: `backend/` (Go 1.27.4, net/http, pgx/pgxpool, coder/websocket), миграции `backend/migrations/000001..000013`.

Документ описывает **фактическое** состояние уже реализованного бэкенда. Правки в код, миграции, README и отчёты не вносились. Тесты не перезапускались (полный набор, включая PostgreSQL-интеграцию, был зелёным в рамках предыдущей задачи; здесь он не дублировался без причины). Отсутствие `go test -race` на android/arm64 не трактуется как доказательство отсутствия гонок и не выдаётся за проверку.

Обозначения:
- **Подтверждённый дефект** — факт, установленный чтением кода.
- **Потенциальный риск** — следствие из кода, не проявившееся в текущем сценарии.
- **Продуктовое решение / будущее** — осознанное ограничение текущего этапа.

---

## 1. Краткий вердикт о состоянии бэкенда

Бэкенд Vera — это связный набор модулей с явными границами владения таблицами, без прямого межмодульного SQL, без циклов импортов и с бизнес-логикой в сервисных слоях, а не в HTTP-хендлерах. Транзакционная целостность критичных операций обеспечена на уровне хранилища (блокировки `FOR UPDATE`, отложенные constraint-триггеры, guard-триггеры), идемпотентность платежей/чата/воспроизведения реализована через ключи и полноценные записи результата. Архитектурно система готова к подключению Android-клиента.

Однако имеется один существенный разрыв для первого клиента: **модули `billing` и `licensing` (а также запись в `catalog`) не имеют публичного HTTP-API**. Клиент может *привязать* уже существующий платёж к сеансу и *подтвердить* его, но не может *создать* платёж и *отметить его оплаченным* по REST. Это делает сценарий «создать и оплатить сеанс» (сценарий C) недостижимым сквозным путём из Android. Это задокументированное ограничение текущего этапа, но именно оно блокирует клиент.

Итоговый вердикт: **READY WITH NON-BLOCKING ISSUES** — для сценариев A, B, D, E бэкенд достаточен как есть; сценарий C требует отдельного решения о платёжном/лицензионном REST-контракте до старта Android.

---

## 2. Проверенная архитектура и связи модулей

### 2.1 Состав и владение данными

| Модуль | Таблицы (владение) | Роль |
|---|---|---|
| `identity` | `accounts`, `sessions` | регистрация, вход, сессии, профиль |
| `cinemaroom` | `cinema_rooms`, `cinema_room_members`, `cinema_room_invites` | кинозалы, участники, инвайты |
| `catalog` | `catalog_contents`, `catalog_seasons`, `catalog_episodes` | чтение каталога (только чтение) |
| `licensing` | `licenses`, `license_terms_versions`, `license_terms_territories` | условия доступности контента |
| `billing` | `payments`, `payment_attempts`, `payment_idempotency` | симулятор оплаты |
| `viewing` | `viewing_sessions`, `viewing_participants`, `viewing_playback_states`, `viewing_playback_idempotency` | сеансы, участники, состояние воспроизведения |
| `chat` | `chat_messages` | текстовый чат зала |
| `platform` | `outbox_events`, `schema_migrations` | транзакционный outbox, миграции, конфиг, пул, HTTP-сервер |
| `realtime` | — (транспорт, своих таблиц нет) | WebSocket-подписки и доставка событий |

Владение соблюдено буквально: каждый модуль обращается к SQL **только** через собственный неэкспортируемый `store`. Grep по именам таблиц подтверждает: ни одна таблица не «трогается» SQL-ом из чужого модуля. Межмодульные ссылки, которые не выражаются FK внутри одного модуля, хранятся как «простые uuid» и проверяются через публичные интерфейсы:

- `billing` держит `viewing_session_id` как plain uuid (не FK) — проверяется в `viewing` при привязке/подтверждении.
- `viewing` держит `room_id`, `content_id`, `episode_id`, `payment_id` как plain uuid — проверяются через `cinemaroom`/`catalog`/`billing`.
- `chat` держит `room_id` как plain uuid — проверяется через `cinemaroom`.
- `licensing` держит `content_id` как обычный FK на `catalog_contents` (только для ссылочной целостности; чтения строк каталога нет).

Только `identity.accounts`/`sessions` и `catalog_contents` участвуют во FK из чужих модулей (ссылочная целостность), при этом ни один модуль **не пишет** в чужие таблицы.

### 2.2 Граф импортов и наличие циклов

Потребители объявляют собственные локальные интерфейсы для коллабораторов, поэтому конкретные типы не «протекают»:

- `viewing` определяет `CinemaRooms`, `Catalog`, `Licensing`, `Billing` (использует только нужные методы).
- `chat` определяет `CinemaRooms`.
- `realtime` определяет `CinemaRooms`, `ViewingSessions`, `OutboxReader`, `OutboxListener`.
- `viewing/httpapi`, `chat/httpapi`, `identity/httpapi` определяют локальный интерфейс `Authenticator` (`identity.Service`).

Циклов импортов нет: `platform/*` не зависит от бизнес-модулей; `realtime` зависит от `identity`, `cinemaroom`, `viewing`, `outbox`, но не наоборот; `viewing` зависит от `cinemaroom`, `catalog`, `licensing`, `billing`, но не наоборот. Сборка графа зависимостей это подтверждает.

### 2.3 Слои и ответственность

- HTTP-адаптеры (`*/httpapi`) содержат только трансляцию JSON ↔ Service и маппинг sentinel-ошибок в статусы/код-конверт. Бизнес-правил там нет.
- Бизнес-правила — в сервисных слоях (`viewing/service.go`, `viewing/playback_service.go`, `cinemaroom/service.go`, `chat/service.go`, `licensing/service.go`, `billing/service.go`, `identity/service.go`).
- Инварианты дополнительно закреплены в БД (guard-триггеры и constraint-триггеры, миграции 000003/000005/000006/000007/000008/000011/000012), что делает их неотменяемыми даже при баге в приложении.
- Платформенные пакеты (`config`, `database`, `migration`, `httpserver`, `outbox`) не содержат бизнес-логики.

Лишних абстракций не обнаружено: интерфейсы введены ровно там, где есть коллаборатор или где нужен фейк для тестов.

### 2.4 Ключевые межмодульные ссылки (цепочка сценария)

```
identity ──(Authenticate)──▶ все httpapi и realtime
cinemaroom ──GetRoom──▶ viewing, chat, realtime   (членство = доступ)
catalog ──GetContent/GetEpisode──▶ viewing        (существование, тип, duration)
licensing ──CheckAvailability──▶ viewing          (fail-closed решение + snapshot)
billing ──GetPayment──▶ viewing                   (ownership + статус оплаты)
viewing ──GetSession──▶ realtime                  (доступ к каналу сеанса)
* бизнес-модули ──outbox.Append──▶ outbox ──ReadAfter──▶ realtime ──▶ WS-клиенты
```

---

## 3. Результаты сквозных сценариев

### Сценарий A — регистрация / вход / сессия / выход

Проверено по `identity/service.go`, `identity/store.go`, `identity/token.go`, `identity/password.go`, `identity/httpapi/auth.go`.

- `POST /auth/register`: `validateEmail` (net/mail, ≤254), `validatePassword` (8..128), Argon2id (32 MiB, t=2, p=1) под семафором `MaxConcurrentHashes`. Аккаунт и первая сессия создаются **в одной транзакции** (`createAccountWithSession`); конфликт email → `23505` → `ErrEmailTaken` → `409 email_taken`, строк не остаётся. → `201` с токеном и `expiresAt`.
- `POST /auth/login`: неизвестный email и неверный пароль → один и тот же `401 invalid_credentials`; на неизвестном email выполняется `dummyVerify` — тайминг сопоставим. Успех → новая сессия.
- Токен: 32 случайных байта, в БД только SHA-256 хэш; сырой токен отдаётся один раз.
- `GET /me`: `Authenticate` → `findActiveSessionByToken` с фильтром `revoked_at IS NULL AND expires_at > now()`.
- `POST /auth/logout`: идемпотентный `revokeSession`, `204`.

Результат: сценарий проходит; атомарность и защита от тайминг-утечки существуют.

### Сценарий B — создание зала / владелец-участник / инвайт / join / leave

Проверено по `cinemaroom/service.go`, `cinemaroom/store.go`, `cinemaroom/invite.go`, `cinemaroom/httpapi/`.

- `POST /cinema-rooms`: зал и членство владельца с ролью `owner` — **в одной транзакции** (`createRoomWithOwner`). Зал без владельца невозможен.
- `GET /cinema-rooms`, `GET /cinema-rooms/{id}`: только для участника; не-участник и отсутствующий зал неразличимы (`ErrNotFound`).
- `POST /cinema-rooms/{id}/invites`: только `owner` (иначе `ErrForbidden`/`ErrNotFound`). Код — 32 случайных байта (base64url), в БД только SHA-256 хэш, TTL по конфигу.
- `POST /cinema-room-invites/join`: строка инвайта берётся `FOR UPDATE` (сериализация конкурентов), протухший/отозванный инвайт = «не найден»; `INSERT ... ON CONFLICT (room_id, account_id) DO NOTHING` — повторный join идемпотентен, роль владельца не понижается. Первый join → `201`, повтор → `200`.
- `DELETE /cinema-rooms/{id}/membership`: владелец не может выйти (`409 owner_cannot_leave`), повторный выход идемпотентен, `204`.

Результат: сценарий проходит; гонки на инвайте закрыты блокировкой строки, дубли членства — unique-constraint-ом.

### Сценарий C — создание и оплата сеанса (лицензия, платёж, лимит участников, ограничения длительности)

Проверено по `viewing/service.go` (`CreateSession`, `LinkPayment`, `ConfirmPayment`), `licensing/service.go` (`CheckAvailability`, `evaluateAvailability`), `billing/service.go`.

- `POST /viewing-sessions`: организатор из токена (не из тела), проверка членства в зале → `catalog.GetContent` (должен существовать и быть опубликован) → при эпизоде проверка принадлежности сериалу → проверка, что выборка даёт **известную положительную длительность** (`selectionDurationKnown`) → **fail-closed** `licensing.CheckAvailability` с `At`, `Territory`, `ViewerCount`, `SessionDurationSeconds`. Отказ → `422 license_unavailable`. Успех → сеанс + participations организатора **в одной транзакции**, snapshot зафиксирован.
- `POST .../payment`: только организатор; `billing.GetPayment` подтверждает, что платёж принадлежит этому сеансу и организатору; привязка исполняется один раз (`FOR UPDATE`, guard «payment link cannot be changed once set»).
- `POST .../payment/confirm`: статус оплаты читается **из billing**, заявление клиента не принимается; только `StatusPaid` → `ready`. Нет связи → `409 payment_not_linked`; не оплачен → `409 payment_not_paid`.
- `POST .../start`: только `ready` → `active`; активный сеанс в той же транзакции получает строку `viewing_playback_states` (`controller_id = organizer`); при истёкшем окне лицензии → `expired` + `409 session_expired`.
- Ограничение длительности: `watch_deadline` вычисляется один раз при переходе в `active` из неизменяемого snapshot и «замораживается» (миграция 000008).
- Лимит участников: pre-check под `FOR UPDATE` + отложенный constraint-триггер на COMMIT.

Результат по существу логики: **проходит и корректен**. Но сквозная достижимость из REST — **не проходит** (см. раздел 6 и находку F1): создать платёж и перевести его в `paid` можно только Go-методом `billing.CreatePayment`/`SimulateSuccess`, публичного HTTP-API у `billing`/`licensing` нет.

### Сценарий D — просмотр (join, snapshot, play/pause/seek, права/revision/idempotency, outbox/consistency, watch_deadline vs license_valid_until, отсутствие продления, восстановление, ужатая длительность)

Проверено по `viewing/playback_service.go`, `viewing/playback_store.go`, `viewing/playback_idempotency.go`, `viewing/playback.go`, `viewing/httpapi/playback_handlers.go`.

- `GET .../playback`: доступ как у `GetSession` (организатор или член зала); просроченный по `watch_deadline` активный сеанс лениво переводится в `ended`; неактивный сеанс → `409 playback_unavailable`. Возвращаются `serverTime` и `expectedPositionMs` (клиент не доверяет своим часам).
- `POST .../playback/{play,pause,seek}`: внутри одной транзакции `SELECT ... FROM viewing_sessions ... FOR UPDATE` + `SELECT ... FROM viewing_playback_states ... FOR UPDATE` — команды сериализуются. Право «активный участник **и** controller» проверяется **внутри блокировки** до проверки idempotency (чужой ключ не подделать). Затем idempotency-key → затем состояние/дедлайн.
- `revision`: `guardRevision` сравнивает ожидаемую ревизию с текущей; расхождение → `PlaybackConflictError` c текущим состоянием → `409 playback_conflict` + `current`. Триггер БД запрещает не-монотонную ревизию.
- Идемпотентность: `viewing_playback_idempotency` (scope `play|pause|seek`, ключ 1..200 после trim), полный результат сохраняется **в той же транзакции**, что и состояние + outbox-событие. Повтор с тем же ключом и параметрами → исходный результат (`replayed`); тот же ключ с другими параметрами → `409 idempotency_conflict`. Гонка двух одинаковых ключей разрешается unique-нарушением и перечитыванием победившей записи.
- Outbox: событие `playback.started|paused|seeked` пишется `outbox.Append` в той же транзакции, что и смена состояния (с `pg_notify` внутри транзакции — событие «просыпает» доставку только на commit). Ревизия/позиция в payload консистентны состоянию.
- `watch_deadline` vs `license_valid_until`: `watch_deadline = started_at + max_session_duration`, зажатый `license_valid_until`; вычисляется один раз из snapshot, повторные запросы его не продлевают (в guard-триггере ветка `ELSE ... watch_deadline ... cannot be modified directly`). Поведение при истечении: активный просроченный сеанс завершается (`ended`) в `beginPlaybackCommand`, `Join`, `GetSession`, `PlaybackSnapshot`, `ListRoomSessions`.
- Повторные play/pause/seek не продлевают сеанс и не «сдвигают» позицию: play на уже играющем — no-op без сброса якоря; pause на уже паузе — no-op; seek на ту же позицию в паузе — no-op.
- Восстановление после ресенда: клиент берёт авторитетный snapshot через REST и дедуплицирует события по стабильному `event.id`.
- Ужатая длительность: позиция и ревизия **не** сбрасываются при изменении длительности в каталоге; следующий `Seek` за новую границу отклоняется (`validatePosition` → `ErrPlaybackPositionInvalid`), позиция не обрезается. Кросс-модульного SQL/триггеров нет — согласуется с принятым решением.

Результат: сценарий D реализован корректно; права, ревизия, идемпотентность и «заморозка» дедлайна обеспечены и на уровне сервиса, и на уровне БД.

### Сценарий E — чат и realtime (персист, атомарное outbox-событие, доставка, отсутствие дублей, доступ только участникам, обрывы/медленные клиенты/ошибки доставки)

Проверено по `chat/service.go`, `chat/store.go`, `chat/httpapi/`, `realtime/*`.

- `POST /cinema-rooms/{id}/messages`: автор из токена; `requireMember` через `cinemaroom.GetRoom` (не-участник → `404`); валидация текста (UTF-8, не пустой после trim, ≤2000 рун). Вставка `ON CONFLICT (room_id, sender_id, client_message_id) DO NOTHING` + `outbox.Append` (`chat.message.created`, topic `room:{id}`) — **в одной транзакции**: событие существует ровно тогда, когда существует сообщение. Повтор с тем же ключом и текстом → исходное сообщение (`replayed`); тот же ключ с другим текстом → `409 idempotency_conflict`; дублей нет.
- `GET /cinema-rooms/{id}/messages`: только участник; пагинация курсором `(created_at, id)` — стабильный порядок, без пропусков/дублей; сообщения неизменяемы (нет edit/delete).
- WebSocket `GET /realtime`: аутентификация тем же bearer-токеном из заголовка (не из URL); подписка `subscribe {channel:"room:{uuid}"|"session:{uuid}"}` допускается через публичные интерфейсы модулей; отказ и «не существует» неотличимы (`code:"not_found"`). Лимит подписок на соединение.
- Доставка: `Deliverer` читает outbox батчами от `lastSeq` (best-effort), рассылает подписчикам канала; медленный клиент при переполнении очереди **отбрасывается** (`enqueue` → `close`), не блокирует остальных; `ping/pong` детектит полуоткрытые соединения; рейт-лимит на управляющие кадры. Ошибки доставки не теряют закоммиченную историю: outbox — источник правды, при переподключении клиент восстанавливает состояние по REST. Replay истории при переподключении **намеренно отсутствует** (документировано).

Результат: сценарий E реализован корректно; персист и событие атомарны, дубли исключены, доступ ограничен членством, деградация при медленных/отвалившихся клиентах безопасна (drop вместо блокировки).

---

## 4. Транзакции и конкурентность критичных операций

| Операция | Где | Механизм | Вердикт |
|---|---|---|---|
| Регистрация | `identity/store.go:createAccountWithSession` | одна tx: аккаунт+сессия; `23505`→`ErrEmailTaken` | ок, атомарно |
| Создание зала + владелец | `cinemaroom/store.go:createRoomWithOwner` | одна tx: зал + membership владельца | ок, атомарно |
| Join по инвайту | `cinemaroom/store.go:joinByInvite` | invite `FOR UPDATE` + `ON CONFLICT DO NOTHING` | ок, идемпотентно, без гонок |
| Создание сеанса | `viewing/store.go:createSession` | одна tx: сеанс + organizer participation; FK-нарушение→`ErrInvalidInput` | ок, атомарно |
| Привязка платежа | `viewing/store.go:linkPayment` | сеанс `FOR UPDATE`; guard «payment frozen» | ок, один раз |
| Подтверждение оплаты | `viewing/service.go:ConfirmPayment` + `store.transitionTo` | статус читается из billing; переход `pending→ready` под lock | ок |
| Старт/завершение/отмена | `viewing/store.go:transitionTo` | сеанс `FOR UPDATE` + DB guard легальности переходов; при `active` — вставка playback в той же tx | ок |
| Смена состояния воспроизведения | `viewing/playback_store.go:beginPlaybackCommand` | session `FOR UPDATE` + playback `FOR UPDATE`; DB-триггер монотонной ревизии | ок, сериализовано |
| Запись outbox | `platform/outbox/outbox.go:Append` | в tx вызывающего + `pg_notify` в той же tx | ок, событие=следствие |
| Идемпотентность платежей | `billing/store.go` | таблица `payment_idempotency`, полный результат | ок |
| Идемпотентность воспроизведения | `viewing/playback_idempotency.go` | полный результат под тем же lock; unique-гонка разрешается перечитыванием | ок |
| Лимит участников | `viewing` pre-check + deferred constraint trigger | `FOR UPDATE` + проверка на COMMIT | ок, «страховка» на уровне БД |

Риски, которые аудит проверял точечно, **не подтвердились**:

- **Дубли** — закрыты unique-индексами (`cinema_room_members` PK, `viewing_participants_active_key`, `chat_messages` комплексный unique, `payment_idempotency`, `viewing_playback_idempotency`) и `ON CONFLICT`.
- **Частичное состояние** — все многострочные записи (аккаунт+сессия, зал+владелец, сеанс+участник, состояние+идемпотентность+событие, сообщение+событие) выполняются в одной транзакции.
- **Обход прав** — право «участник+controller» проверяется внутри заблокированной транзакции, а не только в сервисе-обёртке.
- **Потеря события** — событие пишется из той же транзакции; `Notify` только «будит», а `Deliverer` реконсилирует по таймеру, поэтому потеря уведомления не теряет событие.
- **Изменение терминального сеанса** — guard-триггер запрещает любые переходы из `ended/cancelled/expired`, кроме идемпотентного повтора того же статуса (`current.Status == to` → no-op) и запрещает менять «замороженные» поля.
- **Прямая зависимость от порядка «просто транзакции»** — там, где одной транзакции мало (гонки чтения-изменения), добавлены `FOR UPDATE` и БД-триггеры; это подтверждается кодом, а не только наличием `BEGIN`.

Замечание (не дефект): `finishOverdueActiveSessions` использует `now()` БД, а `overDeadline`/`expired` — `time.Now()` приложения. При расхождении часов приложения и БД возможна микро-несогласованность на границе дедлайна (см. F4, P3).

---

## 5. Результаты по безопасности

| Аспект | Состояние | Примечание |
|---|---|---|
| Аутентификация на всех публичных endpoint'ах | ок | Все, кроме `health` и `catalog` (каталог публичен намеренно — только опубликованный контент, скрытый не отдаётся), требуют bearer-токен |
| Авторизация | ок | Владение/организатор/участник/controller разделены; проверки на уровне сервиса и БД |
| Доверие к клиентскому user id | ок | Идентификатор берётся из `Authenticate`, тела его не содержат |
| Владелец зала / организатор / участник / controller | ок | Роли различны; `controller_id` хранится отдельно от организатора |
| Защита инвайтов | ок | 256-битный код, хранится хэш, TTL, создаёт только владелец |
| Обработка токенов | ок | SHA-256-хэш в БД, срок, отзыв; токен не логируется и не в URL |
| Валидация ввода | ок | email/пароль/территория/UUID/длины/курсор/лимиты страниц; `DisallowUnknownFields` |
| Ограничение размера запросов | ок | `http.MaxBytesReader` (identity/viewing 4 KiB, chat 16 KiB); WS `MaxInboundBytes` 4 KiB |
| SQL-инъекции | не обнаружено | Все запросы параметризованы; `LISTEN`/`NOTIFY` используют фиксированный идентификатор канала |
| Утечка чувствительных данных в ошибках/логах | ок | Единый конверт `{error:{code,message}}` с фиксированными сообщениями; `SafeSummary` без пароля; внутренние ошибки логируются, наружу — `internal_error` |
| Совместимость WebSocket-подписок | ок | Доступ к каналу проверяется через интерфейсы модулей; «нет доступа» = «не существует» |
| Срок/отзыв сессии | ок | `expires_at > now() AND revoked_at IS NULL`; logout отзывает |
| Rate limiting аутентификации | **отсутствует** | Нет ограничения попыток `login`/`register` (см. F3, P2) |
| Origin для WS | отключён намеренно | Аутентификация по заголовку `Authorization`; для нативных клиентов CSRF-сценарий неприменим (см. F5, P3) |

**Отдельно и обязательно к учёту**: клиент передаёт `territory` при создании сеанса, и сервер использует его для решения лицензионного `CheckAvailability`. Это **не является надёжным доказательством реального местоположения** клиента: подмена значения клиентом возможна. Лицензионная проверка защищает от случайного использования, но не от намеренного обхода территориальных ограничений. Для текущего (демонстрационного) этапа это приемлемо; для реального соблюдения прав это продуктовое/юридическое ограничение, требующее отдельного решения (например, доверенный источник гео).

---

## 6. Оценка API-контрактов для Android

### 6.1 Полная карта маршрутов (подтверждена по коду)

Health (без auth):
- `GET /health/live`, `GET /health/ready`

Identity:
- `POST /auth/register`, `POST /auth/login`, `POST /auth/logout`, `GET /me`

Catalog (публично, без auth, только чтение):
- `GET /catalog?type=&limit=&offset=`
- `GET /catalog/{content_id}`
- `GET /catalog/{content_id}/seasons`
- `GET /catalog/seasons/{season_id}/episodes`

CinemaRoom (auth):
- `POST /cinema-rooms`, `GET /cinema-rooms`, `GET /cinema-rooms/{room_id}`
- `POST /cinema-rooms/{room_id}/invites`
- `POST /cinema-room-invites/join`
- `DELETE /cinema-rooms/{room_id}/membership`

Viewing (auth):
- `POST /viewing-sessions`, `GET /viewing-sessions/{session_id}`
- `GET /cinema-rooms/{room_id}/viewing-sessions`
- `POST /viewing-sessions/{session_id}/participants`, `DELETE /viewing-sessions/{session_id}/participants/me`
- `POST /viewing-sessions/{session_id}/payment`, `POST /viewing-sessions/{session_id}/payment/confirm`
- `POST /viewing-sessions/{session_id}/start|end|cancel`
- `GET /viewing-sessions/{session_id}/playback`, `POST /viewing-sessions/{session_id}/playback/play|pause|seek`

Chat (auth):
- `POST /cinema-rooms/{room_id}/messages`, `GET /cinema-rooms/{room_id}/messages`

Realtime:
- `GET /realtime` (WebSocket upgrade; auth по заголовку)

**Billing / Licensing — HTTP-маршрутов нет.** `billing` и `licensing` не содержат пакета `httpapi`; их операции (`CreatePayment`, `SimulateSuccess`, `SimulateFailure`, `Cancel`, `Refund`; `CreateLicense`, `SetStatus`, `CreateTermsVersion`, `ActivateTermsVersion`, `CheckAvailability`) доступны только как Go-методы. Аналогично каталог не имеет write-API. Это соответствует README («внутренние, без HTTP API»), но имеет прямое следствие для клиента — см. F1.

### 6.2 Форматы, статусы, ошибки

- **Единый конверт ошибок** `{"error":{"code":"...","message":"..."}}` — во всех REST-модулях и пред-upgrade ошибках realtime. Единственное исключение формы — конфликт ревизии воспроизведения: `{"error":{...},"current":{...}}` (состояние для ре-синхронизации).
- **Статусы**: `200/201/204` успех; `400 invalid_*`, `401 unauthorized`, `403 forbidden/room_access_denied`, `404 not_found/content_unavailable`, `409` (много бизнес-кодов), `413 request_too_large`, `422 license_unavailable`, `500 internal_error`. Маппинг стабилен и задокументирован в README.
- **UUID/время**: id — канонические UUID-строки; времена — RFC3339 в UTC; даты эпизодов — `YYYY-MM-DD`.
- **Auth**: `Authorization: Bearer <token>` единообразно.
- **REST + WebSocket**: протокол WS задокументирован (`connected`, `subscribe`/`unsubscribe`, `ack`, `event{id,type,channel,createdAt,payload}`, `error{code,message,requestId}`).
- **Playback Snapshot & события**: snapshot (`GET .../playback`) — источник истины; события — best-effort, `event.id` стабилен для дедупликации.
- **Retry/сетевые сбои**: идемпотентные ключи (playback — заголовок `Idempotency-Key`; чат — `clientMessageId` в теле) описаны для клиента.

### 6.3 Что может помешать Android

- **F1 (блокирующее для сценария C)**: нет REST-способа создать платёж и перевести его в `paid`. Клиент может только привязать уже существующий платёж и подтвердить его. Сквозной сценарий «создать и оплатить сеанс» из Android недостижим без нового контракта (billing REST либо внешний платёжный поток). Новых API «просто так» не предлагается — это решение о платёжном контракте, которое должен утвердить руководитель.
- **Не блокирующие несогласованности**:
  - Разные схемы пагинации: catalog/viewing — `{items,limit,offset}`, chat — `{messages,nextCursor,hasMore}`.
  - Разные механизмы идемпотентности: playback — заголовок `Idempotency-Key`, chat — `clientMessageId` в теле.
  - Каталог только для чтения: клиент не может добавить контент (намеренно).
  - Нет edit/delete сообщений (намеренно).
  - Нет эндпоинта «доступные варианты оплаты/цена сеанса» — цена в текущей модели не выражается публично.

Эти пункты — трение контракта, а не блокеры; для первой версии клиента их можно обработать на стороне клиента.

---

## 7. Миграции и запуск

- **Последовательность и применение**: `platform/migration` — только `.up.sql`, встроены через `embed`, сортируются по версии, каждая в своей транзакции, применяются один раз, дубликаты версий отвергаются. Параллельные запуски сериализуются advisory-lock'ом (`7250625601`), который снимается на той же сессии. Down-миграций нет **намеренно** (runner их не поддерживает) → корректность down-миграций неприменима (N/A).
- **Соответствие схемы и кода**: миграции 000001..000013; чтение колонок (`sessionColumns`, `playbackColumns`, `contentColumns`, `messageColumns`, `accountsColumns`, `paymentColumns`) совпадает со схемой; интеграционные тесты просмотра/биллинга/чата/лицензий ожидают номер миграции `13`. Расхождений не найдено.
- **Порядок инициализации модулей** (`cmd/vera-server/main.go:serve`): конфиг → логгер → пул БД (+ ping) → миграции → сервисы (identity, cinemaroom, catalog, licensing, billing, viewing, chat) → realtime (access+server) → outbox listener (нефатально) → `SetDeliverer` → `go realtimeServer.Run` → HTTP-сервер.
- **Конфигурация**: значения по умолчанию и проверки в `config.validate()` (таймауты, DB, размеры страниц, realtime); пул — `MaxConnLifetime=1h`, `MaxConnIdleTime=30m`, `ConnectTimeout` из конфига.
- **Graceful shutdown**: по SIGINT/SIGTERM — сначала останавливается цикл доставки, затем `server.Shutdown` с ограниченным таймаутом, `defer CloseAll()` закрывает WebSocket-соединения (hijacked — не отслеживаются `Shutdown`), `defer pool.Close()`.
- **PostgreSQL недоступен**: `database.Open` делает ping с таймаутом и при ошибке возвращает ошибку → сервер завершается с кодом `1` (без ретраев/бесконечного ожидания). Готовность отражена в `/health/ready` (пинг с ограниченным таймаутом → `503` при недоступности), `/health/live` всегда `200` (без зависимостей).
- **Сборка под Android ARM64/Termux**: зависимости `pgx`/`puddle` — чистый Go; `coder/websocket` — чистый Go; `x/crypto` — чистый Go. Документирована сборка `CGO_ENABLED=0 go build -o vera-server ./cmd/vera-server`; CGO-зависимостей в коде нет. Нагрузочное тестирование не проводилось (не требуется).

Вывод раздела: механизм миграций и запуска консистентен и предсказуем; критичных проблем не выявлено.

---

## 8. Находки по приоритетам

### F1 — P1 High (подтверждённый разрыв контракта для клиента)
- **Где**: `backend/internal/billing/service.go` и `backend/internal/licensing/service.go` — публичного пакета `httpapi` нет (`find backend/internal -type d -name httpapi` даёт только identity/cinemaroom/catalog/viewing/chat). Ни в одном `RegisterRoutes` нет маршрутов billing/licensing (grep `HandleFunc`).
- **Триггерный сценарий**: C — Android пытается создать и оплатить сеанс.
- **Почему проблема**: клиент может вызвать `POST /viewing-sessions` → `POST .../payment` (только привязка существующего платежа) → `POST .../payment/confirm` (подтверждение). Но чтобы платёж существовал и был `paid`, нужен `billing.CreatePayment` + `SimulateSuccess`, доступные только как Go-методы (в тестах/инструментах). Без них `confirm` всегда вернёт `payment_not_linked`/`payment_not_paid`.
- **Возможные последствия**: сценарий C не проходит из клиента; нельзя продемонстрировать оплату end-to-end.
- **Направление решения**: продуктовое решение о платёжном/лицензионном контракте (billing REST либо внешний поток оплаты). Реализацию новых API без необходимости для первой версии не предлагать.

### F2 — P1 High (следствие F1, отдельно как контрактный пробел)
- **Где**: `backend/internal/catalog` — нет write-API (намеренно), `licensing`/`billing` — нет HTTP.
- **Почему**: для сквозной проверки лицензирования/оплаты нужен способ наполнить `licenses`, `license_terms_versions` и `payments`. Сегодня это делают только тесты (наполнение каталога — «тестами/инструментами», README).
- **Последствия**: демонстрационный стенд для Android требует внешнего инструмента наполнения данных.
- **Направление**: зафиксировать в документации для клиента, как данные попадают в систему (скрипт/tooling), либо принять решение об admin/seed-поверхности. Это продуктовое решение; новых бизнес-API первой версии не требуется.

> F1 и F2 отражают одно и то же ограничение (нет публичной write-поверхности licensing/billing/catalog). Они приведены раздельно, поскольку первое блокирует конкретно сценарий C, а второе — подготовку данных для стенда.

### F3 — P2 Medium (подтверждённое отсутствие защиты)
- **Где**: `backend/internal/identity/httpapi/auth.go` (`handleRegister`, `handleLogin`), `backend/internal/platform/httpserver/httpserver.go` — нет middleware rate limiting.
- **Триггерный сценарий**: массовые попытки входа (перебор пароля) или регистраций (дорогой Argon2-хэш) с одного узла.
- **Почему проблема**: тайминг-защита и семафор хэширования (`MaxConcurrentHashes=2`) ограничивают параллелизм, но не число попыток за период; нет блокировки/IP-троттлинга.
- **Последствия**: возможен онлайн-перебор и ресурсное истощение на уровне приложения.
- **Направление**: ограничение частоты на уровне HTTP/реверс-прокси (без изменения бизнес-логики).

### F4 — P3 Low (потенциальный риск, несогласованность часов)
- **Где**: `backend/internal/viewing/service.go:CreateSession` (строка с `At: time.Now().UTC()`) использует `time.Now()` вместо `s.clock`; `overDeadline`/`expired` — `time.Now().UTC()`; `viewing/store.go:finishOverdueActiveSessions` и guard используют `now()` БД.
- **Почему**: `CreateSession` не уважает инъектируемый `cfg.Clock` (в отличие от `playback_service.go`), а дедлайн оценивается двумя разными источниками времени (приложение vs БД).
- **Последствия**: на границе дедлайна возможна микро-несогласованность `active`/`ended`; в тестах с подменой часов лицензионная проверка остаётся «настенных» часов. В проде — без функционального эффекта.
- **Направление**: при следующей правке привести `CreateSession.At` к `s.clock` и, при желании, унифицировать источник времени дедлайна.

### F5 — P3 Low (задокументированное продуктовое решение)
- **Где**: `backend/internal/realtime/gateway.go:handleWS` — `websocket.AcceptOptions{InsecureSkipVerify: true}`.
- **Почему**: проверка `Origin` отключена; аутентификация — по bearer-заголовку, который браузер не может выставить в кросс-сайтовом handshake.
- **Последствия**: для нативных клиентов безопасно; при появлении браузерного клиента потребуется пересмотр.
- **Направление**: оставить как есть для первой (нативной) версии; пересмотреть при браузерном клиенте.

### F6 — P3 Low (продуктовое ограничение, важно для прав)
- **Где**: `viewing` использует клиентский `territory` в `licensing.CheckAvailability`.
- **Почему**: клиентское значение не доказывает реальную геолокацию.
- **Последствия**: территориальные ограничения обходимы подменой значения; для реального соблюдения прав нужен доверенный источник гео.
- **Направление**: зафиксировать как известное ограничение; решение — вне текущего этапа.

---

## 9. Отдельный список некритичных будущих улучшений

1. Rate limiting на вход/регистрацию (F3) и, при необходимости, на остальные write-endpoint'ы.
2. Приведение `CreateSession` к инъектируемому `clock` и единый источник времени для дедлайна (F4).
3. Унификация схем пагинации (offset для catalog/viewing, курсор для chat) и механизмов идемпотентности (заголовок vs поле) — по мере роста клиента.
4. Публичный контракт для платёжного/лицензионного write-потока либо явный tooling/seed-процесс (F1/F2) — по продуктовому решению.
5. Валидация `Origin` для WebSocket при появлении браузерного клиента (F5).
6. Trusted geolocation для лицензионной проверки территории (F6).
7. Replay-пауза истории доставки при переподключении (сейчас — намеренно только REST-восстановление).
8. Ревизия параметров Argon2id для продового хоста (сейчас 32 MiB/t=2/p=1 — компромисс под Termux).
9. Presence/typing и прочие realtime-возможности (сознательно вне первой версии).

---

## 10. Финальный вердикт

**READY WITH NON-BLOCKING ISSUES.**

- Сценарии **A, B, D, E** обеспечены корректно и безопасно: атомарность, идемпотентность, разделение прав, консистентность outbox/состояния, устойчивость к гонкам и обрывам подтверждены чтением кода и защитами на уровне БД.
- Сценарий **C** логически реализован и корректен, но **не достижим сквозным путём из Android** из-за отсутствия публичной write-поверхности у `billing`/`licensing` (и записи в `catalog`) — находка F1/F2 (P1). Это задокументированное ограничение текущего этапа, но именно оно требует решения руководителя до начала разработки Android.
- Архитектурные инварианты (владение таблицами, отсутствие межмодульного SQL и циклов, бизнес-логика вне хендлеров) соблюдены.
- Миграции и запуск консистентны; сборка без CGO поддерживается.

Условие перехода к статусу **READY**: принять и, при необходимости, реализовать решение по F1/F2 (платёжный/лицензионный контракт для клиента либо явный tooling-процесс наполнения данных для стенда).

---

_Аудит носит характер анализа и не содержит изменений в коде, миграциях, конфигурации и документации проекта. Все выводы основаны на фактически прочитанных исходниках `backend/` и миграциях `000001..000013`._
