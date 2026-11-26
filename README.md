# nontica

一个最小可运行的 **pi agent 调度器**：server 维护任务队列与状态机，daemon 在用户机器上以 RPC 模式驱动 [`pi`](https://github.com/earendil-works/pi-coding-agent) 子进程，支持流式事件落库、取消与插话。

> **基于 multica**：本项目的 daemon/provider 机制、任务状态机、claim 事务与线协议均移植自
> [multica](https://github.com/multica-ai/multica)（Copyright Index Labs (Hong Kong) Limited，
> Apache 2.0 + Multica License）。移植文件保留原版权头。详见 [LICENSE](LICENSE)。

## 架构

```
┌─────────────┐  HTTP (human API + daemon API)   ┌──────────────────┐
│  nontica CLI│ ────────────────────────────────▶│   cmd/server     │
│ task/agent  │                                  │ chi + sqlc + pgx │
└─────────────┘                                  │ WS hub (daemon)  │
                                                 └───────┬──────────┘
                                                         │ Postgres
┌────────────────────────────────────────────────────────┴─────────────┐
│ nontica daemon（用户机器）                                             │
│  register → WS(唤醒/心跳) + HTTP 心跳 + HTTP claim 轮询               │
│  → slot-before-claim → execenv(workdir) → pi --mode rpc 子进程        │
│  → messages / complete | fail / cancel-ack（终态先落 outbox 再上报）  │
└──────────────────────────────────────────────────────────────────────┘
```

核心机制（均来自 multica，详见 `.trellis/tasks/11-26-pi-scheduler-mvp/design.md`）：

- **任务不下推**：WS 只发 content-free 唤醒（`daemon:task_available` / `task_cancelled` / `task_supplement_available`），daemon 反手用 `POST /api/daemon/tasks/claim` 批量领取；WS 断开时 HTTP 轮询（`poll_interval`，默认 5s）兜底。
- **claim 事务**：`FOR UPDATE SKIP LOCKED` + runtime 在线/新鲜度 + agent/runtime 双层容量 + `pg_advisory_xact_lock(runtime_id)` 串行化；`dispatched_at` 作为 claim 代际，`start` 时 CAS 校验（过期 → 409 `task claim is stale`）。
- **取消两阶段**：`cancel` 只写 `cancel_requested_at`，daemon 中断 pi 后 `cancel-ack` 才置 `cancelled`。
- **终态 outbox**：daemon 把 complete/fail/cancel-ack 先写 `~/.nontica/workspaces/.pending-terminal-reports/`，再重试至 2xx；重启后重放。
- **进程组**：`Setpgid` + `SIGTERM` → 2s 宽限 → `SIGKILL` 整组；pi 结束后校验进程组无残留，否则任务判 `cleanup_unconfirmed`。
- **pi RPC**：`pi --mode rpc --session <path>`，prompt 走 stdin 的 `prompt` 命令；等 `agent_settled` 才算结束；`steer` 插话、`abort` 取消；stdout 必须持续读（否则 EPIPE 杀死 pi）。

## 快速开始

前置：Go 1.26+、Docker（Postgres）、本机已安装 `pi` 并配好模型（`pi --list-models`）。

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin

make dev-up          # 启动 Postgres（localhost:5433）
make migrate         # 建表
make build-cli       # bin/nontica

# 终端 1：server
DAEMON_TOKEN=dev-token PORT=8080 make run-server

# 终端 2：daemon（首次会在 ~/.nontica/daemon.id 生成机器 ID）
cat > /tmp/nontica.yaml <<'EOF'
server_url: http://localhost:8080
daemon_token: dev-token
max_concurrent: 2
EOF
./bin/nontica daemon start --foreground --config /tmp/nontica.yaml

# 终端 3：提交任务
./bin/nontica runtime list
./bin/nontica task create "在当前目录创建 hello.txt，然后只回复 DONE" --cwd /tmp/demo
./bin/nontica task list
./bin/nontica task logs <task-id> --follow
./bin/nontica task steer <task-id> "改为创建 world.txt"
./bin/nontica task cancel <task-id>
```

## API

人类 API（无认证）：

| 方法/路径 | 说明 |
|---|---|
| `POST /api/agents` `{name, model?, thinking_level?, runtime_id?, max_concurrent_tasks?}` | 建 agent；`model`/`thinking_level` 留空用 pi 默认 |
| `GET /api/agents` / `GET /api/runtimes` | 列表 |
| `POST /api/tasks` `{prompt, cwd, agent_id?, model?, thinking_level?, priority?}` | 入队；`agent_id` 空时自动用/建 `default` agent |
| `GET /api/tasks?status=&agent_id=` / `GET /api/tasks/{id}` | 查询 |
| `GET /api/tasks/{id}/messages?after_seq=` | 事件流（text / thinking / tool_use / tool_result / status / error） |
| `POST /api/tasks/{id}/cancel` | 取消 |
| `POST /api/tasks/{id}/steer` `{message}` | 插话（任务须 running） |

daemon API（`Authorization: Bearer <DAEMON_TOKEN>`）与 WS 协议见 `internal/protocol/messages.go`。

## 配置

server（环境变量）：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `DATABASE_URL` | – | Postgres DSN，`make` 中默认指向本地 compose |
| `BIND_ADDR` | `127.0.0.1` | HTTP 监听地址（默认仅回环） |
| `PORT` | `8080` | HTTP 端口 |
| `DAEMON_TOKEN` | – | daemon Bearer token（必填，否则 daemon API 一律 401） |
| `HUMAN_TOKEN` | – | 人类 API 的 Bearer token（空 = 不鉴权，仅建议回环监听时使用） |
| `RUNTIME_STALE_SECONDS` | `150` | 心跳超过该值判定 runtime 离线 |
| `RUNTIME_RECONNECT_GRACE_SECONDS` | `150` | 离线超过该值回收在跑任务（`failed(runtime_offline)` + 重试） |

daemon（`~/.nontica/config.yaml`，CLI 可用 `NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN` 覆盖）：

| 键 | 默认值 | 说明 |
|---|---|---|
| `server_url` | – | server 地址（必填） |
| `daemon_token` | – | 与 server `DAEMON_TOKEN` 一致（必填） |
| `max_concurrent` | `4` | runtime 级并发槽位 |
| `workspaces_root` | `~/.nontica/workspaces` | worktree / outbox / 日志根目录 |
| `poll_interval` | `5s` | HTTP claim 兜底轮询间隔 |
| `heartbeat_interval` | `15s` | 心跳间隔 |
| `cancel_poll_interval` | `5s` | 取消状态轮询间隔（WS 唤醒会立即补查） |
| `agent_timeout` | `0` | 单任务上限，0 = 不限 |
| `pi_executable` | `pi` | pi 可执行文件路径 |

## 开发

```bash
make build        # go build ./...
make test         # go test ./...（service 包的 claim 测试需要 DATABASE_URL）
make lint         # golangci-lint
make sqlc         # 由 pkg/db/queries 生成 pkg/db/generated
make migrate / migrate-down
make dev-up / dev-down
```

## 目录

```
cmd/server           HTTP server（人类 API + daemon API + WS hub 装配 + runtime sweeper）
cmd/nontica          CLI：daemon start / task / agent / runtime
cmd/migrate          编号 SQL 迁移执行器
internal/handler     HTTP handlers（含 /api/daemon/ws）
internal/service     claim 事务、fail + retry
internal/daemonws    daemon WS hub（按 runtime 路由唤醒、心跳 ack、慢客户端逐出）
internal/daemon      daemon 主循环、HTTP/WS 客户端、终态 outbox
internal/agent       pi backend（RPC 模式、进程组清理、turn error 宽限、steer）
internal/execenv     workdir 准备（git 仓库 → worktree）
internal/protocol    daemon ↔ server 线协议
internal/middleware  daemon token 认证
internal/config      env 配置
pkg/db/migrations    001_init.up/down.sql
pkg/db/queries       sqlc 查询
pkg/db/generated     sqlc 生成代码（入库）
deploy/docker-compose.yml
```

## 已知限制（首期）

- daemon 收到 `runtime_gone` 只报错不自动重新注册（需重启 daemon）。
- daemon 自身 SIGTERM 导致的 abort 归为 `agent_error`，不自动重试。
- 插话靠 5s 轮询，WS `task_supplement_available` 唤醒尚未接入。
- 单 workspace、静态 token；无 JWT / 多租户。
- 仅支持 pi；无 skills 下发、MCP broker、worktree GC。

## License

Apache 2.0，附 multica 归属声明。见 [LICENSE](LICENSE)。
