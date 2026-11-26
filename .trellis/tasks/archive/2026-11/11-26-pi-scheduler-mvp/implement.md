# Implement: pi-scheduler-mvp

> 执行顺序按「可验证的纵向切片」组织，每步结束都要能 `go build && go test` 通过。参照行号见 `design.md` 与 `research/multica-daemon-protocol.md`。

## 0. 环境前置（已完成 / 待做）

- [x] Go 1.26.9 安装到 `/usr/local/go`（`/etc/profile.d/go.sh` 已加 PATH；当前 shell 需 `export PATH=$PATH:/usr/local/go/bin`）。
- [ ] Postgres：`docker compose up -d`（`deploy/docker-compose.yml`，端口 5433 避免与本机已有 pg 冲突）。
- [ ] `sqlc` 与 `golangci-lint`：`go install` 到 `~/go/bin`。

## 1. 仓库骨架（Step 1）

- [ ] `go mod init github.com/non/nontica`（本地 module 名；无远端时用 `nontica.local/nontica` 亦可）
- [ ] 目录：`cmd/server` `cmd/nontica` `internal/{handler,service,daemonws,daemon,agent,execenv,protocol,middleware,config}` `pkg/db/{queries,generated}` `migrations` `deploy` `Makefile` `README.md` `LICENSE`（含 multica 归属）
- [ ] `Makefile`：`build` `test` `lint` `migrate` `sqlc` `dev-up` `dev-down`
- [ ] 验证：`go build ./...`

## 2. 数据层（Step 2）

- [ ] `migrations/001_init.up.sql` / `.down.sql`：照 design §2（agent, agent_runtime, task, task_message, task_supplement）
- [ ] `sqlc.yaml` + `pkg/db/queries/{agent,runtime,task,task_message,task_supplement}.sql`：
  - `UpsertAgentRuntime`（ON CONFLICT (daemon_id, provider)）、`MarkRuntimeOnline`、`MarkRuntimesOffline`、`TouchRuntimeHeartbeat`
  - `CreateTask`、`GetTask`、`ListTasks`、`RequestTaskCancel`、`CancelQueuedTask`
  - `ClaimNextTask`（design §3；含 agent/runtime 容量与在线校验）、`StartTaskForClaim`（dispatched_at CAS）、`CompleteTask`（status='running'）、`FailTaskAndMaybeRetry`（事务内：fail + 条件插子任务）、`MarkTaskCancelled`
  - `CreateTaskMessages`（ON CONFLICT DO NOTHING）、`ListTaskMessages`
  - `CreateSupplement`、`ClaimPendingSupplements`、`AckSupplement`
  - `FailTasksForOfflineRuntimes`
- [ ] 迁移执行器：`cmd/migrate`（读 `migrations/*.up.sql` 按序执行，表 `schema_migrations` 记录）
- [ ] 验证：`make migrate` 成功；`sqlc generate` 通过；`go test ./pkg/db/...`（用 pgx 连测试库跑一遍 ClaimNextTask 并发）

## 3. protocol + server 骨架（Step 3）

- [ ] `internal/protocol/messages.go`：`Message{Type, Payload}`、`TaskAvailablePayload`、`TaskCancelledPayload`、`TaskSupplementAvailablePayload`、`DaemonHeartbeatRequestPayload`、`DaemonHeartbeatAckPayload`、`ClaimedTask`、`TaskResult`、`TaskMessage`、`TaskUsageEntry`、`TaskFailRequest`、`TaskCompleteRequest`、事件常量
- [ ] `cmd/server/main.go`：读 env（`DATABASE_URL`、`PORT`、`DAEMON_TOKEN`）、pgx pool、chi router、`http.Server`、signal wait + Shutdown
- [ ] `internal/middleware/daemon_auth.go`：`Authorization: Bearer` 与配置 token 常量时间比较；注入 ctx
- [ ] `internal/handler/agent.go`：`CreateAgent` `ListAgents` `ListRuntimes`
- [ ] `internal/handler/task.go`：`CreateTask` `ListTasks` `GetTask` `ListTaskMessages` `CancelTask` `SteerTask`
- [ ] 验证：`curl` 建 agent / 建任务 / 查任务；`go test ./internal/handler/...`

## 4. server daemon API + WS hub（Step 4）

- [ ] `internal/daemonws/hub.go`：`Hub{byRuntime, clients}`、`HandleWebSocket`（upgrade 前校验 token 与 runtime_ids 归属）、`NotifyTaskAvailable` / `NotifyTaskCancelled` / `NotifyTaskSupplement`（非阻塞 send，满则逐出）、`readPump`（heartbeat 帧 → `onHeartbeat`）、`writePump`（ping/pong 60s）
- [ ] `internal/handler/daemon.go`：`DaemonRegister`、`DaemonHeartbeat`（HTTP）、`DaemonWebSocket`、`ClaimTasks`、`GetTaskStatus`、`StartTask`（dispatched_at 代际校验）、`ReportTaskMessages`、`ClaimTaskSupplements`、`AckTaskSupplement`、`CompleteTask`、`FailTask`、`AckTaskCancelled`
- [ ] `internal/service/task.go`：`ClaimTasksForRuntimes`（事务：`LockRuntimeClaimCapacity` advisory → `CountActiveTasksByRuntime` → 逐 agent `ClaimNextTask`；部分成功返回已提交）、`CompleteTaskWithTransition`、`FailTaskWithTransition`（重试白名单）、`NotifyRuntimeMayHaveWork`（入队/重试后唤醒）
- [ ] `cmd/server/runtime_sweeper.go`：30s tick；`last_seen_at` > 150s → offline；offline 且超 grace → `FailTasksForOfflineRuntimes`
- [ ] 验证：`go test ./internal/daemonws/...`（用 `httptest` 跑 WS 握手 + 唤醒帧）；并发 claim 测试（两个 goroutine 同时 claim 只有一个拿到）

## 5. agent 包：pi backend（Step 5，可与 4 并行）

- [ ] `internal/agent/agent.go`：`Backend`、`ExecOptions`（精简：Cwd/Model/ThinkingLevel/SessionPath/Timeout/EnableTaskSupplement）、`Message{Type, Content, Tool, CallID, Input, Output}`、`Result{Status, Output, Error, DurationMs, SessionID, Usage}`、`Status` 常量
- [ ] `internal/agent/stream_scanner.go`：照 `pkg/agent/stream_scanner.go`（`bufio.Reader.ReadSlice` 累积，32MiB 上限，超限丢弃该行继续）
- [ ] `internal/agent/proc_unix.go`：`Setpgid`、`signalProcessGroup`、`waitProcessGroupGone`
- [ ] `internal/agent/pi_cleanup.go` + `pi_cleanup_linux.go`：照 `pkg/agent/pi_cleanup*.go`（进程组快照、`unobservedTools`、`cleanup_unconfirmed`）
- [ ] `internal/agent/pi_turn_error_guard.go`：照 `piTurnErrorGuard`
- [ ] `internal/agent/pi_text.go`：`stripPiToolCallMarkup` 等
- [ ] `internal/agent/pi_supplement.go`：照 `piSupplementSession`（steer 写入 + 送达回执）
- [ ] `internal/agent/pi.go`：`piBackend.Execute`，参数 `--mode rpc --session … --no-extensions`，事件解析与终态优先级（design §5.4）
- [ ] 验证：`go test ./internal/agent/...`：
  - 用 `pi --mode rpc` 真跑一个 "echo hello" 任务（需要本机有可用模型；用 `PI_` 环境变量或默认配置），断言收到 text 消息 + `Result.Status==completed`
  - 取消测试：prompt 让 pi 跑 `sleep 30`，1s 后 cancel，断言 ≤3s 返回 `aborted` 且 `pgrep` 无残留
  - turn error 宽限：用假 pi 脚本输出 `turn_end stopReason=error` 后再 `turn_start`，断言不判 failed

## 6. daemon（Step 6）

- [ ] `internal/daemon/config.go`：Config + YAML 读取 + 默认值
- [ ] `internal/daemon/client.go`：HTTP 客户端（register / heartbeat / claim / status / start / messages / supplements / complete / fail / cancel-ack），`requestError{StatusCode}`；重试策略（5xx 重试、4xx 不重试）
- [ ] `internal/daemon/wakeup.go`：WS 客户端（照 `wakeup.go`，去掉 supplement/profiles/pending_work 分支，保留 `task_available` / `task_cancelled` / `task_supplement_available` / `heartbeat`）；重连退避；`reconcile.notify()` 供取消轮询立即补查
- [ ] `internal/daemon/terminal_report_queue.go`：照原文件（首版可省 `otherNamespaceStats`）
- [ ] `internal/daemon/identity.go`：机器 ID 读写
- [ ] `internal/execenv/prepare.go`：workdir 准备（git 检测 → worktree；写 `AGENTS.md`）
- [ ] `internal/daemon/daemon.go`：`run`（启动顺序 design §5.1）、`heartbeatLoop`、`pollLoop` + `runBatchPoller`（design §5.2）、`handleTask` + `runTask`（design §5.3）、`watchTaskCancellation`、`supplementLoop`、`reportTerminalTask`、`executeAndDrain`（messages 批量 flush 150ms，`toolOutputPreview` 8192 截断）
- [ ] `cmd/nontica/{main,daemon,task,agent}.go`：cobra 命令（`daemon start`、`task create|list|get|cancel|steer|logs`、`agent create|list`、`runtime list`）
- [ ] 验证：`go build ./cmd/...`；手动跑通 AC2–AC6

## 7. 端到端验收（Step 7）

- [ ] AC1：`make dev-up && make migrate && go test ./...`
- [ ] AC2–AC11 逐条执行，结果记录到 `.trellis/workspace/non/journal-1.md`
- [ ] 故意制造的故障演练：SIGKILL daemon（AC7）、断 WS（AC10）、server 重启（终态 outbox 重放）

## 8. 收尾（Step 8）

- [ ] `README.md`：架构图、快速开始（docker compose → migrate → server → daemon → task create）、配置说明、「基于 multica」声明 + 链接
- [ ] `LICENSE`：Apache 2.0 + 保留 multica 归属段落
- [ ] `.golangci.yml`；`make lint` 通过
- [ ] `git init` + 首次提交（根目录目前不是 git 仓库，需要用户确认是否在 `nontica/` 初始化）

## 验证命令汇总

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin
make dev-up && make migrate
go build ./... && go test ./... && make lint
go run ./cmd/server &            # PORT=8080
go run ./cmd/nontica daemon start --foreground &
go run ./cmd/nontica task create "在当前目录创建 hello.txt" --cwd /tmp/nontica-demo
go run ./cmd/nontica task list
curl -s localhost:8080/api/tasks/<id>/messages | jq
```

## 风险与回滚点

| 风险 | 影响 | 应对 |
|---|---|---|
| 本机 pi 默认模型不可用 | Step 5 验证跑不通 | 用 `pi --list-models` 确认可用 provider；测试用 `-p` 最简 prompt |
| ClaimNextTask SQL 并发正确性 | 双领 | Step 2 写并发测试；锁顺序 agent → runtime advisory |
| `--no-extensions` 与 `--mode rpc` 组合是否有副作用 | pi 启动失败 | Step 5 先手动验证命令行 |
| 进程组残留（pi 子进程 detached） | AC5 失败 | `piRunCleanup` 快照 + `cleanup_unconfirmed` 判定 |
| 根目录非 git 仓库 | 无法提交 | Step 8 前与用户确认 `git init` |

## 回滚点

- Step 2 后：只删 `migrations` 与 `pkg/db`。
- Step 4 后：server 独立可回滚（daemon 尚未实现）。
- Step 6 后：daemon 二进制替换即可，server 协议不变。
