# magpie gateway

magpie 的个人定制分支：只作为一个用 Docker Compose 部署的 AI 网关运行，负责把各家供应商（API 密钥、订阅账号、插件供应商）以 OpenAI / Anthropic / Gemini 兼容接口提供给其他机器上的应用。

- `main`：只与上游 [yetone/magpie](https://github.com/yetone/magpie) 同步，不做任何修改。
- `gateway`：本分支。删去了桌面应用、Agent 接入、资源库、记忆、Artifacts 等网关用不到的功能，并定期采纳上游的新特性，做法见 [FORK.md](FORK.md)。

## 目录结构

```text
main.go                 程序入口，只调用 internal/server
internal/
  server/               启动与装配：子命令、serve、健康检查、环境变量
  gateway/              网关核心：各协议接口、协议转换、路由与回退、内置工具（搜索、识图、生图）
    gwmw/                 请求与响应的中间件扩展点（脱敏、JS 中间件挂在这里）
    gwbudget/             网关密钥限额的扩展点
    routes/               路由策略的扩展点与内置策略
  provider/             供应商与账号：API 密钥、订阅登录、模型列表、额度
  catalog/              模型目录（models.dev 与内置列表）
  plugin/               OpenCode 插件供应商的宿主（Bun）
    jsmod/                插件 JS 模块的编译
    middleware/           插件声明的 JS 网关中间件
  access/               网关 API 密钥：命名密钥、权限、限额定义
    oidc/                 用 OIDC 令牌换取短期密钥
  usage/                用量记录与统计
    budget/               密钥限额的实现
    usageapi/             用量查询接口的数据
    otlp/                 OpenTelemetry 上报
    sessions/             请求所属会话的识别
  privacy/              脱敏
    masking/              网关的脱敏中间件
    redact/               规则脱敏
    pii/                  本地模型识别个人信息
    maskrec/              脱敏记录
  mcp/                  MCP router：用户添加的 MCP 服务器
    mcpauth/              MCP 服务器的 OAuth 登录
    coderun/              router 代码模式的脚本运行
  bridge/               订阅桥接：网关驱动的本地 CLI（Claude Code、Codex 等）
  network/              网络：代理、出口检测、mTLS、下载保护等
  platform/             基础设施：配置目录、进程、文件读写、测试环境等
  settings/             settings.json：功能设置（脱敏、路由、搜索等）
web/
  public/icons/         供应商图标，供管理页使用
scripts/                与上游同步的脚本
third_party/            go.mod 替换的第三方库
```

## 运行配置

服务的运行配置只来自环境变量（在 `compose.yaml` 里设置）：监听地址只由 `MAGPIE_ADDR` 决定，`settings.json` 里桌面版留下的端口和局域网共享开关不会改变它。启动时会先校验这些变量，配错会直接报错退出。

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `MAGPIE_ADDR` | 网关监听地址 | `0.0.0.0:3425` |
| `MAGPIE_PUBLIC_URL` | 客户端访问网关的公开地址（经反向代理或隧道时设置） | 不设置 |
| `MAGPIE_TRUST_PROXY` | 设为 `1` 时，信任反向代理转发的来源头 | 不信任 |
| `MAGPIE_ALLOW_IPS` | 允许访问的地址，逗号分隔 | 全部允许 |
| `MAGPIE_TLS_CERT`、`MAGPIE_TLS_KEY` | 直接提供 HTTPS 时的证书与私钥，需同时设置 | 不设置 |
| `MAGPIE_DRAIN` | 收到 SIGTERM 后等待进行中请求的时长，秒数或 `90s` 这样的时长 | `7s` |

## 许可

本项目基于 MIT 许可证（见 [LICENSE](LICENSE)），随二进制分发的第三方声明见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。
