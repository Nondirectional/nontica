# 应用不再控制 worktree：任务一律在 cwd 原地执行

父任务：`11-27-v15-agent-productivity`（v1.5）· 原「D worktree 保留策略」被本任务**取代** · 优先级 P1

## Goal

nontica 对 git 做到**零介入**：daemon 不再自动 `git worktree add`，也不再在任务结束时删 worktree / 删分支。任务在请求里的 `cwd` 原地启动 pi；要不要开 worktree / 分支，由用户（提交任务时把 `cwd` 指向已建好的目录）和 agent（在 prompt 里让它自己 `git worktree add` / `git checkout -b`）决定。`execenv` 包随之删除。

## 决策演变（2026-11-27）

1. 原 PRD（本目录旧版 `worktree-retention`）：保留分支 `nontica/<task-id>`，worktree 目录按 `worktree_retention` 延时 GC，lease 文件管理。
2. 用户反悔：「worktree 这个东西还是交给用户自己和 Agent 自己控制吧，我们的应用不控制 worktree 的行为」。
3. 给出两个方案：① 一律原地跑（删 worktree 逻辑）；② 只去掉 Cleanup、保留自动建 worktree。
4. 用户选 **方案 1**：「应用只负责在 cwd 里起 pi，git 层面发生了什么全是 agent 和用户的事。」

## Background（现状，HEAD 316ccc4）

- `internal/execenv/prepare.go`：`Prepare(ctx, root, task)` 在 git cwd 下 `git worktree add -b nontica/<task-id> <root>/<task-id>`（已存在则复用；失败降级原地跑）；`Cleanup(env)` 任务结束 `git worktree remove --force` + `branch -D`。非 git cwd 原地跑。
- `internal/daemon/daemon.go:568` `execenv.Prepare(ctx, d.cfg.WorkspacesRoot, task)`；`:580` `defer execenv.Cleanup(env)`；`env.WorkDir` 在 7 处传给 `StartTask` 后的失败报告 / `ExecOptions.Cwd` / `finishTask`。
- `WorkspacesRoot`（`~/.nontica/workspaces`）的**另一个**用途是终态 outbox：`terminal_report_queue.go:82` `<root>/.pending-terminal-reports/v1`。这个保留，配置键名不动。
- `task.work_dir` 列、`TaskResult.WorkDir`、三个终态请求的 `work_dir`、taskResponse `work_dir`、CLI `nontica task get` 的 `workdir:` 行、桌面端详情页 `work_dir` 行——全部保留，语义从「worktree 目录」变为「实际执行目录」（= `cwd`）。对非 git cwd 它本来就是 `cwd`，无变化。
- 并发：同一仓库同时跑多个任务会互相踩——v1 用 worktree 规避的问题回来了。单用户、单 daemon、`max_concurrent=4`，接受；README 已知限制明示。

## Decisions

| # | 决策 | 理由 |
|---|---|---|
| D1 | 删除 `internal/execenv` 整个包（含测试），不保留「可选 worktree」开关 | 用户要的是「不控制」。留开关就是留控制面、留测试面、留文档面；真要隔离的人在 cwd 或 prompt 层解决，比我们猜更准。 |
| D2 | `daemon.handleTask` 直接用 `strings.TrimSpace(task.Cwd)` 作为执行目录；空 cwd → 以 `agent_error` 失败（沿用原 `Prepare` 的 "task has no cwd" 文案路径） | 原 `Prepare` 的两个校验（cwd 非空、workspaces root 非空）只剩第一个还有意义。 |
| D3 | `workspaces_root` 配置键保留，README 说明改为「outbox 根目录」 | 它还在给 outbox 用；改名是破坏性配置变更，不值。 |
| D4 | 不加任何「请先开 worktree」的简报文案 | 用户明确说交给 agent 自己控制；prompt 文案属于 agent instruction 的事，用户自己写。 |
| D5 | `task.work_dir` / `work_dir` 字段全链路保留 | 非 git 场景本来就等于 cwd；删除是跨协议 + DB + CLI + 桌面端的破坏性改动，收益为零。桌面端把标签从 `work_dir` 改成「执行目录」让语义更直白。 |

## Requirements

- R1 删除 `internal/execenv/`（`prepare.go`、`prepare_test.go`）。
- R2 `internal/daemon/daemon.go` `handleTask`：去掉 `execenv.Prepare` / `defer execenv.Cleanup`，改为本地 `workDir := strings.TrimSpace(task.Cwd)`；`workDir == ""` → `taskLog.Error` + `reportTerminal(fail, interruptedFailure(..., "task has no cwd", "agent_error", "", ""))`；所有 `env.WorkDir` → `workDir`。
- R3 README：`:217` 目录说明 `internal/execenv` 行删除；`:115` `workspaces_root` 说明改为「终态 outbox 根目录」；`:236` 已知限制改为「任务在 `cwd` 原地执行，应用不建 / 不删 worktree 与分支；同一仓库并发任务会互相干扰，需要隔离请把 `cwd` 指向已建好的 worktree 或在指令里让 agent 自己开」。
- R4 spec：`directory-structure.md:25` 与 `quality-guidelines.md:34` 的 `execenv/` 行删除；`quality-guidelines.md:96` 「writes the files **after** `execenv.Prepare` succeeds」改为「after the cwd is resolved」；新增一条 §Execution directory：应用不介入 git、原因、并发代价。
- R5 桌面端 `TaskDetail.tsx:173` MetaRow 标签 `work_dir` → `执行目录`（与同页「cwd」行并列，值现在恒等于 cwd；保留是因为 CLI / API 消费者已有）。——**可选**，若评审觉得两行重复反而困惑，改为删掉该行。
- R6 `internal/daemon/config.go` 不改代码；只改 `Config.WorkspacesRoot` 字段注释（如无注释则加一行「outbox root; no longer hosts worktrees」）。

## Acceptance Criteria

- [x] AC1 `grep -rn execenv --include=*.go .` 为空；`internal/execenv/` 不存在；`go build ./... && go vet ./...` 通过。
- [x] AC2 `go test ./...` 全绿（`internal/execenv` 的 3 个测试随包消失；`internal/daemon` 其他测试不受影响）。
- [x] AC3 行为（2026-11-27 真机：真实 server + daemon + 假 pi，cwd 为 git 仓库 → pi 以 `cwd=/private/tmp/nwt/repo` 启动，`AGENT_WROTE_THIS.txt` 直接出现在主 checkout 工作区；运行中与结束后 `git worktree list` 只有主 checkout、`git branch --list 'nontica/*'` 为 0；任务 completed，`work_dir` = cwd；`~/.nontica/workspaces` 下只剩 `.pending-terminal-reports/`）：对一个 git 仓库 `cwd` 提交任务（假 pi 或真 pi）→ 任务运行期间 `git -C <repo> worktree list` 只有主 checkout；`git branch --list 'nontica/*'` 为空；agent 对 `<repo>` 的改动直接出现在主 checkout 的工作区。任务结束后分支 / 目录无任何变化。
- [x] AC4 空 cwd：`ClaimedTask{Cwd: "  "}` → daemon 报 fail，`failure_reason=agent_error`，error 含 "task has no cwd"。
- [x] AC5 README / spec 三处（`:115`、`:217`、`:236`；spec 两处目录行 + 一处 Prepare 引用 + 新增 §Execution directory）更新；`grep -n 'worktree' README.md` 只剩已知限制里那一条说明性文字。
- [x] AC6 门禁：gofmt、go vet、`golangci-lint run ./...` 0 issues、`GOOS=linux go build ./...`。

## Out of Scope

- 任何形式的 worktree 保留 / GC / lease。
- `work_dir` 字段删除或改名（API / DB / CLI / 桌面端）。
- `workspaces_root` 改名。
- 简报文案改动。
- 并发同仓库任务的互斥 / 队列化（有需求再开任务）。
