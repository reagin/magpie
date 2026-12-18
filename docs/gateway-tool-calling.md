# 网关对话与工具调用

客户端可以把自己的函数声明交给模型。模型返回函数名和参数后，客户端执行函数，再用同一接口回传结果。[1][7][9]

每轮应回传该轮全部并行调用的结果，包括失败结果。协议提供调用标识时，用它关联调用和结果，避免同名调用取错结果。[6][7][11]

## 接入地址

下表用 `https://gateway.example` 表示网关公开地址。模型填网关返回的完整 ID，例如 `provider/model`。Realtime 需要指定支持实时会话的具体模型。其它接口的可用模型取决于网关的供应商配置、路由和密钥权限。

| API | HTTP 或 WebSocket 路径 | 网关密钥 | 流式格式 |
| --- | --- | --- | --- |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `Authorization: Bearer …` | `stream: true`，SSE |
| OpenAI Responses | `POST /v1/responses`，或升级 `GET /v1/responses` | `Authorization: Bearer …` | HTTP 使用 `stream: true` 与 SSE，WebSocket 使用 Responses 事件 |
| Anthropic Messages | `POST /v1/messages` | `x-api-key`，按 SDK 约定发送 `anthropic-version` | `stream: true`，SSE |
| Gemini GenerateContent | `POST /v1beta/models/{model}:generateContent` | `x-goog-api-key` | 调用 `:streamGenerateContent?alt=sse` |
| Gemini Interactions | `POST /v1beta/interactions` | `x-goog-api-key` | `stream: true`，SSE |
| Ollama Chat | `POST /api/chat` | `Authorization: Bearer …` | 默认 NDJSON，可用 `stream: false` 返回单个 JSON 对象 |
| OpenAI Realtime | `GET /v1/realtime?model={model}`，升级为 WebSocket | `Authorization: Bearer …` | WebSocket JSON 事件 |

OpenAI SDK 的基础地址填 `https://gateway.example/v1`。Anthropic、Google Gemini 和 Ollama SDK 填 `https://gateway.example`，由 SDK 拼接 API 路径。所有示例使用网关密钥。供应商凭据由网关管理。

## 声明和回传函数

以下片段使用 `get_temperature` 和 `call_1` 举例。运行时使用模型返回的实际调用标识。每次提交完整历史时，应保留原始助手调用、用户消息、工具定义和协议要求复用的推理数据。

| API | 工具声明 | 模型发起调用 | 客户端回传结果 |
| --- | --- | --- | --- |
| Chat Completions | `tools[].function` 下放 `name`、`description`、`parameters` | `choices[].message.tool_calls[]`，`function.arguments` 为 JSON 字符串 | 把原始 `assistant` 消息和 `{"role":"tool","tool_call_id":"call_1","content":"22 °C"}` 加入 `messages`。[6] |
| Responses | 在 `tools[]` 内直接放 `type: "function"`、`name`、`description`、`parameters` | `output[]` 的 `function_call`，取 `call_id` | 发 `{"type":"function_call_output","call_id":"call_1","output":"22 °C"}`。手动回放时保留上一轮的 `output` 项，再追加工具输出。[1] |
| Messages | `tools[]` 下放 `name`、`description`、`input_schema` | `stop_reason: "tool_use"`，`content[]` 含 `tool_use`，取其 `id` | 重放助手的 `content`，紧接一条 `user` 消息，`content` 以该轮的 `tool_result` 块开头。结果块示例为 `{"type":"tool_result","tool_use_id":"call_1","content":"22 °C"}`。失败时设置 `is_error: true`。[7] |
| GenerateContent | `tools[].functionDeclarations[]` | `candidates[].content.parts[]` 中的 `functionCall`，`args` 为对象 | 保留原样的 `model` 内容，然后在后续 `contents` 中发送 `{"functionResponse":{"name":"get_temperature","id":"call_1","response":{"output":"22 °C"}}}`。若调用给出了 `id`，响应须带同一个值。[9] |
| Interactions | `tools[]` 中使用 `type: "function"` 与 `name`、`description`、`parameters` | `steps[]` 中的 `function_call`，取其 `id` | 在下一次请求的 `input` 中重放历史步骤，再追加 `{"type":"function_result","name":"get_temperature","call_id":"call_1","result":"22 °C"}`。失败可用 `is_error: true`。[11] |
| Ollama Chat | `tools[].function` 下放 `name`、`description`、`parameters` | `message.tool_calls[]`，`function.arguments` 为对象 | 保留助手消息，再发 `{"role":"tool","tool_name":"get_temperature","content":"22 °C"}`。同一轮有多个同名调用时，按该名字的调用顺序回传结果。要回传早先轮次的结果，可用网关兼容字段 `tool_call_id` 引用原调用的 `id`。[4][14] |

Gemini GenerateContent 的 `thoughtSignature` 位于 `parts`。收到签名时，应把它和对应的原始模型 part 一起回传，避免自己重建该轮对象。Interactions 使用独立的 `thought` 步骤保存无状态历史中的推理信息。网关的 Interactions 入口支持 `POST /v1beta/interactions` 的无状态模型调用，使用 `store: false` 并传完整历史。[9][11][12]

## 流式处理

- **Chat Completions** 按 `delta.tool_calls[].index` 汇总各调用的参数片段。完整参数为 JSON 字符串，在收到该轮结束条件后解析。[6]
- **Responses** 按对应的 `item_id` 或 `output_index` 组装 `response.function_call_arguments.delta`，用完成的函数项上的 `call_id` 回传。[1]
- **Messages** 按内容块 `index` 汇总 `input_json_delta.partial_json`，在相应 `content_block_stop` 后解析该工具的输入。[8]
- **GenerateContent** 按候选及其 `parts` 消费事件，保留模型内容里的调用及签名。[9]
- **Interactions** 默认在 `step.start` 的函数调用中返回完整参数。客户端也可以在 `generation_config` 中设置 `stream_function_call_arguments: true`，按 `index` 拼接 `step.delta` 中的 `arguments_delta`，并在 `step.stop` 后解析。[11]
- **Ollama Chat** 每行解析一个 JSON 对象，从 `message.tool_calls` 收集调用，并持续读取到 `done: true`。[4][14]
- **Realtime** 通过 `session.update` 声明函数。从 `response.done` 的 `response.output[]` 读取已完成的 `function_call`，取其 `name`、JSON 字符串 `arguments` 和 `call_id`。客户端执行结束后，用 `conversation.item.create` 发送带同一 `call_id` 的 `function_call_output`，再发 `response.create` 继续。网关为指定模型建立实时会话，事件能力依赖该上游。[10]

## Responses 的会话续接

- **WebSocket** 每轮发送 `type: "response.create"`。`previous_response_id` 引用同一连接保留的响应。重连后发送完整历史，包含已收到的函数调用和已经取得的工具结果。
- **HTTP** 网关在内存中按调用方密钥短期缓存历史，用于解析 `previous_response_id`。普通客户端使用 `store: false` 时，网关跳过该缓存。原生 Responses 上游也可能解析自己的 ID。需要跨连接或跨路由续接时，可回放完整历史。

## 路由选型

工具由客户端执行时，通用 JSON Schema 函数是跨协议接入的交集。`tool_choice`、并行调用控制和严格 schema 的细节依赖源协议与上游模型。[1][6][9]

Chat Completions 的 `allowed_tools` 在原生 Chat 路由中透传。跨协议转换时，网关按白名单筛选函数声明。若 `mode` 为 `required` 且无匹配声明，网关返回 HTTP 400。

Messages 中的 `is_error` 随原生请求保留。转换为 OpenAI 的函数结果时，网关在结果文本中表达失败，模型仍能收到失败原因。

需要 Responses 自定义工具、服务端内置工具或供应商专属字段时，应选择支持该能力的上游原生接口，并以对应供应商的文档为准。[1][7]

Ollama 函数调用使用 `/api/chat`。图片和音频等专用请求走各自的网关路由。对话 API 的函数声明不会把本地函数注册到 MCP。[4][14]

需直接发现与执行网关现有 MCP 工具时，使用 `Authorization: Bearer …` 连接 `/mcp/magpie/router`、`/mcp/magpie/router/{agent}` 或配置的 `/mcp/{name}`。协商 MCP 后，用 `tools/list` 发现当前网关密钥可用的工具，再用 `tools/call` 执行。工具执行失败时，客户端应检查结果中的 `isError`。[13]

router 与内置工具服务器同时支持两类协议版本，同一地址上按请求区分：

| 协议版本 | 连接方式 |
| --- | --- |
| 2024-11-05、2025-03-26、2025-06-18 | 先发 `initialize`，服务器在响应头返回 `Mcp-Session-Id`；router 的变更通知走 GET 事件流 |
| 2026-07-28 | 不发 `initialize`，每个请求在 `_meta` 中带版本和客户端能力，并带 `MCP-Protocol-Version`、`Mcp-Method`、`Mcp-Name` 请求头；用 `server/discover` 获取服务器信息，用 `subscriptions/listen` 接收 `notifications/tools/list_changed`；关闭响应流即取消调用 |

2026-07-28 的请求头与请求体不一致时返回 400 和 `-32020`，版本不支持时返回 400 和 `-32022`（`data.supported` 列出可用版本），方法不存在时返回 404 和 `-32601`。列表结果带 `ttlMs` 与 `cacheScope: "private"`。Library 中的服务器在调用过程中向用户提问（elicitation）时，对声明了 `elicitation` 能力的客户端，router 返回 `resultType: "input_required"`；客户端带上 `inputResponses` 与 `requestState` 再次调用同一工具后，调用继续。`requestState` 只能使用一次，10 分钟内没有回答时调用结束。

`/mcp/{name}` 按 Library 当前的配置中转：只接受 POST、GET 和 DELETE；服务器关闭时返回 403；Library 中的 URL 改过后，需要在 Library 重新登录，否则返回 404；在 Library 关闭的工具不会出现在 `tools/list` 里，调用时返回 `isError` 结果。每次 `tools/call` 都会写入请求记录。

内置的生图、识图、视频识别、语音转写和朗读工具按任务运行：约 20 秒内完成的调用直接返回结果，否则返回任务 id，任务在后台继续。用同一个网关密钥调用 `job_result`（识图、语音服务器）或 `generation_result`（生图服务器）并传入该 id 取结果；结果仍未就绪时会再次返回 id。调用带 `_meta.progressToken` 且 `Accept` 包含 `text/event-stream` 时，等待期间每 5 秒收到一次 `notifications/progress`。

| 结果字段 | 内容 |
| --- | --- |
| `structuredContent.status` | `done`、`running`（附 `id`）或 `failed`，`outputSchema` 描述了完整结构 |
| `structuredContent.text` | 工具返回的文字：转写、描述或生成说明 |
| `structuredContent.files` | 生成的文件，每项是 `url` 与 `mimeType`，地址一小时内有效 |
| `content` 中的 `resource_link` | 请求头 `MCP-Protocol-Version` 为 `2025-06-18` 或更新时，每个生成的文件另附一项 |

`web_search` 的 `structuredContent` 含 `text` 与 `results`，每个结果有 `title`、`url`，以及搜索给出的 `snippet` 与 `age`。

## Sources

[1] https://developers.openai.com/api/docs/guides/function-calling?api-mode=responses
[4] https://docs.ollama.com/capabilities/tool-calling
[6] https://developers.openai.com/api/docs/guides/function-calling?api-mode=chat
[7] https://platform.claude.com/docs/en/agents-and-tools/tool-use/handle-tool-calls
[8] https://platform.claude.com/docs/en/build-with-claude/streaming
[9] https://aistudio.google.com/api-reference/generate-content
[10] https://developers.openai.com/api/docs/guides/realtime-conversations
[11] https://aistudio.google.com/api-reference/interactions-api
[12] https://aistudio.google.com/docs/thought-signatures
[13] https://modelcontextprotocol.io/specification/2025-06-18/server/tools
[14] https://docs.ollama.com/api/chat
