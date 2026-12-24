# Vera

Vera — пространство для совместного просмотра фильмов и сериалов людьми,
которых разделяет расстояние. Идея и ценности проекта описаны в
[`PROJECT_VISION.md`](PROJECT_VISION.md).

Проект состоит из двух частей:

- **`backend/`** — серверный модульный монолит на Go + PostgreSQL (REST API и
  WebSocket).
- **`android/`** — Android-приложение на Kotlin + Jetpack Compose (клиент).

> **Статус.** Это ранний прототип, а не готовый продукт. Ниже перечислены
> реально реализованные возможности и известные ограничения. Проект не
> предназначен для публичного сетевого развёртывания в текущем виде.

## Проблема, которую решает Vera

Совместный просмотр на расстоянии обычно требует нескольких несвязанных
сервисов (видеосвязь, синхронизация запуска, чат). Vera собирает всё нужное для
совместного вечера в одном месте: общий кинозал, синхронизированное
воспроизведение, общение и ощущение присутствия рядом.

## Возможности

### Android-приложение

- **Аккаунты.** Регистрация и вход по email и паролю; токен сессии хранится в
  Android Keystore; при старте сессия восстанавливается.
- **Кинозалы.** Создание зала, список своих залов, приглашения и присоединение
  по приглашению, выбор фильма, роли участников (в т.ч. film manager).
- **Каталог.** Публичный просмотр фильмов и сериалов; административное
  управление фильмами (создание, публикация, загрузка постера и видео).
- **Сеансы просмотра.** Создание сеанса, участники, жизненный цикл
  (оплата → готов → активен → завершён/отменён), тестовый сценарий оплаты.
- **Воспроизведение.** Серверно-авторитетное состояние (позиция, play/pause/seek)
  и воспроизведение видео через Media3/ExoPlayer.
- **Realtime.** Живые обновления (выбор фильма, события воспроизведения) по
  WebSocket.

### Backend (Go + PostgreSQL)

Модульный монолит: `identity`, `cinemaroom`, `catalog`, `licensing`, `billing`
(тестовый симулятор оплаты), `viewing` (сеансы и серверное состояние
воспроизведения), `chat`, `realtime` (WebSocket-транспорт событий), `media`
(хранение и выдача постера и видео) и `playback` (эталонный алгоритм
клиентской синхронизации, чистая логика). Подробное описание модулей, API,
переменных окружения и миграций — в [`backend/README.md`](backend/README.md).

## Архитектура и стек

| Часть | Технологии |
|---|---|
| Backend | Go 1.25+ (проверено на 1.27.4), PostgreSQL, `pgx/v5`, `golang.org/x/crypto` (Argon2id), `coder/websocket`. Без ORM, без Docker. |
| Android | Kotlin, Jetpack Compose, Material 3, OkHttp, Gson, Media3/ExoPlayer, Android Keystore. `compileSdk`/`targetSdk` 35, `minSdk` 23. |

Ключевые архитектурные решения зафиксированы в
[`AI/design/VERA_ARCHITECTURE_DECISION.md`](AI/design/VERA_ARCHITECTURE_DECISION.md)
и [`AI/design/TECHNICAL_ARCHITECTURE.md`](AI/design/TECHNICAL_ARCHITECTURE.md).

## Структура репозитория

```
Vera/
├── PROJECT_VISION.md        # идея, миссия и ценности проекта
├── README.md                # этот файл
├── AI/
│   ├── design/              # архитектурные решения и бизнес-модель
│   ├── reports/             # отчёты по этапам разработки (исторические)
│   └── РУКОВОДСТВО_ПО_РАЗРАБОТКЕ_И_ЗАПУСКУ.md  # практическое руководство среды
├── backend/                 # Go-сервер (см. backend/README.md)
│   ├── cmd/vera-server/     # точка входа
│   ├── internal/            # модули и platform-инфраструктура
│   └── migrations/          # SQL-миграции (embed)
└── android/                 # Android-приложение
    └── app/src/main/java/com/vera/
        ├── app/             # Application, Activity, композиционный корень
        ├── core/            # network, realtime, design system
        └── feature/         # auth, cinemaroom, catalog, viewing
```

## Требования

- **Backend:** Go 1.25+ и PostgreSQL 13+ (см. `backend/README.md`).
- **Android:** JDK 17, Android SDK с платформой 35. Сборка выполняется через
  Gradle Wrapper (`android/gradlew`).
- Проект разрабатывается и проверяется в Termux на Android/ARM64; часть команд
  окружения специфична для Termux (см. `AI/РУКОВОДСТВО_ПО_РАЗРАБОТКЕ_И_ЗАПУСКУ.md`).

## Быстрый старт

### Backend

```bash
cd backend

export VERA_ENV=development
export VERA_HTTP_ADDR=127.0.0.1:8081
export VERA_DB_HOST=127.0.0.1
export VERA_DB_PORT=5432
export VERA_DB_USER=vera
export VERA_DB_PASSWORD='<ваш пароль>'
export VERA_DB_NAME=vera
export VERA_DB_SSLMODE=disable

go run ./cmd/vera-server
```

Сервер сам применяет миграции при старте. Полный список переменных окружения и
пример подготовки PostgreSQL — в [`backend/README.md`](backend/README.md).

### Android

```bash
cd android
./gradlew assembleDebug
```

Debug-сборка обращается к backend по адресу `http://127.0.0.1:8081`
(loopback на том же устройстве; cleartext разрешён только для отладочной сборки
через debug-версию `network_security_config`). Release-сборка использует
плейсхолдер `https://api.vera.example` и cleartext не разрешает.

## Тесты и проверки

```bash
# Backend
cd backend
go test ./...
go vet ./...

# Android
cd android
./gradlew testDebugUnitTest
```

Интеграционные тесты backend требуют заданной переменной
`VERA_TEST_DATABASE_URL` (без неё они пропускаются). Подробности — в
[`backend/README.md`](backend/README.md).

## Текущее состояние и ограничения

- Сервер хранит и отдаёт **байты** постера и видео и синхронизирует
  **состояние** воспроизведения. Он **не** транскодирует видео, не реализует
  DRM и не управляет плеером.
- `billing` — тестовый **симулятор** оплаты, а не платёжная система: реальные
  деньги, карты и платёжные провайдеры не задействованы.
- Проверка лицензий по умолчанию отключена в `development`/`test` и обязательна
  в production.
- `realtime` — транспорт событий best-effort: команды воспроизведения идут
  только через REST, доставка без «ровно один раз».
- Нет email-верификации, восстановления пароля, OAuth и rate limiting.
- Полный перечень ограничений — в разделе «Ограничения текущего этапа»
  [`backend/README.md`](backend/README.md).

## Документация

- [`PROJECT_VISION.md`](PROJECT_VISION.md) — идея и ценности проекта.
- [`backend/README.md`](backend/README.md) — backend: модули, API, окружение, миграции.
- [`AI/design/`](AI/design) — архитектурные решения и бизнес-модель.
- [`AI/reports/`](AI/reports) — исторические отчёты по этапам разработки.
- [`AI/РУКОВОДСТВО_ПО_РАЗРАБОТКЕ_И_ЗАПУСКУ.md`](AI/РУКОВОДСТВО_ПО_РАЗРАБОТКЕ_И_ЗАПУСКУ.md)
  — практическое руководство по среде Termux/ARM64.
