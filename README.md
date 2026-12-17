<div align="center">

# magpie gateway

### 你所有的模型与订阅，一个网关地址

API 密钥、订阅账号统一成 OpenAI、Anthropic、Gemini 兼容接口，<br>
局域网和服务器上的应用、Agent 都从这一个地址使用它们。<br>
用 Docker Compose 部署，在浏览器里管理。

**[部署](docs/deployment.md)** &nbsp;·&nbsp; **[接入与工具调用](docs/gateway-tool-calling.md)** &nbsp;·&nbsp; **[开发与上游同步](docs/development.md)** &nbsp;·&nbsp; **[代码结构](docs/architecture.md)**

</div>

<br>

magpie gateway 是 [yetone/magpie](https://github.com/yetone/magpie) 的个人定制版，只保留网关与它的管理页，以独立项目维护：桌面应用、Agent 配置改写、资源库、记忆、Artifacts 等本机功能都已删去，上游值得要的新特性按本项目的结构重新实现进来。

## 适合谁

- 手里有多个供应商、订阅或账号，想让其他机器上的应用都从一个地址用上它们；
- 要给不同的客户端发各自的密钥，各设限额，并集中查看用量与花费；
- 想把网关放在服务器、NAS 或家里的常开机器上，在浏览器里管理。

只在一台电脑上给本机的 Agent 换模型时，用上游的 magpie 桌面版更合适。

## 快速开始

**1 · 配置。** 复制 `.env.example`，在 `.env` 里填好管理页的账号与密码（密码至少 12 位）：

```bash
cp .env.example .env
```

**2 · 启动。** 在本地构建 `magpie-gateway` 镜像并启动容器：

```bash
docker compose up -d --build
```

**3 · 添加供应商。** 打开 `http://<主机>:3000/admin/`，在「供应商」里粘贴 API 密钥或登录订阅，再在「密钥」里为每个客户端创建一个网关密钥。「网关」页列出接入地址与可用的模型。

**4 · 接入客户端。** 从其他机器访问时必须带上网关密钥：

```bash
export OPENAI_BASE_URL=http://<主机>:3000/v1      OPENAI_API_KEY=<网关密钥>
export ANTHROPIC_BASE_URL=http://<主机>:3000      ANTHROPIC_API_KEY=<网关密钥>
export GOOGLE_GEMINI_BASE_URL=http://<主机>:3000  GEMINI_API_KEY=<网关密钥>
```

模型写成 `供应商/模型`（如 `deepseek/deepseek-v4-pro`），或写成路由组 `group/<名字>`。端口、反向代理、HTTPS 与全部环境变量见[部署](docs/deployment.md)。

## 能做什么

### 一个地址，所有协议

网关在下列协议之间互相转换，流式输出、工具调用、推理内容与思考签名都随之转换：客户端用哪种协议，与供应商用哪种协议无关。

| 协议 | 路径 |
| :-- | :-- |
| OpenAI Chat Completions | `/v1/chat/completions` |
| OpenAI Responses | `/v1/responses`，HTTP 或 WebSocket |
| Anthropic Messages | `/v1/messages` |
| Gemini GenerateContent、Interactions | `/v1beta/models/…`、`/v1beta/interactions` |
| Ollama | `/api/chat`、`/api/generate` |
| OpenAI Realtime | `/v1/realtime`，WebSocket |

另有向量、重排序、图片、语音合成与转写（如 ChatGPT 订阅的 `codex/codex-transcribe`、小米的 `xiaomi/mimo-v2.5-asr`）、视频接口。各协议怎样声明函数、回传工具结果，见[网关对话与工具调用](docs/gateway-tool-calling.md)。

### 供应商与订阅

粘贴 API 密钥，或填任何 OpenAI、Anthropic 兼容的地址。模型列表从供应商读取，名称、上下文长度与推理档位由 [models.dev](https://models.dev) 补全。每个供应商可以单独设置代理、备用模型、价格倍率和 Responses 的传输方式（第三方中转默认用 HTTP，ChatGPT 订阅与 OpenAI 官方端点默认尝试 WebSocket）。

订阅以账号登录，作为供应商提供给所有客户端；同一订阅可以登录多个账号，额度用完时自动换下一个：

> Claude · ChatGPT（Codex）· Cursor · Grok · GitHub Copilot · Gemini CLI（Code Assist）· Antigravity · ZCode（GLM Coding Plan）· WorkBuddy · Command Code · Qoder · Devin · Zed · Factory · Xiaomi MiMo · Kiro

订阅的登录信息只保存在 magpie 自己的数据目录里，每个账号一个文件夹。需要的 Claude Code、Cursor CLI 由 magpie 下载到自己的目录并自动更新。

### 路由组与回退

路由组把几个模型当作一个，客户端选 `group/<名字>` 即可。请求怎样在成员与账号间分配由策略决定：

| 策略 | 做法 |
| :-- | :-- |
| 额度优先 | 先用额度最早重置的订阅，重置时浪费最少 |
| 按顺序、用完再换 | 先用第一个，无法响应或额度用完再换下一个 |
| 到期前用完 | 优先用「剩余额度 ÷ 距作废小时数」最高的账号 |
| 轮流、用量少的优先、按权重 | 在账号或密钥之间分摊 |
| 免费优先、最便宜优先、速度优先 | 按费用或最近的首字时间挑选 |

额度用完、限流或出错时，在回复开始之前换下一个候选，客户端看不到这次错误。会话在提示缓存值得保留时留在同一账号上。路由组可以嵌套，也可以让一个小模型读每一轮的意图，把不同的请求分给不同的模型。「路由」页实时显示每一次选择及其原因。

### 网关密钥与限额

每个客户端一个命名密钥，各自设置：

- 按日、周、月或随账号窗口的令牌上限与费用上限，以及到期时间；
- 同时请求数：超出时排队，或启用「不排队」立即返回 `429`。

供应商一侧也能限制每个密钥或账号的同时请求数、每分钟请求数和同时会话数。

### 隐私脱敏

开启后，提示词里的密钥、令牌、邮箱、证件号等在离开网关之前替换成占位符，回复（包括流式文本与工具调用参数）里的占位符再换回原值，供应商看不到真实的值。同一个值每次得到同一个占位符，提示缓存与思考签名不受影响。值只保存在内存里；「脱敏」页列出每一次替换。默认关闭，在设置的「隐私」中开启。

### 内置工具与 MCP

- **网页搜索**：不能搜索的模型由网关代搜，使用能搜索的供应商或配置的搜索 API，按顺序尝试；
- **识图、生图、视频、语音**：用你选定的模型，作为 MCP 工具提供给任何客户端。每个工具默认关闭，在「MCP」页的内置工具里选「自动」或一个模型即开启；关闭只是不提供 MCP 工具，网关自己的识图、代搜和不指定模型的媒体请求照常使用所选的模型。Agent 调用时可以另行指定：识图与视频分析的模型和推理强度，生图的尺寸、分辨率、格式、蒙版、种子与反向提示词，视频生成的首尾帧、种子与反向提示词；
- **MCP router**：把你添加的 MCP 服务器合成一个地址，支持按需加载与代码模式，「MCP」页记录每次调用。

### 用量与花费

| | |
| :-- | :-- |
| **令牌与费用** | 输入、输出、缓存读写与推理令牌，按官方价格或你设定的价格、倍率计费；图片、语音、视频按张数、时长或字符计价 |
| **额度** | 每个密钥、订阅与账号的余额、额度窗口与走势；同一供应商的账号合在一张卡里，卡片可拖动排序、隐藏或合并，也可以切成表格对比 |
| **请求** | 每次请求的路由、重试与耗时；请求内容默认隐藏，可在设置的「用量」中打开 |
| **上下文** | 每次请求的上下文占用与缓存命中 |
| **导出** | 通过 OTLP 把指标与链路发往你自己的可观测性服务 |

## 分支与上游

远程仓库只有 `gateway` 一个分支。本地的 `main` 跟踪上游 [yetone/magpie](https://github.com/yetone/magpie)，只在需要时快进同步；上游的新特性经过评估后按本项目的结构重新实现，不直接合并或摘取上游的提交。具体步骤见[开发与上游同步](docs/development.md#与上游同步)。

## 许可

[MIT](LICENSE)。随二进制分发的第三方声明见 [THIRD_PARTY_NOTICES](internal/platform/notices/THIRD_PARTY_NOTICES)，也可以运行 `magpie licenses` 查看。
