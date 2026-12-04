# issue/chat 行尾时间文案改为 hover 归档/取消按钮

## Goal

issue 列表与 chat 列表的行尾目前显示『N 小时前』相对时间文案，信息价值低且占据行尾空间。改为：行尾平时留空，hover 该行时显示一个操作按钮——chat 行为**归档**（现有能力），issue 行为**取消**（新增 `cancelled` 终态，后端状态机扩展）。

## Background（现状）

- issue 行尾时间：`desktop/src/renderer/src/features/issues/IssuesPage.tsx:196-201`（`formatRelativeTime(issue.updated_at)`，title 悬浮为绝对时间）
- chat 行尾时间：`desktop/src/renderer/src/features/conversations/ConversationList.tsx:251-254`（`formatRelativeTime(conversation.updated_at)`）
- chat 侧归档能力已齐全：`archiveConversation()` / `restoreConversation()`（`desktop/src/renderer/src/api/client.ts:468-473`）、活跃/已归档 tabs、WS 层处理 archived 帧（`store/realtime.ts:658-666`）；已归档 tab 只有 bulk 恢复（`ConversationList.tsx:129`），无行级恢复按钮
- issue 状态机：`internal/service/issue.go` — 4 状态常量、`humanIssueTransitions` 白名单（:45-48）、系统转换（claim→in_progress；terminal run→in_review/open）
- DB：`pkg/db/migrations/004_issue.up.sql` — `status TEXT CHECK (status IN ('open','in_progress','in_review','done'))`，新增值需 migration 改 CHECK
- PATCH 校验：`internal/handler/issue.go:26-31` `validIssueStatuses`；活跃 run 拒绝先例 `:378-392`（`CountActiveRuns > 0` → 409）
- 闲时 auto-run 候选只选 `status='open'`（`pkg/db/queries/issue.sql:23`），cancelled 天然不会被自动推进捡起
- WS：`ui:issue` 帧直接带 status 字符串；前端 `IssueStatus` union 加值即可，无协议结构改动
- 实现约束：`ConversationRow` 整行是 `<button>`（`ConversationList.tsx:242-247`），行内嵌套操作按钮需调整行容器结构

## Requirements

### cancelled 终态（后端 + 前端状态机扩展）

- [R1] 新增 issue 状态 `cancelled`：
  - 可达性：`open / in_progress / in_review → cancelled`（人工 PATCH）；`done → cancelled` 不允许
  - 活跃 run 时 PATCH → cancelled 返回 409（同 re-queue 规则：先取消 run 再取消 issue）
  - 重新打开：`cancelled → open` 允许（人工 PATCH 不写 status_change comment，时间线只记 run 事件，与 re-queue 现状一致）
  - migration 016：`issue.status` CHECK 约束加 `'cancelled'`
  - `validIssueStatuses` / `humanIssueTransitions` / 状态机注释同步更新
- [R2] 前端状态机镜像：`issue-status.ts` 的 `STATUS_VIEW`（cancelled 中文标签 + dot/badge）、`matchIssueFilter`/`ISSUE_FILTER_OPTIONS`（新增「已取消」tab，共 5 tab）、`issueActions`（cancelled → 重新打开）同步扩展；`protocol.ts` `IssueStatus` union 加 `'cancelled'`。

### 行尾 hover 按钮

- [R3] 删除 issue 行尾、chat 行尾的相对时间文案（连同容器 span）。
- [R4] chat 行：hover 整行时行尾显示归档按钮；点击调 `archiveConversation(conversation.id)`，走现有 WS 归档链路，无乐观更新。**不弹确认对话框**（决议：可逆操作，与 bulk archive 无 confirm 惯例一致）。
- [R5] issue 行：hover 整行时行尾显示「取消」按钮 → PATCH status=cancelled；显示条件为非终态（open/in_progress/in_review）；cancelled 行尾显示「重新打开」；done 行尾维持现状（无按钮，详情内已有操作）。有活跃 run 时点击报 409 错误提示。不弹确认对话框。
- [R6] 已归档 tab 的行尾 hover 显示「恢复」按钮 → `restoreConversation(conversation.id)`（决议：纳入，与归档对称，成本极低）；bulk 多选模式下不渲染行级按钮。

## Acceptance Criteria

- [ ] issue/chat 行尾不再显示相对时间文案。
- [ ] chat 行 hover 出现归档按钮；点击后行从活跃列表消失（WS 归档帧驱动），已归档 tab 可见、可 bulk 恢复。
- [ ] PATCH `status=cancelled` 在 open/in_progress/in_review 下成功，done 下 409；有活跃 run 时 409；`cancelled→open` 成功。
- [ ] issue 行 hover：非终态显示「取消」，cancelled 显示「重新打开」，done 无按钮。
- [ ] cancelled issue 不会被闲时 auto-run 捡起（候选查询只选 open，现有行为不受影响）。
- [ ] 「已取消」tab 出现在 issue 列表第 5 个 tab，仅显示 cancelled。
- [ ] 按钮 hover/点击不影响行选中、右键菜单、bulk 多选等既有交互。
- [ ] 已归档 tab 行 hover 出现「恢复」按钮，单条恢复走现有 restore 链路。
- [ ] 后端状态机测试（transition tests）、前端组件测试更新并通过。

## Out of Scope

- 确认对话框（两项操作均可逆，决议不加）
- issue 删除入口调整、done→cancelled、cancelled 的 batch 操作
- 人工转换补写 status_change timeline comment（现状 re-queue/打回同样不写，超出 scope）

## Notes

- 复杂任务三件套齐备：`prd.md` / `design.md` / `implement.md`。技术契约见 design.md（状态机规则、migration、DOM 结构、hover 惯例、WS 链路），执行顺序与验证命令见 implement.md。
