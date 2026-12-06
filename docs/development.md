# Разработка и выпуск релизов

[Главная страница проекта](../README.md)

Сервер использует официальный MCP Go SDK поверх stdio. Подробности прикладных ошибок описаны в [руководстве по использованию](usage.md#ошибки-инструментов). После синтаксически некорректного JSON или строки больше 4 МиБ сервер возвращает ошибку и продолжает читать stdio.

При прямой проверке через stdio оставляйте stdin открытым до получения ответа. SDK завершает сессию при закрытии stdin, поэтому короткий конвейер с готовым списком запросов может завершиться до вывода ответов.

При отмене запроса прерывается работа инструмента. Для старых версий MCP SDK может вернуть результат со статусом отмены. В MCP 2026-07-28 ответ на отменённый вызов не отправляется.

Для сборки нужен Go 1.25 или новее. Проверка и сборка для Windows x64:

```powershell
go test ./...
go vet ./...
go test -race ./...
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w" -o dist/redmine-gitlab-mcp.exe ./cmd/redmine-gitlab-mcp
```

Чтобы запустить установщик из исходников, поместите бинарник, `install.ps1`, `configure.ps1` и README в одну папку.

12 синтетических сценариев проверяют результаты инструментов и итоговые факты без подключения к реальным серверам. [Сценарии и инструкции для прогона](../tests/agent-evals/README.md)

### Ubuntu и Debian x86-64

Для локальной сборки установите Go 1.25 или новее. Если системный пакет предоставляет более раннюю версию, используйте [официальный дистрибутив Go](https://go.dev/doc/install).

```bash
go version
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go vet ./...
mkdir -p dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
  -trimpath -ldflags='-s -w' \
  -o dist/redmine-gitlab-mcp ./cmd/redmine-gitlab-mcp
./dist/redmine-gitlab-mcp --version
```

Для проверки готового Linux-архива см. [ручную установку](installation.md#ручная-установка-на-linux).

GitHub Actions проверяет код и собирает Linux-бинарник при изменениях и pull request. Ручной запуск **Build and release** сохраняет архивы Windows и Linux в Actions. Отправка тега `v*` публикует оба архива и общий `SHA256SUMS` в GitHub Releases. Тег должен совпадать с версией в `internal/version/version.go`, например `v1.0.2`.

История изменений — [v1.1.0](../releases/v1.1.0.md) и [v1.1.1](../releases/v1.1.1.md).
