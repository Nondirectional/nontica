# Implement — issue/chat 行尾 hover 归档/取消按钮 + cancelled 终态

按依赖顺序分 5 个提交级步骤；每步自带验证，通过才进下一步。

## Step 1 — DB migration

- [x] 新建 `pkg/db/migrations/016_issue_cancelled.up.sql` / `.down.sql`（design §3；down 先 `UPDATE ... SET status='open' WHERE status='cancelled'` 再收约束）
- [x] 对照 013_task_archive 的约束改写先例，约束名/事务形态对齐

验证：无独立测试；Step 4 的 DB-backed handler 测试会真实跑 migration。
回滚点：单文件对，删除即回滚。

## Step 2 — Go 状态机

- [x] `internal/service/issue.go`：加 `IssueStatusCancelled = "cancelled"`；`humanIssueTransitions` 加 open/in_progress/in_review→cancelled 与 cancelled→open；文件头注释补人工转换清单
- [x] `internal/handler/issue.go`：`validIssueStatuses` 加 cancelled；UpdateIssue 的 `req.Status` 块内加 `to==cancelled` 时无条件 `CountActiveRuns` → 409（design §2）
- [x] `internal/service/issue_transition_test.go`：表驱动补全 cancelled 组合
- [x] `internal/handler/issue_test.go`：DB-backed 用例（PATCH 成功×3、活跃 run 409、done 409、cancelled→open、list ?status=cancelled）

验证：
```bash
go build ./... && go vet ./...
DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./internal/...
```

## Step 3 — 协议 + 状态镜像

- [x] `desktop/src/shared/protocol.ts:224` `IssueStatus` union 加 `'cancelled'`（注释同步：人工可设转换）
- [x] `desktop/src/renderer/src/features/issues/issue-status.ts`：`STATUS_VIEW` 加 cancelled（已取消 / off / danger）；`IssueFilter` 加 'cancelled'；`ISSUE_FILTER_OPTIONS` 第 5 tab「已取消」；`matchIssueFilter` 加 case；`issueActions` 加 cancelled→重新打开（description 对齐 done→open 文案风格）
- [x] `desktop/src/renderer/src/features/issues/issue-status.test.ts` 补用例

验证（编译器会强制 `Record<IssueStatus,…>` 穷尽，漏改立刻报错）：
```bash
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test -- issue-status
```

确认点：IssueDetail header 应自动出现 cancelled 行的「重新打开」按钮（`issueActions` 驱动，IssueDetail.tsx:202/252-261 零改动）——手验。

## Step 4 — 行尾按钮（renderer）

- [x] `IssuesPage.tsx`：删时间 span（:196-201）；新增 `RowActionIcon`（取消/重新打开/done→null，design §5a）；放 `SelectCell` 之后、`AutoRunIcon` 之前；点击走 `updateIssue`，toast 复刻 `ToggleRow.toggle` 模式；不弹 confirm
- [x] `ConversationList.tsx`：删时间 span（:251-254）；`li` 恒定 `group flex items-center gap-1`（selecting 分支保留）；`ConversationRow` 主体 button 加 `min-w-0 flex-1`；新增 `RowActionIcon`（active→归档 `archiveConversation`，archived→恢复 `restoreConversation`，selecting 时不渲染，design §5b）
- [x] 清理两文件的 `formatRelativeTime` / `formatAbsoluteTime` import（若无他用）
- [x] `IssuesPage.test.tsx` / `ConversationList.test.tsx` 补按钮与时间删除用例

验证：
```bash
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
```
手验：dev 起应用 → issue/chat 行 hover 出按钮、点击后列表按 WS 帧更新、已取消 tab 只见 cancelled、已归档行可单条恢复。

## Step 5 — 收尾

- [x] 全量门禁：`go test -race ./...`（带 DATABASE_URL）+ `pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test`
- [x] `desktop/electron.vite.config.ts` 的既有未提交改动与本任务无关，**不得混入本任务提交**
- [x] spec 候选：issue 状态机新终态 + 行尾 hover 按钮惯例 → 走 trellis-update-spec
- [x] 提交（feat(desktop) + feat(backend) 或单提交按仓库习惯）+ `task.py archive`

## 风险文件

- `internal/handler/issue.go`（PATCH 热路径，改动最小化：只加分支不动现有规则）
- `ConversationList.tsx`（li 结构变化波及 selecting 布局——测试覆盖三种模式：active/archived/selecting）
- migration 016（约束名不符即失败回滚，不产生半状态）
