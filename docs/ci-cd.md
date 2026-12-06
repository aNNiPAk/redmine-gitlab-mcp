# Pipeline, логи и артефакты GitLab

[Главная страница проекта](../README.md)

## CI/CD без merge request

| Инструмент | Вызов |
|---|---|
| `list_pipelines` | `{"project":"build","ref":"release/2.5","refType":"branch","status":"failed"}`. Для тега задайте `refType:"tag"`. Следующую страницу запрашивайте по `nextPage`. |
| `get_pipeline` | `{"project":"build","pipelineId":91}`. Возвращает данные pipeline, jobs и метаданные их артефактов. Для продолжения передайте `nextJobsPage` в `jobsPage`. |
| `get_pipeline_jobs` | `{"project":"build","pipelineId":91}` или существующий вызов с `reference`. |
| `get_job_trace` | `{"project":"build","jobId":10,"view":"errors"}`. `errors` показывает совпадения с контекстом, `summary` даёт счётчики, `tail` показывает до 200 последних доступных строк, `full` читает порциями по `nextOffset`. |

`project` принимает числовой ID в виде строки, полный путь или настроенный alias. При отсутствии проекта используется `gitlabProject`. В инструментах со старым аргументом `reference` выбирайте один способ указать проект. `refresh:true` обходит кэш для вызовов CI. У списка pipelines GitLab CE 11.11.3 могут отсутствовать `tag` и `created_at`. Сервер возвращает `null` в этих полях. Для уже выбранного pipeline проверьте детали через `get_pipeline`. [GitLab 11.11.3 Pipelines API](https://github.com/gitlabhq/gitlabhq/blob/v11.11.3/doc/api/pipelines.md)

Лог читается в пределах 16 МиБ. При `traceTruncated:true` режим `tail` заканчивается на границе доступного фрагмента. `logMayChange:true` означает, что лог может измениться или состояние job неизвестно. В `full` смещение измеряется в Unicode code points.

## Загрузка артефактов

Сначала [включите локальную запись файлов](configuration.md#локальная-запись-файлов).

Для клиента с подтверждением локальных операций включите запрос подтверждения для `download_job_artifact`. Передайте `project` и `jobId`. Без `artifactPath` скачивается весь ZIP. Для одного файла укажите относительный путь в архиве, например `bin/app.exe`. При наличии эталонной контрольной суммы передайте 64 шестнадцатеричные цифры в `expectedSha256`. Сервер опубликует файл только при совпадении. Успешный ответ содержит `savedPath`, размер и рассчитанный `sha256`. [GitLab 11.11.3 Jobs API](https://github.com/gitlabhq/gitlabhq/blob/v11.11.3/doc/api/jobs.md)

Например, найдите упавший pipeline ветки через `list_pipelines`, выберите job из `get_pipeline` и запросите ошибки через `get_job_trace`. После успешной сборки скачайте ZIP или нужный файл по ID job.
