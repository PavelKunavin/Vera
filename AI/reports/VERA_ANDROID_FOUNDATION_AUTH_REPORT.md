# Vera — Отчёт о реализации: Android Foundation & Authentication

**Дата:** 2026-12-11
**Задача:** Создать основной Android-проект `android/` (Kotlin + Compose, MVVM/UDF) и реализовать первую вертикаль — регистрацию, вход, восстановление сессии и выход через существующий Go backend.
**Статус:** реализовано; проект собирается, unit-тесты проходят, debug APK собран. Установка APK на устройство из Termux без ручного подтверждения невозможна — см. раздел 7. Commit/push не выполнялся.

---

## 1. Созданная структура

```text
android/
├── settings.gradle.kts            # pluginManagement + repositories, rootProject "Vera", include(":app")
├── build.gradle.kts               # плагины (apply false): AGP 8.8.2, Kotlin 2.2.0, Compose 2.2.0
├── gradle.properties              # jvmargs, workers, parallel=false, caching, androidx
├── gradlew / gradlew.bat          # воспроизводимый Gradle Wrapper
├── gradle/wrapper/                # gradle-wrapper.jar + .properties (Gradle 8.10.2)
├── local.properties               # sdk.dir=~/android-sdk (машино-зависимый, в .gitignore)
├── .gitignore
└── app/
    ├── build.gradle.kts           # application com.vera, compileSdk/targetSdk 35, minSdk 23, Java 17
    ├── proguard-rules.pro
    └── src/
        ├── main/
        │   ├── AndroidManifest.xml
        │   ├── java/com/vera/
        │   │   ├── app/                    # VeraApplication (composition root), MainActivity
        │   │   ├── core/
        │   │   │   ├── network/            # HttpClient, ApiException, dto/AuthDtos
        │   │   │   └── designsystem/       # VeraTheme (Material 3)
        │   │   └── feature/auth/
        │   │       ├── domain/             # User, AuthError, AuthResult, AuthRepository, AuthTokenStorage
        │   │       ├── data/               # AuthRemoteDataSource + Http-impl, DefaultAuthRepository, KeystoreAuthTokenStorage
        │   │       └── presentation/       # AuthUiState, AuthViewModel, AuthScreen, SignedInScreen, SessionStatusScreens, AuthRoot, AuthErrorMessages
        │   └── res/
        │       ├── values/                 # strings.xml, themes.xml
        │       └── xml/                    # network_security_config.xml (production-safe default)
        ├── debug/res/xml/                  # network_security_config.xml (loopback cleartext only)
        └── test/java/com/vera/feature/auth/ # JVM unit-тесты (presentation + data)
```

Создан ровно один Gradle-модуль `:app`. Пакеты сгруппированы по feature (`feature/auth`), внутри — domain/data/presentation. Пустых пакетов нет. Старый прототип `.test/android-compose` не изменялся.

---

## 2. Принятые технические решения

1. **Один модуль `:app`, ручной composition root.** Без Hilt/Koin — граф зависимостей собирается в `VeraApplication` (ленивые синглтоны). Это соответствует архитектурному решению (ручное внедрение на старте).
2. **UDF + StateFlow.** `AuthViewModel` владеет единственным `MutableStateFlow<AuthUiState>`; UI (`AuthRoot`) только собирает состояние и вызывает методы. HTTP-запросов в Composable нет.
3. **Единая модель состояния экрана.** `AuthUiState` — sealed-иерархия фаз `RestoringSession / SessionCheckFailed / SignedOut(AuthFormState) / SignedIn`. Экран — чистая функция состояния, «навигации» как отдельного слоя нет.
4. **Разделение слоёв.** domain не знает про HTTP и Android; data владеет HTTP и токеном; presentation зависит только от абстракций `AuthRepository`/`AuthError`. Это позволяет тестировать логику на JVM.
5. **HTTP-клиент — OkHttp 4.12.0 + Gson 2.11.0.** OkHttp — стабильный, JVM-only, без нативного кода (собирается и запускается на Android ARM64). Gson уже был в кэше окружения; для небольшого строго типизированного набора DTO достаточно.
6. **Токен — Android Keystore (AES/GCM).** Ключ не экспортируется из Keystore; на диске (private SharedPreferences) лежит только шифротекст. Обычный незашифрованный SharedPreferences не используется.
7. **Различение ошибок.** `ApiException` (Network/Unauthorized/Validation/Server) → `AuthError` (Network/Unauthorized/Validation/Server/NoSession) → пользовательское сообщение. Сетевые, серверные и валидационные ошибки различаются.
8. **Таймауты и отсутствие авто-ретраев.** connect 10s, read/write 15s, call 30s; `retryOnConnectionFailure(false)`. Бесконечного повтора нет.
9. **Отмена запросов.** Все обращения к backend выполняются в `viewModelScope`; при очистке ViewModel корутины отменяются.
10. **BASE_URL — в BuildConfig**, а не разбросан по исходникам: debug `http://127.0.0.1:8080`, release-заглушка `https://api.vera.example`.
11. **Backend не изменялся.** Использованы существующие контракты identity.

---

## 3. Использованные зависимости и версии

| Компонент | Версия | Плагин/подключение |
|---|---|---|
| Android Gradle Plugin | 8.8.2 | `build.gradle.kts` (root) |
| Kotlin | 2.2.0 | `org.jetbrains.kotlin.android` |
| Kotlin Compose plugin | 2.2.0 | `org.jetbrains.kotlin.plugin.compose` |
| Gradle | 8.10.2 | Wrapper |
| compileSdk / targetSdk | 35 | app |
| minSdk | 23 | app |
| Java bytecode | 17 | `compilerOptions.jvmTarget = JVM_17` |
| Compose BOM | 2025.06.01 | `androidx.compose:compose-bom` |
| Compose UI / Material3 | 1.8.3 / 1.3.2 (из BOM) | `ui`, `ui-graphics`, `ui-tooling-preview`, `material3` |
| activity-compose | 1.10.1 | |
| lifecycle-runtime-compose | 2.8.7 | collectAsStateWithLifecycle |
| lifecycle-viewmodel-compose | 2.8.7 | |
| core-ktx | 1.13.1 | |
| kotlinx-coroutines-android | 1.8.0 | |
| OkHttp | 4.12.0 | HTTP-клиент |
| Gson | 2.11.0 | JSON DTO |
| JUnit | 4.13.2 | unit-тесты |
| kotlinx-coroutines-test | 1.8.0 | `runTest`, `StandardTestDispatcher` |

Версии AGP/Kotlin/Compose не менялись относительно согласованной отправной точки. Новых тяжёлых зависимостей не вводилось.

---

## 4. Реализованные endpoints

Использованы строго существующие контракты identity (сверено с `backend/internal/identity/httpapi` и `backend/README.md`):

| Операция клиента | Метод/путь | Успех | Тело ответа |
|---|---|---|---|
| Регистрация | `POST /auth/register` | 201 | `{account:{id,email,createdAt,updatedAt}, token, expiresAt}` |
| Вход | `POST /auth/login` | 200 | то же |
| Текущий пользователь | `GET /me` | 200 | `{id,email,createdAt,updatedAt}` |
| Выход | `POST /auth/logout` | 204 | — |

- Все защищённые запросы: `Authorization: Bearer <token>`.
- Ошибки разбираются из единого конверта `{"error":{"code","message"}}`; коды (`email_taken`, `invalid_credentials`, `invalid_email`, `invalid_password`, `unauthorized`, `internal_error`, …) влияют на пользовательское сообщение.
- `expiresAt` принимается в ответе, но на этом этапе не используется для превентивного истечения (см. ограничения).

---

## 5. Безопасность хранения токена

- **Keystore, а не открытый SharedPreferences.** `KeystoreAuthTokenStorage` шифрует токен ключом AES-256 в Android Keystore (ключ не покидает Keystore). На диск пишется только Base64(IV ‖ ciphertext) в private SharedPreferences.
- **Перезапись случайным IV** на каждую запись; GCM с 128-битным тегом.
- **Безопасный отказ.** При повреждённом значении или инвалидации ключа чтение возвращает null, значение удаляется, пользователь проходит вход заново — приложение не падает.
- **Токен не попадает в логи/UI.** В исходниках нет `Log.`/`println`/`printStackTrace`; токен не кладётся в UI-состояние и не выводится на экраны. Пароль передаётся только в теле запроса на register/login.
- **Очистка при выходе и при 401.** Выход всегда очищает токен (даже если backend-вызов упал). При 401 во время восстановления сессии токен удаляется.

---

## 6. Результаты сборки и тестов

Все команды выполнялись в `android/` через Wrapper, с `ANDROID_HOME=~/android-sdk` и обязательным для Termux параметром `-Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"`.

```bash
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

Результаты:

- **Kotlin compilation** — успешно (`compileDebugKotlin`, `compileDebugUnitTestKotlin`).
- **Unit tests** — `BUILD SUCCESSFUL`. Итог: **22 теста, 0 failures, 0 errors**:
  - `com.vera.feature.auth.presentation.AuthViewModelTest` — 11 тестов;
  - `com.vera.feature.auth.data.DefaultAuthRepositoryTest` — 11 тестов.
- **Debug APK** — собран: `app/build/outputs/apk/debug/app-debug.apk` (~10.9 МБ), подписан debug-ключом (`META-INF/CERT.RSA`).
- **Gradle configuration** — успешно (`./gradlew help`).
- **Android manifest** — проверен `aapt2 dump badging`: package `com.vera`, label `Vera`, minSdk 23, targetSdk 35, `INTERNET`, `MainActivity` (launcher), `ABI`. Debug-вариант содержит `network_security_config`, разрешающий cleartext **только** для `127.0.0.1` и `localhost`.
- **Отсутствие секретов** — grep по `app/src/main`: нет логирования, нет вывода токена/пароля.

Покрытые тестами сценарии: успешный вход, успешная регистрация, неверные credentials, восстановление сессии, обращение с 401 (сброс токена), временная сетевая ошибка (токен не теряется), выход и очистка токена, конфликт email, блокировка submit при пустых полях, переходы между состояниями и режимами формы.

### Проверка APK (вместо установки)

```bash
$PREFIX/bin/aapt2 dump badging app/build/outputs/apk/debug/app-debug.apk
# package: name='com.vera' versionCode='1' versionName='0.1.0'
# minSdkVersion:'23' targetSdkVersion:'35' application-label:'Vera'
```

---

## 7. Известные ограничения Termux

1. **Сборка требует override aapt2.** Пакетный `aapt2` из Google Maven — x86_64 и падает на ARM64 (`syntax error: unexpected '('`). Решение — документированный параметр `-Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"` (Termux-бинарь). Без него сборка падает на `processDebugResources`.
2. **Установка APK из Termux невозможна без ручного шага.** Проверено:
   - `~/android-sdk/platform-tools/adb` и binutils из build-tools — x86_64 (`Exec format error`), не запускаются на ARM64;
   - Termux-`adb` (1.0.41) не видит устройства и не может подключиться к loopback (`Connection refused`);
   - `/system/bin/pm install` из UID приложения Termux отклоняется: SELinux не даёт `system_server` читать данные Termux/`/sdcard` (`Unable to open file`), а установка через stdin/сессии блокируется `Permission Denial ... INTERACT_ACROSS_USERS_FULL` / `NullPointerException`;
   - `termux-open app-debug.apk` открывает системный установщик (требуется подтверждение пользователем на экране).
   
   **Вывод:** APK собирается и подписывается корректно; фактическая установка требует либо интерактивного подтверждения, либо root/ADB-подключения, недоступных в этом headless-контексте. Установка на устройство не выполнялась автоматически и не выдаётся за выполненную.
3. **Ресурсы.** Gradle-демон ограничен `-Xmx1536m`, `workers.max=2`, `parallel=false` — под ограниченную память Termux.
4. **`go test` для backend не запускался** — backend уже прошёл полный набор тестов и интеграционный сценарий в предыдущей задаче; конкретной причины повторять не было.

---

## 8. Команды для сборки и установки APK

Сборка (Termux, ARM64):

```bash
cd android
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
# APK: android/app/build/outputs/apk/debug/app-debug.apk
```

Установка на устройство (на выбор, требует возможностей, недоступных в headless-Termux):

```bash
# 1) Через системный установщик (подтвердить на экране):
termux-open app/build/outputs/apk/debug/app-debug.apk

# 2) Через ADB (если есть рабочее подключение устройства):
adb install -r app/build/outputs/apk/debug/app-debug.apk

# 3) Из оболочки с правами shell/root:
pm install -r /data/local/tmp/vera-debug.apk
```

Backend для связи с debug-сборкой слушает loopback на том же устройстве:

```bash
cd backend
VERA_HTTP_ADDR=127.0.0.1:8080 ./vera-server
# BASE_URL debug-сборки: http://127.0.0.1:8080
```

---

## 9. Что осталось для следующего этапа

- Фактическая установка APK и ручная проверка сквозного сценария на устройстве (регистрация → вход → перезапуск → восстановление → выход): требует интерактивного подтверждения/ADB/root.
- Учёт `expiresAt`: превентивное истечение сессии.
- Основной авторизованный интерфейс и feature-разделы (кинозалы, чат, просмотр) — сознательно вне этого этапа.
- Возможная унификация клиентского HTTP-слоя при появлении общих нужд (пагинация, общий конверт ошибок).
- Сетевые интеграционные тесты против реального backend (сейчас бизнес-логика покрыта JVM-тестами с фейками; HTTP-маппинг проверяется по контракту).
