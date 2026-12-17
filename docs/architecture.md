# 代码结构

本文说明各目录的用途，规定 Go 代码怎样分包、子包统一写成什么样，以及拆分大包的阶段计划。前端的界面规则见 [DESIGN.md](../DESIGN.md)，开发环境与上游同步见[开发与上游同步](development.md)。

## 1. 目录结构

```text
cmd/magpie/             程序入口，只调用 internal/server
internal/
  server/               启动与装配：子命令、serve、健康检查、环境变量
  admin/                管理页：账号密码登录、会话，以及页面本身的静态文件
    api/                  管理页的数据接口（供应商、路由组、网关密钥、用量、脱敏、MCP、设置）
  gateway/              网关：各协议接口、协议转换、路由与回退、内置工具（搜索、识图、生图）
    antigravity/          Antigravity 账号这一侧的请求：发出时用的模型 id、它拒收的系统提示词行与改写、被拒后告诉 agent 的提示、回复里那种拒绝的认法（与网关的 antigravity_cloak.go 同名对应）
    backend/              订阅后端共用的部分：告诉订阅客户端的工具、随机令牌
      claude/               claude.ai 账号：运行 Claude Code 的命令与环境、交互模式的工具、提示缓存断点、保留的运行与内存、工作副本、预热、签名的思考（与网关的 claude_*.go 同名对应）
      codex/                ChatGPT 账号的 Codex 后端：请求的形状、WebSocket 与保活、模型目录、额度、Cookie、压缩、子线程、标题、搜索（与网关的 codex_*.go 同名对应）
      cursor/               Cursor 账号：Agent 接口的 Run、Connect 分帧与 protobuf、回复的事件流
    classify/             路由组分类模型被告知什么、它的回答怎么读：问意图与难度的提示词和 Chat 请求体、上一轮的摘要、随消息的缩略图、把回答读成意图或级别（问模型、记住回答、让失败的分类模型休息留在网关的 classify.go）
    daylog/               按天存放的记录：一天一个文件、超过大小接着写下一个编号的文件、过完的一天压缩、按天数和总大小清理（网关的路由历史存在这里，Route 的读法和每日统计留在网关的 history.go）
    failwords/            上游失败的措辞怎么读：余额、套餐、限速、并发上限、厂商繁忙等各类限额的说法，各厂商对受限或停用账号的原话，Go 连接无应答的错误，以及拒绝里写的恢复时间（与网关的 rest_*.go、error_reply.go、fallback_refusals.go 同名对应；歇多久、接着试谁留在网关）
    fastjson/             请求体的 JSON 读写（共享请求体字节、按成员查找、快速序列化、按位置改写）
    ir/                   统一中间表示：请求、消息、流式事件、用量
    media/                各家自己接口共用的部分：按主机认出供应商、错误的读法、图片、Ask、Transport
      videogen/             视频：各家视频接口的请求与解析、模型清单、视频 id，一家一个文件
      imagegen/             图片：各家图片接口的请求与解析、尺寸档位，一家一个文件
      speech/               语音：文字转语音、语音转文字在各家自己接口上的请求与解析，一家一个文件
      embedding/            向量：各家自己形状的 embeddings 请求与解析，一家一个文件
    mcpserver/            网关自己的 MCP 服务器：MCP 的 JSON-RPC、向客户端反问、把用户的 MCP 服务器合成一个的 hub（按需加载、代码模式、通知、变更事件）、自带的图片/视觉/搜索/插件工具服务器、限制 MCP 范围的密钥、调用记录
    picture/              请求里的图片：在各协议的请求体里找到它们、HEIC/WebP 转 JPEG、按各家上限缩放、请求体暂存时把 base64 拿出来
    replyread/            上游回复里有什么：事件的内容是否说了话、在思考或为空，回复是否空着或中途结束，厂商用结束原因或错误码表示的拒绝，以及 magpie 自己写进错误的话（与网关的 stream_events.go、reply_status.go 同名对应；判断整个事件是什么要用 magpie 的循环提示，留在网关）
    sseio/                SSE 流的读写，以及按字节就地切分、读取和改写事件
    stepsignals/          从一轮的工具结果看出模型是否卡住（同一失败两次、致命错误、走得深却没改文件）或进展顺利，供智能路由组在梯级间上下移动（移植自 Switchyard）
    textcalls/            把模型写进正文的工具调用变回真正的调用：Hermes、GLM、DeepSeek DSML 等写法的解析，以及 Anthropic、Responses、Chat、Gemini 回复里的流式改写
    toolschema/           各家读工具 JSON Schema 的方式：请求里改写，回复里的参数改回客户端声明的样子，一家一个文件（含 Antigravity 接受的 OpenAPI 子集）
    websearch/            内置网页搜索：各搜索接口的答案与错误、密钥休息、搜索范围、引用，以及各订阅自带搜索的请求与读取（每家一个文件）
    wire/                 协议转换：Anthropic Messages、Chat Completions、Responses、Gemini 各自的请求与回复形状、互转用的部件、各家怪癖的改写、跨协议的 id 与思考签名、Code Assist 信封要求的 Gemini 历史与流里文本调用的读法、Responses WebSocket 的消息（与网关的 anthropic*.go、chat*.go、responses*.go、gemini*.go 同名对应）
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
tools/testshard/        全量测试的运行器：把测试分批放进多个进程同时运行（用法见开发文档）
docs/                   部署、接入、开发与代码结构的文档
```

## 2. 分层与依赖方向

从下到上：

| 层 | 包 | 说明 |
| --- | --- | --- |
| 基础库 | `platform/`、`settings/` | 与业务无关的通用能力 |
| 领域 | `provider/`（及它导入的 `provider/codex`、`provider/claude`、`provider/antigravity`、`provider/copilot`、`provider/opencode`、`provider/cursor`、`provider/grok`、`provider/devin`、`provider/workbuddy`、`provider/catalog`、`provider/qoder`）、`access/`、`usage/`、`privacy/`、`plugin/`、`bridge/`、`mcp/` | 供应商与账号、密钥、用量、脱敏、插件、订阅桥接 |
| 网关基础 | `gateway/fastjson`、`gateway/ir`、`gateway/sseio`、`gateway/daylog` | JSON 读写、统一中间表示、SSE 读写、按天存放的记录 |
| 网关扩展点 | `gateway/gwmw`、`gateway/gwbudget`、`gateway/routes`、`gateway/mtls`、`gateway/egress` | 中间件、密钥限额、路由策略、双向 TLS、出口检测 |
| 网关领域 | `gateway/media`、`gateway/media/videogen`、`gateway/media/imagegen`、`gateway/media/speech`、`gateway/media/embedding`、`gateway/picture`、`gateway/toolschema`、`gateway/websearch`、`gateway/backend`、`gateway/backend/cursor`、`gateway/backend/codex`、`gateway/backend/claude`、`gateway/mcpserver`、`gateway/wire`、`gateway/textcalls`、`gateway/stepsignals`、`gateway/antigravity`、`gateway/classify`、`gateway/failwords`、`gateway/replyread` | 媒体供应商、协议转换、搜索、MCP 服务、订阅后端、正文里的工具调用、卡住信号、Antigravity 的提示词改写、分类模型的提示与回答、上游失败与回复的读法；拆出之前都在 `gateway` 包里 |
| 组装 | `gateway`、`admin/`、`server/` | `Server`、HTTP 路由、请求处理、启动 |

测试专用的 `gateway/gwtest` 不在分层里：只有测试导入它，它可以导入任何下层的包。

规则：

- 只能依赖同层或下层的包；同一层的子包之间不互相导入。
- 目录上的依赖是单向的，方向由父包是什么决定：
  - 父包是组装层时，子包在它之下：`gateway/*` 绝不导入 `gateway`，由 `gateway` 导入它们；
  - 父包是一组子包共用的基础时，子包在它之上：`media/videogen`、`media/speech` 等导入 `media`，`backend/cursor` 导入 `backend`，基础包不导入它们。
- 子包需要上层的能力（发请求、记录用量、读设置）时，自己定义一个窄接口，通常叫 `Host` 或 `Transport`，由上层实现后传入。
- 下层不认识上层的类型。需要替上层保存东西时，提供通用的存取函数，例如 `fastjson.KeepWithHeld` 存任意值。

## 3. 子包格式

- `doc.go` 只写包说明：做什么、不做什么。
- 一个文件一件事：一家供应商一个文件，几家共用的类型和入口放在与包同名的文件里。
- 目录体现关联：一个目录里同一种结构的文件多了（例如各家的视频文件和各家的图片文件混在一起），就按它们的关联拆成子包，每个子包里再一家一个文件；几个文件里重复的样板（每家都有的“认主机、取根地址、判断是否自家密钥”）收成一张表（`media.Vendor`）。
- 导出名不重复包名：写 `fastjson.Decode`，不写 `fastjson.DecodeJSON`。
- 只导出包外用到的名字。只给测试用的钩子在注释里写明。
- 缓存、钩子这类包级状态留在包内，对外只给函数，不暴露结构体内部。
- 方法只能和它的类型在同一个包。类型下沉时，纯运算的方法跟着下沉（`ir.Usage.Plus`）；把它写成某个协议格式的方法改成上层的函数（`anthropicUsage(u)`），等协议层拆出时再随协议走。
- 原来小写、搬家后不得不导出的字段加上 `json:"-"`，序列化结果不变。
- 包名不和常见的局部变量同名：SSE 的包叫 `sseio`，因为 gateway 里有很多叫 `sse` 的变量。
- 子包需要上层的判断（一段供应商报错该回什么状态码），由 `Transport` 这类接口问上层（`StatusOf`），不把上层的判断规则搬下来。
- 一个领域里有的部分要用上层的内部状态（WorkBuddy 的视频要读账号配置），就把它留在上层，由上层先认出它、其余交给子包（gateway 的 `videoAPIOf` 先认 WorkBuddy，再交给 `media.VideoAPIOf`），子包不为它开口子。
- 一个类型既装着各 API 共有的内容、又装着上层的运行状态时，拆成两层：下层是纯数据（`ir.Request`），上层内嵌它再加上状态（gateway 的 `Request`），读写字段的代码不用改。
- 测试跟着代码走：只测本包的测试放在本包。几个包共用的测试数据放 `gateway/gwtest`，只有测试导入它。
- 一个包要在测试时打开全局检查的，在本包写 `main_test.go` 的 `TestMain`，例如 `fastjson.GuardHeld`。

## 4. 拆分方法

拆分有四种：在包内把大文件拆成几个文件，只搬动声明；把长函数拆成步骤，一次调用的状态收进结构体；把包级状态收进持有它的类型；把一部分代码拆成子包，要改名、导出和改写引用。每个阶段做完是一个能单独审查和回滚的提交。

本节的 `mvpkg` 是 `tools/mvpkg` 编出的程序。它是一个独立模块，有自己的 `go.mod`，不进入主程序，也不改变主模块的依赖。用之前先安装到 `$(go env GOPATH)/bin`：

```bash
go install -C tools/mvpkg .
```

### 何时拆

- 一个源文件超过 2000 行，或一个函数超过 300 行，就检查它是否装了不止一件事；是的话按职责拆开。行数只是提醒，拆分的边界按职责划，不按行数平均切。
- 生成的代码、`third_party`，以及 `usage` 里决定调用缓存键的文件不拆（见「拆成子包」第 3 步）。

列出超过 2000 行的源文件，和超过 300 行的函数（行数、文件和函数开头的行）：

```bash
git ls-files 'internal/*.go' | grep -v '_test\.go$' | xargs wc -l | grep -v ' total$' | sort -rn | awk '$1 > 2000'
git ls-files 'internal/*.go' | grep -v '_test\.go$' | xargs awk 'FNR == 1 {s = 0} /^func / {s = FNR} /^}/ {if (s && FNR - s + 1 > 300) print FNR - s + 1, FILENAME ":" s; s = 0}' | sort -rn
```

### 在包内拆文件

1. 给每个声明定好去处：一件事一个文件，文件名沿用包里已有的前缀（`client_*`、`stream_*`、`effort_*`）。包级变量按文件名的顺序初始化，所以先确认要搬的变量初始化时没有副作用，文件里也没有 `init`。
2. 用 `mvpkg -relocate` 逐个文件搬过去：

   ```bash
   mvpkg -dir internal/gateway -relocate 'Server,New,Server.ListenAndServe' -into server.go
   ```

   声明连同它的文档注释、上方单独成段的注释和行尾注释一起搬走。新文件先拿到原文件的全部导入，别名和同名的包都照原样，再去掉用不到的，所以不会导入错包。
3. 删掉原来只为长文件服务的分节标题。用 `grep -rn '旧文件名'` 找出注释和测试里按文件名指向原文件的地方，改成新文件；把源文件当测试素材读的测试（`loop_guard_test.go`）换成仍然够长的文件。
4. 核对只是搬动：`moved` 子命令拿拆分前的文件对照包里现在的文件，列出原文没有原样出现的声明和注释。除了有意删掉的分节标题，应当一条也没有：

   ```bash
   git show HEAD:internal/gateway/gateway.go > /tmp/gateway.old.go
   mvpkg -dir internal/gateway moved /tmp/gateway.old.go
   ```

   然后编译，运行 `go vet ./...` 和全量测试。

### 拆长函数

一个长函数的局部变量在前后几段之间传来传去，拆成独立的小函数就要么参数很长、要么返回值很多。这时把一次调用的状态收进一个结构体，每一段成为它的一个方法（`passTurn`、`serveTurn`、`serveTry`），原函数只剩按顺序调用各步骤，以及留在它里面的 `defer`。各段之间不共享局部变量的函数（逐条注册路由的 `settingsRoutes`）不需要结构体，每一段直接成为一个函数。

| 要做的事 | 命令 |
| --- | --- |
| 看函数顶层每条语句的行号、声明的局部变量、里面的 `return`、`defer`、`continue` 和 `break`，以及每个局部变量从哪行用到哪行 | `mvpkg -dir internal/gateway outline Server.passthrough` |
| 看某一行开始的循环或代码块里的语句 | `mvpkg -dir internal/gateway outline Server.serve 154` |
| 按计划把函数拆成方法 | `mvpkg -dir internal/gateway steps plan.txt` |
| 把函数顶层的闭包改成一个新类型的方法 | `mvpkg -dir internal/gateway/toolschema closures AntigravityPlain antigravitySchema as 类型的文档` |
| 把方法按职责收进文件 | `mvpkg -dir internal/gateway -relocate 'passTurn.send,passTurn.retryFields' -into passthrough_retry.go` |
| 核对注释一行不少 | `mvpkg -dir internal/gateway moved /tmp/passthrough.old.go` |

计划每行一条指令，`//` 之后的文字成为生成的文档注释：

```text
func Server.passthrough
type passTurn t // passTurn is one request passthrough relays: …
step nameModel 38-63 // nameModel reads the reply limit the client asked, …
step responsesBody 130-224 // responsesBody fits a Responses request to the provider: …
```

| 指令 | 作用 |
| --- | --- |
| `func 类型.函数` | 要拆的函数 |
| `type 类型名 接收者` | 状态结构体和它方法的接收者名；接收者名不能是函数里已经用到的名字。不写 `type` 时每个步骤成为一个函数，参数是它用到的形参（用到接收者时是同一类型的方法），各步骤不能用函数里在它之外声明的局部变量 |
| `step 方法名 起行-止行` | 一个步骤：这些行里同一个语句列表的整条语句，可以是函数顶层的几条，也可以是 `switch` 里一个 `case` 的全部语句，或一个 `if`、`else` 里的几条。`steps` 会把紧贴在上面的注释一起带走 |
| `step 方法名 起行-止行 defers` | 同上，并允许步骤里有 `defer`，它在步骤结束时运行。只用于步骤结束和函数返回之间不再执行别的代码的情况，例如以 `return` 结尾、`defer` 只取消本步骤自己的上下文的 `case` |
| `ptr 形参` | 不写 `type` 时，步骤拿到这个形参的地址，可以改写它；形参的类型在本包声明时，用到它的步骤成为这个类型的方法（`saveOwn` 的 `s`） |
| `answer` | 有返回值的函数里，步骤借以结束函数的 `answer` 方法的文档 |
| `carry 行号` | 这一行开始的顶层语句用到的局部变量也收进结构体，留给之后用 `loop` 拆它 |
| `loop 行号 方法名` | 不拆函数顶层，改拆这一行开始的循环的循环体：每一轮的状态收进新的结构体，循环体成为它的方法 |
| `ends 类型 继续 下一轮 结束` | `loop` 的步骤怎样结束：做这一轮的下一步、进入下一轮、结束循环 |

`serve` 分两次拆：先用 `carry` 拆循环以外的部分，循环用到的局部变量收进 `serveTurn`；再用 `loop` 把循环体拆进 `serveTry`。

由闭包组成的函数（`AntigravityPlain`、`fetchPage`、`readOutput`），先用 `closures` 把它顶层声明的闭包改成一个新类型的方法：闭包用到的局部变量和形参成为字段，函数开头创建这个值，对字段和闭包的使用都改写成 `as.x`。先声明 `var walk func(…)` 再赋值的递归闭包也可以。之后哪个方法仍超过 300 行，再按普通函数拆它。

一个步骤本身仍超过 300 行时，再对它的方法拆一次：`providerAction` 先把 `save` 分支整个拆成 `providerTurn.save`，再把 `save` 拆进 `providerSave`。`steps` 只把被拆的那一层的顶层局部变量收进结构体，所以一个分支里的局部变量要跨步骤使用时，先把这个分支拆成方法，让它们成为方法的顶层局部变量。

`steps` 只改写到保持原有行为所需的程度：

- 只在一个步骤里用到的局部变量留在那个方法里；跨步骤用到的成为字段，结构体里按第一次给它赋值的步骤分组。
- 只读的参数，和声明之后再不被写的字段，在用到它们的方法开头复制成同名局部变量，代码照原样读；其他字段写成 `t.x`。
- 声明为零值的局部变量不再单独声明，它的注释移到字段上。
- 步骤里的 `return` 改为告诉调用方函数到此结束：没有返回值的函数，步骤返回 `bool`；有返回值的，经 `answer` 记下返回值。不写 `type` 时，只返回 `error` 的函数的步骤直接返回这个 `error`，`nil` 表示继续，所以步骤里不能有 `return nil`。循环体里的 `continue` 和 `break` 改为返回 `ends` 给的值；`case` 末尾的步骤里提前结束这个 `case` 的 `break` 改为 `return`。
- 闭包捕获的变量成为字段后仍是同一个变量。循环每一轮新建一个结构体，每轮仍有自己的变量；循环体改过的循环变量在这一轮结束时写回。

计划要绕开 `steps` 拒绝的写法，换一个步骤边界：

- `defer` 不进步骤：它会在步骤返回时运行，而不是在函数返回时。含 `defer` 的语句留在原函数里；藏在分支里的 `defer`，先改成在分支外登记（`passthrough` 的 `relThink`），或者在函数开头登记一个按标记执行的 `defer`（`providerAction` 的 `readRatesSoon`），执行顺序不变。确认步骤结束后函数立即返回时，用 `defers` 标记。
- 标签、`goto`、`fallthrough`，以及跳出步骤的 `break` 和 `continue`。
- 一个 `switch` 有几十个各只几行的分支时，逐个拆成方法得不偿失：先把一串相邻的分支原样收进一个内层 `switch`，外层只留一个列出这些值的分支（`providerAction` 的 `setting`），再把这个分支拆成一步。分支之间没有 `fallthrough` 时行为不变。

有些写法 `steps` 能处理，但结果难读或有代价，先做一次等价改写再拆：

| 情况 | 改写 | 例子 |
| --- | --- | --- |
| `loop` 不接受循环体里的 `return` | 循环之后没有别的代码、每个 `return` 都直接在循环体里（不在内层的 `switch`、`select` 或循环里，那里的 `break` 跳出的是它们）时，把返回值记下再 `break`，循环之后统一返回 | `forwardTranslated` |
| 被改写的形参会成为字段，函数里每次使用都要写成 `t.x` | 只在第一条语句改写时，形参换个名字，改写的结果声明成同名局部变量；在开头几条语句改写时，在那里把函数切成两个，后一个不再改写形参 | `restAfterFailure` 的 `code`，`anthropicBody` 和 `anthropicBodyOf` |
| 几个步骤共用的局部变量声明在 `case` 或循环体里，不能跨步骤 | 没有闭包按轮捕获它们时，把声明提到 `switch` 或循环之前，循环里改用 `=`（`var x T` 改成 `x = nil`，每轮仍从零值开始） | `codexBackend`、`codexUpstreamOn` |
| 闭包被存到比这次调用活得更久的地方，例如请求上 | 闭包捕获局部变量而不是状态结构体：捕获结构体会让它和它持有的请求体一起活到请求被释放 | `serveSubscriptionAs` 的 `bindFetch` 和缓存报告 |

拆完编译，运行 `go vet ./...` 和全量测试。`moved` 应当只报被拆的函数本身：它逐行对照注释，不计缩进。

### 把包级状态收进 Server

网关自己的运行状态，例如学到的超长上限、被拒的加密内容和它的归属、Jev 对意图的判断、轮次规则、路由计数和会话粘性，是 `Server` 的字段，不是包级变量。这样每个 `New()` 都从空开始，两个 `Server` 互不影响，测试也不用在 `fresh()` 里逐个清空。几个进程共用、存在磁盘上的状态（路由历史）写成自带锁的存储对象，目录由调用方给出（`daylog.Store`），它的测试用临时目录，不必设置 `HOME`。

一个进程只服务一个网关，所以一个测试也只用一个：`serverOf(t)` 是这个测试的 `Server`，在第一次请求时创建，`post()` 等辅助函数都用它，上一个请求留下的休息、轮次和计数在下一个请求里仍在。`fresh(t)` 换了 `HOME`，也丢掉这个测试已有的 `Server`：之后的 `serverOf(t)` 在新的 `HOME` 下重建，不会留着旧路径和上一轮的状态。测试要的是另一个网关时才写 `New()`：模拟重启、两个网关并排、或者每次调用都返回新网关的辅助函数（`vertexServe`）。

保护进程端口的状态留在包级：认证限流计的是进程收到的错误密钥，`lanGuard` 和 `callerGuard` 包着的处理器不只属于 `Server`（网页端内嵌的处理器也经过它们）。

| 要做的事 | 命令 |
| --- | --- |
| 列出包里每个包级变量，以及用到它的类型和普通函数 | `mvpkg -dir internal/gateway holders` |
| 列出几个变量各自的使用方，包括测试 | `mvpkg -dir internal/gateway holders refusedSeals sealedWho` |
| 看几个函数在哪里被调用，调用处有没有 `*Server` | `mvpkg -dir internal/gateway callsites Server noteRefused refused` |
| 把变量变成 `Server` 的字段，把用到它们的普通函数变成方法 | `mvpkg -dir internal/gateway hold Server refusedSeals,sealedWho noteRefused,refused` |

`hold` 把每处引用改写成作用域里那个 `*Server` 的字段或方法：在变成方法的函数里用接收者 `s`；在其他地方用类型为 `*Server` 的变量，或者指向一个含 `*Server` 字段的结构体的变量（`rq.s`）；在测试里两者都没有时用 `serverOf(t)`。变量的文档注释随它移到字段上，初始值改在 `New()` 里设置。

遇到下面的情况，`hold` 只列出问题，一处也不改。先手工处理，再重跑：

| 问题 | 处理 |
| --- | --- |
| 某处引用找不到 `*Server` | `fresh()` 和测试里清空这个变量的语句直接删掉；普通函数里的，把函数一并列进 `hold`，或者给没有 `Server` 的状态结构体加一个 `s` 字段（`ruleLookup`） |
| 测试在 `synctest.Test` 的气泡里用到 | 在气泡外先写 `s := serverOf(t)`：气泡给闭包的是另一个 `t`，在气泡里建的 `Server` 不是这个测试的 |
| 测试写的是零值 `&Server{}` | 改成 `serverOf(t)`：零值的 map 是 nil，写入时 panic |
| 函数里有名为 `s` 的参数或局部变量 | 先给它改名 |
| `Server` 已有同名的字段或方法 | 先用 `mvpkg rename` 给函数改名（`withoutRefused` 改为 `withoutRefusedSeals`） |
| 变量不是单独声明，或者初始值不是它那个类型的复合字面量 | 先改写声明 |

### 拆成子包

每个阶段都按这三步做：

1. 先在原包里解耦，每一步都保持编译通过：
   - 把散落在各处的同类函数归到一个文件（`mvpkg -relocate`）；
   - 改掉下沉后会撞名或含糊的名字（`mvpkg rename`）；
   - 把留不下的方法改成函数（`mvpkg detach`）；
   - 拆分混了两层内容的结构体，先拆它的字面量（`mvpkg splitlit`），再拆类型；
   - 把下沉代码对上层类型的引用改成通用接口，共用的测试数据移到 `gwtest`。
2. 用 `tools/mvpkg` 搬迁。先不带 `-apply` 运行：它按类型信息列出会移走的测试、要导出的名字（加 `-why` 说明谁在用），以及挡住搬迁的引用、撞名、会被局部变量遮住的包名、外面写的不带字段名的结构体字面量（用 `keyed` 子命令补上字段名）、要导出的内嵌字段，和导出后会遮住内嵌类型提升上来的同名字段或方法的成员（这种情况能编译通过，原来读提升字段的地方会悄悄改读新字段；`shadows` 子命令列出模块里所有这样的遮挡，搬迁前后对比）。确认后带上 `-rename` 起好的名字和 `-apply` 执行：所有文件先移动，再写改动，出错时不会留下改了一半的包；模块里其他导入原包的包（测试也算）用到搬走的名字的地方一并改写；某个文件已经导入了另一个同名的包时，新包以「原包名+子包名」的别名导入（`providercodex`）。留下的代码里写着与搬走的匿名结构体相同的类型时编译会失败，给它起个名字（`claude.Window`）。搬走的文件用 `//go:embed` 嵌入的文件随它一起搬走。子包要导入原包时（父包是共用基础的情况）加 `-up`：搬走的代码用到留下的名字时改成带包名的写法，没导出的就导出，而留下的代码不能再用搬走的名字。执行完它打印包级名字的新旧对照，用 `comments` 子命令把注释里的旧名字也改掉（`-in` 给出导入方的目录；文件的代码里还有同名的标识符时，那是别的东西——字段、方法、局部变量——这个文件的注释不改；只有一个驼峰的名字，如 `apiKey`，只在代码用到新名字的文件里改，以免改到文件格式里的同名字段），再用 `docnames` 把文档注释开头的名字改成导出后的写法。只测子包的测试用 `movetests` 移进子包。搬完后名字里不再重复包名：写 `codex.SetAutoReset`，不写 `codex.SetCodexAutoReset`。`names` 子命令列出包级名字；`rename` 按类型信息改名，导入这个包的其他包（测试也算）一并改写，内嵌这个类型的字段名也跟着改；新名字在某处用到它的地方已经是局部变量、文件导入的包名或内置名时不改（加 `MVPKG_SKIP=1` 时跳过并说明，否则报错）。去掉厂商词后只剩一个小写单词的名字（如 `cursorGet`）保留前缀，以免和同名的局部变量混淆。导出的名字按 Go 的写法拼缩写（`id` 导出为 `ID`，`apiKey` 为 `APIKey`）。原来没导出的字段导出后会被 `encoding/json` 等编码器读写，没有标签时连 `Unmarshal` 也会填它：`encoded` 子命令列出编码器可能碰到的（直接交给编码器，或转成接口值的）结构体里没有 json 标签的导出字段，搬迁导出的字段出现在里面时给它加 `json:"-"`，保持原来的编码结果。
3. 运行 `go vet ./...` 和全量测试（`go run ./tools/testshard ./...`，见[开发与上游同步](development.md#测试)）。`internal/usage` 里 `rowSource` 嵌入的文件决定调用缓存的键：这些文件的字节一变，每个用户升级后都要重读全部调用分片，`TestRowSourceKeyMovesOnPurpose` 会报红。搬迁改到这些文件时，在原包留一个转发（`provider.EffortFamily`），让它们保持原样。然后再同步文档：本文的目录结构、分层表和阶段表。最后运行 `mvpkg -dir . docs`，它核对目录结构与分层表里写到的目录和包都确实存在。

找下一块可拆的代码时，先运行 `mvpkg -dir internal/gateway graph`：它列出每个文件用到包里哪些别的文件，依赖少、彼此相连的一组文件就是现成的子包。一组文件里既有协议又有 `Server` 上的方法时，运行 `mvpkg -dir internal/gateway -files a.go,b.go movable`：它列出这些文件里不依赖留下代码的声明（类型连同方法算一个整体），加 `MVPKG_BYFILE=1` 按文件分开列出。先用 `-relocate` 把每个文件可移的部分收进一个临时文件，再整体搬进子包，子包里的文件与网关里留下的文件同名对应（`backend/codex/socket.go` 对 `codex_socket.go`）。混在一个测试文件里的单元测试用 `testsplit` 分出来，随代码一起搬走。

## 5. 阶段

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| 1 | `gateway/fastjson`：请求体的 JSON 读写；`gateway/gwtest`：共用测试数据 | 已完成 |
| 2 | `gateway/ir`：统一中间表示，`Request` 拆成 `ir.Request` 和内嵌它的 gateway `Request`；`gateway/sseio`：SSE 读写 | 已完成 |
| 3 | `gateway/media`：各家自己接口的适配器，经 `Transport` 发请求；视频、图片、语音、向量各成子包（`videogen`、`imagegen`、`speech`、`embedding`），请求类型拆成纯数据（语音的 JSON、转写的 `speech.Hearing`）和留在网关的状态 | 已完成 |
| 4 | `gateway/websearch`：搜索接口的答案与错误、密钥休息、搜索范围、引用；`gateway/toolschema`：各家工具 JSON Schema 的改写；`gateway/picture`：请求里的图片；`fastjson` 收下按位置改写 JSON 的函数。`gateway/mcpserver`：MCP 的消息、hub 与自有服务器的工具，处理请求的 `Server` 方法留在网关里同名的 `mcp_*.go`、`hub_*.go`、`*_mcp.go` | 已完成 |
| 5 | `gateway/wire`：Anthropic Messages、Chat Completions、Responses、Gemini 四种协议的请求与回复形状、互转用的部件和各家怪癖的改写；发请求、要用 `Server` 的部分留在网关里同名的 `anthropic*.go`、`chat*.go`、`responses*.go`、`gemini*.go`。网关里原有的 `wire` 类型改名为 `archiveWire`，免得遮住包名 | 已完成 |
| 6 | `gateway/backend`：订阅后端共用的工具形状与令牌；`gateway/backend/cursor`、`gateway/backend/codex`、`gateway/backend/claude` 已拆出（Server 上的方法留在 gateway 的 `cursor_serve.go`、`codex_*.go`、`claude_*.go`，与子包里的文件同名对应） | 已完成 |
| 7 | `provider`：`provider/codex`、`provider/claude`、`provider/antigravity`、`provider/copilot`、`provider/opencode`、`provider/cursor`、`provider/grok`、`provider/devin`、`provider/workbuddy` 已拆出（留在 provider 的 `codex_*.go`、`claude_*.go`、`agy_*.go`、`copilot_*.go`、`opencode_*.go`、`cursor*.go`、`grok*.go`、`devin*.go`、`workbuddy*.go` 管账号列表与额度汇总，与子包里的文件同名对应）；各家云 API 的请求签名收进 `platform/cloudsign`；各厂商共用的签到记录从 WorkBuddy 的文件移到 `checkin.go`。其余厂商（mistral、kiro、zcode、chatgpt、stepfun 等）和按职责成组的文件（`*_checkin.go`、`*_usage.go`、`*_plan.go`）只有约一半声明不依赖 `Provider`、`Login` 和额度类型，留在 provider，以文件名前缀成组 | 已完成 |
| 8 | `usage/sessions`：`usage/sessions/store` 收下每个会话文件的解析结果与缓存（包括各 agent 解析时留下的状态，如 Codex、Claude Code 的用量核算、各 agent 读调用时按文件带着的状态和数据库型 agent 的读取句柄）、会话与调用等记录类型，以及各 agent 读取器共用的读行、瘦身、搬运和对话记录工具；`sessions` 用类型别名对外保留 `Session`、`Call` 等名字，`usage` 里决定调用缓存键的文件继续读 `sessions.CachePath`。多文件的 agent 各成子包（`agy`、`claude`、`codex`、`cursor`、`devin`、`droid`、`dsh`、`gateway`、`grok`、`hermes`、`kimi`、`opencode`、`pi`、`workbuddy`、`zcode`），要用 `sessions` 的列表与缓存的部分留在 `sessions` 里同名的文件；只有一个文件的 agent 留在 `sessions`。`zcode` 建在 `opencode` 之上，所以认得 ZCode 表的 OpenCode 读取留在 `sessions`；`sessions/gateway` 在包外以 `sessionsgateway` 导入 | 已完成 |
| 9 | `admin/api`：`providers.go` 按职责拆开（路由、单个动作的处理、JSON 结构、单个服务商的信息、休息原因、输入解析、登录），同一主题的文件用同一前缀（`provider_*`、`signin_*`、`model_*`、`group_*`） | 已完成 |
| 10 | `platform/proc`：判断能否启动 wsl.exe 的部分拆成 `platform/wsl`（proc 造的每条命令都先问它，所以它不在 `proc` 之下，和在发行版里跑命令的 `wslrun` 并列）；找出占着端口的进程、判断它是不是 magpie、端口被谁或被系统保留拆成 `proc/listen`；像用户自己的 shell 那样找程序（登录 shell 的 PATH 与环境、node 版本管理器、mise 包装、版本号）拆成 `proc/tool`。`listen` 与 `tool` 建在 `proc` 之上；结束进程（`Terminate`、`Kill`、信号）、进程树、探测、内存读数留在 `proc` | 已完成 |
| 11 | `plugin`、`usage`：评估后不拆。`plugin` 里成组的文件（`bun*`、`dist*`、`git*`、`readme_*`）都要用 `store.go` 的 `Entry`、`Dir`，包里其余部分又反过来用它们，拆开得先为两边设计接口，已按文件名前缀成组。`usage` 的 `request_*`、`log_*` 几乎都在 `rowSource`、`logSource` 的嵌入列表里，搬走会改调用缓存的键 | 已完成 |
| 12 | 测试提速：新增 `tools/testshard`，把测试分批放进多个进程同时运行；测试里 Codex 旁路调用等待回合的时间从 5 秒缩短为 100 毫秒 | 已完成 |
| 13 | 拆 `gateway.go`：1.4 万行按职责拆成 27 个文件（`server.go`、`serve.go`、`passthrough.go`、`forward.go`、`models_list.go`、`refused_fields.go`、`error_reply.go` 等），只搬动声明；`gateway.go` 只留版本、地址与运行状态。`serve.go` 和 `passthrough.go` 各是一个超长函数，留到阶段 18 | 已完成 |
| 14 | 拆 `gateway` 里其余 8 个超过 2000 行的文件（`claude_subscription.go`、`fallback.go`、`routing.go`、`codex_backend.go`、`affinity.go`、`prompt.go`、`draw.go`、`codeassist.go`），按职责拆出 69 个文件，只搬动声明。新文件沿用原文件的前缀（`claude_*`、`fallback_*`、`codex_*` 等）；`fallback.go` 里暂扣回复的 `holdWriter` 和 `routing.go` 里的休息另起前缀 `hold_*`、`rest_*`。拆完后网关里只剩 `serve.go` 超过 2000 行 | 已完成 |
| 15 | 把 `gateway` 里不依赖 `Server` 的代码拆成子包：`stepsignals`（从工具结果看出模型卡住）、`textcalls`（把写进正文的工具调用变回调用）、`antigravity`（Antigravity 拒收的系统提示词、改写与拒绝的认法）。为此 SSE 事件的字节操作并入 `sseio`，Code Assist 需要的 Gemini 历史整理和流里文本调用的读法并入 `wire`，Antigravity 接受的 Schema 子集并入 `toolschema`。`claude_*`、`codex_*`、`fallback_*`、`hold_*`、`affinity_*` 几乎都是 `Server` 上的方法或读写它的状态，留在网关，以文件名前缀成组 | 已完成 |
| 16 | 拆第二批子包：`failwords`（上游失败的措辞与恢复时间）、`replyread`（回复的内容、空回复、拒绝码与 magpie 自己写进错误的话）、`classify`（分类模型的提示与回答的读法）。留在网关的：各项休息策略；分类模型的回答缓存、失败休息，以及从请求里读出用户原话的部分；判断整个事件的 `eventOf`（要认 magpie 多语言的循环提示）。`history` 的文件存储与按账号的统计共用一把锁和一个状态结构，拆开要先改锁，并入阶段 19 | 已完成 |
| 17 | 拆其他包里超过 2000 行的文件：`provider` 的 `models.go`、`provider.go`、`group.go`、`balance.go`、`logins.go`、`account.go`、`test.go`，以及 `settings.go`、`catalog.go`、`backend/claude/subscription.go`、`plugin/host.go`、`plugin/providers.go`、`fastjson.go`、`redact.go`、`sessions.go`，共 15 个文件按职责拆出 108 个，只搬动声明。新文件沿用原文件名作前缀（`models_*`、`group_*`、`host_*` 等），`backend/claude` 的新文件与网关的 `claude_*.go` 同名对应。`settings.go` 仍有 1814 行，其中 `Settings` 结构体一个声明就占 1666 行；`usage/request_page.go` 决定调用缓存的键，不拆 | 已完成 |
| 18 | 拆 `serve`（4341 行）和 `passthrough`（1779 行）两个超长函数：一次请求的状态收进 `serveTurn`、`passTurn`，`serve` 循环的每一轮收进 `serveTry`，各段成为它们的方法，按职责分进 `serve_*.go`、`passthrough_*.go`；每个方法都不到 300 行 | 已完成 |
| 19 | 去掉测试之间共享的包级状态，第一批：路由历史的文件存储拆成 `gateway/daylog`，状态收进自带锁的 `daylog.Store`，目录由调用方给出；`fresh()` 清空的缓存里，超长上限、加密内容的拒收与归属、Jev 的级别判断、远端刷新和 Codex 重置的记录改由 `Server` 持有 | 已完成 |
| 20 | 拆 `admin/api` 里超过 300 行的函数：`providerAction`（1716 行）分两层拆进 `providerTurn` 和 `providerSave`，`providerInfoWith` 拆进 `providerView`，`settingsRoutes`、`usageRoutes`、`pluginRoutes`、`callerKeyRoutes` 按设置页和用量页的区域拆成各自注册一组路由的函数 | 已完成 |
| 21 | 拆 `gateway` 里超过 300 行的 16 个函数：`readOutput` 的闭包改成 `outputRead` 的方法，再把处理一行输出的 `line` 拆进 `outputLine`；`forwardTranslated` 的循环体拆进 `translatedTry`；`codexUpstreamOn`、`forwardOnce`、`startRun`、`serveSubscriptionAs` 等各拆进自己的状态类型。步骤多的放进沿用原文件名作前缀的新文件：`claude_output_line.go`、`claude_subscription_turn.go`、`codex_backend_upstream.go`、`forward_translated_retry.go`、`responses_read.go`。之后仓库里不再有超过 300 行的函数 | 已完成 |
| 22 | 拆其他包里超过 300 行的函数：`settings` 的 `saveOwn` 把检查和整理拆成 `Settings` 的四个方法，`toolschema` 的 `AntigravityPlain` 把闭包改成 `antigravitySchema` 的方法，`access` 的 `Update` 把两种改限额的操作改成 `Key` 的方法，`catalog` 的 `fetchPage` 把发请求的闭包改成 `pageAsk` 的方法 | 已完成 |
| 23 | 同一测试共用一个 `Server`（`serverOf`），再把轮次规则、分类结果和路由计数收进 `Server`；`admin/api` 经它服务的 `Server` 读分类器的失败。认证限流保护进程的端口，留在包级 | 已完成 |
| 24 | 会话粘性（`sticks`，以及写 `affinity.json` 的待写标记和锁）收进 `Server`；`fresh(t)` 换 `HOME` 时一并换掉测试的 `Server` | 已完成 |
| 25 | 休息表、限额提示和 Codex 的轮次状态收进 `Server`（`admin/api` 经它服务的 `Server` 读 `RestsUnder`、`LimitNoticesUnder`）。先要改 `provider` 回调网关的方式：账号读数的变化经 `init` 时注册的钩子告诉网关（`OnRenewed`、`OnStarted`、`OnEased`、`OnCredits`），这些钩子只增不减，`ImageRest` 只有一个；状态按 `Server` 分开后，钩子要按 `Server` 订阅，在它停用时退订 | 待定 |
| 26 | 配置目录由调用方传入，不再从 `HOME` 推出，之后测试可以在一个进程里并行。非测试代码有 166 处从 `HOME` 推出路径，测试里有 1863 处设置 `HOME`；`HOME` 同时指向各 agent 自己的配置（`~/.claude`、`~/.codex`），这些路径也要由调用方给出 | 待定 |
| 27 | 用量记录与网关的运行状态分开：谁回答过每段对话（Codex 的加密推理只有封装它的账号打得开，亲和关系过期后靠它找回账号）原先从 `usage.jsonl` 读，改由 `usage.Append` 写入调用时记进 `answered.jsonl`，保留 30 天，第一次读时从日志补齐。之后「清除全部用量」（`gateway.ClearRequests`）真正删除：调用记录及由它派生的磁盘缓存、窗口估算、限额与预算的已用量，路由历史和路由组的周统计，网关内存里已结束的请求与合计，录下的对话，本机的请求原文存档；进行中的请求保留，结束后照常记下 | 已完成 |
| 28 | 一个请求的数字只记一份：token 与费用只在用量记录里（`usage.jsonl`，每次尝试一行，带请求的 `route_id`），路由历史写入时不再带 `usage`、`tokens`、`out`、`reasoning`，读时由 `gateway.fillUsage` 按请求 id 从用量记录补回（`usage.VisitRoutes`，探测、MCP、搜索的行也读；顾问调用排在它所在的那次尝试之前，最后一次自己的尝试是请求的 token），之前写下自带数字的旧行照旧读自己的；路由页按记录的计价字段计价，与用量页一致。上下文页一次补齐要读的所有天（`gateway.HistoryDays`），当天的缓存随用量记录变长而失效。路由历史超过 30 天或超出总大小时不再删除，`daylog.Store.Slim` 把那天合成一个 `<day>.slim.jsonl.gz`，每行只留请求的去向（`slimRoute`：谁发的、要什么、候选与每次尝试的结果），不计入保留的天数与大小，请求页列出的请求都能打开路由图。两份记录搬进 `~/.config/magpie/requests/`（`usage.RequestsDir`：`usage.jsonl` 与 `routes/`），服务启动时由 `usage.MoveLog`、`gateway.MoveHistory` 各搬一次 | 已完成 |
