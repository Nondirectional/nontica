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

## Session 15: 对话流/任务详情：活动聚合组件 + 结果 Markdown 分离
<!-- trellis-session: v=2 fp=1e30914cfdda6fec -->

**Date**: 2026-11-30
**Task**: 活动聚合组件 + 结果 Markdown 分离
**Branch**: `main`

### Summary

实施 11-30-activity-rollup-result-split：一轮内的过程内容（thinking/tool/中间 text/status）聚合为「执行过程」活动列表（折叠只显示最新 15 条、分类图标、可展开、条目点开详情），最终 assistant 回复从聚合中分离出来用 Markdown 渲染，错误行独立渲染不进 15 条窗口。取代并删除 groupTurns/transcript.ts；MessageStream 与 ConversationView 两处接入同一 TaskTranscriptView。

### Main Changes

- 新 `features/tasks/round-layout.ts`：layoutRounds（先按 user 分桶再折叠——结果锚点是轮内最后一个 tool 的位置，单遍看不到未来必须先分桶）、promptOnlySegment、TurnRange 迁移
- 新 `features/tasks/ActivityRollup.tsx`：ACTIVITY_WINDOW=15、头部计数+展开全部/收起、四类 data-activity 图标行、ToolDetail（INPUT/OUTPUT/已截断/无结果/无调用徽章，自旧 ToolRow 迁移）
- `MessageStream.tsx` 重写：TaskTranscriptView（messages 引用 memo）+ RoundSegmentsView（合成轮直渲）+ RoundSegmentView（气泡→rollup→结果→错误行）；外壳窗口/autoScroll 不动
- `ConversationView.tsx`：StitchedTurn 携带 messages/synthesized/streaming；直播轮结构身份 lastNodeKey = `${rounds}:${lastActivities}:${result}`；队列轮回退 promptOnlySegment
- 删除 transcript.ts / transcript.test.ts；重写 MessageStream.test.tsx（13 用例）；ConversationView.test fixture 'assistant'→'text'
- spec：component-guidelines §Message stream 重写（round-layout/ActivityRollup/TaskTranscriptView）、§Conversations 接入段更新；backend quality-guidelines message kinds 引用更新

### Testing

- [OK] desktop tsc --noEmit 0 errors
- [OK] vitest 全量 499 passed（新增 round-layout 14 用例、MessageStream 重写 13 用例、ConversationView fixture 修正）
- [OK] pnpm build：main/preload .cjs、renderer ESM 正常
- [OK] 无新增 ipcRenderer；UI 文案简体中文

### Status

[OK] **代码完成，待真机点验（5.2）与用户验收**

### Notes

- 结果锚点语义：轮内最后一个 tool 之后的全部 text = 结果；纯文字轮（无 tool）整段即结果（D4，`i > lastToolIndex` 且 lastToolIndex=-1 自然成立）
- status/error 不打断 text/thinking 连续合并（流级事件），与旧 groupTurns 的硬分隔不同——已写入 spec
- 已知限制（PRD Out of Scope）：结果文本逐 delta 增长不触发重贴底（结构边界才触发，粒度与改动前对等）


## Session 2: 服务端安全暴露（任务 11-26-server-expose）
<!-- trellis-session: v=2 fp=363b3d5c5accee86 -->

**Date**: 2026-11-27
**Task**: 服务端安全暴露（任务 11-26-server-expose）
**Branch**: `main`

### Summary

让 nontica-server 安全监听 ZeroTier 地址：BIND_ADDR 非回环且 HUMAN_TOKEN 为空时 config.Load() 拒绝启动（主机名与带括号写法一律算非回环）；RUNNING_STALE_SECONDS 与 RUNTIME_RECONNECT_GRACE_SECONDS(150→900) 解耦；desktop.json 新增 bind_addr，probe/health/daemon server_url 统一走 connectableHost（审查抓到初版写死回环的 blocker）。质量门全绿，真机 AC1/AC2/AC5 通过，AC3/AC4 代码+SQL 核对。

### Main Changes

### 决策
- D1 `BIND_ADDR` 非回环且 `HUMAN_TOKEN` 为空 → `config.Load()` 拒绝启动；主机名（含 `localhost`）与任何带方括号的写法一律算非回环（`net.Listen` 对 `localhost` 的解析取决于 `/etc/hosts`；带括号的值会拼成 `[[::1]]:port`）。
- D3 断线宽限解耦：`RUNNING_STALE_SECONDS`(150) 单独喂僵尸回收，`RUNTIME_RECONNECT_GRACE_SECONDS` 150 → 900 只管「runtime 掉线后在跑任务等多久」；此前两处同取一个值，语义相反。
- D4 desktop `bind_addr`（默认 `127.0.0.1`）与 `human_token` 配对；设置页 UI 交给 B。
- A 的 prd AC5「本机 renderer 可连 WS」在具体 IP 下目前不成立（CSP 只放行回环）——如实标注交给 B 的 R6，不偷偷放宽 CSP。

### 交付（4 次提交）
- `5a5c212` feat(server)：`config.IsLoopbackBind` + `Load()` 校验 + `RunningStaleSeconds` + sweeper `:107` 改取 + 日志 `(loopback only)`；`config_test.go`（IsLoopbackBind 17 行表、Load 矩阵 7 子用例、RUNNING_STALE 解析）。
- `1f14a1f` feat(desktop)：`connectableHost` / `buildHttpUrl` / `buildWsUrl` 新签名；`probeHealth` / `portListening` / `waitHealth` / `spawnDaemon` 全部走 `connectableHost(cfg.bind_addr)`；`isListenAddress` 校验；`SupervisorStatus.bindAddr`。
- `05ba899` docs：README 配置表 / desktop.json 字段 / 已知限制。
- `ba49fd7` chore(trellis)：remote-control 父任务 + A/A'/B 三子任务规划产物 + spec 同步。

### 验收
- 质量门全绿：`gofmt`/`go vet`/`golangci-lint` 0 issues；`go test -race ./...`；`tsc` 0 错；vitest 127 passed；`NONTICA_ACCEPT=1` 集成 7/7。
- 真机（本机 ZeroTier `10.89.149.31`）：AC1 三种无 token 写法均报 `BIND_ADDR "…" is not loopback; set HUMAN_TOKEN to expose the server` 退出；AC2 经 ZT IP health 200 / runtimes 无 token 401 / Bearer 200 / WS 握手错 token 401 对 token 101；AC5 真实二进制 + `bind_addr=10.89.149.31` 跑到 `running` 278ms，`portListening(…,'127.0.0.1')=false` 证明 server 确实只听 ZT IP。
- AC3/AC4（断 5 分钟不误判 / kill -9 约 150s 回收）只做代码 + SQL 核对，未实机等待 5 分钟。

### 踩坑 / 教训
1. **trellis-check 抓到 blocker**：初版只让 `spawnServer` 的 `BIND_ADDR` 和状态里的 URL 跟随 `bind_addr`，`probeHealth` / `portListening` / `waitHealth` / daemon `server_url` 仍写死 `127.0.0.1`——server 绑到具体 IP 时回环探测永远 refused → `health-timeout` → `degraded`。规则已写进 frontend spec：**desktop 自己发的每一个拨号都走 `connectableHost`**。
2. `strings.Trim(addr, "[]")` 看着稳妥，实际让 `[[::1]]`、`]::1[` 也判回环；改成只认 `net.ParseIP` 成功的裸字面量。
3. `connectableHost('host:80')` 会拼出 `http://host:80:8080`——patch 校验必须拒绝端口 / 路径 / CIDR，单测钉死 6 种形状。
4. desktop 里没有 `tsx`，无法直接跑脚本；用一次性 vitest 文件驱动真实 `Supervisor` 做端到端验证，验完即删。

### 下一步
- A' `11-26-daemon-autostart`：`nontica daemon autostart enable|disable|status`（systemd user unit / LaunchAgent）。
- B `11-26-desktop-remote-client`：先核实 Q1（`connectRealtime` 在 HEAD 无调用方，renderer WS 可能从未真正连过），再做远程客户端模式 + CSP 跟随配置。
- 父任务端到端 AC（两台 ZeroTier 设备、断线 5 分钟恢复）待 A' 与 B 完成后一起验收。


### Git Commits

| Hash | Message |
|------|---------|
| `5a5c212` | feat(server): 非回环 BIND_ADDR 强制 HUMAN_TOKEN，断线宽限与僵尸回收解耦 |
| `1f14a1f` | feat(desktop): bind_addr 可配，本机拨号统一走 connectableHost |
| `05ba899` | docs: README 配置表、desktop.json 字段与已知限制反映新规则 |
| `ba49fd7` | chore(trellis): remote-control 父任务与三个子任务的规划产物，spec 同步 |

### Status

[OK] **Completed**


## Session 3: daemon autostart：systemd user / LaunchAgent 注册命令
<!-- trellis-session: v=2 fp=bf6acfb3a9c1a225 -->

**Date**: 2026-11-27
**Task**: daemon autostart：systemd user / LaunchAgent 注册命令
**Branch**: `main`

### Summary

nontica daemon autostart enable|disable|status|start；Linux systemd user unit（无 systemctl 退 XDG）+ macOS LaunchAgent；所有权标记保护外来文件；真机验证 enable/start/kill -9 重启/disable。

### Main Changes

## 决策
- 只做 Linux systemd user unit + macOS LaunchAgent；其它平台 `errAutostartUnsupported`。Linux 无 `systemctl` 退回 XDG autostart 且**不写 unit 文件**。
- 注册命令 `<abs nontica> daemon start --foreground [--config <abs>]`，PATH 从注册 shell 快照冻结进 unit（与 desktop `baseEnv()` 口径一致）；空 PATH 省略 `Environment=`。
- `Restart=on-failure` + `StartLimitBurst=5 / 120s`：daemon 对网络错误无限重试（`registerWithRetry`），不会吃限流；`systemctl stop` 退出 0 不会被撤销；`kill -9` 视为 failure 7s 内拉起。
- 所有权标记：unit / `.desktop` 首行注释，plist 用 `ManagedBy` 键；无标记文件一律拒绝覆盖 / 删除。
- `enable` 不 start（D5）：另给 `autostart start`；macOS 不做 `launchctl bootstrap`（会立即启动）。
- linger 只提示不自动开。

## 交付
- `cmd/nontica/daemon_autostart{,_linux,_darwin,_other,_plist}.go` + 3 个测试文件（20 个测试）；`daemon start` 非 foreground 提示指向 autostart。
- README 快速开始 / 已知限制 / 目录表更新。
- spec：`backend/directory-structure.md` 填实（平台 seam 模式、所有权标记），`quality-guidelines.md` 新增 §Daemon autostart。

## 验收
- 真机 systemd user：enable → unit + wants 链接 + `systemd-analyze verify` 0；start → daemon 注册 online；`kill -9` → `NRestarts=1`；disable 清理干净；无标记 unit / XDG 均被拒绝且文件原样。
- 未真机：macOS 整条路径（vet + 单测）、重启后自启（不重启开发机）。

## 踩坑
- `write` 工具一次生成 ~270 行 Go 文件输出崩坏成乱码 → 改 heredoc 分段写 + 每段 gofmt/vet。
- fake systemctl 的 action 在 `args[1]`（`systemctl --user enable <unit>`），不是 `args[2]`。
- `disable` 原来先删 unit 再检查 XDG，遇外来 XDG 文件时半完成（真机复跑抓到）→ 改 all-or-nothing 预检；顺序必须 `systemctl disable` → 删文件，反过来 systemctl 报 `Unit file … does not exist`。
- govet `shadow` 会抓 `if _, err := …` 内层声明。

## 下一步
- B `11-26-desktop-remote-client`：先核实 Q1（`connectRealtime` 在 HEAD 无调用方），再做 remote 模式 / 连接设置页 / CSP。


### Git Commits

| Hash | Message |
|------|---------|
| `2e4add3` | feat(cli): daemon autostart enable\|disable\|status\|start（systemd user / XDG / LaunchAgent） |
| `e5c0af4` | docs: README 补 daemon autostart 快速开始与已知限制 |
| `a25af90` | chore(trellis): daemon-autostart 任务产物与 backend spec |

### Status

[OK] **Completed**


## Session 4: desktop 远程客户端模式：零子进程、接上 WS、CSP 通配、human API CORS
<!-- trellis-session: v=2 fp=1a222ac2b05d4334 -->

**Date**: 2026-11-27
**Task**: desktop 远程客户端模式：零子进程、接上 WS、CSP 通配、human API CORS
**Branch**: `main`

### Summary

desktop.json mode/remote_url；远程模式不启动本地进程；Q1 证实 renderer 从未连过 WS 并接上；CSP 按协议通配（header 只能收窄）；新增 human API CORS 修 dev 模式预检。

### Main Changes

## 决策
- B（desktop-remote-client）：`desktop.json` 新增 `mode: local|remote` + `remote_url`；远程模式零子进程（`start()` 在 `resolveBinaries` 之前分叉），`SupervisorStatus` 加 `mode`、状态机加 `stopped→remote` / `remote→stopping`。
- HTTP 写请求 `Authorization: Bearer`，token 从 `wsUrl` 的 `?token=` 取（`shared/urls.ts`），不新开明文通道。
- CSP 用 prd R6 退回方案：Electron 45 实测 `onHeadersReceived` 对 `file://` 会触发，但 Chromium 把 meta 与 header 取**交集**，header 只能收窄不能放宽 → meta `connect-src` 按协议通配，策略常量放 `main/csp.ts` 并用测试锁定 meta === 常量。
- 审查 B1（CORS）真机部分证伪：打包态 `file://` 页不发 Origin 不预检，带 Authorization 的请求直达 handler；dev 态（`localhost:5173`）确实预检且被 chi 回 405 → 新增 `internal/middleware/human_cors.go` + 显式 `r.Options("/*")`。

## 交付
- `13f183b` feat(server): human API CORS（dev 渲染层预检）
- `dfcc3a1` feat(desktop): 远程客户端模式，接上此前未连的 WS，CSP 按协议通配
- `3acab9c` docs: README 桌面应用两种模式与 ZeroTier 示例
- `ba14094` chore(trellis): desktop-remote-client 任务产物与 spec

## 验收
- Q1 证实：HEAD 上 `connectRealtime` 没有调用方，renderer 从未建立过 WS——本任务是「修复 + 新功能」合一。
- 真实二进制 + 隔离 HOME 驱动真实 `Supervisor`：AC1（remote 零子进程、无效 appPath 不被触碰）、AC7（local↔remote 往返：daemon 杀掉/拉起、runtime online、已 remote 时 `restart()` 只发一次）、R1 守卫（remote 无地址被拒 / 手编回退 local）全部通过。
- 质量门：Go gofmt/vet/lint 0、`go test -race` 10 包 ok；desktop tsc 0、vitest 203 passed、build 成功、`NONTICA_ACCEPT=1` 集成 7/7。
- 未真机：renderer 界面手点（dev 容器 Electron SUID sandbox 不可用）、两台 ZeroTier 设备端到端（留父任务 AC）。

## 踩坑
- 两个 `trellis-implement` 子代理并行交付 M1+M2 / M3+M4，各自实现了一份 `tokenFromWsUrl/hostLabel`——共享纯函数应先由主会话落到 `shared/` 再派发。
- chi 对只注册 GET/POST 的路由在中间件链前就把 OPTIONS 回成 405，CORS 中间件必须配显式 `r.Options("/*")`。
- 集成测试「no child process leaks」用 `ps` 匹配参数，与其它命令串在同一 bash 里会匹配到包裹它的 shell 而假失败——集成测试必须单独一条命令跑。
- 真实二进制 harness：`pgrep -f` 匹配到测试进程自身（用 `pgrep -x` + `/proc/<pid>/exe` + `realpathSync`）；`pkill -f` 会 SIGTERM 自身 shell；`it()` 异步注册，顶层 `try/finally` 会在测试体前执行。

## 下一步
- 父任务 `11-26-remote-control` 端到端 AC（两台 ZeroTier 设备：autostart 重启自启、远程模式建任务/取消/插话、断线 5 分钟恢复）需真机验收后归档。


### Git Commits

| Hash | Message |
|------|---------|
| `13f183b` | feat(server): human API CORS（dev 渲染层预检） |
| `dfcc3a1` | feat(desktop): 远程客户端模式，接上此前未连的 WS，CSP 按协议通配 |
| `3acab9c` | docs: README 桌面应用两种模式与 ZeroTier 示例 |
| `ba14094` | chore(trellis): desktop-remote-client 任务产物与 spec |

### Status

[OK] **Completed**

## 2026-11-27 — 修复：点击任务行右侧详情无反应（任务 11-26-electron-ui，M3 回修）

### 根因
- `desktop/src/renderer/src/App.tsx:35` 用 `realtimeStore.getSelectedTaskId()` **直接读 store**（一次性、非响应式）。`selectTask()` 正确更新了 store 并 `bump('task')`，但 `App` 没有订阅这个字段，不重渲染 → `useTask(null)` 永远是空态。`hooks.ts` 里 `useWsState/useLogOpen/useTask…` 齐全，唯独缺 `useSelectedTaskId`。

### 修法
- `store/hooks.ts` 新增 `useSelectedTaskId()`（`useSyncExternalStore`）；`App.tsx` 改用它。
- 新增 `App.test.tsx`：首个 App 级集成测试（mock `window.nontica` + `connectRealtime`，真实 store / `@non/ui` / Provider 栈），覆盖「空态 → 点行 → 详情 → 切换行」。反向验证：回退修复后测试在 `App.test.tsx:133` 失败。

### 教训
- `useSyncExternalStore` 型 store 的字段**在组件里必须经 hook 读**；直接 getter 只能用于事件回调。203 个绿测试漏掉它，是因为没有一个测试跨越「列表 → 详情」这条链路——组件各自的单测再多也补不上接线层。
- 写测试时踩了两个小坑：`IconButton tooltip` 需要 `TooltipProvider`（和 `main.tsx` 同栈）；vitest 不做类型检查，相对路径 `../shared` 写错照样绿，必须跑 `tsc --noEmit` 才暴露。

### 质量门
- `tsc --noEmit` 0 错误；vitest 19 files / **205 passed**（+2）/ 7 skipped。


## Session 5: chat-transcript：消息流按回合归并 + @non/ui 0.6.0 + daemon 上报 user 消息
<!-- trellis-session: v=2 fp=9df9c18247f44b0b -->

**Date**: 2026-11-27
**Task**: chat-transcript：消息流按回合归并 + @non/ui 0.6.0 + daemon 上报 user 消息
**Branch**: `main`

### Summary

任务详情消息流从逐 chunk 堆积改为按回合归并的对话视图。renderer 新增 transcript.ts groupTurns（pairToolCalls 全量后折叠：连续 text/thinking 为一个 assistant 段，tool/user/status/error 硬分隔），MessageStream 按 Turn 渲染 user 气泡 / assistant 段 / 工具行 / 系统行，running 时最后一段带 streaming 光标；steer 输入换 kit ChatComposer。Go 侧 pi.go 在 stdout message_start role=user 处上报 MessageUser（初始 prompt + 被 pi 消费的 steer，协议/DB 零改动）。@non/ui 升到 v0.6.0 并引入 markdown.css。踩坑：(1) kit barrel 顶层 import rehype-highlight → lowlight → highlight.js/lib/core（CJS），pnpm 严格布局下仅作传递依赖时 optimizeDeps.include 解析不到 → 白屏，修法是 pnpm add 成直接依赖；(2) kit .markdown-body pre 的 --code-bg 盖掉 fallback <pre> 的 surface-hover，加 .markdown-body pre.markdown-code 覆盖；(3) kit ChatComposer busy 不拦截 Enter，重复提交由 handleSteer 的 sending 守卫保证；(4) ~/.nontica/desktop.json 的 database_url 中途变空导致 supervisor no-dsn，按 deploy/docker-compose.yml 补回。教训已沉淀到 frontend/component-guidelines 与 backend/quality-guidelines。测试 230 passed / 7 skipped（基线 205），go test -race + golangci-lint 0 issues，真机 AC1–6 全部点验。

### Git Commits

| Hash | Message |
|------|---------|
| `9c63d64` | build(desktop): @non/ui 升级到 v0.6.0 |
| `5707205` | feat(agent): 上报 pi user 消息 |
| `591c7f8` | feat(desktop): 消息流按回合归并 |
| `3423e7c` | feat(desktop): steer 输入换用 ChatComposer |
| `ead429b` | chore(trellis): chat-transcript 消息类型与回合归并 spec |

### Status

[OK] **Completed**


## Session 6: pi-capabilities：agent 指令 / PATCH 端点 / 简报改走 --append-system-prompt
<!-- trellis-session: v=2 fp=9df9c18247f44b0b -->

**Date**: 2026-11-27
**Task**: pi 能力解锁 v1：agent 指令、任务简报修复、安全默认、skills/MCP 预留列
**Branch**: `feat/pi-capabilities`

### Summary

agent 从「裸 pi」变成可配置：迁移 002 加 instruction TEXT 与 skills/mcp/mcp_enabled 预留列；POST/PATCH /api/agents 读写指令，CLI 新增 `agent update` 与 `--instruction[-file]`、`agent list` 加 INSTR 列。daemon 每个任务把 nontica 简报与 agent 指令写成 0600 临时文件，经两个 `--append-system-prompt` 注入 pi（简报在前、指令在后），任务结束 defer 删除；删除了 execenv 的 ensureAgentsFile（仓库自带 AGENTS.md 时简报会被整个挡掉，且非 git 场景根本不写）。pi 固定追加 `--no-approve --no-skills --no-mcp`，不让仓库 .pi/* 与 daemon 用户的 skills/MCP 配置静默生效。范围按用户确认收窄：skills/MCP 只建列不实现，桌面端归任务 C。踩坑：(1) `COALESCE(sqlc.narg(...), col)` 表达不了「置 NULL」，PATCH `runtime_id: ""` 被静默吞掉——trellis-check 在库里实证抓到，修法是每个可清空列配一个 `clear_*` 布尔走 CASE WHEN；(2) sqlc 的 schema 写绝对路径会被再拼到 sqlc.yaml 目录后面，只能用相对目录；(3) 真 pi 在隔离 HOME 下报 provider_auth（凭据在 ~/.pi/agent/models.json 无回退），冒烟时对该进程设 PI_CODING_AGENT_DIR 指回真实目录；(4) `pkill -f '<串>'` 会匹配到执行它的 bash 自身，改 pid 文件。教训已沉淀到 backend spec（database-guidelines「Partial update with clear semantics」、quality-guidelines「Agent instruction & task brief delivery」）。门禁全绿：go build/vet/golangci-lint 0 issues，go test -race 10 包 ok，desktop typecheck + vitest 230 passed；假 pi 捕获 argv 与真 pi 端到端各验一遍，AC1–8 全部点验。

### Git Commits

| Hash | Message |
|------|---------|
| `1875b41` | feat(db): agent 指令列与可清空的部分更新 |
| `df917ef` | feat(server): agent 指令 API 与 PATCH /api/agents/{id} |
| `b83e8a8` | feat(daemon): agent 指令与任务简报经 --append-system-prompt 下发 |
| `6f84c59` | feat(cli): agent update 与 --instruction |
| `a867a3e` | docs: agent 指令 API、CLI 用法与 pi 启动参数 |
| `9c0f013` | chore(trellis): pi-capabilities spec 与任务记录 |

### Status

[OK] **Completed**


## Session 7: pi-auto-discover：--approve + 去 --no-skills；v1.5 父任务 PRD
<!-- trellis-session: v=2 fp=627e8f0383efbb3b -->

**Date**: 2026-11-27
**Task**: pi-auto-discover：--approve + 去 --no-skills；v1.5 父任务 PRD
**Branch**: `main`

### Summary

参考 multica 复盘后定 v1.5 方向；用户决定 pi 一律信任仓库：buildPiArgs 由 --no-approve --no-skills 改为固定 --approve（去掉 --no-skills），--no-extensions --no-mcp 保留（与信任独立，仓库 extensions/MCP 仍不加载），用户级与仓库级 skills 自动发现。同步 TestPiArgs、README 架构段与已知限制、backend spec buildPiArgs 条目、advice.md E 节修订注记。真机验证：一次性 git 仓库放 .agents/skills + .pi/mcp.json（不存在命令），隔离 agent 目录下 system prompt 列出两处 probe skill、无 MCP 报错；模型回复因隔离目录 API key 无效未取到（与 journal provider_auth 现象同源，测试环境限制）。踩坑：(1) golangci-lint 本机未安装，go install v2.15.0 到 GOPATH/bin；main 上既有 2 个 lint 问题——darwin 的 err shadow 已修，runCLI 只被 Linux 测试引用，在 .golangci.yml 按 path+text 精确豁免；(2) pi 会话无 session identity，task.py start 降级，手动 export TRELLIS_CONTEXT_ID 后指针正常；(3) edit 工具跨两个文件混合 edits 会整体失败，需按文件拆分。新建 Trellis 任务 11-27-pi-auto-discover（已实施并提交 b1a0bba）与 11-27-v15-agent-productivity（v1.5 父任务，PRD 含 A 任务附件 / B agent 配置页 / C 可观测性 / D worktree 保留 四个子任务映射，子任务目录尚未创建）。门禁：go build/vet、go test 10 包 ok、golangci-lint 0 issues、GOOS=linux build ok。

### Git Commits

| Hash | Message |
|------|---------|
| `b1a0bba` | feat(agent): pi 启动参数改为 --approve 自动发现 skills |

### Status

[OK] **Completed**


## Session 8: no-worktree：删除 execenv，任务一律在 cwd 原地执行
<!-- trellis-session: v=2 fp=6a21da4442c5ab4e -->

**Date**: 2026-11-28
**Task**: no-worktree：删除 execenv，任务一律在 cwd 原地执行
**Branch**: `main`

### Summary

用户反悔：worktree 交给用户和 agent 自己控制，应用不控制（方案 1）。删除 internal/execenv 整包（git cwd 自动 worktree + 结束时删 worktree/分支）；daemon.handleTask 直接以 task.Cwd 为执行目录，空 cwd 以 agent_error 失败。workspaces_root 只剩 outbox / 日志用途（键名不动）；task.work_dir 全链路保留、语义改为「实际执行目录」；桌面端详情页标签 work_dir → 执行目录。README 架构图 / 目录说明 / 配置表 / 已知限制、backend spec 新增 §Execution directory。Trellis：11-27-worktree-retention 用 task.py rename 改为 11-27-no-worktree（自动更新父任务 children 与会话指针），PRD 重写并记录决策反转；v1.5 父任务 PRD Task Map 跟随、AC5 勾选。真机验收：真实 server + daemon + 假 pi（bash 脚本，读 stdin 一行、吐合法 RPC 事件），cwd 为 git 仓库 → pi 的 cwd 即仓库、改动直接出现在主 checkout、无 nontica/* 分支与额外 worktree、任务 completed、work_dir = cwd。踩坑：(1) 假 pi 第一版用 cat > file 读 stdin 到 EOF，但 RPC 模式 stdin 保持打开 → pi 卡住、任务停在 running，被 kill 后判 cleanup_unconfirmed；改 head -n 1。(2) 写 fakepi heredoc 时顺手在仓库根留了 AGENT_WROTE_THIS.txt，提交前 git status 发现并删除。(3) 并发同仓库任务会互相干扰是接受的成本，README 已明示。门禁：gofmt、go build/vet、go test 9 包 ok、golangci-lint 0 issues、GOOS=linux build、CGO_ENABLED=0 darwin/windows vet ok；desktop tsc 0 错、vitest 230 passed。

### Git Commits

| Hash | Message |
|------|---------|
| `c4c5707` | chore(task): archive 11-27-no-worktree |

### Status

[OK] **Completed**


## Session 9: Agent 继承 Pi 用户级 MCP 配置（mcp_inherit_pi）
<!-- trellis-session: v=2 fp=e9b88cd12bc73675 -->

**Date**: 2026-11-29
**Task**: Agent 继承 Pi 用户级 MCP 配置（mcp_inherit_pi）
**Branch**: `main`

### Summary

为 agent 新增 mcp_inherit_pi 布尔列（迁移 006，默认关）。开启且无已启用的自定义 MCP 服务器时，daemon 启动 pi 省略 --no-mcp，pi 自动加载 runtime 用户 ~/.pi/agent/mcp.json 与受信任任务目录 .pi/mcp.json（exposure 按各条目声明，nontica 不读取不过滤）；自定义服务器仍走 -e builtin:mcp -e <生成扩展> 通道，两种模式可共存。buildPiArgs 改为三分支（--no-mcp / 无标志 / -e），ExecOptions 新增 InheritPiMCP，ClaimedTask 新增 agent_mcp_inherit_pi；API POST/PATCH mcp_inherit_pi（PATCH 指针语义），CLI --mcp-inherit-pi / --mcp-inherit-pi-disabled，agent list MCP 列显示 继承 / N+继承；桌面端 Agent 协议类型、MCPInheritSwitch（启用 MCP 之下）、列表徽标、diff-only PATCH。README 三处、backend quality-guidelines（ExecOptions 块、buildPiArgs 顺序修正为 skill 在 model 之前、继承条目）、frontend component-guidelines 同步更新。

### Main Changes

- pkg/db/migrations/006_agent_inherit_pi_mcp.{up,down}.sql; pkg/db/queries/agent.sql + generated; internal/agent/{agent,pi,pi_test}.go; internal/protocol/messages.go; internal/daemon/{daemon,mcp_extension}.go; internal/handler/{agent,agent_test,daemon,handler}.go; cmd/nontica/{agent,agent_test,task}.go; desktop/src/shared/protocol.ts, api/client.ts, features/agents/{AgentCapabilities,AgentDialog,AgentsPage}.tsx + tests, 5 个 fixture; README.md; .trellis/spec/backend/quality-guidelines.md; .trellis/spec/frontend/component-guidelines.md

### Git Commits

| Hash | Message |
|------|---------|
| `d128c0d` | feat(agent): inherit Pi MCP — per-agent flag drops --no-mcp so pi loads the runtime user's mcp.json |

### Testing

- [OK] go test -race ./... 217 通过 / 14 包；go vet + golangci-lint（仅 5 条预存 shadow）；迁移 006 up→down→up 实测；pnpm tsc --noEmit 0 错误；vitest 405 通过 / 35 文件；reviewer 子代理 AC1–AC7 逐条核对，无 CRITICAL

### Status

[OK] **Completed**

### Next Steps

- 未做：继承服务器的过滤/改名/exposure 覆盖（方案 C：解析 mcp.json 转译为生成扩展）、daemon 级全局开关、OAuth 凭据管理。后续若要让继承服务器也直出工具，需在 agent 配置里允许 exposure 覆盖。


## Session 10: 工作区默认 Agent（Nino）：system_key 身份 + 幂等 bootstrap + 桌面端标识/默认选中
<!-- trellis-session: v=2 fp=a07eb845875ffeb9 -->

**Date**: 2026-11-29
**Task**: 工作区默认 Agent（Nino）：system_key 身份 + 幂等 bootstrap + 桌面端标识/默认选中
**Branch**: `main`

### Summary

参考 multica Mika：agent.system_key 身份列（迁移 007，部分唯一索引，回填最早一条 default），Nino 由服务端常量定义并经 POST /api/agents/nino 幂等 bootstrap；resolveAgent 改按 key 懒创建；DELETE 409 / 改名 400；ListAgents 置顶；CLI KEY 列；desktop 协议 system_key、ws 快照后 bootstrap、Agents 页置顶+工作区 badge、编辑器 name 只读、新建任务/issue 默认选中 Nino（NO_AGENT 哨兵迁到 features/agent-select.ts 以便可切回不指定）；spec 四处 + README 同步。

### Git Commits

| Hash | Message |
|------|---------|
| `2ab53d9` | feat(agent): workspace agent — system_key identity, idempotent bootstrap, Nino pinned first |

### Status

[OK] **Completed**


## Session 11: workspace / project 概念落地：派生 cwd、作用域 API/WS、桌面端切换与项目页
<!-- trellis-session: v=2 fp=43498e22cd19bc33 -->

**Date**: 2026-11-30
**Task**: workspace / project 概念落地：派生 cwd、作用域 API/WS、桌面端切换与项目页
**Branch**: `main`

### Summary

引入 workspace（命名空间）与 project（root_path + 默认 agent + 指令/上下文文件）；task.cwd 改为 project 派生快照，human API 与 UI WebSocket 全部按 workspace 作用域化，daemon 注入 project 级指令与上下文文件；CLI 与桌面端补齐切换器 / 引导页 / 项目页

### Main Changes

- 迁移 008 + sqlc：workspace / project，task.issue.agent 挂 workspace，task.issue 挂 project（CASCADE），default_agent 同 workspace 触发器
- 服务端：/api/workspaces/{wid} 路由 + RequireWorkspace；跨 workspace 404；删除守卫 409；WS 按 wid 广播；旧顶层路由 404 墓碑
- daemon：project 指令第三段注入、上下文文件合并（task 覆盖 project）、StartTask 前 os.Stat(root_path)
- CLI：根 --workspace / NONTICA_WORKSPACE、workspace + project 子命令、task create --project、移除 --cwd
- 桌面端：WorkspaceSwitcher / OnboardingPage / 项目页 / ProjectSelect；store 按 workspace 对账 projects

### Git Commits

| Hash | Message |
|------|---------|
| `cfbfb42` | feat(workspace): workspace/project entities, derived cwd, workspace-scoped API and WS |
| `d3aac58` | feat(workspace): CLI workspace/project commands, desktop switcher & project UI, project-level injection |

### Testing

- [OK] Go：go vet + golangci-lint 0 issues；go test -race 全部 10 包通过；CGO_ENABLED=0 darwin/windows vet 通过
- [OK] 桌面端：tsc 0 错误；vitest 36 文件 461 通过（新增 ProjectDialog 8 例、App 引导/自动选中/不可达 4 例、client 空 body 2 例）
- [OK] e2e：临时 server 上验证无 workspace 报错、重复 409、单 workspace 自动选中、派生 cwd、懒 Nino、活跃任务删除 409、旧路由 404

### Status

[OK] **Completed**

### Next Steps

- reviewer 子代理在 30 分钟硬限内未出正式报告但实证了两个真 bug（编辑 project 清空 context_files；server 不可达误显示引导页），已修复并补测试；后续 reviewer 任务需收紧范围
- PRD W6 可选项 pathExists 提示未做（ProjectDialog 不感知 supervisor mode），如需再做
- 回到 11-29-agent-chat：按「conversation 属于 project」重写 PRD D3/D4/Q7，再规划实施
- 本机环境：bili index.db 完整性告警（备份并移走 index.db{,-wal,-shm} 后重启）；桌面 daemon 的 pi 路径 ~/.nvm/versions/node/v24.11.1/bin/pi 不存在；8080 仍跑旧 server 二进制


## Session 12: agent-chat：项目内多轮对话（conversation）
<!-- trellis-session: v=2 fp=5c92faac3e95299d -->

**Date**: 2026-11-30
**Task**: agent-chat：项目内多轮对话（conversation）
**Branch**: `main`

### Summary

conversation 实体：每轮 = task（agent/cwd 固定、共享 pi session），server/daemon/desktop/CLI 全链路落地并 e2e 验证

### Main Changes

- migration 009 + conversation.sql + ListTasks hide_conversations
- internal/handler/conversation.go + ui:conversation + sweeper/orphan touch
- daemon human_token / sessionPathFor / ExtensionPaths / issue-tools 扩展
- desktop conversations store + 4 个组件 + ws 补订阅 + 重连重拉
- CLI conversation 子命令 + task list --all
- README / spec 更新

### Git Commits

| Hash | Message |
|------|---------|
| `34a0474` | feat(conversation): multi-turn agent chat inside a project |

### Testing

- [OK] go test -race ./... 277 passed
- [OK] desktop tsc + vitest 470 passed
- [OK] e2e：两轮记忆、create_issue/run_issue、三个 409

### Status

[OK] **Completed**

### Next Steps

- 对话列表加 ProjectSelect 筛选 + 改名 / 归档入口（check NIT #10）
- run_issue 与对话轮次并发是设计行为，观察是否需要串行化
- 考虑 ConversationList / NewConversationDialog 单测


## Session 13: project-less conversations (workspace chat)
<!-- trellis-session: v=2 fp=3f355e91400ef24b -->

**Date**: 2026-11-30
**Task**: project-less conversations (workspace chat)
**Branch**: `main`

### Summary

Conversations without a project (workspace level): nullable project_id + trigger NULL bypasses (migration 010), server-derived workspace cwd, daemon MkdirAll + projectless brief/tools, desktop dialog option + badges, CLI; README/specs updated; e2e verified on the desktop app.

### Main Changes

- migration 010 + sqlc (CreateTask narg project_id)
- internal/handler: CreateConversation/SendMessage project-less paths, paths.go workspaceCwd, resolveAgentForTask(*db.Project)
- internal/daemon: MkdirAll for project-less turns, projectless brief variants, create_issue block only with a project
- desktop: project_id string|null, NewConversationDialog 工作区对话 option, badges
- cmd/nontica: conversation create without --project, list '-' column

### Git Commits

| Hash | Message |
|------|---------|
| `3d4a809` | feat(conversation): nullable project_id, workspace cwd for project-less turns |
| `8dd49c0` | feat(daemon): project-less conversation turns — create the workspace dir, brief and tools without create_issue |
| `84efc85` | chore(daemon): tagged switch in the project-less cwd test (staticcheck QF1002) |
| `892b83d` | feat(desktop): project-less (workspace-level) conversations |
| `9b15661` | feat(cli): conversation create without --project (workspace level); list shows - for project-less rows |
| `c12301c` | feat(conversation): project-less conversations — docs, specs, review fixes, tests |

### Testing

- [OK] go test -race ./... 10 packages ok; golangci-lint clean; desktop tsc 0 errors, vitest 481 passed; live e2e on the desktop app

### Status

[OK] **Completed**

### Next Steps

- pre-existing flaky TestClaimTasksForRuntimes_RespectsAgentCap (created_at tie) — add a tie-breaker to ClaimNextTask or distinct timestamps in the test
- workspacesRoot() falls back to a relative path without HOME while the daemon errors — align if it ever matters


## Session 14: 对话重放截断修复：tail 优先 + 游标续拉
<!-- trellis-session: v=2 fp=1e30914cfdda6fec -->

**Date**: 2026-11-30
**Task**: 对话重放截断修复：tail 优先 + 游标续拉
**Branch**: `main`

### Summary

修复对话重放截断（tail 优先 + 游标续拉）：服务端 ConversationMessages 装填方向翻转为最新优先，前端 ConversationView 增加「加载更早消息」向上分页（refetch 不丢已加载旧历史），CLI show 自动循环续拉。同 commit 内顺带修复 ui:conversation envelope 缺失（裸 DTO 上 wire 导致 desktop store 静默抛错）。

### Main Changes

- pkg/db/queries：ListConversationTasksDesc + ListTaskMessagesDesc（sqlc.narg('after_seq')::int4 避免 42P08）
- internal/handler/conversation.go：tail 优先装填（多拉一行判截断、按位置定位游标 task、buf 反转成正序输出）
- internal/handler/notifier.go：NotifyConversationUpserted 包 UIConversationPayload envelope + ui_ws_test 帧形测试
- desktop：replay-pages.ts（mergeTasks/mergeMessages/olderCursor 纯函数）+ ConversationView 分页状态/按钮/refetch merge
- cmd/nontica conversation show：truncated 循环续拉、页倒序打印
- spec：database-guidelines 重放段重写（tail 语义）、state-management replay 段重写（分页/merge 语义）、type-safety/quality/cross-layer 增补 envelope 纪律

### Testing

- [OK] go build/vet/golangci-lint 0 issues；cross-OS vet OK
- [OK] go test -race ./... 10 packages ok（DB @5433）
- [OK] desktop tsc 0 errors；vitest 494 passed（新增 replay-pages + ConversationView 分页 4 用例）
- [OK] make sqlc 重生成无漂移（纯新增）
- [OK] CLI e2e（真实 pi daemon）：5425 行 / 26 轮长会话 show 输出 = DB 行数 5425，顺序旧→新，无截断提示

### Status

[OK] **Completed**（已验收并归档）


### Git Commits

| Hash | Message |
|------|---------|
| `03a42e1` | fix(conversation): tail-first replay pages older history |

### Status

[OK] **Completed**


## Session 16: 简化任务列表 UI：StatusDot + 单列轻量列表
<!-- trellis-session: v=2 fp=75a242c14ef12940 -->

**Date**: 2026-11-30
**Task**: 简化任务列表 UI：StatusDot + 单列轻量列表
**Branch**: `feat/agent-inherit-pi-resources`

### Summary

把侧栏任务列表从 4 列 DataTable（状态/任务/Agent/创建时间）改为单列轻量列表：每行 = 行首 StatusDot（taskStatusView 驱动）+ 单行截断的任务摘要；状态文字/Agent/#attempt/创建时间收进行 title 悬停提示；选中态由行自带 aria-current + bg-accent-soft text-accent，删除 index.css 的 tr:has(button[data-task-selected]) 高亮 hack。新增 TaskList.test.tsx（7 用例，突变验证有效），tsc 0 错误、508 测试通过。spec：component-guidelines 新增 Light sidebar lists 约定并修正 Master-detail 段过时的 SelectCell 引用。注意：提交落在 feat/agent-inherit-pi-resources 分支（会话中途从 main 切换）。

### Git Commits

| Hash | Message |
|------|---------|
| `31b1d83` | feat(tasks): simplify task list to a single-column light list |

### Status

[OK] **Completed**


## Session 17: Agent 继承 Pi 扩展/Hook 与 MCP 继承缺陷修复
<!-- trellis-session: v=2 fp=dac22d3a5585ae23 -->

**Date**: 2026-11-30
**Task**: Agent 继承 Pi 扩展/Hook 与 MCP 继承缺陷修复
**Branch**: `feat/agent-inherit-pi-resources`

### Summary

为 Agent 新增 per-agent 开关 extensions_inherit_pi（默认关）：开启后 daemon 启动 pi 不再传 --no-extensions，从而加载 runtime 用户的 ~/.pi/agent/extensions、任务目录 .pi/extensions、settings packages、内置扩展与 extension 实现的 hooks。同时修复 11-29 的 mcp_inherit_pi 缺陷：--no-extensions 连 builtin:mcp 一起禁用，继承 MCP 从未真正可用；现在该分支显式追加 -e builtin:mcp。全链路 migration 011 → sqlc → handler → ClaimedTask → daemon → buildPiArgs → CLI → Desktop，README/spec 同步。根因发现：Pi 1.7.0 resource-loader.js 在 --no-extensions 下只加载显式 -e 列表，内置扩展也不自动启用。

### Main Changes

- internal/agent/pi.go buildPiArgs：--no-extensions 改为条件传入（!InheritPiExtensions）；MCP 四分支规则：MCPExtensionPath → -e builtin:mcp -e <path>；InheritPiMCP 且未继承扩展 → -e builtin:mcp；两者都继承 → 不加 MCP flag；否则 --no-mcp。TestPiArgs 13 子用例。
- pkg/db：migration 011_agent_extensions_inherit_pi（BOOLEAN NOT NULL DEFAULT false）+ agent.sql CreateAgent/UpdateAgent（COALESCE narg 指针规则）+ sqlc 重新生成。
- handler/protocol/daemon：POST/PATCH /api/agents 接受 extensions_inherit_pi（PATCH *bool 指针规则）；ClaimedTask.agent_extensions_inherit_pi（omitempty，旧 daemon 忽略）；ExecOptions.InheritPiExtensions。
- CLI：agent create/update --extensions-inherit-pi / --extensions-inherit-pi-disabled（互斥校验）；agent list 新增 EXT 列（- / 继承）。
- Desktop：Agent.extensions_inherit_pi、ExtensionsInheritSwitch「继承 Pi 扩展」（含风险提示）、AgentDialog diff-only PATCH、AgentsPage badge；10 个测试 fixture 补字段；新增 5 个测试。
- 文档/spec：README argv 规则；backend quality-guidelines 新增 Pi extension inheritance 条目并修正 MCP 继承真实行为（此前描述与代码不符）；database-guidelines 补 011；frontend component-guidelines 补第三 gate。

### Git Commits

| Hash | Message |
|------|---------|
| `b849234` | feat(agent): inherit Pi extensions per agent and fix MCP inheritance |
| `1680133` | chore(task): archive 11-30-agent-inherit-pi-resources |

### Testing

- [OK] 真实 Pi 1.7.0 实证（--mode rpc + get_commands）：A 全 false → 无 mcp/用户扩展命令（23）；B/F mcp_inherit_pi → mcp 存在（24）；C/E 两者 true → mcp + cache/btw/acp（39）；D 仅 extensions → 无 mcp、有用户扩展（38）；G 两者 true + 自定义 servers → 与 E 完全一致（mergePaths 去重）。
- [OK] go build/vet/golangci-lint 全绿；go test -race ./... 带 DATABASE_URL（dev 库已应用 011）10 packages ok，TestAgentExtensionsInheritPiAPI 真实通过；darwin/windows 交叉 vet 通过。
- [OK] desktop tsc 0 error、vitest 41 files / 513 passed、build OK；暂存树独立导出后再次验证 build/vet/tsc/TestPiArgs 以保证拆 hunk 提交自洽。
- [OK] trellis-check（reviewer）独立复核 Pi 源码与实证行 → PASS；发现并修复 spec 条目拼接错误（M1）与 CLI 互斥校验顺序（m1）。

### Status

[OK] **Completed**

### Next Steps

- 合并 feat/agent-inherit-pi-resources 到 main（当前含本任务 + 11-30-simplify-task-list-ui 两个任务）。
- 需要继承扩展/MCP 的 Agent 在 Desktop 或 CLI 中显式开启；默认关闭，现有 Agent 行为不变。


## Session 18: 任务详情消息流不回放历史修复：选中任务时发 ui:subscribe
<!-- trellis-session: v=2 fp=9ce0d961653028db -->

**Date**: 2026-11-30
**Task**: 任务详情消息流不回放历史修复：选中任务时发 ui:subscribe
**Branch**: `feat/agent-inherit-pi-resources`

### Summary

修复桌面端任务详情消息流为空：selectTask 只改 selectedTaskId、从不发 ui:subscribe，历史回放只在 WS 收到 ui:snapshot 时才对当时选中的任务触发，启动后点开任意已完成任务永远「暂无消息」（DB 79,560 行完好，纯前端从未请求；直播正常是因为 ui:messages 走 BroadcastToWorkspace 不依赖订阅）。缺陷自 6853371 起存在，hook-guidelines.md 早已要求「from the effect that tracks selection 调 client.subscribe」但从未实现、500+ 绿测未察觉。修法 A：App.tsx 新增 [selectedTaskId] effect → client.subscribe(id, lastSeq)；ws.ts 记录 subscribedTaskId，snapshot 分支回放 subscribedTaskId ?? getSelectedTaskId() 覆盖启动竞态。否决了让 ws client 自己监听 store bump（多一个 StrictMode listener、ws.test 精确帧数断言要重排）。新增 ws.test 2 用例 + App.test 1 用例，突变验证双向前置确认；暂存区版本独立跑测试证明 hunk 拆分精确。提交隔离：用 git apply --cached 只暂存本任务 hunk，App.tsx/App.test.tsx 里 workspace 选中修复的 2 块 hunk 留在工作区待单独提交。spec：hook-guidelines 标记已实现；state-management 重写 Reconnect 段 + 新增「规范无 wiring 测试 = 等着被违反」。check nit N1（对话页 turn 回放会覆写 subscribedTaskId，影响极小）记入 task notes 留后续。AC1 的 GUI 路径待用户真机复核。

### Git Commits

| Hash | Message |
|------|---------|
| `957fe0b` | fix(desktop): subscribe the selected task's transcript on selection |

### Status

[OK] **Completed**


## Session 19: 任务详情消息流回放修复 + Trellis 适配入库 + activity-rollup 收尾合并
<!-- trellis-session: v=2 fp=687f8b67b067e497 -->

**Date**: 2026-11-30
**Task**: 任务详情消息流回放修复 + Trellis 适配入库 + activity-rollup 收尾合并
**Branch**: `main`

### Summary

一次会话三线收尾：①修复任务详情消息流为空（selectTask 从不发 ui:subscribe，回放只在 snapshot 时触发）——App.tsx [selectedTaskId] effect 调 client.subscribe(id, lastSeq)，ws.ts 记 subscribedTaskId 供重连回放，突变验证双向确认，957fe0b；②修正 .gitignore 对 Trellis 平台适配的误忽略（/.pi/ /.agents/ 删掉，只留 workspace.json），删除 trellis init 的根目录残留拷贝（pi 只读 .pi/），.template-hashes.json 剔除 30 条运行时垃圾条目，107 文件入库，fca2087；③activity-rollup-result-split 任务收尾：round-layout/ActivityRollup/TaskTranscriptView 全链路已实现未提交，独立验证 tsc 0 错 + 516 测试全绿后拆两个 commit 提交（440971b 活动聚合本体 + 0c23b0c workspace 选中修复遗留 hunk），fast-forward 合回 main 并推送。剩余：electron.vite.config.ts（dev 端口 5173）按约定留在工作区未提交；activity-rollup 的 5.2 真机点验转人工清单待用户复核。

### Git Commits

| Hash | Message |
|------|---------|
| `957fe0b` | fix(desktop): subscribe the selected task's transcript on selection |
| `fca2087` | chore: track Trellis platform adapters, ignore Pi workspace files |
| `440971b` | feat(tasks): fold agent process into an activity rollup, split the result as markdown |
| `0c23b0c` | fix(desktop): keep the persisted workspace selection across the list effect re-run |

### Status

[OK] **Completed**


## Session 20: 冷启动已持久化 workspace 初始化修复（acp_delegate worker/reviewer 流水线）
<!-- trellis-session: v=2 fp=coldstart-ws-init-1201 -->

**Date**: 2026-12-01
**Task**: 修复冷启动时已持久化的 workspace 选中态未初始化（无 socket、HTTP client 无 workspace）
**Branch**: `main`

### Summary

用户报告：重启应用后顶栏下拉无选中态、任务列表有「工作」数据但其他页面提示「未选择 workspace」、重选「工作」无反应、选「个人」后恢复。排查确认持久化 id 有效（leveldb + DB 双核实），根因三条叠加：①App.tsx 把 status 订阅 / handleSnapshot / HTTP client 对齐全绑在 `[workspaceId]` effect 上，持久化 id 有效时该 effect 只在 mount 跑一次且此时 status 未到，`getApi().workspaceId` 整个会话保持 null；②`getCurrentWorkspace` 只盯 `currentWorkspace` revision，列表到达后缓存 null 不失效 → 无标签、无勾选、同 id early-return 不重渲染；③`connectRealtime` 对每个 `running` 推送都 `serverChanged()`，握手上踢 socket（日志 7–9ms 抖动）。修法：App.tsx 拆为 Effect C（`[status?.httpUrl]`：getStatus→sync、唯一 onStatus 订阅、handleSnapshot、HTTP 对齐、onRealtimeRedial）+ Effect B（`[workspaceId]`：纯 socket 生命周期）；store `getSnapshot` 支持多 kind、`getCurrentWorkspace` 双 revision；ws.ts status 监听边沿触发 + 显式 `requestRealtimeRedial()` 通道（remote 模式「重新连接」走它，因 supervisor 只重发同 state）。全程按全局 AGENTS.md 用 acp_delegate：worker 实施（343K tokens），reviewer 独立审查（439K tokens）给出 3 个 SHOULD-FIX——S1 本地模式 restart 会双重重拨（加 `mode === 'remote'` 门控 + 新增守卫测试，突变验证通过）；S2 PRD 根因「effect 一次都不运行」机制不准确（突变验证：旧 App.tsx 上 connectRealtime 断言仍过，只有 getApi 对齐断言失败）——已修正 PRD 与测试注释；S3 `closedRef` 跨 effect 耦合（移出 `connectForWorkspace`，只留异步路径）。最终 tsc 0 错、523 passed / 7 skipped。提交 9366193，归档 e38ff21。electron.vite.config.ts 按约定留工作区。

### Git Commits

| Hash | Message |
|------|---------|
| `9366193` | fix(desktop): initialise the persisted workspace on a cold start |
| `e38ff21` | chore(task): archive 12-01-cold-start-persisted-workspace-init |

### Status

[OK] **Completed**（真机复核 Step 7 转用户）


## Session 21: Chat follow-up suggestions (Multica port)
<!-- trellis-session: v=2 fp=53a67095ec6ada1b -->

**Date**: 2026-12-01
**Task**: Chat follow-up suggestions (Multica port)
**Branch**: `feat/chat-followup-suggestions`

### Summary

Ported Multica's chat quick actions as follow-up suggestions: per-agent opt-in switch (claim-time read, migration 012), daemon-side one-off pi run after each completed conversation turn (no session/tools/MCP, thinking off, 60s bound, silent failures), two daemon endpoints (context excerpt + validated latest-wins storage with ui:followup_suggestions broadcast), replay carriage, and desktop pills with pending skeleton and agent-dialog switch. Reviewer's four pre-merge findings fixed (argv hard-off, timeouts, null list 400, balanced-block parser + 0.85 near-dup). Gates green: go build/vet/lint, go test -race, desktop 551 tests, tsc. Spec docs updated (backend quality/database, frontend state/component/type-safety). Known follow-ups: regenerate 换一批 deferred by design; one-off token usage logged not accounted; manual e2e proof pending (enable flag, send message, expect pills within 60s).

### Git Commits

| Hash | Message |
|------|---------|
| `315d7de` | feat(db): add followup_suggestions agent flag and task storage |
| `8eab8c2` | feat(server): followup context and suggestions daemon endpoints |
| `487e513` | feat(daemon): one-off follow-up suggestion generation |
| `30bcd98` | feat(desktop): follow-up suggestion pills under completed turns |
| `c8b6f0f` | docs(spec): follow-up suggestion contracts |
| `8ae814a` | chore(task): chat-followup-suggestions planning and progress |

### Status

[OK] **Completed**


## Session 22: Server cloud deploy: docker compose prod stack + make deploy
<!-- trellis-session: v=2 fp=b5917cf8be6c3733 -->

**Date**: 2026-12-01
**Task**: Server cloud deploy: docker compose prod stack + make deploy
**Branch**: `main`

### Summary

Shipped nontica to the Debian cloud host as a 3-container compose stack (postgres:17-alpine no host port / migrate oneshot gate / server) behind the co-hosted ERP Caddy. make deploy = cross-compile → rsync → compose up → Caddy marker-section sync + reload → server-side health check (~5 s on redeploy). Verified AC1-AC3, AC5, AC6, AC2; AC7 partial (server restart → daemon auto-reconnect). Design pivots recorded in design.md §1.a: loopback publish 172.17.0.1/127.0.0.1 is unreachable from a sibling compose (docker0 linkdown + Docker 28+ per-network hairpin), so server joins non-erp-prod_default as external network and Caddy proxies nontica-server-1:8080 by name; verify_health runs on the server because the dev box's transparent proxy fake-ip DNS makes every local curl lie. Gotchas captured in backend/deployment-guidelines.md: bash $var（ UTF-8 unbound-variable bug, postgres:17-alpine missing from CN mirror (docker save multi-arch manifest from Apple Silicon), PI_CODING_AGENT_DIR must be an absolute path for isolated-HOME pi e2e. Domain nontica.nondirectional.bond (LE cert), server root@47.113.180.54, 1.6G RAM, ERP cohost.

### Git Commits

| Hash | Message |
|------|---------|
| `5199b63` | feat(deploy): docker compose prod stack + one-command deploy |

### Status

[OK] **Completed**


## Session 23: Prod deploy follow-ups: daemon on 4090D, desktop remote-mode fixes
<!-- trellis-session: v=2 fp=f8170d8e003b4707 -->

**Date**: 2026-12-01
**Task**: Prod deploy follow-ups: daemon on 4090D, desktop remote-mode fixes
**Branch**: `main`

### Summary

Deployed the daemon to 4090D (non@10.100.1.32): cross-built nontica linux/amd64 to ~/.local/bin, ~/.nontica/config.yaml (prod daemon_token + human_token, absolute pi_executable because the systemd user unit freezes PATH at enable time, device_name 4090D), nontica daemon autostart enable+start inside an nvm login shell; runtime shows online (pi 1.7.0, 17 models). Then chased 'desktop cannot reach the prod server' for too long in the wrong direction (SNI/ClientHello/ICP filtering theories — all wrong; curl-LibreSSL RSTs on that SNI are real but irrelevant to Electron/Go). Real causes were three software bugs, all fixed and deployed: (1) GET /api/health was mounted outside HumanCORS so the dev-mode renderer's cross-origin read got no ACAO and the probe said unreachable; (2) the connection probe still called GET /api/runtimes, a 404 tombstone since 11-29, so a valid token read as unreachable — now GET /api/workspaces; (3) supervisor.saveConfig left a local→remote hybrid state, the list effect never retried a failed fetch, and the persisted workspace id was not scoped per server — a 404 socket loop. Lesson captured in spec (backend quality §CORS, frontend state-management): when Chromium cannot connect but curl/openssl/node can, suspect CORS/path first. Deploy artifacts: make deploy ~5s; prod at https://nontica.nondirectional.bond (LE cert). Open: 4090D's office network intermittently RSTs *.nondirectional.bond TLS (needs on-site check / ZT fallback), deploy-e2e test workspace still in the prod DB.

### Git Commits

| Hash | Message |
|------|---------|
| `d53b547` | fix: desktop remote-mode connection probe against the prod server |
| `bec4a6e` | fix(desktop): survive a local→remote switch without a reload |

### Status

[OK] **Completed**


## Session 24: Prod conversation fixes: row-less failed turns, workspaces root for a remote runtime
<!-- trellis-session: v=2 fp=db9d4dfd0640023c -->

**Date**: 2026-12-01
**Task**: Prod conversation fixes: row-less failed turns, workspaces root for a remote runtime
**Branch**: `main`

### Summary

Two 'send a message and it vanishes / fails' reports against the prod server, both data+code: (1) a turn that fails before its first transcript row (daemon os.Stat on project.root_path fails before pi starts) was skipped by both the replay and ConversationView — now replayed with prompt/failure_reason/error and rendered as bubble + failure note (8a76688); mergeTasks must spread the turn or the metadata is lost across pages. (2) projectless turns derive cwd on the SERVER (paths.go), and the container's HOME=/root gave /root/.nontica/workspaces/<id> which the 4090D daemon cannot create — NONTICA_WORKSPACES_ROOT now flows through .env/compose/setup-remote and points at the runtime daemon's ~/.nontica/workspaces (0152815); single-runtime only, daemon-side derivation is the follow-up. Also PATCHed e2e-project root_path to /home/non/Projects/nontica and verified a real pi turn completes on 4090D (projectless probe: '在线，探测收到 ✅'). Lessons: server-derived paths assume co-location; test helpers that finish a turn (send()) hide claim ordering; the replay response is oldest-first.

### Git Commits

| Hash | Message |
|------|---------|
| `8a76688` | fix(conversation): keep row-less failed turns in the replay and the view |
| `0152815` | fix(deploy): NONTICA_WORKSPACES_ROOT for the prod server |

### Status

[OK] **Completed**


## Session 25: Drop the agent_start running status row from the transcript
<!-- trellis-session: v=2 fp=206276ab6a63526d -->

**Date**: 2026-12-02
**Task**: Drop the agent_start running status row from the transcript
**Branch**: `main`

### Summary

Fixed the meaningless「执行过程 · 共 1 条 / running」block rendered above every tool-less reply. Root cause: pi.go forwarded a status row on agent_start and, in a round without tools, all reply text goes to result (D4) so that row was the round's only activity. Backend: agent_start is now silent (the idle watchdog refreshes lastActivity per parsed record, never depended on the row); TestPiAgentStartForwardsNoMessage source-guards the branch. Frontend: status rows are an empty round's fallback in round-layout.ts — dropped once the round has any other activity OR a non-empty result; keyed on both because a tool-less reply is result, not an activity (the first design keyed on activities only and would not have fixed the screenshot). Legacy persisted rows vanish at render time, no DB migration. Windowing test fixture switched to alternating thinking/text rows (consecutive thinking deltas merge). Lesson: the pre-existing round-layout test at :155 encoded the opposite assumption (status as an ordinary activity next to a reply); when a fix's rule conflicts with an existing test, check whether the test's input shape is the bug's own shape before preserving it.

### Git Commits

| Hash | Message |
|------|---------|
| `f24fe0e` | fix(transcript): drop the meaningless「执行过程 · 共 1 条 / running」block |

### Status

[OK] **Completed**

## Session 26: Group consecutive same-tool calls into one expandable transcript row
<!-- trellis-session: v=2 fp=group-consecutive-tool-calls-1202 -->

**Date**: 2026-12-02
**Task**: 合并连续命令执行为一行（可展开）
**Branch**: `main`

### Summary

「执行过程」列表里 agent 连续执行的多条命令（bash ls → bash rg → bash cat）每条各占一行，淹没思考 / 中间结论。纯渲染层修复：`round-layout.ts` 在 fold 末尾、status 丢弃**之后**调用新的 `groupConsecutiveTools()`，把连续 ≥2 个同名 tool activity 折成一个 `tool_group { id, tool, tools }`（1 个仍为 `tool`，不显示 ×1；text / thinking / status / 不同工具名都是分隔符；按工具名分组是因为「read ×5」比「工具 ×5」信息量大；所有工具一视同仁）。`ActivityRollup.tsx` 新增 `ToolGroupRow`：非受控 Disclosure，summary = 图标 + 工具名 + `×N` Badge + 去前缀的成员概要 ` · ` 串联截 60，组级徽标汇总 已截断 / 无结果；有成员 `result === null` 时默认展开；展开后是嵌套 `<ol>` 里的成员 `ActivityRow`，保留各自的 INPUT/OUTPUT。窗口和「共 N 条」按组计数。决策：先丢 status 再分组（残留 status 不能切断分组）；组跑完**不**自动收起（非受控 `defaultOpen` 只在挂载时生效，强制收起会打断正在读输出的用户）。

Lessons: (1) reviewer 抓到的真 bug——tool 行 id 原为 `use.id ?? result.id`，但 pi 允许 `tool_result` 先于 `tool_use` 到达（`pairToolCalls` 按 `call_id` 无序配对），id 随到达顺序翻转 → 组的 React key 变 → `<li>` 重挂载 → 用户手动展开/收起状态在流式中丢失。修复为配对键优先 `use.call_id ?? result.call_id ?? …`。凡是「以对象 id 作 key 且对象会被流式重建」的地方，key 必须来自不随到达顺序变化的字段。(2) jsdom 里关闭的 `<details>` 仍保留子树，`[data-activity]` 后代选择器会多数嵌套的成员行——测试须只数 `[data-activity-list] > ol > [data-activity]` 直接子行。(3) acp_delegate 同步等待有 10 分钟上限，worker 在打印最终报告时被切断但产物已落盘——超时后先看 git status / session.jsonl 再决定是否重派。(4) 并行任务（deploy-daemon）在同工作区留下未提交改动，提交时必须按文件 `git add`，不能 `git add -A`。

### Git Commits

| Hash | Message |
|------|---------|
| `6f17503` | feat(transcript): group consecutive same-tool calls into one expandable row |
| `2b43f5b` | chore(task): archive 12-02-group-consecutive-tool-calls |

### Status

[OK] **Completed** — AC9 真机验收待用户确认


## Session 27: deploy-daemon + streaming status flash (12-02)
<!-- trellis-session: v=2 fp=6a32227dae3251be -->

**Date**: 2026-12-02
**Task**: deploy-daemon + streaming status flash (12-02)
**Branch**: `main`

### Summary

Shipped two follow-ups of the running-row fix: (1) make deploy-daemon — scripts/deploy.sh cross-builds cmd/nontica for linux/amd64, uploads to DAEMON_HOST (deploy/.deploy.local, gated before the compile), verifies sha256, backs up keep-5 by name, swaps atomically and restarts the systemd user unit (never autostart enable), health = fresh daemon registered line within 60 s, ROLLBACK=previous via tmp+mv; verified live on 4090D over 4 restarts. (2) layoutRounds({ running }) hides the status-only trailing round of a running turn so a legacy running row no longer flashes the 执行过程 block before the first delta; new running prop distinct from streaming.

### Main Changes

- scripts/deploy.sh deploy-daemon + Makefile + deploy docs/spec; round-layout.ts LayoutRoundsOptions.running, MessageStream/TaskTranscriptView running prop, ConversationView/TaskDetail/IssueDetail pass status==='running'

### Git Commits

| Hash | Message |
|------|---------|
| `a8c60e7` | feat(deploy): deploy-daemon — ship the runtime daemon binary from scripts/deploy.sh |
| `ca5054c` | chore(task): archive 12-02-deploy-daemon |
| `dd2437b` | fix(transcript): hide the status-only rollup of a running turn's trailing round |
| `55c570e` | chore(task): archive 12-02-streaming-status-flash |

### Testing

- [OK] bash -n/shellcheck/UTF-8 scan; real deploy-daemon + ROLLBACK on non@10.100.1.32 (unit sha unchanged, 4 restarts); tsc + vitest 22 files/247 tests; red-test verified for AC1

### Status

[OK] **Completed**

### Next Steps

- Optional: typing indicator for the empty-result phase of a running turn; user to visually confirm in the desktop that the running block is gone


## Session 28: project tools update / delete (12-02)
<!-- trellis-session: v=2 fp=6a32227dae3251be -->

**Date**: 2026-12-02
**Task**: project tools update / delete (12-02)
**Branch**: `main`

### Summary

Conversation agent gained list_projects / update_project / delete_project in the nontica-issue-tools extension, backed by the existing human API (no server change). update_project forwards only the keys the model passed (null = not sent, instruction "" clears), refuses an empty body before the network, and its result text describes what the call did instead of inferring from the stored row (the first draft reported "Instruction: cleared" on a name-only rename — caught by the reviewer, pinned by a node runtime test). delete_project builds its success text from the request because the server's 204 has no body; no tool-side guard against deleting the conversation's own project, since the server's 409 already makes it impossible mid-turn. Brief variants, README and backend spec list the six tools.

### Main Changes

- internal/daemon/issue_tool_extension.go: listProjects / updateProject / deleteProject + three registerTool blocks (project and project-less conversations alike)
- internal/daemon/prompt_files.go: conversationBriefTools / ProjectlessTools / NoTools updated
- internal/daemon/issue_tool_extension_node_test.go (new): node harness (mock fetch + mock pi) pinning method / path / body / 204 / undefined-input at runtime; skips without node
- README.md (4 tool lists + a lost 、), .trellis/spec/backend/quality-guidelines.md §Issue / project tools

### Git Commits

| Hash | Message |
|------|---------|
| `436d3bc` | feat(daemon): list_projects / update_project / delete_project conversation tools |
| `7e7a85a` | chore(task): archive 12-02-project-tools-update-delete |

### Testing

- [OK] go build / vet / golangci-lint 0 issues; go test -race ./internal/daemon/... ./internal/handler/... 134 passed; TestIssueToolProjectToolsRuntime 15 runtime cases under node 24

### Status

[OK] **Completed** — committed directly on main per user's choice (archive used --skip-branch-validation, same as 12-02-archive-bulk)

### Next Steps

- .trellis/tasks/12-02-idle-auto-run is in planning (unrelated, untouched this session)

## 2026-12-02 · 闲时自动推进 issue（auto-run）— 12-02-idle-auto-run

### Summary

Workspace 级闲时窗口 + issue 显式 `auto_run` 开关：server 每 30s 在配置时区下判定闲时，按 `created_at` 升序为 `auto_run=true AND status='open'` 的 issue 入队 `source='auto'` 的 run，在途自动 run 数低于 `max_in_flight`（1–10，缺省 2）才补；daemon 对 `source='auto'` 的任务追加「无人值守」简报段。实现修正了两处设计：入队事务内用 CAS 把 issue 推到 `in_progress` 作为调度器去重（否则两个 tick 之间会重复入队，claim 期的 `advanceIssueOnStart` 退化为静默 no-op），并补上状态机缺口 `in_progress → open`（要求无活跃 run，否则 409）——失败 run 停在 `in_progress` 的 issue 由此「还回队列」，下个窗口再跑。reviewer 抓到的 blocker（入队后不发 `ui:issue` 帧，桌面一直显示「待处理」）、`max_in_flight` 缺省 Go=1/TS=2 不一致、down 迁移在有 auto 行时必失败、TS `isIdleAt` 对坏时区 fail-open 等均已修复并补测试。

### Main Changes

- pkg/db: migration 014（`issue.auto_run`、`workspace.auto_run_config` JSONB、`task_source_check` 加 'auto'；down 在存在 auto task 时 RAISE）；sqlc `ListOpenAutoRunIssues` / `CountActiveAutoRunTasks` / `ListWorkspacesWithAutoRun`，`UpdateWorkspace` 的 `set_auto_run_config` CASE 整体替换
- internal/handler: autorun.go（`AutoRunConfig` / 严格 `validateAutoRunConfig` / `IsIdleAt` / `EnqueueAutoRun` / `AutoRunTick`）；issue.go 抽 `enqueueIssueRun` + `issueRunParams.AdvanceIssue`，提交后 `ui:task` + `ui:issue`；task.go 抽 `resolveAgentForTaskCtx`；workspace.go PATCH `auto_run_config`
- internal/service: `humanIssueTransitions` 加 in_progress→open
- cmd/server: autorun_scheduler.go（`runAutoRunTick(ctx, h, now)` 可注入时间）
- internal/protocol + daemon: `ClaimedTask.Source`（omitempty，老 daemon 忽略）→ `taskBriefUnattended`
- cmd/nontica: `issue update --auto-run|--no-auto-run [--title][--description]`，list/show AUTO 标记；`workspace show` 打印配置
- desktop: `lib/autoRun.ts`（`isIdleAt` / `nextBoundary` / `normaliseAutoRunConfig`，Intl hourCycle h23 按配置时区）、`useNow(30_000)`、`features/autorun/IdleAutoRunDialog.tsx`（WorkspaceSwitcher 入口，徽标按表单态每 30s 刷新）、issue 列表/详情「自动推进」开关、`issueActions` 加「还回队列」

### Git Commits

| Hash | Message |
|------|---------|
| `844e799` | chore(task): archive 12-02-idle-auto-run |
| `d8230a1` | docs: idle auto-run contract in spec, README, task artifacts |
| `e30e123` | feat(desktop): idle auto-run settings dialog, issue auto-run toggle, in_progress → open action |
| `fc3b379` | feat(cli): issue update --auto-run, AUTO marker; workspace show prints auto_run_config |
| `441114d` | feat(daemon): unattended brief paragraph for source=auto tasks |
| `c768e84` | feat(server): idle auto-run scheduler — 30s tick, per-workspace in-flight throttle |
| `b07c6ca` | feat(api): idle auto-run — issue auto_run flag, workspace auto_run_config, migration 014 |

### Testing

- [OK] go build / vet / golangci-lint 0 issues；`go test -race -count=1 ./...` 10 包 ok（新增 handler 7 个 DB 测试 + 45 纯单元、daemon 简报测试、service 转移测试；跨 GOOS vet）
- [OK] desktop tsc 0 errors；vitest 48 files / 652 passed / 7 skipped（autoRun 12、IdleAutoRunDialog 8、WorkspaceSwitcher 3、useNow 3、issue 开关/动作各 +）

### Status

[OK] **Completed** — 7 commits on main，任务已归档（`archive/2026-12/12-02-idle-auto-run`）

### Next Steps

- 未做的 nit：WorkspaceSwitcher 裸 `<button>` → `@non/ui` IconButton；`issue.go` 中文错误文案
- 若要「窗口结束取消 queued 自动 run」，是 PRD 明确 Out of Scope，需新任务


## 2026-12-03 · Issue 作为话题：评论驱动的多轮推进 — 12-03-issue-as-thread

### Summary

Issue 从「需求单 + 手动起 run」变成「话题」：成员发言、agent 汇报、系统记状态都在同一条评论时间线上，**在 issue 下发言 = 起 run**（`POST …/issues/{id}/comments`）。同一 agent 的 run 在 issue 内串行（claim 守卫），评论按 run 状态三路分派（排队合并 / 运行中注入 / 派发中或 auto 新建）；每个 run 结束落一条 `run_result|run_error|run_cancelled` 评论；issue 状态由 run 推导（起跑 `open|in_review → in_progress`，完成 `→ in_review`，失败/取消 `→ open`）；同一 (issue, agent) 的后续 run 复用 pi session（`issue.session_ref`），出错降级新会话重试一次。daemon `run_issue` 工具改为在目标 issue 留评论；桌面端 IssueDetail 重写为「时间线 + composer | Runs 侧栏」。

### Main Changes

- pkg/db: migration 015 `issue_comment`（unique partial index 每 run 一条终态评论）、`task.trigger_comment_id` / `coalesced_comment_ids`、`issue.session_ref` JSONB；queries `AppendCoalescedComment`（CAS `status='queued'`）、`ClaimNextTask` 加 (issue, agent) `NOT EXISTS` 串行守卫、`ListActiveRunsByIssueAgent`、`ListIssueCommentsByType` 等
- internal/service: `comment.go`（`insertRunComment` 23505 → 幂等、`SessionFileName` 唯一信任边界）；`issue.go` `advanceIssueOnStart` open|in_review → in_progress、`advanceIssueOnTerminal` failed|cancelled → open、`transitionIssueStatus` 每次落 `status_change`（`clock_timestamp()`）、`CompleteIssueRun` tx；`task.go` fail 写 `run_error`（+「将重试 #n」）
- internal/handler: `comment.go` 三路分派 + `/note` + notify=false + parent_id 校验；`issue.go` description = 首评（create/update 同步）、`GET /issues/{id}` 内嵌 comments、`/runs` 404 tombstone；`daemon.go` `CompleteIssueRun` / `session_file` / `IssueSessionPath`；`autorun.go` prompt = 首评（旧 issue 现场合成）
- internal/protocol: `ui:comment` 帧；`ClaimedTask.issue_id` / `issue_session_path`；终态请求 `session_file`（全部 omitempty）
- internal/daemon: `sessionPathFor` 优先 `IssueSessionPath`，Execute 出错重试一次 `issue-<issue>-<agent>-<task>.jsonl`；issue run 获得 issue/project 工具；`run_issue` → `/comments`，自指守卫返回 isError；`create_issue` trailer 分流「来源：对话 / run」
- cmd/nontica: `issue comment add|list`，`issue run` 隐藏别名，`issue show` 打印时间线
- desktop: protocol `Comment` / `ui:comment`；client `createComment` / `listComments`；store `commentsByIssue` + `mergeComments`（帧与 GET 响应共用，merge 不丢帧）；`CommentTimeline` / `RunBlock`；`IssueDetail` 两栏重写；`ConversationsPage` 有 project 时隐藏「新建对话」；`requestTaskSubscribe` 通道
- docs/spec: README issue 段 + API 表；backend database-guidelines「Issue thread」小节 + Issue layer 转移表更新；backend quality-guidelines「Issue runs」小节；frontend state-management / component-guidelines 时间线与 `ui:comment`

### Key Decisions

- 终态评论：complete / fail 在 tx 内 `insertRunComment`，cancel / sweeper / orphan 走 `advanceIssueAndNotify → AppendRunCommentForTask` 兜底，unique index 保证不重复
- `status_change` 用 `clock_timestamp()`：同 tx 内 `now()` 冻结，uuid 平局会把转态排到 run_result 前面（`TestIssueLifecycle` 抓到）
- `EnqueueAutoRun` 保持显式 `AgentRawID = issue.default_agent_id`（12-02 悬空 id 跳过本 tick 契约）；首评缺失的旧 issue 现场合成 `title + "\n\n" + description`
- auto run 在三路分派里**任何状态**都跳过（design :107 / :109 / PRD R2.1.1 已统一措辞）
- `/runs` 路由保留为 404 tombstone（CORS preflight 仍匹配、老客户端得到迁移提示）
- 桌面端评论 store 用 merge 替代 messages 式 pending 队列：`setIssueComments` 与 `ui:comment` 都走 `mergeComments`，覆盖同一竞态窗口
- `npm run lint` 在 desktop 不存在（无 eslint），以 typecheck + vitest 替代

### Git Commits

| Hash | Message |
|------|---------|
| `b1035ba` | feat(issue-thread): step 1 data layer — issue_comment table, session_ref, comment linkage on task |
| `00d3443` | feat(issue-thread): step 2 service/handler — comment dispatch, run comments, issue state machine, session_ref |
| `6dd32a6` | feat(issue-thread): step 3 daemon — issue runs resume session_ref, degrade retry, run_issue → /comments |
| `8301345` | feat(issue-thread): step 4 CLI — issue comment add\|list, issue run alias, timeline in issue show |
| `5da82c2` | feat(issue-thread): step 5 desktop — comment timeline, composer-driven runs, ui:comment store merge |
| `77464d0` | docs(issue-thread): step 6 — issue thread contract in README and spec |
| `b87a40e` | feat(issue-thread): step 7 review fixes — comment wire types, removeIssue cascade, coalesce + run_cancelled test pins |
| `e3e9125` | docs(issue-thread): review fixes — run_issue uses the current run's agent; issue_comment FKs; runsForComment signature |

### Testing

- [OK] `go build / vet / golangci-lint` 0 issues；`go test -race -count=1 ./...` 10 包 ok（新增 handler `comment_test.go` 10 个 DB 测试：steer / dispatched→新建 / `/note` / 并行 agent / 400 / session_ref→claim / 重试子任务 / in_review 重启 / auto queued+running 不吸收；issue / autorun 测试重写）
- [OK] `sqlc generate` 无 diff；`CGO_ENABLED=0 GOOS=darwin|windows go vet ./cmd/nontica/`
- [OK] desktop tsc 0 errors；vitest 51 files / 692 passed / 7 skipped（IssueDetail 20、CommentTimeline、RunBlock、ConversationsPage、realtime merge、ws 路由）
- 两轮 reviewer 子代理（step 2 后、step 7 收尾前）；第一轮 6 项发现全部修复（auto run context_files 回归、enqueue 转态缺 status_change、running auto 未跳过、session_file Base、合并格式、注释）

### Status

[OK] **Completed** — 8 commits on main，任务已归档

### Next Steps / 遗留

- 需人工走查（起 daemon + 桌面端）：AC1 连发评论合并、AC2 运行中发言 supplement 注入、AC3 不同 agent 并行、AC4 终态评论与状态推导、AC5 第二条评论复用会话、AC6 `run_issue` 留评论、AC7 桌面端 `ui:comment` 实时出行、AC8 in_review 上发言重启
- nit：重连后只重放最后一个 `subscribedTaskId`，其它已展开的 RunBlock transcript 不补帧（缓存行不丢）；`ConversationList` 空态「新建第一个对话」按钮未随 project 上下文隐藏（范围外）
- 未做（PRD Out of Scope）：评论线程树 UI、编辑/删除评论、@mention、附件、conversation 迁移

## 2026-12-03 · 移除独立「任务」视图：run 只在 issue 时间线里看 — 12-03-remove-tasks-view

### Summary

桌面端退役独立的 Tasks 视图（左栏「任务」、`TaskList` / `TaskDetail` / `NewTaskDialog`），首开默认落在 Issues；run 的发起与查看只剩 issue 时间线一个入口（PRD-only 轻量任务，后端零改动）。背景：12-03-issue-as-thread 之后 issue 侧的 run 必须由评论发起，Tasks 页还能从 `POST /tasks` 造出孤儿 run，两套入口语义冲突。

### Main Changes

- desktop shell：`ShellView` / `AppView` 去掉 `'tasks'`，默认 `view: 'issues'`，rail 顺序 Issues → 对话 → 项目 → Agents；`App.tsx` 删除任务 SplitPane 分支、`TaskDetailOrEmpty`、`nontica.sidebar.tasks`、App 级 `[selectedTaskId] → client.subscribe` effect
- store / hooks / client：删除 `selectedTaskId` / `selectTask` / `getSelectedTaskId` / `useTask` / `useSelectedTaskId`、`listTasks` / `archiveTask` / `restoreTask`；`getTask` / `openIssue` 作为通用 store API 保留；`ws.ts` 快照回填只认 `subscribedTaskId`
- `RunBlock` 成为唯一 run 详情入口：受控 / 非受控 `expanded` 双模式；展开区新增 `UsageTable`（`usage-summary.tsx`）、`attempt / max_attempts` + 「重试自 <id8>」、model / thinking / cwd / 执行目录元数据（从 TaskDetail 搬过来）；`compact` 模式删除
- `CommentTimeline` 的 run 链接与 `IssueDetail` 右侧 Runs 侧栏 `RunRow`（整行 `role="button"` + `aria-expanded`）都就地展开对应 RunBlock，同 id 再点折叠；取消按钮直接 `stopPropagation`
- `NO_PROJECT` 迁到 `features/tasks/context-attachments.ts`；`task-status.ts` 删除无消费者的 `TaskFilter` / `matchTaskFilter` / `filterTasks` / `isTaskSelectable`
- 测试：删除 3 个组件测试文件与 App.test 中 list→detail / selection→subscribe / archive wiring 用例；新增 NO_AGENT 回切回归（从 NewTaskDialog.test 迁到 NewIssueDialog.test）、链接 / 侧栏 toggle、点取消不展开、RunBlock 展开区 5 例
- spec：component-guidelines / state-management / hook-guidelines / directory-structure / index + README 桌面段同步

### Key Decisions

- 订阅改为 RunBlock 展开驱动（`requestTaskSubscribe` 通道），`RealtimeClient` 仍无 unsubscribe——折叠只是替换 tracked id（已知 nit：多个 RunBlock 同时展开时重连只回填最后一个）
- `getTask` / `openIssue` 保留：run 快照与消息缓存仍按 task 维度存，去掉的只是「选中任务」这个 UI 概念
- `listTasks` / `archiveTask` / `restoreTask` 一并删除（TaskList 删除后零消费者）；`POST /api/tasks` 与 CLI `task` 命令不动
- 实施方式：worker 子代理在 30 分钟硬超时前完成了全部代码与 prd 实现决策（只是没写报告），由主会话核对后接手文档与收尾

### Git Commits

| Hash | Message |
|------|---------|
| `b27755b` | feat(desktop): remove the standalone Tasks view — runs live in the issue timeline |
| `8ea0c0a` | chore(task): archive 12-03-remove-tasks-view |

### Testing

- [OK] desktop `npm run typecheck` 0 errors；`npm test -- --run` 48 files / 633 passed / 7 skipped
- [OK] `go build ./... && go vet ./... && golangci-lint run ./...` 无问题（后端零改动）
- reviewer 子代理一轮（review-1.md）：6 MEDIUM + 7 LOW 全部处理（链接 / 侧栏 toggle、RunRow 可访问性、ws.ts 注释、spec 残留、README 残留、compact / ExpandRun / TaskFilter 死代码）

### Status

[OK] **Completed** — 2 commits on main，任务已归档

### Next Steps / 遗留

- 需人工走查：AC1 首开默认 Issues + rail 四入口；AC3 时间线 run 链接 / 侧栏行点击就地展开与折叠；AC4 真实 run 的用量表 / 重试链渲染；侧栏折叠（原 App.test 的 fold-list 用例删除后无自动化覆盖）
- `desktop/electron.vite.config.ts`（`strictPort: true`）是任务外的本地改动，未纳入提交

## 2026-12-04 · 恢复「新建对话」入口常驻 — 12-03-restore-new-conversation-entry

### Summary

撤销 12-03-issue-as-thread R3.1 对「新建对话」的门控：此前工作区只要有任一项目，对话页侧栏的「新建对话」就整个消失（连工作区层对话也建不了），只剩列表空态里的「新建第一个对话」，列表非空时彻底没有入口。用户的习惯工作流是「先建关联项目的对话 → 讨论问题 → 通过对话里的 `create_issue` 建 issue」，与该门控直接冲突。本任务让按钮常驻（侧栏 + 折叠条），删除指向 issue 的提示行；`NewConversationDialog` 现有默认规则「有项目 → `projects[0]`，无项目 → 工作区层」已经满足需求，未改动。PRD-only 轻量任务，后端零改动。

### Main Changes

- `ConversationsPage.tsx`：删除 `useCurrentProjects` / `projects` / `inProjectContext`，`newAction`（多选 + `IconButton aria-label="新建对话"`）无条件同时传给 `SidebarPanel.actions` 与 `SidebarCollapsedBar.actions`；删除 `data-testid="conversations-issue-hint"` 提示块；头注释改写为常驻规则
- `ConversationList.tsx`：活跃 Tab 空态文案 → 「在一个项目里或工作区层和 Agent 多轮聊天；聊清楚了可以直接让 Agent 建 issue、新建项目」，「新建第一个对话」按钮保留
- `ConversationsPage.test.tsx`：三个 R3.1 用例重写为「有项目 / 无项目 / 项目落地后」均保留按钮且无提示；主会话补一条折叠态用例（折叠后 `<aside aria-hidden inert>`，`getByRole` 天然落到 `SidebarCollapsedBar` 那份）
- `ConversationList.test.tsx`：空态用例补新文案 + 「新建第一个对话」按钮的回归断言
- spec：`state-management.md` 删除「hides 新建对话 whenever … has any project」bullet，§Conversations 新增入口常驻 + 默认项目规则；`component-guidelines.md` §Conversation view 首条 bullet 追加同样说明；README 无对应描述，未动

### Key Decisions

- 只拆门控、不动 `NewConversationDialog`：默认 `projects[0]` 逻辑与 `:137` 的测试早已存在，恢复入口后无需改动即符合「有项目时默认落到项目对话」
- 不在 `ConversationView` 内容区加第二个「新对话」按钮（PRD Out of Scope），入口只在侧栏头部 / 折叠条
- Issue 入口的引导交给 Issues 页自身空态，对话页不再重复提示
- reviewer 两条 nit（折叠态无直接覆盖、新文案无回归锁）在主会话内顺手补齐，未再派发 worker

### Git Commits

| Hash | Message |
|------|---------|
| `f2cf4c4` | feat(desktop): restore the always-available 新建对话 entry — revert the 12-03-issue-as-thread R3.1 gate |

### Testing

- [OK] `cd desktop && pnpm typecheck` 0 errors（`strict` + `noUnusedLocals`）
- [OK] `pnpm test` 48 files / 634 passed / 7 skipped / 0 failed；conversations 目录 50/50
- [OK] reviewer 子代理一轮：R1–R6 / AC1–AC6 全 PASS，APPROVE；全树 grep 无 `conversations-issue-hint`（仅负向断言）/ `inProjectContext` / `项目内请使用` 残留，`App.test.tsx` 无冲突断言

### Status

[OK] **Completed** — 1 work commit on main，任务已归档（`--skip-branch-validation`，与前几个任务同路径）

### Next Steps / 遗留

- 需人工走查（无显示环境，jsdom 只覆盖 DOM 存在性）：AC1 折叠侧栏后折叠条上的「新建对话」视觉位置；AC3 打开对话框默认选中第一个项目并能切回「工作区对话（不选项目）」
- 已知但本任务不处理：`NewConversationDialog.tsx:37-41` 的 effect 在 `projectId !== ''` 时早退，对话框打开后才落地的项目不会重新设默认（reviewer N4，pre-existing）
- `desktop/electron.vite.config.ts`（`strictPort: true`）仍是任务外的本地改动，未纳入提交


## Session 29: IssueDetail 对话优先布局（方案 B）
<!-- trellis-session: v=2 fp=00e2badbe7c13b74 -->

**Date**: 2026-12-04
**Task**: IssueDetail 对话优先布局（方案 B）
**Branch**: `main`

### Summary

把 IssueDetail 从表单式布局改成对话优先：header 三行（状态+转移按钮 / 标题 / 元数据 chip + 可展开详情），时间线 useStickToBottom 贴底 + 回到底部，composer 独占一行 + 工具条（Agent Select / 仅记录 Checkbox / hint），agent run_result 去边框左对齐。Runs 侧栏与 RunBlock 不变。

### Main Changes

- IssueDetail.tsx：header 重写为 data-testid=issue-header 三行结构，转移按钮（issueActions）移到 header 第一行，删除本地 MetaRow 与 <dl> 元数据块、composer 上方动作条
- IssueDetail.tsx：issue-meta chip 行（Agent / 项目 / cwd）+ kit Disclosure「详情」（默认收起，空描述显示「（无）」）；时间线 scroller 接 kit useStickToBottom（threshold 80，deps = comments.length / lastCommentId / runs.length / runs status 签名 / expandedRunId），stuck 镜像状态渲染「回到底部」兄弟按钮，submit() 开头 jumpToBottom()
- IssueDetail.tsx：composer 区 shrink-0 border-t，ChatComposer 独占一行，下方 issue-composer-toolbar（Select width=auto + kit Checkbox 仅记录 + ml-auto hint 三态文案）；ChatComposer 不再传 hint
- CommentTimeline.tsx：run_result 正文去掉 rounded-lg border px-3 py-2，改为 max-w-[85%] 左对齐无边框 Markdown
- test/setup.ts：新增 Element.prototype.scrollTo 空函数 stub（jsdom 不实现，useStickToBottom 需要）
- spec：component-guidelines.md（Message stream 外层 scroller deps 规则、测试 scrollTo stub 说明、IssueDetail 新布局描述）+ state-management.md（仅记录 → kit Checkbox）

### Git Commits

| Hash | Message |
|------|---------|
| `b4befd6` | feat(desktop): make the issue detail chat-first — header transitions + meta chips, stick-to-bottom timeline, composer toolbar (12-04-issue-detail-chat-layout) |

### Testing

- [OK] 新增 IssueDetail.test.tsx describe「对话优先布局」9 个用例覆盖 AC1–AC8；CommentTimeline.test.tsx 补 AC9（正文容器 className 不含 border）
- [OK] pnpm -C desktop exec tsc --noEmit → 0 errors；pnpm -C desktop test → 48 files / 643 passed / 7 skipped（supervisor integration 需 NONTICA_ACCEPT=1）；pnpm -C desktop build 成功
- [OK] 未做 GUI 验证（headless 环境），需要时 pnpm -C desktop dev 打开一个 issue 目视确认 header 三行 / 描述默认收起 / 贴底 / 工具条

### Status

[OK] **Completed**

### Next Steps

- 「回到底部」按钮在 ConversationView 与 IssueDetail 重复，可抽成共享组件（PRD Out of Scope 列为后续清理）
- RunBlock 内嵌 MessageStream 的嵌套滚动跟随问题另立任务


## Session 30: 修复生产容器时区校验失败：嵌入 time/tzdata（12-04-embed-tzdata-fix-auto-run-timezone）
<!-- trellis-session: v=2 fp=1969fe47a2afd802 -->

**Date**: 2026-12-04
**Task**: 修复生产容器时区校验失败：嵌入 time/tzdata（12-04-embed-tzdata-fix-auto-run-timezone）
**Branch**: `main`

### Summary

生产镜像 alpine:3.22 无 tzdata、二进制 CGO_ENABLED=0 未嵌入时区库，桌面端「闲时推进设置」保存 Asia/Shanghai 报 auto_run_config: unknown timezone；三个 package main 匿名导入 time/tzdata，IsIdleAt 失败分支补 slog.Warn，新增回归测试并部署到 server + daemon。

### Main Changes

- cmd/server、cmd/migrate、cmd/nontica 各加 `_ "time/tzdata"`（每个二进制 +~0.4 MB），不改 Dockerfile / deploy.sh
- internal/handler/autorun.go IsIdleAt：LoadLocation 失败时 slog.Warn(timezone, error) 后仍 return false（坏时区 = 永不闲时语义不变）
- internal/handler/autorun_tzdata_test.go：ZONEINFO + GOROOT 指向不存在路径，validateAutoRunConfig(Asia/Shanghai) 必须成功；测试文件自身也匿名导入 tzdata（测试二进制不是 package main）
- spec：deployment-guidelines.md 新增「镜像无 tzdata，每个 package main 必须嵌入」规则；README 闲时自动推进段补时区来源说明
- 部署：make deploy（容器重建，服务器侧健康 200，/nontica-server 内含 Asia/Shanghai、容器仍无 /usr/share/zoneinfo）+ make deploy-daemon（daemon 重新注册，备份 nontica.bak-20261204-095952）

### Git Commits

| Hash | Message |
|------|---------|
| `e1266b0` | fix(server): embed time/tzdata so idle auto-run accepts IANA zones in the alpine container |
| `139dec3` | chore(task): archive 12-04-embed-tzdata-fix-auto-run-timezone |

### Testing

- [OK] [OK] gofmt / go build / go vet / golangci-lint v2.15.0 0 issues；go test ./internal/handler/ ./cmd/... 145 passed（DB 用例无 DATABASE_URL 按 skip）
- [OK] [OK] 决定性红/绿矩阵：交叉编译的 handler 测试二进制在 bare alpine:3.22 中，无导入 FAIL（unknown time zone Asia/Shanghai，TestIsIdleAt 3 个 shanghai 用例 false≠true），有导入 PASS；reviewer 子代理用 go test -c -overlay 独立复现
- [OK] [OK] reviewer（acp_delegate reviewer 代替 trellis-check）：PASS-with-nits，无阻塞项；nit：日志 key 用 error 与 autorun 链路一致；AC2 的红→绿仅在无 /usr/share/zoneinfo 的环境成立，dev 机上移除导入也会通过

### Status

[OK] **Completed**

### Next Steps

- AC6 待人工确认：桌面端重新保存一次闲时推进配置（Asia/Shanghai），应不再报错；服务器日志若再出现 auto-run: unparseable timezone 即说明有越界写入的坏时区
- 坑：golang:1.26-alpine 镜像自带 /usr/local/go/lib/time/zoneinfo.zip，Go 会回退到 /lib/time/zoneinfo.zip，做 RED 对照必须用 bare alpine:3.22 或同时毒化 GOROOT
- desktop/electron.vite.config.ts（strictPort: true）仍是任务外的本地改动，未纳入提交


## Session 31: 修复 Button 在 flex 行内换行（任务 12-04-button-nowrap-shrink-0）
<!-- trellis-session: v=2 fp=d5c3f1cc8e8d6295 -->

**Date**: 2026-12-04
**Task**: 修复 Button 在 flex 行内换行（任务 12-04-button-nowrap-shrink-0）
**Branch**: `main`

### Summary

non-ui-kit Button 基类补齐 inline-flex items-center justify-center gap-1.5 shrink-0 whitespace-nowrap 并发布 v0.7.1（commit d062ea9，tag 已推送）；桌面端升级依赖，ProjectDialog 根目录行 Input 加 min-w-0 flex-1，形成「输入框可缩、按钮不可缩」分工。修复点在组件库单一来源（方案 B），应用侧不逐个加类。

### Main Changes

- non-ui-kit（/Users/non/Projects/non-ui-kit，commit d062ea9，tag v0.7.1，已推 master+tag）：Button.tsx 共享行为类 inline-flex items-center justify-center gap-1.5 shrink-0 whitespace-nowrap；loading spinner 改为容器 gap-1.5 对齐，删除 mr-1.5 / align-[-2px]；Button.test.tsx 新增 10 组变体×尺寸 + loading 用例；package.json 0.7.1 + CHANGELOG ## 0.7.1
- desktop/package.json + pnpm-lock.yaml：@non/ui pin 29270c5（v0.6.0）→ d062ea9（v0.7.1），顺带引入 v0.7.0 的 AppDialog width=xl（纯新增）；lockfile 其余差异为 pnpm 版本导致的 (supports-color) peer 后缀与 4 处 semver 7.7.4→7.8.6 快照，已核对为良性
- ProjectDialog.tsx 根目录行 Input 加 className=min-w-0 flex-1；ProjectDialog.test.tsx 锁定输入框可缩 / 「选择目录…」shrink-0 + whitespace-nowrap；FollowupSuggestionsStrip.test.tsx 锁定 shrink-0 之下 max-w-full + 内部 span.truncate 截断链路仍有效（reviewer S2）
- spec：component-guidelines.md §@non/ui 新增 Button 规则——Button 不可收缩，把 min-w-0 flex-1 放在兄弟 Input 上；cn() 是纯拼接（无 tailwind-merge），禁止通过 className 传 shrink/grow/basis-*/inline-block/block/justify-*/whitespace-*，安全类 w-full / max-w-full / margin / ml-auto；gap-1.5 作用于每个子元素，图标+文案按钮不要再加 ml-1.5 / mr-1.5

### Git Commits

| Hash | Message |
|------|---------|
| `0abfba5` | fix(desktop): @non/ui 升级至 v0.7.1，Button 不再在 flex 行内换行 |
| `3b8a21a` | chore(task): archive 12-04-button-nowrap-shrink-0，spec 补充 Button 不可收缩规则 |

### Testing

- [OK] non-ui-kit：pnpm test 47 files / 372 tests 全绿，pnpm typecheck 通过
- [OK] desktop：pnpm exec tsc --noEmit 0 错误；pnpm test 49 files，645 passed | 7 skipped（新增 2 条用例）
- [OK] reviewer（acp_delegate reviewer 代替 trellis-check）：ready to commit；S1 gap-1.5 让 4 个「IconPlus + 文案」按钮多出 6px 间距并图标垂直居中（可见变化、属改进）；S2 截断链路核实有效并补契约测试；S3 spec 规则已补
- [OK] AC7 手动项未做（无显示环境）：窄窗口下打开「新建项目」弹窗确认「选择目录…」单行、输入框被压缩

### Status

[OK] **Completed**

### Next Steps

- AC7 待人工确认：桌面端窄窗口打开「新建项目」弹窗，「选择目录…」应保持单行
- 下次 kit 发版勘误 CHANGELOG 0.7.1「唯一可见差异」措辞：gap-1.5 也改变了图标+文案按钮的间距
- WorkspaceSwitcher.tsx:139-160 有同样的 Input+Button 同行结构但未加 min-w-0 flex-1，可顺手补或另起任务
- 仓库无 packageManager 字段，spec 写 pnpm 12 而本机为 pnpm 11.7.0；建议加 packageManager pin 统一 lockfile 格式
- desktop/electron.vite.config.ts（dev server port 5173 / strictPort）仍是任务外的本地改动，未纳入提交


## Session 32: create_issue 工具创建的 issue 继承对话 agent
<!-- trellis-session: v=2 fp=8dadea722dc5acf7 -->

**Date**: 2026-12-04
**Task**: create_issue 工具创建的 issue 继承对话 agent
**Branch**: `main`

### Summary

修复从对话 / issue run 中通过 create_issue 工具创建的 issue 总是落到工作区 agent 的问题：扩展生成的 createIssue 请求体补 default_agent_id: agentId（此前缺失 → 服务端存 NULL → 回退 project → Nino）。测试改为截取 createIssue 函数体单独断言，新增 node 级 TestIssueToolCreateIssueRuntime 真实执行扩展校验 POST URL / body 与来源尾注。spec quality-guidelines §Issue / project tools 补充该契约。

### Git Commits

| Hash | Message |
|------|---------|
| `58f8129` | fix(daemon): create_issue 工具创建的 issue 继承发起对话 / run 的 agent |

### Status

[OK] **Completed**


## Session 33: Issue 输入区发送按钮嵌入框内、2–5 行自适应
<!-- trellis-session: v=2 fp=8dadea722dc5acf7 -->

**Date**: 2026-12-04
**Task**: Issue 输入区：发送按钮嵌入输入框，初始 2 行、最高 5 行
**Branch**: `main`

### Summary

跨三仓库的 kit 升级。non-ui-kit 0.8.0：`ChatComposer` 布局重写为 `relative` 容器 + `Textarea field-sizing-content`（minRows 2 / maxRows 5，1–12 档 `min-h-[20n+50px]` 查表、越界内联 px）+ 框内右下角圆形 icon-only 发送/停止按钮（↑ / ■，`aria-label` 仍为 labels.send / stop，R3 行为逐行保持 0.7.1）；新增 `IconArrowUp` / `IconStop`。nontica 只升 pin（消费方代码零改动，现有 `getByRole('button', { name: '发送' })` 查询靠 aria-label 继续命中）；zhiyu 零改动重装验证通过。reviewer 发现两处文档偏差（spec「inside the textarea」实为兄弟节点；CHANGELOG 旧浏览器回退描述）已修正，kit tag 移到文档修正提交。

### Git Commits

| Hash | Message |
|------|---------|
| `c0c6c13` (kit) | feat(ChatComposer): 发送按钮嵌入输入框，2–5 行自适应（0.8.0） |
| `7bb85c1` (kit) | docs(CHANGELOG): 修正 0.8.0 旧浏览器回退描述 |
| `cd8cdd6` | fix(desktop): @non/ui 升级至 v0.8.0，输入区发送按钮嵌入框内、2–5 行自适应 |
| `a2a5c0f` | docs(spec): ChatComposer 按钮为 textarea 的兄弟节点，修正措辞并补行高前提 |

### Status

[OK] **Completed** — AC1–AC8 全部勾选（AC8 用户在 Electron 中确认）；kit tag `v0.8.0` → `7bb85c1`，nontica 已 push。

### Notes

- 高度公式成立前提：dense `text-sm` 行高 20px、`py-2`、border 1px；`pb-10`(40) = `size-8`(32) + `bottom-2`(8)，末行文字不与按钮重叠。消费方若经 `textareaProps.className` 改字号会偏差——用 `minRows` / `maxRows`，不要覆盖 `min-h-*`（kit 无 tailwind-merge）。
- zhiyu 聊天框随 kit 变为 2 行起、按钮框内（预期效果，未人工看）。

### Next Steps

- `IssueDetail.tsx:402` 传了 `labels={{ stop: '发送中' }}` 但从不传 `busy`，该 label 是死配置（0.7.1 起就有），可单独清理
- `icons.tsx` 的 `IconArrowUp` / `IconStop` JSDoc 绑定了 ChatComposer，若日后别处复用建议改为通用描述
- zhiyu `pnpm-workspace.yaml` 的 `allowBuilds` 仍是占位文本，`pnpm install` 以 `ERR_PNPM_IGNORED_BUILDS` 退出（既有问题，与 @non/ui 无关）

## Session 34: Issue 发送模式改为时间线底部悬浮居中条
<!-- trellis-session: v=2 fp=issue-composer-floating-mode-bar -->

**Date**: 2026-12-04
**Task**: Issue composer 悬浮模式条与快捷键提示清理
**Branch**: `main`

### Summary

参照 Multica `ComposerDock` + `InboxBar`（researcher 读源码得出骨架与尺寸），把 issue 页 composer 下方的 kit `Select` + `Checkbox` 工具栏改成悬浮在时间线底部的居中模式条：时间线 `pb-14` 让位，`absolute inset-x-0 bottom-3` 的 dock 内放限宽 `role="toolbar"`（Agent chip / 仅记录 `aria-pressed` chip / 两态 hint），「回到底部」移到 dock 右端；对话页与 issue 页的「Enter 发送 · Shift+Enter 换行」提示删除。新增手写 `components/FloatingMenu`（kit 无 menu widget，不引 Radix DropdownMenu）。reviewer 抓到一个真 Blocker：原设计 Escape 在 `window` 捕获阶段 `stopPropagation()`，而 Radix `DismissableLayer` 在 `document` 捕获阶段监听 Escape——菜单开着时 Tab 到「打回」打开 confirm 对话框后 Escape 关不掉。进一步核实 Radix 源码（`handleKeyDown` 里 `!event.defaultPrevented` 才 dismiss）：改成捕获 + `preventDefault` 同样不行（Radix 看到 prevented 就让路）。最终方案：菜单 Escape 走 **document 冒泡**且尊重 `defaultPrevented`，加 `focusin` 离开关闭（不回焦，避免抢对话框焦点）；wiring 测试锁定。

### Git Commits

| Hash | Message |
|------|---------|
| `ae81462` | feat(desktop): issue 发送模式改为时间线底部悬浮居中条，删除 Enter 发送快捷键提示 |
| `2a98284` | docs(spec): FloatingMenu 契约与 Escape 处理规则；issue 悬浮模式条；归档任务 12-04-issue-composer-floating-mode-bar |

### Status

[OK] **Completed** — AC1–AC11 全部勾选；`pnpm -C desktop test` 660 passed / 7 skipped，`tsc --noEmit` 0 errors，build 产物 CSS 含 `nontica-fade-up` keyframes 与全部工具类。手动冒烟（dev 启动看遮挡/动画）留给用户。

### Notes

- **Radix 分层规则**（已写入 spec §FloatingMenu）：document/window 级 Escape 处理永远不用 `stopPropagation()`；想和 Radix 弹层共存就监听 **冒泡**并检查 `defaultPrevented`，让 Radix 的捕获监听先处理。`role="combobox"` + `role="menu"` 是 practical ARIA，为与 kit `Select` 测试连续。
- `cloneElement` 注入 ref 会**覆盖**调用方 ref，`FloatingMenu` 用回调 ref 合并（函数 ref 透传、React 19 cleanup 透传）。
- `pb-14` 能覆盖 `py-4` 的 bottom：Tailwind v4 中 `padding-bottom` 排在 `padding-block` 之后。
- `desktop/electron.vite.config.ts` 的 dev server `strictPort: 5173` 是用户本地预存改动，未纳入提交。

### Next Steps

- 手动冒烟：时间线贴底时末条评论不被 dock 遮挡；Agent 菜单向上弹；窄窗口下 chip 不被 hint 挤压（已加 `shrink-0 whitespace-nowrap`，未实测）。
- FloatingMenu 已知限制：无首项自动聚焦、无方向键导航；kit 出 menu widget 后替换。
- 「回到底部」按钮在 ConversationView 与 IssueDetail 重复，提取仍是 listed follow-up。

## 2026-12-04 issue-autorun-context-menu

- 将 issue 列表行级 AutoRunToggle Switch 替换为：
  - `AutoRunIcon`：auto_run=true 时行尾显示 14px 循环箭头 SVG，3s/圈慢速旋转（`animate-nontica-spin-slow`），hover tooltip "自动推进已开启"
  - `ToggleRow`：右键 Radix ContextMenu，菜单项"开启/关闭自动推进"，PATCH 后 toast
- 新增依赖 `@radix-ui/react-context-menu` v2.4.1
- `index.css` @theme 新增 `--animate-nontica-spin-slow` keyframes
- 测试重写适配 ContextMenu+Icon 模式，9 tests pass / 660 全量 pass
- commit: f6f44dc


## Session 35: issue 工具扩展静态化：go:embed 资产 + env 凭据通道 + 工具分层
<!-- trellis-session: v=2 fp=e1a4362ad6198e28 -->

**Date**: 2026-12-04
**Task**: issue 工具扩展静态化：go:embed 资产 + env 凭据通道 + 工具分层
**Branch**: `main`

### Summary

任务 12-04-optimize-issue-tool-extension 完成并归档。三 worker 分阶段实施 + reviewer 质检全过：/tmp 每任务渲染 JS（含明文凭据）改为 go:embed 静态资产解包至 ~/.nontica/extensions/（mutex+原子 rename+孤儿清扫），per-run 值全部走 ExecOptions.Env（9 个 NONTICA_* 标量 + NONTICA_MCP_SERVERS JSON）；pi.go filteredEnv 剥离 daemon 自身 NONTICA_* 覆盖，修复凭据旁路泄露；工具面改为 nontica_run_issue/nontica_create_issue/nontica_api(action 分发)；删旧渲染层 -1289 行；node harness 6 测试 + env 精确性测试 + Execute 异步竞态测试教训；README/注释/spec 同步。3 commit：资产+通道、切换+删除、文案+spec。遗留：desktop/electron.vite.config.ts 为另一窗口改动未提交。

### Git Commits

| Hash | Message |
|------|---------|
| `0b5e435` | feat(daemon): static pi extension assets + ExecOptions.Env credential channel |
| `5d38a6b` | refactor(daemon): inject pi extensions from unpacked assets, drop per-run /tmp rendering |
| `7d9fbf7` | docs(daemon): sync tool naming, README, and spec for static extension injection |

### Status

[OK] **Completed**


## Session 36: nontica_api 扩展：agent / task / issue 管理 actions（4 → 11 action）
<!-- trellis-session: v=2 fp=654c664cce9a9446 -->

**Date**: 2026-12-05
**Task**: nontica_api 扩展：agent / task / issue 管理 actions（4 → 11 action）
**Branch**: `main`

### Summary

nontica_api 新增 create_agent / list_agents / update_agent / delete_agent / get_task / list_issues / update_issue（含 issue 级 auto_run），nontica_run_issue 回传 run id；server 的 issue 列表加 project_id 过滤。凭据、信任开关、skills、runtime_id 永不进模型面，显式传入直接报错。

### Main Changes

- internal/daemon/assets/nontica-issue-tools.js：+7 action；agentBodyFromInput 字段白名单（越界键 isError 且零请求）；renderTask / getTask（output 截 4000 字符并标注）；integerFromInput 与 isBooleanOrNull / isIntegerOrNull 类型守卫；run_issue 文案带 task_id 并引导用 get_task 轮询
- server：pkg/db/queries/issue.sql 的 ListIssues 加 sqlc.narg project_id，internal/handler/issue.go 解析该参数（非法 400），sqlc 重新生成
- internal/daemon/prompt_files.go 两段 brief 列全 11 个 action；README 工具说明同步
- 测试：assets_issue_tools_node_test.go 新增 7 个 node harness 测试（run id、agent 4 action、issue 2 action、projectless 列表、get_task、必填项、类型守卫）；issue_test.go 加 TestListIssuesProjectFilter
- spec：backend/quality-guidelines.md 的 Static extension assets 一节增补模型面契约（字段白名单、PATCH 空串清除、类型守卫、list_issues scope 文案、get_task 截断）；backend/index.md checklist 同步

### Git Commits

| Hash | Message |
|------|---------|
| `387beb2` | feat(server): optional project_id filter on the issue list endpoint |
| `6f41def` | feat(daemon): nontica_api agent / issue / run actions, run_issue reports the run id |
| `e527168` | docs(daemon): brief and README for the eleven-action nontica_api |
| `5466a03` | docs(spec): nontica_api model-face contracts |

### Testing

- [OK] go build ./... && go vet ./... && go test ./... -count=1 全绿（361 个测试，DB 测试连本机 5433 容器）
- [OK] node harness：go test ./internal/daemon/ -run TestAssets 全过
- [OK] 未做真实 daemon + pi 的端到端冒烟，目前只有 node harness 与 go 测试覆盖

### Status

[OK] **Completed**

### Next Steps

- 在真实 daemon 上冒烟：让模型实际调用 get_task、update_issue 的 auto_run、create_agent
- reviewer 子代理两次在写报告阶段被 5 分钟静默看门狗杀掉；后续给 reviewer 的任务要求先把报告落盘再收尾
- Trellis 脚本缺陷：task.py archive 对从未入库的任务目录自动提交失败（commit pathspec 带上未跟踪的源路径），本次用 d9990ae 手工补提交


## Session 37: 桌面端一体化标题栏：titleBarStyle hidden + Window Controls Overlay
<!-- trellis-session: v=2 fp=c5ed06802c5202a6 -->

**Date**: 2026-12-06
**Task**: 桌面端一体化标题栏：titleBarStyle hidden + Window Controls Overlay
**Branch**: `main`

### Summary

把系统标题栏去掉，让 40px 的 WindowToolbar 兼任标题栏：BrowserWindow 用 titleBarStyle 'hidden' + titleBarOverlay（高 40）+ autoHideMenuBar，系统窗口按钮叠在工具栏右端；工具栏与日志抽屉用 env(titlebar-area-x/width) 给窗口按钮让位；渲染端主题经 nontica:setTheme 上报，主进程用 setTitleBarOverlay 同步按钮区配色。窗口选项与颜色映射抽成不依赖 electron 的纯函数并单测；规范与 README 已同步，任务已归档。

### Main Changes

- main/window-options.ts：titleBarOptions / overlayOptions / overlayColors / isResolvedTheme；tray.ts createWindow 加 autoHideMenuBar 并展开窗口选项，非 mac 构造后立即 setTitleBarOverlay
- 新增 IPC nontica:setTheme（guard + 值校验，非 mac 才生效）；NonticaBridge 增 setTheme 与只读 platform（preload 的 process.platform），渲染端不再用 navigator.platform
- components/shell/titlebar-safe-area.ts 集中 env(titlebar-area-*) 安全区公式，WindowToolbar 去掉 platform 分叉、留位全部用 padding；AppRail Brand 加 app-drag；LogDrawer 改为 top-10 起

### Git Commits

| Hash | Message |
|------|---------|
| `c680e93` | feat(desktop): integrated title bar — titleBarStyle hidden + Window Controls Overlay |
| `187d420` | docs(desktop): spec and README for the integrated title bar |

### Testing

- [OK] pnpm -C desktop exec tsc --noEmit：0 错误
- [OK] pnpm -C desktop test：52 文件通过 / 1 跳过，684 用例通过 / 7 跳过（supervisor.integration 需 NONTICA_ACCEPT=1）
- [OK] pnpm -C desktop build：成功产出 out/main/index.cjs 与 out/preload/index.cjs

### Status

[OK] **Completed**

### Next Steps

- 实机验证未做（本会话无显示环境）：需在有桌面的机器上 pnpm -C desktop dev 核对 AC1–AC4、AC6、AC8（拖拽移动窗口、最小化/最大化/关闭隐藏到托盘、亮暗主题切换后按钮区变色、动作区与日志抽屉不被按钮遮挡、Alt 唤出菜单栏）
- mac 的 trafficLightPosition { x: 68, y: 13 } 是按 Electron 45.5.0 源码推导的，未经真机验证
- desktop/electron.vite.config.ts 的 4 行改动（renderer 固定端口 5173）不属于本任务，仍未提交


## Session 38: fix(desktop): 已归档对话 Tab 按 conversation 帧重拉
<!-- trellis-session: v=2 fp=c8825f69dc514552 -->

**Date**: 2026-12-06
**Task**: fix(desktop): 已归档对话 Tab 按 conversation 帧重拉
**Branch**: `main`

### Summary

用户归档若干对话后切「已归档」Tab 看到空态。远端实测 GET /conversations?archived=1 返回全部 9 条，数据未丢。根因：useArchivedConversations 的 effect 只依赖 snapshotRevision，而 ui:snapshot 仅在 WS 连接时发一次，归档/恢复帧只 bump conversations revision → 已归档列表停留在挂载时的结果。修复：realtime.ts 新增 getConversationsRevision、hooks.ts 新增 useConversationsRevision、useArchivedConversations deps 加 conversationsRevision，并把行按 workspace 归属（{workspaceId, rows, loaded}）：首次加载显示「正在加载…」、重拉原地替换、重拉失败保留旧行只 toast、切 workspace 不残留旧行（reviewer 指出的两个 Should fix）。+5 用例（归档帧出现 / 恢复帧消失 / 重拉中与失败保留旧行 / 切 workspace / store 三写路径 bump revision），tsc 0 errors，vitest 689 passed。spec：state-management §Archived rows 去掉从未实现的 reloadTick 描述并记录新语义；hook-guidelines 增加 revision hook 选型规则（跟随 ui:conversation 帧的列表必须用 conversationsRevision 而非 snapshotRevision）。遗留：AC6 手工验证（桌面端连远端归档/恢复一条）由用户进行。

### Git Commits

| Hash | Message |
|------|---------|
| `c909dbb` | fix(desktop): archived conversations tab refetches on conversation frames |

### Status

[OK] **Completed**


## Session 39: 执行过程块化布局 + thinking 尾行摘要（12-09-activity-rollup-thinking-tail）
<!-- trellis-session: v=2 fp=79a38d426965572d -->

**Date**: 2026-12-09
**Task**: 执行过程块化布局 + thinking 尾行摘要（12-09-activity-rollup-thinking-tail）
**Branch**: `main`

### Summary

对话/issue transcript 的执行过程优化：thinking 折叠行改为显示最后一个非空行（thinkingSummary），流式时跟到最新一行；中间文本不再进执行过程列表，改为按时间顺序渲染为独立 Markdown 块。round-layout.ts 的 RoundSegment 改为有序块列表 blocks:(ActivityBlock|TextBlock)[]，Activity 联合移除 text，activities/result/resultRange 保留为派生字段；status 丢弃与 tool_group 分组改为按 activity 块做，丢弃后剪除空块；光标只落在最后一轮的 final 文本块，中间文本与最终回复同样式（D3）。MessageStream 抽出 AssistantBlock 按 blocks.map 渲染，ConversationView 直播轮 nodeKey 改以 blocks.length 计。纯渲染层，不改 store/协议/daemon/DB。tsc 0 错误，vitest 710 用例通过（+6）。reviewer 探针逐帧验证流式 key 稳定性。规范：重写 component-guidelines.md「Message stream」节。真机点验未做（无 display）：需在 Electron 里确认多段文本顺序、Markdown 渲染与光标位置。

### Git Commits

| Hash | Message |
|------|---------|
| `b07487b` | feat(desktop): 执行过程块化布局，thinking 摘要显示最新行 |

### Status

[OK] **Completed**


## Session 40: 发布地基：git tag 版本注入 + 三端兼容闸门（12-09-release-version-foundation）
<!-- trellis-session: v=2 fp=7291120a9cd36079 -->

**Date**: 2026-12-10
**Task**: 发布地基：git tag 版本注入 + 三端兼容闸门（12-09-release-version-foundation）
**Branch**: `main`

### Summary

从「三端怎么发布、用户怎么更新」的讨论收敛出第一步：统一版本号 + server 兼容闸门。D1–D9 决策：版本唯一来源是 git tag（x.y.z 无 v），--exact-match --dirty 不命中一律 dev；daemon 版本走 X-Client-Version 头（闸门唯一数据源）+ daemon_version 落库（展示）；server 四个可选 env（MIN/LATEST_DAEMON/CLIENT_VERSION，非空严格 x.y.z 否则启动失败）；低于 min 的 daemon 全部 /api/daemon/* 得 426 + Retry-After + X-Nontica-Min-Daemon-Version，dev 与旧 daemon 永远放行（60s 日志限流）；daemon 遇 426 在 register/poll/WS-dial 三处等待不退出（避免 systemd 拉起风暴）；心跳 ack 带 latest_daemon_version 全链路打通（软提示）；/api/health 加 service:nontica 身份键，desktop isNonticaHealth 改身份法并保留旧 server 回退；desktop 用构建期 __VERSION__ 替代 app.getVersion()，远程模式拉 health 显示「桌面端过旧」横幅；打包 set-version → check-bin-version 机械核对内嵌 server 版本 → 成败都还原。实现：Go 侧与 desktop 侧两个 worker 并行；worker 纠正了 design 两处错误假设（pnpm 失败不跑 postdist → dist.mjs 编排器兜底；IsPermanent 对专用错误类型返回 false 会导致 postJSONRetry 快速重试）。Go worker 第一次在 AC3 tag 流程上被看门狗终止（工作区本身脏，--dirty 必然命中），换干净 worktree 用 git add -A 快照后 6 场景全过。顺手修了 supervisor.integration.test.ts 自 11-29 起打 404 路由的 thisDaemonOnline。AC1–20 除 AC15 的 electron-builder 阶段（项目只支持 Linux 打包，macOS 不可跑）外全部验证；HEAD 干净 checkout 独立复验通过。与 12-08-agent-project-binding 在 7 个文件交叉，用 patch 级拆分只提交本任务 hunk（暂存区 0 处 12-08 标识、独立构建测试通过）。已知回退：旧 desktop 探新 server 报「端口被占用」（排除法看到 version 键），同机触发、换 AppImage 即解。注意：git describe --dirty 不检查未跟踪文件，打 tag 前 git status 必须全空。仓库尚无 tag，首次发版需手动打。

### Git Commits

| Hash | Message |
|------|---------|
| `5254221` | feat: 发布地基——git tag 版本注入 + 三端兼容闸门 |

### Status

[OK] **Completed**


## Session 41: run 转录加载更多计数失真：thinking 按行缓冲 + 按轮切窗
<!-- trellis-session: v=2 fp=145916011f061643 -->

**Date**: 2026-12-10
**Task**: run 转录加载更多计数失真：thinking 按行缓冲 + 按轮切窗
**Branch**: `main`

### Summary

修复 RunBlock 转录「加载更多（前 N 条）」N 动辄数千：根因是 thinking_delta 逐 delta 落一行 task_message，而渲染层只合并成一两个执行过程块。A 层 internal/agent/pi_thinking.go 按行缓冲（每行含结尾 \n，8 KiB UTF-8 安全强制切发，thinking_end/turn_start/流末 flush，thinking_end.content 刻意不对账），pi.go 五处接线，text 路径零改动；B 层 round-window.ts 让 MessageStream 窗口从 500 行改为 50 轮、切在轮边界，文案改「加载更早的 N 轮」，兼容历史碎片。首次用 git worktree 隔离并行任务（主工作区有 12-08 的 43 个脏文件），两个 worker 并行实施，reviewer 变异测试发现源码 guard 被分支注释绕过——重写为剥注释 + piDirectSend + 同缩进闭合括号切分，三种变异实证全抓；补 piThinkingCut 非法 UTF-8 死循环防御。门禁：go test -race 189 通过、tsc 0、vitest 54 文件/721 通过。spec 三处同步（backend Message kinds + Thinking 粒度 code-spec；frontend E1 + Long histories）。AC11 真机清单待用户验证。坑：worktree 里 pnpm exec 因外链 node_modules 触发 deps 校验失败，改走 ./node_modules/.bin；@non/ui codeload tarball 与 lockfile sha512 不符，未动 integrity。

### Git Commits

| Hash | Message |
|------|---------|
| `e8be08f` | feat(agent): thinking 按行缓冲入库 |
| `eaa153f` | fix(desktop): run 转录「加载更多」按轮计数 |

### Status

[OK] **Completed**


## Session 42: Agent 绑定到项目（工作区 Agent 除外）：收尾——五段提交 + 归档
<!-- trellis-session: v=2 fp=4ed5b7e97bfc023a -->

**Date**: 2026-12-10
**Task**: Agent 绑定到项目（工作区 Agent 除外）：收尾——五段提交 + 归档
**Branch**: `main`

### Summary

收尾 12-08-agent-project-binding：按依赖顺序拆成 5 个提交（db 迁移 017 + sqlc / handler API + 对话自动带出 + 删项目重播 / nontica_api + CLI / desktop / README + spec）。提交前重跑全量质量门：go build/vet/gofmt 空、go test ./... -p 1 全绿、handler -v 98 PASS / 0 SKIP（真库 5433 已到 017，避开 newTestPool 连不上即 Skip 的假绿陷阱）、golangci-lint 13 条 = HEAD 基线增量 0、tsc 0、vitest 736 通过、make sqlc 重跑无额外 diff。评审 PASS-with-nits，N1–N9 已处置，AC1–AC15 全勾。归档时 task.py 因 branch==base_branch==main 拒绝，按仓库惯例（近 5 个任务同样直接在 main 上完成）加 --skip-branch-validation；脚本自动提交失败（任务目录从未被 git 跟踪，git add 旧路径不匹配），文件已 staged，按同格式手动补 chore(task): archive 提交。desktop/electron.vite.config.ts（固定 5173 端口）仍是用户本地预存改动，第 6 次确认不属于本任务、未纳入提交。

### Main Changes

- feat(db) 8b9e051：迁移 017 agent.project_id（SET NULL）+ idx_agent_project；UpdateAgent 三态用 CASE + unset_project；ListAgentsByProject / GetProjectInWorkspace；sqlc 生成物同步
- feat(api) 5149da0：POST/PATCH agents 的 project_id（四条 400 文案）；updateAgentParams 的 "" 分支不再中途 return（原会吞掉 {runtime_id:"",project_id:""} 的解绑）；CreateConversation 按 agent 带出项目、不一致 400 在事务内；DeleteProject 删前读、提交后重播 agent 再发 project_deleted
- feat(tools) ac030cc：nontica_api create/update_agent 的 project_id、list_agents 标注项目、工作区简报不再写「当前项目」；CLI agent create/update --project、list PROJECT 列、conversation create 输出自动带出提示
- feat(desktop) d805386：Agent 类型带 project_id；AgentDialog 所属项目 Select（NO_PROJECT 哨兵、diff-only PATCH、Nino 禁用）；AgentsPage 项目列；NewConversationDialog 自动带出 + manualProjectId 恢复用户手选
- docs 31c340c：README API 表 / CLI / 工具说明；spec 四处（database: params builder 不得中途 return；quality: Agent ⇄ project binding 一节；index: 绿必须意味着 DB 测试真的跑了；frontend: 绑定的 UI 契约）

### Git Commits

| Hash | Message |
|------|---------|
| `8b9e051` | feat(db): agent 绑定项目迁移 017 与 sqlc 查询 |
| `5149da0` | feat(api): agent project_id 与对话创建按 agent 带出项目 |
| `ac030cc` | feat(tools): nontica_api 与 CLI 支持 agent 的 project_id |
| `d805386` | feat(desktop): Agent 所属项目与新建对话按 agent 带出项目 |
| `31c340c` | docs: README 与 spec 记录 agent 项目绑定 |

### Testing

- [OK] go test ./... -count=1 -p 1 全绿；internal/handler -v 98 PASS / 0 SKIP（DATABASE_URL 指向 localhost:5433 真库）
- [OK] golangci-lint 13 条与 HEAD 基线逐文件一致（增量 0）；tsc --noEmit 0；vitest 54 文件 736 passed / 7 skipped
- [OK] make sqlc 重跑无额外 diff；真库 schema_migrations 到 017+，agent.project_id 列与 SET NULL FK 存在

### Status

[OK] **Completed**

### Next Steps

- desktop/electron.vite.config.ts 的 strictPort 5173 仍是任务外本地改动，留待用户自行决定
- 12-09-agents-master-detail（planning）依赖本任务的 AgentDialog 项目 Select，规划时以其为基线


## Session 43: Agents 页 master-detail：左侧列表 + 右侧内嵌编辑表单
<!-- trellis-session: v=2 fp=d4a5ce1e279c3913 -->

**Date**: 2026-12-10
**Task**: Agents 页 master-detail：左侧列表 + 右侧内嵌编辑表单
**Branch**: `main`

### Summary

把 Agents 页从单列 DataTable + 弹窗改成与 Issues / 对话一致的 master-detail：左侧 SidebarPanel 两行式 agent 列表（名称 + 工作区徽章 / 项目·模型 + runtime 状态点），右侧是内嵌可编辑表单。AgentDialog 删除，表单逻辑迁到 AgentForm.tsx + agent-form.ts；store 加 selectedAgentId（独立 revision key agentSelection）；页面派生有效选中、创建成功先 upsertAgent(response) 再 selectAgent。评审两轮修掉两个真 bug：保存在途时切到新建会丢输入（alive ref 丢弃卸载后的结果）、页面级 deleting flag 会禁掉别的行的删除按钮（下沉为表单局部 state）。spec 五个文件同步（Settings form 节重写、新增 Agents master-detail 节）。tsc 0 错，vitest 757 passed（基线 736）。未做：手动 UI 过一遍（无显示环境）。

### Git Commits

| Hash | Message |
|------|---------|
| `6eb08d3` | feat(desktop): Agents 页改为左侧列表 + 右侧内嵌编辑表单 |
| `93c607e` | docs(spec): 记录 Agents master-detail 与内嵌设置表单约定 |

### Status

[OK] **Completed**


## Session 44: 设置页 master-detail：左侧模块列表 + 右侧详情（去弹窗）
<!-- trellis-session: v=2 fp=4849e1960389d316 -->

**Date**: 2026-12-10
**Task**: 设置页 master-detail：左侧模块列表 + 右侧详情（去弹窗）
**Branch**: `main`

### Summary

把桌面端设置从 AppDialog 弹窗改为一级视图 settings：AppRail 底部入口（aria-pressed 选中态）切到 SettingsPage——左侧 SidebarPanel（nontica.sidebar.settings）列出 SECTIONS 注册表里的模块，右侧渲染选中模块详情；ConnectionSettings 经 git mv 改为无 props 的 ConnectionPanel（三段式内嵌面板，删「关闭」按钮与关闭动作，表单逻辑 / 字段 id / 文案不变）。画布分支把 settings 排在 onboarding 与「未选 workspace」之前，远程 token 失效时设置页仍是可进入的自救入口。评审抓到一个真问题：给叶子面板补的 3 条「卸载后响应被丢弃」用例是空测试——React 19 对已卸载组件的 setState 静默 no-op，删掉守卫照样绿。处理：守卫抽成共享 useAlive()（AgentForm 一并改用），契约由 useAlive.test 锁住，面板侧只测 toast / redial 两个不受守卫的例外；用「把守卫写过头」反向验证过新用例确实会红。spec 四个文件同步（新增 §Settings page 与 §Alive guard on a leaf panel，测试规则加「删掉被测代码测试必须变红」）。tsc 0 错，vitest 57 文件 769 passed（基线 757）。未做：真实渲染人工验证（无显示环境）。归档时分支校验按 12-09 先例用 --skip-branch-validation（任务目录从未被跟踪，脚本自动提交失败后手动补提交）。

### Git Commits

| Hash | Message |
|------|---------|
| `9082b05` | feat(desktop): 设置页改为左侧模块 + 右侧详情布局（去弹窗） |
| `c5c9cb0` | docs(spec): 记录设置页 master-detail 与叶子面板存活守卫的可测性约定 |

### Status

[OK] **Completed**


## Session 45: 设置页「通用」模块：主题切换（12-10-settings-general-theme）
<!-- trellis-session: v=2 fp=aa2a060f756fd068 -->

**Date**: 2026-12-10
**Task**: 设置页「通用」模块：主题切换（12-10-settings-general-theme）
**Branch**: `feat/settings-general-theme`

### Summary

设置页 SECTIONS 新增「通用」并排首位：GeneralPanel 以 RadioGroup 接 @non/ui useTheme，浅色/深色/跟随系统选即生效（localStorage['theme'] + html.dark），无保存、无底部动作条，主进程零改动。连接横幅「打开连接设置」经 SettingsPage 的 initialSection 一次性初值直达「连接」；评审发现用户可能已停在设置页（setView 同值 no-op）或已在页内切过模块，改为 App 持有进入意图并以每次点击递增的 key 强制重挂载——变异验证证明按 section 派生 key 不够。kit 主题 store 为模块级缓存，回显测试须 resetModules + 动态 import。tsc 0 错误，782 用例通过（+13）；既有 ConnectionPanel.test.tsx:283 未处理 rejection 非本任务引入。分支 feat/settings-general-theme。

### Git Commits

| Hash | Message |
|------|---------|
| `2271c1c` | feat(desktop): 设置页新增「通用」模块，提供浅色/深色/跟随系统主题切换 |
| `61a3331` | docs(spec): 记录设置页「通用」模块、入口意图重挂载与主题 store 测试约定 |

### Status

[OK] **Completed**
