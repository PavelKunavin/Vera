# Vera — Отчёт о реализации: CinemaRoom (кинозалы)

**Дата:** 2026-12-10
**Исполнитель:** OpenCode
**Задача:** Модуль `cinemaroom` — создание кинозалов, участники, приглашения, вступление, выход
**Статус:** реализовано и проверено; commit/push не выполнялся

---

## 1. Что реализовано

Первый продуктовый backend-модуль Vera — постоянные кинозалы:

1. Создание кинозала авторизованным пользователем; создатель становится
   владельцем и автоматически добавляется в участники одной транзакцией.
2. Список кинозалов текущего пользователя (только те, где он состоит) с ролью.
3. Получение кинозала участником: кинозал + список участников и их роли.
4. Создание приглашения владельцем: криптографически случайный код
   (`crypto/rand`, 32 байта, base64url), в БД хранится только SHA-256 хеш,
   срок действия по умолчанию 7 дней.
5. Вступление по приглашению: проверка существования, срока действия и отзыва,
   добавление обычным участником, идемпотентно, защищено от гонок.
6. Выход из кинозала участником; владельцу выход запрещён; повторный выход
   идемпотентен.

Кинозал и сеанс просмотра остаются разными сущностями: сеансы, чат, просмотр и
realtime не реализованы. Модуль `identity` не переписывался, новые зависимости
не добавлялись, ORM не использовался.

---

## 2. Структура нового модуля

```
backend/internal/cinemaroom/
├── cinemaroom.go          # доменные типы, Role, Config, sentinel-ошибки, валидация имени
├── invite.go              # генерация кода приглашения (crypto/rand) и его SHA-256 хеш
├── store.go               # SQL модуля (не экспортируется), транзакции
├── service.go             # прикладные сценарии (use cases)
├── invite_test.go         # unit-тесты кода приглашения и валидации имени
├── service_integration_test.go  # интеграционные тесты на реальном PostgreSQL
└── httpapi/
    ├── httpapi.go         # Router, интерфейсы CinemaRooms и Authenticator, JSON-обёртки
    ├── rooms.go           # обработчики, коды ошибок
    ├── httpapi_test.go    # unit-тесты (fake-сервис)
    └── integration_test.go # HTTP end-to-end с реальной БД и реальной авторизацией
```

Разделение ответственности повторяет модуль `identity`:

- **доменная логика** — типы и правила в `cinemaroom.go`, `invite.go`;
- **хранение данных** — неэкспортируемый `store` в `store.go`;
- **прикладные сценарии** — `Service` в `service.go`;
- **HTTP API** — отдельный пакет `httpapi`.

Публичная поверхность модуля — `Service`, `Config`, `Role`, `Room`, `Member`,
`RoomSummary`, `RoomDetails`, `Invite`, `CreatedInvite` и sentinel-ошибки.
Структура `store` и функции генерации/хеширования приглашений не экспортируются,
поэтому другие модули не могут обратиться к таблицам напрямую.

---

## 3. Схема БД и миграция

Миграция: `backend/migrations/000003_cinemaroom.up.sql` (добавляется к
встроенному набору через существующий `embed` и применяется автоматически при
старте). Down-файл не создавался: текущая система миграций поддерживает только
`.up.sql` и откаты не реализует.

### cinema_rooms

| Колонка | Тип | Примечание |
|---|---|---|
| `id` | `uuid` | PK, `DEFAULT gen_random_uuid()` |
| `name` | `text` | `NOT NULL`, CHECK длины 1..100 |
| `owner_id` | `uuid` | `NOT NULL`, FK → `accounts(id)` `ON DELETE CASCADE` |
| `created_at` | `timestamptz` | `NOT NULL DEFAULT now()` |

Индекс: `cinema_rooms_owner_idx (owner_id)`.

### cinema_room_members

| Колонка | Тип | Примечание |
|---|---|---|
| `room_id` | `uuid` | FK → `cinema_rooms(id)` `ON DELETE CASCADE` |
| `account_id` | `uuid` | FK → `accounts(id)` `ON DELETE CASCADE` |
| `role` | `text` | `NOT NULL`, CHECK `role IN ('owner','member')` |
| `created_at` | `timestamptz` | `NOT NULL DEFAULT now()` |

Первичный ключ `(room_id, account_id)` запрещает дубликаты участника.
Индекс `cinema_room_members_account_idx (account_id)` — для списка кинозалов.

### cinema_room_invites

| Колонка | Тип | Примечание |
|---|---|---|
| `id` | `uuid` | PK, `DEFAULT gen_random_uuid()` |
| `room_id` | `uuid` | FK → `cinema_rooms(id)` `ON DELETE CASCADE` |
| `code_hash` | `text` | `NOT NULL`, хранится только хеш кода |
| `created_by` | `uuid` | FK → `accounts(id)` `ON DELETE CASCADE` |
| `created_at` | `timestamptz` | `NOT NULL DEFAULT now()` |
| `expires_at` | `timestamptz` | `NOT NULL` |
| `revoked_at` | `timestamptz` | nullable |

Уникальный индекс `cinema_room_invites_code_hash_key (code_hash)` — код
разрешается ровно в одно приглашение. Индекс `..._room_idx (room_id)`.

Целостность: каскадное удаление аккаунта удаляет его кинозалы, членства и
приглашения; `cinemaroom` ссылается на `accounts` только внешними ключами и
никогда не пишет в таблицы Identity.

---

## 4. Реализованные HTTP-маршруты

| Метод | Путь | Доступ | Успех |
|---|---|---|---|
| `POST` | `/cinema-rooms` | авторизованный | `201` |
| `GET` | `/cinema-rooms` | авторизованный | `200` |
| `GET` | `/cinema-rooms/{room_id}` | участник | `200` |
| `POST` | `/cinema-rooms/{room_id}/invites` | владелец | `201` |
| `POST` | `/cinema-room-invites/join` | авторизованный | `200` |
| `DELETE` | `/cinema-rooms/{room_id}/membership` | участник (не владелец) | `204` |

Формат JSON и конверт ошибок `{"error":{"code":"...","message":"..."}}`
повторяют Identity API. Использован тот же `http.ServeMux` с method-паттернами
и `PathValue`. Тело запроса ограничено 4 КиБ, неизвестные поля отклоняются.

Коды ошибок: `invalid_name` (400), `invalid_code` (400), `unauthorized` (401),
`not_found` (404), `invalid_invite` (404), `forbidden` (403),
`owner_cannot_leave` (409), `invalid_json` (400), `request_too_large` (413),
`internal_error` (500).

---

## 5. Механизм авторизации и проверки прав

- Второй механизм авторизации не создавался. HTTP-адаптер `cinemaroom`
  принимает интерфейс `Authenticator`, которому соответствует
  `identity.Service`. Тот же экземпляр identity-сервиса передаётся в
  `cinemaroomhttp.New(...)` в `main.go`, поэтому проверка сессий единая.
- Все маршруты обёрнуты в `requireAuth`: отсутствующий, некорректный, истёкший
  или отозванный токен → `401`. Идентификатор пользователя берётся только из
  результата аутентификации.
- Членство и роль проверяются на сервере в SQL:
  - чтение кинозала и список участников — только для участников;
  - создание приглашения — только для владельца (`role = 'owner'`);
  - выход — роль проверяется в транзакции с `FOR UPDATE`.
- Не-участник получает `404 not_found` так же, как для несуществующего
  кинозала: факт существования закрытого кинозала посторонним не раскрывается.

---

## 6. Принятые технические решения и допущения

1. **Следование стилю `identity`.** Слои (домен / store / service / httpapi),
   неэкспортируемый `store`, узкие интерфейсы на стороне потребителя,
   sentinel-ошибки и маппинг их в HTTP — как в уже принятом модуле.
2. **Коды приглашений.** 32 случайных байта из `crypto/rand`, base64url; в БД
   только SHA-256 хеш. Хеш берётся от самой строки кода (как и у session-токена
   identity), чтобы проверка хешировала присланное значение напрямую.
   Последовательные числа и предсказуемые идентификаторы не используются.
3. **Срок приглашения.** По умолчанию 7 дней — одна константа
   `DefaultInviteTTL` и переменная `VERA_CINEMAROOM_INVITE_TTL`; сложной системы
   управления приглашениями нет.
4. **Атомарность.** Создание кинозала и владельца — одна транзакция. Вступление
   по приглашению — транзакция с блокировкой строки приглашения `FOR UPDATE`;
   вставка членства через `ON CONFLICT (room_id, account_id) DO NOTHING`
   делает повторное вступление идемпотентным и защищает от дублей при гонках.
5. **Роль при повторном вступлении.** Если приглашение не помешало уже
   существующему участнику присоединиться, роль сохраняется (`ON CONFLICT DO
   NOTHING`), то есть владелец, вступивший по приглашению, остаётся владельцем.
6. **Одинаковые ответы для чужих кинозалов.** `ErrNotFound` покрывает и
   «нет кинозала», и «нет членства» — намеренно.
7. **Идемпотентный выход.** Повторный выход = успех; выход владельца —
   `ErrOwnerCannotLeave` и `409`. Передача владения не реализована.
8. **UUID.** Тип `uuid` PostgreSQL; `pgx/v5` преобразует его в/из `string` и
   `time.Time`. Отдельная зависимость для UUID не добавлялась.
9. **Без ORM и без новых зависимостей.** Только существующий `pgx/v5`.

Допущения:

- Идентификаторы кинозала и приглашения — UUID (как у аккаунтов/сессий); код
  приглашения — отдельная случайная строка, не идентификатор.
- Название кинозала ограничено 100 символами (совпадает с CHECK в БД).
- «owner» и «member» — единственные роли на этом этапе.

---

## 7. Результаты всех тестов и сборок

Окружение: Termux, Android ARM64, Go 1.27.4, PostgreSQL 18.7. Интеграционные
тесты выполнялись по Unix-сокету:
`VERA_TEST_DATABASE_URL="postgres://vera_test@/vera_test?host=/data/data/com.termux/files/usr/tmp"`.

| Проверка | Команда | Результат |
|---|---|---|
| Форматирование | `gofmt -l .` | пусто |
| Статический анализ | `go vet ./...` | без замечаний |
| Unit-тесты (без БД) | `go test -count=1 ./...` | `ok` по всем пакетам |
| Интеграционные тесты | `VERA_TEST_DATABASE_URL=... go test -count=1 ./...` | `ok` по всем пакетам |
| Сборка без CGO | `CGO_ENABLED=0 go build ./...` | успешно |
| Сборка с CGO | `go build ./...` | успешно |

### Unit-тесты `cinemaroom`

- `TestNewInviteCodeIsRandomAndHashed` — PASS
- `TestNewInviteCodeIsUnique` — PASS (1000 различных кодов)
- `TestInviteCodeHasEnoughEntropy` — PASS (≥32 символа)
- `TestHashInviteCodeIsStable` — PASS
- `TestValidateName` — PASS (trim, пустое, пробелы, границы длины)
- `TestConfigDefaults` — PASS

### Интеграционные тесты `cinemaroom` (реальный PostgreSQL)

- `TestCreateRoomAddsOwnerAsMember` — PASS
- `TestCreateRoomRejectsInvalidName` — PASS
- `TestCreateRoomIsAtomic` — PASS (ошибка → ни кинозала, ни участника)
- `TestListRoomsReturnsOnlyMemberships` — PASS
- `TestListRoomsEmpty` — PASS (пустой не-nil срез)
- `TestGetRoomByMember` — PASS
- `TestGetRoomRejectsOutsider` — PASS (чужой и несуществующий неразличимы)
- `TestCreateInviteByOwner` — PASS
- `TestCreateInviteForbiddenForMember` — PASS
- `TestJoinByInviteSucceeds` — PASS
- `TestJoinByInviteRejectsWrongCode` — PASS
- `TestJoinByInviteRejectsExpiredInvite` — PASS
- `TestJoinByInviteRejectsRevokedInvite` — PASS
- `TestJoinByInviteTwiceIsIdempotent` — PASS
- `TestJoinByInviteConcurrently` — PASS (ровно одна запись из 8 попыток)
- `TestLeaveRoomAsMember` — PASS
- `TestLeaveRoomRejectsOwner` — PASS
- `TestLeaveRoomIsIdempotent` — PASS
- `TestInviteCodeIsStoredOnlyAsHash` — PASS

### Unit-тесты `cinemaroom/httpapi` (fake-сервис)

- `TestCreateRoomSuccess`, `TestCreateRoomInvalidName`,
  `TestCreateRoomRequiresAuth` — PASS
- `TestListRoomsSuccess`, `TestListRoomsEmptyIsJSONArray` — PASS
- `TestGetRoomNotFoundForOutsider` — PASS
- `TestCreateInviteForbiddenForMember`,
  `TestCreateInviteSuccessReturnsCode` — PASS
- `TestJoinByInviteRejectsEmptyCode`, `TestJoinByInviteInvalidInvite` — PASS
- `TestLeaveRoomOwnerConflict`, `TestLeaveRoomSuccess` — PASS
- `TestInternalErrorIsNotLeaked`, `TestInvalidTokenUnauthorized` — PASS

### Интеграционные HTTP-тесты `cinemaroom/httpapi` (HTTP поверх реальной БД)

- `TestHTTPCreateListGetRoomFlow` — PASS
- `TestHTTPInviteJoinLeaveFlow` — PASS (404 для постороннего, join, повторный
  join, выход, повторный 404)
- `TestHTTPMemberCannotCreateInvite` — PASS (403 для участника)
- `TestHTTPOwnerCannotLeave` — PASS (409)
- `TestHTTPRejectsBadAndExpiredInvites` — PASS (404 для неверного и
  просроченного кода, 200 для повторного вступления)
- `TestHTTPUnauthorizedAccess` — PASS (401 без/с неверным токеном)

### Smoke-тест запущенного сервера

Сервер собран (`CGO_ENABLED=0`) и запущен против свежей БД; при старте
применены три миграции (`000001_initial_schema`, `000002_identity`,
`000003_cinemaroom`). Через `curl` проверено:

| Сценарий | Результат |
|---|---|
| Создание кинозала (имя с пробелами) | `201`, имя нормализовано в `Cozy Cinema` |
| Список кинозалов владельца | `200`, роль `owner` |
| Кинозал не-участником | `404` |
| Создание приглашения владельцем | `201`, выдан код |
| Вступление по коду | `200 joined:true` |
| Повторное вступление | `200 joined:false` (идемпотентно) |
| Получение кинозала участником | `200`, 2 участника (`owner`, `member`) |
| Приглашение участником | `403` |
| Выход участника | `204` |
| Выход владельца | `409` |
| Неверный код | `404` |
| Запрос без токена | `401` |

Проверка содержимого БД после smoke-теста:

- `cinema_room_invites.code_hash` — 64 hex-символа; совпадений с открытым кодом
  в БД — 0; открытый код в логах сервера — 0 вхождений.
- После выхода участника в `cinema_room_members` остаётся только владелец.

### Ограничение проверок

- `go test -race` не поддерживается на `android/arm64`
  (`-race is not supported on android/arm64`), поэтому проверка гонок данным
  инструментом не выполнялась. Конкурентность вступления проверена
  интеграционным тестом с параллельными горутинами и транзакцией `FOR UPDATE`.
- Интеграционные тесты запускались по Unix-сокету (роль `vera_test`), а не по
  TCP: пароль роли в среде недоступен. Это не влияет на проверяемую логику.

---

## 8. Ограничения и известные проблемы

1. Передача владения кинозалом, смена ролей и удаление кинозала не
   реализованы. Поэтому владелец не может покинуть кинозал.
2. Нет отзыва приглашений через API и нет фоновой очистки истёкших
   приглашений: поле `revoked_at` предусмотрено, но используется только в
   проверке. Очистку стоит добавить отдельной задачей.
3. Нет пагинации списка кинозалов и участников — по границам этапа.
4. Не реализованы чат, WebSocket, просмотр, синхронизация, каталог,
   лицензирование, оплата, подписки — согласно ограничениям задачи.
5. Rate limiting и аудит не добавлены (нет готового фундамента).

Возможные следующие шаги (не реализовывались): передача владения, управление
ролями, отзыв/очистка приглашений, пагинация.

---

## 9. Полный список изменённых и новых файлов

Новые файлы:

```text
backend/migrations/000003_cinemaroom.up.sql
backend/internal/cinemaroom/cinemaroom.go
backend/internal/cinemaroom/invite.go
backend/internal/cinemaroom/store.go
backend/internal/cinemaroom/service.go
backend/internal/cinemaroom/invite_test.go
backend/internal/cinemaroom/service_integration_test.go
backend/internal/cinemaroom/httpapi/httpapi.go
backend/internal/cinemaroom/httpapi/rooms.go
backend/internal/cinemaroom/httpapi/httpapi_test.go
backend/internal/cinemaroom/httpapi/integration_test.go
```

Изменённые существующие файлы (минимально, только для подключения модуля):

```text
backend/cmd/vera-server/main.go                    # создание cinemaroom.Service и подключение роутера
backend/internal/platform/config/config.go         # секция CinemaRoom и VERA_CINEMAROOM_INVITE_TTL
backend/internal/platform/config/config_test.go    # очистка новой переменной и проверки defaults/validation
backend/README.md                                  # раздел CinemaRoom API и новая переменная окружения
```

Созданные отчёты:

```text
AI/reports/VERA_CINEMAROOM_IMPLEMENTATION_REPORT.md
```

### Изменения существующих файлов Identity и инфраструктуры

- **Модуль `identity` не изменялся.** Его код, API и таблицы не переписаны; для
  авторизации cinemaroom повторно используется тот же `identity.Service` через
  интерфейс `Authenticator`. Новый механизм авторизации не создавался.
- **`httpserver` не изменялся**: интерфейс `Router` и вариативный список
  роутеров уже существовали, поэтому `cinemaroomRouter` добавляется как ещё
  один `Router` без правок платформы.
- Изменения инфраструктуры ограничены `config` (одна новая настройка) и
  `main.go` (сборка модуля). Health-логика и существующие Identity API не
  затронуты.

`git add`, `commit`, `push` не выполнялись. Untracked-записи из предыдущего
этапа (`.test/`, `AI/design/VERA_ARCHITECTURE_DECISION.md`, `AI/reports/`,
`backend/`) не коммитились.
