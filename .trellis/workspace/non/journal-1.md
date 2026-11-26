# Journal - non (Part 1)

> AI development session journal
> Started: 2026-11-26

---


## 2026-11-26 — pi-scheduler-mvp：借鉴 multica 跑通调度 pi agent

任务：`.trellis/tasks/11-26-pi-scheduler-mvp/`。技术栈 Go + Postgres(sqlc) + chi + gorilla/websocket，与 multica 一致。

### 决策
- D1 Go（与 multica 一致，便于移植）；D2 server + daemon 分离 + Postgres；D3 裸 `task` 表（`source` 字段）；D4 单 workspace + 静态 daemon token。
- claim 只走 HTTP（避开 multica `errWSRPCUncertain` 双 claim 陷阱），WS 只做唤醒 + 心跳；pi 固定 `--mode rpc --no-extensions`。
- 离线阈值 150s（照 multica `RuntimeClaimFreshnessSeconds`），重连宽限首期 150s（multica 为 3h）。

### 交付（Step 1–8）
- `internal/agent`（pi backend，14 文件）：RPC 模式、进程组 `/proc` 快照 + SIGTERM→SIGKILL、turn error 10 分钟宽限、steer 送达回执、`classifyFailure`。
- `internal/daemonws`（hub）+ `cmd/server/runtime_sweeper.go` + `internal/handler/daemon_ws.go`。
- `internal/daemon`（config/identity/client/wakeup/outbox/daemon 908 行）+ `internal/execenv`（worktree）+ `cmd/nontica`（cobra CLI）。
- 测试：agent 10 个、daemonws 3 个、daemon 3 个、execenv 1 个、service 5 个（含并发 claim 双领防护）。全量 `golangci-lint` 0 issues。

### 验收结果（AC1–AC11 全部通过）
| AC | 结果 | 备注 |
|---|---|---|
| AC1 环境 | ✓ | `migrate -down` → up 幂等；build/vet/lint/test 全绿 |
| AC2 心跳 | ✓ | 2 分钟内 `last_seen_at` 每 5s 推进（测试配置） |
| AC3 全链路 | ✓ | queued→completed 4.6s，文件存在，result+usage 齐全 |
| AC4 事件流 | ✓ | 22 条，seq 单调无重复，含 tool_use/tool_result |
| AC5 取消 | ✓ | cancel→cancelled 2.0s（=cancel_poll_interval），pi 与 `sleep 120` 子进程全部清理 |
| AC6 插话 | ✓ | steer 作为第 2 条 user 消息进入 pi 会话，agent 改建 world.txt |
| AC7 离线回收 | ✓ | SIGKILL daemon → 150s offline → failed(runtime_offline) → 重试子任务 → 重启 daemon 6s 内领取 |
| AC8 并发槽位 | ✓ | max=1 严格串行；max=3 时前两个并行、第三个等 daemon cap=2 |
| AC9 SIGTERM | ✓ | 1s 内停 claim、中断 pi、终态上报、退出；outbox 为空 |
| AC10 WS 断连 | ✓ | server 停 10s 期间 HTTP claim 报错但继续轮询；重启后 0.6s WS 重连，新任务 0ms 被 claim |
| AC11 归属 | ✓ | README/LICENSE 声明；25 个移植文件带 multica 头（`daemon.go` 补上） |

### 发现 / 后续项
1. **daemon 被 SIGKILL 时 pi 进程也随之退出**（stdin 管道断开 → pi 优雅退出），不留孤儿；但任务被中断而非继续。
2. `runtime_gone` 后 daemon 只报错不自动重新注册（需重启 daemon）—— 应补：收到 `runtime_gone:true` 即重新 `register`。
3. daemon 自身 SIGTERM 导致的 abort 归为 `agent_error` 不重试 —— 应改为 `runtime_recovery` 类原因并允许重试（multica 的做法）。
4. 插话靠 5s 轮询，WS `daemon:task_supplement_available` 唤醒已由 hub 发出但 daemon 未消费 —— 接上即可降到 ~0 延迟。
5. Step 4 worker 的 1s 阈值冒烟把 dev 库里旧 runtime 全部 sweep 了（其 dispatched 任务被 fail + 重试）—— 测试应用独立数据库或更长的阈值。
6. 环境：Go 1.26.9 需从 `golang.google.cn` 下载（go.dev 超时）；GOPROXY 需设 `goproxy.cn`；delegate 内 `go install` 必须加 `timeout` 前缀且不能 `| tail` 吞输出（5 分钟无输出护栏）。
7. 根目录非 git 仓库，待用户确认是否 `git init`。

## 2026-11-26（下午）— 审查修复与收尾

- reviewer 全范围审查（`del_mwx3jq3u_qbmg`）：6 必须修复 + 10 建议，全部由 worker `del_mwx44k1f_5wyt` 落地：
  - 孤儿任务三重回收（`FailTasksForOfflineRuntimes` / `ReclaimStaleActiveTasks` / daemon 启动 `recover-orphans`），新增 `runtime_recovery` 重试原因
  - 取消意图贯穿所有重试路径；cancel-ack 幂等 200；SIGTERM 中断 → `runtime_recovery`
  - task goroutine `recover`；`BIND_ADDR=127.0.0.1` + `HUMAN_TOKEN`
  - 建议 7–16（Result 10s 兜底、pid 登记 + 超时强杀、worktree 双 force + 删分支、`StartTask` 检查取消、请求体上限、心跳 5s 超时、`task_id` 日志键、`runtime_gone` 自动重注册 1/min 节流、outbox 删前比对 payload）
- 最终冒烟：正常链路 6s 完成；SIGKILL daemon → 重启 → `recovered orphaned tasks … tasks=1`，原任务 `failed runtime_recovery`，子任务 attempt 2 在跑
- 质量门：build / vet / lint 0 issues / `go test -race` 全绿
- spec：`.trellis/spec/backend/{index,database-guidelines,quality-guidelines}.md` 已填充（含 sqlc 坑表、CAS 模式、审查结论变规则）
- 未决：根目录是否 `git init`（当前非 git 仓库）；bootstrap 任务 `00-bootstrap-guidelines` 的 frontend 部分仍未填
