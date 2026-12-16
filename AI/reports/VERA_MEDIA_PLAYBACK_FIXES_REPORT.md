# Vera — отчёт: медиа (постер/видео), реальное воспроизведение и исправление дефектов

**Дата:** 2026-12-14
**Статус:** реализовано; backend-набор зелёный (23 пакета `ok`, 0 падений, `EXIT=0`);
Android JVM-тесты 199/199; debug APK собран.
Commit/push не выполнялся; Git reset/checkout/clean не выполнялись; `.test/android-compose` не изменялся.

Этот отчёт дополняет и заменяет раздел «Что осталось невыполненным» более раннего
`AI/reports/VERA_CATALOG_ADMIN_VIEWING_REPORT.md`: реальное воспроизведение видео,
медиа-хостинг и четыре известных дефекта, отмеченные ранее как незавершённые,
в этой задаче реализованы.

---

## 1. Что реализовано

### 1.1 Backend: модуль медиа (хранение постеров и видео)

1. **Миграция `000018_media.up.sql`.** Таблица `media_assets` хранит только
   метаданные (kind `poster|video`, `content_id` → `catalog_contents` по FK,
   `original_filename`, `content_type`, `size_bytes`, `storage_key`, `created_by` → `accounts`
   по FK). Байты фильма в PostgreSQL не пишутся. Частичный уникальный индекс
   `(content_id, kind)` гарантирует не более одного постера/видео на запись; удаление
   контента каскадно удаляет метаданные.
2. **`internal/media`** (`media.go`, `service.go`, `store.go`, `validate.go`, `errors.go`):
   - `Service.Upload` валидирует kind, имя файла (санитизация до basename, отсечение
     путей и длины), тип (`Content-Type` нормализуется и сверяется с allowlist для kind),
     размер (bounded-reader на 1 байт сверх лимита), и стримит байты в blobstore. Метаданные
     пишутся только после байт; при провале вставки байты удаляются. `replace=true` —
     атомарная замена (delete+insert в одной транзакции), затем удаляется старый блоб.
   - `Open` возвращает seekable-ридер; `MaxUploadBytes()` отдаёт лимит, чтобы адаптер
     ограничивал тело ровно тем же значением.
   - Ключ хранения — случайные 16 байт (`kind/hex`), никогда не из имени файла: не
     угадывается и не несёт пути.
3. **`internal/platform/blobstore`** (порт `Store` + `FileStore`): запись через временный
   файл в той же директории, `fsync`, атомарный `rename`; `pathFor` отвергает невалидный
   ключ и любой выход за root; `CleanupTemp()` сметает осиротевшие `.tmp-*` на старте;
   `copyContext` уважает отмену контекста.
4. **`internal/media/httpapi`**:
   - `POST /admin/catalog/media?kind=poster|video[&contentId=…][&replace=true]` — **только
     админ** (`requireAdmin`); метаданные в query, имя файла в `X-Vera-Filename`, тело —
     сырые байты, ограниченные `http.MaxBytesReader`. Ответ `{id,kind,contentId,originalFilename,contentType,sizeBytes,createdAt}`.
   - `GET /media/posters/{asset_id}` — публично (постер — часть публичного каталога);
     видео по этому маршруту не отдаётся (404).
   - `GET /viewing-sessions/{session_id}/video` — **требует auth**, доступную сессию
     (`viewing.GetSession` = организатор или участник комнаты) и `StatusActive`; видео
     разрешается через каталог (`content.video_source` → asset) и отдаётся с полной
     поддержкой HTTP Range через `http.ServeContent`. Лицензионные/территориальные
     условия соблюдаются по построению: сессия не становится active без валидной лицензии.
5. **Проводка `cmd/vera-server/main.go`:** создание blobstore (root из конфига), вызов
   `CleanupTemp()` на старте, создание media-сервиса и media-роутера, регистрация роутера.
   Конфиг `Media{StorageRoot, MaxUploadBytes}` (`VERA_MEDIA_STORAGE_ROOT`,
   `VERA_MEDIA_MAX_UPLOAD_BYTES`, дефолт 2 ГиБ) + валидация.

### 1.2 Backend: воспроизведение (server-authoritative)

- Миграции `000011_playback.up.sql`, `000012_playback_idempotency.up.sql` (состояние
  воспроизведения + ключи идемпотентности; применены ранее, поведение доведено).
- `internal/playback` — чистое, независимое от транспорта ядро синхронизации
  (`synchronizer.go`, `clock.go`, `playback.go`) с unit-тестами; эталон для Android-порта.
- `internal/viewing`:
  - `PlaybackSnapshot` — авторитетный снимок (status, anchor-позиция, `serverTime`,
    `expectedPositionMs`, `revision`, `controllerId`); лениво завершает сессию по
    watch-deadline; неактивная сессия → `ErrPlaybackUnavailable`.
  - `Play/Pause/Seek` (`playback_service.go`): требуется активный участник-контроллер и
    `expectedRevision`; рассинхрон → `PlaybackConflictError` (409 с текущим состоянием);
    повтор play/pause — идемпотентный no-op (anchor не сбрасывается); seek
    ограничен длительностью контента из каталога; необязательный `Idempotency-Key`
    делает команду воспроизводимой, конфликт ключа → `ErrIdempotencyConflict`.
  - `playback_store.go`: под транзакцией и `FOR UPDATE` пишет состояние, ревизию и
    публикует outbox-события `playback.started|paused|seeked` в топик `session:{sessionID}`
    (существующий realtime-канал; новых брокеров нет).
- Маршруты (`viewing/httpapi`): `GET .../playback`, `POST .../playback/{play|pause|seek}`.

### 1.3 Backend: исправленные дефекты

- **Дефект 1 (платёжный симулятор включался безусловно).** `config.Billing.SimulatorEnabled`
  (`VERA_BILLING_SIMULATOR_ENABLED`, дефолт true только для `development`/`test`).
  `billinghttp.WithSimulatorEnabled(...)`: при `false` эндпоинты симулятора не
  регистрируются (404), `main.go` логирует `payment simulator disabled`.
- **Дефект 3 (нет email участников).** Порт `AccountDirectory` на cinemaroom `httpapi`
  (`SetAccountDirectory`), реализуемый `identity.Service.EmailsByIDs` (store `emailsByIDs`,
  фильтрует не-UUID через новый `isUUID`). `memberResponse.Email` (`json:"email,omitempty"`),
  best-effort: сбой каталога не ломает ответ комнаты.
- **Дефект 5 (админ-каталог create/edit/publish), 6 (лицензия + лимиты), 8 (realtime
  reconciliation), 10 (роли/нельзя получить админа публичной регистрацией)** — проверены
  существующими интеграционными тестами (см. §6). Поведение подтверждено, изменений не
  потребовалось.

### 1.4 Android: загрузка медиа в админ-форме

- SAF-пикеры (`MediaPicker.kt`, `UriPickedMedia.kt`) вместо ручных текстовых ссылок;
  имя/размер читаются из `OpenableColumns`, байты открываются лениво.
- `MediaRepository`/`MediaRemoteDataSource`/`HttpMediaRemoteDataSource`/
  `DefaultMediaRepository`: стриминговая загрузка через OkHttp `RequestBody` (фильм не
  буферизуется в RAM), прогресс по байтам, отмена через прерывание корутины.
- `AdminCatalogViewModel`: слоты `poster`/`video` (`MediaSlotState` с `isUploading`,
  `bytesUploaded`, `totalBytes`, `asset`, `error`); загрузка стартует на выборе файла
  (слот сразу помечается `isUploading`, `canSubmit=false`), поддержаны cancel/retry/clear;
  `contentId` с `replace=true` при редактировании; форма хранит только id ассета.
- `FilmEditorScreen`: `MediaSlot` UI (кнопка выбора, прогресс, отмена, повтор, удаление),
  `AdminCatalogRoot`/`MainActivity`/`VeraApplication` — проводка `mediaRepository`
  (опционален, чтобы сборки без медиа компилировались и форма оставалась пригодной для
  ручного ввода).

### 1.5 Android: реальное воспроизведение и синхронизированный просмотр

- **Чистое ядро синхронизации** портировано дословно из `internal/playback`:
  `playback/PlaybackSync.kt`, `playback/ClockEstimator.kt` (без Android/Media3/I/O;
  JVM-тестируемо; общие векторы с backend).
- **Плеер** `ViewingPlayer.kt`: Media3/ExoPlayer, `AndroidView` с `PlayerView` (16:9,
  без собственного контроллера), `DefaultHttpDataSource` с auth-заголовком из
  `PlaybackRepository`; тик синхронизатора раз в секунду применяет решение
  (`play`/`pause`/`seek`, скорость не меняется); состояния загрузки/ошибки видимы
  (спиннер, сообщение о недоступном источнике, сообщение об ошибке плеера).
- **Слой данных:** DTO `PlaybackDto`/`PlaybackCommandRequestDto`/`SeekRequestDto`;
  domain `PlaybackState`, `PlaybackStatus`, `PlaybackSource`, `PlaybackRepository`(+`PlaybackConflict`);
  `HttpPlaybackRemoteDataSource` (409 `playback_conflict` читает `current`);
  `DefaultPlaybackRepository` (токен из общего стора, `videoSource` строит URL и bearer);
  `PlaybackMapping`. Realtime: `PlaybackRealtimeSource`/`HttpPlaybackRealtimeSource`
  (топик `session:{id}`, события `playback.*`, `Connected` на каждом (ре)подключении).
- **ViewModel** `ViewingViewModel`: на active-сессию резолвит источник, тянет снимок и
  подписывается на канал; `play/pause/seek` шлют применённую ревизию; конфликт
  применяет серверное состояние (resync без повтора); `Connected` перезапрашивает снимок;
  событие с меньшей ревизией игнорируется; при отсутствии `controllerId` в realtime-событии
  он сохраняется из снимка. UI: `PlaybackUiState` (полный `server`), `PlaybackConnection`,
  `showsPlayer`, `controlsPlayback`, «Reconnecting…», сообщения об ошибках.
- **Маршрутизация:** `ViewingRoot` → `ViewingScreen` → `PlayerSection`/`ViewingPlayer`.

### 1.6 Android: исправленные дефекты

- **Дефект 2 (opaque contentId вместо названия).** `RoomDetailsState.selectionTitle`;
  `CinemaRoomViewModel.resolveSelectionTitle` (best-effort, last-write-wins по contentId,
  null очищает); показ названия в `RoomDetailsScreen`; `MainActivity` передаёт каталог.
- **Дефект 3 (email участников).** `RoomMemberDto.email` → `RoomMember.email` → строка
  участника показывает email, иначе shortId.
- **Дефект 9 (loading/error/empty/retry).** Проверено на экранах: `CatalogScreen`
  (loading/error/empty/retry), `AdminFilmListScreen`, `RoomListScreen`, `RoomDetailsScreen`,
  `FilmEditorScreen` (прогресс/повтор/отмена загрузки), `ViewingScreen`/`ViewingPlayer`
  (загрузка/ошибка/переподключение).

---

## 2. Изменённые/созданные файлы

### Backend (эта задача)

- Миграция: `migrations/000018_media.up.sql`.
- Новые: `internal/media/{media.go,service.go,store.go,validate.go,errors.go,service_test.go}`,
  `internal/media/httpapi/{httpapi.go,integration_test.go}`,
  `internal/platform/blobstore/{blobstore.go,filesystem.go,blobstore_test.go}`.
- Изменено: `internal/platform/config/config.go` (Media, Billing), `cmd/vera-server/main.go`
  (blobstore, media, cleanup, simulator gate, `SetAccountDirectory`).
- Дефект 3: `internal/identity/{service.go,store.go,identity.go}`,
  `internal/cinemaroom/httpapi/{httpapi.go,rooms.go}` + тесты.
- Воспроизведение (доведение): `internal/viewing/{playback_service.go,playback_store.go}`,
  `internal/viewing/httpapi/{httpapi.go,playback_handlers.go}` + тесты, `internal/playback/*`.

### Android (эта задача)

- Медиа: `feature/catalog/domain/{MediaAsset.kt,MediaRepository.kt}`,
  `feature/catalog/data/{MediaRemoteDataSource.kt,HttpMediaRemoteDataSource.kt,DefaultMediaRepository.kt}`,
  `feature/catalog/presentation/{MediaPicker.kt,UriPickedMedia.kt}` + правки
  `AdminCatalogUiState.kt`/`AdminCatalogViewModel.kt`/`FilmEditorScreen.kt`.
- Воспроизведение: `feature/viewing/playback/{PlaybackSync.kt,ClockEstimator.kt}`,
  `feature/viewing/domain/{PlaybackState.kt,PlaybackRepository.kt}`,
  `feature/viewing/data/{HttpPlaybackRemoteDataSource.kt,DefaultPlaybackRepository.kt,PlaybackMapping.kt,PlaybackRealtimeSource.kt,HttpPlaybackRealtimeSource.kt}`,
  `feature/viewing/presentation/{ViewingPlayer.kt,ViewingUiState.kt,ViewingViewModel.kt,ViewingScreen.kt,ViewingRoot.kt,ViewingErrorMessages.kt}`,
  `core/network/dto/PlaybackDto.kt`, `core/network/HttpClient.kt` (`absoluteUrl`).
- Дефекты 2/3/9: `feature/cinemaroom/presentation/{CinemaRoomUiState.kt,CinemaRoomViewModel.kt,RoomDetailsScreen.kt}`,
  `feature/cinemaroom/domain/CinemaRoom.kt`.
- Проводка: `app/{VeraApplication.kt,MainActivity.kt}`.
- Тесты (JVM): `feature/catalog/data/DefaultMediaRepositoryTest.kt`,
  `feature/viewing/playback/PlaybackSyncTest.kt`,
  `feature/viewing/data/{FakePlaybackRemoteDataSource.kt,DefaultPlaybackRepositoryTest.kt}`,
  расширены `ViewingViewModelTest.kt`, `AdminCatalogViewModelTest.kt`, `CinemaRoomViewModelTest.kt`.

---

## 3. Почему потребовались изменения

- **Полный путь «фильм → воспроизведение».** Backend раньше хранил лишь ссылку на медиа и
  сессию было нечем проигрывать. Медиа-модуль закрывает хостинг и раздачу по Range, а
  viewing-команды и realtime-события дают серверно-авторитетное воспроизведение.
- **Разделение ответственности.** Байты — в blobstore за портом (`Store`), метаданные — в
  `media_assets`; media-`httpapi` доверяет авторизацию вызывающему (медиа не знает про
  роли/аккаунты), а лицензия/территория соблюдаются «по построению» через active-сессию.
- **Безопасность.** Загрузка только админом; тип из заголовка нормализуется и сверяется с
  allowlist, а не принимается на веру; лимит размера; ключи хранения случайны; внутренние
  пути и `storage_key` наружу не отдаются; видео не отдаётся без права видеть сессию.
- **Синхронизация.** Сервер — источник истины; одна реализация ядра синхронизации
  (backend-эталон и Android-порт verbatim), Media3 — только исполнение; переподключение
  перезапрашивает снимок (события не реплеятся); команды идемпотентны и защищены ревизией.
- **Дефекты.** Симулятор включался всегда — теперь гейт по окружению; UI показывал id
  вместо названия и без email — добавлены best-effort резолверы (фильм и email участников).

---

## 4. Принятые решения и допущения

- Медиа: poster публичен, видео — только участнику active-сессии; object store в будущем
  подменяет `FileStore` без смены схемы.
- Воспроизведение: контроллер (для этой стадии — организатор) единственный, чьи команды
  принимаются; скорость воспроизведения не меняется (`supportsSpeed=false`), средний дрейф
  остаётся без коррекции — консервативно и в духе «не решать продуктовый вопрос в коде».
- Загрузка медиа стартует при выборе файла (форма хранит id), а не при сохранении фильма.
- Realtime переиспользует существующий мультиплексированный WS-шлюз и топики
  `room:{id}`/`session:{id}`; Kafka/Redis/NATS не вводятся.
- Платёжная модель не менялась: один платёж на сессию, гости бесплатны; выбор фильма
  принадлежит владельцу комнаты и заморожен во время активной сессии.

---

## 5. Что осталось невыполненным

- **Реальное end-to-end воспроизведение на устройстве/эмуляторе не проверялось** (живой
  backend + WebSocket + Media3 на реальном потоке). Реализация и JVM-тесты готовы, но
  фактическая работа плеера/синхронизации вживую не подтверждена.
- Сеансы с эпизодом по маршруту видео сознательно отклоняются (отдаётся только видео
  фильма); медиа серии/эпизода — отдельная задача.
- Прод-гейт симулятора реализован; сам симулятор как «боевой» провайдер оплаты не
  заменялся (вне стадии).
- Пороговые значения синхронизации — дефолты из ядра, не откалиброваны измерениями на
  реальных потоках (в архитектурном документе это открытый вопрос).

---

## 6. Какие проверки запускались

1. **Backend, полный набор:**
   `VERA_TEST_DATABASE_URL='postgres://vera_test@/vera_test?host=/data/data/com.termux/files/usr/tmp&sslmode=disable' go test -count=1 ./...`
   → 23 пакета `ok`, **0 `FAIL`**, `EXIT=0`
   (лог `/data/data/com.termux/files/usr/tmp/opencode/backend_full_test.log`).
   Покрытие ключевых областей:
   - media/service: валидация kind/типа, санитизация имени, форма ключа, отказ oversize;
   - media/httpapi: auth+admin на загрузке, отказ неизвестного kind/неподдерживаемого типа/
     oversize, санитизация имени, публичный постер и отказ отдать видео на этом пути,
     конфликт→замена, недоступность до active, Range-раздача, запрет постороннему;
   - blobstore: valid key, put/open/delete, отказ существующего ключа, защита от traversal,
     cleanup temp, уважение отмены;
   - viewing (playback): snapshot, play/pause/seek, freeze позиции, reject негативного/
     за-длительностью seek, конфликт ревизии с текущим состоянием, идемпотентные повторы и
     конфликт ключа, требования контроллера/активного участника, недоступность после
     end/deadline, атомарность состояния и события, конкурентные команды, восстановление
     состояния из БД;
   - catalog/httpapi: жизненный цикл админ-фильма (create/edit/publish/unpublish/list),
     auth+admin, отказ плохого ввода;
   - identity/cinemaroom: `EmailsByIDs`, включение email в ответ комнаты, best-effort при
     сбое каталога.
2. **Backend сборка/формат:** `go build ./...` → `BUILD_OK`; `gofmt -l ./internal/ ./cmd/` → пусто.
3. **Android компиляция:** `:app:compileDebugKotlin` и `:app:compileDebugUnitTestKotlin` → BUILD SUCCESSFUL.
4. **Android JVM-тесты:** `:app:testDebugUnitTest` → **199 тестов, 0 падений, 0 ошибок**
   (в т.ч. `DefaultMediaRepositoryTest` 8, `PlaybackSyncTest` 12,
   `DefaultPlaybackRepositoryTest` 9, `ViewingViewModelTest` 19, `AdminCatalogViewModelTest` 18,
   `CinemaRoomViewModelTest` 24).
5. **Android debug APK:** `:app:assembleDebug` → BUILD SUCCESSFUL;
   `app/build/outputs/apk/debug/app-debug.apk` (~15.5 МБ).
   Флаг сборки: `-Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"` (Termux).
6. **Проверка отсутствия заглушек:** `TODO/FIXME/NotImplementedError/panic("not implemented")`
   в `android/.../com/vera` и `backend/internal` — совпадений нет.

---

## 7. Какие проверки не запускались

- Android instrumented/UI-тесты на устройстве — не запускались.
- Ручной прогон на устройстве/эмуляторе с живым backend и WebSocket — не выполнялся.
- Полный end-to-end сценарий Android ↔ backend (реальный поток видео и синхронизация
  группы) — не выполнялся, поэтому **синхронный просмотр не следует считать подтверждённым
  вживую**; подтверждены только реализация и JVM-тесты.

---

## 8. Где что лежит и как проверить на устройстве

### Расположение медиа (storage)

- Байты — в blobstore под root из `VERA_MEDIA_STORAGE_ROOT` (дефолт `media` относительно
  рабочей директории сервера); ключ `poster/<hex>` или `video/<hex>`.
- Метаданные — таблица `media_assets` в PostgreSQL.
- Временные файлы `.tmp-*` в root сметаются `CleanupTemp()` при старте сервера.

### Порядок ручной проверки

1. Запустить PostgreSQL и backend с `VERA_ENV=development` (симулятор включён) или с явным
   `VERA_BILLING_SIMULATOR_ENABLED=true`; задать при необходимости `VERA_MEDIA_STORAGE_ROOT`
   и `VERA_MEDIA_MAX_UPLOAD_BYTES`.
2. Повысить админа: `VERA_IDENTITY_BOOTSTRAP_ADMIN_EMAILS=<email>` и перезапустить сервер.
3. В Android: войти админом → раздел админа → создать фильм, выбрать постер и видео через
   SAF-пикеры (загрузка с прогрессом) → сохранить → опубликовать.
4. В комнате выбрать фильм → создать сессию → оплатить (симулятор) → запустить.
5. Убедиться, что открывается плеер, работает play/pause/seek; вторым участником зайти в ту
   же сессию и проверить, что состояние совпадает; на время оборвать сеть и убедиться в
   восстановлении снимка после реконнекта.

---

*Принцип: реализовано утверждённое решение; неподтверждённое вживую поведение честно
обозначено как непроверенное.*
