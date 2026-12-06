# 修复已归档对话列表不刷新

## Goal

归档对话后切到「已归档」Tab 必须立刻看到该对话；恢复后必须从「已归档」列表消失。当前桌面端的已归档列表只在挂载 / 切 workspace / WS 重连时重拉，用户归档若干对话后切 Tab 只看到空态「没有已归档的对话」，像是数据丢了（实际服务端已归档成功）。

## Background（已确认的事实）

- 用户报告（2026-12-06）：归档若干对话后，tab 从「活跃」切到「已归档」，列表完全为空。
- 远端服务端实测：`GET /api/workspaces/031eb9e7-…/conversations?archived=1&limit=500` → 200，返回 9 条全部 `archived=true`；桌面端实际调用 `?archived=1&limit=200` 同样 9 条。服务端二进制为当天 13:48 部署的最新代码。**数据没有丢，服务端与接口正常。**
- 归档 / 恢复的推送链路：`internal/handler/conversation.go:391`（archive）/ `:421`（restore）→ `notifyConversationUpserted` → `ui:conversation` 帧 → `desktop/src/renderer/src/realtime/ws.ts:299-300`：`archived ? store.removeConversationFromList(id) : store.upsertConversation(c)`。
- `removeConversationFromList`（`desktop/src/renderer/src/store/realtime.ts:664-673`）、`upsertConversation`（`:637-644`）、`setConversations`（`:648-658`）都 `bump('conversations','conversation')`，**都不 bump `snapshot`**；`ui:snapshot` 只在 WS 连接建立时发一次（`internal/handler/ui_ws.go:30-35`）。
- `desktop/src/renderer/src/features/conversations/ConversationList.tsx:55-80` `useArchivedConversations(workspaceId, snapshotRevision)`：effect deps `[workspaceId, snapshotRevision]`，开头 `setRows(null)`，`getApi().listConversations(undefined, { archived: true, limit: 200 })`。该 hook 无条件调用（挂载即拉一次，与当前 tab 无关）。
- `ConversationList.tsx:151-169` tab 切换只 `setFilter(next)`（+ 退出多选），不触发任何重拉。
- `store/hooks.ts` 已有 `useTasksRevision` / `useSnapshotRevision` / `useCommentsRevision`，**没有** conversations revision 的 hook；`realtime.ts` 的 `revs` 已含 `conversations` 键。
- 「已归档」Tab 走 REST 懒加载、组件本地 state 是设计决定（12-02-archive-bulk D4；spec `.trellis/spec/frontend/state-management.md` §Archived rows），本任务不改变这一架构。
- 任务侧对照：`removeTaskFromList`（`realtime.ts:589`）会 bump `tasks`，`IssueDetail` 用 `useTasksRevision` 重拉，所以 issue 的 runs 不会出现同类问题；本 bug 只在 conversation 侧。

## Requirements

- R1 `realtime.ts` 暴露 `getConversationsRevision = (): number => this.revs.conversations`（与 `getSnapshotRevision` 同形）。
- R2 `store/hooks.ts` 新增 `useConversationsRevision(): number`，`useSyncExternalStore(realtimeStore.subscribe, realtimeStore.getConversationsRevision)`。
- R3 `ConversationList.tsx` `useArchivedConversations` 的 effect deps 改为 `[workspaceId, snapshotRevision, conversationsRevision]`，重拉触发时机 = 挂载 / 切 workspace / WS 重连 / **任一 `ui:conversation` 帧**（归档、恢复、新建、改名、turn 结束 touch）。
- R4 重拉期间保留旧行：把「加载中」从「`rows === null`」改为「`rows === null`（首次）**或**已有行且正在重拉」，列表不闪烁为「正在加载…」/空态；错误路径保持 `setRows([])` + `toast.error`（首次加载失败时）——**保留旧行 + toast**（与「不闪烁」一致）。
- R4 备选（更小改动）：若实现时发现 R4 的保留旧行引入抖动，允许退回「重拉即清空」的行为，但必须在 design.md 记录原因。
- R5 修正 `ConversationList.tsx` 顶部注释与 `RowActionIcon` 的 doc comment（`:271-276`）：去掉「restore … snapshotRevision refetch」的错误描述，改为描述 conversations revision 触发。
- R5b 修正 `.trellis/spec/frontend/state-management.md` §Archived rows 中 `useArchivedConversations` 的刷新条件描述（当前写的是 `[workspaceId, snapshotRevision, reloadTick]`，代码实际没有 `reloadTick`）——放入 Phase 3.3 spec update 一并处理，PRD 仅记录。
- R5b 记录对照：task 侧 `removeTaskFromList` bumps `tasks` + `IssueDetail` 经 `useTasksRevision` 重拉；本任务是 conversation 侧的对称补齐。

## Acceptance Criteria

- AC1 `ConversationList.test.tsx` 新增用例：挂载时 `listConversations` 返回 `[]`，组件不重挂载，store 收到一条归档帧（`realtimeStore.removeConversationFromList('c9')` 或等价的 `ui:conversation` 帧）后，切到「已归档」Tab 能看到该行（mock 第二次返回 `[c9 archived]`）。
- AC2 同文件新增用例：恢复路径——已归档 Tab 显示 `c9`，store 收到 `archived:false` 的 upsert 帧（恢复）后，重拉返回 `[]`，`c9` 从列表消失。
- AC3 现有用例「shows 正在加载… while the archived fetch is in flight」仍通过（首次加载语义不变）。
3a. 现有用例「shows 正在加载… while the archived fetch is in flight and toasts errors」仍通过（首次加载语义不变）。
- AC4 `pnpm -C desktop exec tsc --noEmit` → 0 errors。
- AC5 `pnpm -C desktop test` → 全绿。
- AC6 手工验证：桌面端连远端，归档一条对话 → 切「已归档」Tab 立即出现该行；恢复一条 → 立即消失。

## Out of Scope

- 服务端任何改动（数据与接口已验证正常）。
- 已归档行进入 store / snapshot（12-02-archive-bulk D4 明确排除；spec §Archived rows 明确「Do not add archived rows to the store maps」）。
- 已归档列表分页 / 搜索 / 排序变更。
- `ConversationsPage` 活跃列表的加载（`setConversations` 保留 store 中已有 archived 行的行为不变）。
- 修复 `TaskList` 侧：不存在（`removeTaskFromList` bump `tasks`，无 TaskList 已归档 Tab 了——12-03-remove-tasks-view 已移除独立 Tasks 视图）。

## Open Questions

（无——根因与修复方案已由代码路径确认，剩余为仓库可回答的实现细节。）
