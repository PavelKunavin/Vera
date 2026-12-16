# Vera — Отчёт: исправление падения Android-приложения при входе/регистрации

**Дата:** 2026-12-12
**Задача:** Устранить аварийное завершение приложения при нажатии «Войти»/«Зарегистрироваться», найти первопричину, исправить в Android-коде, не меняя backend и архитектуру.
**Статус:** первопричина установлена и исправлена; сборка и unit-тесты проходят. Commit/push не выполнялся.

---

## 1. Установленная первопричина

**Сетевой ввод-вывод выполнялся в главном потоке (UI thread) → `NetworkOnMainThreadException`.**

Цепочка вызова при нажатии кнопки:

```
AuthScreen (Button.onClick = onSubmit)
  └── AuthViewModel.submit()                        [presentation/AuthViewModel.kt]
        └── viewModelScope.launch { ... }           ← scope по умолчанию = Dispatchers.Main (главный поток)
              └── DefaultAuthRepository.login()/register()   [data/DefaultAuthRepository.kt]
                    └── HttpAuthRemoteDataSource.login()/register()  [data/HttpAuthRemoteDataSource.kt]
                          └── HttpClient.execute()  → OkHttp Call.execute()   ← БЛОКИРУЮЩИЙ вызов
```

`viewModelScope` использует `Dispatchers.Main.immediate`, а `repository` вызывался напрямую из этого корутинного контекста. Ни в одном месте `src/main` нет ни `withContext(Dispatchers.IO)`, ни какой-либо другой смены диспетчера (проверено grep по `withContext`/`Dispatchers` — совпадений в `src/main` нет). При этом:

- `HttpClient.execute()` вызывает **синхронный** `okhttp3.Call.execute()`;
- `KeystoreAuthTokenStorage` тоже выполняет блокирующие операции (Keystore, SharedPreferences).

Следовательно, при первом же сетевом обращении на главном потоке Android бросает `NetworkOnMainThreadException` — это `RuntimeException`, **не** `IOException`.

## 2. Почему приложение закрывалось

`NetworkOnMainThreadException` не перехватывался нигде:

- в `HttpAuthRemoteDataSource.execute()` ловился только `IOException` (`catch (io: IOException)`), а `NetworkOnMainThreadException` — это `RuntimeException`;
- в `DefaultAuthRepository.runAuth()` ловился только `ApiException`;
- в корутине `viewModelScope.launch { }` не было ни `CoroutineExceptionHandler`, ни общего `catch`, поэтому необработанное исключение в корутине необратимо валит приложение.

Итог: исключение уходило наверх как необработанное → процесс падал, активность закрывалась, пользователь возвращался на домашний экран Android. Поскольку запрос не успевал уйти в сокет, **backend не получал `POST /auth/register`**, и строка в `public.accounts` не появлялась. Это полностью согласуется с симптомами (backend жив: `/health/live` и `/health/ready` = 200).

Дополнительно contributing-фактор: даже при корректном диспетчере проброс непредвиденных (`non-ApiException`) исключений из корутины был бы фатальным, так как такие исключения нигде не превращались в состояние ошибки.

---

## 3. Какие файлы изменены

Основной код:

- `android/app/src/main/java/com/vera/feature/auth/data/DefaultAuthRepository.kt`
- `android/app/src/main/java/com/vera/feature/auth/data/HttpAuthRemoteDataSource.kt`
- `android/app/src/main/java/com/vera/feature/auth/presentation/AuthViewModel.kt`

Тесты:

- `android/app/src/test/java/com/vera/feature/auth/data/DefaultAuthRepositoryTest.kt`
- `android/app/src/test/java/com/vera/feature/auth/data/FakeAuthRemoteDataSource.kt`
- `android/app/src/test/java/com/vera/feature/auth/presentation/AuthViewModelTest.kt`
- `android/app/src/test/java/com/vera/feature/auth/presentation/FakeAuthRepository.kt`

Отчёт: `AI/reports/VERA_ANDROID_AUTH_CRASH_FIX_REPORT.md`.

Backend, `.test/android-compose`, Gradle-конфигурация, manifest, network security config, `BuildConfig` — **не изменялись**.

---

## 4. Что именно исправлено

### 4.1. Перенос блокирующего I/O с главного потока (главное исправление)

`DefaultAuthRepository` теперь принимает диспетчер (`ioDispatcher: CoroutineDispatcher = Dispatchers.IO`) и выполняет **каждую** операцию внутри `withContext(ioDispatcher)`:

- `register()` / `login()` — через общий `runAuth { ... }` в `withContext(ioDispatcher)`;
- `restoreSession()` — целиком в `withContext(ioDispatcher)`;
- `logout()` — целиком в `withContext(ioDispatcher)`.

Это устраняет корневую причину: сетевые запросы и обращения к Keystore/SharedPreferences больше не выполняются на UI-потоке, поэтому `NetworkOnMainThreadException` возникнуть не может.

### 4.2. Непробрасывание неожиданных исключений (defense in depth)

- В `DefaultAuthRepository` на каждом пути добавлен `catch (_: Exception)`, который превращает неожиданный сбой в `AuthResult.Failure(AuthError.Server)`. При этом `CancellationException` **перевыбрасывается отдельно** (`catch (cancel: CancellationException) { throw cancel }`) — отмена корутины сохраняет своё поведение и не «глотается».
- В `AuthViewModel` тела обеих `launch { }` обёрнуты так, что неожиданное исключение становится видимым состоянием (`AuthError.Server` → форма показывает ошибку), а не падением приложения:
  - `submit()` → `SignedOut(form.copy(isSubmitting = false, error = Server))`;
  - `restoreSession()` → `SessionCheckFailed(Server)`.
- В `HttpAuthRemoteDataSource.execute()` убрана «возвращаемо-через-throw-в-use» ветка; добавлен отдельный `catch (IllegalStateException)` (OkHttp может бросить его для некорректного/повторно исполненного запроса) и ветка `!isSuccessful` явно бросает типизированную ошибку. Ответ по-прежнему всегда закрывается (`response.use { }`).

### 4.3. Что сохранено

- Архитектура и слои не менялись: `AuthViewModel → AuthRepository → AuthRemoteDataSource`, ручной composition root.
- Безопасное хранение токена (Keystore AES/GCM) не отключалось и не ослаблялось.
- `catch`-блоки не «пустые»: каждый либо маппит ошибку в доменное состояние, либо снабжён комментарием с обоснованием (logout обязан очистить токен локально).
- Новых зависимостей не добавлено.

---

## 5. Результаты сборки и тестов

Команда (как указано в задаче):

```bash
cd android
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

- **`BUILD SUCCESSFUL`.**
- **Unit-тесты: 28, 0 failures, 0 errors** (было 22; добавлено 6 на crash-safety):
  - `com.vera.feature.auth.data.DefaultAuthRepositoryTest` — **14** тестов (в т.ч. 3 новых: непредвиденный `RuntimeException`/`IllegalStateException` при login/register/restore не пробрасывается, а маппится в `AuthError.Server`; при restore токен не теряется);
  - `com.vera.feature.auth.presentation.AuthViewModelTest` — **14** тестов (в т.ч. 3 новых: неожиданный сбой при `submit` → форма показывает `Server` и не «залипает» в `isSubmitting`; неожиданный сбой при `restoreSession` → `SessionCheckFailed(Server)`; неожиданный сбой при `logout` всё равно возвращает на экран входа).
- **Debug APK** собран и перезаписан: `android/app/build/outputs/apk/debug/app-debug.apk` (~10.9 МБ).

Проверка итоговой конфигурации APK (`$PREFIX/bin/aapt2 dump badging/xmltree`):

- `package: name='com.vera' versionCode='1' versionName='0.1.0'`, `minSdkVersion:'23'`, `targetSdkVersion:'35'`;
- `uses-permission: android.permission.INTERNET`;
- launcher-активность `com.vera.app.MainActivity`;
- `res/xml/network_security_config.xml`: `base-config cleartextTrafficPermitted=false` + `domain-config cleartextTrafficPermitted=true` только для `127.0.0.1` и `localhost`;
- `BuildConfig.BASE_URL = "http://127.0.0.1:8080"` (debug).

### Проверка BASE_URL для одного устройства

Адрес `http://127.0.0.1:8080` корректен для случая «приложение и backend на одном физическом Android-устройстве»: loopback-интерфейс устройства указывает на тот же хост, где слушает Termux-backend. Debug-сборка это позволяет через `network-security-config` (cleartext только для loopback). Изменения `BASE_URL` не требовались.

На Android 10+ фоновые процессы могут ограничиваться, поэтому backend в Termux должен быть запущен и активен в момент запроса; если сервер остановлен, приложение теперь покажет «Cannot reach the server…» вместо падения — это ожидаемое поведение.

---

## 6. Что осталось проверить вручную на устройстве

Автоматически (в этом окружении) проверить нельзя — нет интерактивной установки/ADB; поэтому перечисленное ниже **не заявляется как проверенное**:

1. Установить новую APK и открыть приложение.
2. Зарегистрировать нового пользователя → убедиться, что появляется строка в `public.accounts` (backend в Termux запущен).
3. Войти существующим пользователем.
4. Убить приложение и перезапустить → сессия восстанавливается (`GET /me`).
5. Выйти → возврат на экран входа; токен очищен.
6. Проверить сценарий с остановленным backend: показывается ошибка сети, приложение **не закрывается**.
7. Проверить неверный пароль: показывается «Incorrect email or password», приложение не закрывается.

---

## Резюме пользователю

**Причина падения:** приложение выполняло блокирующий сетевой запрос OkHttp **на главном (UI) потоке**, потому что `viewModelScope` работает в главном потоке, а вызовы репозитория нигде не переключали диспетчер. Android бросал `NetworkOnMainThreadException`, который не перехватывался → приложение закрывалось, запрос до backend не доходил, и запись в `accounts` не создавалась.

**Исправление:** все операции `AuthRepository` теперь выполняются в `withContext(Dispatchers.IO)`, а любые неожиданные исключения превращаются в видимое состояние ошибки (`AuthError.Server`) на обоих уровнях — репозитория и ViewModel. Отмена корутин не «глотается». Архитектура, Keystore-хранилище и `BASE_URL` сохранены.

**Проверки:** `BUILD SUCCESSFUL`; unit-тестов 28, все зелёные; APK собран и подписан; manifest/network-config/BASE_URL подтверждены через `aapt2`.

### Установка новой APK

```bash
cd ~/Vera/android
export ANDROID_HOME="$HOME/android-sdk"

# Сборка (и тесты):
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"

# Установка на устройство (любой доступный способ):
# 1) через системный установщик (подтвердить на экране):
termux-open app/build/outputs/apk/debug/app-debug.apk
# 2) через ADB, если есть подключение:
adb install -r app/build/outputs/apk/debug/app-debug.apk
# 3) из shell/root:
pm install -r /data/local/tmp/vera-debug.apk

# Убедиться, что backend запущен на loopback:
cd ~/Vera/backend && VERA_HTTP_ADDR=127.0.0.1:8080 ./vera-server
```

Git commit/push не выполнялся.
