# Vera — отчёт по задаче «Каталог + администрирование + Viewing/Billing»

**Дата:** 2026-12-14
**Статус:** реализовано; backend-набор зелёный (0 падений); Android JVM-тесты 152/152; debug APK собран.
Commit/push не выполнялся; Git reset/checkout/clean не выполнялись; `.test/android-compose` не изменялся.

> **Обновление 2026-12-14:** разделы этого отчёта о «реальном воспроизведении видео»,
> «медиа-хостинге» и дефектах 1/2/3 устарели. См. актуальный
> `AI/reports/VERA_MEDIA_PLAYBACK_FIXES_REPORT.md` (медиа, воспроизведение, исправления).

---

## 1. Что реализовано

Сквозной функционал «каталог фильмов + администрирование + просмотр (Viewing) с оплатой»
поверх существующего backend, без переписывания CinemaRoom и авторизации.

### 1.1 Backend

1. **Роли аккаунтов (admin).** Отдельная расширяемая модель ролей аккаунта: `user`/`admin`.
   - Миграция `000014_accounts_role.up.sql`.
   - `identity.go`: тип роли; `store.go`: колонка `role` в `accountsColumns`, метод
     `promoteToAdminByEmail`; `service.go`: `PromoteToAdmin`.
   - `httpapi/auth.go`: поле `role` в `accountResponse`.
   - **Админ выдаётся только доверенным способом** — через bootstrap-настройку, не через
     публичную регистрацию.

2. **Bootstrap администратора из конфигурации.** `config.go`: `Identity.BootstrapAdminEmails`,
   переменная окружения `VERA_IDENTITY_BOOTSTRAP_ADMIN_EMAILS` (парсинг `commaSeparated`).
   В `cmd/vera-server/main.go` — цикл повышения перечисленных email до admin при старте.

3. **Административные операции каталога.** Новые файлы `catalog.go`, `film.go`, изменения
   `store.go`, `httpapi/httpapi.go`, `httpapi/admin_handlers.go`; маршруты `/admin/catalog/films`:
   создание, редактирование, публикация/скрытие фильма, постер, длительность, описание,
   видео-источник, привязка версии лицензионных условий. **Логика `licensing` не дублируется**;
   добавлен `CheckAvailabilityAnyTerritory`.
   - Миграции: `000016_catalog_video_source.up.sql`, `000017_catalog_license_binding.up.sql`
     (nullable `catalog_contents.license_terms_version_id uuid`, reference-only, без FK).

4. **Выбор фильма в комнате (selection).**
   - Миграция `000015_cinemaroom_selection.up.sql`.
   - `cinemaroom.go` / `store.go`: `setSelection` под `FOR UPDATE`, увеличение `selectionVersion`,
     запись outbox-события `content_selected`; `service.go`: `SetSelection`,
     `SetSessionActivity`, `SetSelectionCollaborators`.
   - `httpapi/rooms.go` + маршрут `PUT /cinema-rooms/{room_id}/selection`,
     тело `{"contentId": <id>|null}`.
   - **Заморозка выбора (включая очистку) на время активной сессии** — через
     `viewing.HasActiveSession`/`hasActiveSession`.
   - Realtime-вещание в существующий канал `room:{roomID}` событием `content_selected`.

5. **Платёжный контракт (billing simulator).** Существующий HTTP-контракт `/payments`
   (idempotency-key, `simulate/{success|failure|cancel|refund}`, attempts) уже покрыт
   интеграционным тестом сценария `TestHTTPFullPaymentAndStartFlow`
   (create session → create payment → get payment → simulate success → link → confirm → start).
   Новых изменений биллинга не требовалось.

### 1.2 Android

1. **Роль пользователя в auth.** `feature/auth/domain/UserRole.kt` (`User`/`Admin`/`Unknown`,
   `isAdmin`); `User` получил `role` + `isAdmin`; `AccountDto.role`; маппинг в
   `HttpAuthRemoteDataSource.toDomain`.

2. **Каталог (публичный + административный).**
   - DTO `core/network/dto/CatalogDtos.kt`.
   - domain: `ContentType`, `CatalogItem` (`isPlayable`), `CatalogError`, `CatalogResult`,
     `CatalogRepository`, `FilmStatus`, `AdminFilm`, `FilmDraft`, `AdminCatalogRepository`.
   - data: `CatalogRemoteDataSource`, `HttpCatalogRemoteDataSource`, `CatalogErrorMapping`,
     `DefaultCatalogRepository`, `DefaultAdminCatalogRepository`.
   - presentation: `CatalogUiState`, `CatalogErrorMessages`, `CatalogViewModel`,
     `AdminCatalogUiState` (`FilmFormState` + `FilmList`/`Editor`), `AdminCatalogViewModel`,
     экраны `CatalogScreen`, `AdminFilmListScreen`, `FilmEditorScreen`, рут-композаблы
     `CatalogRoot`, `AdminCatalogRoot`.

3. **CinemaRoom: выбор фильма + realtime.**
   - domain `CinemaRoom.kt` переписан (`RoomRole`, `RoomSelection`, `CinemaRoomSummary`+selection,
     `CinemaRoomDetails`+selection); добавлены `RoomSelectionUpdate`, `RoomRealtimeSignal`.
   - data: `DefaultCinemaRoomRepository` +`setSelection` +`roomSignals` (optional ctor
     `realtimeSource`), `HttpCinemaRoomRemoteDataSource` +`setSelection`, `RoomRealtimeSource`,
     `HttpRoomRealtimeSource`.
   - presentation: `CinemaRoomUiState.kt` переписан (`RoomDetailsState` с selection/`currentUserId`/
     `isPicking`/`isSettingSelection`/`selectionError`); `CinemaRoomViewModel` переписан
     (применение realtime-обновления только при более новом `version`, перезапрос комнаты при
     (ре)подключении, `startPicking`/`cancelPicking`/`selectContent`/`refreshRoom`);
     `RoomDetailsScreen` с секцией выбора; `RoomListScreen` + опциональная кнопка «Manage films».

4. **Realtime-клиент (новый `core/realtime`).** `RealtimeClient` (интерфейс), чистый
   `RealtimeProtocol` (парсер кадров), `OkHttpRealtimeClient` (переиспользует общий `HttpClient`,
   bearer в заголовке `Authorization`, ограниченный backoff 1s/2s/5s/10s/30s, эмитит `Connected`
   на каждом (ре)подключении). `HttpClient` получил `headers`-параметр в `newRequest` и
   `openWebSocket`.

5. **Viewing + Billing (одноэкранный сценарий).**
   - DTO `core/network/dto/ViewingDtos.kt` (сверены с backend).
   - domain: `ViewingSession` (+`SessionStatus`/`SessionLicense`/`SessionParticipant`),
     `Payment` (+`PaymentStatus`), `ViewingError`, `ViewingResult`, `ViewingRepository`.
   - data: `ViewingRemoteDataSource`, `HttpViewingRemoteDataSource`, `DefaultViewingRepository`.
   - presentation: `WatchStep`, `ViewingUiState`, `ViewingErrorMessages`, `ViewingViewModel`
     (сценарий create → create payment → simulate success → link → confirm → start, **стабильные
     idempotency-ключи на попытку**, повтор не дублирует платёж), `ViewingScreen`, `ViewingRoot`.

6. **Композиционный корень и навигация.**
   - `VeraApplication`: `catalogRepository`, `adminCatalogRepository`, `viewingRepository`,
     `realtimeClient`, `roomRealtimeSource`; `DefaultCinemaRoomRepository` получает realtime-источник.
   - `MainActivity`: фабрики для `AdminCatalogViewModel`/`CatalogViewModel`/`ViewingViewModel`.
   - `VeraApp` + новый `SignedInScreen`: комнаты — домашний пункт; раздел админа виден только при
     `user.isAdmin`; пикер каталога — оверлей над комнатой; экран просмотра заменяет экран комнаты.

---

## 2. Изменённые/созданные файлы

### Backend (изменено/создано)
- Миграции: `000014_accounts_role.up.sql`, `000015_cinemaroom_selection.up.sql`,
  `000016_catalog_video_source.up.sql`, `000017_catalog_license_binding.up.sql`.
- `internal/identity/{identity.go,store.go,service.go}`, `internal/identity/httpapi/auth.go`.
- `internal/platform/config/config.go`.
- `internal/catalog/{catalog.go,film.go,store.go}`, `internal/catalog/httpapi/{httpapi.go,admin_handlers.go}`.
- `internal/cinemaroom/{cinemaroom.go,store.go,service.go}`, `internal/cinemaroom/httpapi/rooms.go`.
- `internal/licensing/*` (`CheckAvailabilityAnyTerritory`).
- `internal/viewing/*` (`HasActiveSession`/`hasActiveSession`).
- `cmd/vera-server/main.go` (wiring + bootstrap admin).
- Тесты: `internal/catalog/...`, `internal/cinemaroom/...`, `internal/viewing/...`,
  `internal/identity/...`, `internal/platform/config/...`.

### Android (создано/изменено)
- `core/network/dto/{CatalogDtos.kt, ViewingDtos.kt}`, `core/network/HttpClient.kt` (headers/WS).
- `core/realtime/{RealtimeClient.kt, RealtimeProtocol.kt, OkHttpRealtimeClient.kt}`.
- `feature/auth/domain/{User.kt, UserRole.kt}`, `feature/auth/data/HttpAuthRemoteDataSource.kt`.
- `feature/catalog/{domain,data,presentation}/...` (полный набор).
- `feature/cinemaroom/{domain,data,presentation}/...` (selection + realtime + UI).
- `feature/viewing/{domain,data,presentation}/...` (полный набор).
- `app/{VeraApplication.kt, MainActivity.kt, VeraApp.kt, SignedInScreen.kt}`.
- Тесты (JVM): `core/realtime/RealtimeProtocolTest.kt`,
  `feature/catalog/{data/CatalogRepositoryTest.kt, data/FakeCatalogRemoteDataSource.kt,
  data/FakeTokenStorageForCatalog.kt, presentation/CatalogViewModelTest.kt,
  presentation/AdminCatalogViewModelTest.kt}`,
  `feature/viewing/{data/DefaultViewingRepositoryTest.kt, data/FakeViewingRemoteDataSource.kt,
  data/FakeTokenStorageForViewing.kt, presentation/ViewingViewModelTest.kt}`,
  `feature/cinemaroom/{data/HttpRoomRealtimeSourceTest.kt, presentation/CinemaRoomViewModelTest.kt}`.

---

## 3. Почему потребовались изменения

- **Роли:** админ-операции должны быть защищены server-side; роль хранится на аккаунте и
  выдаётся только доверенно (bootstrap-конфиг), чтобы избежать публичного получения прав.
- **Selection в комнате:** «что смотрит комната» — durable-состояние комнаты, а не сессии,
  поэтому выбор хранится в `CinemaRoom` (`selected_content_id` + версия) и распространяется
  через уже существующий realtime-канал; версия + перезапрос при (ре)подключении защищают от
  гонок и от потери событий при обрыве.
- **Заморозка выбора при активной сессии:** исключает смену фильма в момент просмотра.
- **Idempotency-ключи в Viewing:** backend требует стабильный ключ для create/simulate; ключи
  генерируются раз на логическую попытку и переиспользуются при повторе, что предотвращает
  двойную оплату.
- **Переиспользование:** `HttpClient`/`AuthTokenStorage`, layout `feature/<name>/{data,domain,
  presentation}`, ручной composition root, единый модуль `:app` — как в проекте.

---

## 4. Принятые решения и допущения

- Роли стадии 1: `user`/`admin`; третьей роли «manager» нет. Владелец выбирает фильм, создаёт
  сессию, запускает просмотр после подтверждения оплаты; обычные участники присоединяются к
  платной сессии бесплатно.
- **Реальное воспроизведение видео не реализовано** — backend не отдаёт медиа. Экран
  просмотра заканчивается на запущенной сессии; это корректная точка интеграции для плеера.
- **Инфраструктура видеохостинга** — отдельная задача; в каталоге хранится лишь ссылка
  `videoSource` (не playable URL), интеграционный фундамент заложен.
- Платёжный симулятор включается в `main.go` безусловно; **отдельного прод-гейта в коде нет**
  (соответствует «только для dev/test» лишь по соглашению). Это зафиксировано как известное
  ограничение, не изменялось в рамках задачи.
- Серии/сезоны/эпизоды сохранены; стадия 1 — только фильмы.
- Пикер каталога — оверлей над комнатой: каталог-фича не зависит от CinemaRoom, выбор
  применяется хостом.

---

## 5. Что осталось невыполненным

- Реальное воспроизведение видео (нет медиа-эндпоинта) — вне стадии.
- Прод-гейт для платёжного симулятора (сейчас включён безусловно).
- Показ названия выбранного фильма в UI комнаты: backend отдаёт только opaque `contentId`,
  разрешение в тайтл — следующий этап.
- Отображение email участников (backend отдаёт только account id).

---

## 6. Какие проверки запускались

1. **Backend, полный набор:**
   `VERA_TEST_DATABASE_URL='postgres://vera_test@/vera_test?host=/data/data/com.termux/files/usr/tmp&sslmode=disable' go test -count=1 ./...`
   → все 18 тестируемых пакетов `ok`, 0 падений (лог `/data/data/com.termux/files/usr/tmp/opencode/backend_test8.log`).
2. **Backend сборка:** `go build ./...` → exit 0; `gofmt -l ./internal/ ./cmd/` → пусто.
3. **Android компиляция:** `:app:compileDebugKotlin` и `:app:compileDebugUnitTestKotlin` → BUILD SUCCESSFUL.
4. **Android JVM-тесты:** `:app:testDebugUnitTest` → 152 теста, 0 падений, 0 ошибок
   (73 прежних + 79 новых).
5. **Android debug APK:** `:app:assembleDebug` → BUILD SUCCESSFUL; артефакт
   `app/build/outputs/apk/debug/app-debug.apk` (~11.2 MB), badging подтверждает
   `package=com.vera`, `MainActivity`, permission INTERNET.
   Флаг сборки: `-Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"` (Termux).
6. **Проверка отсутствия заглушек:** поиск `TODO/FIXME/NotImplementedError/TODO()` в новом
   Android-коде — пусто.

---

## 7. Какие проверки не запускались

- Инструментальные/UI-тесты на устройстве (Android instrumented) — не запускались.
- Ручная проверка на устройстве/эмуляторе (реальный backend + WS realtime вживую) — не
  выполнялась.
- Полный end-to-end прогон Android ↔ backend на живом окружении — не выполнялся.
