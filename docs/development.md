# 开发与上游同步

本文说明本地开发的方式，以及怎样跟进上游 [yetone/magpie](https://github.com/yetone/magpie)。代码怎样分包见[代码结构](architecture.md)，管理页的界面规则见 [DESIGN.md](../DESIGN.md)。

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
- 订阅登录只在 Linux 容器里验证，见[部署](deployment.md)。

`.claude/launch.json` 是 Claude 桌面应用启动这两个开发服务器的配置。每台机器自己的值写在不提交的 `.claude/.env.local` 里，它由 `sh` 读入，含空格的值要加引号：

```bash
DEV_HOME=/path/to/magpie-dev-home
MAGPIE_ADMIN_USER=admin
MAGPIE_ADMIN_PASSWORD='至少 12 位的密码'
```

## 与上游同步

本项目按独立的项目维护，上游只是新特性的来源：上游的提交只作为 `gateway` 的基点，其中的改动不直接合并或摘取，也不保持与上游在文件、目录或名字上的对应。

| 分支 | 位置 | 用途 |
| --- | --- | --- |
| `gateway` | 本地与远程 `origin` | 本项目唯一的分支，所有开发都在这里 |
| `main` | 只在本地，跟踪 `upstream/main` | 上游的镜像，只做快进，不做任何修改，也不推送 |

远程 `upstream` 指向 yetone/magpie，只用于拉取，推送地址已设为 `no-push`。

需要跟进上游时：

1. 拉取上游并快进本地的 `main`：

   ```bash
   git fetch upstream
   git switch main
   git merge --ff-only upstream/main
   git switch gateway
   ```

2. 查看 `gateway` 的基点之后上游新增的改动：

   ```bash
   git log --oneline "$(git merge-base gateway main)..main"
   ```

3. 逐项评估这些改动是否适合网关：桌面应用、Agent 接入等已删除的功能不再跟进；改为插件提供的订阅仍保留为内置订阅。决定采纳哪些之后再动手。
4. 读懂采纳的改动，在 `gateway` 上按本项目的结构（见[代码结构](architecture.md)）重新实现。一次同步采纳的特性合成一个提交，正文逐条列出采纳了哪些特性。
5. 把 `gateway` 变基到新的 `main` 上，再推送。变基后 `gateway` 的基点就是这次评估过的上游版本，下一次同步从这里开始看：

   ```bash
   git rebase main
   git push --force-with-lease origin gateway
   ```
