# 项目页改为左侧列表 + 右侧详情（内嵌编辑表单）

## Goal

把项目页从「单列 6 列 `Table` + 点行弹 `ProjectDialog`」改成和 Agents 页（12-09-agents-master-detail）一致的
master-detail：左侧是可拖宽 / 可折叠的项目列表，右侧是所选项目的**内嵌可编辑表单**（设置页风格），不再有表格和弹窗。

## Background（已确认的代码事实）

- `features/projects/ProjectList.tsx`（导出 `ProjectsPage`，177 行）当前单列：`PanelHeader`（标题「项目」+
  新建 `IconButton aria-label="新建项目"`）→ 一段说明文字 → 6 列 `Table`（名称（+「指令」`Badge`）/ 根目录 /
  默认 Agent / 上下文文件数 / 更新时间 / 删除按钮）。行点击 `openEdit` 打开 `ProjectDialog`；底部另有一组
  只读「指令：<名称>」`Disclosure`（`ProjectList.tsx:140-153`）。`App.tsx:47` 从 `./features/projects/ProjectList` 导入。
- `features/projects/ProjectDialog.tsx`（311 行）创建 / 编辑二合一（`project: null` = 创建）：`ProjectForm` /
  `emptyProjectForm` / `formFromProject` / `diffProjectForm`（导出，`ProjectDialog.tsx:72-81`）、
  `[open, project]` effect 重灌表单（`ProjectDialog.tsx:91-104`）、`canSubmit`（名称 / 绝对路径校验、编辑态须有 diff
  或 `filesTouched`）。**创建 / 保存成功后丢弃了服务端响应**（`.then(() => { toast; onOpenChange(false) })`，
  `ProjectDialog.tsx:176-179`），而 `api.createProject` / `updateProject` 都返回 `Project`（`api/client.ts:406,424`）。
- **上下文文件的数据契约**（必须原样保留）：API 只回 `{path, size}` 不回内容（`shared/protocol.ts:52-53`），
  所以编辑时选择器从空开始（`useContextAttachments`，`features/tasks/useContextAttachments.ts:31`），`context_files`
  **只在用户动过选择器时**（`filesTouched`）才发，且是整体替换语义；未动的编辑绝不能发 `[]`。
  `ProjectDialog.test.tsx` 有 9 个用例锁这条契约（含 data-loss 回归用例）。
- 数据全部来自 realtime store（`useCurrentProjects()` ← `ui:snapshot` + 全局 `ui:project` / `ui:project_deleted` 帧），
  无 HTTP 列表请求。store 已有 `upsertProject`（`store/realtime.ts:781`）、`removeProject`（`:793`，会级联清
  tasks / issues / conversations 并修正 issue / conversation 的选中，但**目前没有项目选中这个概念**）；
  `setCurrentWorkspace` 清空各类选中（`:493-500`）；`applySnapshot` 按工作区对账 projects 且不清任何选中。
- Agents 先例（`features/agents/AgentsPage.tsx` + `AgentForm.tsx`，spec `component-guidelines.md` §Agents master-detail /
  §Settings form / §Alive guard）：`SidebarPanel` + `useSidebarState(key)`，选中 id 进 store 并走独立 revision key，
  页面派生有效选中（不在列表 → 回落第一行，不写回），`creating` 页面局部 state，创建成功先 `upsert(response)` 再
  `select`，删除归页面（确认 / 409 原文 toast / 行由帧移除），表单 keyed remount 重灌、`useAlive()` 丢弃卸载后
  到达的响应但保留 toast。
- 壳组件：`components/shell/SidebarPanel.tsx`（`SidebarPanel` / `SidebarCollapsedBar`）、`PanelHeader.tsx`。
  已占用的 sidebar key：`nontica.sidebar.agents` / `.conversations` / `.settings`（issues 同构）。
- 现有测试：`ProjectDialog.test.tsx`（9 个用例，全部基于 `<ProjectDialog open onOpenChange project>` 的弹窗形态，
  骨架改掉后需迁移）；`App.test.tsx` 只断言 rail tab 顺序含「项目」（`App.test.tsx:254`），不进入项目页内部。
- spec 中需同步的陈述：`component-guidelines.md` §Styling rules「the only single-column page left is Projects」、
  §Workspace & project UI 的 `ProjectDialog` / `ProjectList` 两条、`frontend/index.md` Pre-Development Checklist、
  `state-management.md` 的 `ui:project_deleted` 行与 Rules of thumb。

## Requirements

### R1 页面骨架（master-detail）

- R1.1 `ProjectsPage` 改为 `<SidebarPanel state={sidebar} title="项目" actions={newAction}>` + 右侧内容列
  （`relative flex min-w-0 flex-1 flex-col overflow-hidden`）；`useSidebarState('nontica.sidebar.projects')`，
  宽度 / 折叠偏好独立持久化。
- R1.2 侧栏折叠时右侧顶部渲染 `<SidebarCollapsedBar title="项目" actions={newAction} />`。
- R1.3 新建 `IconButton aria-label="新建项目"` 始终出现在 `SidebarPanel.actions` 与 `SidebarCollapsedBar.actions`。
- R1.4 页面不再有 `Table*` 组件、不再有 `ProjectDialog` / `AppDialog`；删除那段「项目是 workspace 下的一个代码目录…」
  说明文字（信息移到表单字段 hint）与底部只读「指令」`Disclosure` 区。
- R1.5 页面文件改名：`ProjectList.tsx` → `ProjectsPage.tsx`（与 `AgentsPage.tsx` 同构；`App.tsx` 的导入随之更新），
  纯派生放 `features/projects/project-list.ts`，表单放 `features/projects/ProjectForm.tsx`。

### R2 左侧列表

- R2.1 行是两行式 `<button>`（一个项目一行）：第一行 `名称`（`text-sm font-medium`，未命名不可能——名称必填）+
  有指令时的「指令」`Badge variant="neutral"`；第二行 muted 小字 = 根目录（等宽、截断）。
- R2.2 **不放状态点**（项目没有在线 / 离线语义，不像 agent 有 runtime `StatusDot`）。
- R2.3 行 `title` 悬浮提示多行列出完整信息：名称 / 根目录 / 默认 Agent（未指定 →「工作区 agent」）/
  指令有无 / 上下文文件数 / 更新时间。
- R2.4 排序不变：沿用 store 的 `getCurrentProjects()` 顺序（`sortProjects`，`created_at` 倒序）。
- R2.5 选中行：`aria-current="true"` + `data-project-selected` + `bg-accent-soft text-accent`（条件类字符串，
  同 Agents）。
- R2.6 默认 Agent 名通过 `useAgents()` 查表；`default_agent_id` 为空 →「工作区 agent」，指向已删 agent → `—`。

### R3 右侧：内嵌编辑表单

- R3.1 右侧是所选项目的**可编辑表单** `ProjectForm`（`mode: 'create' | 'edit'`，`project: Project | null`），
  字段与现 `ProjectDialog` 完全一致：名称、默认 Agent、根目录（+「选择目录…」）、指令、上下文文件（拖放区 +
  「添加文件」+ 已添加列表）。字段 id（`project-name` / `project-agent` / `project-root-path` /
  `project-instruction` / `project-context-files` / `project-dropzone`）与全部文案不变。
- R3.2 表单头部：固定在右侧顶部、不随字段滚动的 `h-12` 动作条（与 `PanelHeader` / 折叠条对齐），左侧 `h2`
  = 名称（编辑时跟随名称输入实时变化，空则「（未命名）」），右侧「放弃更改」+「保存」+ 分隔 + 「删除」
  `IconButton variant="danger"`；创建态为「取消」+「创建」。字段区独立滚动容器（`max-w-3xl`）。
- R3.3 新建流程：点「新建项目」→ 右侧空白表单（标题「新建项目」），**列表不高亮任何行**；「取消」回到之前
  选中的行。创建成功：toast「项目已创建」、退出新建态、**以服务端响应** `upsertProject(response)` 后
  `selectProject(response.id)`（不等 `ui:project` 帧，否则闪回首行）。
- R3.4 编辑流程：只发 `diffProjectForm(initial, form)` + `filesTouched ? { context_files } : {}`；成功后 toast
  「项目已保存」并以**服务端响应**重新灌 `initial` / `form` / `savedFiles`（服务端可能规范化字段），`files.reset()` +
  `filesTouched` 复位（否则下一次保存会把本次已提交的列表再发一遍），再 `upsertProject(response)`；
  4xx toast 服务端原文、表单保持不变。
- R3.5 **上下文文件契约不变**：编辑态选择器从空开始；`context_files` 仅在 `filesTouched` 时发送且为整体替换；
  未动时保留「已保存 N 个文件（…），本次不改动则保持不变；添加或移除后将以当前列表整体替换」提示；
  不新增「逐个移除已保存文件」的能力（客户端没有内容，移除需要重发其余文件——数据契约限制）。
- R3.6 无更改时「保存」与「放弃更改」禁用；校验规则不变（名称非空、`root_path` 必须是绝对路径，错误走
  `FormField error`）。
- R3.7 一个项目都没有时：侧栏 `EmptyState`「还没有项目」，右侧 `EmptyState` + 「新建第一个项目」按钮。
- R3.8 「任务与 issue 的 cwd 来自项目根目录」这句原弹窗页脚提示保留为表单根目录字段（或字段区底部）的 hint。

### R4 状态落点

- R4.1 store 新增 `selectedProjectId: string | null` + `selectProject(id)` + `getSelectedProjectId` +
  `useSelectedProjectId()`；`selectProject` bump **独立** revision key `projectSelection`（同 `agentSelection`，
  选行不让 `useCurrentProjects()` 消费者重算）。
- R4.2 `setCurrentWorkspace` 与其他选中一起清空；`applySnapshot`（重连对账）**不清**；`removeProject` 在选中
  指向被删行时清掉（同 `removeAgent`）。
- R4.3 页面派生有效选中：store 的 id 仍在当前工作区列表里 → 用它；否则回落排序后的第一行（派生，不写回）。
- R4.4 `creating` 是页面局部 state，不进 store。

### R5 卸载后到达的响应

- R5.1 `ProjectForm` 用 `useAlive()`：`handleSubmit` 的 `.then` / `.finally` 在卸载后直接返回（不 `setForm` /
  不 `onSaved`，否则会把用户拽回旧行、丢掉新建表单里已输入的内容）；`.catch` 的 toast **不**受守卫
  （全局反馈）。

### R6 删除

- R6.1 删除流程归页面：`useConfirm`（文案不变）→ `deleteProject` → toast「项目已删除」；409 原文 toast；
  返回 Promise 供表单维持删除按钮的请求期间禁用态（局部于该表单）。
- R6.2 行由 `ui:project_deleted` 帧移除，不做本地写；帧到达后右侧回落到第一行（或空态）。

### R7 测试与规范

- R7.1 新建 `ProjectsPage.test.tsx`：两侧空态、行内容（名称 / 指令徽章 / 根目录 / title）、选中态与回落、
  新建 → 创建 → 自动选中、取消回到原行、编辑 diff 保存 + 成功 toast + 4xx 原文、放弃更改、卸载后到达的
  保存被丢弃（切到新建后已输入内容保留）、卸载后到达的 4xx 仍 toast、删除确认 / 取消 / 409 / 帧到达后回落、
  折叠条含新建按钮。
- R7.2 `ProjectDialog.test.tsx` 的 9 个用例全部迁到 `ProjectForm.test.tsx`（wire 契约逐条保留，尤其
  「改名不发 `context_files`」data-loss 回归），改为渲染 `ProjectForm`。
- R7.3 `store/realtime.test.ts` 补：`selectProject` 不重算 projects 缓存、`removeProject` 清选中、
  `setCurrentWorkspace` 清选中、`applySnapshot` 不清选中。
- R7.4 `tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（除既有 1 条 `ConnectionPanel` unhandled rejection）。
- R7.5 同步 spec（见 Background 最后一条），并新增 §Projects master-detail 一节。

## Acceptance Criteria

- [ ] AC1（R1）：进入项目页，左侧是可拖宽 / 可折叠的项目列表，右侧是第一个（或上次选中的）项目的可编辑表单；
      页面内无 `<table>`、无 `role="dialog"`；折叠后右侧顶部有含「新建项目」的折叠条，可展开。
- [ ] AC2（R2）：每行两行文本——名称（有指令时带「指令」徽章）/ 根目录；无状态点；`title` 含名称 / 根目录 /
      默认 Agent / 指令 / 上下文文件数 / 更新时间；选中行 `aria-current="true"`。
- [ ] AC3（R3.4 / R6）：改动字段后「保存」可用、「放弃更改」恢复；保存只发 diff（改名不发 `context_files`），
      成功 toast 且表单以服务端响应为基线；未动选择器时显示「已保存 N 个文件…」提示。
- [ ] AC4（R3.3）：点「新建项目」右侧出现空白表单且列表无高亮；创建后新项目出现在列表并被选中；
      「取消」回到之前选中的行。
- [ ] AC5（R6）：删除走确认；有活跃任务时 toast 409 原文；成功后 `ui:project_deleted` 帧到达，右侧回落到
      第一行（或空态）。
- [ ] AC6（R3.7）：无项目时两侧都是空态，右侧空态带「新建第一个项目」按钮。
- [ ] AC7（R4）：选行不让 `useCurrentProjects()` 消费者重算；切 workspace 清选中；重连对账不清选中。
- [ ] AC8（R5）：编辑保存进行中切到「新建」，响应到达后不离开新建态、已输入内容保留；卸载后到达的 4xx 仍 toast。
- [ ] AC9（R7.4）：`pnpm -C desktop exec tsc --noEmit` 与 `pnpm -C desktop test` 通过。
- [ ] AC10（R7.5）：spec 不再描述项目页为单列表格 / 弹窗，并记录新的 master-detail 约定。

## Out of scope

- 「未保存更改」时切换行 / 离开页面的拦截提示（与 Agents 一致，后续任务）。
- 逐个移除已保存的上下文文件（需要后端回传内容或提供删除接口——数据契约限制）。
- 自动保存 / 防抖保存；指令字段的 Markdown 预览。
- 后端 / API / 协议改动：本任务纯桌面端渲染层（唯一的 store 改动是 UI 选中状态，不上 wire）。
- 其他页面的「跳到某项目」交叉入口（`openProject` 之类）——目前没有调用方，不预留。

## Plan

1. store：`realtime.ts` 加 `selectedProjectId` / `projectSelection` rev / `selectProject` / `getSelectedProjectId`，
   `removeProject` 清选中；`hooks.ts` 加 `useSelectedProjectId`；补 `realtime.test.ts` 用例。
2. `project-list.ts`：`projectRowTitle` 等纯派生 + 单测。
3. `ProjectForm.tsx`：从 `ProjectDialog.tsx` 搬表单逻辑，去 `AppDialog`，加头部动作条 / `mode` / `onSaved` /
   `onCancel` / `onDelete` / `useAlive` / 服务端响应重灌；迁测试为 `ProjectForm.test.tsx`；删 `ProjectDialog.tsx`。
4. `ProjectsPage.tsx`：替换 `ProjectList.tsx`，master-detail 骨架；新建 `ProjectsPage.test.tsx`；更新 `App.tsx` 导入。
5. 质量闸门（tsc / test / build）→ 同步 spec → 提交批次计划给用户确认。

## Decisions

- D1 上下文文件：保持现状契约（选择器从空开始、动了才整体替换、只读提示已保存文件），不新增逐个移除
  已保存文件的能力——API 只回 `{path, size}`，客户端没有内容可重发。（用户已确认）
- D2 列表行右端**不放状态点**：项目没有在线 / 离线语义；第二行直接显示根目录，完整信息进 `title`。（用户已确认）
- D3 底部只读「指令」`Disclosure` 区删除：右侧表单的指令输入框就是它的完整视图。（用户已确认）
- D4 创建 / 保存后以服务端响应 `upsertProject`：现 `ProjectDialog` 丢弃了响应。表单用 `useState(() => formFromProject(project))`
  从 **prop** 取初值，页面以 `key={selected.id}` 重挂载，而 `selected` 从 store 派生——不 upsert 的话同 id 的重挂载
  仍拿到旧对象，「保存后切走再切回」会基于旧基线算 diff。与 Agents 同一先例（`AgentsPage.handleSaved`）。
- D5 排序沿用 `sortProjects`（`created_at` 倒序），不像 Agents 那样在页面本地排序——store 已排序，无需再排。
