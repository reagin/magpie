# 与上游同步

本仓库有两条长期分支：

- `main`：上游 [yetone/magpie](https://github.com/yetone/magpie) 的镜像，只做快进，不提交任何改动。
- `gateway`：网关定制分支。它删除了桌面端功能并重新组织了目录，所以不会与 `main` 合并或变基，而是把上游的提交逐个移植过来。

## 更新 main

```bash
git fetch upstream
git switch main
git merge --ff-only upstream/main
git switch gateway
```

`upstream` 远程只用于拉取，推送地址已设为 `no-push`。

## 把上游提交移植到 gateway

```bash
scripts/port-upstream.py --check
scripts/port-upstream.py
```

不带范围时，脚本从本分支最近一次移植的上游提交（提交说明里的 `Upstream:` 尾注；还没有时取本分支离开 `main` 的位置）开始，处理 `main` 上之后的每个提交：

1. 把补丁里的路径改到本分支存放同一个包的位置（脚本里的 `MOVES`，例如 `internal/redact` → `internal/privacy/redact`），并改写 import 路径。
2. 去掉本分支已删除路径上的部分（`GONE`，以及本分支没有的文件）；整个提交都落在这些路径上时跳过。
3. 用 `git am -3` 应用，并在提交说明末尾加上 `Upstream: <上游提交>`。

`--check` 只列出每个提交会改动哪些文件，不做修改。遇到冲突时脚本会停下：解决冲突后执行 `git am --continue`，再重新运行脚本，它会从下一个提交继续。

移植完成后跑一遍构建和测试：

```bash
go build ./...
go vet ./...
go test ./...
```

## 需要人工判断的情况

- 上游给已删除的功能（桌面界面、Agent 接入、资源库、记忆、Artifacts 等）加的改动会被跳过；如果某个改动同时涉及保留的代码，被跳过的部分要看一下是否需要在网关里补上。
- 上游的 `fx`、`claudelock`、`iconproxy`、`sigv4`、`gitaddr`、`jsmod` 在本分支已并入使用它们的包（`provider`、`plugin`、`plugin/middleware`）：改动会映射到并入后的文件，冲突时把 `fx.Rate` 这类限定符改成包内调用即可。
- 上游新增的包不在 `MOVES` 里，会原样放在 `internal/` 下：决定它属于哪个分组后，用 `git mv` 移过去，并把映射加进 `MOVES`。
- 上游对 MCP router 的修改写在 `internal/library/mcp_*.go` 里，本分支的对应代码在 `internal/mcp/`；对桌面窗口接口（`internal/gui/providers.go` 等）的修改，本分支的对应代码在管理页的数据接口 `internal/admin/api/`。两者文件或结构不同，脚本会用 `hand` 开头的一行指出这类提交，需要手工对照移植。
- 上游桌面界面（`internal/gui/assets/`）的改动不会移植：管理页是 `web/` 下重写的前端，需要的功能按 `DESIGN.md` 另行实现。
