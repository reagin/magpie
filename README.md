# magpie gateway

magpie 的个人定制分支：只作为一个用 Docker Compose 部署的 AI 网关运行，负责把各家供应商（API 密钥、订阅账号、插件供应商）以 OpenAI / Anthropic / Gemini 兼容接口提供给其他机器上的应用。

- `main`：只与上游 [yetone/magpie](https://github.com/yetone/magpie) 同步，不做任何修改。
- `gateway`：本分支，按独立项目维护。删去了桌面应用、Agent 接入、资源库、记忆、Artifacts 等网关用不到的功能，上游值得要的新特性按本项目的结构重新实现进来，见下文「与上游同步」。

## 目录结构

分层、依赖方向、子包的统一写法和拆分大包的阶段见 [docs/architecture.md](docs/architecture.md)。

```text
cmd/magpie/             程序入口，只调用 internal/server
internal/
  server/               启动与装配：子命令、serve、健康检查、环境变量
  admin/                管理页：账号密码登录、会话，以及页面本身的静态文件
    api/                  管理页的数据接口（供应商、路由组、网关密钥、用量、脱敏、MCP、设置）
  gateway/              网关：各协议接口、协议转换、路由与回退、内置工具（搜索、识图、生图）
    backend/              订阅后端共用的部分：告诉订阅客户端的工具、随机令牌
      claude/               claude.ai 账号：运行 Claude Code 的命令与环境、交互模式的工具、提示缓存断点、保留的运行与内存、工作副本、预热、签名的思考（与网关的 claude_*.go 同名对应）
      codex/                ChatGPT 账号的 Codex 后端：请求的形状、WebSocket 与保活、模型目录、额度、Cookie、压缩、子线程、标题、搜索（与网关的 codex_*.go 同名对应）
      cursor/               Cursor 账号：Agent 接口的 Run、Connect 分帧与 protobuf、回复的事件流
    fastjson/             请求体的 JSON 读写（共享请求体字节、按成员查找、快速序列化、按位置改写）
    ir/                   统一中间表示：请求、消息、流式事件、用量
    media/                各家自己接口共用的部分：按主机认出供应商、错误的读法、图片、Ask、Transport
      videogen/             视频：各家视频接口的请求与解析、模型清单、视频 id，一家一个文件
      imagegen/             图片：各家图片接口的请求与解析、尺寸档位，一家一个文件
      speech/               语音：文字转语音、语音转文字在各家自己接口上的请求与解析，一家一个文件
      embedding/            向量：各家自己形状的 embeddings 请求与解析，一家一个文件
    mcpserver/            网关自己的 MCP 服务器：MCP 的 JSON-RPC、向客户端反问、把用户的 MCP 服务器合成一个的 hub（按需加载、代码模式、通知、变更事件）、自带的图片/视觉/搜索/插件工具服务器、限制 MCP 范围的密钥、调用记录
    picture/              请求里的图片：在各协议的请求体里找到它们、HEIC/WebP 转 JPEG、按各家上限缩放、请求体暂存时把 base64 拿出来
    sseio/                SSE 流的读写
    toolschema/           各家读工具 JSON Schema 的方式：请求里改写，回复里的参数改回客户端声明的样子，一家一个文件
    websearch/            内置网页搜索：各搜索接口的答案与错误、密钥休息、搜索范围、引用，以及各订阅自带搜索的请求与读取（每家一个文件）
    wire/                 协议转换：Anthropic Messages、Chat Completions、Responses、Gemini 各自的请求与回复形状、互转用的部件、各家怪癖的改写、跨协议的 id 与思考签名、Responses WebSocket 的消息（与网关的 anthropic*.go、chat*.go、responses*.go、gemini*.go 同名对应）
    gwtest/               网关及其子包共用的测试数据（只被测试导入）
    gwmw/ gwbudget/       中间件与密钥限额的扩展点
    routes/               路由策略
    mtls/ egress/         双向 TLS、Claude 出口地区检测
  provider/             供应商与账号：API 密钥、订阅登录、模型列表、额度
    antigravity/          Google 账号这一侧的 Antigravity 与 agy CLI：密钥环与令牌、ACP 会话与额度、切换登录及其记录、定时读用量、把旧插件的账号迁到 agy（与 provider 的 agy_*.go、antigravity_*.go 同名对应）
    catalog/              模型目录（models.dev 与内置列表）
    claude/               claude.ai 账号这一侧的 Claude Code：登录与令牌、配置目录与锁、代理设置、用量与限额、可用模型（与 provider 的 claude_*.go 同名对应）
    codex/                ChatGPT 账号这一侧的 Codex：auth.json 与账号存储、本机的 app-server/应用/守护进程、额度与重置、模型与项目、预热、请求的写法（与 provider 的 codex_*.go 同名对应）
    copilot/              GitHub 账号这一侧的 Copilot：设备码登录（含 GitHub Enterprise）、Copilot CLI 的登录、账号与权益、失效的令牌、Auto 模型的会话、账号池（与 provider 的 copilot_*.go 同名对应）
    cursor/               Cursor 这一侧：查找、安装并更新 Cursor CLI，它报告的版本、账号、登录链接与令牌，按系列合并努力级别的模型列表与模型选择器，套餐的用量与额度（与 provider 的 cursor*.go 同名对应）
    devin/                Devin CLI 这一侧：查找 CLI 与它保存登录的位置、读它报告的登录身份、它列出的模型系列（拍平成目录，带努力级别、上下文与回复上限，去掉聊天 API 接不了的路由）、各变体是否收图（与 provider 的 devin*.go 同名对应）
    grok/                 xAI 的 Grok Build CLI 这一侧：CLI 可能所在的位置与辨认、它保存的凭据、探测与登录链接、安装、发往其 API 的请求体与拍平的工具名、用量（与 provider 的 grok*.go 同名对应）
    opencode/             OpenCode 账号这一侧：magpie 扮演的客户端及其版本与系统提示词、登录、控制台的密钥、Zen 与 Go 列出的端点和模型（与 provider 的 opencode_*.go 同名对应）
    qoder/                Qoder 账号凭据（带自己的许可证）
    workbuddy/            WorkBuddy 这一侧：国内版与 WorkBuddy AI 两个站点、各自保存的登录与会话、令牌与业务错误、受限账号的拒绝、每日签到的状态与领取、按应用自己的文件切换 WorkBuddy 应用的登录（与 provider 的 workbuddy*.go 同名对应；各厂商共用的签到逻辑留在 provider 的 checkin.go）
  plugin/               OpenCode 插件供应商的宿主（Bun）
    middleware/           插件声明的 JS 网关中间件
  access/               网关 API 密钥：命名密钥、权限、限额定义
    oidc/                 用 OIDC 令牌换取短期密钥
  usage/                用量记录与统计（budget 限额、usageapi 查询、otlp 上报、clients 已知客户端）
    sessions/             各 agent 本地的会话：列出、用量与花费、对话记录、恢复命令、会话归属
      store/                会话文件的解析结果与缓存（含各 agent 解析时留下的状态）、会话与调用的记录类型、读行与日期工具
      agy/                  Antigravity：对话的摘要、步骤与对话记录，桌面应用的数据库，调用与登录
      claude/               Claude Code：会话文件、用量核算、复制与搬迁、追踪
      codex/                Codex：rollout 文件、用量与窗口、标题、目录与恢复、移植
      cursor/               Cursor：CLI 的聊天库及其快照、编辑器的会话
      devin/                Devin CLI：会话库、调用与对话记录
      droid/                Factory Droid：会话文件、设置与调用
      dsh/                  DeepSeek Harness：对话与调用
      gateway/              网关自己记录的对话：逐轮保存、隐藏与删除
      grok/                 Grok Build：会话、调用、搜索记录与对话记录
      hermes/               Hermes Agent：状态库里的会话与对话记录
      kimi/                 Kimi Code 与 Kimi Work：会话、调用与对话记录
      opencode/             OpenCode：会话库与 JSON 文件、调用、追踪与对话记录
      pi/                   Pi（以及 omp、Cindy、raft、stepcode 的同款文件）：会话、调用与搬运，PI-Desktop 的标题
      workbuddy/            WorkBuddy、WorkBuddy AI 与 CodeBuddy Code：会话、调用与对话记录
      zcode/                ZCode：会话库、任务与标题、调用与对话记录
  privacy/              脱敏（masking 网关中间件、redact 规则、pii 本地模型、maskrec 记录）
  mcp/                  MCP router（mcpauth OAuth 登录、coderun 代码模式）
  bridge/               订阅桥接：网关驱动的本地 CLI（Claude Code、Codex 及其终端驱动）
  settings/             settings.json：功能设置（脱敏、路由、搜索等）
  platform/             通用基础库：配置目录、进程、文件读写、网络代理与下载保护、云厂商 API 的请求签名（cloudsign：AWS SigV4、阿里云 ACS3、腾讯云 TC3、火山引擎）、自写 JSON 与所用 encoding/json 实现保持逐字节一致的约定（jsonstd）、测试环境等
frontend/               管理页前端（Vite + React），构建到 dist/ 后由 embed.go 嵌入二进制
  public/icons/           供应商图标
third_party/            go.mod 替换的第三方库
tools/mvpkg/            拆分大包用的改写工具（独立模块，不进入主程序）
docs/                   开发文档（代码结构与拆分计划）
```

## 部署

```bash
cp .env.example .env
```

在 `.env` 里填好管理页的账号和密码，然后在本地构建名为 `magpie-gateway` 的镜像并启动：

```bash
docker compose up -d --build
```

管理页在 `http://<主机>:3000/admin/`，浏览器直接打开 `http://<主机>:3000/` 也会跳转过去；客户端的接口地址是 `http://<主机>:3000/v1`。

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
| `/mcp/*` | MCP router 与内置工具（搜索、识图、生图） | 网关密钥 |
| `/backend-api/codex/*`、`/alpha/search`、`/magpie-ca.crt` | Codex 与搜索的兼容接口、magpie 的 CA 证书 | 网关密钥 |
| `/` | 网关信息（JSON），容器的健康检查读这里；浏览器打开时跳转到 `/admin/` | 网关密钥（容器内的健康检查不需要） |

管理页只用 `/admin/` 这一个前缀，网关的任何接口都不在它下面；网关的 `/api/*` 是 Ollama 接口，所以管理页的数据接口放在 `/admin/api/*`，两者不会混淆。`MAGPIE_ALLOW_IPS` 同时限制管理页和网关。经反向代理发布时，把整个站点转发到 3000 端口即可，不需要拆分路径。

## 容器内的目录

容器以普通用户 `magpie`（uid、gid 均为 1000）运行，家目录是 `/home/magpie`，程序在 `/usr/local/bin/magpie`。数据都按 Linux 的惯例放在家目录下，整个家目录挂载为 `magpie-home` 卷，重建镜像不会丢失：

| 位置 | 内容 |
| --- | --- |
| `~/.config/magpie/` | 设置、供应商、路由组、网关密钥、用量记录、插件 |
| `~/.cache/` | 模型目录等可重新下载的缓存 |
| `~/.local/share/` | uv 下载的 Python 等运行时 |
| `~/.config/magpie/accounts/` | Claude、ChatGPT、Cursor 订阅的登录信息，每家的 `current/` 是正在用的账号 |
| `~/.config/magpie/runtimes/` | magpie 自己下载的 Claude Code 与 Cursor CLI：登录时自动下载，也可以用 `magpie install claude-code` 或 `magpie install cursor` 提前下载；运行时自动更新到最新版，但跳过不加载 magpie 预加载脚本的 Claude Code 版本（这些版本的回复无法流式返回），停在最近一个能加载的版本 |
| `~/.copilot/`、`~/.grok/`、`~/.gemini/` 等 | 其余订阅账号的登录信息，放在各自 CLI 默认的位置 |

需要在容器里执行命令时：

```bash
docker compose exec magpie bash
```

## 运行配置

管理页的登录会话只保存在内存里，重启或改密码后需要重新登录。

管理页默认隐藏请求与回复的内容。已有部署升级后也采用这个默认值。管理员可在设置的「用量」中打开「显示请求内容」，从打开后开始查看。关闭时，网关清除为管理页临时保留的内容。请求存档由其独立设置控制。

服务的运行配置只来自环境变量（写在 `.env` 里，由 `compose.yaml` 传入容器）：监听地址只由 `MAGPIE_ADDR` 决定，`settings.json` 里桌面版留下的端口和局域网共享开关不会改变它。启动时会先校验这些变量，配错会直接报错退出。

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `MAGPIE_ADMIN_USER`、`MAGPIE_ADMIN_PASSWORD` | 管理页（`/admin/`）的登录账号与密码，必须设置；密码至少 12 位，且不能与用户名相同 | 无，未设置时拒绝启动 |
| `MAGPIE_PORT` | 宿主机上映射到容器 3000 端口的端口，只由 `compose.yaml` 使用；换端口时改它 | `3000` |
| `MAGPIE_VERSION` | 构建镜像时写入程序的版本号，只由 `compose.yaml` 使用 | 所构建提交哈希的前 12 位；直接 `go build` 或 `go run` 的本地构建为 `local` |
| `MAGPIE_ADDR` | 容器内的监听地址；`compose.yaml` 固定映射容器的 3000 端口，在这里改端口要同时改映射，一般不需要设置 | `0.0.0.0:3000` |
| `MAGPIE_PUBLIC_URL` | 客户端访问网关的公开地址（经反向代理或隧道时设置） | 不设置 |
| `MAGPIE_TRUST_PROXY` | 设为 `1` 时，信任反向代理转发的来源头 | 不信任 |
| `MAGPIE_ALLOW_IPS` | 允许访问的地址或网段（如 `192.168.1.0/24`），逗号分隔 | 全部允许 |
| `MAGPIE_TLS_CERT`、`MAGPIE_TLS_KEY` | 直接提供 HTTPS 时的证书与私钥文件，需同时设置；文件要在容器里读得到，见下文 | 不设置 |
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

直接提供 HTTPS 时，证书与私钥要放进容器：`magpie-home` 是命名卷，外面的文件读不到。可以在 `compose.yaml` 的 `volumes` 里加一行把证书目录只读挂进去，例如 `./certs:/certs:ro`，再在 `.env` 里写 `MAGPIE_TLS_CERT=/certs/fullchain.pem` 与 `MAGPIE_TLS_KEY=/certs/privkey.pem`；私钥要让容器里的用户（uid 1000）读得到。经反向代理发布时由代理提供 HTTPS，不需要这两个变量。

## 本地开发

需要 Go 1.26 与 Node 24。后端用 `go run` 启动，管理页用 Vite 的开发服务器，它把 `/admin/api` 转发给后端：

```bash
MAGPIE_ADDR=127.0.0.1:3333 MAGPIE_ADMIN_USER=admin MAGPIE_ADMIN_PASSWORD='至少 12 位的密码' \
  go run -tags grpcnotrace ./cmd/magpie serve
```

```bash
cd frontend && npm ci
MAGPIE_DEV_GATEWAY=http://127.0.0.1:3333 npm run dev
```

管理页在 `http://localhost:5173/admin/`。

- `MAGPIE_DEV_GATEWAY` 是开发服务器转发到的后端地址，默认 `http://127.0.0.1:3000`。
- 后端把数据写在 `HOME` 下（`~/.config/magpie` 等），也会读写各 CLI 的登录目录。开发时最好给它一个单独的 `HOME`；这时 Go 找不到用户自己的缓存与 `GOPATH`，要同时传入 `GOCACHE="$(go env GOCACHE)"` 与 `GOPATH="$(go env GOPATH)"`。
- `npm run typecheck` 检查前端的类型；`npm run build` 构建到 `frontend/dist/`，之后 `go build` 把它嵌进二进制，没构建过的二进制不带管理页。
- `.claude/launch.json` 是 Claude 桌面应用启动这两个开发服务器的配置。每台机器自己的值写在不提交的 `.claude/.env.local` 里，它由 `sh` 读入，含空格的值要加引号：

```bash
DEV_HOME=/path/to/magpie-dev-home
MAGPIE_ADMIN_USER=admin
MAGPIE_ADMIN_PASSWORD='至少 12 位的密码'
```

## 与上游同步

本分支按独立的项目维护。`main` 只是上游 [yetone/magpie](https://github.com/yetone/magpie) 的镜像，只做快进；`gateway` 不与 `main` 合并或变基，也不保持与上游在文件、目录或名字上的对应。上游出现值得加入的新特性时，读懂它的改动，再按本项目的结构（见 [docs/architecture.md](docs/architecture.md)）实现进来；桌面端、Agent 接入等已删除的功能不再跟进。`upstream` 远程只用于拉取，推送地址已设为 `no-push`。

更新 `main`：

```bash
git fetch upstream
git switch main
git merge --ff-only upstream/main
git switch gateway
```

## 许可

本项目基于 MIT 许可证（见 [LICENSE](LICENSE)），随二进制分发的第三方声明见 [internal/platform/notices/THIRD_PARTY_NOTICES](internal/platform/notices/THIRD_PARTY_NOTICES)，可用 `magpie licenses` 查看。
