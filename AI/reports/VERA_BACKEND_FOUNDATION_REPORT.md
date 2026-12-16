# Vera — Отчёт о реализации: Backend Foundation (Этап 1)

**Дата:** 2026-12-09
**Исполнитель:** OpenCode
**Задача:** Этап 1 — фундамент backend (Go + PostgreSQL)
**Статус:** реализовано и проверено; commit/push не выполнялся

---

## 1. Что реализовано

Реализован технический фундамент backend Vera в каталоге `backend/`:

1. Go-модуль `github.com/PavelKunavin/Vera/backend`.
2. Базовая структура каталогов без пустых пакетов будущих модулей.
3. Конфигурация через переменные окружения с валидацией и безопасными
   значениями по умолчанию.
4. Подключение PostgreSQL через `pgxpool` с настройкой пула и `Ping`.
5. Механизм SQL-миграций с встроенными через `embed` файлами, служебной
   таблицей `schema_migrations`, транзакционным применением и advisory lock.
6. HTTP-сервер на стандартном `net/http`.
7. `GET /health/live` — жизнеспособность без обращения к БД.
8. `GET /health/ready` — готовность с проверкой БД и ограниченным timeout.
9. Корректное завершение по SIGINT/SIGTERM с graceful shutdown.
10. Unit-тесты и интеграционные тесты (пропускаются без тестовой БД).
11. `backend/README.md` с воспроизводимыми инструкциями для Termux.

Не реализовано (согласно границам этапа): аккаунты, авторизация, кинозалы,
участники и приглашения, каталог, платежи, лицензирование, просмотр и
синхронизация, чат, WebSocket, outbox, Redis/Kafka.

---

## 2. Созданные файлы

Все файлы новые; ранее в репозитории исходного кода Vera не было.

| Файл | Назначение |
|---|---|
| `backend/go.mod` | Модуль `github.com/PavelKunavin/Vera/backend`, Go 1.27.4 |
| `backend/go.sum` | Контрольные суммы зависимостей |
| `backend/cmd/vera-server/main.go` | Точка входа, сборка зависимостей, жизненный цикл |
| `backend/migrations/embed.go` | Встраивание SQL-миграций через `embed.FS` |
| `backend/migrations/000001_initial_schema.up.sql` | Первая миграция (без бизнес-таблиц) |
| `backend/internal/platform/config/config.go` | Загрузка и валидация конфигурации |
| `backend/internal/platform/config/config_test.go` | Unit-тесты конфигурации |
| `backend/internal/platform/database/database.go` | Создание пула `pgxpool` |
| `backend/internal/platform/migration/migration.go` | Применение миграций |
| `backend/internal/platform/migration/migration_test.go` | Unit-тесты парсинга/загрузки миграций |
| `backend/internal/platform/migration/integration_test.go` | Интеграционные тесты миграций |
| `backend/internal/platform/httpserver/httpserver.go` | HTTP-сервер и graceful shutdown |
| `backend/internal/health/health.go` | Обработчики `/health/live` и `/health/ready` |
| `backend/internal/health/health_test.go` | Unit-тесты health-обработчиков |
| `backend/internal/health/integration_test.go` | Интеграционный тест readiness с реальной БД |
| `backend/internal/platform/testdb/testdb.go` | Поиск тестовой БД для интеграционных тестов |
| `backend/internal/platform/testdb/schema.go` | Изолированная схема для интеграционных тестов |
| `backend/README.md` | Документация запуска в Termux |

## 3. Изменённые файлы

Изменённых файлов нет. Все изменения — только новые файлы в `backend/`.

Существующие документы (`PROJECT_VISION.md`, `AI/design/*`,
`AI/reports/VERA_ARCHITECTURE_ANALYSIS_SONNET.md`) не изменялись.
Каталог `.test/` не изменялся.

---

## 4. Архитектура и основные технические решения

### 4.1. Module path

Использован `github.com/PavelKunavin/Vera/backend` — соответствует remote
репозитория `https://github.com/PavelKunavin/Vera.git` и расположению
`backend/`. Случайный или фиктивный адрес не применялся.

### 4.2. Структура и границы

- `cmd/vera-server` — только точка входа и жизненный цикл.
- `internal/platform/*` — технические механизмы (config, database, migration,
  httpserver, testdb).
- `internal/health` — health-обработчики (не относится к `platform`, т.к. это
  отдельная функциональная область сервиса, а не общий механизм).
- Пакеты `utils`, `common`, `helpers` не создавались.
- Пакеты будущих бизнес-модулей не создавались.
- Глобальных изменяемых переменных для состояния приложения нет; зависимости
  передаются явно.
- ORM не используется. Использован `pgx/v5` (`pgxpool`).
- Логирование — стандартный `log/slog`.

### 4.3. Конфигурация

- Все параметры — из переменных окружения.
- Загрузка собирает **все** ошибки валидации и сообщает их одним списком.
- Обязательные: `VERA_DB_USER`, `VERA_DB_NAME`.
- Числовые параметры и длительности валидируются с понятными сообщениями.
- Пароль не попадает в логи: в логи выводится только `database.SafeSummary()`
  без пароля. DSN с паролем не логируется.
- Значения по умолчанию ориентированы на локальную разработку
  (`sslmode=disable`, `127.0.0.1:5432`). Для production среда задаёт свои
  значения; архитектура не предполагает одинаковых security-параметров.

### 4.4. PostgreSQL

- Пул создаётся функцией `database.Open` из конфигурации и возвращается
  вызывающему; глобальной переменной нет.
- Настраиваются `MaxConns`, `MinConns`, `ConnectTimeout`, время жизни и
  простоя соединения.
- Подключение проверяется через `Ping` с ограниченным контекстом.
- Пул закрывается в `defer` в `main`.
- Отдельное соединение на HTTP-запрос не открывается: `/health/ready`
  использует `Ping` пула.
- Пароль передаётся в pgx через построенный URI (URL-escaped), без ручной
  склейки строк.

### 4.5. Миграции

- Файлы `.up.sql` в `backend/migrations`, встроены в бинарник (`embed`).
- Имя = числовая версия + `_` + описание.
- Служебная таблица `schema_migrations(version, name, applied_at)` создаётся
  до применения миграций.
- Каждая миграция применяется в отдельной транзакции вместе с записью в
  `schema_migrations`; ошибка откатывает всю миграцию.
- Повторный запуск не применяет уже применённые миграции.
- Параллельный запуск сериализуется через `pg_advisory_lock` на отдельном
  соединении, удерживаемом на весь прогон.
- Ошибка миграции останавливает запуск с диагностикой и ненулевым кодом.
- Первая миграция `000001` намеренно **не создаёт** бизнес-таблиц и не
  включает расширений (на PostgreSQL 13+ `gen_random_uuid()` доступна без
  `pgcrypto`; включение расширений может требовать прав). Это первый реальный
  версионированный шаг, за которым последуют будущие миграции.

Обоснование advisory lock: это простой и надёжный механизм, штатно
поддерживаемый PostgreSQL, не требующий дополнительной инфраструктуры.

### 4.6. HTTP-сервер

- Стандартный `net/http` и `http.ServeMux` с method-based шаблонами
  (`GET /health/live`, `GET /health/ready`). Дополнительный роутер не
  добавлялся.
- Заданы `ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`.
- JSON-ответы с `Content-Type: application/json; charset=utf-8` и
  `Cache-Control: no-store`.
- `/health/live` — 200 без обращения к БД.
- `/health/ready` — 200 при доступной БД, 503 при недоступной; проверка БД
  ограничена `VERA_HTTP_READY_TIMEOUT` (по умолчанию 2s).
- Внутренние ошибки логируются через `slog`, но в HTTP-ответ не попадают —
  тело содержит только `{"status":"unavailable","details":"database is not available"}`.
- Middleware аутентификации, CORS и прочее не добавлялись.

### 4.7. Жизненный цикл

- Порядок: конфигурация → логирование → пул → Ping → миграции → HTTP.
- При ошибке на любом шаге процесс завершается с кодом 1; `log.Fatal` внутри
  компонентов не используется.
- При SIGINT/SIGTERM: логируется сигнал, вызывается `http.Server.Shutdown` с
  ограниченным таймаутом (`VERA_HTTP_SHUTDOWN_TIMEOUT`), затем закрывается
  пул через `defer`.
- Формат логов: текстовый в `VERA_ENV=development`, JSON в остальных средах.

---

## 5. Добавленные зависимости

| Зависимость | Тип | Причина |
|---|---|---|
| `github.com/jackc/pgx/v5` | прямая | Драйвер PostgreSQL и пул соединений (`pgxpool`), утверждён архитектурой |
| `github.com/jackc/pgpassfile` | косвенная | Зависимость pgx |
| `github.com/jackc/pgservicefile` | косвенная | Зависимость pgx |
| `github.com/jackc/puddle/v2` | косвенная | Пул соединений pgx |
| `golang.org/x/sync` | косвенная | Зависимость pgx |
| `golang.org/x/text` | косвенная | Зависимость pgx |

Прямая зависимость ровно одна. CGO не требуется (бинарник собирается с
`CGO_ENABLED=0`).

---

## 6. Команды тестирования

Все команды выполнялись из `backend/`:

```bash
gofmt -l .
go vet ./...
go test ./...
CGO_ENABLED=0 go build ./cmd/vera-server
go build ./cmd/vera-server
```

Интеграционные тесты:

```bash
VERA_TEST_DATABASE_URL='postgres://u0_a769@/vera_test?host=/data/data/com.termux/files/usr/tmp&sslmode=disable' \
  go test ./...
```

Примечание: в данном локальном окружении PostgreSQL принимает Unix-сокет с
`trust`-аутентификацией для пользователя `u0_a769`, поэтому DSN использует
сокет. Пароль роли `vera_test` по TCP недоступен, поэтому интеграционные тесты
запускались по сокету. Это не влияет на проверяемую логику.

---

## 7. Фактические результаты проверок

| Проверка | Команда | Результат |
|---|---|---|
| Форматирование | `gofmt -l .` | пусто (код отформатирован) |
| Статический анализ | `go vet ./...` | без замечаний |
| Unit-тесты (без БД) | `go test ./...` | `ok` (config, health, migration) |
| Интеграционные тесты (с БД) | `go test ./...` + DSN | `ok`, все тесты PASS |
| Сборка без CGO | `CGO_ENABLED=0 go build ./cmd/vera-server` | успешно |
| Сборка с CGO | `go build ./cmd/vera-server` | успешно |

Детали unit-тестов:

- `config`: значения по умолчанию, переопределения, отсутствие обязательных,
  нечисловые/некорректные значения, порядок min/max, недопустимый sslmode,
  неверная длительность, скрытие пароля в `SafeSummary`.
- `health`: 200 на `/health/live` даже при недоступной БД; 200/503 на
  `/health/ready`; таймаут медленной БД; отсутствие утечки внутренней ошибки;
  заголовок `Cache-Control`.
- `migration` (unit): парсинг версий, сортировка, пропуск `.down.sql`,
  дубликаты версий, пустой набор.

Детали интеграционных тестов (реальный PostgreSQL 18.7):

- применение миграций и повторный запуск без дублирования;
- откат неудачной миграции (нет таблицы, нет записи в `schema_migrations`);
- порядок применения миграций;
- `/health/ready` = 200 при доступной БД и 503 после закрытия пула.

---

## 8. Проверка работы PostgreSQL

Подтверждено практическим запуском сервера против PostgreSQL 18.7 в Termux:

- подключение по TCP с SCRAM-аутентификацией (роль `vera_smoke` с паролем)
  и по Unix-сокету (`trust`);
- создание пула, `Ping`, применение миграции;
- чтение `schema_migrations` после запуска;
- корректный отказ при недостатке прав (см. раздел 10, «Известные
  ограничения» — проверен путь ошибки миграции).

---

## 9. Проверка миграций

- Первый запуск на чистой БД: `applied migration version=1 name=000001_initial_schema.up.sql`,
  `migrations applied count=1`.
- Повторный запуск: `no pending migrations`; в `schema_migrations` одна строка.
- Интеграционные тесты подтверждают идемпотентность, откат при ошибке и
  порядок.

---

## 10. Проверка HTTP endpoints

```text
GET /health/live  -> HTTP/1.1 200 OK
                     {"status":"ok"}

GET /health/ready -> HTTP/1.1 200 OK (БД доступна)
                     {"status":"ok"}

GET /health/ready -> HTTP/1.1 503 Service Unavailable (БД остановлена)
                     {"status":"unavailable","details":"database is not available"}
```

Дополнительно проверено:

- неизвестный путь `GET /nope` → 404;
- `POST /health/live` → 405 `Allow: GET, HEAD`;
- `/health/live` остаётся 200 при остановленной PostgreSQL (не зависит от БД);
- `/health/ready` возвращается к 200 после восстановления PostgreSQL;
- тело ответа при недоступной БД не содержит внутренней ошибки (в логах —
  полная ошибка, в ответе — только общее сообщение).

---

## 11. Проверка graceful shutdown

Отправлен SIGTERM работающему серверу:

```text
level=INFO msg="shutdown signal received" signal=terminated
level=INFO msg="server stopped cleanly"
```

Процесс завершился в пределах таймаута (`exited after SIGTERM (OK)`).
При старте с ошибкой миграции процесс завершается с ненулевым кодом и
понятной диагностикой.

---

## 12. Известные ограничения и нерешённые проблемы

1. Бизнес-логика, API и WebSocket намеренно отсутствуют — это границы этапа.
2. Первая миграция не создаёт бизнес-схему (согласно требованию не угадывать
   модель данных).
3. Интеграционные тесты по умолчанию пропускаются без
   `VERA_TEST_DATABASE_URL` — это осознанное требование, а не скрытая ошибка.
4. Пароль тестовой роли `vera_test` по TCP в данной среде неизвестен; для
   проверки интеграционных тестов использован Unix-сокет. На реальную логику
   это не влияет.
5. Схема БД, REST-контракт и WS-протокол остаются неопределёнными — это
   открытые вопросы, отмеченные в `VERA_ARCHITECTURE_DECISION.md`.
6. Во время smoke-тестов временно создавались роль `vera_smoke` и база
   `vera_foundation_smoke`; после проверок они удалены, окружение возвращено в
   исходное состояние (в `pg_database` остались только `postgres`,
   `template0`, `template1`, `vera_test`).

---

## 13. Точный список изменений Git

`git status --porcelain --untracked-files=all -- backend/`:

```text
?? backend/README.md
?? backend/cmd/vera-server/main.go
?? backend/go.mod
?? backend/go.sum
?? backend/internal/health/health.go
?? backend/internal/health/health_test.go
?? backend/internal/health/integration_test.go
?? backend/internal/platform/config/config.go
?? backend/internal/platform/config/config_test.go
?? backend/internal/platform/database/database.go
?? backend/internal/platform/httpserver/httpserver.go
?? backend/internal/platform/migration/integration_test.go
?? backend/internal/platform/migration/migration.go
?? backend/internal/platform/migration/migration_test.go
?? backend/internal/platform/testdb/schema.go
?? backend/internal/platform/testdb/testdb.go
?? backend/migrations/000001_initial_schema.up.sql
?? backend/migrations/embed.go
```

Общий `git status --short` до реализации содержал ранее существовавшие
untracked-записи: `.test/`, `AI/design/VERA_ARCHITECTURE_DECISION.md`,
`AI/reports/`. Они не изменялись. `git add`, `git commit`, `git push` не
выполнялись.

---

## 14. Соответствие критериям завершения

| # | Критерий | Статус |
|---|---|---|
| 1 | Backend компилируется в Termux | да (`CGO_ENABLED=0` и CGO) |
| 2 | Unit-тесты проходят | да |
| 3 | `go vet` проходит | да |
| 4 | PostgreSQL подключается | да |
| 5 | Миграции применяются и не дублируются | да |
| 6 | Сервер запускается | да |
| 7 | `/health/live` → 200 | да |
| 8 | `/health/ready` отражает состояние БД | да (200/503) |
| 9 | Graceful shutdown работает | да |
| 10 | README воспроизводим | да |

Все критерии достигнуты. Commit и push не выполнялись.
