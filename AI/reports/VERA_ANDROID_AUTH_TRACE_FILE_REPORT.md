# Vera — Отчёт: диагностический журнал Auth без Logcat

**Дата:** 2026-12-13
**Задача:** Сделать временный диагностический журнал AUTH-TRACE доступным прямо из приложения (файловый приёмник в приватном хранилище + кнопка «Copy diagnostic journal» в debug-сборке), не меняя бизнес-логику авторизации/регистрации, backend, таймауты и обработку `CancellationException`.
**Статус:** реализовано; unit-тесты 47/47 проходят; debug APK собран. Commit/push не выполнялся.

---

## 1. Предпосылка задачи

Logcat на устройстве недоступен (`logcat -d -s VeraAuthTrace:V` пуст), поэтому клиентскую последовательность событий снять было нельзя. Добавлен второй, независимый от Logcat канал: запись в файл в приватном хранилище приложения и копирование журнала в буфер обмена по кнопке.

Backend при этом уже подтверждал `context canceled` (register: 808 мс, HTTP 500; login: 6 мс), т.е. сервер видел отмену клиентом — источник отмены следовало искать на клиенте.

---

## 2. Изменённые и созданные файлы

**Создано (3):**
| Файл | Назначение |
|---|---|
| `core/network/FileAuthTraceSink.kt` | Файловый приёмник AUTH-TRACE: дописывает события в приватный файл (по умолчанию `files/auth-trace.log`), потокобезопасно, с ограничением размера 256 КБ и отбрасыванием самых старых строк по границе строки |
| `core/network/CompositeAuthTraceSink.kt` | Фан-аут одной строки сразу в Logcat и файл; умеет читать журнал у первого приёмника, который его предоставляет |
| `app/src/test/java/com/vera/core/network/FileAuthTraceSinkTest.kt` | JVM-тесты файлового приёмника: потокобезопасность, ограничение размера, отсутствие секретов |

**Изменено (5):**
| Файл | Что добавлено |
|---|---|
| `core/network/AuthTrace.kt` | интерфейс `AuthTraceJournalReader` (read/clear); `AuthTrace` его реализует и делегирует установленному приёмнику; сохраняет прежний API `nextId`/`log`/`install` |
| `feature/auth/presentation/AuthScreen.kt` | необязательный параметр `onCopyDiagnostics: (() -> Unit)? = null`; debug-кнопка «Copy diagnostic journal» с подтверждением «Diagnostic journal copied» |
| `feature/auth/presentation/AuthRoot.kt` | проброс `onCopyDiagnostics` в `AuthScreen` |
| `app/VeraApplication.kt` | установка `CompositeAuthTraceSink(LogcatAuthTraceSink(), FileAuthTraceSink(...))`; свойство `authTraceJournalReader` для чтения журнала |
| `app/MainActivity.kt` | debug-only лямбда: чтение журнала и копирование в буфер обмена (`ClipboardManager`); в release — `null` (кнопка скрыта) |

Все временные участки помечены комментарием `AUTH-TRACE` (находятся одним `grep -rn "AUTH-TRACE" android/`).

**Не менялись:** `AuthViewModel`, `HttpAuthRemoteDataSource`, `HttpClient` (их трассировка из прошлой задачи осталась как есть), бизнес-логика авторизации/регистрации, backend, БД, таймауты OkHttp (10/15/15/30 с), обработка `CancellationException`.

---

## 3. Как это работает

```
AuthTrace.log(...)                     (существующие call-sites: ViewModel / data source / OkHttp EventListener)
   └── установленный sink = CompositeAuthTraceSink
         ├── LogcatAuthTraceSink   → тег "VeraAuthTrace"   (сохранён, пункт 7 задания)
         └── FileAuthTraceSink     → files/auth-trace.log  (новый канал без Logcat)
                                       ▲
кнопка "Copy diagnostic journal" ──────┘  AuthTrace.readJournal() → ClipboardManager
```

- **Файл:** `context.filesDir/auth-trace.log` — приватное хранилище приложения (`/data/data/com.vera/files/`), недоступно другим приложениям без root.
- **Формат строки:** `HH:mm:ss.SSS <событие> ключ=значение …` (напр. `15:11:02.481 vm.submitStart id=submit-1 source=Button mode=Register`).
- **Копирование:** кнопка берёт текущее содержимое файла через `AuthTrace.readJournal()` и кладёт его в буфер обмена как обычный текст под именем «Vera auth trace».

---

## 4. Проверки (разрешено заказчиком)

Команда:
```
./gradlew :app:testDebugUnitTest :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"
```

- **BUILD SUCCESSFUL** (48 s).
- **Тесты: 47 пройдено, 0 провалов/ошибок** (было 41 → +6 новых):
  - `FileAuthTraceSinkTest` — **6**
  - `DefaultAuthRepositoryTest` — 19
  - `NetworkDiagnosticTest` — 8
  - `AuthViewModelTest` — 14
- **APK:** `android/app/build/outputs/apk/debug/app-debug.apk` (≈10.9 МБ, `2026-12-13 15:11`).

### 4.1 Потокобезопасность (проверено)
Тест `concurrent writes are thread-safe and leave only whole lines`: 8 потоков × 200 записей одновременно; все непустые строки — целые записи `vm.submitEnd id=submit-… result=Success`, «рваных» строк нет. В реализации все чтения/записи файла (Logcat-поток OkHttp, главный поток ViewModel, IO-поток data source) защищены единым мьютексом `synchronized(lock)`; чтение журнала для кнопки берёт тот же блокировка.

### 4.2 Ограничение размера 256 КБ (проверено)
Тест `file never exceeds the configured maximum`: после ~2000 записей с длинными строками размер файла ≤ заданного максимума, а первая строка журнала — целая (частичная строка, оставшаяся после усечения, отбрасывается). Реализация: при превышении `maxBytes` читаются байты, берётся «хвост» на `maxBytes`, отрезается всё до первого `\n`, остаток пишется обратно.

### 4.3 Отсутствие секретов (проверено)
- Тест `journal lines carry no credentials`: журнал не содержит `password`, `authorization`, `Bearer`, символа `@`.
- Сам трассировщик получает только метод, путь, длительности, источник и **тип** исключения; тела, заголовки (включая `Authorization`), email, пароль и токены ни в один приёмник не передаются (это следует из текущих call-sites в `AuthViewModel`/`HttpAuthRemoteDataSource`/`HttpClient`).

### 4.4 Примечание о D8
В сборке присутствует предупреждение `WARNING: D8: Unexpected error during rewriting of Kotlin metadata for class 'com.vera.feature.auth.presentation.AuthViewModel$logout$1'`. Оно **нефатально** (сборка `BUILD SUCCESSFUL`) и относится к переписыванию Kotlin-метаданных D8, а не к логике; к добавленной диагностике не относится.

---

## 5. Как установить и получить журнал

### Сборка и установка
```bash
cd android
export ANDROID_HOME="$HOME/android-sdk"
./gradlew :app:assembleDebug \
  -Pandroid.aapt2FromMavenOverride="$PREFIX/bin/aapt2"

adb install -r app/build/outputs/apk/debug/app-debug.apk
```

### Получение журнала после одной попытки
1. Запустить приложение.
2. Сделать **ровно одну** попытку входа или регистрации (заполнить email/пароль, нажать «Sign in»/«Sign up»; либо IME «Done»).
3. На экране авторизации нажать кнопку **«Copy diagnostic journal»** (появится подтверждение «Diagnostic journal copied»).
4. Вставить буфер обмена в любое поле или файл. Быстрые способы:
   - **из Termux:** если на устройстве есть `termux-clipboard-get` (пакет `termux-api`):
     ```bash
     termux-clipboard-get > /data/data/com.termux/files/home/auth-trace.txt
     ```
   - **без Termux:** вставить в любое текстовое поле и переслать себе (например, заметка/мессенджер), либо прочитать файл с root:
     ```bash
     cat /data/data/com.vera/files/auth-trace.log
     ```

### Что должно быть в журнале
Полная клиентская последовательность: `vm.submitStart` → `httpds.executeStart/End|Failed` → `http.execute*` → `okhttp.dns*/connect*/request*/response*/callFailed/canceled` → `vm.submitEnd`/`vm.submitCancelled`, плюс `vm.cleared` и строки `vm.submitIgnored`.

### Как читать результат
- **Две строки `vm.submitStart`** с разными `id` → две отдельные отправки (повторная регистрация). Если между ними нет `vm.cleared` — дубль события UI; если есть `vm.cleared` — пересоздание ViewModel/экрана сбросило guard.
- **`vm.submitIgnored source=…`** → повторная отправка пришла, пока запрос ещё выполнялся, и была подавлена guard'ом.
- **`vm.submitCancelled`** и/или **`httpds.executeFailed … interrupted=true` без `okhttp.responseHeadersEnd`** → уже идущий запрос отменён клиентом.

---

## 6. Как удалить диагностику (единым блоком)

`grep -rn "AUTH-TRACE" android/` находит все участки. Удаление:
1. Удалить файлы: `AuthTrace.kt`, `LogcatAuthTraceSink.kt`, `FileAuthTraceSink.kt`, `CompositeAuthTraceSink.kt` и тест `FileAuthTraceSinkTest.kt`.
2. `VeraApplication.kt` — удалить установку sink и свойство `authTraceJournalReader` (+ импорты).
3. `MainActivity.kt` — удалить лямбду `copyDiagnostics` и её передачу (+ импорты `ClipData`, `ClipboardManager`, `Context`, `BuildConfig`).
4. `AuthRoot.kt`/`AuthScreen.kt` — удалить `onCopyDiagnostics` и блок кнопки; вернуть прежние `onClick = onSubmit` / `KeyboardActions(onDone = { onSubmit() })` и убрать `onSubmitSource`.
5. `AuthViewModel.kt`/`HttpAuthRemoteDataSource.kt`/`HttpClient.kt` — удалить трассировку и `AuthSubmitSource`, как описано в отчёте предыдущей задачи.

---

## 7. Ограничения (соблюдены)

- Бизнес-логика авторизации/регистрации не изменена.
- Backend и БД не изменялись.
- Таймауты не увеличивались.
- `CancellationException` не подавляется и не проглатывается.
- Секреты (email/пароль/токены/заголовки/тела) не записываются.
- Постоянной сложной системы логирования нет; диагностика съёмная и помечена `AUTH-TRACE`.
- Commit/push/reset/checkout/clean не выполнялись.

## 8. Что осталось не сделанным

- Не выполнялся запуск на устройстве и не снимался реальный журнал (нет `adb`/`logcat` в среде Termux); последовательность событий нужно получить по инструкции §5. Это ожидаемое ограничение среды, а не пробел реализации.
