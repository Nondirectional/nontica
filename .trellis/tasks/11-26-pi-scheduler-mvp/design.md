# Design: pi-scheduler-mvp

> 对应 `prd.md` 的 R1–R5。所有「参照」均指 multica 源码（`/home/non/Projects/multica/server`），file:line 见 `research/multica-daemon-protocol.md`。

## 1. 架构与边界

```
┌─────────────┐  HTTP (人类 API + daemon API)   ┌──────────────────┐
│  nontica CLI │ ─────────────────────────────▶ │   cmd/server     │
│  task/agent  │                                │  chi + sqlc + pgx │
└─────────────┘                                │  WS hub(daemon)   │
                                               └───────┬──────────┘
                                                       │ Postgres
┌──────────────────────────────────────────────────────┴─────────────┐
│ cmd/nontica daemon（用户机器）                                      │
│  register → WS(唤醒/心跳) + HTTP claim 轮询 → slot → handleTask      │
│  → execenv(workdir) → pi RPC 子进程 → messages/complete|fail        │
│  → terminal report outbox → 取消轮询 → 进程组清理                    │
└───────────────────────────────────────────────────────────────────┘
```

**模块与 multica 的对应关系**

| nontica 模块 | multica 参照 | 职责 |
|---|---|---|
| `cmd/server` | `cmd/server/{main,router}.go` | 组装依赖、路由、sweeper、优雅关停 |
| `internal/handler` | `internal/handler/daemon.go` + `agent.go` | HTTP handler（人类 API + daemon API） |
| `internal/service` | `internal/service/task.go` | 任务状态机、claim 事务、重试 |
| `internal/daemonws` | `internal/daemonws/hub.go` | daemon WS hub：按 runtime 路由唤醒、心跳 ack |
| `internal/middleware` | `internal/middleware/daemon_auth.go` | 静态 token 认证 |
| `internal/daemon` | `internal/daemon/{daemon,wakeup,wsrpc,client,terminal_report_queue}.go` | daemon 主循环 |
| `internal/agent` | `pkg/agent/{agent,pi,pi_cleanup,stream_scanner,proc_other}.go` | `Backend` 接口 + pi 实现 |
| `internal/execenv` | `internal/execenv` | workdir 准备（首期极简） |
| `internal/protocol` | `pkg/protocol` | daemon↔server 线协议结构 |
| `pkg/db` | `pkg/db` | sqlc 生成代码 |
| `migrations/` | `migrations/` | 编号 SQL |

**明确不做**（对应 prd Out of Scope）：Redis relay、JWT/PAT、skill bundle、plugin、worktree GC、chat/doc/autopilot 分支、issue。

## 2. 数据模型（`migrations/001_init.up.sql`）

```sql
CREATE TABLE agent (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT 'pi' CHECK (provider IN ('pi')),
    model TEXT,
    thinking_level TEXT,
    runtime_id UUID,                       -- 绑定的 runtime；NULL = 任意在线 runtime
    max_concurrent_tasks INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_runtime (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    daemon_id TEXT NOT NULL,               -- 机器级稳定 ID（~/.nontica/daemon.id）
    provider TEXT NOT NULL DEFAULT 'pi',
    device_name TEXT,
    cli_version TEXT,
    status TEXT NOT NULL DEFAULT 'offline' CHECK (status IN ('online','offline')),
    last_seen_at TIMESTAMPTZ,
    max_concurrent_tasks INT NOT NULL DEFAULT 4,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (daemon_id, provider)
);

CREATE TABLE task (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL REFERENCES agent(id),
    runtime_id UUID REFERENCES agent_runtime(id),
    source TEXT NOT NULL DEFAULT 'api' CHECK (source IN ('api','cli')),
    status TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued','dispatched','running','completed','failed','cancelled')),
    priority INT NOT NULL DEFAULT 0,
    prompt TEXT NOT NULL,
    cwd TEXT NOT NULL,
    model TEXT,                            -- 覆盖 agent.model
    thinking_level TEXT,
    session_id TEXT,                       -- pi 会话 JSONL 路径
    work_dir TEXT,
    attempt INT NOT NULL DEFAULT 1,
    max_attempts INT NOT NULL DEFAULT 2,
    parent_task_id UUID REFERENCES task(id),
    failure_reason TEXT,
    result JSONB,
    error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    dispatched_at TIMESTAMPTZ,
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    cancel_requested_at TIMESTAMPTZ
);
CREATE INDEX idx_task_claim ON task (runtime_id, status, priority DESC, created_at);
CREATE INDEX idx_task_active ON task (agent_id, status);

CREATE TABLE task_message (
    id UUID PRIMARY KEY,
    task_id UUID NOT NULL REFERENCES task(id) ON DELETE CASCADE,
    seq INT NOT NULL,
    type TEXT NOT NULL,                    -- text|thinking|tool_use|tool_result|status|error
    tool TEXT,
    call_id TEXT,
    content TEXT,
    input JSONB,
    output TEXT,
    output_truncated BOOLEAN,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (task_id, seq)
);
CREATE INDEX idx_task_message_task ON task_message (task_id, seq);

CREATE TABLE task_supplement (            -- 插话
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL REFERENCES task(id) ON DELETE CASCADE,
    message TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivered','rejected')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ
);
```

**与 multica 的差异**：
- 不存 token hash（静态 token）；`task.runtime_id` 在 claim 时写入（multica 在 enqueue 时决定）。
- `cancel_requested_at` 独立字段：取消是「请求」（running → 等 daemon ack → cancelled），不是直接改 status。这样 daemon 轮询 `status` 看不到变化时，看 `cancel_requested_at IS NOT NULL` 也能知道。
- `task_message.id` 由 daemon 用 `uuid.NewSHA1(taskID, idempotency_key)` 生成，`ON CONFLICT DO NOTHING` 去重（照 multica `task_message.sql:6`）。daemon 侧 `seq` 用 `atomic.Int32` 单调分配。

## 3. 任务状态机

```
              POST /api/tasks                   claim                 start
 ┌────────┐ ──────────────▶ ┌───────┐ ──────────────▶ ┌────────────┐ ─────▶ ┌─────────┐
 │ (none) │                 │queued │                 │ dispatched │        │ running │
 └────────┘                 └───┬───┘                 └─────┬──────┘        └──┬──────┘
                                │ cancel                    │ cancel/fail      │ complete/fail
                                ▼                           ▼                  ▼
                          ┌───────────┐              ┌──────────────┐   ┌───────────┐
                          │cancelled  │              │failed(retry?)│   │completed / │
                          └───────────┘              └──────┬───────┘   │cancelled  │
                                                             │ retry      └───────────┘
                                                             ▼
                                                       新 task(queued, parent_task_id=旧)
```

- **claim**：`UPDATE task SET status='dispatched', runtime_id=$rt, dispatched_at=now() WHERE id = (SELECT id FROM task WHERE status='queued' AND agent 可用 … ORDER BY priority DESC, created_at FOR UPDATE SKIP LOCKED) RETURNING *`。前置：runtime `online` 且 `last_seen_at >= now()-150s`；agent 未绑定或绑定到本 runtime；agent 活跃任务数 < `agent.max_concurrent_tasks`；runtime 活跃任务数 < `runtime.max_concurrent_tasks`。
- **start**：`UPDATE … SET status='running', started_at=now() WHERE id=$1 AND status='dispatched' AND runtime_id=$2 AND dispatched_at=$3`（claim 代际 CAS，照 multica `StartTask`）。
- **complete**：`WHERE id=$1 AND status='running'`；0 行 → 幂等 200（已终态）。
- **fail**：`WHERE status IN ('dispatched','running')`；落 `error, failure_reason, session_id, work_dir`。
- **cancel（人类）**：`queued` → 直接 `cancelled`；`dispatched/running` → `cancel_requested_at=now()` + WS 唤醒 `daemon:task_cancelled{task_id}`；daemon ack 后 → `cancelled`。
- **retry**：`fail` 时若 `failure_reason ∈ {runtime_offline, timeout, provider_network}` 且 `attempt < max_attempts` → 同事务插入子任务（`parent_task_id`、`attempt+1`）。
- **离线回收**：sweeper 每 30s：`last_seen_at < now()-150s` → `offline`；`offline` 且 `COALESCE(last_seen_at,updated_at) < now()-grace`（首期 grace=150s，不照抄 3h）的在跑任务 → `failed(runtime_offline)` + 重试。

## 4. daemon ↔ server 协议

### 4.1 HTTP（Bearer 静态 token）

| 方法/路径 | 请求 | 响应 | 参照 |
|---|---|---|---|
| `POST /api/daemon/register` | `{daemon_id, device_name, cli_version, runtimes:[{provider, cli_version, max_concurrent_tasks}]}` | `{runtimes:[{id, provider, status, …}]}` | `handler/daemon.go:596` |
| `POST /api/daemon/heartbeat` | `{runtime_id}` | `{runtime_id, status:"ok", server_capabilities:["rpc-v1"], cancel_task_ids?:[…]}` | `handler/daemon.go:1535` |
| `POST /api/daemon/tasks/claim` | `{daemon_id, runtime_ids[], max_tasks}` | `{tasks:[ClaimedTask]}` | `handler/daemon.go:2157` |
| `GET /api/daemon/tasks/{id}/status` | – | `{status, cancel_requested, supplements_pending}` | – |
| `POST /api/daemon/tasks/{id}/start` | `{runtime_id, dispatched_at}` | `{task}` | `handler/daemon.go:4838` |
| `POST /api/daemon/tasks/{id}/messages` | `{messages:[{idempotency_key, seq, type, tool, call_id, content, input, output, output_truncated}]}` | `{created:n}` | `handler/daemon.go:5936` |
| `POST /api/daemon/tasks/{id}/supplements/claim` | – | `{supplements:[{id, message}]}` | – |
| `POST /api/daemon/tasks/{id}/supplements/{sid}/ack` | `{status: delivered\|rejected}` | – | – |
| `POST /api/daemon/tasks/{id}/complete` | `{output, session_id, work_dir, usage:[{model, input, output, cache_read, cache_write}]}` | `{task}` | `handler/daemon.go:5080` |
| `POST /api/daemon/tasks/{id}/fail` | `{error, failure_reason, session_id, work_dir, usage}` | `{task}` | `handler/daemon.go:5845` |
| `POST /api/daemon/tasks/{id}/cancel-ack` | `{output?, session_id?, work_dir?}` | `{task}` | – |

### 4.2 WS（`GET /api/daemon/ws`）

- 握手 header：`Authorization: Bearer <token>`、`X-Client-Platform/Version/OS/Capabilities`（`wakeup.go:104`）。
- 信封 `{"type":"daemon:…","payload":{…}}`（`pkg/protocol/messages.go`）。
- S→D：`daemon:task_available{runtime_id}`、`daemon:task_cancelled{task_id}`、`daemon:task_supplement_available{task_id}`、`daemon:heartbeat_ack{runtime_id, status, server_capabilities}`。
- D→S：`daemon:heartbeat{runtime_id}`。
- **首期 claim 只走 HTTP**（不走 WS RPC）。理由：`errWSRPCUncertain` 的双 claim 保护是协议中最易写错的部分，首期用 HTTP 长连接 + 30s 兜底轮询即可满足 AC10；WS RPC 留作后续优化。这样也省掉 `wsrpc.go` 整份移植。
- Hub 只保留 `byRuntime` 索引；发送缓冲满即逐出（`hub.go:692`）；心跳 ack 走 lease 热路径（无 DB 读），每 60s 刷一次 `last_seen_at`。
- 重连：1s 起指数退避至 30s，±20% 抖动，连接 ≥10s 重置退避（`wakeup.go:22-97`）。

### 4.3 人类 API

| 方法/路径 | 说明 |
|---|---|
| `POST /api/agents` `{name, model?, thinking_level?, runtime_id?, max_concurrent_tasks?}` | 建 agent |
| `GET /api/agents` / `GET /api/runtimes` | 列表 |
| `POST /api/tasks` `{prompt, cwd, agent_id?, model?, thinking_level?, priority?}` | 入队；无 agent_id 时用默认 agent（名字 `default`，不存在则自动建） |
| `GET /api/tasks?status=&agent_id=` / `GET /api/tasks/{id}` | 查询 |
| `GET /api/tasks/{id}/messages?after_seq=` | 事件流 |
| `POST /api/tasks/{id}/cancel` | 取消 |
| `POST /api/tasks/{id}/steer` `{message}` | 插话 |
| `GET /api/health` | 健康检查 |

## 5. daemon 内部结构

### 5.1 启动顺序（`internal/daemon/daemon.go` `run`）

1. 读配置（`--config` 或 `~/.nontica/config.yaml`：`server_url`, `daemon_token`, `max_concurrent`, `workspaces_root`, `poll_interval`, `heartbeat_interval`）。
2. 机器 ID：`~/.nontica/daemon.id` 不存在则生成 UUIDv4 写入（0600）。
3. 探测 pi：`exec.LookPath("pi")` + `pi --version`；不可用则注册 0 个 runtime 并每 30s 重试（照 multica `detectBuiltinRuntimes`）。
4. `POST /register` → 得 runtime_id 集合；启动 `heartbeatLoop`（15s/runtime）、`taskWakeupLoop`、`terminalReportReplayLoop`、`pollLoop`。
5. SIGTERM/SIGINT → 停 claim → 等在跑任务 ≤30s → 退出。

### 5.2 pollLoop / runBatchPoller（照 `daemon.go:5565-5760`）

- 槽位信号量 `chan int`（容量 `max_concurrent`）；先 `waitForTaskSlot` 再 claim（slot-before-claim）。
- claim 请求 `max_tasks = 空闲槽数`；响应的每个 task → `taskWG.Add(1)` + `go handleTask`。
- 轮询间隔：有 WS 唤醒 → 立即；无 → 5s（`poll_interval`）。唤醒合并：`chan taskWakeup` cap 256 → pollLoop 内 `chan struct{}` cap 1 nudge。

### 5.3 handleTask（照 `daemon.go:6078`）

```
handleTask:
  taskLog = logger.With(task)
  环境准备：workdir = <workspaces_root>/<task_id>/；若 task.cwd 是 git 仓库 → git worktree add -b nontica/<task_id>；否则直接 cd task.cwd
  写 AGENTS.md（简短 brief：任务 prompt + 可用 CLI）
  POST /start {runtime_id, dispatched_at}  → 失败 409 → 放弃（已被回收）
  启动 watchTaskCancellation（5s 轮询 + WS reconcile 立即补查）
  启动 supplement 轮询（5s，GET supplements/claim）→ 有则 pi steer
  runTask:
    backend.Execute(ctx, prompt, ExecOptions{Cwd, Model, ThinkingLevel, SessionPath, EnableTaskSupplement:true})
    消费 Messages → 批量 POST /messages（150ms flush，seq 单调，输出 >8192 截断 + 标记）
    消费 Result → POST /complete 或 /fail（经 terminal report outbox）
  若被取消 → POST /cancel-ack
```

### 5.4 pi backend（`internal/agent/pi.go`，照 `pkg/agent/pi.go`）

- 接口照抄：`Backend.Execute(ctx, prompt, opts) (*Session, error)`；`Session{Messages <-chan Message; Result <-chan Result; Supplement func(ctx, text) error; SupplementReady func() bool}`。
- **首期固定 `--mode rpc`**（不走 `-p --mode json`）：需要插话 + `abort`，且 `agent_settled` 语义清晰。
- 参数：`pi --mode rpc --session <path> [--model X] [--thinking L] --no-extensions`（首期不加载用户扩展，避免 `extension_ui_request` 对话框；skills 也暂不注入）。`--session` 路径：`~/.nontica/pi-sessions/<task_id>.jsonl`，启动前 `ensurePiSessionFile` + `tryLockPiSessionFile`（flock）。
- 启动：`exec.CommandContext` + `SysProcAttr.Setpgid=true`；prompt 走 stdin `{"id":"initial-prompt","type":"prompt","message":…}`；stdin **保持打开**（RPC 模式）。
- 事件解析（`piStreamEvent`）：`agent_start→status(running)`、`message_update.text_delta→text`、`thinking_delta→thinking`、`tool_execution_start→tool_use`、`tool_execution_end→tool_result`、`turn_end→usage 累计 + stopReason==error→turnErrors.record`、`agent_end→lastPiAssistantMessage error→record`、`auto_retry_end(success=false)→failed`、`error→error`、`agent_settled→结束`。
- 终态判定优先级（照 `pi.go:1300-1380`）：`ctx deadline→timeout` > `ctx cancel + lastTurnError→failed(原错误)` > `ctx cancel→aborted` > `turnErrorGraceExpired→failed` > `scanErr→failed` > `waitErr→failed` > `writeErr→failed` > `lastTurnError→failed` > `completed`。`agent_settled.aborted=true` → `aborted`。
- turn error 宽限 10 分钟（`piTurnErrorGuard` 整份移植）；idle watchdog 2h（清醒时钟）。
- 取消链路：ctx cancel → `syscall.Kill(-pid, SIGTERM)` → 2s → `SIGKILL` → `cmd.Wait`；`piRunCleanup` 每次工具执行期间快照进程组，结束时校验无残留（`cleanup_unconfirmed` → fail）。
- 输出清洗：`stripPiToolCallMarkup` / `drainPiSanitizedText`（pi 文本里可能夹 `<|tool_call|>` 标记）。
- 插话：`Supplement(ctx, text)` = 写 `{"id":"steer-N","type":"steer","message":text}`，等 `response(id, disposition=queued)` + `message_start(user, text==target)` 作为送达回执（`pi_supplement.go` 逻辑）。

### 5.5 终态上报 outbox（`internal/daemon/terminal_report_queue.go`）

- 目录 `~/.nontica/pending-reports/<sha256(server_url\0daemon_id)[:16]>/`，文件 `sha256(task_id).json`（0600，tmp+fsync+rename）。
- 内容：`{version, kind: complete|fail|cancel_ack, task_id, payload, permanent_rejection_count, first_permanent_rejection_at, quarantined_at}`，**不含 token**。
- 重放：启动即一次，之后 5s×2 退避至 5min；4 worker；成功删文件。400/403 累计 ≥3 次且 ≥10min → 移 `failed/`。

## 6. 关键取舍

| 取舍 | 选择 | 理由 |
|---|---|---|
| claim 走 WS RPC 还是 HTTP | **HTTP** | 避开 `errWSRPCUncertain` 双 claim 陷阱；AC10 的兜底轮询本就需要 HTTP 路径 |
| pi 模式 json vs rpc | **rpc** | 需要 steer/abort；`agent_settled` 终态明确 |
| 取消推送 vs 轮询 | **WS 唤醒 + 5s 轮询** | 照 multica：不推送任务体，唤醒可丢可重 |
| `cancel_requested_at` vs 直接改 status | **前者** | running 期间 status 不变，daemon ack 后才终态；避免「cancelled 但进程还在跑」 |
| 重连宽限 3h vs 150s | **150s** | 单机开发场景，快速回收更重要 |
| 扩展/skills | **首期 `--no-extensions`** | 避免 `extension_ui_request` 阻塞；后续按需加 `--skill` |
| worktree | **仅 cwd 为 git 仓库时** | 非仓库直接用 cwd；首期不做 repo 裸克隆缓存 |

## 7. 兼容与演进

- `task.source` + `agent.provider` 为后续 issue 来源 / 多 provider 预留；状态机不随来源变化。
- WS RPC、force-recheck、poll hints 为后续优化点，不影响首期协议（capabilities 字符串协商）。
- 若未来接 JWT：`middleware` 替换为 multica `DaemonAuth` 的 PAT/JWT 回退分支即可，handler 不变。

## 8. 运维 / 回滚

- 迁移编号 SQL + `make migrate`（psql 执行，按文件名序）；回滚 = 执行 `.down.sql`。
- server 优雅关停：`http.Server.Shutdown(10s)` + 关 Hub；daemon 侧 WS 断开后自动走 HTTP 轮询。
- daemon 回滚：二进制替换即可；pending-reports 目录格式带 `version` 字段，不兼容时忽略并告警。
- 日志：slog JSON 到 stderr；daemon 另写 `~/.nontica/daemon.log`（20MB×5 轮转）。
