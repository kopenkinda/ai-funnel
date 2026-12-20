# Funnel diagnostics

Повторяемые проверки с Windows через SSH. Требуются PowerShell 7, OpenSSH, Docker, Python 3.7+ и curl на сервере; curl также нужен в контейнере Funnel. Для явных режимов `-IdentifyKey` и `-DirectUpstream` требуется Python-пакет `cryptography` на сервере. Автоматической установки нет.

## Локальные секреты

Использовать существующий `.env.diagnostic`, исключённый из Git. Не перевыпускать ключ при повторных проверках. Формат:

```dotenv
AI_FUNNEL_KEY=<existing-client-key>
AI_FUNNEL_BASE_URL=https://funnel.example.com/providers/custom/custom-example/v1
AI_FUNNEL_MODEL=<model-id>
```

Также поддерживается пользовательский файл с единственной строкой `KEY=...`; тогда передать `-BaseUrl`. Значения с одинарными или двойными кавычками поддерживаются. Никакого выполнения содержимого env-файла нет. Скрипт не печатает секреты и не передаёт их в аргументах процессов: исходник и конфигурация идут через SSH stdin, Bearer-заголовки — через stdin curl. Redirects не выполняются. Ответы и сообщения upstream целиком не выводятся.

## Команды для IT

Discovery через локальный Funnel и публичный Cloudflare URL, состояние контейнера и последние коды ошибок:

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -Container ai-funnel
```

Добавить короткую non-streaming генерацию через локальный Funnel и SSE через публичный адрес:

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -Container ai-funnel -Generate
```

Сравнить с прямым запросом из контейнера к настроенному custom upstream и определить владельца клиентского ключа:

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -Container ai-funnel -Generate -DirectUpstream -IdentifyKey
```

Проверить ключ из предоставленного файла без сохранения новой копии:

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -EnvFile "$HOME/Downloads/ds.env.txt" -BaseUrl 'https://funnel.example.com/providers/custom/custom-example/v1' -Container ai-funnel -Model gpt-6.2-sol -Generate -DirectUpstream -IdentifyKey
```

Discovery probes do not consume the client key's daily request allowance. `-Generate` adds two short generations with a synthetic "Reply exactly OK." prompt; the output cap defaults to 16, although reasoning and upstream behaviour can affect actual usage. `-DirectUpstream` adds one direct call using the upstream credential kept on the server; it never sends a Funnel client key to custom upstream.

Для custom Chat Completions выбирается соответствующий endpoint и `max_tokens`. Коннекторы, запрещающие выбранный streaming/non-streaming режим, покажут реальную ошибку настройки. Нативные Codex/Claude поддержаны только для discovery; генерации пока поддержаны только для custom-коннекторов. Ожидается HTTP API Funnel на `127.0.0.1:4310` и mount `/app/data`.

## Как читать результат

### Отдельная трассировка Go HTTP-клиента

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -Container ai-funnel -TraceHttp
```

Этот режим требует локальный Go и Linux/amd64 сервер. Он собирает `httptrace.go` в игнорируемый `.scratch/diagnostics`, передаёт helper через SSH stdin, временно запускает внутри контейнера и удаляет удалённые файлы в `finally`. Upstream-ключ не копируется с сервера. Обычные discovery/inference-пробы в этом режиме не запускаются.

Сравниваются два независимых клиента: стандартный Go transport с HTTP/2 и принудительный HTTP/1.1. Каждый делает discovery и две короткие Responses-генерации с одним transport. Поле `reused` показывает переиспользование соединения; `alpn` — выбранный TLS-протокол. Итого 2 discovery и 4 маленькие платные генерации напрямую к настроенному upstream; лимит клиентского ключа Funnel не расходуется. Этот режим поддерживает только custom Responses API.

### Изоляция рабочего runtime

```powershell
./scripts/diagnostics/Invoke-FunnelDiagnostics.ps1 -Container ai-funnel -CompareRuntime -Networks shared,default
```

Режим создаёт два временных контейнера с **точным image ID** рабочего сервиса и его UID/GID: обычный клиент и `GODEBUG=http2client=0`. Для каждого создаётся отдельный зашифрованный state только с выбранным custom-коннектором и хешем проверяемого клиентского ключа. OAuth-аккаунты, refresh tokens, прочие коннекторы/ключи и сессии не копируются. Рабочий том не подключается. Порты публикуются только на `127.0.0.1`; указанные сети подключаются явно. Каждый экземпляр выполняет одну маленькую генерацию. Контейнеры и временные данные удаляются в `finally`. Требуются права Docker/root на сервере и `cryptography`.

Чтобы исключить опубликованный Docker-порт из обычной проверки, использовать `-Generate -LocalOnly -InsideContainer`: discovery и non-streaming генерация выполнятся через loopback внутри рабочего контейнера (2 клиентских запроса). Без `-LocalOnly` по умолчанию проверяется также публичный адрес.

### Статусы проб

Каждая строка — JSON: статус HTTP, exit code curl, время до первого байта, полное время, модели или признак завершения ответа. Exit code всего скрипта: `0` — все пробы успешны, `1` — одна из проб не прошла, `2` — ошибка подготовки. Ответ HTTP 200 без завершённого Responses SSE не считается успехом.

- Discovery 200, inference зависает: права на каталог есть; исследовать upstream и его соединения, это не доказательство исправности inference.
- Прямой upstream работает, оба ключа через Funnel зависают: проблема не специфична для одного клиентского ключа; проверить процесс Funnel и переиспользование соединений.
- Локальный Funnel работает, публичный нет: проверить Cloudflare/ingress. `403 / 1010` от Cloudflare не равен `403 permission_error` от Funnel.
- `403 permission_error` на старом `/providers/.../<id>`: ключу не разрешён этот коннектор; проверить текущий base URL и grants.
- `429`: distinguish the key's request/token/USD limits from upstream rate limits. Discovery does not consume request allowance.

The `Invoke-FunnelDiagnostics.ps1` probes do not create, archive or modify keys, or restart services. The separate quota integration helper temporarily changes diagnostic limits as described above. Container recreation requires explicit approval and interrupts active requests; repeat the same probes afterward.

Локальные тесты без SSH, ключей и платных запросов:

```powershell
python -m unittest discover -s scripts/diagnostics -p 'test_*.py'
```
