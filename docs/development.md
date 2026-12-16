# 开发与上游同步

本文说明本地开发与测试的方式，以及怎样跟进上游 [yetone/magpie](https://github.com/yetone/magpie)。代码怎样分包见[代码结构](architecture.md)，管理页的界面规则见 [DESIGN.md](../DESIGN.md)。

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

## 测试

| 什么时候 | 命令 |
| --- | --- |
| 改了一个包，只测这个包 | `go test ./internal/gateway/wire/` |
| 提交前，跑全量测试 | `go run ./tools/testshard ./...` |
| 重跑一个失败的测试 | `go test -count=1 -run '^TestName$' ./internal/gateway/` |
| 提交前，做静态检查 | `go vet ./...` |

全量测试用 `tools/testshard`，不用 `go test ./...`。`internal/gateway` 的测试会改 `HOME`、替换包级变量，不能在同一个进程里并行，`go test` 只能逐个运行它们，光这一个包就要二十分钟以上；`testshard` 把测试分给多个进程同时运行，在 10 核的机器上全量测试约 4 分钟。它只运行测试，不做 `go test` 附带的 vet 检查，所以提交前还要单独运行 `go vet ./...`。

`testshard` 的参数是要测试的包，默认 `./...`。选项：

| 选项 | 作用 | 默认 |
| --- | --- | --- |
| `-n` | 同时运行的进程数。测试大多在等待，进程再多也不会更快 | CPU 核数 |
| `-run` | 只运行名字匹配这个正则表达式的顶层测试，不能挑选子测试 | 全部 |
| `-tags` | 构建标签，同 `go test -tags` | 无 |
| `-timeout` | 一批测试最长运行多久，超时的一批按失败处理 | `10m` |

每个包测完输出一行 `ok`。有测试失败时，先打印失败的测试从 `=== RUN` 到 `--- FAIL` 之间的输出，再打印这个包的 `FAIL` 行；进程中途退出（panic、超时）时，打印进程输出的最后 80 行和没有运行到的测试数。有任何失败时退出码为 1。

它的工作方式：

- 给每个包编译一个测试程序，按每个测试上次的耗时把顶层测试分成几批，所有包的批次放进同一个队列，耗时长的先运行。上次测试耗时最长的包最先编译，编好一个包就开始运行它的测试，不必等其余的包编译完。
- 每个测试的耗时记在用户缓存目录下的 `magpie/testshard.json`（macOS 上是 `~/Library/Caches`，Linux 上是 `~/.cache`）。这些耗时只用来分批：删掉后，下一次运行分得不均匀、会慢一些，测试结果不受影响。

一个测试在全量测试里失败、单独重跑却通过，通常是它依赖的时序在多个进程同时运行时被打乱了。按普通的失败处理：查清它在等什么，不要靠重跑让它通过。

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
