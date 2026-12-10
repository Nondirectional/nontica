# Agents 页面改为左侧列表 + 右侧详情（内嵌编辑表单）

## Goal

把 Agents 页从「单列 8 列 `DataTable`」改成和 Issues / 对话页一致的 master-detail：左侧是窄栏 agent 列表，右侧是所选 agent 的**可编辑表单**（设置页风格），不再靠点行弹对话框编辑。目的是让 agent 的全部配置（指令、模型、thinking、runtime、项目、skills、MCP、三个继承开关）在一屏内可见、可改，而不是挤在一张表 + 一个弹窗里。

## Background（已确认的代码事实）

- `AgentsPage.tsx`（200 行）当前是单列：`PanelHeader`（标题 + 新建 `IconButton`）→ 一段说明文字 → `Table` 8 列（名称 / 项目 / 模型 / Thinking / Runtime / 并发 / 更新时间 / 删除）。`AgentDialog` 由行点击打开；新建 / 删除 / 排序（`system_key` 置顶，其余 `localeCompare`）/ 删除确认逻辑都在页面里。
- Agent 数据全部来自 realtime store（`useAgents()` ← `ui:snapshot` + `ui:agent` / `ui:agent_deleted` 帧），没有 REST 拉取，页面无 HTTP 列表请求。
- `AgentDialog.tsx`（415 行）同时负责创建与编辑：`FormState` / `emptyForm()` / `formFromAgent()` / `diffAgentForm()` / `parseMaxConcurrent()` / `handleSubmit`（create 发全量、edit 只发 diff，服务端 PATCH 是指针语义：缺键 = 不改，`''` = 清除 / 解绑）、模型下拉随 runtime 联动（`modelOptions` / `modelBelongsTo`）、`[open, agent]` effect 重新灌表单、`canSubmit` 校验（名称非空 / 并发为正整数 / skills 与 MCP 校验 / 编辑态 diff 非空）。这些逻辑有 49 个用例（`AgentDialog.test.tsx`）覆盖。
- 表单的列表字段 / 开关在 `AgentCapabilities.tsx`：`SkillsField`、`MCPServersEditor`、`MCPSwitch` / `MCPInheritSwitch` / `ExtensionsInheritSwitch` / `FollowupSuggestionsSwitch`、`draftSummary`。
- master-detail 壳：`components/shell/SidebarPanel.tsx`（`SidebarPanel` + `SidebarCollapsedBar`，宽度 / 折叠偏好由 `useSidebarState(storageKey)` 持久化，≤ 899px 强制折叠）、`PanelHeader.tsx`。`IssuesPage.tsx` / `ConversationsPage.tsx` 是现成样板：`<SidebarPanel state title actions>` + 右侧 `relative flex min-w-0 flex-1 flex-col overflow-hidden`，折叠时在右侧顶部渲染 `SidebarCollapsedBar`。
- 「Light sidebar lists」行样式（spec `component-guidelines.md` §Styling rules）：整行一个 `<button>`，`text-xs rounded-md px-2 py-1.5 text-fg-muted hover:bg-surface-hover hover:text-fg`，选中 `bg-accent-soft text-accent` + `aria-current="true"`。
- 选择状态现有落点：`store/realtime.ts` 有 `selectedIssueId` + `issueDetailClosed`（`selectIssue()`）、`selectedConversationId`（`selectConversation()`），都随 snapshot / 切 workspace 重置；`hooks.ts` 有对应的 `useSelectedIssueId` / `useSelectedConversationId`。
- `@non/ui`（kit）可用件：`Button`、`IconButton`、`Badge`、`StatusDot`、`FormField`、`Input`、`Textarea`、`Select`、`Switch`、`Disclosure`、`EmptyState`、`InlineCode`、`Card` 系件、`NavItem`。没有现成的「设置页 / 键值详情」组件；`Markdown` 用 renderer 自己的 `features/tasks/Markdown.tsx`（shiki）。
- 现有测试 `AgentsPage.test.tsx`（17 个用例）全部基于 `getByRole('row', { name: /reviewer/ })` + `within(row)`，骨架改掉后必须整体重写。
- spec `component-guidelines.md` 明确写着「a single-column page (Agents) is `PanelHeader` + scrollable body」，以及「`AgentsPage` shows a「项目」column」「`AgentsPage` pins system agents to the top … shows the「工作区」`Badge` and hides the delete button」——实现后必须同步更新。
- 工作区里 `features/agents/` 下 4 个文件有 `12-08-agent-project-binding`（in_progress）的未提交改动（所属项目 Select、项目列、对应测试）。本任务在其之上叠加，不回退它们的功能，只改布局。

## Requirements

### R1 页面骨架（master-detail）

- R1.1 `AgentsPage` 改为 `<SidebarPanel state={sidebar} title="Agents" actions={newAction}>` + 右侧内容列；`useSidebarState('nontica.sidebar.agents')`，宽度 / 折叠偏好独立持久化。
- R1.2 侧栏折叠时右侧顶部渲染 `<SidebarCollapsedBar title="Agents" actions={newAction} />`，与 Issues / 对话页一致。
- R1.3 新建 `IconButton aria-label="新建 agent"` 始终出现在侧栏头部 actions（折叠时在折叠条上），和对话页的「始终渲染」规则一致。
- R1.4 页面不再有 `Table` / `TableHeader` / `TableRow` / `TableCell`；不再渲染那段「每个任务由一个 agent 执行…」的说明文字。

### R2 左侧列表

- R2.1 行是两行式 `<button>`（一个 agent 一行）：第一行 `名称` + 「工作区」`Badge variant="accent"`（仅 `system_key`）；第二行 muted 小字 `项目名 · 模型`，未绑定项目显示「工作区级」，未指定模型显示「继承 runtime」；第二行右端是绑定 runtime 的 `StatusDot`（在线 `on` / 离线 `off`，未绑定时 `unknown`）。
- R2.2 行 `title` 悬浮提示包含完整信息（名称 / 项目 / 模型 / thinking / runtime / 并发 / 更新时间），窄栏截断后信息不丢失。
- R2.3 排序不变：`system_key` 置顶，其余按名称 `localeCompare`。
- R2.4 选中行：`aria-current="true"` + `data-agent-selected` + `bg-accent-soft text-accent`。
- R2.5 原表格里的 skills / MCP / 继承 / 后续提问徽章**不再在列表行里展示**（窄栏放不下），改在右侧表单里体现。
- R2.6 列表为空：侧栏显示 `EmptyState`「还没有 agent」；右侧同时显示带「新建 agent」按钮的空态。

### R3 右侧：内嵌编辑表单

- R3.1 右侧是所选 agent 的**可编辑表单**（设置页风格），不是只读详情 + 弹窗。表单字段与现 `AgentDialog` 完全一致：名称、所属项目、指令、模型、Thinking、Runtime、并发上限、Skills、MCP 服务器、启用 MCP、继承 Pi MCP、继承 Pi 扩展、后续提问建议。
- R3.2 表单头部（D2）：固定在右侧顶部、不随字段滚动的动作条（与 `PanelHeader` 同高 48px），左侧 `h2` 名称（编辑时跟随名称输入实时变化，空则「（未命名）」）+ 「工作区」徽章，右侧「放弃更改」「保存」+ 分隔 + 「删除」`IconButton variant="danger"`（工作区 agent 不渲染删除）。保存按钮只在有未保存更改且校验通过时可用；无更改时「放弃更改」禁用。
- R3.3 新建流程（D1）：新建按钮只在侧栏头部 `actions`（折叠时在折叠条上），不在列表里另放入口。点击后右侧切换为一个空白表单（标题「新建 agent」，动作「创建」「取消」），**列表不高亮任何行**；「取消」回到之前选中的行。创建成功后 toast「agent 已创建」、退出新建态，新 agent 直接以服务端响应写入 store 并选中（不等 `ui:agent` 帧，否则会闪回第一行）。
- R3.4 编辑流程：直接改字段 → 「保存」发送 `diffAgentForm(initial, form)`（缺键 = 不改的指针语义不变）；成功 toast「agent 已保存」并把 initial 重置为已保存的值；4xx 时 toast 服务端原文、表单保持不变。
- R3.5 工作区 agent（`system_key`）：名称与所属项目字段禁用（提示文案沿用现有 hint），删除按钮不渲染。
- R3.6 切换选中 agent 时若当前表单有未保存更改，**不做**拦截提示（MVP 简化，见 Out of scope），表单按新 agent 重灌。
- R3.7 指令字段用现有 `Textarea`（等宽、`rows` 更大，铺满右侧）；表单头部固定、字段区单独滚动，表单宽度上限约 `max-w-3xl`，避免超宽屏一行拉太长。
- R3.8 一个 agent 都没有时右侧显示 `EmptyState`「还没有 agent」+ 「新建 agent」按钮（与 R2.6 是同一状态）。

### R4 状态落点

- R4.1 选中 agent id 放 realtime store：`selectedAgentId: string | null` + `selectAgent(id)` + `getSelectedAgentId` + `useSelectedAgentId()`；`setCurrentWorkspace`（切 workspace）与 scope 变化时与其他选择一起重置。**`applySnapshot`（重连对账）不清选择**——与 Issues / 对话的选择行为一致，避免重连把用户踢回首行；选中的行不在新 snapshot 里时由 R4.2 的回落处理。
- R4.2 页面派生有效选中：store 里的 id 仍在列表里 → 用它；否则回落到排序后的第一行（派生，不写回 store）。
- R4.3 「正在新建」是页面局部 state（`creating: boolean`），不进 store。

### R5 测试与规范

- R5.1 重写 `AgentsPage.test.tsx`：覆盖列表行内容（两行文本、工作区徽章、项目名 / 工作区级、继承 runtime、runtime 在线 / 离线）、排序（工作区 agent 在最前）、选中态、空态、新建 → 创建 → 自动选中、编辑保存（diff、成功 toast、409 原文）、放弃更改、删除确认 + 409 toast、`ui:agent_deleted` 到达后回落到第一行。
- R5.2 `AgentDialog.test.tsx` 里的表单逻辑用例（diff、校验、payload、runtime 联动、哨兵映射）全部保留并迁到新表单组件上；纯 helper 用例（`diffAgentForm` / `parseMaxConcurrent`）不动。
- R5.3 `tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。
- R5.4 同步更新 `.trellis/spec/frontend/component-guidelines.md`：删除「single-column page (Agents)」描述，新增 Agents master-detail 一节（行形状、表单复用边界、选择落点、新建流程）。

## Acceptance Criteria

- [ ] AC1：进入 Agents 页，左侧是可拖宽 / 可折叠的 agent 列表，右侧是第一个（或上次选中的）agent 的可编辑表单；页面里没有 `<table>`。
- [ ] AC2：列表每行两行文本：名称（+ 工作区徽章）/ `项目 · 模型` + runtime 状态点；`title` 含完整信息；工作区 agent 排最前。
- [ ] AC3：修改任意字段后「保存」可用，「放弃更改」把表单恢复；保存只发 diff，成功后 toast 且表单以已保存值为基线。
- [ ] AC4：点「新建 agent」右侧出现空白表单；填写并创建后，新 agent 出现在列表并被选中。
- [ ] AC5：删除 agent 走确认；有活跃任务时 toast 服务端 409 原文；删除成功后右侧回落到第一行（或空态）。
- [ ] AC6：工作区 agent：名称 / 项目禁用、无删除按钮、有「工作区」徽章。
- [ ] AC7：侧栏折叠后右侧顶部有折叠条（含新建按钮），可展开；无 agent 时两侧都是空态。
- [ ] AC8：`pnpm -C desktop exec tsc --noEmit` 与 `pnpm -C desktop test` 通过。
- [ ] AC9：spec `component-guidelines.md` 不再描述 Agents 为单列页，并记录新的 master-detail 约定。

## Out of scope

- 「未保存更改」时切换行 / 离开页面的拦截提示（`useBlocker` 类）——后续任务。
- Projects 页（`ProjectList.tsx`）同样还是单列表格，不在本任务处理。
- 自动保存 / 防抖保存。
- 指令字段的 Markdown 预览。
- 后端 / API / 协议改动：本任务纯桌面端渲染层。

## Decisions

- D1 新建入口 = 侧栏头部按钮 → 右侧空白表单（不在列表底部另放入口，避免两套行样式和折叠态双入口）。
- D2 保存 / 放弃 / 删除 = 表单头部的固定动作条（不在表单底部放按钮，改完最底下的开关不用滚回去）。

## Open Questions

（无）
