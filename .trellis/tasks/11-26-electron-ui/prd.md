# Electron 桌面 UI（React + @non/ui）

## Goal

为 nontica 提供本地桌面应用：用户在桌面里创建任务、实时看到 pi agent 的执行过程（流式输出 / 工具调用）、取消或插话。应用自托管 server 与 daemon 进程，Go 二进制随安装包分发，用户不需要手工敲命令行或装 Go 工具链。

## Background

### nontica 后端现状（已核实，commit 372cc13）

- Go 1.26，`cmd/server`（chi）+ `cmd/nontica`（CLI / daemon）+ `cmd/migrate`（go:embed 编号迁移，独立二进制）+ Postgres（sqlc）。AC1–AC11 已验收，见 `.trellis/tasks/archive/2026-11/11-26-pi-scheduler-mvp/`。
- 人类 API（`cmd/server/main.go:106-119`，可选 `HUMAN_TOKEN`，默认只听 `127.0.0.1:8080`）：`POST/GET /api/agents`、`GET /api/runtimes`、`POST/GET /api/tasks`、`GET /api/tasks/{id}`、`GET /api/tasks/{id}/messages?after_seq=`、`POST /api/tasks/{id}/cancel`、`POST /api/tasks/{id}/steer`、`GET /api/health`。
- 状态机：`queued → dispatched → running → completed | failed | cancelled`；取消两阶段（先写 `cancel_requested_at`，daemon `cancel-ack` 后才 `cancelled`）；失败自动重试（`attempt/max_attempts`，子任务 `parent_task_id`）。
- 响应 DTO：`taskResponse`（`internal/handler/handler.go:213`）、`messageResponse`（`:270`，`seq` 单调，`type ∈ text|thinking|tool_use|tool_result|status|error`，`output_truncated` 三态）、`agentResponse`（`:161`）、`runtimeResponse`（`:187`）。
- **没有人类侧实时通道**：`handler.Notifier`（`internal/handler/notifier.go:15-17`）只有 3 个面向 daemon 的方法；任务终态、消息落库、runtime 状态变化都没有对外广播。
- 消息落库 `CreateTaskMessages` 是 `:execrows`（不返回行），`ListTaskMessages` 已支持 `after_seq` 渐进读取。
- 进程相关：daemon 配置可被 `NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN` 环境变量覆盖（无需改写 `~/.nontica/config.yaml`）；server 启动不自动迁移（只 ping DB，`cmd/server/main.go:44`）；daemon 身份在 `~/.nontica/daemon.id`，日志追加到 `~/.nontica/daemon.log`；server 配置全部来自环境变量（`internal/config/config.go`），`DATABASE_URL` 必填。
- **health 契约（实现期核实）**：nontica `GET /api/health` 只返回 `{"status":"ok"}`，没有 `version` / `db` 字段。规划期把本机 8080 上 docker 容器 `quant-web` 的 health（`{"status":"ok","version":"0.1.0","db":{"connected":true,"user_version":6}}`）误当成了 nontica——supervisor 以「恰等 `{"status":"ok"}`」判 nontica，形状不符即 `port-in-use`。
- 构建现状：`make build` 只做 `go build ./...`；`bin/nontica` 由 `make build-cli` 产出（已 gitignore）；**server / migrate 没有构建目标**。
- 后端缺口：无 agent 删除 / 修改接口。

### @non/ui（`@non/ui` v0.5.0，`/home/non/Projects/non-ui-kit`）

- React 19 + Radix + Tailwind v4，**源码直出**（无 dist，消费方必须是 Vite）；peerDeps 只有 `react` / `react-dom`；通过 git tag 分发（`github.com/Nondirectional/non-ui-kit#vX.Y.Z`，当前 `v0.5.0`）。
- 消费方必配：`vite.config.ts` 的 `optimizeDeps.exclude: ['@non/ui']` + 配对 `include`；`index.css` 的 `@import '@non/ui/tokens.css'` + `@source` 指向包内 `src`；`ConfirmProvider` / `ToastProvider` / `TooltipProvider` 挂根；`index.html` 需防白闪脚本。
- 现有组件可覆盖：列表（`DataTable` / `Pagination` / `FilterBar` / `EmptyState` / `Badge` / `StatusDot`）、表单（`Input` / `Textarea` / `Select` / `FormField` / `AppDialog`）、布局（`NavItem` / `PageHeader` / `SplitPane` / `Disclosure` / `Tabs` / `Card`）、反馈（`Toast` / `useConfirm` / `Banner`）、工具（`JsonView` / `DiffView` / `useTheme` / `ThemeToggle` / 35 个图标）。
- 缺口：无虚拟列表 / 日志流组件；无目录选择器（Electron 侧补）。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | React + **@non/ui**；库不满足时直接修改组件库仓库升级（跨仓允许） | 用户 |
| D2 | **不接受 API 轮询**：实时数据必须走推送 | 用户 |
| D3 | **自托管**：Electron 拉起并管理 server + daemon 进程 | 用户 |
| D4 | **实时通道 = WebSocket**：人类侧 `GET /api/ws`，鉴权沿用 `HUMAN_TOKEN` | 用户 |
| D5 | **首期范围 = 任务纵向切片**；agent / runtime 只读 | 用户 |
| D6 | **日志渲染 = Markdown + 工具调用折叠行**，不做 diff | 用户 |
| D7 | **托盘常驻**：关窗口只隐藏；托盘退出才停服务 | 用户 |
| D8 | **二进制内嵌**：Go 二进制作为 `extraResources` 随安装包分发；应用不触发 Go 构建 | 用户 |
| D9 | **不内嵌 Postgres**：应用配置连接串（环境变量 `DATABASE_URL` 优先，否则 `~/.nontica/desktop.json`），首启连不上给引导 | 用户 |
| D10 | UI 语言 = **简体中文**（与 CLI / README 一致） | 默认（用户未反对） |

## Requirements

### R1 人类侧 WebSocket（后端）

- `GET /api/ws`，与 daemon WS（`/api/daemon/ws`）并存；`HUMAN_TOKEN` 非空时要求 `Authorization: Bearer`（浏览器 `WebSocket` 不能带 header，故也接受 `?token=` query，与 header 等价校验）。
- 下行帧信封 `{"type": "...", "payload": {...}}`，事件集：
  - `task.upserted`：任务创建 / claim / start / 取消请求 / 终态 / 重试子任务，payload 为完整 `taskResponse`（幂等 upsert，客户端不需要做 diff）。
  - `task.messages`：payload `{task_id, messages: messageResponse[]}`，按 `seq` 递增；只推**新落库**的行（`CreateTaskMessages` 改为 `RETURNING`）。
  - `runtime.upserted`：runtime 上下线 / 注册，payload 为 `runtimeResponse`。
- 连接建立时服务端先推 `snapshot`（全部任务 + runtime 的当前状态），客户端以此对账；之后只收增量。
- 断点续传：客户端可发 `{"type":"subscribe","task_id":"…","after_seq":N}`，服务端把 `seq > N` 的历史消息以 `task.messages` 补发后再进入实时（复用 `ListTaskMessages(after_seq)`）。
- 推送语义：at-most-once、可丢（慢客户端被逐出，客户端靠重连 + `snapshot` + `after_seq` 补齐）；**所有事件必须在 DB 提交成功之后才发**。
- 写操作仍走 HTTP；WS 上行仅 `ping` / `subscribe`。

### R2 应用壳与进程托管（Electron main）

- **二进制解析**：打包态从 `process.resourcesPath/bin/` 读取 `nontica-server` / `nontica` / `nontica-migrate`；开发态从仓库 `desktop/bin/` 读取（由 Makefile `build-desktop` 产出）。找不到二进制 → 状态「不可用」+ 明确提示，不崩溃。
- **配置**（`~/.nontica/desktop.json`，首次启动自动生成）：`database_url`（空则回退环境变量）、`port`（默认 8080）、`daemon_token`（首启随机生成）、`human_token`（空 = 不鉴权）、`max_concurrent`（默认 4）、`pi_executable`（默认 `pi`）。
- **启动序列**：读配置 → `nontica-migrate -dsn <url>`（失败 → 状态「数据库不可达」+ 引导）→ 若 `http://127.0.0.1:<port>/api/health` 已通则复用已有 server（跳过本进程拉起）→ 否则 spawn `nontica-server`（env：`DATABASE_URL` / `PORT` / `BIND_ADDR=127.0.0.1` / `DAEMON_TOKEN` / `HUMAN_TOKEN`）→ 轮询 health（上限 15s）→ spawn `nontica daemon start --foreground`（env：`NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN` / `NONTICA_MAX_CONCURRENT` 若支持、否则 `--config` 指向应用生成的配置）。
- 进程状态机：`stopped → starting → running → degraded(异常退出)`；`exit` 事件触发 `degraded` + 日志；UI 提供「重启」。
- 日志：server / daemon 的 stdout+stderr 行级追加到 `~/.nontica/desktop.log`（带前缀）；界面「日志」抽屉可查看尾部 N 行。
- 生命周期（D7）：关窗口 → `hide()`；托盘菜单「显示主窗口 / 重启服务 / 退出」；退出 = daemon SIGTERM → 等待 ≤35s → server SIGTERM → `app.quit()`。
- 安全：`contextIsolation: true`、`nodeIntegration: false`、`sandbox: true`；preload 通过 `contextBridge` 暴露 `window.nontica`（`getStatus` / `onStatus` / `restart` / `quit` / `selectDirectory` / `openLogPath` / `getConfig` / `saveConfig`），不暴露 `ipcRenderer` 本体。
- 单实例锁（`app.requestSingleInstanceLock`）。

### R3 任务视图

- 列表：状态（`StatusDot` + 中文标签）、prompt 单行摘要、agent 名、创建时间；按创建时间倒序；活动任务（`dispatched` / `running` / 取消中）置顶。筛选：全部 / 进行中 / 已完成 / 失败 / 已取消。
- 详情：prompt（Markdown）、cwd、model / thinking、状态、时间线（created / dispatched / started / completed）、attempt、`error`、`result`（`JsonView`）、work_dir。
- 消息流（D6）：`text` Markdown 渲染（代码块语言标签 + 复制）；`thinking` 默认收起；`tool_use` / `tool_result` 按 `call_id` 配对为一行摘要（工具名 + 关键参数），展开显示 input / output（JSON 用 `JsonView`），`output_truncated=true` 显示「已截断」；`status` / `error` 系统行。
- `seq` 去重排序；自动滚到底，用户上滚后暂停并显示「回到底部」；切换任务不白屏（先历史 `after_seq` 再实时）。
- 文案中文。

### R4 任务操作

- 新建对话框：prompt（必填）、cwd（手输 + 系统目录选择器）、agent（`Select`，可选）、model（可选，自由文本 `provider/id`）、thinking（`Select`：off / minimal / low / medium / high）。提交 → `POST /api/tasks` → 新任务经 WS 立即出现。
- cancel：`queued` 直接终态；`dispatched` / `running` 显示「取消中」（`cancel_requested_at` 非空且未终态），按钮禁用直到终态。
- steer：仅 `running` 可用；提交后显示「已发送」，toast 确认。

### R5 agent / runtime（只读）

- runtime 在线状态：头部 `StatusDot`（在线 / 离线），来自 `runtime.upserted` + `snapshot`。
- agent：新建任务的选项来源（HTTP 一次拉取，WS `snapshot` 时一并下发）。

### R6 工程与构建

- 代码位置：`desktop/`（独立 `package.json`，不并入 Go module；根 `.gitignore` 增加 `desktop/node_modules`、`desktop/dist`、`desktop/release`、`desktop/bin`）。
- 栈：electron + vite-plugin-electron（或等价）+ React 19 + TypeScript strict + Tailwind v4 + `@non/ui@github:…#v0.5.0`；Markdown 用 `react-markdown` + `remark-gfm`，代码高亮用 `shiki`（或 `highlight.js`，实现时按包体选择）。
- 打包：electron-builder，`extraResources: bin/`；Linux 优先（本机），mac / win 配置留空壳。
- Makefile：`build-desktop`（`go build -o desktop/bin/...` 三个二进制）；`desktop-dev`（pnpm dev）。
- `@non/ui` 缺组件 → 在组件库仓库新增并打 tag，nontica 升级引用。

## Acceptance Criteria

- [x] AC1 **构建**：`make build-desktop` 产出 `desktop/bin/{nontica-server,nontica,nontica-migrate}`；`pnpm -C desktop build`（tsc + vite）通过；`pnpm -C desktop dist` 产出含 `resources/bin/` 三二进制的安装包。 已验：`make build-desktop` 产出三二进制；`tsc` 0 错误、`build` 通过、`dist` 产出含 `resources/bin/` 的 Linux 包（electron 缓存目录名不匹配导致重下载挂死，已修，见 implement 4.2）。
- [x] AC2 **冷启动**：删除 `~/.nontica/desktop.json` 后首次启动 → 自动生成配置 → 迁移成功 → server health 通 → daemon 注册 → 头部 runtime 显示「在线」（≤ 20s）。 已验（`NONTICA_ACCEPT=1` 真实二进制集成测试）：冷启动 406ms → running，daemon 注册；头部「在线」的界面点验需有显示环境。
- [x] AC3 **复用已有 server**：先手动起一个 nontica server 占目标端口（本机 8080 被 `quant-web` 容器占用，验收用 `desktop.json` 的 `port: 18080`），再启动应用 → 不重复拉起、状态「运行中」、无端口冲突错误；另验证 8080（quant-web）场景 → 「端口被占用」而非误复用。 已验（集成测试，含反例）：复用不重复拉起；quant-web 形状的 8080 → `degraded(port-in-use)`，绝不误复用。
- [x] AC4 **数据库不可达引导**：`desktop.json` 填错误 `database_url` → 状态显示「数据库不可达」+ 给出 Docker 一行命令与修改入口，应用不崩溃。 已验（集成测试）：错 DSN → `db-unreachable` 不崩溃，改对后恢复。界面引导文案与「修改入口」的点击需有显示环境。
- [x] AC5 **WS 实时**：打开应用后用 CLI `nontica task create` → ≤ 1s 内列表出现新任务（无任何 HTTP 轮询，DevTools Network 可证）；状态 queued → dispatched → running → completed 均由推送驱动。 已验（Go WS 客户端 + 真实 server/daemon/pi，端口 18091）：`ui:task` 推送 queued +8ms → dispatched +10ms → running +14ms；零 HTTP 轮询。列表 ≤1s 出现为设计推论 + store 单测，未在真实窗口计时。
- [ ] AC6 **流式消息**：任务详情实时追加 text / tool 消息，`seq` 严格递增无重复；工具调用显示为可展开摘要行；`output_truncated` 标记可见。 **未真机点验**：`seq` 去重排序、tool 配对、已截断标记均有 vitest（realtime / pair-tool-calls / MessageStream），后端 `ui:messages` 已实测推送；但「任务详情实时追加」的界面表现未在有显示环境里看过。
- [ ] AC7 **断点续传**：任务运行中刷新渲染进程（Ctrl+R）→ 重连后历史消息完整（`after_seq` 或全量），不丢不重，随后继续实时。 **未真机点验**：重连 + `after_seq` 续传逻辑有 ws 单测（9 例）且服务端 subscribe 补发有 Go 测试；Ctrl+R 后「不丢不重」未在真实窗口验证。
- [ ] AC8 **新建**：对话框填写 prompt + 选目录 + 选 agent → 提交 → 列表立即出现；目录选择器为系统原生对话框。 **未真机点验**：`NewTaskDialog` 有 6 例组件测试（校验、提交、目录选择器走 IPC），`POST /api/tasks` → `ui:task` 链路已实测；系统原生目录对话框需有显示环境。
- [x] AC9 **取消**：running 任务点取消 → 显示「取消中」→ ≤ 5s 内变 `cancelled`（依赖既有 daemon 取消链路）；取消中按钮禁用。 已验（后端链路）：running → `POST /cancel` → 3.25s 内 `cancelled`；「取消中」态由 `isCancelRequested` 推导并有单测，按钮禁用逻辑在组件测试中。界面点击需有显示环境。
- [ ] AC10 **插话**：running 任务发送 steer → toast「已发送」→ pi 下一轮收到（messages 出现 user 消息）。 **未真机点验**：steer 的 HTTP 调用与 toast 文案有组件测试；pi 下一轮收到 user 消息在 pi-scheduler-mvp 已用真实 pi 验过（AC6），本任务未重跑端到端。
- [ ] AC11 **托盘**：关窗口 → 窗口隐藏、托盘图标在、任务继续跑（CLI 可查状态仍 running）；托盘「退出」→ daemon 优雅退出（在跑任务终态上报）→ server 退出 → 进程全部消失。 **未真机点验**：关窗口隐藏 / 托盘菜单 / 退出顺序在 tray.ts 实现并有单测覆盖退出顺序（daemon ≤35s → server ≤10s）与「stop 后零残留」（集成测试）；托盘图标与窗口隐藏需有显示环境。
- [x] AC12 **进程异常**：手动 `kill -9` daemon 进程 → UI 状态变「异常」+ 日志可见；点「重启」恢复在线。 已验（集成测试）：`kill -9` daemon → `degraded(daemon-exited)` → restart → 恢复 running。
- [x] AC13 **单元测试**：Go 侧 WS hub / 事件挂钩有测试；desktop 侧状态归约与消息去重有 vitest；`go test ./...` 与 `pnpm -C desktop test` 全绿。 已验：`go test -race -count=1 ./...` 全绿（uiws 10 / handler / middleware 测试在内）；`pnpm -C desktop test` 12 文件 123 passed / 7 skipped（集成测试默认 skip）。
- [x] AC14 @non/ui 升级（如有）已打 tag 且 nontica 引用新 tag；README 补「桌面应用」启动说明。 已验：组件库未改动，无需发 tag；`@non/ui` 以 commit `46274ef…` 引用（用户决定），冷安装（无代理、独立 store）31s 成功；README「桌面应用」章节已补。

## Out of Scope

- agent 增删改页、设置页（配置文件手改）、系统日志页面（仅抽屉查看）。
- 多 workspace / 多租户 / 登录；issue / project / 看板；diff 视图。
- 内嵌 Postgres；daemon 后台服务化（systemd / launchd）；自动更新。
- 应用内触发 Go 构建。

## Open Questions

- 无（技术细节由 design.md 确定）。
