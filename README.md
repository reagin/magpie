# magpie gateway

magpie 的个人定制分支：只作为一个用 Docker Compose 部署的 AI 网关运行，负责把各家供应商（API 密钥、订阅账号、插件供应商）以 OpenAI / Anthropic / Gemini 兼容接口提供给其他机器上的应用。

- `main`：只与上游 [yetone/magpie](https://github.com/yetone/magpie) 同步，不做任何修改。
- `gateway`：本分支。删去了桌面应用、Agent 接入、资源库、记忆、Artifacts 等网关用不到的功能，并定期采纳上游的新特性，做法见 [FORK.md](FORK.md)。

## 目录结构

```text
cmd/magpie/             程序入口，只调用 internal/server
internal/
  server/               启动与装配：子命令、serve、健康检查、环境变量
  admin/                管理页：账号密码登录、会话，以及页面本身的静态文件
    api/                  管理页的数据接口（供应商、路由组、网关密钥、用量、脱敏、设置）
  gateway/              网关：各协议接口、协议转换、路由与回退、内置工具（搜索、识图、生图）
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
web/                    管理页前端（Vite + React），构建到 dist/ 后由 embed.go 嵌入二进制
  public/icons/           供应商图标
scripts/                与上游同步的脚本
third_party/            go.mod 替换的第三方库
```

## 部署

```bash
cp .env.example .env
```

在 `.env` 里填好管理页的账号和密码，然后在本地构建名为 `magpie-gateway:local` 的镜像并启动：

```bash
docker compose up -d --build
```

管理页在 `http://<主机>:3425/admin/`。账号登录、供应商和网关密钥等数据都保存在名为 `magpie-config` 的卷里，重新构建镜像不会丢失。

## 运行配置

管理页与网关共用一个端口：`/admin/` 由管理页处理，用账号密码登录，会话只保存在内存里，重启或改密码后需要重新登录；其余路径是网关接口，用网关密钥调用。

服务的运行配置只来自环境变量（写在 `.env` 里，由 `compose.yaml` 传入容器）：监听地址只由 `MAGPIE_ADDR` 决定，`settings.json` 里桌面版留下的端口和局域网共享开关不会改变它。启动时会先校验这些变量，配错会直接报错退出。

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `MAGPIE_ADMIN_USER`、`MAGPIE_ADMIN_PASSWORD` | 管理页（`/admin/`）的登录账号与密码，必须设置；密码至少 12 位，且不能与用户名相同 | 无，未设置时拒绝启动 |
| `MAGPIE_ADDR` | 网关监听地址 | `0.0.0.0:3425` |
| `MAGPIE_PUBLIC_URL` | 客户端访问网关的公开地址（经反向代理或隧道时设置） | 不设置 |
| `MAGPIE_TRUST_PROXY` | 设为 `1` 时，信任反向代理转发的来源头 | 不信任 |
| `MAGPIE_ALLOW_IPS` | 允许访问的地址，逗号分隔 | 全部允许 |
| `MAGPIE_TLS_CERT`、`MAGPIE_TLS_KEY` | 直接提供 HTTPS 时的证书与私钥，需同时设置 | 不设置 |
| `MAGPIE_DRAIN` | 收到 SIGTERM 后等待进行中请求的时长，秒数或 `90s` 这样的时长 | `7s` |

## 许可

本项目基于 MIT 许可证（见 [LICENSE](LICENSE)），随二进制分发的第三方声明见 [internal/platform/notices/THIRD_PARTY_NOTICES](internal/platform/notices/THIRD_PARTY_NOTICES)，可用 `magpie licenses` 查看。
