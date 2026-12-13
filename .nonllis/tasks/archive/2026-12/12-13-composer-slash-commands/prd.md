# 输入框斜杠命令：识别 / 列出 / 补全 pi command（内置 + daemon 采集）

## Goal

在对话页与 issue 页的输入框里，行首输入 `/` 即列出当前 agent 在当前项目下**真正可用**的命令——nontica 内置命令（`/note`）、daemon 机器上 pi 的 prompt templates、skills（`/skill:name`）与扩展命令——并支持键盘补全；命令目录由 daemon 起短命 pi 探测 `get_commands` 得到，经 server 缓存并广播给 desktop。

## Background（已确认事实）

### 现有输入框与命令

- 输入框是 `@non/ui` 的 `ChatComposer`（受控 textarea，Enter 提交，`textareaProps` 透传给原生 textarea，`onKeyDown` 由组件接管；busy 时 Enter **仍**触发 `onSubmit`）。nontica 内没有自己的 composer 封装：`features/conversations/ConversationView.tsx` 与 `features/issues/IssueDetail.tsx` 各自直接使用它。
- 唯一已有的"命令"是服务端识别的 `/note`：`internal/handler/comment.go:112` 剥前缀并置 `notify=false`；`IssueDetail.tsx` 用 `composerText.startsWith('/note ')` 显示 `issue-note-hint`。**没有任何列出 / 补全**。对话页没有 `/note` 对应物。
- prompt 原样进 pi：issue 评论 → `task.prompt = comment.Body`（`comment.go:394`），对话 → `conversation.go:561`；daemon 用 stdin `{"type":"prompt","message":…}` 发出（`internal/agent/pi.go:428`）。pi 的 RPC `prompt` **会展开 `/template` 与 `/skill:x`**，所以用户输入 `/review …` 后 pi 直接能跑，daemon 的执行路径无需改动。
- pi RPC 有 `get_commands`，返回 `{name, description?, source: extension|prompt|skill, sourceInfo:{path, source, scope: user|project|temporary, origin, baseDir?}}`；内置 TUI 命令（`/model` 等）不在其中。`steer` / `follow_up` **不接受扩展命令**（只能 `prompt`）。

### daemon / server 现有基建

- daemon 起短命 pi 探测的先例：`internal/daemon/pi_models.go` `rpcModelProbe.ListModels`（`--mode rpc --no-session --offline --no-extensions`，进程组 kill、`WaitDelay`、stderr 逐行转 debug 日志、ctx 超时后关闭管道）。但它的 argv 是**硬编码**的，与真跑任务用的 `internal/agent/pi.go buildPiArgs` 不同。
- `buildPiArgs(ExecOptions)` 决定一个 pi 进程能看到哪些 templates / skills / 扩展命令：`--approve`（让仓库 prompts / skills 生效）、`--no-extensions` 与否、`-e` 路径、`--skill`、`--no-mcp` 与否。对应 agent 字段：`skills`、`extensions_inherit_pi`、`mcp_enabled` + `mcp`、`mcp_inherit_pi`（`internal/handler/daemon.go:505-509` 装进 `ClaimedTask`）。
- server → daemon 定向推送：`internal/daemonws/hub.go notifyFrame(runtimeID, …)`，`HubNotifier`（`internal/handler/notifier.go`）封装；daemon 侧事件分发在 `internal/daemon/wakeup.go readTaskWakeupMessages`（`case protocol.Event…`）。
- daemon → server HTTP 上报：`internal/daemon/client.go`（`ReportTaskContextUsage` 等同款），路由挂在 `cmd/server/main.go:252-277` 的 `/api/daemon` 组。
- REST 首屏 + 帧推送合并进 store 的先例：context usage（任务 12-13-context-usage-ring；迁移 `021_context_usage.up.sql`；`shared/protocol.ts` `ContextUsageSample`；store 的 `conversationUsageKey` / `issueUsageKey`；`ws.ts` 对帧做 shape guard + workspace guard；**不进 `ui:snapshot`**）。
- `agent_runtime` 表：`id, daemon_id, provider, status`；`agent.skills` 存 runtime 机器上的**绝对路径**，名字只能由 daemon 解析。

### desktop 规范约束

- 服务端数据只能进 `RealtimeStore`，选择器必须返回稳定引用（`.nonllis/spec/frontend/state-management.md`、`hook-guidelines.md`）；新增 `ui:*` 帧必须同步 `shared/protocol.ts`（`type-safety.md`）。
- 可关闭的浮层：Escape 挂在 document **bubble** 阶段，不 `stopPropagation()`（`component-guidelines.md` §FloatingMenu）。
- 「规范里写了数据流边但没有 wiring test = 等着被违反」——菜单打开时 Enter 只补全不发送必须有跨组件测试。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | 做**完整版**：desktop 补全基建 + daemon 采集 + server 缓存 / 广播 | 用户 |
| D2 | **仅行首** `/` 触发命令菜单（含空白后的行首；避免 `/Users/…` 误触） | 用户 |
| D3 | 必须列出 daemon 机器上用户自定义的 pi command（templates / skills / 扩展命令），因此目录由 daemon 探测，desktop 不读本地文件 | 用户 |
| D4 | 补全命令名后自动补一个空格，光标落在其后 | 用户 |
| D5 | skill 在列表里显示全名 `/skill:<name>`（与 pi 一致，补全结果可直接被 pi 识别） | 用户 |
| D6 | 探测触发：打开输入框（选中对话 / issue）自动触发一次，同一键 5 分钟内不重复；菜单里另有「刷新」项 | 用户 |
| D7 | runtime 离线 / 探测失败时**显示上次缓存**并标注「上次读取 <相对时间>」；从未有过则只显示内置命令 | 用户 |
| D8 | 扩展命令照常列出，但标注「运行中不可用」（pi 的 steer 不接受扩展命令） | 设计 |
| D9 | 探测 argv 走 `buildPiArgs`（去掉 `--session`、不发 prompt），与真跑任务的 pi 参数一致；不复用 `pi_models.go` 的硬编码 argv | 设计 |
| D10 | `/note` 服务端语义不变；补全只改文本，`IssueDetail` 的 `noteMode` 判断在补全后依然成立 | 设计 |

## Requirements

### R1 协议（`internal/protocol/messages.go` ↔ `desktop/src/shared/protocol.ts`）

- R1.1 `CommandInfo{Name, Description, Source("extension"|"prompt"|"skill"), Path, Scope("user"|"project"|"temporary"), Origin}`，wire 为 snake_case。
- R1.2 server → daemon 新事件 `daemon:request_commands`，payload `{request_id, runtime_id, agent_id, project_id, cwd, agent:{skills[], extensions_inherit_pi, mcp_enabled, mcp[], mcp_inherit_pi}}`（agent 配置**快照**随帧下发，daemon 不回查）。
- R1.3 daemon → server `ReportRuntimeCommandsRequest{request_id, runtime_id, agent_id, project_id, cwd, commands[], pi_version}` → `POST /api/daemon/runtime-commands`。
- R1.4 server → desktop 新帧 `ui:commands`，payload `{workspace_id, agent_id, project_id, runtime_id, cwd, commands[], pi_version, fetched_at}`；**不进 `ui:snapshot`**。
- R1.5 新读接口 `GET /api/workspaces/{wid}/commands?agent_id=&project_id=`（`project_id` 可空 = 工作区层对话），返回 `{commands[], fetched_at, runtime_id, pi_version} | null`；旧 server 404 时 desktop 退化为只显示内置命令。

### R2 daemon

- R2.1 `internal/agent/pi_commands.go` `ListCommands(ctx, executable, ExecOptions)`：按 `buildPiArgs` 组 argv（`SessionPath` 置空 → `--no-session`），cwd = 项目目录，env 同任务（`NONTICA_MCP_SERVERS` 等），启动后发 `get_commands`，读到对应 `response` 即返回并结束进程；超时 / 启动失败 / `success:false` 返回 error。进程组 kill、`WaitDelay`、stderr 转日志沿用 `pi_models.go` 的做法。
- R2.2 `wakeup.go` 处理 `EventDaemonRequestCommands`：按 payload 组 `ExecOptions` 探测 → `client.ReportRuntimeCommands`；失败只 `logger.Debug`，**不重试、不影响任务**。同一时刻只跑一个探测（后到的请求排队或合并，二者取其一并在 design 写明）。
- R2.3 `client.go` 新增 `ReportRuntimeCommands(ctx, req)`。
- R2.4 daemon 收到未知事件继续忽略（现有行为），旧 daemon 对 `daemon:request_commands` 无反应，desktop 侧表现为「一直在读取…」超时后回落缓存。

### R3 server

- R3.1 迁移 `022_runtime_commands.up.sql`：表 `runtime_commands(runtime_id, agent_id, project_id, cwd, commands JSONB NOT NULL, pi_version TEXT, fetched_at TIMESTAMPTZ NOT NULL, PRIMARY KEY(runtime_id, agent_id, project_id, cwd))`；`agent_id` 不加 FK（同 `issue_context_usage` 约定）；`project_id` 可空（工作区层对话）。`down.sql` 对应。
- R3.2 sqlc 查询：`UpsertRuntimeCommands`、`ListLatestRuntimeCommands(agent_id, project_id)`（取 `fetched_at` 最新一行）。`runtime_id` FK `ON DELETE CASCADE`，runtime 注销即清，不需要显式删除查询。
- R3.3 `POST /api/daemon/runtime-commands`：校验 runtime 存在且属于该 daemon；UPSERT 后 `Notifier.NotifyCommands(workspace_id, payload)` 广播 `ui:commands`。
- R3.4 `GET /api/workspaces/{wid}/commands`：读缓存返回；`agent_id` 必填且属于本 workspace（否则 400 / 404，与现有 agent 校验一致）。
- R3.5 `Notifier` 新增 `RequestCommands(runtimeID, payload)` 与 `NotifyCommands(workspaceID, payload)`；`POST /api/workspaces/{wid}/commands/refresh` 是触发入口（202，不等结果）：agent 绑定的 runtime 在线则定向，否则（未绑定 / 离线）广播给**本 workspace 有在线 runtime 的全部 daemon**，任一 daemon 上报即落缓存（边缘情况，取「任一先到」）；无在线 runtime 仍 202，`dispatched: 0`。
- R3.6 `cmd/server/main.go` 注册两条路由；README 的 API 表与 WS 帧表补行。

### R4 desktop store 与 API

- R4.1 `api/client.ts` 新增 `listCommands(agentId, projectId | null)`；`requestCommands` 的触发通过 `POST /api/workspaces/{wid}/commands/refresh {agent_id, project_id}`（server 校验后调 `Notifier.RequestCommands`），**不在 desktop 直接碰 daemon**。
- R4.2 store 新增 `commandsByKey: Map<string, CommandCatalog>`（`CommandCatalog = {commands, fetchedAt, runtimeId, piVersion, loading}`），键复用 `conversationUsageKey(conversationId)` / `issueUsageKey(issueId, agentId)`；`setCommandCatalog(key, catalog, loading)` 合并规则：**`fetched_at` 更旧的丢弃**（同 context usage）；`loading` 由 `requestCommands` 的发起与帧到达 / 超时共同驱动。
- R4.3 `ui:commands` 在 `realtime/ws.ts`：先 shape guard 再 workspace guard，畸形帧不写不抛；按 `agent_id + project_id` 写入所有匹配键（对话键需 `conversation.agent_id` + `project_id` 反查，issue 键需 `(issue.id, agent_id)`）。
- R4.4 `setCurrentWorkspace` / `reset` 清空 `commandsByKey`（workspace 作用域）；**存活 `applySnapshot`**。
- R4.5 节流：`requestCommands(key)` 同一键 5 分钟内不重复发；帧到达清 `loading`，15 s 无帧回落到缓存并清 `loading`。
- R4.6 hooks：`useCommandCatalog(key)`（稳定引用）。

### R5 desktop 补全

- R5.1 `features/composer/slash-commands.ts`（纯函数）：`parseSlashCommand(value, caretStart)` → `{query, start, end} | null`——仅当 `/` 处于**行首**（行首或前一个非空白字符是换行）且光标在该片段内；`filterCommands(catalog, query)` 前缀匹配（不含前导 `/`，`skill:` 前缀可整体匹配），排序：内置 → prompt → skill → extension，每组内按名字；`BUILTIN_COMMANDS = [{name:'note', description:'只记录，不触发 run', scopes:['issue']}]`；`applyCompletion(value, start, end, name)` → 新文本 + 新光标（`/note ` 带尾空格，光标在其后）。
- R5.2 `features/composer/ComposerCommandMenu.tsx`：`role="listbox"` + `aria-activedescendant`，锚在输入框上方；↑↓ 移动、Tab / Enter 补全（**不提交**）、Esc 关闭、鼠标点击补全；每项显示 `/name`、描述、来源标签（内置 / user / project / skill / 扩展），扩展项带「运行中不可用」；底部「刷新命令」项；`loading && catalog 为空` 时显示「正在读取命令…」；缓存 stale 时在标题行显示「上次读取 <相对时间>」。
- R5.3 键盘截获：`ChatComposer` 把 `textareaProps` 经 `Textarea` 的 `...rest` 原样透传到 `<textarea>`（`@non/ui/src/components/ui/Textarea.tsx`），因此 `textareaProps.onKeyDownCapture` 与 kit 自己的 `onKeyDown` 挂在**同一个 DOM 元素**上。React 合成事件保证 capture 监听器先于 bubble 监听器执行，capture 回调里 `preventDefault()` + `stopPropagation()` 后 kit 的 `handleKeyDown` **不会**被调用，Enter 不会提交。规则：菜单打开时 Enter / Tab / ↑ / ↓ 在 capture 阶段 `preventDefault()` + `stopPropagation()`；**Esc 不 `stopPropagation`**，只关菜单（`component-guidelines.md` §FloatingMenu 的 document bubble 规则）。`@non/ui` **不改**。此边必须有 wiring test（R6.2）。
- R5.4 接入 `ConversationView` 与 `IssueDetail`：传入 `textareaProps`（`onKeyDownCapture`、`onKeyUp`、`onClick`、`onSelect` 跟踪光标）、挂载且选中时调 `requestCommands(key)`；`IssueDetail` 的 agent 切换（`nextAgentId` 变化）换键重新请求。
- R5.5 内置命令按 scope 过滤：对话页只有 skills / templates / 扩展命令，不显示 `/note`。

### R6 测试

- R6.1 Go：`internal/agent/pi_commands_test.go`（响应解析、`success:false`、超时、argv 含 `--approve` / `--skill` / 无 `--session` 以外的差异）；`internal/daemon/wakeup_test.go` 新事件分支；handler 的 `GET /commands`、`POST /daemon/runtime-commands`、`POST /commands/refresh`（`DATABASE_URL` 真跑）。
- R6.2 desktop：`slash-commands.test.ts`（行首判定：首行行首、第二行行首、行中 `/` 不触发、`/Users/x` 不触发、光标在片段外不触发；过滤与排序；`applyCompletion` 光标位置）；`ComposerCommandMenu.test.tsx`（键盘、鼠标、loading / stale / 空三态）；`store/realtime.test.ts`（帧写入、旧 `fetched_at` 丢弃、workspace 切换清空、snapshot 不清空）；`realtime/ws.test.ts`（shape guard、workspace guard）；`IssueDetail.test.tsx` / `ConversationView.test.tsx` **wiring**：输入 `/` 出现 listbox → Enter 只补全不发送 → 文本变为 `/note ` 且 hint 出现 → 再按 Enter 才发送；对话页不出现 `/note`。
- R6.3 `App.test.tsx` 不扩（命令菜单是叶子交互，跨组件边在 detail 内）。

## Acceptance Criteria

- [ ] AC1 在 `~/.pi/agent/prompts/review.md` 存在的机器上，选中一个项目对话，输入 `/` → 菜单列出 `/review`（来源 user）；仓库 `.pi/prompts/` 下的模板标 project；agent `skills` 配置的目录以 `/skill:<name>` 出现。
- [ ] AC2 菜单打开时按 Enter **不发送消息**，文本变为 `/review ` 且光标在尾空格之后；Esc 关闭且焦点仍在输入框；再按 Enter 才发送，发送的 prompt 以 `/review ` 开头，pi 端实际执行了该模板（daemon 日志可见展开后的内容）。
- [ ] AC3 issue 页输入 `/` → 第一项是 `/note`；补全后 `issue-note-hint` 出现；对话页的菜单不含 `/note`。
- [ ] AC4 行中出现 `/`（如 `路径 /Users/x`、`foo /bar`）不弹菜单；第二行行首 `/` 弹菜单且补全只替换该行片段。
- [ ] AC5 扩展命令（`pi.registerCommand`）出现在列表并带「运行中不可用」标注；run 进行中（busy）时该项置灰。
- [ ] AC6 停掉 daemon 后选中对话：菜单显示上次缓存 +「上次读取 n 分钟前」；重新打开 5 分钟内不重复探测；点「刷新命令」立即重新探测，daemon 恢复后列表在 15 s 内刷新为新结果。
- [ ] AC7 旧 daemon（不支持 `daemon:request_commands`）+ 新 server：选中对话后 15 s 内 `loading` 回落，菜单只显示内置命令，无报错弹窗，server / daemon 日志无 error 级新条目。
- [ ] AC8 `ui:commands` 帧的 `workspace_id` ≠ 当前 workspace 时被丢弃；畸形帧（缺 `commands`）不抛异常。
- [ ] AC9 质量闸门全绿：`go build ./... && go vet ./... && golangci-lint run ./...`（基线 13 条不新增）；`DATABASE_URL=… go test -race -count=1 ./...` 且新 DB 用例**不是 SKIP**；`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`（Errors 行不新增）、`pnpm -C desktop build`。
- [ ] AC10 `shared/protocol.ts` 的 `CommandInfo` / `ui:commands` 与 Go wire 逐字段一致；README 的 API 表与 WS 帧表有对应行；`.nonllis/spec/frontend/state-management.md` 新增 §Command catalog 小节。

## Plan

1. **后端契约**：protocol 类型 + 两条 HTTP 路由 + `daemon:request_commands` + `ui:commands` + 迁移 `022` + sqlc（`make sqlc`）+ handler / notifier。先让 `POST /api/daemon/runtime-commands` 与 `GET /commands` 通过 DB 测试。
2. **daemon**：`pi_commands.go` 探测 + `wakeup.go` 事件分支 + `client.ReportRuntimeCommands`。
3. **desktop 数据层**：`protocol.ts`、`api/client.ts`、store `commandsByKey` + hooks、`ws.ts` 帧路由。
4. **desktop 补全 UI**：`slash-commands.ts` → `ComposerCommandMenu.tsx` → 接入两个页面 + wiring 测试。
5. **文档与 spec**：README 两张表、state-management.md 小节、journal。

每步结束跑对应层的 Quality Check；步骤 1–2 与 3–4 可并行派发（契约先定）。

## Out of Scope

- 内置命令扩展（`/new`、`/archive`、`/agent`、`/model` 等）——本任务只定义 `BUILTIN_COMMANDS` 结构与 `/note` 一项。
- 参数补全（pi 的 `getArgumentCompletions`）、模板 `argument-hint` 的展示与占位填充。
- 在 nontica 里新建 / 编辑 prompt template 或 skill。
- CLI（`nontica` 命令行）列出 pi command。
- Android 客户端（12-07-android-client 子任务后续跟进 `ui:commands`）。
