# Vera — Отчёт о реализации модуля Licensing

**Дата:** 2026-12-10
**Исполнитель:** OpenCode
**Задача:** Реализовать `backend/internal/licensing` как самостоятельный модуль управления правами на использование контента
**Статус:** реализовано и проверено; commit/push не выполнялся

---

## 1. Реализованная функциональность

Модуль лицензирования описывает, разрешено ли использовать конкретную запись
каталога для совместного удалённого просмотра, и на каких условиях. Это
внутренний сервисный модуль: публичных HTTP-эндпоинтов нет.

Реализовано:

- лицензия, привязанная к записи Catalog (далее — к контенту), со статусами
  `draft`, `active`, `suspended`, `revoked`;
- версионируемые условия («terms»): разрешён ли совместный просмотр, максимум
  зрителей, максимальная длительность сеанса, окно действия, список территорий;
- версионирование с неизменяемостью активированных версий и сохранением старой
  истории;
- проверка доступности (`CheckAvailability`) с типизированными результатами;
- получение снимка условий (`TermsSnapshot`) для будущего модуля Viewing;
- внутренний сервисный API: создание/чтение лицензий, создание/активация версий
  условий, смена статуса, проверка доступности, получение версии условий,
  получение снимка.

Сознательно **не реализованы** (согласно заданию): интеграции с реальными
правообладателями, загрузка/хранение юридических документов, электронное
подписание, расчёт revenue share, платежи и возвраты, DRM, выдача видеопотоков,
административный UI, `ViewingSession`, автоматическое продление лицензий, сложная
система договорных исключений. Модуль не подключён к Viewing и Billing (их ещё
нет) и не выдаёт playback URL, токены или разрешения на воспроизведение клиенту.

---

## 2. Структура модуля

```text
backend/internal/licensing/
├── licensing.go                    # доменные типы, статусы, AvailabilityOutcome, sentinel-ошибки
├── errors.go                       # isUUID, валидация ссылок/территорий, классификация ошибок БД
├── store.go                        # SQL-запросы; загрузка данных для проверки в одной транзакции
├── service.go                      # use cases и правила проверки доступности
└── licensing_test.go               # unit-тесты (без БД)
   service_integration_test.go     # интеграционные тесты (реальный PostgreSQL)
```

Соблюдены границы модулей: `licensing` владеет только своими таблицами,
ссылается на `catalog_contents` через внешний ключ и никогда не пишет в таблицы
Catalog. Бизнес-логика не размещена в `platform`. Новых зависимостей нет:
используются только `pgx` и стандартная библиотека.

---

## 3. Модель лицензий и версионирования

### 3.1. Сущности

**License** — право на использование одной записи каталога от одного
правообладателя по одному договору:
`ID, ContentID, Licensor, ContractRef, Status, CreatedAt`.

**TermsVersion** — одна версия условий лицензии:
`ID, LicenseID, Version, AllowsGroupViewing, MaxViewers,
MaxSessionDurationSeconds, ValidFrom, ValidUntil, CreatedAt, ActivatedAt,
Territories`.

**TermsSnapshot** — неизменяемый снимок условий, действовавших на момент
времени для территории. Создаётся только из активированной (а значит, полной)
версии. Хранится будущим модулем Viewing рядом с сеансом; сам модуль хранилище
снимков не реализует.

### 3.2. Версионирование и целостность

- Изменение условий создаёт **новую** версию; существующие версии не
  редактируются.
- Активированная версия **неизменяема**: это обеспечивают триггеры уровня БД, а
  не только код сервиса.
- Старые версии сохраняются; `ListTermsVersions` возвращает всю историю.
- По активированной версии можно определить, что действовало в конкретный
  момент (`ValidFrom`/`ValidUntil` + `ActivatedAt`).
- Изменение текущих условий не может незаметно изменить уже созданный сеанс,
  потому что Viewing будет хранить `TermsSnapshot`, а не ссылаться на «живые»
  условия.

---

## 4. Схема БД (миграция `000005_licensing.up.sql`)

Применяется существующим migration runner (только `.up.sql`, как принято в
проекте). Down-файл **намеренно не создан**: runner поддерживает только
`.up.sql` и явно документирует отсутствие down-миграций, поэтому «соответствующий
down-файл» некуда и незачем добавлять.

### 4.1. `licenses`

| Поле | Тип | Ограничения |
|---|---|---|
| `id` | `uuid` | PK, `DEFAULT gen_random_uuid()` |
| `content_id` | `uuid` | `NOT NULL REFERENCES catalog_contents(id) ON DELETE RESTRICT` |
| `licensor` | `text` | `NOT NULL`, `CHECK length 1..200` |
| `contract_ref` | `text` | `NOT NULL`, `CHECK length 1..200` |
| `status` | `text` | `CHECK IN ('draft','active','suspended','revoked')`, `DEFAULT 'draft'` |
| `created_at` | `timestamptz` | `NOT NULL DEFAULT now()` |

Индекс: `licenses_content_idx (content_id)` — основной запрос проверки
доступности.

### 4.2. `license_terms_versions`

| Поле | Тип | Ограничения |
|---|---|---|
| `id` | `uuid` | PK |
| `license_id` | `uuid` | `NOT NULL REFERENCES licenses(id) ON DELETE CASCADE` |
| `version` | `integer` | `CHECK > 0`, `UNIQUE (license_id, version)` |
| `allows_group_viewing` | `boolean` | nullable |
| `max_viewers` | `integer` | nullable, `CHECK >= 1` |
| `max_session_duration_seconds` | `integer` | nullable, `CHECK >= 1` |
| `valid_from` | `timestamptz` | nullable |
| `valid_until` | `timestamptz` | nullable, `CHECK valid_until > valid_from` |
| `created_at` | `timestamptz` | `NOT NULL DEFAULT now()` |
| `activated_at` | `timestamptz` | nullable |

Ключевое ограничение — **полнота активированной версии**:
`CHECK (activated_at IS NULL OR (allows_group_viewing IS NOT NULL AND max_viewers
IS NOT NULL AND max_session_duration_seconds IS NOT NULL AND valid_from IS NOT
NULL AND (valid_until IS NULL OR valid_until > valid_from)))`. Благодаря этому
неполная версия физически не может быть активирована, и fail-open невозможен на
уровне хранилища.

Индексы: `(license_id, version)` для истории; частичный
`(license_id) WHERE activated_at IS NOT NULL` для поиска действующих версий.

### 4.3. `license_terms_territories`

| Поле | Тип | Ограничения |
|---|---|---|
| `terms_id` | `uuid` | `NOT NULL REFERENCES license_terms_versions(id) ON DELETE CASCADE` |
| `country_code` | `text` | `CHECK ~ '^[A-Z]{2}$'` (ISO 3166-1 alpha-2, верхний регистр) |

PK `(terms_id, country_code)` — уникальность территории внутри версии.
Несколько территорий на одну версию поддерживаются естественным образом.

### 4.4. Защита неизменяемости активированных версий

- Триггер `license_terms_immutable_guard` (BEFORE UPDATE на
  `license_terms_versions`) отклоняет любое изменение строки, которая уже была
  активирована.
- Триггер `license_terms_territories_guard` (BEFORE INSERT/UPDATE/DELETE на
  `license_terms_territories`) отклоняет изменение территорий активированной
  версии. При каскадном удалении лицензии родительская строка версии уже
  удалена, поэтому проверка «не найдено» пропускает каскад.
- Отложенный constraint-триггер `license_terms_assert_territories` (AFTER
  INSERT/UPDATE на `license_terms_versions`, `DEFERRABLE INITIALLY DEFERRED`)
  требует, чтобы у активированной версии была хотя бы одна территория. Проверка
  на COMMIT позволяет вставить территории, а затем активировать версию, но
  отклоняет активацию без территорий.

### 4.5. Политика удаления (объяснение)

Выбрана политика **RESTRICT** для связи лицензии с контентом:
`licenses.content_id → catalog_contents(id) ON DELETE RESTRICT`.

- Удаление контента, у которого есть лицензия, **запрещено**. Бесхозная
  лицензия возникнуть не может.
- Удаление лицензии освобождает контент; при этом каскадно удаляются её версии
  условий и (через них) территории.
- Альтернатива `CASCADE` означала бы, что удаление строки каталога молча стирает
  юридически значимые условия — это опаснее. `SET NULL` невозможен, так как
  лицензия обязана быть привязана к контенту. `RESTRICT` выбран как наиболее
  безопасный и явный: сначала нужно осознанно удалить или изменить лицензию.

---

## 5. Правила проверки доступности

`CheckAvailability(ctx, CheckRequest)` возвращает `Decision`; ошибка
возвращается только при некорректном вводе (плохой UUID, пустая/неверная
территория, нулевое время, отрицательные счётчики). Любой отказ — это
`Decision{Allowed:false, Outcome:...}`, а не ошибка.

Порядок оценки (намеренно фиксированный, чтобы результат был детерминированным):

1. **Нет лицензий** для контента → `no_license`.
2. **Ни одна лицензия не активна** → `license_revoked` / `license_suspended` /
   `license_draft` (детерминированный приоритет при нескольких статусах).
3. **Нет активированных версий условий** у активных лицензий →
   `no_active_terms`.
4. **Территория**: ни одна версия не покрывает запрошенную территорию →
   `territory_not_allowed`.
5. **Окно действия**: `valid_from > At` → `not_yet_valid`; `valid_until <= At` →
   `expired`.
6. **Неоднозначность**: если применимо более одной активированной версии →
   `ambiguous`. Это решается **до** проверки разрешающих условий, поэтому
   проверка не может «выбрать» более мягкую из конкурирующих версий.
7. Пер-использование, в порядке приоритета причины: `allows_group_viewing` =
   false → `group_viewing_denied`; `ViewerCount > MaxViewers` →
   `too_many_viewers`; `SessionDurationSeconds > MaxSessionDurationSeconds` →
   `duration_exceeded`.
8. Всё пройдено → `allowed` + `TermsSnapshot`.

Принципы:

- **Fail-closed.** Неизвестные/неполные условия не трактуются как разрешение:
  неполная версия отфильтровывается и никогда не авторизует (есть отдельный
  тест). Активация неполной версии невозможна (CHECK + сервисная валидация).
- **Без произвольного выбора.** Несколько применимых версий → `ambiguous`, не
  «первая подходящая».
- **Разделение причин.** Отсутствие лицензии, отсутствие group viewing,
  территория, сроки, зрители, длительность, приостановка и отзыв, неоднозначность
  — разные типизированные результаты.
- **Детерминированность времени.** `At` обязателен; проверка никогда не зависит
  от неявного «сейчас».

### 5.1. Формат TermsSnapshot

```go
type TermsSnapshot struct {
    LicenseID                 string
    ContentID                 string
    TermsVersionID            string
    Version                   int
    AllowsGroupViewing        bool
    MaxViewers                int
    MaxSessionDurationSeconds int
    ValidFrom                 time.Time
    ValidUntil                *time.Time
    Territories               []string
    EffectiveAt               time.Time
}
```

Снимок создаётся из активированной (полной) версии, поэтому все поля
конкретны. `Territories` копируется, чтобы снимок не разделял память с
источником. `SnapshotTerms` из неактивированной версии возвращает
`ErrNoApplicableTerms`; `CheckAvailability` кладёт снимок в `Decision` при
разрешении.

---

## 6. Публичные Go-интерфейсы

Пакет `licensing`, тип `*Service`:

```go
CreateLicense(ctx, LicenseParams) (License, error)
GetLicense(ctx, id) (License, error)
SetStatus(ctx, licenseID, Status) (License, error)
CreateTermsVersion(ctx, licenseID, TermsParams) (TermsVersion, error)
GetTermsVersion(ctx, id) (TermsVersion, error)
ListTermsVersions(ctx, licenseID) ([]TermsVersion, error)
ActivateTermsVersion(ctx, id) (TermsVersion, error)
CheckAvailability(ctx, CheckRequest) (Decision, error)
SnapshotTerms(ctx, termsVersionID, at) (TermsSnapshot, error)
```

Sentinel-ошибки: `ErrNotFound`, `ErrInvalidInput`, `ErrTermsIncomplete`,
`ErrLicenseRevoked`, `ErrNoApplicableTerms`, `ErrAmbiguousTerms`.

Типизированные результаты: `AvailabilityOutcome` с константами `allowed`,
`no_license`, `license_draft`, `license_suspended`, `license_revoked`,
`no_active_terms`, `not_yet_valid`, `expired`, `territory_not_allowed`,
`group_viewing_denied`, `too_many_viewers`, `duration_exceeded`, `ambiguous`.

`ErrAmbiguousTerms` и `OutcomeAmbiguous` предусмотрены оба: проверка
использует outcome, а прямой вызов снимка по неоднозначной ситуации может
использовать sentinel.

---

## 7. Изменённые и новые файлы

**Новые:**

```text
backend/migrations/000005_licensing.up.sql
backend/internal/licensing/licensing.go
backend/internal/licensing/errors.go
backend/internal/licensing/store.go
backend/internal/licensing/service.go
backend/internal/licensing/licensing_test.go
backend/internal/licensing/service_integration_test.go
AI/reports/VERA_LICENSING_IMPLEMENTATION_REPORT.md
```

**Изменённые:** нет. Модули Identity, CinemaRoom, Catalog, их API и миграции
`000001`–`000004`, `main.go`, `config`, `go.mod`/`go.sum` — не менялись.
Модуль не подключён к серверу (нет потребителя и нет публичных эндпоинтов),
поэтому `main.go` не требует изменений. Новых зависимостей нет.

---

## 8. Результаты тестирования и сборки

Окружение: Termux, Android, `android/arm64`, Go 1.27.4, PostgreSQL 18.7.

| Проверка | Команда | Результат |
|---|---|---|
| Форматирование | `gofmt -l .` | пусто |
| Статический анализ | `go vet ./...` | без замечаний |
| Unit-тесты | `go test ./internal/licensing/` | `ok` |
| Интеграционные | `VERA_TEST_DATABASE_URL=... go test -count=1 ./internal/licensing/` | `ok` |
| Полный набор | `VERA_TEST_DATABASE_URL=... go test -count=1 ./...` | `ok` по всем пакетам |
| Сборка без CGO | `CGO_ENABLED=0 go build ./cmd/vera-server` | успешно |

Полный прогон (все пакеты, включая licensing):

```text
ok  .../internal/catalog
ok  .../internal/catalog/httpapi
ok  .../internal/cinemaroom
ok  .../internal/cinemaroom/httpapi
ok  .../internal/health
ok  .../internal/identity
ok  .../internal/identity/httpapi
ok  .../internal/licensing
ok  .../internal/platform/config
ok  .../internal/platform/migration
```

### 8.1. Покрытие обязательных сценариев (1–16)

| № | Сценарий | Тест |
|---|---|---|
| 1 | Создание лицензии в draft | `TestCreateLicenseIsDraft`, `TestCreateLicenseRejectsInvalidInput`, `TestCreateLicenseUnknownContentFails` |
| 2 | Активация корректной версии | `TestActivateCompleteTermsVersion` |
| 3 | Запрет активации неполных условий | `TestActivateIncompleteTermsRefused` (5 подслучаев) |
| 4 | Запрет изменения активированной версии | `TestActivatedVersionCannotBeModified` |
| 5 | Новая версия без изменения старой | `TestNewVersionDoesNotChangeOld` |
| 6 | Проверка действующей лицензии | `TestCheckAvailabilityAllowed` |
| 7 | Разрешение и запрет group viewing | `TestCheckAvailabilityAllowed`, `TestCheckGroupViewingDenied` |
| 8 | Проверка территории | `TestCheckTerritory` |
| 9 | Начало и окончание действия | `TestCheckValidityWindow` |
| 10 | Максимальное количество зрителей | `TestCheckViewerLimit` |
| 11 | Максимальная длительность сеанса | `TestCheckDurationLimit` |
| 12 | Приостановка и отзыв | `TestSuspendAndRevoke` |
| 13 | Отсутствие подходящей лицензии | `TestCheckNoLicense`, `TestCheckDraftLicenseDenied` |
| 14 | Неоднозначность нескольких лицензий | `TestCheckAmbiguousDenied`, `TestEvaluateAvailabilityAmbiguityIsNotFailOpen` |
| 15 | Корректный TermsSnapshot | `TestSnapshotTerms`, `TestSnapshotRequiresActivatedTerms` |
| 16 | Сохранение старых версий | `TestOldVersionsPreserved` |

Дополнительно: политика удаления (`TestDeletingLicensedContentIsBlocked`,
`TestDeletingLicenseCascades`), валидация ввода, некорректный UUID, применение
всех пяти миграций (`TestAllMigrationsApply`).

**Unit (без БД):** типы и статусы, `isUUID`, нормализация/валидация территорий и
ссылок, все ветви `evaluateAvailability` (включая fail-closed для неполной версии
и приоритет неоднозначности над разрешением).

### 8.2. Smoke-тест запущенного сервера

Собран и запущен `vera-server` против свежей БД. Все **пять** миграций
применились чисто и по порядку (`000001`…`000005`, включая новую
`000005_licensing.up.sql`). Проверено:

| Проверка | Результат |
|---|---|
| Таблицы `licenses`, `license_terms_versions`, `license_terms_territories` созданы | да |
| `GET /health/ready` | `200` |
| `GET /catalog` | `200` (прежний API не затронут) |
| `GET /licenses` | `404` (публичного эндпоинта нет, как требуется) |

Smoke-БД, роль и временные файлы удалены после проверки.

### 8.3. Ограничение проверок

- `go test -race` не поддерживается на `android/arm64`; гонки данным
  инструментом не проверялись. Конкурентные сценарии, критичные для модуля
  (номер версии под блокировкой строки, смена статуса под блокировкой), покрыты
  логикой и транзакциями, но не race-детектором.
- Интеграционные тесты запускались по Unix-сокету (`trust`); это не влияет на
  проверяемую логику.

---

## 9. Соответствие ограничениям задачи

| Ограничение | Статус |
|---|---|
| Изучены design-документы и существующие модули | выполнено |
| Не переписывать принятые модули | выполнено (ничего не менялось) |
| Go + PostgreSQL + pgx, ручной SQL | выполнено |
| Миграции через существующий runner | выполнено (`000005`) |
| Модуль владеет своими таблицами | выполнено |
| Нет бизнес-логики в `platform` | выполнено |
| Без ORM/новых зависимостей/абстракций | выполнено |
| Catalog — владелец каталожных данных | выполнено (только FK-ссылка, не запись) |
| Нет публичных HTTP-эндпоинтов лицензий | выполнено (проверено `404`) |
| Внутренний сервисный API | выполнено |
| Нет подключения к Viewing/Billing | выполнено |
| Не выдавать playback URL/токены | выполнено |
| Unique номера версии в рамках лицензии | выполнено (БД + сервис) |
| Unique территории внутри версии | выполнено (PK) |
| Ограничения дат | выполнено (`valid_until > valid_from`) |
| Индексы для действующих лицензий | выполнено |
| Защита неизменяемости активированных версий | выполнено (триггеры БД) |
| Политика удаления объяснена | выполнено (раздел 4.5) |
| Commit/push не выполнялись | выполнено |

---

## 10. Известные ограничения и нерешённые вопросы

1. **Административного API/UI нет.** Наполнение лицензиями возможно только через
   внутренний сервис или SQL. Механизм управления договорами не утверждён.
2. **Снимок не хранится.** `TermsSnapshot` только формируется; сохранение —
   ответственность будущего Viewing.
3. **Проверка доступности не учитывает пользователя/сеанс.** Она отвечает на
   вопрос «разрешено ли такое использование контента», а не «разрешено ли
   конкретному пользователю прямо сейчас»; последнее — за Viewing/Billing.
4. **Revenue share намеренно не закреплён в схеме.** Бизнес-модель отмечает его
   как предварительный; поля в БД не добавлены.
5. **Территория и время задаёт вызывающий.** Откуда берётся территория сеанса
   (геолокация, выбор пользователя, настройка кинозала) и как определяется момент
   проверки — открытый продуктовый вопрос (см. `VERA_ARCHITECTURE_DECISION.md`,
   §13, п. 8–9).
6. **Неоднозначность возвращается как отдельный результат.** Продуктовое правило
   выбора между несколькими лицензиями (например, приоритет по договору) не
   определено; сейчас это осознанный отказ, а не выбор.
7. **Коды стран не сверяются со справочником ISO.** Проверяется форма
   (`^[A-Z]{2}$`), а не фактическая назначенность кода.
8. **Матрицы территорий — «разрешено, если есть код».** Семантики «запрещённые
   территории»/исключения нет, так как сложная система исключений вне области
   задачи.
9. **Периоды доступности не пересекаются специально не валидируются.**
   Допускаются несколько активированных версий с разными окнами; их
   одновременная применимость приводит к `ambiguous`. Автоматическое
   «разрешение конфликтов» не реализовано.
