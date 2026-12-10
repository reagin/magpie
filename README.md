# magpie gateway

magpie 的个人定制分支：只作为一个用 Docker Compose 部署的 AI 网关运行，负责把各家供应商（API 密钥、订阅账号、插件供应商）以 OpenAI / Anthropic 兼容接口提供给其他机器上的应用。

- `main`：只与上游 [yetone/magpie](https://github.com/yetone/magpie) 同步，不做任何修改。
- `gateway`：本分支。删去了桌面应用、Agent 接入、资源库同步、记忆、会话历史等网关用不到的功能，并定期采纳上游的新特性。

本项目基于 MIT 许可证（见 [LICENSE](LICENSE)），随二进制分发的第三方声明见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。
