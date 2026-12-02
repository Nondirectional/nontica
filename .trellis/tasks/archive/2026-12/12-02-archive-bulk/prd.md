# Archive & bulk-archive for tasks and conversations

## Goal

让用户能把不再关心的 task / conversation 从工作列表里收起来（归档），并能一次选中多条批量归档，而不必逐条操作或退回 CLI。

## Decisions

- D1（m00062/m00068）：**issue 不做归档**。issue 用现有 `open|in_progress|in_review|done` 工作流即可；`cancelled` 状态另开任务，不在本次范围。本任务只覆盖 task + conversation。
- D2（m00073）：**task 归档只允许终态**（`completed|failed|cancelled`）。`queued|dispatched|running` 一律 409，不在归档接口里做隐式取消——与 `ArchiveConversation`（`conversation.go:434`）和 `DeleteIssue`（`issue.go:364-372`）的守卫一致；前端对非终态行直接禁用勾选框。
- D3（m00081）：**做已归档视图 + 恢复**。每个列表加"已归档" Tab，可查看并恢复（unarchive）。
- D4（m00093）：**已归档行走 REST 懒加载，不进 snapshot**。`ui:snapshot` 的 task map 只带活跃行（`ListTasks` 加 `archived_at IS NULL`）；已归档 Tab 用 `GET /tasks?archived=1` 拉取，数据放组件本地 state。conversation 侧对称：`listConversations({ includeArchived })`。理由：`snapshotTaskLimit = 500` 的配额留给活跃行；`ui:task` 的 upsert 语义让归档瞬间行标为 archived 仍留在 map（与 `realtime.ts:609-616` 的 conversation 范本一致）。
- D5（m00100）：**多选用模式切换**（方案 B）。列表头部一个「多选」IconButton 进入多选模式：各行出现 Checkbox，顶部出现操作条（全选 / 归档 (n) / 取消）；已归档 Tab 复用同一模式做批量恢复。选中态 + 操作条抽成共享 hook + 组件（`useBulkSelection` / `BulkActionBar`），task 与 conversation 列表复用。约束：两个列表的行本身已是 `<button>`（`TaskList.tsx` `TaskRow`、`ConversationList.tsx` `ConversationRow`），HTML 禁止 button 嵌套 → 行结构改为 `<li>` 容器 + Checkbox + 选择 button。`Checkbox` 是 Radix 薄封装（`@non/ui` `Checkbox.tsx`），支持 `disabled`，用于非终态 task。
- D6（m00105）：**批量 = 前端循环调单接口**（方案 C）。`Promise.allSettled` 调现有 `DELETE …/conversations/{id}` 和新增的 `DELETE …/tasks/{id}`，toast 汇总：全部成功「已归档 n 条」/「已恢复 n 条」，有失败「归档 n 条，跳过 m 条」/「恢复 n 条，跳过 m 条」。不新增批量接口。理由：D2 已让前端禁用非终态行，正常路径无部分失败；WS 推送本来就逐条（`notifyTaskUpserted`）；单接口幂等，重试安全。
- D7（m00113）：**CLI 两端补齐**（方案 B）。新增 `task archive <id>`、`task restore <id>`、`task list --archived`、`conversation restore <id>`、`conversation list --archived`，每个子命令配 `*_test.go`（范本 `cmd/nontica/conversation_test.go`）。README CLI 段与 API 表同步。理由：后端接口反正要加，CLI 是薄封装；保持项目「桌面端与 CLI 功能对等」的惯例。
- D8（m00125/m00133）：已归档 Tab 按 **`archived_at DESC`，上限 200**；恢复后**不自动选中、不切 Tab**，只 toast；归档后**自动关闭详情，当且仅当当前选中项在被归档集合中**（`selectedId ∈ archived → selectX(null)`，否则保持）。附带：**归档只从列表多选模式发起**，详情面板不放单个「归档」按钮；`realtime.ts` 的 `removeConversationFromList`（`:609-616`）改为清空 selection，`ConversationView` 的只读「对话已归档」态（`:324,:383-384`）保留为 CLI 归档时的防御路径。

## Background（已确认的事实）

### 现状：只有 conversation 有归档
- `conversation.archived_at TIMESTAMPTZ`（`pkg/db/migrations/009_conversation.up.sql:20`），软删除。
- `DELETE /api/workspaces/{ws}/conversations/{id}` → `Handler.ArchiveConversation`（`cmd/server/main.go:202`，`internal/handler/conversation.go:327-385`）：
  - 有 active turn 时拒绝（409，`conversation.go:434`）；重复归档幂等（204）。
  - 归档后从 `ListConversations` 隐藏（`pkg/db/queries/conversation.sql:31`），`GET by id` 仍可读并带 `archived=true`。
  - 通过 `ui:conversation` 推送（`notifyConversationUpserted`），前端 `realtime.ts:609-616` 把行标为 `archived: true` 但保留在 store，选中项保持以便右侧显示"对话已归档"。
- CLI：`nontica conversation archive <id>`（`cmd/nontica/conversation.go:260`）。
- **桌面端没有任何归档入口**：`ConversationView.tsx` 只读 `conversation.archived` 来禁用输入框（`:269,:320,:379-380`），没有归档按钮。

### task 没有归档概念（issue 按 D1 排除）
- `task` 表（`001_init.up.sql:38-66`）：无 `archived_at`；状态机 `queued|dispatched|running|completed|failed|cancelled`。
- 归属链：`task.issue_id`（普通列，非 FK，`004_issue.up.sql:1-5`）、`task.conversation_id`（FK，`ON DELETE SET NULL`，`009_conversation.up.sql:33`）。
- issue 现有状态 `open|in_progress|in_review|done`（`004_issue.up.sql:9`，`issue-status.ts:29-52`），**无 `cancelled`**；`DeleteIssue` 是硬删除（`internal/handler/issue.go:352`）。本次不改 issue。

### 列表数据流
- task / issue 走 `ui:snapshot` 全量推送：`ListTasks`（`snapshotTaskLimit = 500`，`ui_ws.go:20`，已带 `hide_conversations`）和 `ListIssues`（`snapshotIssueLimit = 200`，`ui_ws.go:24`）。前端 `useTasks()` / `useIssues()` 从 store 读。
- conversation **不在** snapshot 里：`ConversationsPage.tsx:29-42` 每次切 workspace 或 snapshot revision 变化时 REST `listConversations()` 拉一次，之后靠 `ui:conversation` 增量。
- 列表组件：
  - `features/tasks/TaskList.tsx`：`<button>` 行，Tabs 过滤（`TASK_FILTER_OPTIONS`），行本身已是 `<button>`。
  - `features/conversations/ConversationList.tsx`：`<button>` 行，无过滤 Tabs。

### 可复用的 UI kit（`@non/ui`）
- `Checkbox`、`AppDialog`、`IconButton`、`Button`、`Badge`、`EmptyState`。
- **没有** DropdownMenu / ContextMenu / Toast confirm 组件（有 `useToast`）。

### 约束（来自 spec / 既有约定）
- 迁移编号下一号：`013`（001–012 已存在；`011_agent_extensions_inherit_pi`、`012_followup_suggestions` 已占用）。
- sqlc 查询在 `pkg/db/queries/*.sql`，生成到 `pkg/db/generated/`。
- `task.issue_id` 故意不加 FK（`004_issue.up.sql:1-5` 注释）；project convention 见 `001_init`。
- DeleteAgent 依赖 `CountActiveConversationsByAgent` 守卫（`conversation.sql:64-66`），归档语义变更不能破坏它。

## Requirements

### 后端（Go）
- R1 `task` 表新增 `archived_at TIMESTAMPTZ`（迁移 `013_task_archive`，含 `(workspace_id, archived_at DESC)` 索引）；sqlc 新增 `ArchiveTask`、`RestoreTask`，`ListTasks` 增加 tri-state `archived` 参数（未设=全部 / false=活跃 / true=仅归档，归档时按 `archived_at DESC` 排序）。
- R2 `DELETE /api/workspaces/{ws}/tasks/{id}`：仅终态（`completed|failed|cancelled`）可归档，否则 409 `task is not terminal; cancel it first`；对已归档行幂等返回 204；成功后 `ui:task` 推送带 `archived=true` 的行。
- R3 `POST …/tasks/{id}/restore` 与 `POST …/conversations/{id}/restore`：恢复后 `ui:task` / `ui:conversation` 推送活跃行；对未归档行返回 404。
- R4 `ListConversations` 增加 `archived` 参数：未设或 `false` = 仅活跃（保持现状），`true` = 仅归档、按 `archived_at DESC`、上限 `conversationListMax`。
- R5 `ui:snapshot` 的 task map 只带活跃行（`ListTasks` 固定 `archived=false`）；`taskResponse` 新增 `archived` / `archived_at`。
- R6 CLI：`task archive <id>`、`task restore <id>`、`task list --archived`、`conversation restore <id>`、`conversation list --archived`；每个子命令配 `*_test.go`；README CLI 段与 API 表同步。

### 桌面端
- R7 `TaskList` 增加「已归档」Tab，数据来自 `GET /tasks?archived=1`（上限 200，`archived_at DESC`），组件本地 state，不进 snapshot。
- R8 `ConversationList` 增加「活跃 / 已归档」Tab；已归档数据来自 `listConversations(undefined, { archived: true, limit: 200 })`。
- R9 多选模式（D5）：列表头部「多选」IconButton 切换；各行 `<li>` 容器 + `Checkbox` + 原 `<button>`；顶部操作条 `BulkActionBar`（全选 / 归档 (n) 或 恢复 (n) / 取消）；选中态抽成 `useBulkSelection`，两列表复用。
- R10 活跃 Tab 上非终态 task 的 Checkbox 禁用（D2）；已归档 Tab 上不复用该禁用。
- R11 批量归档/恢复 = 对**被勾选的行**（不是当前 Tab 全部行）`Promise.allSettled` 逐条调单接口（D6），完成后 toast：全部成功「已归档 n 条」/「已恢复 n 条」，部分失败「归档 n 条，跳过 m 条」/「恢复 n 条，跳过 m 条」，并退出多选模式。
- R12 归档后自动关闭详情当且仅当 `selectedId ∈ 已归档集合`（D8）：store 在 `ui:task` 归档帧上删除 task 行并清空 `selectedTaskId`；`removeConversationFromList` 保留行但清空指向它的 `selectedConversationId`。
- R13 `TaskDetail` 在 `task.archived` 时显示「该任务已归档」Banner 并禁用取消/重试（防御路径，主路径不触达）。
- R14 `api/client.ts` 新增 `listTasks({archived,limit})`、`archiveTask`、`restoreTask`、`restoreConversation`，扩展 `listConversations`；`protocol.ts` `Task` 加 `archived` / `archived_at`。

## Acceptance Criteria

- AC1（R1/R2）终态 task 调 `DELETE /tasks/{id}` → 204；`queued|dispatched|running` → 409 且 message 为 `task is not terminal; cancel it first`；重复归档 → 204；handler 测试覆盖三条路径。
- AC2（R3）`POST /tasks/{id}/restore` 对已归档行 → 200 + `archived=false`；对未归档行 → 404。conversation 同理。
- AC3（R1/R4）`GET /tasks?archived=1` 只返回归档行且 `archived_at` 降序；`GET /tasks`（无参数）返回全部（CLI 兼容）；`GET /conversations` 无参数仍只返回活跃行。
- AC4（R5）`ui:snapshot` 中不出现任何 `archived=true` 的 task；归档/恢复各触发一次 `ui:task`（或 `ui:conversation`）帧。
- AC5（R6）五个 CLI 子命令存在且 `*_test.go` 通过；`nontica task list` 默认输出与改动前一致（仍含归档行）。
- AC6（R7/R8）桌面端「已归档」Tab 列出归档行（`archived_at DESC`，≤200），空时显示 EmptyState。
- AC7（R9/R10）进入多选模式后每行出现 Checkbox；活跃 Tab 上非终态 task 的 Checkbox 为 `disabled`；全选只勾选可用行。
- AC8（R11）3 条终态 task 中只勾选 2 条归档 → 恰好 2 次 `DELETE` 请求（未勾选的第 3 条不发请求）、toast「已归档 2 条」、被归档行从列表消失、退出多选模式；其中 1 条返回 409 时 toast「归档 1 条，跳过 1 条」；已归档 Tab 勾选 2 条恢复 → 行回到活跃 Tab。
- AC9（R12）归档当前选中的 task/conversation → 右侧详情变为空态；归档未选中的行 → 详情保持不变。
- AC10（R13）`TaskDetail` 收到 `archived=true` 的 task 时显示 Banner 且取消/重试按钮禁用。
- AC11 `make lint`、`make vet`、`go test ./...`、桌面端 `tsc`/`vitest`/`eslint` 全部通过。

## Out of Scope

- issue 的归档或 `cancelled` 状态（D1；`DeleteIssue` 保持硬删除）。
- 批量归档 REST/WS 接口（D6，前端循环单接口）。
- 详情面板内的单个「归档」按钮（D8，只从列表多选发起）。
- 归档行的搜索、按日期范围过滤、分页（上限 200 条，超出部分通过 CLI `--limit/--offset` 取）。
- `task list --all`（隐藏对话 turn）语义的任何变更。
- 自动归档策略（如"终态 30 天后自动归档"）。

## Open Questions

（无——产品决策已全部收敛到 D1–D8；剩余为仓库可回答的技术事实，在 design.md 中落实。）
