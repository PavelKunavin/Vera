# Vera — прототип сквозного сценария, роль Film Manager и режим без лицензии

Дата: 2026-12-16
Статус: реализовано и проверено (backend-тесты, Android JVM-тесты, сборка APK,
живой end-to-end smoke-тест против запущенного сервера). Проверка
воспроизведения на физическом устройстве в Termux невозможна (см. «Ограничения»).

## Что реализовано

### 1. Режим без лицензии (D1b) — только development/test

- Новый флаг конфигурации `Licensing.DeferChecks`, переменная окружения
  `VERA_LICENSING_DEFER_CHECKS`. По умолчанию `true` только для
  `development`/`test`, иначе `false`.
- В production флаг **жёстко запрещён**: `config.Load` возвращает ошибку
  запуска, если `VERA_LICENSING_DEFER_CHECKS=true` при `VERA_ENV=production`
  (по образцу запрета `VERA_BILLING_SIMULATOR_ENABLED`).
- `cinemaroom.SetSelection`: при включённом режиме проверка лицензии
  (`CheckAvailabilityAnyTerritory`) пропускается; проверка публикации контента
  (`catalog.GetContent`) и все проверки членства/роли сохраняются.
- `viewing.CreateSession`: при включённом режиме проверка `CheckAvailability`
  пропускается, сеанс создаётся **без снимка лицензии**.

### 2. Необязательный снимок лицензии в схеме (D1b)

Миграция `000019_film_manager_and_optional_licence.up.sql`:

- Все колонки снимка лицензии в `viewing_sessions` стали `NULL`-able.
- `NULL` означает ровно «снимок лицензии не захвачен» — **никаких поддельных
  `ContentLicense` и sentinel-uuid не создаётся**.
- Новый CHECK `viewing_sessions_license_snapshot_presence` — снимок
  «всё-или-ничего»: либо все колонки `NULL`, либо все (кроме уже
  необязательного `license_valid_until`) заполнены. Смешанное состояние
  запрещено.
- Существующие CHECK-и (`territories_present`, `max_viewers_positive`,
  `duration_positive`) не менялись: они уже толерантны к `NULL` (CHECK не
  срабатывает при `NULL`-результате выражения) и продолжают отклонять
  заполненный-но-невалидный снимок.
- `viewing_sessions_guard()` не менялся: `watch_deadline` и так вычисляется
  только при наличии снимка (все операнды `NULL` → `NULL`), а неизменяемость
  реального снимка сохранена.

### 3. Роль Film Manager (D3)

- Новая роль `film_manager` (wire-значение `film_manager`) в
  `cinemaroom.Role`; миграция `000019` расширяет
  `cinema_room_members_role_valid` до `('owner','member','film_manager')`.
- Права: владелец и film_manager могут задавать/менять выбор фильма
  (`canSelectFilm`); film_manager **не** может управлять приглашениями и
  ролями, **не** может стартовать/завершать сеанс, не получает управление
  воспроизведением (playback-контроллер — организатор, `requireManage` —
  только организатор). Владелец сохраняет полный контроль. Обычный `member`
  менять выбор не может.
- Назначение/отзыв: только владелец; целевой аккаунт должен быть участником;
  владельца нельзя назначить; в кинозале не более одного film_manager
  (назначение нового понижает предыдущего). Всё проверяется на backend в одной
  транзакции с блокировкой строк; публикуются события outbox
  `room_role_changed` и (для выбора) `content_selected`.
- Роль отдаётся в `GET /cinema-rooms/{id}` (`members[].role`) и показывается
  на Android.
- Новые эндпоинты: `PUT /cinema-rooms/{room_id}/film-manager`,
  `DELETE /cinema-rooms/{room_id}/film-manager/{account_id}`.

### 4. Исправление ошибки выбора фильма

- Корневая причина подтверждена: backend возвращал `422 license_unavailable` из
  гейта лицензии → Android `CinemaRoomError.Validation(code="license_unavailable")`
  → ветка `else` → «Please check your input and try again.». **Исправлено
  устранением гейта лицензии**, а не подменой сообщения.
- Сообщения о реальных отказах теперь показываются правдиво: `session_active`,
  `content_unavailable`, `not_delegatable`, `member_not_found`.
- `CinemaRoomViewModel.applySelection` очищает stale `selectionError` после
  успешной операции.
- Ошибка не показывается, когда фильм ещё не выбран.

### 5. Выдача видео (D4) — без лицензионного гейта

- `GET /viewing-sessions/{session_id}/video` проверяет только аутентификацию,
  членство в кинозале и статус сеанса `active`. Лицензия/территория выдачу
  видео не гейтит (в обычном режиме гарантия обеспечивается тем, что сеанс
  становится активным только при действующей лицензии; в dev-режиме — сеанс без
  снимка). HTTP Range поддерживается (проверено: `206` + `Content-Range`).

### 6. Одиночный сквозной прогон

Один аккаунт может пройти весь путь: загрузка постера+видео → создание фильма →
публикация → владелец выбирает → создание/оплата/старт сеанса → получение
реального видео. Демо-оплата остаётся частью сценария (D2a). Проверено живым
smoke-тестом (`expectedViewers=1`).

## Изменённые файлы

Backend:
- `backend/migrations/000019_film_manager_and_optional_licence.up.sql` (новый)
- `backend/internal/platform/config/config.go`, `config_test.go`
- `backend/cmd/vera-server/main.go`
- `backend/internal/cinemaroom/cinemaroom.go`, `service.go`, `store.go`,
  `selection_integration_test.go`
- `backend/internal/cinemaroom/httpapi/httpapi.go`, `rooms.go`, `httpapi_test.go`
- `backend/internal/viewing/viewing.go`, `service.go`, `store.go`,
  `service_integration_test.go`
- `backend/internal/viewing/httpapi/handlers.go`, `httpapi_test.go`
- `backend/internal/media/httpapi/integration_test.go`
- `backend/README.md`

Android:
- `.../feature/cinemaroom/domain/CinemaRoom.kt` (+ роль и `canChooseFilm`)
- `.../feature/cinemaroom/presentation/CinemaRoomUiState.kt` (`canSelect` по роли)
- `.../feature/cinemaroom/presentation/CinemaRoomViewModel.kt` (очистка ошибки)
- `.../feature/cinemaroom/presentation/CinemaRoomErrorMessages.kt`
- `.../feature/cinemaroom/presentation/RoomListScreen.kt` (метка роли)
- `.../test/.../CinemaRoomViewModelTest.kt`, `RoomRoleAndMessagesTest.kt` (новый)

## Отложенные проверки лицензии/коммерции (только dev/test)

- Выбор фильма: проверка доступности лицензии отключена.
- Создание сеанса: проверка доступности лицензии и территории отключена; снимок
  лицензии не захватывается (`NULL`).
- Оплата: **не** обходится. Используется прежний симулятор (D2a); ограничение
  `payment_id` для состояний `ready`/`active` сохранено.
- В production оба послабления запрещены (сервер не стартует).

## Сохранённые проверки безопасности

- Аутентификация и членство в кинозале — не отключены.
- Проверка публикации контента — не отключена: скрытый/неопубликованный фильм
  невидим и невыбираем (проверено: `404 content_unavailable`; публичный каталог
  отдаёт только `status='available'`).
- Роль/права на backend (`owner`/`film_manager`/`member`) — проверяются в
  транзакции.
- Заморозка выбора при активном сеансе — `409 session_active`.
- Playback-контроль — только организатор.

## Design Film Manager

| Действие | owner | film_manager | member |
|---|---|---|---|
| Создать приглашение | ✔ | ✘ | ✘ |
| Назначить/отозвать film_manager | ✔ | ✘ | ✘ |
| Выбрать/сменить фильм (нет активного сеанса) | ✔ | ✔ | ✘ |
| Старт/завершение/управление сеансом | ✔ (организатор) | ✘ | ✘ |

## Результаты сборки и тестов

- `go build ./...` — OK
- `go vet ./...` — OK
- `gofmt -l internal cmd` — пусто
- `go test -count=1 ./...` (с `VERA_TEST_DATABASE_URL`) — **все пакеты ok**,
  включая `internal/platform/config`, `internal/cinemaroom`,
  `internal/cinemaroom/httpapi`, `internal/viewing`,
  `internal/viewing/httpapi`, `internal/media/httpapi`.
  Добавленные тесты: прототип-режим выбора/создания сеанса без лицензии,
  сохранение фильтра публикации, film-manager назначение/отзыв/права, флаг
  конфигурации и его запрет в production.
- Android:
  - `:app:compileDebugKotlin` — OK
  - `:app:compileDebugUnitTestKotlin` — OK
  - `:app:testDebugUnitTest` — OK (в т.ч. `CinemaRoomViewModelTest` 27/27,
    `RoomRoleAndMessagesTest` 6/6; сбоев нет ни в одном наборе)
  - `:app:assembleDebug -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"` — OK
- APK: `android/app/build/outputs/apk/debug/app-debug.apk`
  - размер: **14 756 835 байт**
  - SHA-256: `1381c9abf0f3d3f331e46dacd6e9c55094d74a9b3633dcdc63709f4a0fda0d3d`

## Живой smoke-тест (против запущенного сервера, development)

Отдельная БД `vera_smoke` (удалена после прогона). Проверено вручную:
загрузка постера и видео администратором, создание и публикация фильма,
выбор фильма без лицензии владельцем (`200`), создание сеанса без снимка
(`license = null`), оплата через симулятор и старт (`active`), получение
реального видео (`200`, байты совпадают, `Content-Type: video/mp4`,
Range `206` с `Content-Range`).

Дополнительно: film_manager назначается владельцем и выбирает фильм (`200`),
не может создавать приглашения (`403`) и назначать роли (`403`); владельца
нельзя назначить (`422 not_delegatable`); после отзыва — `403`; не-участник —
`404`. Скрытый фильм: `404`, отсутствует в каталоге. Видео без токена — `401`.
Всё smoke-содержимое (БД, файлы, скрипт) удалено.

## Проверено на устройстве vs только автоматически

- На **устройстве** не проверялось: нет `adb devices`, `logcat -d` пуст
  (ограничения UID в Termux), нет `run-as`. Воспроизведение ExoPlayer и
  получение видео из backend принимаются только по автоматическим и живым
  HTTP-проверкам; подтверждение воспроизведения на экране может дать лишь
  пользователь.
- Автоматически/через HTTP проверено: весь backend-путь, выдача видео с Range,
  Android JVM-логика и сборка APK.

## Ограничения

- Сеанс с эпизодом в этой версии не отдаёт видео (`404`) — как и раньше.
- Назначение film_manager не имеет отдельного экрана на Android: роль
  отображается и учитывается в правах, но UI-назначение — вне утверждённой
  области этой задачи.
- Проверки лицензии отложены только в dev/test; производственный режим
  принудителен.

## Проверки, которые не запускались

- Инструментальные Android-тесты (androidTest) и Compose-тесты на устройстве.
- Полный `go test ./...` без БД для integration-наборов (они требуют
  `VERA_TEST_DATABASE_URL`; запускались с ним).
