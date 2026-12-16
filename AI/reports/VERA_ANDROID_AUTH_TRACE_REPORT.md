# Vera — Отчёт: временная диагностическая трассировка Android Auth

**Дата:** 2026-12-13
**Задача:** Добавить временную (съёмную) диагностическую трассировку запросов авторизации в Android-клиент, чтобы установить источник преждевременного закрытия HTTP-соединения и понять причину повторной отправки регистрации. **Бизнес-логику не менять; backend и БД не трогать.**
**Статус:** реализовано; сборка `assembleDebug` успешна; unit-тесты 41/41 проходят. Commit/push не выполнялся.

---

## 1. Изменённые и созданные файлы

**Создано (2):**
- `android/app/src/main/java/com/vera/core/network/AuthTrace.kt` — трассировщик: приёмник `AuthTraceSink`, объект `AuthTrace` с уникальными ID (`nextId`) и записью строк `event key=value`. Приёмник по умолчанию — no-op, поэтому JVM-тесты (без `android.util.Log`) не затрагиваются.
- `android/app/src/main/java/com/vera/core/network/LogcatAuthTraceSink.kt` — приёмник в Logcat под тегом `VeraAuthTrace`, только в `BuildConfig.DEBUG`.

**Изменено (6):**
| Файл | Что добавлено |
|---|---|
| `core/network/HttpClient.kt` | трассировка начала/конца/ошибки вокруг `execute()`; OkHttp `EventListener` (`AuthTraceEventListener`) на DNS/connect/request/response/callFailed/canceled; фабрика подключена через `eventListenerFactory` |
| `feature/auth/data/HttpAuthRemoteDataSource.kt` | трассировка `httpds.executeStart` / `executeEnd` / `executeFailed` (метод, путь, длительность, код, тип исключения, флаг interrupt); импорт `AuthTrace` |
| `feature/auth/presentation/AuthViewModel.kt` | `enum AuthSubmitSource { Button, Ime, Unknown }`; перегрузка `submit(source)`; `vm.submitStart` / `vm.submitIgnored` / `vm.submitEnd` / `vm.submitCancelled`; `onCleared` → `vm.cleared` |
| `feature/auth/presentation/AuthScreen.kt` | `onSubmitSource: (AuthSubmitSource) -> Unit = { onSubmit() }`; кнопка → `Button`, IME Done → `Ime` |
| `feature/auth/presentation/AuthRoot.kt` | `onSubmitSource = viewModel::submit` (проброс источника) |
| `app/VeraApplication.kt` | установка `LogcatAuthTraceSink` в `onCreate()` |

Все участки помечены комментарием `AUTH-TRACE` для последующего удаления одним движением (см. §6).

**Не менялись:** контракты `AuthRepository`/`AuthRemoteDataSource`, таймауты OkHttp (connect 10 с / read 15 с / write 15 с / call 30 с), порядок и логика регистрации/логина, backend, БД.

---

## 2. Результат проверки (разрешённые команды)

Команда:
```
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

- **BUILD SUCCESSFUL** (1m 56s).
- **Тесты: 41 пройдено, 0 провалов, 0 ошибок, 0 пропущено.**
  - `DefaultAuthRepositoryTest` — 19
  - `NetworkDiagnosticTest` — 8
  - `AuthViewModelTest` — 14
- **APK:** `android/app/build/outputs/apk/debug/app-debug.apk` (≈10.9 МБ, пересобран `2026-12-13 14:30`).

Замечание о D8: в выводе первого прогона присутствовал фрагмент стека от `com.android.tools.r8.D8`, однако задача завершилась `BUILD SUCCESSFUL`; повторный прогон `:app:assembleDebug` (up-to-date) предупреждения **не** воспроизвёл. На результат сборки это не влияло.

Существующие тесты и интерфейсы сохранены: `AuthViewModelTest` вызывает `vm.submit()` без аргументов — оставлена перегрузка-обёртка `fun submit() = submit(AuthSubmitSource.Unknown)`; у `AuthScreen` новый параметр имеет значение по умолчанию.

---

## 3. Какие события трассируются

Все строки идут в Logcat с тегом **`VeraAuthTrace`**. Формат: `событие поле=значение …`. Секреты (email, пароль, токены, заголовки, тела) **нигде не логируются** — только метод, путь, длительности, коды, ошмётные адреса и типы исключений.

**ViewModel (`AuthViewModel`):**
- `vm.submitStart id=submit-N source=Button|Ime|Unknown mode=Login|Register`
- `vm.submitIgnored source=… reason=canSubmit=false isSubmitting=…` — отправка пришла, пока запрос уже выполнялся (сигнал повторной отправки)
- `vm.submitEnd id=… source=… result=Success|Failure`
- `vm.submitCancelled id=… source=…` — coroutine отменена (перевыброс `CancellationException` без проглатывания)
- `vm.cleared instance=<hashCode>` — уничтожение ViewModel (при пересоздании экрана появится новый instance)

**Data source (`HttpAuthRemoteDataSource`):**
- `httpds.executeStart method=… path=…`
- `httpds.executeEnd method=… path=… durationMs=… code=…`
- `httpds.executeFailed method=… path=… durationMs=… ex=<SimpleName> interrupted=true|false` — `ex` различает `SocketTimeoutException` / иной `IOException` / `IllegalStateException`; `interrupted` указывает на отмену через прерывание потока.

**HTTP-транспорт (`HttpClient` + `AuthTraceEventListener`):**
- `http.executeStart` / `http.executeEnd` (метод, путь, код, длительность) / `http.executeFailed` (метод, путь, длительность, тип исключения)
- `okhttp.dnsStart` / `okhttp.dnsEnd addresses=N`
- `okhttp.connectStart host=… port=…` / `okhttp.connectEnd protocol=…` / `okhttp.connectFailed ex=…`
- `okhttp.requestStart` / `okhttp.requestBodyEnd bytes=N`
- `okhttp.responseHeadersStart` / `okhttp.responseHeadersEnd code=…`
- `okhttp.callFailed ex=…` / `okhttp.canceled`

---

## 4. Как собрать и установить диагностическую сборку

```bash
cd android
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"

# установить (debug-вариант, cleartext для 127.0.0.1/localhost уже разрешён)
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

Запустить лог **до** нажатия кнопки:

```bash
adb logcat -c
adb logcat -s VeraAuthTrace:V
```

(Если `adb` недоступен, тег читается любым logcat-фронтендом; имя тега — `VeraAuthTrace`.)

---

## 5. Что прислать после одной попытки регистрации

Сделать **ровно одну** попытку «Зарегистрироваться», затем прислать весь вывод `VeraAuthTrace` за этот интервал:

```bash
adb logcat -d -s VeraAuthTrace:V | tail -80
```

Приоритет по строкам (по ним и однозначно определится источник):
1. `vm.submitStart … source=…` — одна или **две** (сколько отправок и откуда: `Button` или `Ime`).
2. `vm.submitIgnored …` — если есть, значит вторая отправка пришла при уже активном запросе.
3. `httpds.executeStart` → последующая пара (`executeEnd` | `executeFailed ex=… interrupted=…`) — где и как оборвалось и признак отмены.
4. `okhttp.connectEnd` / `okhttp.responseHeadersEnd` — дошёл ли запрос до ответа сервера.
5. `okhttp.callFailed …` / `okhttp.canceled …` — что именно закрыло вызов/соединение.
6. `vm.cleared instance=…` — был ли уничтожен ViewModel (пересоздание экрана).

---

## 6. Как отличить повторную отправку от отмены уже идущего запроса

- **Повторная отправка:** две (или более) строки `vm.submitStart` с разными `id`. Если вторая пришла, пока первая активна (`isSubmitting=true`), она гасится guard'ом и появляется `vm.submitIgnored`. Если вторая пришла от **нового** экземпляра `AuthViewModel` (между ними — `vm.cleared`), guard отсутствует и будет полноценный второй `vm.submitStart` + второй `httpds.executeStart`.
- **Отмена уже идущего запроса:** одиночный `vm.submitStart`, далее `vm.submitCancelled id=…` (корутина отменена) и/или `httpds.executeFailed … interrupted=true` без предшествующего `okhttp.responseHeadersEnd`.

Эти два сценария дают непересекающиеся наборы строк, поэтому различаются однозначно.

---

## 7. Как удалить диагностику (одним блоком)

1. Удалить `core/network/AuthTrace.kt` и `core/network/LogcatAuthTraceSink.kt`.
2. Удалить строку задачи `:AuthTrace.install(LogcatAuthTraceSink())` в `VeraApplication.kt` и импорты `AuthTrace`/`LogcatAuthTraceSink`.
3. Удалить в `HttpClient.kt` строку `.eventListenerFactory(AuthTraceEventListener.Factory)`, класс `AuthTraceEventListener` и трассировку в `execute()`; импорты `EventListener`, `Call`, `Protocol`, `InetAddress`, `InetSocketAddress`, `Proxy`.
4. Удалить трассировку в `HttpAuthRemoteDataSource.execute()` и импорт `AuthTrace`.
5. В `AuthViewModel.kt` удалить `enum AuthSubmitSource` и трассировку, оставив прежнюю сигнатуру/логику `submit()` (перегрузка без аргумента может быть удалена).
6. В `AuthScreen.kt` вернуть `onClick = onSubmit` и `KeyboardActions(onDone = { onSubmit() })`, удалить `onSubmitSource`; в `AuthRoot.kt` удалить `onSubmitSource = viewModel::submit`.

Все эти участки помечены `AUTH-TRACE`, поэтому находятся одним `grep -rn "AUTH-TRACE" android/`.

---

## 8. Ограничения (соблюдены)

- Бизнес-логика регистрации/логина не изменена.
- Backend и БД не изменялись.
- Таймауты не увеличивались (остались 10/15/15/30 с).
- `CancellationException` не проглатывается — перевыбрасывается на всех путях, добавлен только лог перед перевыбросом.
- Секреты (email/пароль/токены/заголовки/тела) не логируются.
- Постоянной сложной системы логирования нет; трассировка съёмная, единым блоком.
- Commit/push/reset/checkout/clean не выполнялись.

## 9. Что осталось не сделанным

- Не выполнялся запуск на устройстве и не собирался лог `VeraAuthTrace` (нет `adb`/логcat в среде Termux). Это ожидаемое ограничение: требуемые строки логов нужно снять после установки сборки на устройство (§5). Ранее предпринятые попытки чтения logcat показали, что бинарник `logcat` в PATH недоступен.

## 10. Следующий шаг (после получения логов)

По строкам из §5 определить источник и в зависимости от набора:
- два `vm.submitStart` без `vm.cleared` → дублированное событие UI (кнопка + IME);
- два `vm.submitStart` с `vm.cleared` между ними → пересоздание экрана/ViewModel (guard сбрасывается);
- `vm.submitCancelled` / `httpds.executeFailed interrupted=true` без `okhttp.responseHeadersEnd` → отмена клиентом в середине запроса;

и **только затем** предложить минимальное исправление (не реализуя его до согласования).
