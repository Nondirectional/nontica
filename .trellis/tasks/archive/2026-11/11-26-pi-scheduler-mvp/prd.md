# 借鉴 multica 跑通调度 pi agent

## Goal

参照 multica 的 daemon/provider 机制，为 nontica 实现一个最小可运行的调度器：把任务（prompt + cwd + 可选 model/thinking）派发给本机 pi CLI，流式收集事件、支持取消与插话、正确清理进程组，并落最终结果。这是 nontica 的第一个纵向切片，验证「调度 pi agent」这条核心链路可行。

## Background

### nontica 现状

- 空项目：仅 Trellis 脚手架（`.trellis/`）、pi 扩展（`.pi/`），**无业务代码、无 git、未选技术栈**。
- 已有 5 份 multica 调研报告：`.trellis/workspace/non/research/multica/{OVERVIEW,backend,daemon-runtime,frontend,product-concepts}.md`。
- 本机环境：Node 22.23.2、pnpm 12.5.1；**无 Go、无 bun**；pi 1.6.0 已全局安装（`@earendil-works/pi-coding-agent`）。

### multica 如何调度 pi（已读源码确认）

- 入口：`multica/server/pkg/agent/pi.go` `piBackend.Execute(ctx, prompt, opts) → *Session{Messages <-chan Message; Result <-chan Result}`。
- 启动参数：`pi -p --mode json --session <path> [--model X] [--thinking L] --skill <path>...`；需要插话时改 `--mode rpc`（`buildPiArgsFor`）。
- prompt 走 **stdin**，不放 argv（避免 Windows shim / shell 重新切词）；print 模式写完即 close stdin，RPC 模式保持 stdin 打开。
- 事件解析：`agent_start / turn_start / message_update(text_delta|thinking_delta) / tool_execution_start|end / turn_end(usage, stopReason) / agent_end / agent_settled / error / auto_retry_end`。
- 关键坑：进程组 `Setpgid` + SIGTERM→宽限→SIGKILL 整组；stdin 写入与 stdout 读取必须并发（大 prompt 填满管道会死锁）；turn 级 error 有 10 分钟宽限（pi 自动重试前 stopReason 相同，不能立刻判终态）；pi 可能 exit 0 但 turn error → 必须 failed；session 文件 flock 防并发写；stderr 捕获 resume 拒绝。
- daemon 调度骨架：`internal/daemon/daemon.go` `pollLoop → runBatchPoller`：先占槽位（slot-before-claim）→ 批量 claim → 每个 task 一个 goroutine `handleTask` → 取消靠 5s 轮询 → 终态回调先落盘再重放。
- 任务状态机：`queued → dispatched → running → completed | failed | cancelled`，状态与失败原因词表分离。

### pi 1.6.0 官方 RPC 协议（本机 `docs/rpc.md`、`docs/rpc-commands.md`、`docs/json.md`）

- 启动：`pi --mode rpc [--no-session | --session <path>] [--model provider/id[:thinking]] [--thinking L] [--skill <path>]`。
- JSONL over stdin/stdout，按 `\n` 分帧（**不能用 readline**，它会把 U+2028/2029 当分隔符）；stdout 必须持续读，否则 backpressure 卡住 pi。
- `{"id":"req-1","type":"prompt","message":"..."}` → `{"id":"req-1","type":"response","command":"prompt","success":true,"data":{"disposition":"started|queued|handled"}}`。
- `prompt` 成功 ≠ 完成；必须等 **`agent_settled`**（`agent_end` 之后还可能有 auto retry / compaction recovery / steer / follow-up）。
- 插话：`{"type":"steer","message":"..."}`（当前 turn 工具执行完、下次 LLM 调用前送达）；`{"type":"follow_up",...}`（agent 完全停下后）。
- 取消：`{"type":"abort"}`；`{"type":"clear_queue"}`。
- 状态：`get_state`（isStreaming / sessionFile / pendingMessageCount）、`get_session_stats`（tokens / cost / contextUsage）。
- 关 stdin = 优雅退出；SIGTERM 也触发优雅退出，第二次信号立即退出。stdout 只放协议，诊断走 stderr。
- 官方提供 TS `RpcClient`（`@earendil-works/pi-coding-agent` 导出），示例 `examples/rpc-client.ts`。

## Decisions

- **D1 实现语言/技术栈：与 multica 一致，Go**（用户决定）。理由：方便直接移植/复用 `pkg/agent` 的 pi backend 与 daemon 调度代码。本机需安装 Go（multica `go.mod` 要求 `go 1.26.9`）。
- **许可证约束（事实）**：multica 为 Apache 2.0 + 附加条款（Multica License）。组织内部使用不要求商业许可；不使用其 UI 时只受条款 (c) 约束：**保留源码中的版权/归属声明和 NOTICE，并在用户文档中说明基于 multica 并附链接**。nontica 当前为个人内部项目，可直接移植代码；若对外托管/商业化需另行评估。
- **复用方式**：以移植（vendor 必要文件并保留头注释）为主，不整模块 import（multica `internal/` 无法被外部导入，`pkg/agent` 依赖面较大）。
- **D2 首期形态：server + daemon 分离，带 Postgres（用户决定，选项 B）**。照 multica 骨架：`cmd/server`（HTTP claim/start/complete/fail + 心跳 + WS 唤醒）+ `cmd/nontica daemon` + sqlc/Postgres。不做 UI。
- **D3 任务载体：裸 `task` 表（用户决定，选项 A）**。`POST /api/tasks {prompt, cwd, model?, thinking?, agent_id}` 直接入队；表设计带 `source` 字段，之后加 issue 不改状态机。issue/project/workspace 后补。
- **D4 认证（用户接受默认建议）：单 workspace + 固定 daemon token**。配置文件中的静态 token 做 daemon 认证；人类 API 首期免认证或同一 token。JWT/PAT/多租户后补。

### multica server 侧契约（已读源码确认，供 design.md 对齐）

- 路由 `cmd/server/router.go:1766` `/api/daemon`：`POST /register` `/deregister` `/heartbeat`、`GET /ws`、`POST /tasks/claim`（机器级批量）、`GET /tasks/{id}/status`、`POST /tasks/{id}/start|progress|complete|fail|messages|cancel-ack`。
- `ClaimAgentTask`（`pkg/db/queries/agent.sql:822`）：`UPDATE … SET status='dispatched', dispatched_at=now(), prepare_lease_expires_at=…  WHERE id = (SELECT … FOR UPDATE SKIP LOCKED) RETURNING *`；条件：runtime `status='online'` 且 `last_seen_at` 未过期、agent 当前绑定 runtime 一致、同 (issue, agent) 无 dispatched/running 任务；排序 `priority DESC, created_at ASC`。
- 容量：`LockRuntimeClaimCapacity` 用 `pg_advisory_xact_lock(hashtextextended(runtime_id||':runtime_claim_capacity'))`，与 cap 更新串行；`CountActiveTasksByRuntime` 统计 dispatched/running。
- 锁顺序：agent 行 → runtime advisory lock；runtime 行用 `FOR NO KEY UPDATE`。
- 代际：`dispatched_at` 作为 CAS，`RequeueAgentTaskAfterClaimFailure` / `ReclaimStaleDispatchedTask*` 都带 `dispatched_at = @dispatched_at` 防旧 handler 覆盖新 claim。
- 任务表最小字段（001 迁移）：`id, agent_id, status(queued|dispatched|running|completed|failed|cancelled), priority, dispatched_at, started_at, completed_at, result JSONB, error, created_at`；后续加 `attempt/max_attempts/parent_task_id/failure_reason/runtime_id/prepare_lease_expires_at`。
- daemon 上报体 `TaskResult{status, comment, session_id, work_dir, usage[]}`；claim 响应 `AgentTaskResponse{id, agent_id, runtime_id, issue_id, workspace_id, status, priority, dispatched_at, …}`。

## Requirements

### R1 数据模型（Postgres，sqlc）

- `agent`：可复用配置 = `name, provider(固定 'pi'), model, thinking_level, max_concurrent_tasks, runtime_id, created_at`。
- `agent_runtime`：一台机器 × 一个 provider = 一行；`daemon_id, provider, status(online|offline), last_seen_at, max_concurrent_tasks, created_at`。
- `task`：`id, agent_id, runtime_id, source('api'|'cli'), status, priority, prompt, cwd, model, thinking_level, session_id, attempt, max_attempts, parent_task_id, failure_reason, dispatched_at, started_at, completed_at, result JSONB, error, created_at`；`status ∈ queued|dispatched|running|completed|failed|cancelled`。
- `task_message`：流式事件落库；`task_id, seq, kind(text|thinking|tool_use|tool_result|status|error), tool_name, call_id, content, truncated, created_at`。
- 迁移用编号 SQL 文件（`migrations/NNN_*.up.sql`），不照搬 multica 的 779 个。

### R2 server（`cmd/server`，chi）

- 人类 API：`POST /api/tasks`（入队 queued）、`GET /api/tasks`、`GET /api/tasks/{id}`、`GET /api/tasks/{id}/messages`、`POST /api/tasks/{id}/cancel`、`POST /api/tasks/{id}/steer`（插话）、`POST /api/agents`、`GET /api/agents`、`GET /api/runtimes`。
- daemon API（`/api/daemon/*`，Bearer daemon token）：`POST /register`、`POST /heartbeat`、`POST /tasks/claim`（批量）、`GET /tasks/{id}/status`、`POST /tasks/{id}/start`、`POST /tasks/{id}/messages`、`POST /tasks/{id}/complete`、`POST /tasks/{id}/fail`、`POST /tasks/{id}/cancel-ack`。
- `GET /api/daemon/ws`：daemon 长连接；服务端只在有新任务/取消/插话时发 **content-free 唤醒**（`daemon:task_available{runtime_id}`、`daemon:task_supplement_available{task_id}`、`daemon:task_cancelled{task_id}`），任务体仍走 HTTP claim。
- claim 事务：`FOR UPDATE SKIP LOCKED` + runtime 在线 + 容量 advisory lock；`dispatched_at` 作为代际 CAS。
- 取消语义：`queued` 直接置 `cancelled`；`dispatched/running` 只写 `cancel_requested_at`（status 不变）并 WS 唤醒 `daemon:task_cancelled`；daemon 中断 pi 后 `cancel-ack` 才置 `cancelled`。不推送任务体，daemon 通过 WS 唤醒 + 5s 轮询兜底感知。
- claim 首期只走 HTTP（不走 WS RPC，避开 `errWSRPCUncertain` 双 claim 陷阱）；WS 只做唤醒与心跳。
- 终态落库 + `result/error/usage`；失败按 `failure_reason` 白名单自动重试（首期：`runtime_offline`、`timeout`、`provider_network`，默认 `max_attempts=2`）。
- runtime 离线判定：`last_seen_at` 超过 150s（照 multica `RuntimeClaimFreshnessSeconds`）→ `offline`；`offline` 且超过重连宽限（首期 150s）的 dispatched/running 任务置 `failed(runtime_offline)` 并按重试策略重排。

### R3 daemon（`cmd/nontica daemon`，单二进制 CLI）

- 启动：读配置（server URL、daemon token、`max_concurrent`、workspaces root）→ 机器级 `daemon_id`（`~/.nontica/daemon.id`）→ `POST /register` → WS 连接 + 心跳（15s）+ 批量 claim 轮询（有 WS 时 ~30s 兜底，无 WS 时 5s）。
- 槽位先占后领（slot-before-claim）；每个 task 一个 goroutine。
- 执行环境：每个 task 独立 workdir `~/.nontica/workspaces/<task_id>/`（若 `cwd` 指向 git 仓库则用 `git worktree`，否则直接用 `cwd`）。
- pi 进程：`pi --mode rpc --session <path> [--model] [--thinking]`，prompt 走 stdin 的 `prompt` 命令；事件流解析为 `Message{Type, Content, Tool, CallID, Input, Output}` 批量上报（seq 单调，`truncated` 三态）；等 `agent_settled` 才算结束。
- 插话：`POST /api/tasks/{id}/steer` → server 存 `task_supplement` 表 → WS 唤醒 → daemon `GET supplements/claim` → pi `steer` 命令；`agent_settled` 后才到的插话拒绝。
- 取消：收到取消 → pi `abort` + 关 stdin → 进程组 SIGTERM → 2s 宽限 → SIGKILL → `cancel-ack`。
- 终态上报：先写 `~/.nontica/pending-reports/` 持久队列，再重试至 2xx；daemon 重启重放。
- turn 级 provider error 宽限 10 分钟（pi 自动重试期间 stopReason 相同）；exit 0 但 turn error → `failed`。
- daemon 自身 SIGTERM：停止 claim → 等待在跑任务（上限 30s）→ 终态上报 → 退出。

### R4 CLI（`cmd/nontica`）

- `nontica daemon start [--foreground]`、`nontica task create "prompt" [--cwd] [--model] [--thinking] [--agent]`、`nontica task list|get|cancel|steer|logs`、`nontica agent create|list`、`nontica runtime list`。走与人类 API 相同的 HTTP 接口。

### R5 工程约束

- Go module、`golangci-lint`、`go test ./...`；sqlc 生成代码入库。
- Postgres 用 docker compose 起本地实例；迁移工具用 `golang-migrate` 或自写编号 SQL 执行器。
- 移植 multica 代码时保留原版权头与出处注释；README 注明基于 multica 并附链接（许可证要求）。

## Acceptance Criteria

- [x] AC1 `docker compose up` 起 Postgres；`make migrate` 建表成功；`go build ./...` 与 `go test ./...` 通过。
- [x] AC2 `nontica agent create` + `nontica daemon start` 后，`GET /api/runtimes` 显示 runtime `online`，持续心跳 ≥ 2 分钟不掉线。
- [x] AC3 `nontica task create "在当前目录创建 hello.txt" --cwd <dir>` → task `queued` → ≤5s 内 `dispatched` → `running` → `completed`；`hello.txt` 存在；`GET /api/tasks/{id}` 返回 `result` 与 usage。
- [x] AC4 `GET /api/tasks/{id}/messages` 返回有序的 text / tool_use / tool_result 事件，seq 单调无重复。
- [x] AC5 pi 执行期间 `POST /api/tasks/{id}/cancel` → ≤5s 内 pi 进程及其子进程全部退出（`pgrep -f "pi --mode rpc"` 为空）→ task `cancelled` → 收到 `cancel-ack`。
- [x] AC6 pi 执行期间 `POST /api/tasks/{id}/steer {"message":"改为创建 world.txt"}` → pi 在下一轮收到并执行（messages 可见 user 消息）。
- [x] AC7 杀掉 daemon（SIGKILL）→ ≤5 分钟内 runtime 变 `offline`，在跑任务置 `failed(runtime_offline)` 并重排；重启 daemon 后重试任务被领取执行。（阈值 150s + sweeper 30s + 重连宽限 150s）
- [x] AC8 `max_concurrent_tasks=1` 时连续创建 3 个任务，执行严格串行；=3 时并行。
- [x] AC9 daemon 收到 SIGTERM 时，在跑任务在 30s 内完成终态上报并退出，server 侧状态正确。
- [x] AC10 WS 断开（拔网线/杀 server）期间 claim 轮询兜底仍能领到新任务；重连后唤醒恢复。
- [x] AC11 README 含「基于 multica」声明与链接；移植文件保留原版权头。

## Out of Scope

- issue / project / workspace / 看板 / 评论 / inbox。
- JWT / PAT / 多租户 / 角色权限。
- 除 pi 以外的 provider（Claude Code / Codex 等）。
- Web UI、桌面端。
- skills 下发、远程 MCP broker、worktree GC、repo 裸克隆缓存。
- autopilot / squad / chat / 唤醒（wakeup）。

## Open Questions

- 无。技术细节（WS 帧格式、claim 事务、终态 CAS）由 design.md 基于源码调研确定。
