# Vera — отчёт: устранение оставшихся дефектов синхронизации и защиты оплаты

**Дата:** 2026-12-14
**Статус:** реализовано; backend-набор зелёный (`EXIT=0`), Android — 223 JVM-теста,
0 падений; debug APK собран. Commit/push не выполнялся; `git reset/checkout/clean`
не применялись; `.test/android-compose`, медиа-загрузка, каталог, комнаты и чат не
затрагивались.

Отдельный ограниченный этап. Предыдущая (большая) работа не повторялась: медиа,
каталог, комнаты, чат и серверный протокол воспроизведения не переписывались.

---

## 1. Что реализовано

### 1.1. Исправлено измерение времени воспроизведения (реальный RTT)

**Найденная ошибка.** В `ViewingPlayer.kt` вызов `estimator.sample(...)` получал
`sentAt` и `receivedAt`, оба полученные через `Instant.now()` в одном и том же
Compose-эффекте. Это давало нулевой RTT всегда и, кроме того, использовало
настенные часы устройства (подверженные переводу времени) для измерения
интервала. Измерение, кроме того, находилось не на сетевой границе, а в UI.

**Что сделано.** Измерение перенесено на реальную границу сетевого запроса и
основано на монотонных часах:

1. **`MonotonicClock` (`feature/viewing/playback/MonotonicClock.kt`, новый).**
   Функциональный интерфейс с одной операцией `now()`; продакшн-реализация
   `SystemMonotonicClock` построена на `System.nanoTime()`. `nanoTime` не зависит
   от перевода системных часов и общий для процесса, поэтому две реализации дают
   сравнимые отсчёты. Из произвольного начала отсчёта берётся только разность; к
   серверному времени она привязывается через оценку смещения.
2. **Измерение в HTTP-адаптере, а не в UI.**
   `HttpPlaybackRemoteDataSource.getPlayback(...)` теперь снимает `sentAt`
   непосредственно перед `execute` и `receivedAt` сразу после чтения тела
   ответа, возвращая `PlaybackSnapshot(state, ClockSample(sentAt, receivedAt,
   serverTime))`. Только здесь интервал измеряется достоверно.
3. **Доменный тип.** `feature/viewing/domain/PlaybackSnapshot.kt` (новый):
   `ClockSample(sentAt, receivedAt, serverTime)` и `PlaybackSnapshot(state,
   clockSample)`. `PlaybackRepository.getPlayback` возвращает `PlaybackSnapshot`
   вместо голого `PlaybackState`.
4. **Оценщик в ViewModel, а не в Compose.** `ViewingViewModel` владеет
   `ClockEstimator` и кормит его **только** реальными образцами из REST-снимка
   (`applySnapshot`). Realtime-события и ответы команд образец не несут и идут
   через прежний `applyPlayback`, поэтому «нулевой» образец больше не
   изготавливается. Оценка публикуется в `PlaybackUiState.clock`. Оценщик живёт в
   ViewModel, чтобы пересоздание экрана не теряло смещение.
5. **Неиспользуемая копия удалена из UI.** `ViewingPlayer` больше не вызывает
   `sample(...)`; он берёт оценку из `playback.clock`, а локальное «сейчас» для
   синхронизатора читает из `SystemMonotonicClock.now()` — из того же источника,
   что и оценка (иначе к «сейчас» добавилась бы разница начал отсчёта).
6. **Качество измерения.** `ClockEstimator` получил порог `maxSampleRtt`
   (по умолчанию `DEFAULT_MAX_SAMPLE_RTT_MS = 2000`, как
   `SyncThresholds.DEFAULT_MAX_TRUSTED_RTT_MS`). Обмен с RTT больше порога **не
   принимается вообще**: он не устанавливает и не ухудшает оценку. Если надёжных
   образцов нет — оценка остаётся `INVALID`, и синхронизатор безопасно деградирует
   (без мягкой коррекции), а не применяет заведомо плохую.

### 1.2. Реализована коррекция скорости

**Найденная ошибка.** `supportsSpeed = false`, `PlaybackAction.AdjustSpeed` была
пустой заглушкой, `LocalPlaybackState.speed` всегда `1.0`.

**Что сделано.**

1. Синхронизатору передаётся `supportsSpeed = true` и **реальная** скорость из
   `player.playbackParameters.speed`.
2. Решение `AdjustSpeed` исполняется через
   `player.setPlaybackParameters(PlaybackParameters(speed))`.
3. **Чистая политика вынесена и покрыта тестами** —
   `feature/viewing/playback/SpeedCorrection.kt` (`SpeedCorrector.plan(...)`,
   новый). Она:
   - применяет скорость **только к реально играющему** плееру (не к
     `Buffering`, `Pause`, `Ended`);
   - **ограничивает** скорость безопасным коридором синхронизатора
     (`minSpeed..maxSpeed`, по умолчанию 0.9–1.1);
   - **отбрасывает слишком малые изменения** (порог `0.005`), чтобы нестабильная
     оценка времени не вызывала дрожание скорости.
4. Возврат к `1.0` после устранения рассинхронизации обеспечивается уже
   существующим правилом синхронизатора («return to normal speed after catching
   up») и проходит через ту же политику.
5. Пороги синхронизации **не менялись** (без обоснования и тестов — как
   требовалось).

### 1.3. Усилена защита платёжного симулятора

**`backend/internal/platform/config/config.go`.**

- Добавлена проверка в `validate()`: при `isProductionEnv(c.Env) &&
  c.Billing.SimulatorEnabled` возвращается ошибка
  `"VERA_BILLING_SIMULATOR_ENABLED must not be enabled in production"`. То есть
  `config.Load()` **не запустит production с включённым симулятором**, даже если
  флаг форсирован через окружение.
- `isProductionEnv` сравнивает без учёта регистра и с обрезкой пробелов
  (`Production`, ` production ` распознаются как production).
- В development и test симулятор по-прежнему включается по умолчанию и может быть
  явно **выключен** (`VERA_BILLING_SIMULATOR_ENABLED=false`).
- При `VERA_ENV` — неизвестном значении (например `staging`) симулятор по
  умолчанию **выключен**; включить можно только явно, и это допустимо, так как это
  не production. Случайное включение при опечатке исключено.

### 1.4. Тесты

Добавлены регрессионные тесты:
- backend `config`: отказ симулятора в production, регистронезависимость
  production, переключение вне production, дефолт по окружениям;
- Android `ClockEstimatorTest` (9), `SpeedCorrectionTest` (10),
  `HttpPlaybackRemoteDataSourceTest` (3), плюс тесты ViewModel на валидную оценку
  и на отсутствие «фейкового» образца.

---

## 2. Изменённые/созданные файлы

### Backend

- `internal/platform/config/config.go` — жёсткий production-гейт симулятора
  (`isProductionEnv`, `envProduction`, проверка в `validate`).
- `internal/platform/config/config_test.go` — новые/переписанные тесты.

### Android — исходники

- `feature/viewing/playback/MonotonicClock.kt` (**новый**) — монотонные часы.
- `feature/viewing/playback/ClockEstimator.kt` — порог `maxSampleRtt`, отказ
  недостоверных образцов, документация про монотонность.
- `feature/viewing/playback/SpeedCorrection.kt` (**новый**) — чистая политика
  скорости.
- `feature/viewing/domain/PlaybackSnapshot.kt` (**новый**) — `ClockSample` и
  `PlaybackSnapshot`.
- `feature/viewing/domain/PlaybackRepository.kt` — `getPlayback` возвращает
  `PlaybackSnapshot`.
- `feature/viewing/data/HttpPlaybackRemoteDataSource.kt` — измерение RTT на
  границе запроса; инъекция `MonotonicClock`.
- `feature/viewing/data/DefaultPlaybackRepository.kt` — новый тип результата.
- `feature/viewing/presentation/ViewingUiState.kt` — `PlaybackUiState.clock`.
- `feature/viewing/presentation/ViewingViewModel.kt` — владение оценщиком,
  `applySnapshot`, сброс оценки в `reset()`.
- `feature/viewing/presentation/ViewingPlayer.kt` — реальная коррекция скорости,
  монотонное «сейчас», вынос оценки из UI.

### Android — тесты

- `feature/viewing/playback/ClockEstimatorTest.kt` (**новый**, 9).
- `feature/viewing/playback/SpeedCorrectionTest.kt` (**новый**, 10).
- `feature/viewing/data/HttpPlaybackRemoteDataSourceTest.kt` (**новый**, 3).
- `feature/viewing/data/FakePlaybackRemoteDataSource.kt` — отдаёт
  `PlaybackSnapshot`.
- `feature/viewing/data/DefaultPlaybackRepositoryTest.kt` — обновлён под снимок.
- `feature/viewing/presentation/ViewingViewModelTest.kt` — фейк и 2 новых теста.

---

## 3. Реализованный способ измерения RTT

1. `ViewingViewModel.refreshPlayback` вызывает
   `PlaybackRepository.getPlayback`.
2. `DefaultPlaybackRepository` достаёт токен и вызывает
   `PlaybackRemoteDataSource.getPlayback`.
3. `HttpPlaybackRemoteDataSource.getPlayback`:
   - `sentAt = SystemMonotonicClock.now()` (через инъектируемый `MonotonicClock`);
   - выполняет HTTP-запрос и читает тело;
   - `receivedAt = SystemMonotonicClock.now()`;
   - возвращает `ClockSample(sentAt, receivedAt, serverTime = state.serverTime)`.
4. `ViewingViewModel.applySnapshot` кормит образец в `ClockEstimator.sample`,
   публикует `ClockEstimate` в `PlaybackUiState.clock`.
5. `ViewingPlayer` берёт оценку из `playback.clock` и локальное «сейчас» из того
   же `SystemMonotonicClock`, передавая их в синхронизатор.

Так RTT равен разности двух монотонных отсчётов реального сетевого обмена; он не
имитируется в UI и не привязан к настенным часам. Смещение вычисляется NTP-способом
(серверное время относится к середине обмена), хранится лучший (минимальный по
RTT) образец, а образцы с RTT больше `maxSampleRtt` отбрасываются.

---

## 4. Как работает коррекция скорости

- Решение синхронизатора `AdjustSpeed` содержит `targetSpeed`.
- `SpeedCorrector.plan(currentSpeed, targetSpeed, localStatus)`:
  - `null`, если локальный статус не `Playing`;
  - иначе `clamp(targetSpeed, minSpeed, maxSpeed)`;
  - `null`, если `|current − clamped| < 0.005` (антидрожание).
- Если `plan` вернул значение, `ViewingPlayer` вызывает
  `player.setPlaybackParameters(PlaybackParameters(value))`.
- Мягкая коррекция применяется синхронизатором только в средней зоне дрейфа и
  только при достоверной оценке времени (`clock.valid && rtt <= maxTrustedRtt`);
  в остальных случаях — `NoOp`.
- Возврат к `1.0` — по правилу синхронизатора «return to normal speed after
  catching up» (дрейф в малой зоне). Пороги синхронизации не менялись.

---

## 5. Какие ограничения остались

- Мягкое изменение скорости применяется частично: `PlaybackParameters` также
  несёт высоту тона, и для аудио-контента смена скорости без `PitchShifter`
  меняет тон. Здесь задаётся только скорость — для видео это ожидаемо; для
  аудио-акцента это осознанное ограничение.
- Пороги синхронизации (`smallDrift`/`mediumDrift`, `speedCorrectionFactor`,
  `maxTrustedRtt`, границы скорости) остаются дефолтами ядра, не откалиброваны
  измерениями на реальных потоках/устройствах (в архитектурном документе это
  открытый вопрос). По требованию задачи они не менялись.
- Монотонные часы `System.nanoTime` общие для процесса; оценка по-прежнему не
  фильтрует асимметрию пути (как и backend-эталон).
- Реальное end-to-end воспроизведение и синхронизация группы на
  устройстве/эмуляторе с живым backend в этом этапе **не проверялись**
  (instrumented/UI-тесты и ручной прогон не запускались). Подтверждены реализация
  и JVM-тесты, но не работа вживую.
- `ViewingPlayer` — Compose-компонент; его логика применения решений (тонкая
  обвязка над чистыми ядром и `SpeedCorrector`) отдельными JVM-тестами не
  покрыта, так как требует Media3/Android runtime.

---

## 6. Тесты и результаты сборок

### Backend

- `go build ./...` → `BUILD_OK`.
- `gofmt -l ./internal/ ./cmd/` → пусто (`GOFMT_CLEAN`).
- `VERA_TEST_DATABASE_URL='postgres://vera_test@/vera_test?host=/data/data/com.termux/files/usr/tmp&sslmode=disable' go test -count=1 ./...`
  → 23 пакета `ok`, **0 `FAIL`**, `EXIT=0`
  (лог `/data/data/com.termux/files/usr/tmp/opencode/backend_full_test2.log`).
  Включая `internal/platform/config` с новыми тестами гейта симулятора.

### Android

- `:app:compileDebugKotlin` → BUILD SUCCESSFUL.
- `:app:compileDebugUnitTestKotlin` → BUILD SUCCESSFUL.
- `:app:testDebugUnitTest` → **223 теста, 0 падений, 0 ошибок, 0 пропущено**
  (в т.ч. `ClockEstimatorTest` 9, `SpeedCorrectionTest` 10,
  `HttpPlaybackRemoteDataSourceTest` 3, `PlaybackSyncTest` 12,
  `ViewingViewModelTest` 21, `DefaultPlaybackRepositoryTest` 9).
- `:app:assembleDebug` → BUILD SUCCESSFUL;
  `app/build/outputs/apk/debug/app-debug.apk` (~15.5 МБ).
  Флаг: `-Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"` (Termux).

### Что не запускалось

- Android instrumented/UI-тесты на устройстве — не запускались.
- Ручной прогон на устройстве/эмуляторе с живым backend и WebSocket — не
  выполнялся.
- Полный end-to-end Android ↔ backend (реальный поток и синхронизация группы) —
  не выполнялся.

---

## 7. Подтверждение защиты production

- `config.Load()` возвращает ошибку, если `VERA_ENV=production` (с учётом регистра
  и пробелов) и `VERA_BILLING_SIMULATOR_ENABLED=true`. Production-сервер с
  включённым симулятором **не стартует**.
- Тесты:
  `TestLoadSimulatorDisabledInProduction`,
  `TestLoadSimulatorRejectedInProduction`,
  `TestLoadSimulatorProductionCaseInsensitive`,
  `TestLoadSimulatorToggleableOutsideProduction`,
  `TestLoadSimulatorDefaultPerEnvironment` — проходят.
- Неизвестное значение `VERA_ENV` даёт симулятор **выключенным** по умолчанию
  (`simulatorDefault` включает только `development`/`test`), что покрыто
  `TestLoadSimulatorDefaultPerEnvironment`.

---

*Принцип: реализовано утверждённое решение; неподтверждённое вживую поведение
честно обозначено как непроверенное.*
