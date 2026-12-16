# Vera — Отчёт о реализации Billing HTTP API

**Дата:** 2026-12-11
**Задача:** Реализовать HTTP API симулятора оплаты, чтобы Android-клиент мог пройти сценарий «создать сеанс → создать платёж → симулировать успех → подтвердить → ready → active → playback»; закрыть находки F1/F2 из `AI/reports/VERA_FINAL_BACKEND_INTEGRATION_AUDIT.md`.
**Статус:** реализовано и проверено; commit/push не выполнялся.

---

## 1. Что реализовано

Новый HTTP-адаптер `backend/internal/billing/httpapi` публикует **уже
существующие** операции модуля `billing` наружу. Новых бизнес-правил,
новых таблиц и новых зависимостей не добавлено: адаптер только транслирует
JSON ↔ `billing.Service`, проверяет права и маппит sentinel-ошибки сервиса в
стабильные HTTP-статусы и единый конверт ошибок.

Ключевые свойства:

- `billing` — **симулятор оплаты**, а не платёжная система: реальные деньги не
  двигаются, платёжный провайдер не вызывается, номера карт/CVV/банковские
  данные и настоящие платёжные токены не принимаются и не хранятся. Адаптер
  публикует лишь результат продуктовой логики.
- Плательщик всегда берётся из аутентифицированного аккаунта (`identity`),
  никогда из тела запроса.
- Доступ проверяется на уровне бизнес-операции, а не только в middleware.
- Клиент **не может** задать произвольный статус платежа: наружу выведены
  только явные операции симуляции, которые проходят машину состояний сервиса и
  guard-триггеры БД (миграция `000006`).

### Маршруты (все требуют `Authorization: Bearer <token>`)

| Метод | Путь | Назначение |
|---|---|---|
| POST | `/payments` | Создать платёж для сеанса (обязателен `Idempotency-Key`) |
| GET | `/payments/{payment_id}` | Прочитать платёж |
| GET | `/payments/{payment_id}/attempts` | История попыток платежа |
| POST | `/payments/{payment_id}/simulate/success` | Симулировать успех (обязателен `Idempotency-Key`) |
| POST | `/payments/{payment_id}/simulate/failure` | Симулировать отклонение (обязателен `Idempotency-Key`) |
| POST | `/payments/{payment_id}/simulate/cancel` | Отменить платёж (обязателен `Idempotency-Key`) |
| POST | `/payments/{payment_id}/simulate/refund` | Вернуть оплаченный платёж (обязателен `Idempotency-Key`) |

Маршруты зарегистрированы в `cmd/vera-server/main.go` рядом с адаптерами
identity/cinemaroom/catalog/viewing; порядок создания соблюдён — `billinghttp`
создаётся после `viewing`, потому что адаптер использует публичный интерфейс
`viewing` только для авторизации плательщика.

---

## 2. Изменённые и новые файлы

| Файл | Изменение |
|---|---|
| `backend/internal/billing/httpapi/httpapi.go` | **новый** — интерфейсы-потребители (`Billing`, `ViewingSessions`, `Authenticator`), `Router`, `RegisterRoutes`, `requireAuth`, единый конверт ошибок, `decodeJSON`/`decodeOptionalJSON`, `bearerToken`, `idempotencyKey` |
| `backend/internal/billing/httpapi/handlers.go` | **новый** — типы запроса/ответа и хендлеры create/get/attempts/simulate-*, проверка принадлежности платежа, маппинг ошибок сервиса |
| `backend/internal/billing/httpapi/httpapi_test.go` | **новый** — unit-тесты на фейках (без БД) |
| `backend/internal/billing/httpapi/integration_test.go` | **новый** — интеграционные тесты на реальном PostgreSQL через полный HTTP-стек |
| `backend/cmd/vera-server/main.go` | подключён `billinghttp` (создание роутера и регистрация на mux) |
| `backend/README.md` | добавлен раздел «Billing API (тестовая оплата)», скорректированы утверждения «billing — внутренний, без HTTP API» |

Модуль `billing` (`billing.go`, `service.go`, `store.go`, `errors.go`) и его
тесты **не изменялись**: вся новая логика — в отдельном пакете-адаптере.

---

## 3. Почему потребовались изменения

Аудит `VERA_FINAL_BACKEND_INTEGRATION_AUDIT.md` зафиксировал (F1/F2, P1), что
клиент может привязать к сеансу уже существующий платёж и подтвердить его, но
не может **создать** платёж и **отметить его оплаченным** по REST: операции
`CreatePayment`/`SimulateSuccess`/… были доступны только как Go-методы.
Из-за этого сценарий C («создать и оплатить сеанс») не был достижим сквозным
путём из Android. HTTP-адаптер закрывает именно этот разрыв, не меняя модель
платежа и не добавляя платёжного провайдера.

---

## 4. Принятые решения и допущения

1. **Плательщик = аутентифицированный аккаунт.** При создании платежа
   `payerId` не принимается из тела; он берётся из `Authenticate`.
2. **Авторизация создания платежа через `viewing`.** Перед созданием адаптер
   вызывает `viewing.Service.GetSession(accountID, sessionID)` (публичный
   интерфейс модуля). Если сеанс не существует или не виден вызывающему — `404
   not_found` (существование сеанса не раскрывается). Если сеанс виден, но
   вызывающий не организатор — `403 forbidden`. Это согласовано с правилом,
   которое `viewing` применяет при привязке платежа (плательщик обязан быть
   организатором), поэтому «висячий» платёж, который всё равно нельзя привязать,
   не создаётся.
   - Модуль `billing` при этом **остаётся независим от `viewing`**: адаптер
     объявляет интерфейс `ViewingSessions` у себя (в потребителе) и компонует
     два модуля. Отдельный пакет `httpapi` — не часть ядра `billing`.
3. **Владение платёжём при чтении/попытках/симуляции.** Доступ разрешён только
   `payment.PayerID == accountID`. Чужой платёж и несуществующий неразличимы:
   оба дают `404 not_found` (факт существования платежа не раскрывается).
4. **Идемпотентность.** Для всех пишущих операций обязателен заголовок
   `Idempotency-Key`; при отсутствии — `400 invalid_idempotency_key`. Повтор с
   тем же ключом и параметрами возвращает исходный результат (`replayed: true`);
   при создании первый успех — `201`, повтор — `200`. Тот же ключ с другими
   параметрами — `409 idempotency_conflict`. Идемпотентность реализована
   существующим сервисом/БД (`payment_idempotency`), адаптер лишь прокидывает
   ключ.
5. **Только явные переходы.** Вместо клиентского поля `status` — отдельные
   под-ресурсы `simulate/{success|failure|cancel|refund}`. Произвольная запись
   статуса невозможна: и сервис, и БД-guard отвергают нелегальные переходы
   (`409 invalid_transition`).
6. **Тело ошибок не раскрывает внутренности.** Единый конверт
   `{"error":{"code","message"}}` с фиксированными сообщениями; внутренние
   ошибки логируются, наружу отдаётся `internal_error`.
7. **Лимит тела запроса** — `http.MaxBytesReader` 4 KiB (как в identity/viewing);
   `DisallowUnknownFields` отклоняет лишние поля.
8. **Схема БД не менялась**, зависимости не добавлялись, публичный Licensing API
   не вводился, реальный провайдер не реализовывался.

---

## 5. Контракт API

### 5.1 POST /payments

Запрос:

```json
{ "viewingSessionId": "uuid", "amountMinor": 599, "currency": "USD" }
```

`amountMinor` — целое положительное (младшие единицы валюты); `currency` —
три заглавные буквы. Требуется заголовок `Idempotency-Key`.

Успех (`201`, повтор — `200`):

```json
{
  "payment": {
    "id": "uuid", "payerId": "uuid", "viewingSessionId": "uuid",
    "amountMinor": 599, "currency": "USD", "status": "pending",
    "createdAt": "2026-01-02T03:04:05Z", "updatedAt": "2026-01-02T03:04:05Z"
  },
  "replayed": false
}
```

### 5.2 GET /payments/{payment_id}

Тело — объект `payment` (как выше); `paidAt` присутствует начиная с оплаты.
Только плательщик, иначе `404`.

### 5.3 GET /payments/{payment_id}/attempts

```json
{ "attempts": [ { "id": "uuid", "paymentId": "uuid", "attemptNumber": 1,
  "result": "succeeded", "createdAt": "2026-01-02T03:04:05Z" } ] }
```

`result` ∈ `succeeded|failed|cancelled|refunded`; `failureReason` — только у
неуспешной попытки. Только плательщик, иначе `404`.

### 5.4 POST /payments/{payment_id}/simulate/{success|failure|cancel|refund}

Успех (`200`):

```json
{ "payment": { "...": "..." },
  "attempt": { "id": "uuid", "paymentId": "uuid", "attemptNumber": 2,
               "result": "succeeded", "createdAt": "2026-01-02T03:05:00Z" },
  "replayed": false }
```

`attempt` отсутствует при повторе с тем же ключом (`replayed: true`).
`failure` принимает необязательное тело
`{ "failureReason": "card declined (simulated)" }` (≤ 500 символов, не-секретное).

### 5.5 Коды ошибок

`invalid_json`(400), `request_too_large`(413), `invalid_idempotency_key`(400),
`invalid_input`(400), `unauthorized`(401), `forbidden`(403), `not_found`(404),
`invalid_transition`(409), `idempotency_conflict`(409), `internal_error`(500).

---

## 6. Связь с Viewing

Граница остаётся односторонней: `viewing` и раньше зависел от `billing`
(через публичный интерфейс), теперь HTTP-адаптер `billing` использует `viewing`
для авторизации плательщика. Цикла нет, потому что зависимость адаптера —
на уровне нового пакета `billing/httpapi` (потребитель), а не ядра `billing`.
Бизнес-процесс оплаты не менялся: `viewing` по-прежнему читает статус из
`billing` при `confirm` и не доверяет клиенту.

---

## 7. Тесты

### 7.1 Unit-тесты (`httpapi_test.go`, фейки, без БД)

- `TestCreatePaymentSuccess`, `...ReplayReturnsOK`, `...RequiresAuth`,
  `...RequiresIdempotencyKey`, `...ForbiddenForNonOrganizer`, `...SessionNotFound`,
  `...InvalidInput`, `...IdempotencyConflict`.
- `TestGetPaymentSuccess`, `...OfAnotherPayerIsNotFound`, `...NotFound`.
- `TestListAttemptsSuccess`, `...EmptyIsJSONArray`, `...OfAnotherPayerIsNotFound`.
- `TestSimulateSuccess`, `...FailureWithReason`, `...Cancel`, `...Refund`,
  `...InvalidTransitionConflict`, `...ReplayHasNoAttempt`,
  `...RequiresIdempotencyKey`, `...AnotherPayerIsNotFound`.
- `TestInternalErrorIsNotLeaked`, `TestInvalidTokenUnauthorized`.

### 7.2 Интеграционные тесты (`integration_test.go`, реальный PostgreSQL, полный HTTP-стек)

В одном изолированном, миграционно-актуальном схеме поднимаются реальные
адаптеры identity/cinemaroom/viewing/billing; данные каталога/лицензий
засеиваются через реальные сервисы (`catalog` — read-only по HTTP, `licensing`
— без HTTP API), как в viewing-интеграционных тестах.

- `TestHTTPFullPaymentAndStartFlow` — сквозной успешный сценарий:
  register → create room → create ViewingSession → `POST /payments` →
  `GET /payments/{id}` → `simulate/success` → `GET .../attempts` →
  `viewing link payment` → `payment/confirm` (`ready`) → `start` (`active`) →
  `GET .../playback` доступен.
- `TestHTTPUnpaidPaymentCannotStart` — старт без оплаты отклоняется
  (`409 payment_not_paid`).
- `TestHTTPPaymentOfAnotherPayerHidden` — чужой платёж невидим при чтении и
  симуляции (`404`).
- `TestHTTPNonOrganizerCannotCreatePayment` — участник зала, не организатор,
  не может создать платёж (`403`).
- `TestHTTPPaymentCreationIdempotent` — повтор с тем же ключом, конфликт
  параметров, конкурентные повторы.
- `TestHTTPRefundFlow` — возврат оплаченного платежа.
- `TestHTTPPaymentRequiresAuth` — все маршруты требуют токен.
- `TestHTTPConcurrentPaymentCreation` — параллельные создания с одним ключом
  дают один платёж (без дублей).

---

## 8. Выполненные проверки

Запущено в `backend/`:

```bash
gofmt -l .        # пусто (форматирование чистое)
go vet ./...      # чисто
go build ./...    # успешно
VERA_TEST_DATABASE_URL='postgres://u0_a769@/vera_test?host=/data/data/com.termux/files/usr/tmp&sslmode=disable' \
  go test -count=1 ./...
```

Результат полного прогона: **все пакеты зелёные**, в том числе
`internal/billing` и `internal/billing/httpapi`.

> `go test -race` **не запускался**: на android/arm64 он неподдерживаем и не
> выдаётся за проверку отсутствия гонок. Гонки на создании платежа
> покрываются интеграционным тестом конкурентных повторов и гарантией
> `ON CONFLICT`/unique-индекса в БД.

---

## 9. Что осталось невыполненным / вне области

- Лицензирование (`licensing`) по-прежнему **без HTTP API** (это отдельное
  продуктовое решение; F2 в части лицензий не закрывается этим адаптером).
- Запись в `catalog` не добавлялась (каталог остаётся read-only; seed данных
  для стенда — вне этого задания).
- Новых бизнес-возможностей оплаты (провайдеры, карты, webhooks, комиссии,
  налоги, revenue sharing, admin/seed UI) не добавлялось.

---

## 10. Известные ограничения

- Это **внутренний тестовый симулятор**: API пригоден для сквозного клиентского
  сценария и демонстраций, но не является платёжным каналом и не должно
  использоваться для реальных расчётов.
- Цена не связана с каталогом/лицензией: `amountMinor` задаёт вызывающий (в
  текущей модели цена сеанса публично не выражается — отмечено в аудите).
- Плательщик жёстко ограничен организатором сеанса (как и в существующем
  правиле связывания платежа в `viewing`); оплата «за другого» этим API не
  предусмотрена.
