# 代码结构

本文规定 Go 代码怎样分包、子包统一写成什么样，以及拆分大包的阶段计划。各目录的用途见 [README](../README.md) 的「目录结构」，前端的界面规则见 [DESIGN.md](../DESIGN.md)。

## 1. 分层与依赖方向

从下到上：

| 层 | 包 | 说明 |
| --- | --- | --- |
| 基础库 | `platform/`、`settings/` | 与业务无关的通用能力 |
| 领域 | `provider/`、`access/`、`usage/`、`privacy/`、`plugin/`、`bridge/`、`mcp/` | 供应商与账号、密钥、用量、脱敏、插件、订阅桥接 |
| 网关基础 | `gateway/fastjson`；计划中：`gateway/ir`、`gateway/sse` | JSON 读写、统一中间表示、流式读写 |
| 网关扩展点 | `gateway/gwmw`、`gateway/gwbudget`、`gateway/routes`、`gateway/mtls`、`gateway/egress` | 中间件、密钥限额、路由策略、双向 TLS、出口检测 |
| 网关领域 | 计划中：`gateway/wire/*`、`gateway/media/*`、`gateway/search`、`gateway/mcp`、`gateway/hub`、`gateway/backend/*` | 协议转换、媒体供应商、搜索、MCP 服务、订阅后端；拆出之前都在 `gateway` 包里 |
| 组装 | `gateway`、`admin/`、`server/` | `Server`、HTTP 路由、请求处理、启动 |

测试专用的 `gateway/gwtest` 不在分层里：只有测试导入它，它可以导入任何下层的包。

规则：

- 只能依赖同层或下层的包；同一层的子包之间不互相导入。
- 子包绝不导入它的父包：`gateway/*` 不导入 `gateway`，由 `gateway` 导入它们。
- 子包需要上层的能力（发请求、记录用量、读设置）时，自己定义一个窄接口，通常叫 `Host` 或 `Transport`，由上层实现后传入。
- 下层不认识上层的类型。需要替上层保存东西时，提供通用的存取函数，例如 `fastjson.KeepWithHeld` 存任意值。

## 2. 子包格式

- `doc.go` 只写包说明：做什么、不做什么。
- 一个文件一件事：一家供应商一个文件，几家共用的类型和入口放在与包同名的文件里。
- 导出名不重复包名：写 `fastjson.Decode`，不写 `fastjson.DecodeJSON`。
- 只导出包外用到的名字。只给测试用的钩子在注释里写明。
- 缓存、钩子这类包级状态留在包内，对外只给函数，不暴露结构体内部。
- 测试跟着代码走：只测本包的测试放在本包。几个包共用的测试数据放 `gateway/gwtest`，只有测试导入它。
- 一个包要在测试时打开全局检查的，在本包写 `main_test.go` 的 `TestMain`，例如 `fastjson.GuardHeld`。

## 3. 拆分方法

每个阶段都按这三步做，做完是一个能单独审查和回滚的提交：

1. 先在原包里解耦。把散落在各处的同类函数归到一个文件（`mvpkg -relocate`）。把要下沉的代码对上层类型的引用改成通用接口。共用的测试数据移到 `gwtest`。
2. 用 `tools/mvpkg` 搬迁。先不带 `-apply` 运行：它按类型信息列出会移走的测试、要导出的名字（加 `-why` 说明谁在用）和挡住搬迁的引用。确认后带上 `-rename` 起好的名字和 `-apply` 执行，再用 `comments` 子命令改写注释里的旧名字。
3. 运行 `go vet` 和全量测试，再同步文档：本文的分层表、阶段表和名字对照，README 的目录结构和上游对照表。

`tools/mvpkg` 是一个独立模块，有自己的 `go.mod`，不进入主程序，也不改变主模块的依赖。

## 4. 阶段

| 阶段 | 内容 | 状态 |
| --- | --- | --- |
| 1 | `gateway/fastjson`：请求体的 JSON 读写；`gateway/gwtest`：共用测试数据 | 已完成 |
| 2 | `gateway/ir`：把 `Request` 拆成纯中间表示和本次请求的运行状态；`gateway/sse` | 待做 |
| 3 | `gateway/media`：视频、图片、语音、检索的供应商适配器，经 `Transport` 发请求 | 待做 |
| 4 | `gateway/search`、`gateway/mcp`、`gateway/hub` | 待做 |
| 5 | `gateway/wire`：anthropic、chat、responses、gemini 协议转换 | 待做 |
| 6 | `gateway/backend`：codex、claude、copilot 等订阅后端 | 待做 |
| 7 | `provider`：各家订阅（codex、claude、agy、copilot、cursor…）、额度、迁移拆为子包 | 待做 |
| 8 | `usage/sessions`、`usage`、`plugin` | 待做 |
| 9 | `admin/api`：`providers.go` 按动作拆成多个文件 | 待做 |

## 5. 名字对照

从上游移植改动时，落在已拆出代码上的部分按下表改名。表里没有的名字，规则是首字母改大写（`bodyHas` → `fastjson.BodyHas`）。

### `gateway/fastjson`

来自上游的 `internal/gateway/fastjson.go`、`body_has.go`，以及以下文件里的 JSON 工具函数：

| 函数 | 上游所在文件 |
| --- | --- |
| `marshalPlain` | `toolsearch.go` |
| `marshalJSON` | `codex_backend.go` |
| `rawJSON` | `codex_spawn_models.go` |
| `jsonStringIs` | `chattidy.go` |
| `decodeAny` | `additional_tools.go` |
| `decodeNumbers` | `phase.go` |
| `jsonField` | `prompt_image.go` |
| `topValue` | `tier_record.go` |
| `withTopValue` | `tool_blocks_paired.go` |
| `jsonStringBody` | `upstream_said.go` |
| `jsonInner` | `responses_items.go` |
| `jsonText` | `grok_integral.go` |
| `jsonMembers`、`jsonMember` | `zenfree.go` |

改了名的（其余按首字母大写）：

| 上游 | 本分支 |
| --- | --- |
| `decodeJSON`、`decodeJSONView`、`decodeJSONFacts` | `Decode`、`DecodeView`、`DecodeFacts` |
| `marshalJSON`、`rawJSON` | `Marshal`、`RawOf` |
| `jsonCheck`、`jsonValid`、`jsonSize`、`jsonNull` | `Check`、`Valid`、`Size`、`Null` |
| `jsonDataNonEmpty`、`jsonStringNonEmpty`、`jsonStringIs`、`jsonStringBody` | `DataNonEmpty`、`StringNonEmpty`、`StringIs`、`StringBody` |
| `jsonText`、`jsonField`、`jsonInner`、`jsonMembers`、`jsonMember` | `Text`、`Field`、`Inner`、`Members`、`Member` |
| `skipJSONSpace`、`skipJSONString`、`skipJSONValue`、`trimJSON`、`unquoteJSON` | `SkipSpace`、`SkipString`、`SkipValue`、`Trim`、`Unquote` |
| `gjsonList`、`gjsonMember`、`gjsonStr`、`gjsonString` | `GJSONList`、`GJSONMember`、`GJSONStr`、`GJSONString` |
| `appendJSONKey`、`appendRawJSON` | `AppendKey`、`AppendRaw` |
| `holdBody`、`holdBodyScoped`、`inHeldBody` | `Hold`、`HoldScoped`、`InHeld` |
| `heldLong`、`memberSpan`、`shiftMembers`、`validMemoMin` | `LongFacts`、`Span`、`ShiftSpans`、`MemoMin` |
| `guardHeldBodies`、`heldWrittenAfter`（上游在测试文件里） | `GuardHeld`、`HeldWrittenAfter`（`guard.go`） |
| `heldBodies.facts`（`parse_memo.go` 直接读写） | `fastjson.KeepWithHeld`、`fastjson.HeldValue` |

