# 部署

magpie gateway 只以 Docker Compose 部署在 Linux 上。本文说明启动、端口与路由、数据存放位置和全部运行配置。客户端怎样接入见[网关对话与工具调用](gateway-tool-calling.md)。

## 启动

```bash
cp .env.example .env
```

在 `.env` 里填好管理页的账号和密码，然后在本地构建名为 `magpie-gateway` 的镜像并启动：

```bash
docker compose up -d --build
```

管理页在 `http://<主机>:3000/admin/`，浏览器直接打开 `http://<主机>:3000/` 也会跳转过去；客户端的接口地址是 `http://<主机>:3000/v1`。

需要在容器里执行命令时：

```bash
docker compose exec magpie bash
```

## 端口与路由

管理页与网关共用容器的 3000 端口，按路径分开，互不重叠：

| 路径 | 归属 | 认证 |
| --- | --- | --- |
| `/admin/` | 管理页的静态文件，页面内的其余路径都返回 `index.html`，由前端路由 | 无（页面自己显示登录） |
| `/admin/api/login`、`/admin/api/logout`、`/admin/api/session` | 管理页登录 | 账号密码，登录失败过多会暂时锁定来源地址 |
| `/admin/api/*` | 管理页的数据接口 | 登录后的会话 Cookie（`HttpOnly`、`SameSite=Strict`，只发往 `/admin/`），修改类请求只接受 JSON |
| `/v1/*`、`/v1beta/*` | OpenAI、Anthropic、Gemini 兼容接口，`/v1/magpie/*` 是 magpie 自己的用量、额度与路由接口 | 网关密钥 |
| `/models`、`/chat/completions`、`/responses`、`/messages`、`/embeddings`、`/rerank`、`/images/*`、`/audio/*`、`/videos/*`、`/realtime` | 不带 `/v1` 的同名接口，供把基础地址写成根路径的客户端使用 | 网关密钥 |
| `/api/tags`、`/api/version`、`/api/chat`、`/api/generate`、`/api/show` | Ollama 兼容接口 | 网关密钥 |
| `/mcp/*` | MCP router 与内置工具（搜索、识图、视频识别、语音转写、生图） | 网关密钥 |
| `/mcp/magpie/uploads/*` | 另一台电脑上的 agent 用 `upload_file`（router 与读文件的内置工具服务器都提供）拿到的上传地址，用 `curl -T` 把文件发给内置工具读取；每个地址一小时内只收一个文件，最大 25 MB，文件发送后再保留一小时；每个网关密钥最多同时持有 16 个未使用的地址，所有上传文件合计最多占 1 GB | 地址里的一次性令牌 |
| `/mcp/magpie/files/*` | 内置工具生成的图片与朗读音频，保留一小时；图片合计最多占 256 MB、音频 128 MB，超出时先删各自最早的文件 | 生成它的网关密钥，或地址里的令牌（一小时内有效，密钥停用后失效） |
| `/backend-api/codex/*`、`/alpha/search`、`/magpie-ca.crt` | Codex 与搜索的兼容接口、magpie 的 CA 证书 | 网关密钥 |
| `/` | 网关信息（JSON），容器的健康检查读这里；浏览器打开时跳转到 `/admin/` | 网关密钥（容器内的健康检查不需要） |

管理页只用 `/admin/` 这一个前缀，网关的任何接口都不在它下面；网关的 `/api/*` 是 Ollama 接口，所以管理页的数据接口放在 `/admin/api/*`，两者不会混淆。`MAGPIE_ALLOW_IPS` 同时限制管理页和网关。

经反向代理发布时，把整个站点转发到 `MAGPIE_PORT` 即可，不需要拆分路径；同时设置 `MAGPIE_PUBLIC_URL` 与 `MAGPIE_TRUST_PROXY=1`。管理页显示和复制的网关、MCP 地址都取 `MAGPIE_PUBLIC_URL`；代理的请求体上限（nginx 的 `client_max_body_size`）至少设为 25m，上传的文件才能完整送到。代理与 magpie 在同一台机器上时，再设 `MAGPIE_HOST=127.0.0.1`，端口就不会绕过代理直接暴露在公网上。

## 容器内的目录

容器以普通用户 `magpie`（uid、gid 均为 1000）运行，家目录是 `/home/magpie`，程序在 `/usr/local/bin/magpie`。数据都按 Linux 的惯例放在家目录下，整个家目录挂载为 `magpie-home` 卷，重建镜像不会丢失：

| 位置 | 内容 |
| --- | --- |
| `~/.config/magpie/` | 设置、供应商、路由组、网关密钥 |
| `~/.config/magpie/requests/` | 网关记下的请求：`usage.jsonl` 是每次尝试的用量与费用，`routes/` 是每个请求的路由过程，一天一个文件；30 天以上的天只留路由经过，不删除。用量页的「清除全部用量」清空这里 |
| `~/.config/magpie/accounts/` | 订阅的登录信息，每家一个目录、每个账号一个文件夹，`current/` 是正在用的账号 |
| `~/.config/magpie/runtimes/` | magpie 自己下载的 Claude Code 与 Cursor CLI，见下文 |
| `~/.cache/` | 模型目录等可重新下载的缓存 |
| `~/.local/share/` | uv 下载的 Python 等运行时 |
| `~/.copilot/`、`~/.grok/`、`~/.gemini/` 等 | 其余订阅账号的登录信息，放在各自 CLI 默认的位置 |

Claude Code 与 Cursor CLI 在登录时自动下载，也可以用 `magpie install claude-code` 或 `magpie install cursor` 提前下载。运行时自动更新到最新版，但跳过不加载 magpie 预加载脚本的 Claude Code 版本（这些版本的回复无法流式返回），停在最近一个能加载的版本。

## 运行配置

服务的运行配置只来自环境变量（写在 `.env` 里，由 `compose.yaml` 传入容器）：容器内固定监听 3000 端口，在宿主机上发布到哪个地址和端口由 `MAGPIE_HOST` 与 `MAGPIE_PORT` 决定，`settings.json` 里桌面版留下的端口和局域网共享开关不会改变它。启动时会先校验这些变量，配错会直接报错退出。供应商、路由、密钥等其余设置都在管理页里修改。

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `MAGPIE_ADMIN_USER`、`MAGPIE_ADMIN_PASSWORD` | 管理页（`/admin/`）的登录账号与密码，必须设置；密码至少 12 位，且不能与用户名相同 | 无，未设置时拒绝启动 |
| `MAGPIE_PORT` | 宿主机上映射到容器 3000 端口的端口，只由 `compose.yaml` 使用；换端口时改它 | `3000` |
| `MAGPIE_HOST` | 宿主机上绑定的地址，只由 `compose.yaml` 使用；只经本机的反向代理访问时设为 `127.0.0.1`，IPv6 地址直接写（如 `::1`） | 所有网卡 |
| `MAGPIE_VERSION` | 构建镜像时写入程序的版本号，只由 `compose.yaml` 使用 | 所构建提交哈希的前 12 位；直接 `go build` 或 `go run` 的本地构建为 `local` |
| `MAGPIE_PUBLIC_URL` | 客户端访问网关的公开地址（经反向代理或隧道时设置）；MCP router 也用它的主机名向其他电脑上的 agent 表明自己，未设置时用容器的主机名（`compose.yaml` 固定为 `magpie`） | 不设置 |
| `MAGPIE_TRUST_PROXY` | 设为 `1` 时，信任反向代理转发的来源头 | 不信任 |
| `MAGPIE_ALLOW_IPS` | 允许访问的地址或网段（如 `192.168.1.0/24`），逗号分隔 | 全部允许 |
| `MAGPIE_TLS_CERT`、`MAGPIE_TLS_KEY` | 直接提供 HTTPS 时的证书与私钥文件，需同时设置；见下文 | 不设置 |
| `MAGPIE_DRAIN` | 收到 SIGTERM 后等待进行中请求的时长，秒数或 `90s` 这样的时长 | `7s` |
| `TZ` | 服务器的时区，如 `Asia/Shanghai`：设置里的时区选「跟随服务器」时用它为用量和密钥限额分日，路由组按时段的规则也按它记录 | 容器内为 UTC |
| `HTTPS_PROXY`、`HTTP_PROXY`、`NO_PROXY` | 设置里的「代理」留空时，供应商请求与下载经由的代理；`NO_PROXY` 列出不经代理的主机 | 不经代理 |
| `SSL_CERT_FILE`、`SSL_CERT_DIR`、`NODE_EXTRA_CA_CERTS` | 在系统证书之外额外信任的根证书文件或目录，例如会解密 HTTPS 的代理工具的证书 | 只信任系统证书 |
| `MAGPIE_NAME` | 这个网关的名字，显示在浏览器标签上；设置里填了名字时以设置为准 | 不设置 |

以下变量一般不需要设置：

| 变量 | 作用 |
| --- | --- |
| `MAGPIE_OTEL_ENABLED`、`MAGPIE_OTEL_ENDPOINT`、`MAGPIE_OTEL_HEADERS`、`MAGPIE_OTEL_METRICS`、`MAGPIE_OTEL_BODIES`、`MAGPIE_OTEL_BODIES_WHOLE`、`MAGPIE_OTEL_SESSIONS` | 不改动已保存的设置，覆盖「可观测性」的 OTLP 导出：开关取 `true` 或 `false`，请求头写成逗号分隔的 `名称=值`；只设地址不会打开导出。`OTEL_SERVICE_NAME`、`OTEL_RESOURCE_ATTRIBUTES` 按 OpenTelemetry 的惯例生效 |
| `MAGPIE_NO_ACCOUNTS` | 设为 `1` 时不读取各 Agent 在本机保存的登录；只能关闭，不会打开设置里关掉的读取 |
| `MAGPIE_MIRRORS` | 设为 `on` 时，下载失败后改从国内镜像下载；`MAGPIE_NPM_REGISTRY`、`MAGPIE_GITHUB_MIRROR` 替换所用的 npm 与 GitHub 镜像地址 |
| `MAGPIE_DEBUG` | 设为任意值时，日志记下每一次网关调用，默认只记失败的调用 |
| `GOMEMLIMIT` | Go 的软内存上限，如 `768MiB`。不设置时取容器可用内存（cgroup 的内存限制与 `MemTotal` 中较小者）的四分之一，至少 256 MiB；接近上限时更早回收内存，不会拒绝请求。启动日志有一行写明用的是哪个 |

管理页的登录会话只保存在内存里，重启或改密码后需要重新登录。

## 直接提供 HTTPS

经反向代理发布时由代理提供 HTTPS，不需要本节。

直接提供 HTTPS 时，证书与私钥要放进容器：`magpie-home` 是命名卷，外面的文件读不到。在 `compose.yaml` 的 `volumes` 里加一行把证书目录只读挂进去，例如 `./certs:/certs:ro`，再在 `.env` 里写：

```bash
MAGPIE_TLS_CERT=/certs/fullchain.pem
MAGPIE_TLS_KEY=/certs/privkey.pem
```

私钥要让容器里的用户（uid 1000）读得到。
