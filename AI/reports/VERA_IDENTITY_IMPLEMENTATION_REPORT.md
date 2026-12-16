# Vera — Отчёт о реализации: Identity (регистрация и авторизация)

**Дата:** 2026-12-09
**Исполнитель:** OpenCode
**Задача:** Модуль `identity` — регистрация, вход, сессии, профиль, выход
**Статус:** реализовано и проверено; commit/push не выполнялся

---

## 1. Что реализовано

Первый полноценный пользовательский сценарий Vera:

1. Регистрация по email и паролю (`POST /auth/register`).
2. Вход в аккаунт (`POST /auth/login`).
3. Создание серверной авторизованной сессии с Bearer-токеном.
4. Получение собственного профиля (`GET /me`).
5. Завершение сессии (`POST /auth/logout`).

Модуль `identity` владеет собственной бизнес-логикой, SQL-запросами и
таблицами (`accounts`, `sessions`). Существующий фундамент (config, database,
migration, httpserver) переиспользован; в него внесены только минимальные
изменения, необходимые для подключения модуля.

Реализованы только разрешённые функции. Email verification, восстановление
пароля, OAuth, rate limiting и прочие будущие функции не добавлены и не
имитируются.

---

## 2. Структура новых файлов

```
backend/
├── migrations/
│   └── 000002_identity.up.sql            # таблицы accounts и sessions
└── internal/identity/
    ├── identity.go                       # публичные типы, Config, sentinel-ошибки
    ├── password.go                       # Argon2id: хеширование и проверка
    ├── token.go                          # генерация токенов и SHA-256
    ├── store.go                          # SQL модуля (не экспортируется)
    ├── service.go                        # use cases, лимит конкурентных хешей
    ├── password_test.go                  # unit
    ├── token_test.go                     # unit
    ├── service_integration_test.go       # интеграционные (реальный PostgreSQL)
    └── httpapi/
        ├── httpapi.go                    # Router, интерфейс, JSON-обёртки
        ├── auth.go                       # обработчики, валидация, Bearer
        ├── httpapi_test.go               # unit (fake service)
        └── integration_test.go           # HTTP end-to-end с реальной БД
```

Изменённые существующие файлы (минимально, только для подключения модуля):

- `backend/internal/platform/httpserver/httpserver.go` — добавлен интерфейс
  `Router` и вариативный параметр `routers ...Router` в `New`. Health-endpoints
  и поведение сервера сохранены.
- `backend/internal/platform/config/config.go` — добавлены настройки identity.
- `backend/internal/platform/config/config_test.go` — тесты новых настроек и
  очистка новых переменных окружения.
- `backend/cmd/vera-server/main.go` — создание `identity.Service` и
  подключение `identity/httpapi.Router`.
- `backend/go.mod`, `backend/go.sum` — добавлена `golang.org/x/crypto`.
- `backend/README.md` — раздел Identity API и новые переменные окружения.

Существующие тесты фундамента не изменялись и не ослаблялись. Архитектурные
документы и Android-клиент не трогались.

---

## 3. Схема БД

### accounts

| Колонка | Тип | Примечание |
|---|---|---|
| `id` | `uuid` | PK, `DEFAULT gen_random_uuid()` |
| `email` | `text` | нормализованный (lower-case) email |
| `password_hash` | `text` | Argon2id-хеш |
| `created_at` | `timestamptz` | `DEFAULT now()` |
| `updated_at` | `timestamptz` | `DEFAULT now()` |

Уникальность email без учёта регистра обеспечивается уникальным индексом
`accounts_email_lower_key ON accounts (lower(email))`. Приложение
дополнительно нормализует email до записи (lower-case + trim).

### sessions

| Колонка | Тип | Примечание |
|---|---|---|
| `id` | `uuid` | PK, `DEFAULT gen_random_uuid()` |
| `account_id` | `uuid` | FK → `accounts(id)` `ON DELETE CASCADE` |
| `token_hash` | `text` | SHA-256 hex хеш токена, уникальный |
| `created_at` | `timestamptz` | `DEFAULT now()` |
| `expires_at` | `timestamptz` | срок действия |
| `last_used_at` | `timestamptz` | `DEFAULT now()` |
| `revoked_at` | `timestamptz` | nullable |

Индексы: `sessions_token_hash_key` (уникальный), `sessions_account_active_idx`
(`account_id` WHERE `revoked_at IS NULL`), `sessions_expires_at_idx`
(`expires_at`). Исходный токен в БД не хранится.

Миграция `000002_identity.up.sql` добавляется к встроенному набору и
применяется автоматически при старте. Down-файл не создавался: текущая система
миграций поддерживает только `.up.sql` и откаты (rollback) не реализует.
Добавлять поддержку откатов в фундамент в рамках этой задачи не требовалось.

---

## 4. HTTP API

Все ответы — JSON. Единый формат ошибки:

```json
{"error":{"code":"...","message":"..."}}
```

Авторизация: `Authorization: Bearer <token>`. Лимит тела запроса — 4 КиБ,
`DisallowUnknownFields`, отклонение лишних JSON-значений.

### POST /auth/register

Запрос: `{"email":"...","password":"..."}`.

Ответ `201 Created`:

```json
{
  "account": {"id":"<uuid>","email":"user@example.com","createdAt":"...","updatedAt":"..."},
  "token": "<session-token>",
  "expiresAt": "2027-01-08T15:34:59Z"
}
```

Повторная регистрация того же email (без учёта регистра) → `409`
`email_taken`. Неверный email → `400 invalid_email`. Некорректный пароль →
`400 invalid_password`.

### POST /auth/login

Запрос: `{"email":"...","password":"..."}`. Ответ `200 OK` — как у регистрации.
Неверный email и неверный пароль → одинаковый `401 invalid_credentials`.

### GET /me

Ответ `200 OK`:

```json
{"id":"<uuid>","email":"user@example.com","createdAt":"...","updatedAt":"..."}
```

Без токена / неверный / истёкший / отозванный токен → `401 unauthorized`.
Профиль не содержит `password_hash` и данных сессии.

### POST /auth/logout

`204 No Content`. Отзывает текущую сессию. Идемпотентен.

### Коды ошибок

| Код | HTTP |
|---|---|
| `invalid_json` | 400 |
| `invalid_email` | 400 |
| `invalid_password` | 400 |
| `unauthorized` | 401 |
| `invalid_credentials` | 401 |
| `email_taken` | 409 |
| `request_too_large` | 413 |
| `internal_error` | 500 |

---

## 5. Принятые технические решения

1. **Границы модуля.** Публичная поверхность `identity` — `Service`, `Config`,
   `Account`, `Session`, `AuthenticatedSession` и sentinel-ошибки. Структура
   `store` и функции работы с паролями/токенами не экспортируются, чтобы другие
   модули не обращались к таблицам напрямую.
2. **Транспорт отделён от логики.** HTTP-адаптер вынесен в
   `internal/identity/httpapi`. Он зависит от узкого интерфейса `Identity`,
   определённого на стороне потребителя, что позволяет тестировать обработчики
   без БД и сохраняет бизнес-логику в модуле.
3. **Расширение `httpserver` минимально.** Добавлен интерфейс `Router` и
   вариативный аргумент. `main.go` регистрирует роутер модуля. Health-логика
   не затронута.
4. **Конкурентная регистрация.** Уникальность email обеспечивается индексом
   БД; нарушение `SQLSTATE 23505` транслируется в `ErrEmailTaken`. Гонка
   нескольких одновременных регистраций одного email приводит ровно к одной
   успешной попытке (проверено тестом).
5. **Одинаковое поведение при входе.** Для неизвестного email выполняется
   «пустая» проверка пароля против фиктивного Argon2id-хеша, чтобы время
   ответа было сопоставимо с реальной проверкой, и возвращается тот же
   `ErrInvalidCredentials`.
6. **UUID.** Использован тип `uuid` PostgreSQL; `pgx/v5` прозрачно
   преобразует его в/из `string` и `time.Time`, отдельная зависимость для UUID
   не добавлялась.
7. **Без JWT.** Аутентификация — серверные сессии со случайным токеном, как
   требует задача и архитектура.

---

## 6. Параметры Argon2id

Вынесены в именованные константы `password.go`:

| Параметр | Значение |
|---|---|
| Память | 32 MiB (`32 * 1024` КиБ) |
| Итерации | 2 |
| Параллелизм | 1 |
| Длина соли | 16 байт |
| Длина ключа | 32 байта |

Соль криптографически случайная (`crypto/rand`). Формат хранения —
`$argon2id$v=19$m=32768,t=2,p=1$<base64-salt>$<base64-hash>`: соль и параметры
хранятся вместе с хешем. Сравнение выполняется через
`subtle.ConstantTimeCompare`.

Обоснование выбора: стартовая конфигурация из задания (~32 MiB, 2 прохода,
параллелизм 1), подобранная под ограниченную память Android/Termux ARM64.
Это не максимальные параметры OWASP; повышение — изменение одной константы,
что следует пересмотреть на production-хосте.

Ограничение конкурентности: `Service` использует буферизованный канал
(`hashSem`) размером `MaxConcurrentHashes` (по умолчанию 2). Все операции
хеширования и проверки пароля проходят через него, поэтому всплеск запросов не
может бесконтрольно расходовать память.

---

## 7. Меры безопасности

- Пароли хранятся только как Argon2id-хеши; исходный пароль не хранится и не
  логируется. Проверено запросом к БД в интеграционном тесте.
- Session token — 32 случайных байта (`crypto/rand`), кодируется в base64url.
  В БД сохраняется только SHA-256 hex хеш токена. Проверено тестом.
- Неверный email и неверный пароль при входе дают идентичный ответ.
- Внутренние ошибки БД не раскрываются клиенту: логируются полностью, в ответ
  уходит `internal_error`.
- Токены и пароли не попадают в логи: проверено grep по логу работающего
  сервера во время smoke-теста.
- Тело запроса ограничено 4 КиБ, неизвестные поля отклоняются, лишние JSON-
  значения отклоняются.
- Истёкшие и отозванные сессии не проходят аутентификацию (проверяется в SQL
  условием `revoked_at IS NULL AND expires_at > now()`).
- `last_used_at` обновляется не чаще `VERA_IDENTITY_SESSION_TOUCH_INTERVAL`
  (по умолчанию 5 минут), чтобы не писать в БД на каждый запрос.

---

## 8. Выполненные проверки и их фактические результаты

Окружение: Termux, Android, `android/arm64`, Go 1.27.4, PostgreSQL 18.7.
Команды выполнялись из `backend/`.

| Проверка | Команда | Результат |
|---|---|---|
| Форматирование | `gofmt -l .` | пусто |
| Статический анализ | `go vet ./...` | без замечаний |
| Unit-тесты (без БД) | `go test ./...` | `ok` по всем пакетам |
| Интеграционные тесты | `go test ./...` + `VERA_TEST_DATABASE_URL` | `ok` по всем пакетам |
| Сборка без CGO | `CGO_ENABLED=0 go build ./cmd/vera-server` | успешно |
| Сборка с CGO | `go build ./cmd/vera-server` | успешно |

### Unit-тесты `identity`

- `TestHashPasswordProducesVerifiableHash` — PASS
- `TestVerifyPasswordRejectsWrongPassword` — PASS
- `TestHashPasswordUsesDistinctSalts` — PASS (разные соли для одного пароля)
- `TestVerifyPasswordRejectsMalformedHash` — PASS
- `TestNormalizeEmail` — PASS
- `TestNewSessionTokenIsRandomAndHashed` — PASS (уникальность, корректный хеш)
- `TestSessionTokenHasEnoughEntropy` — PASS (≥32 байта)
- `TestHashTokenStringIsStable` — PASS

### Unit-тесты `identity/httpapi` (fake service)

- `TestRegisterSuccess`, `TestRegisterDuplicateEmailConflict`,
  `TestRegisterRejectsInvalidEmail`, `TestRegisterRejectsShortPassword`,
  `TestRegisterRejectsMalformedJSON`, `TestRegisterRejectsOversizedBody` — PASS
- `TestLoginSuccess`, `TestLoginWrongCredentialsUnauthorized` — PASS
- `TestMeWithValidToken`, `TestMeWithoutTokenUnauthorized`,
  `TestMeWithInvalidTokenUnauthorized` — PASS
- `TestLogoutSuccess`, `TestLogoutWithoutTokenUnauthorized` — PASS
- `TestInternalErrorIsNotLeaked` — PASS

### Интеграционные тесты `identity` (реальный PostgreSQL)

- `TestRegisterAndAuthenticate` — PASS
- `TestRegisterDuplicateEmailConflict` — PASS (разный регистр → конфликт)
- `TestConcurrentRegistrationOfSameEmail` — PASS (ровно 1 успех из 5)
- `TestLoginWithCorrectPassword` — PASS
- `TestLoginWithWrongPasswordOrUnknownEmailIsIndistinguishable` — PASS
- `TestAuthenticateRejectsUnknownToken` — PASS
- `TestExpiredSessionIsRejected` — PASS
- `TestLogoutRevokesSession` — PASS
- `TestLogoutIsIdempotent` — PASS
- `TestPasswordIsNotStoredInPlaintext` — PASS (хеш Argon2id, не пароль)
- `TestSessionTokenIsStoredOnlyAsHash` — PASS (в БД только SHA-256)

### Интеграционные тесты `identity/httpapi` (HTTP поверх реальной БД)

- `TestHTTPRegisterMeLogoutFlow` — PASS
- `TestHTTPDuplicateRegistrationConflict` — PASS
- `TestHTTPLoginWithWrongPasswordIsUnauthorized` — PASS (идентичные ответы)

### Smoke-тест запущенного сервера

Сервер запущен против свежей БД, применены обе миграции
(`000001_initial_schema`, `000002_identity`). Через `curl` проверено:

| Сценарий | Результат |
|---|---|
| Регистрация `Alice@Example.com` | `201`, email нормализован в `alice@example.com` |
| Повторная регистрация | `409 email_taken` |
| Вход с верным паролем | `200`, выдан токен |
| Вход с неверным паролем | `401 invalid_credentials` |
| Вход с неизвестным email | `401 invalid_credentials` (ответ идентичен) |
| `GET /me` с валидным токеном | `200`, корректный профиль |
| `GET /me` без токена | `401` |
| `GET /me` с неверным токеном | `401` |
| `POST /auth/logout` | `204` |
| `GET /me` после logout | `401` |
| Повторный logout | `204` (идемпотентно) |
| Некорректный JSON | `400 invalid_json` |
| Лишнее поле в JSON | `400 invalid_json` |
| Слишком большой body | `413 request_too_large` |
| `POST /me` (неверный метод) | `405` |
| `/health/live`, `/health/ready` | `200`, `200` |
| Graceful shutdown (SIGTERM) | `server stopped cleanly` |

Проверка содержимого БД после smoke-теста:

- `accounts.password_hash` — начинается с `$argon2id$v=19$m=32768,t=2,p=1$`,
  длина 97; совпадений с открытым паролем — 0.
- `sessions.token_hash` — 64 hex-символа; совпадений с выданным токеном — 0;
  отозванная сессия помечена `revoked_at`.
- Логи сервера не содержат паролей и токенов.

### Ограничение проверок

- `go test -race` не поддерживается на `android/arm64` (`-race is not
  supported on android/arm64`), поэтому проверка гонок данным инструментом не
  выполнялась. Потокобезопасность обеспечивается каналами Go; конкурентная
  регистрация проверена обычным интеграционным тестом.
- Интеграционные тесты запускались по Unix-сокету (`trust`), т.к. пароль роли
  `vera_test` по TCP в среде недоступен. Это не влияет на проверяемую логику.

---

## 9. Точный список изменённых файлов

Новые файлы:

```text
backend/migrations/000002_identity.up.sql
backend/internal/identity/identity.go
backend/internal/identity/password.go
backend/internal/identity/token.go
backend/internal/identity/store.go
backend/internal/identity/service.go
backend/internal/identity/password_test.go
backend/internal/identity/token_test.go
backend/internal/identity/service_integration_test.go
backend/internal/identity/httpapi/httpapi.go
backend/internal/identity/httpapi/auth.go
backend/internal/identity/httpapi/httpapi_test.go
backend/internal/identity/httpapi/integration_test.go
```

Изменённые файлы:

```text
backend/internal/platform/httpserver/httpserver.go
backend/internal/platform/config/config.go
backend/internal/platform/config/config_test.go
backend/cmd/vera-server/main.go
backend/go.mod
backend/go.sum
backend/README.md
```

Созданные отчёты:

```text
AI/reports/VERA_IDENTITY_IMPLEMENTATION_REPORT.md
```

`git status --short` также показывает ранее существовавшие untracked-записи
`.test/`, `AI/design/VERA_ARCHITECTURE_DECISION.md`, `AI/reports/` — они не
изменялись. `git add`, `commit`, `push` не выполнялись.

---

## 10. Известные ограничения и следующие шаги

Ограничения текущего этапа:

1. Нет email verification, восстановления пароля, OAuth и rate limiting —
   согласно границам задачи. Фиктивных реализаций нет.
2. Система миграций поддерживает только `.up.sql`; откаты не реализованы,
   поэтому down-миграция не создавалась.
3. Нет фоновой очистки истёкших сессий: записи остаются в БД, доступ по ним
   уже невозможен (фильтрация в SQL). Очистку стоит добавить отдельной задачей.
4. `go test -race` недоступен на целевой платформе; гонки проверены иначе.
5. `last_used_at` обновляется лениво, поэтому значение приблизительное.
6. Пагинация, смена пароля, управление сессиями пользователя и лимиты попыток
   входа не входят в этап.

Возможные следующие шаги (не реализовывались):

- Ограничение частоты запросов к `/auth/*` (rate limiting).
- Фоновая очистка истёкших и отозванных сессий.
- Refresh-токены или продление сессии.
- Email verification и восстановление пароля.
