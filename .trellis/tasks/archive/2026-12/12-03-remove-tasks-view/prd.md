# 移除桌面端独立的任务视图（只留 issue 入口）

## Goal

桌面端去掉独立的「任务」视图（任务列表 / TaskDetail / 新建任务对话框 / 左栏入口），issue 时间线的 RunBlock 成为 run 的唯一入口并补齐 TaskDetail 独有的信息；默认视图改为 Issues。后端 API（`POST /tasks`、归档）与 CLI 不变。

## Background

### 现状（代码勘察，12-03）

- `12-03-issue-as-thread` 之后，run 只能通过在 issue 下评论产生（`POST …/issues/{id}/comments`），issue 时间线的 `RunBlock` 已能展开 transcript、取消、看失败原因；但左栏仍有独立的「任务」视图（`App.tsx:437-500`）：`TaskList`（过滤 / 多选 / 批量归档 / 已归档 Tab）+ `TaskDetail`（元数据 / 用量表 / transcript）+ 「新建任务」`NewTaskDialog`（唯一还能凭空起无归属 run 的 UI）。
- 默认视图是 `'tasks'`（`store/realtime.ts:221`）；`openRun`（`features/issues/CommentTimeline.tsx:24`）点 run 链接会跳到任务视图。
- `TaskDetail` 独有、`RunBlock` 没有的信息：用量表（`parseUsage`/`UsageTable`）、`attempt / max_attempts`、model / thinking / cwd / work_dir / context_files 元数据行、失败横幅的 failure-reason 文案。
- 对话视图（`ConversationView`）自己用 `TaskTranscriptView` 渲染轮次，不依赖 `TaskDetail`；`features/tasks/` 下的共享模块（`MessageStream`、`task-status`、`failure-reason`、`usage-summary`、`useContextAttachments`、`round-layout` 等）被 issue / 对话 / 项目 / agent 多处复用。
- `NewIssueDialog` 从 `NewTaskDialog.tsx` 导入 `NO_PROJECT` 常量；`ProjectDialog` / `NewIssueDialog` 复用 `useContextAttachments`。

### 用户意图（12-03）

「我觉得已经可以移除掉独立的界面了吧？只留 issue 的入口就好了」——issue 是发起与查看 run 的唯一入口；任务视图作为独立页面退役。

## Requirements

### R1 删除独立任务视图

- 左栏不再有「任务」入口；`ShellView` / `AppView` 去掉 `'tasks'` 成员；默认视图改为 `'issues'`。
- 删除 `TaskList`、`TaskDetail`、`NewTaskDialog` 及其测试；删除 `App.tsx` 中的任务 `SplitPane` 分支、`TaskDetailOrEmpty`、`tasksSelecting` 状态、`nontica.sidebar.tasks` 侧栏状态、App 级「选中 task → subscribe」effect（`selectedTaskId` 不再有 UI 消费者）。
- `realtimeStore.selectTask` / `selectedTaskId` / `getSelectedTaskId` / `useSelectedTaskId` / `useTask`：若删除后无生产代码引用则一并删除（`ws.ts` 重连分支对 `getSelectedTaskId()` 的回退改为仅依赖 `subscribedTaskId`）；测试里对它们的直接使用一并清理。
- 「新建任务」入口消失；`POST /tasks` API 与 CLI `task` 命令组保持不变（脚本 / 排障入口，design 12-03 §1 已定）。
- 批量归档 / 恢复 / 已归档 Tab 的 UI 随 `TaskList` 消失；`client.archiveTask` / `restoreTask` 若无其它消费者则删除；对话列表的归档 UI 不受影响。

### R2 RunBlock 成为 run 的唯一详情入口

- 时间线中的 run 链接不再 `setView('tasks')`：`openRun` 改为展开对应的 `RunBlock`（在 `CommentTimeline` / `IssueDetail` 内用 state 控制 `expanded`），或直接去掉链接的跳转语义（二选一由实现决定，倾向前者）。
- `RunBlock` 展开区补齐原 `TaskDetail` 的独有信息：**用量表**（`parseUsage` + `UsageTable`，有 `result.usage` 才显示）、**attempt 链**（`attempt / max_attempts`，`attempt > 1` 时可见；若有 `parent_task_id` 显示「重试自 <id8>」）、model / thinking / cwd / 执行目录 元数据（紧凑一行或两行，沿用 `MetaRow` 风格）。
- `RunBlock` 继续通过 `requestTaskSubscribe` 订阅 transcript；重连回填策略不变（已知 nit：多个 RunBlock 同时展开只回填最后一个，不在本任务范围）。
- 右侧 Runs 侧栏的 compact 行（`IssueDetail.tsx:392-412` `RunRow`）点击行为与时间线一致（展开对应 RunBlock）。

### R3 保留与迁移

- 保留 `features/tasks/` 下被复用的共享模块（本任务不做目录重命名）：`MessageStream`、`ActivityRollup`、`Markdown`、`task-status`、`failure-reason`、`usage-summary`、`useContextAttachments`、`context-attachments`、`pair-tool-calls`、`prompt-summary`、`relative-time`、`round-layout` 及其测试。
- `NewIssueDialog` 的 `NO_PROJECT` 导入改从本地或 `useContextAttachments.ts` 取（把常量移到 `context-attachments.ts` 并更新引用）。
- `UsageTable` 从 `TaskDetail.tsx` 抽到 `usage-summary.tsx`（或 `RunBlock` 内部），供 `RunBlock` 使用。

### R4 文档与 spec

- `.trellis/spec/frontend/component-guidelines.md`：「Where components live」表、Light sidebar lists（TaskList）、Archived Tab、Master-detail 开头「Same skeleton as the tasks view」、Project-less conversations 段中对 `NewTaskDialog` 的提及 → 改为以 `IssuesPage` / `RunBlock` 为准。
- `.trellis/spec/frontend/state-management.md`：`openIssue(id)` 的「used by the TaskDetail → issue link」、`view: 'tasks' | 'agents'` 示例、Archived rows 中 `useArchivedTasks` / `removeTaskFromList` 的描述（保留后端契约：`removeTaskFromList` 仍由归档帧路由使用）→ 同步。
- `.trellis/spec/frontend/hook-guidelines.md` 若有「selected task 变化 → subscribe」的规则措辞，改为「RunBlock 展开时 subscribe」。
- README 桌面端相关段落（如有「任务」视图描述）同步；CLI 文档不动。

## Acceptance Criteria

- [ ] AC1 左栏只有 Issues / 对话 / 项目 / Agents 四个入口；首开默认落在 Issues 视图；`ShellView` / `AppView` 不再含 `'tasks'`。
- [ ] AC2 `features/tasks/TaskList.tsx`、`TaskDetail.tsx`、`NewTaskDialog.tsx` 及其测试文件已删除；`App.tsx` 无任务分支；`grep -rn "setView('tasks')\|'tasks'" desktop/src/renderer/src` 无生产代码命中。
- [ ] AC3 时间线点 run 链接 / Runs 侧栏点 run 行 → 对应 `RunBlock` 展开并显示 transcript，视图不变（仍在 Issues）。
- [ ] AC4 `RunBlock` 展开区在 `result.usage` 存在时渲染用量表（含合计行）；`attempt / max_attempts` 可见；`attempt > 1` 时显示重试来源。
- [ ] AC5 `npm run typecheck` 0 errors、`npm test -- --run` 全绿；`TaskList` / `TaskDetail` / `NewTaskDialog` 相关测试删除后无悬空 import；`NO_PROJECT` 迁移后 `NewIssueDialog` 测试仍通过。
- [ ] AC6 对话视图、项目对话框、Agents 页不受影响（既有测试全绿）；`ConversationList` 的归档 UI 不变。
- [ ] AC7 spec（component-guidelines / state-management / hook-guidelines）与 README 不再描述独立任务视图；`POST /tasks` 与 CLI 行为不变（后端零改动，`go build` 不受影响）。
- [ ] AC8 质量门：desktop typecheck + vitest；Go 侧无改动但 `go build ./... && go vet ./...` 仍绿。

## Out of Scope

- `features/tasks/` 目录重命名为 `features/runs/` 之类（纯搬家，单独做）。
- 后端 `POST /tasks` / 归档 API 的去留；CLI `task` 命令。
- 多个 RunBlock 同时展开时的重连回填（已知 nit）。
- 在 issue 视图里新增跨 issue 的全局 run 监控面板（若以后需要再立项）。
- 对话列表的归档 / 批量操作。

## 实现决策

- AppView / ShellView 删除 `'tasks'` 成员，`realtimeStore` 初始 `view: 'issues'`（R1/AC1）；rail 顺序改为 Issues → 对话 → 项目 → Agents。
- store 删除 `selectedTaskId` 字段、`selectTask` / `getSelectedTaskId` 及 `setCurrentWorkspace` / `removeProject` / `removeTaskFromList` 三处清理逻辑；hooks 删除 `useTask` / `useSelectedTaskId`。
- 保留 `revs.task`、`getTask`、`getMessages`、`upsertTask`、`openIssue`：它们是通用 store API（run 快照与消息缓存仍按 task 维度存），去掉的只是「选中任务」这个 UI 概念；`openIssue` 虽暂无 UI 消费者，语义属于 store 且未来交叉引用可用。
- `ws.ts` snapshot 回填只认 `subscribedTaskId`（删除 `?? store.getSelectedTaskId()` fallback）：订阅目标由 RunBlock 展开显式产生，注释同步改为引用 12-03-remove-tasks-view。
- App 删除 `[selectedTaskId] → client.subscribe` replay effect：订阅改为 RunBlock 展开驱动（RunBlock 的 `[expandedState, task.id]` effect 调 `requestTaskSubscribe`），与 ws.test 的 11-30 竞态用例语义兼容（subscribe 仍可先于 socket）。
- `api/client.ts` 一并删除 `listTasks`（连同 `archiveTask` / `restoreTask`）：TaskList 删除后三者均无生产消费者，留死代码不如删；server GET /tasks 与 CLI 走各自的 client，不受影响。
- `NO_PROJECT` 迁到 `features/tasks/context-attachments.ts`（纯值、无 JSX，且该文件已是附件相关常量的家），`NewIssueDialog` import 更新；不放在 hook 文件以免 dialog → hook 文件产生奇怪耦合。
- `usage-summary.ts` 改名 `usage-summary.tsx` 并迁入 `UsageTable`（含 `USAGE_COLUMNS`）：表格组件与解析函数同文件便于一起演进；测试以无扩展名导入，vitest 自动解析 `.tsx`，无需改 import。
- `RunBlock` 展开受控/非受控双模式（`expanded` + `onExpandedChange` 可选 props，内部 `useState` 兜底）：CommentTimeline 把 `expandedRunId` 提升为受控值以支持 run 链接与侧栏就地展开，同时保持旧直接渲染调用（测试）不变。
- CommentTimeline props 增 `expandedRunId` / `onExpandRun`；run 链接点击 = `onExpandRun(runId)`（不再跨视图）；同 id 再点 toggle 折叠为 null。IssueDetail 持 `expandedRunId` state，切换 issue 时重置。
- Runs 侧栏 `RunRow` 整行可点（`role="button"` + `aria-pressed` + hover 底色，Enter/Space 可操作）展开 timeline 中对应 RunBlock；取消按钮包 `role="none"` 的 span `stopPropagation`，避免点取消误触发展开。
- RunBlock 展开区详情块 `run-block-details-<id>`：尝试行仅 `attempt > 1` 渲染（`attempt / max_attempts`，`parent_task_id` 存在时加「重试自 <id8>」title=完整 id）；模型行 model 或「agent 默认」+ `thinking: X`；cwd、执行目录（work_dir 或「—」）；用量表仅 `parseUsage(task.result)` 非空时渲染（沿用原 TaskDetail 结构，含 rows>1 时「全部模型」合计行）。
- App.tsx 任务 SplitPane 分支删除后 MainCanvas 三元链以 `: null` 结尾（4 视图全覆盖；onboarding / 无 workspace 分支在前）。
- 测试同步：realtime.test 5 处删 selectedTask 断言（removeTaskFromList 用例改写为纯行删除语义）；ws.test snapshot 用例改 `client.subscribe('t-42', 0)` 前置、11-30 用例更名去 selection 化；App.test 删 list→detail 3 例 / selection→subscribe / archive wiring 2 例，view switch 与 rail 断言改写为 Issues 默认视图 + 4 tab；CommentTimeline run 链接用例改断言受控展开回调 + transcript 就地出现；RunBlock 新增用量表 / attempt 链 / 重试来源 / 元数据 / 受控展开 5 个 describe 级用例；IssueDetail 新增侧栏行点击展开用例。

## 实现决策（check 修订，review-1）

- 时间线 run 链接与 RunBlock header 都走 toggle 语义：`handleRunLink` / `handleRunExpandedChange` 在 `expandedRunId === taskId` 时回调 `null`（同 id 再点折叠，AC3）；侧栏 `RunRow` 同样 `setExpandedRunId(expandedRunId === task.id ? null : task.id)`。
- `RunRow` 可访问性：去掉覆盖行内文字的 `aria-label`（改 `title`），`aria-pressed` → `aria-expanded`；取消按钮改为 `IconButton` 直接 `onClick` + `stopPropagation`（`@non/ui` `IconButton` 透传 `ButtonHTMLAttributes`），不再包 `role="none"` 的 span；新增用例「点取消不展开」。
- 删除 `RunBlock` 的 `compact` prop 及分支（侧栏已改用 `RunRow`，生产零调用者）；删除零引用的 `ExpandRun` 类型。
- `features/tasks/task-status.ts` 的 `TaskFilter` / `matchTaskFilter` / `filterTasks` / `TASK_FILTER_OPTIONS` / `isTaskSelectable` 连同 `task-status.test.ts` 对应 describe 一起删除（R1「无生产引用的 helper 一并删」；`isTerminalStatus` / `isCancelRequested` / `taskStatusView` 仍被 RunBlock / IssueDetail / MessageStream 使用，保留）。
- `IssueDetail` 的 `[issue.id] → setExpandedRunId(null)` effect 保留为防御（`IssuesPage` 已用 `key={selected.id}` 重挂载），注释写明。
- `realtime/ws.ts` 三处「selected task」注释改为订阅口径；spec `hook-guidelines.md` 不再声称「collapse 会 unsubscribe」（`RealtimeClient` 没有 unsubscribe API，折叠只是替换 / 保留 tracked id）；`state-management.md` hook 列表 `useSelectedTaskId` → `useSelectedIssueId`，归档帧测试描述改为「删行 + bump tasks revision」；`component-guidelines.md` 项目必选条目改为仅 `NewIssueDialog`；`directory-structure.md` hooks 列表同步；README「新建任务对话框可附带上下文文件」→「新建 issue 对话框」。
- `desktop/electron.vite.config.ts`（`strictPort: true`）是任务开始前就存在的无关改动，不纳入本任务提交。
