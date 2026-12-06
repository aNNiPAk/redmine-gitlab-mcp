# Установка и обновление

[Главная страница проекта](../README.md)

## Установка в Windows

Вставьте команду в Windows PowerShell 5.1 или PowerShell 7:

```powershell
irm https://raw.githubusercontent.com/aNNiPAk/redmine-gitlab-mcp/main/install-online.ps1 | iex
```

Если старая среда PowerShell не подключается к GitHub, используйте вариант с явным TLS 1.2:

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; irm https://raw.githubusercontent.com/aNNiPAk/redmine-gitlab-mcp/main/install-online.ps1 | iex"
```

Команда скачивает последний релиз, проверяет SHA-256 архива и запускает установщик. Выберите клиент, укажите адреса Redmine и GitLab, токены и проект GitLab по умолчанию, затем перезапустите клиент. Для OpenCode понадобится указать основную версию: 1 или 2.

Также можно скачать `redmine-gitlab-mcp-windows-amd64.zip` из GitHub Releases, распаковать его и запустить `powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\install.ps1` из папки архива.

Установщик добавляет сервер в глобальную конфигурацию выбранного клиента, сохраняя другие настройки. При повторном запуске можно подключить другой клиент: сервер и его настройки будут общими. При обновлении сначала остановите сервер в клиентах и снова запустите установщик. Он сохранит текущие настройки и создаст резервную копию предыдущей установки; путь к ней появится в выводе. Путь к файлу настроек клиента выводится после установки.

Для проверки скачанного архива можно сравнить вывод `Get-FileHash .\redmine-gitlab-mcp-windows-amd64.zip -Algorithm SHA256` с файлом `SHA256SUMS` из релиза.

## Установка в Linux x86‑64

```bash
curl -fsSL https://raw.githubusercontent.com/aNNiPAk/redmine-gitlab-mcp/main/install-online.sh | bash
```

Установщик использует Bash, `curl`, GNU `tar`, `sha256sum`, `awk` и обычные утилиты файловой системы. Go, Git, `jq` и `sudo` для установки не требуются. Мастер читает ответы из `/dev/tty` и скрывает ввод токенов. Варианты регистрации описаны в [руководстве по клиентам](clients.md).

По умолчанию программа и `config.local.json` находятся в `~/.local/share/redmine-gitlab-mcp/`, а ссылка на бинарник — в `~/.local/bin/`. При заданном `XDG_DATA_HOME` программа устанавливается туда. Добавьте `~/.local/bin` в PATH, если хотите запускать её по имени из терминала. Запись MCP-клиента использует абсолютный путь. Повторный запуск сохраняет прежний конфиг. Прежняя установка хранится в приватном временном каталоге до завершения обновления и восстанавливается при ошибке.

Для запуска без TTY укажите клиент явно. При первичной настройке задайте `REDMINE_URL`, `GITLAB_URL`, `GITLAB_PROJECT`, `REDMINE_API_KEY` и `GITLAB_TOKEN` в окружении. Установщик сохраняет адреса и проект. Токены оставляет в окружении, поэтому предоставьте их и процессу MCP-клиента.

```bash
curl -fsSL https://raw.githubusercontent.com/aNNiPAk/redmine-gitlab-mcp/main/install-online.sh |
  bash -s -- --non-interactive --client manual
```

Команды установки исполняют скрипт из сети. Если хотите проверить его заранее, скачайте скрипт, прочитайте его и запустите локально. Для ручной установки скачайте архив и `SHA256SUMS` из одного выпуска, сверяйте сумму перед распаковкой и регистрируйте абсолютный путь к бинарнику. SHA-256 из того же источника проверяет целостность скачивания. [Релизы на GitHub](https://github.com/aNNiPAk/redmine-gitlab-mcp/releases)

## Ручная установка на Linux

Для запуска готовой сборки скачайте Linux-архив и `SHA256SUMS` из одного выпуска или артефакта Actions, затем проверьте и распакуйте архив:

```bash
grep '  redmine-gitlab-mcp-linux-amd64\.tar\.gz$' SHA256SUMS | sha256sum -c - &&
  tar -xzf redmine-gitlab-mcp-linux-amd64.tar.gz
```

Укажите абсолютный путь к бинарнику как команду MCP-сервера (stdio). Файл `config.local.json` можно положить рядом с бинарником или передать его путь через `--config`.

## Диагностика

Для проверки версии запустите бинарник с флагом `--version`. Флаг `--doctor` проверяет доступ к Redmine и GitLab. Для проверки локального MCP-сеанса используйте [диагностику подключения](clients.md#проверка-подключения).

Если сервер не может получить данные, выполните:

```powershell
& "$env:LOCALAPPDATA\Programs\redmine-gitlab-mcp\redmine-gitlab-mcp.exe" --doctor
```

Команда проверит доступ к Redmine и GitLab и покажет результат без API-ключей. Она возвращает ненулевой код при ошибке обязательной проверки.
