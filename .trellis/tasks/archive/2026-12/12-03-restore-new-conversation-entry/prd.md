# 恢复项目内新建对话入口

## Goal

让「新建对话」入口在工作区拥有项目时重新常驻可见，并让对话框在有项目时默认选中第一个项目，使用户的习惯工作流——**先建关联项目的对话 → 讨论问题 → 通过对话里的 `create_issue` 建 issue**——重新可用。

## Background

- `12-03-issue-as-thread` R3.1 把 conversation 定为「工作区层无 project 的逃生舱」：`ConversationsPage` 在 `useCurrentProjects().length > 0` 时隐藏侧栏「新建对话」按钮并显示提示「项目内请使用 Issue：在 Issues 页新建 issue 并在时间线发言」（`desktop/src/renderer/src/features/conversations/ConversationsPage.tsx:30-36`、`:86-93`、`:106-110`）。
- 副作用：工作区只要有**任一**项目，「新建对话」就彻底消失（连工作区层对话也建不了），唯一剩下入口是 `ConversationList` 空态里的「新建第一个对话」按钮（`ConversationList.tsx:185`），而列表非空时它不渲染。
- 用户（12-03）明确习惯是「先创建关联项目的对话 → 讨论问题 → 通过对话创建 issue」，与 R3.1 的门控直接冲突；本任务撤销该门控，但不改变 issue 作为话题 / run 由评论推导的模型（R1/R2/R4 不动）。
- `NewConversationDialog` 现有默认逻辑已是「有项目 → `projects[0]`，无项目 → 工作区对话」（`NewConversationDialog.tsx:33-41`，`NewConversationDialog.test.tsx:137` 已覆盖），恢复入口后无需改动即符合期望。

## Requirements

- R1 `ConversationsPage` 的侧栏「新建对话」`IconButton`（`aria-label="新建对话"`）**无论工作区是否有项目都渲染**；折叠态 `SidebarCollapsedBar` 的同一 actions 插槽同样常驻。删除 `inProjectContext` 门控及 `useCurrentProjects` 引用（若无其他用途）。
- R2 删除 `data-testid="conversations-issue-hint"` 提示行。Issue 入口的引导由 Issues 页自身的空态承担，对话页不再重复提示。
- R3 `NewConversationDialog` 默认项目规则保持：`projects.length > 0 ? projects[0].id : WORKSPACE_LEVEL`；项目下拉仍含「工作区对话（不选项目）」选项，用户可切换。
- R4 `ConversationList` 活跃 Tab 空态文案改为引导「项目对话 → 讨论问题 → 让 agent 建 issue」的路径（替换现「在一个项目里或工作区层和 Agent 多轮聊天；Agent 可以顺手创建并运行 issue、新建项目」），「新建第一个对话」按钮保留。
- R5 `ConversationsPage.test.tsx` 的三个 R3.1 用例改为：有项目时「新建对话」按钮存在且无 `conversations-issue-hint`；无项目时按钮存在；项目通过 store 落地后按钮仍存在（不再消失）。文件头注释同步更新。
- R6 更新 `.trellis/spec/frontend/state-management.md:91-93`（删除「hides 新建对话 whenever … has any project」）与 `component-guidelines.md` §Conversation view（记录入口常驻 + 默认项目规则），README 中如有对应描述同步。

## Acceptance Criteria

- [ ] AC1 工作区有 ≥1 个项目且对话列表非空时，对话页侧栏头部仍渲染 `aria-label="新建对话"` 按钮；折叠侧栏后的 `SidebarCollapsedBar` 同样有该按钮。
- [ ] AC2 页面不再渲染 `conversations-issue-hint`。
- [ ] AC3 有项目时打开「新建对话」对话框，「项目」字段默认为第一个项目，提交发送该项目的 `project_id`；下拉可切到「工作区对话（不选项目）」并发送 `project_id: null`。
- [ ] AC4 无项目时行为不变：默认「工作区对话」，空态显示「新建第一个对话」按钮。
- [ ] AC5 `ConversationList` 活跃 Tab 空态描述为新文案。
- [ ] AC6 `cd desktop && pnpm typecheck && pnpm test` 通过；`ConversationsPage.test.tsx` 不再含 R3.1 断言。

## Out of Scope

- issue / comment / run 模型（R1.1–R2.5、R4、R5 of `12-03-issue-as-thread`）。
- `NewConversationDialog` 字段与提交逻辑改动（默认项目规则已满足）。
- 在 `ConversationView` 内容区增加第二个「新对话」按钮。
- 对话的 pi session 文件只增不减等已知限制。

## Technical Notes

- `ConversationsPage.tsx` 的 `newAction` 当前是 `<>多选 + 条件新建</>` 片段，同时传给 `SidebarPanel.actions` 与 `SidebarCollapsedBar.actions`；去掉条件后结构不变。
- `ConversationList` 的 `onNewConversation` prop 由 `ConversationsPage` 传入 `() => setNewOpen(true)`，不变。
