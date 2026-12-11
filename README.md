# magpie gateway

magpie 的个人定制分支：只作为一个用 Docker Compose 部署的 AI 网关运行，负责把各家供应商（API 密钥、订阅账号、插件供应商）以 OpenAI / Anthropic / Gemini 兼容接口提供给其他机器上的应用。

- `main`：只与上游 [yetone/magpie](https://github.com/yetone/magpie) 同步，不做任何修改。
- `gateway`：本分支。删去了桌面应用、Agent 接入、资源库、记忆、Artifacts 等网关用不到的功能，并定期采纳上游的新特性，做法见下文「与上游同步」。

## 目录结构

分层、依赖方向、子包的统一写法和拆分大包的阶段见 [docs/architecture.md](docs/architecture.md)。

```text
cmd/magpie/             程序入口，只调用 internal/server
internal/
  server/               启动与装配：子命令、serve、健康检查、环境变量
  admin/                管理页：账号密码登录、会话，以及页面本身的静态文件
    api/                  管理页的数据接口（供应商、路由组、网关密钥、用量、脱敏、MCP、设置）
  gateway/              网关：各协议接口、协议转换、路由与回退、内置工具（搜索、识图、生图）
    fastjson/             请求体的 JSON 读写（共享请求体字节、按成员查找、快速序列化）
    gwtest/               网关及其子包共用的测试数据（只被测试导入）
    gwmw/ gwbudget/       中间件与密钥限额的扩展点
    routes/               路由策略
    mtls/ egress/         双向 TLS、Claude 出口地区检测
  provider/             供应商与账号：API 密钥、订阅登录、模型列表、额度
    catalog/              模型目录（models.dev 与内置列表）
    qoder/                Qoder 账号凭据（带自己的许可证）
  plugin/               OpenCode 插件供应商的宿主（Bun）
    middleware/           插件声明的 JS 网关中间件
  access/               网关 API 密钥：命名密钥、权限、限额定义
    oidc/                 用 OIDC 令牌换取短期密钥
  usage/                用量记录与统计（budget 限额、usageapi 查询、otlp 上报、sessions 会话归属）
  privacy/              脱敏（masking 网关中间件、redact 规则、pii 本地模型、maskrec 记录）
  mcp/                  MCP router（mcpauth OAuth 登录、coderun 代码模式）
  bridge/               订阅桥接：网关驱动的本地 CLI（Claude Code、Codex 及其终端驱动）
  settings/             settings.json：功能设置（脱敏、路由、搜索等）
  platform/             通用基础库：配置目录、进程、文件读写、网络代理与下载保护、测试环境等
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
| `~/.config/magpie/runtimes/` | magpie 自己下载的 Claude Code 与 Cursor CLI：登录时自动下载，也可以用 `magpie install claude-code` 或 `magpie install cursor` 提前下载 |
| `~/.copilot/`、`~/.grok/`、`~/.gemini/` 等 | 其余订阅账号的登录信息，放在各自 CLI 默认的位置 |

需要在容器里执行命令时：

```bash
docker compose exec magpie bash
```

## 运行配置

管理页的登录会话只保存在内存里，重启或改密码后需要重新登录。

服务的运行配置只来自环境变量（写在 `.env` 里，由 `compose.yaml` 传入容器）：监听地址只由 `MAGPIE_ADDR` 决定，`settings.json` 里桌面版留下的端口和局域网共享开关不会改变它。启动时会先校验这些变量，配错会直接报错退出。

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `MAGPIE_ADMIN_USER`、`MAGPIE_ADMIN_PASSWORD` | 管理页（`/admin/`）的登录账号与密码，必须设置；密码至少 12 位，且不能与用户名相同 | 无，未设置时拒绝启动 |
| `MAGPIE_PORT` | 宿主机上映射到容器 3000 端口的端口，只由 `compose.yaml` 使用 | `3000` |
| `MAGPIE_VERSION` | 构建镜像时写入程序的版本号，只由 `compose.yaml` 使用 | `dev` |
| `MAGPIE_ADDR` | 容器内的监听地址 | `0.0.0.0:3000` |
| `MAGPIE_PUBLIC_URL` | 客户端访问网关的公开地址（经反向代理或隧道时设置） | 不设置 |
| `MAGPIE_TRUST_PROXY` | 设为 `1` 时，信任反向代理转发的来源头 | 不信任 |
| `MAGPIE_ALLOW_IPS` | 允许访问的地址，逗号分隔 | 全部允许 |
| `MAGPIE_TLS_CERT`、`MAGPIE_TLS_KEY` | 直接提供 HTTPS 时的证书与私钥，需同时设置 | 不设置 |
| `MAGPIE_DRAIN` | 收到 SIGTERM 后等待进行中请求的时长，秒数或 `90s` 这样的时长 | `7s` |

## 与上游同步

本仓库有两条长期分支：`main` 是上游 [yetone/magpie](https://github.com/yetone/magpie) 的镜像，只做快进；`gateway` 删除了桌面端功能并重新组织了目录，不与 `main` 合并或变基，而是把上游的提交逐个移植过来。`upstream` 远程只用于拉取，推送地址已设为 `no-push`。

更新 `main`：

```bash
git fetch upstream
git switch main
git merge --ff-only upstream/main
git switch gateway
```

移植时，从本分支最近一次移植的上游提交（提交说明末尾的 `Upstream:` 尾注）之后开始，逐个处理 `main` 上的提交：用 `git format-patch -1 <提交> --stdout` 取出补丁，按下表把文件路径和 import 路径改到本分支的位置，去掉落在已删除路径上的部分（整个提交都落在那里就跳过），再用 `git am -3` 应用，并在提交说明末尾加上 `Upstream: <上游提交>`。全部移植后执行 `go build ./...`、`go vet ./...` 和 `go test ./...`。

| 上游 | 本分支 |
| --- | --- |
| `main.go` | `cmd/magpie/main.go` |
| `THIRD_PARTY_NOTICES` | `internal/platform/notices/THIRD_PARTY_NOTICES` |
| `internal/{oidc}` | `internal/access/` 下同名目录 |
| `internal/{bridgesid,claudecode,claudeseal,claudetui,codexcat,codexsummary,tuidrive,tuihelper,tuitools}` | `internal/bridge/` 下同名目录 |
| `internal/{egress,gwbudget,gwmw,mtls,routes}` | `internal/gateway/` 下同名目录 |
| `internal/{coderun,mcpauth}` | `internal/mcp/` 下同名目录 |
| `internal/library` 里的 MCP router（`mcp_*.go`、`envref*.go`） | `internal/mcp/`，文件名不同，需对照移植 |
| `internal/{agentenv,appdir,beat,capre,dayzone,desktopdir,dirent,edit,filelock,filememo,ghtoken,lastgood,lazyre,libc,netguard,netproxy,notices,probelog,proc,signinpage,source,sqlitedb,stall,steady,termsafe,testenv,wslrun,zstdidle}` | `internal/platform/` 下同名目录 |
| `internal/{masking,maskrec,pii,redact}` | `internal/privacy/` 下同名目录 |
| `internal/{catalog,qoder}` | `internal/provider/` 下同名目录 |
| `internal/{claudelock,fx,iconproxy,sigv4}` | 并入 `internal/provider`，限定符改为包内调用 |
| `internal/gitaddr` | 并入 `internal/plugin` |
| `internal/{jsmod,middleware}` | `internal/plugin/middleware` |
| `internal/{budget,otlp,sessions,usageapi}` | `internal/usage/` 下同名目录 |
| `internal/gui/` 里管理页用到的接口（`providers.go`、`groups.go`、`usage.go`、`masking.go`、`plugins.go`、`trace.go`、`api.go` 等） | `internal/admin/api/`，结构不同，需对照移植 |
| `internal/gateway/{fastjson,body_has}.go` 及其测试，以及其他文件里的 JSON 工具函数（`marshalPlain`、`withTopValue` 等） | `internal/gateway/fastjson/`，名字改为导出名，对照 [docs/architecture.md](docs/architecture.md) 的「名字对照」 |
| `internal/gui/assets/` | 不移植：管理页是 `frontend/` 下按 `DESIGN.md` 重写的前端，需要的功能另行实现 |

不移植的路径：`site/`、上游的 `docs/`、`.github/`、`.agents/`、`native/`、`build/`、`plugins/`、`Makefile`、`LESSONS.md`、`AGENTS.md`、`CLAUDE.md`、`README.zh-CN.md`、`*_windows.go`，以及已删除的桌面端与 Agent 相关包：`internal/{cli,gui,tui,agent,update,daemon,autostart,davsync,backup,stats,profile,shortcut,artifact,memory,memdistill,memembed,browserext,fasttools,h264,omarchy,awake,pluginrt,gwtool,codexrelay,imagemcp,browsermcp,agentplug,desktopiso,skillscan,androiddns,bark,ccswitchlink,chatpush,claudemem,conptypair,gatewaymode,groupshare,handoff,libshare,settingsapi,settingsmcp,tune,uilang,uninstall,upstream,webview2env,fonts,rosetta,winarm,applog}`。上游给这些功能加的改动如果同时涉及保留的代码，被跳过的部分要看一下是否需要在网关里补上；上游新增的包先决定归入哪个分组，再补进上表。

## 许可

本项目基于 MIT 许可证（见 [LICENSE](LICENSE)），随二进制分发的第三方声明见 [internal/platform/notices/THIRD_PARTY_NOTICES](internal/platform/notices/THIRD_PARTY_NOTICES)，可用 `magpie licenses` 查看。
