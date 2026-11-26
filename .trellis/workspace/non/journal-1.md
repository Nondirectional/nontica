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

## 2026-11-26（晚）— Electron 桌面 UI（任务 11-26-electron-ui）

### 决策
- D1 React + `@non/ui`；D2 **零 HTTP 轮询**（WS 为唯一事实来源）；D3 自托管 server + daemon；D4 `GET /api/ws`；D6 Markdown + 工具调用折叠；D7 托盘常驻；D8 二进制 `extraResources`；D9 不内嵌 Postgres；D10 简体中文。
- 规划期修正：health 判据不能用 `db.user_version`——那是本机 8080 上 nginx 反代的 quant-web 的响应，被误当成 nontica；nontica 只返回 `{"status":"ok"}`。验收端口改 18080，8080 作 AC3 反例。
- `@non/ui` 引用方式：用户选 **commit 哈希** `#46274ef…`（= v0.5.0）而非 tag。「远端无 tag」是 `git ls-remote` 超时误判，实际已有 v0.3.0–v0.5.0。组件库未改动，无需发版。

### 交付（M1–M4，4 次工作提交）
- M1 `5a89ce8` 后端：`internal/uiws` hub（有界队列 64、慢客户端逐出、snapshot 先于增量且不越序）、`ui:*` 协议、`HumanAuthWS`（header 优先 / `?token=` 回退）、Origin 白名单、`CreateTaskMessages` → `RETURNING`、全部挂钩点 + sweeper 经 `NotifyTasksChanged`。20 个新测试。
- M2 `6853371` 壳：supervisor 状态机（表驱动转移 + 预算：health 15s / migrate 60s / daemon 35s / server 10s）、`desktop.json`（0600）、托盘、单实例、preload 白名单；renderer `RealtimeStore` + WS 重连。
- M3 `8945cf2` 任务列表 / 详情 / 消息流 / 新建对话框 / cancel / steer。
- M4 打包：AppImage 145MB 含三二进制；README「桌面应用」。

### 验收
- 自动化全绿：Go `build/vet/lint` 0 issues、`go test -race` 9 包 ok；`tsc` 0 错误；vitest 123 passed；`NONTICA_ACCEPT=1` 真实二进制集成 **7/7**（AC2/AC3±/AC4/AC12/无泄漏/yaml）。
- 后端链路实测（真实 pi，端口 18091）：`ui:task` 推送 queued +8ms → dispatched +10ms → running +14ms；cancel → 3.25s 内 `cancelled`。
- **prd AC 勾 9/14**：AC6/7/8/10/11 的界面交互在本无头环境**未真机点验**，只由 vitest + 后端链路覆盖，已如实保留未勾。

### 踩坑（已沉淀到 spec）
1. `"type":"module"` 下 main 输出 `.js` 被 Electron 当 ESM → `module is not defined`；vitest 直 import 源码抓不到 → 输出 `.cjs`。**每个里程碑必须用真实 Electron 跑一次打包产物**。
2. shiki 包根只导出名字列表不含语法对象，失败被 catch 吞掉 → 高亮永远降级；改子路径导入 + 用真实 shiki 的测试。
3. `pnpm dist` 卡 30 分钟：`@electron/get` 缓存目录名 = `sha256(下载 URL 前缀)`，不匹配就每次重下 110MB 撞 GitHub CDN；破局靠 `DEBUG='@electron/get:*'` 的一手日志而非逐层推断。
4. 状态转移表漏了两条边（`migrating→starting-daemon`、`stopped→db-unreachable`）→ supervisor 永久卡死；转移表必须穷举单测。
5. 一次 oracle 派发的 prompt 被我写坏了（路径混乱）→ 超时无产出；改为亲自读代码写 spec。

### spec
- `.trellis/spec/frontend/*` 7 份空模板 → 基于真实代码的规范；`backend/quality-guidelines.md` 增「Human-side WebSocket」小节。


## Session 1: Electron 桌面 UI：人类侧 WS 推送 + 自托管 server/daemon 的桌面应用
<!-- trellis-session: v=2 fp=068435e93cf15e64 -->

**Date**: 2026-11-26
**Task**: Electron 桌面 UI：人类侧 WS 推送 + 自托管 server/daemon 的桌面应用
**Branch**: `main`

### Summary

为 nontica 增加 Electron 桌面应用（React + @non/ui）。后端新增 GET /api/ws 人类侧 WebSocket（internal/uiws hub，ui:snapshot/ui:task/ui:messages/ui:runtime/ui:agent，先提交后通知，快照首帧有序，loopback Origin 白名单）；桌面端 main 进程托管 nontica-migrate/server/daemon（health 形状判别复用已有 server、端口被占/错 DSN 引导、exit→degraded、托盘常驻与优雅退出），渲染进程零 HTTP 轮询、useSyncExternalStore 按 seq 去重、after_seq 断点续传；任务列表/详情/消息流（Markdown + shiki 懒加载 + 工具调用配对）/新建对话框/取消/插话。electron-builder 打包 Linux AppImage（三 Go 二进制 extraResources），@non/ui 固定 commit 46274ef。质量门：go build/vet/lint 0 issues、go test -race 全绿、tsc 0 错误、vitest 123 passed、NONTICA_ACCEPT=1 进程级验收 7/7。AC 勾 9/14，AC6/7/8/10/11 的界面交互在无头环境未真机点验。

### Git Commits

| Hash | Message |
|------|---------|
| `5a89ce8` | feat(server): 人类侧 WS 推送（GET /api/ws） |
| `6853371` | feat(desktop): Electron 壳与进程托管 + 实时数据层 |
| `8945cf2` | feat(desktop): 任务列表 / 详情 / 消息流 / 新建对话框 |
| `ea65a70` | build(desktop): 打包配置、@non/ui 固定 commit、集成测试与 README |

### Status

[OK] **Completed**
