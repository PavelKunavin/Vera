# VERA — Catalog Duration Completion — отчёт

Дата: 2026-12-11
Область: backend (Go, модульный монолит, PostgreSQL)
Модуль: `github.com/PavelKunavin/Vera/backend`

## 1. Цель

Дать фильму достоверную длительность в каталоге (`duration_ms`), применять её в
Viewing при создании сеанса и при `Seek`, не выдумывать значения для старых
записей, и не создавать прямых межмодульных зависимостей через SQL/триггеры.

Итоговое правило распределения длительности:

- фильм → `catalog_contents.duration_ms` (миллисекунды, эта задача);
- эпизод → `catalog_episodes.duration_seconds` (как было; секунды, nullable, CHECK > 0).

Две длительности живут в разных таблицах и не конкурируют.

## 2. Что реализовано

### 2.1 Миграция `000013_catalog_duration.up.sql`

- `ALTER TABLE catalog_contents ADD COLUMN duration_ms bigint` — **nullable**, без
  backfill: существующие фильмы остаются с неизвестной длительностью, значения не
  выдумываются.
- `catalog_contents_duration_positive` — `duration_ms IS NULL OR duration_ms > 0`.
- `catalog_contents_duration_movie_only` — `duration_ms IS NULL OR content_type = 'movie'`
  (у сериала нет единой длительности).
- **Межмодульных триггеров нет.** Ранее добавленные триггеры
  `catalog_contents_duration_guard` / `catalog_episodes_duration_guard`, читавшие
  таблицы `viewing`, удалены (см. раздел 4 — выбранная семантика).

### 2.2 Каталог (модель и публичный API)

- `catalog.Content.DurationMS *int64`.
- `catalog.Content.PlayableDurationMS() (int64, bool)` — возвращает длительность
  только для фильма и только если она положительна; для сериала/`nil`/неположительной
  — `false`. Длительность никогда не берётся у эпизода.
- `store.go`: `contentColumns` и `scanContent` включают `duration_ms`.
- `catalog/httpapi`: `contentResponse.DurationMS *int64 json:"durationMs,omitempty"`,
  заполняется в `contentToResponse`. Поле присутствует у фильма с известной
  длительностью, отсутствует у сериала и у фильма с `NULL`.

### 2.3 Viewing (создание сеанса и граница `Seek`)

- `CreateSession`: сеанс допускается только если выбранный элемент имеет
  **известную положительную** длительность:
  - фильм → `PlayableDurationMS()` записи контента;
  - эпизод → длительность выбранного эпизода (`duration_seconds` → мс);
  - «весь сериал» без эпизода → длительности нет → отказ (`ErrContentUnavailable`);
  - фильм с `NULL` / эпизод с `NULL` → отказ (`ErrContentUnavailable`).
  Помощник: `selectionDurationKnown` (`playback.go`).
- `validatePosition` (`playback_service.go`): при каждом `Seek` резолвит границу
  через публичный интерфейс каталога (`GetEpisode`/`GetContent`) и **отклоняет**
  позицию при неизвестной длительности (не обходит проверку). Новая функция
  `contentDurationMS` выбирает ровно подходящую длительность: эпизод → эпизод,
  иначе → фильм. `Seek` по-прежнему требует `position_ms >= 0` и `<= duration_ms`;
  позиция ровно на границе допускается.
- Идемпотентность playback не изменена: ключи, ревизии, outbox-события как были.

### 2.4 Тесты

Каталог (`internal/catalog`, новый файл `duration_integration_test.go`):

- `TestContentMovieDurationRoundTrip` — длительность фильма проходит round-trip.
- `TestContentMovieWithoutDurationIsUnknown` — фильм без длительности → unknown.
- `TestContentSeriesHasNoSingleDuration` — сериал без единой длительности.
- `TestListContentsCarriesMovieDuration` — длительность в списочном ответе.
- `TestConstraintDurationPositiveAndMovieOnly` — 0, отрицательная, длительность у
  сериала отклоняются БД.
- `TestDurationUpdateIsPlainMetadataChange` — правка/очистка длительности — это
  обычная запись метаданных, без побочных эффектов в каталоге.

В дополнение `durationMs` проверяется в HTTP-тестах каталога (unit и integration).

Viewing (`internal/viewing`):

- `TestCreateSessionMovieWithoutDurationDenied` — фильм без длительности не
  допускается.
- `TestCreateSessionEpisodeWithoutDurationDenied` — эпизод без длительности не
  допускается.
- `TestCreateSessionWholeSeriesDenied` — сеанс «весь сериал» не допускается.
- `TestSeekMovieDurationBound` — граница фильма: ровно на границе — ок, за
  границей — `ErrPlaybackPositionInvalid`, возврат к началу — ок.
- `TestSeekBeyondDurationRejected` — эпизод: за границей отклоняется, ровно на
  границе — ок.
- `TestDurationChangeDoesNotResetPlaybackState` — **ключевой тест семантики**:
  уменьшение `duration_ms` не меняет сохранённые `position_ms`/`revision`;
  следующий `Seek` за новую границу отклоняется, в пределах — принимается.

Обновлены счётчики миграций (`want 12` → `13`) в тестах viewing/billing/chat/
licensing. Тестовые помощники `newContent`/`insertContent*` теперь создают фильмы
с длительностью (и позволяют явно передать `NULL`).

## 3. Файлы изменены/созданы

- `backend/migrations/000013_catalog_duration.up.sql` — **создан** (без триггеров).
- `backend/internal/catalog/catalog.go` — `DurationMS`, `PlayableDurationMS`.
- `backend/internal/catalog/store.go` — колонка/скан `duration_ms`.
- `backend/internal/catalog/httpapi/handlers.go` — `durationMs` в ответе.
- `backend/internal/catalog/httpapi/httpapi_test.go` — проверка `durationMs`.
- `backend/internal/catalog/httpapi/integration_test.go` — `durationMs` в модели/БД.
- `backend/internal/catalog/service_integration_test.go` — helper с длительностью.
- `backend/internal/catalog/duration_integration_test.go` — **создан**.
- `backend/internal/catalog/integrity_integration_test.go` — helper `insertContent`
  делегирует с `nil` длительностью (правка вызова).
- `backend/internal/viewing/service.go` — проверка длительности при создании.
- `backend/internal/viewing/playback_service.go` — `validatePosition`,
  `contentDurationMS`.
- `backend/internal/viewing/playback.go` — `playableDurationMS` (импорт catalog),
  `selectionDurationKnown`.
- `backend/internal/viewing/playback_integration_test.go` — новые тесты границы и
  семантики смены длительности.
- `backend/internal/viewing/service_integration_test.go` — helpers + тесты
  неизвестной длительности, счётчик миграций.
- `backend/internal/{billing,chat,licensing}/service_integration_test.go` —
  счётчик миграций 13.
- `backend/README.md` — структура миграций, `durationMs`, семантика смены
  длительности.
- `AI/reports/VERA_CATALOG_DURATION_COMPLETION_REPORT.md` — **создан** (этот файл).

## 4. Утверждённая семантика длительности и playback state

По решению пользователя (вариант 2) удалены оба межмодульных триггера и их тесты.
Зафиксированы правила:

1. Catalog отвечает только за достоверность и хранение длительности контента.
2. Изменение длительности в Catalog не изменяет автоматически `position_ms`,
   `revision` или другие поля сохранённого playback state.
3. Viewing при каждой новой команде `Seek` проверяет позицию относительно
   **актуальной** длительности выбранного контента.
4. Если длительность уменьшилась и сохранённая позиция теперь превышает её, позиция
   не сбрасывается и `revision` из-за изменения Catalog не меняется.
5. При следующем `Seek` сервер проверяет новую границу и отклоняет недопустимую
   позицию.
6. Существующее состояние воспроизведения не повреждается изменением метаданных
   каталога.
7. Новых прямых межмодульных зависимостей через SQL, триггеры или чтение чужих
   таблиц нет.

Проверка (7): в `internal/viewing` нет SQL по таблицам `catalog_*` (только в
тестах); в `migrations/000013` нет чтения таблиц `viewing` и нет триггеров.

## 5. Принятые решения и допущения

- Единица: фильм — миллисекунды (`duration_ms`), эпизод — секунды
  (`duration_seconds`), преобразуются в мс на границе (`playableDurationMS`).
- `duration_ms` может быть `NULL` = «неизвестно»; backfill не делается.
- Сеанс допускается к просмотру только при известной положительной длительности —
  так граница `Seek` всегда известна и не обходится.
- Правка длительности — это метаданные; согласованность обеспечивается тем, что
  Viewing пере-проверяет границу при каждом `Seek`, а не БД-триггером.
- Единственный потребитель длительности — `viewing`; он читает её только через
  публичный интерфейс каталога и не хранит у себя.

## 6. Что осталось невыполненным

- Сеансы «весь сериал» без выбора эпизода теперь не допускаются к просмотру
  (у сериала нет единой длительности). Отдельного продуктового механизма для них
  не вводилось — это соответствует рамкам задачи.
- Публичного API наполнения каталога по-прежнему нет; длительность проставляется
  SQL/tooling (вне области задачи).

## 7. Запущенные проверки

- `gofmt -l .` — чисто.
- `go vet ./...` — без замечаний.
- `go build ./...` — успешно.
- `CGO_ENABLED=0 go build ./cmd/vera-server` — успешно.
- `go test -count=1 ./internal/catalog/... ./internal/viewing/...` — ok.
- `go test -count=1 ./...` с `VERA_TEST_DATABASE_URL` (PostgreSQL, `vera_test`) —
  все пакеты ok.
- Миграция `000013` применена вручную на чистую схему в существующей тестовой БД:
  колонка `duration_ms bigint NULL`, два CHECK-ограничения, триггеров `0`.

## 8. Не запускавшиеся проверки

- `go test -race` — не поддерживается на android/arm64; как проверка гонок не
  заявляется.

## 9. Git

Коммиты, push, reset, checkout, clean не выполнялись. Всё остаётся
незакоммиченным.
