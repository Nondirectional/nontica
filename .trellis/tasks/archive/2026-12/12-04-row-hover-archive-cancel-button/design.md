# Design — issue/chat 行尾 hover 归档/取消按钮 + cancelled 终态

## 1. 架构与改动边界

三层改动，按依赖顺序：

| 层 | 文件 | 改动 |
|---|---|---|
| DB | `pkg/db/migrations/016_issue_cancelled.{up,down}.sql` | `issue.status` CHECK 约束加 `'cancelled'` |
| Go 后端 | `internal/service/issue.go`、`internal/handler/issue.go` | 新状态常量 + 人工转换白名单 + PATCH 校验 + 409 规则 |
| 共享协议 | `desktop/src/shared/protocol.ts` | `IssueStatus` union 加 `'cancelled'` |
| Renderer | `desktop/src/renderer/src/features/issues/issue-status.ts`、`IssuesPage.tsx`、`IssueDetail.tsx`（零改动，自动生效）、`features/conversations/ConversationList.tsx` | 状态镜像 + 行尾按钮 |

不动的：WS 协议结构（status 是字符串帧字段）、store 层（`ui:issue`/`ui:conversation` 按原样存）、`pkg/db/queries/*.sql`（无新查询，不需要 `sqlc generate`）、闲时 auto-run（候选只选 `status='open'`，`pkg/db/queries/issue.sql:23`，cancelled 天然排除）。

## 2. 状态机契约（后端权威）

### 新转换表（`internal/service/issue.go` `humanIssueTransitions`）

```
open       → cancelled   (新增)
in_progress→ cancelled   (新增)
in_review  → cancelled   (新增)
done       → cancelled   ✗ 拒绝
cancelled → open        (新增；done→open 同款"重新打开")
cancelled → done/in_review/其他 ✗ 拒绝
```

系统转换（claim→in_progress、terminal→in_review/open）完全不触碰 cancelled：人工终态只从 `advanceIssueOnStart` 的 from 列表（open/in_review）自然绕开——cancelled 不在列表中，CAS 无操作。

### PATCH 409 规则（`internal/handler/issue.go` UpdateIssue）

现有规则只覆盖 `to==open && from==in_progress`。新增：**`to==cancelled` 时无条件 `CountActiveRuns`**（不限 from）——理由：cancelled 是新语义，一条 count 查询的成本换掉所有"带活跃 run 被取消"的组合；in_progress 下必有活跃 run、open/in_review 下查 0 行直通，无 race 窗口。

实现形态：在现有 `if req.Status != nil` 块内，`CanTransitionIssue` 校验之后：

```go
if to == service.IssueStatusCancelled {
    active, err := h.DB.CountActiveRuns(r.Context(), id)
    ...if active > 0 → 409 "issue has active runs"
}
```

（现有 `to==open && from==in_progress` 分支保持不变，避免行为漂移。）

`validIssueStatuses`（handler/issue.go:26-31）加 `service.IssueStatusCancelled: true` —— 它同时服务 list 端点的 `?status=` 过滤，`?status=cancelled` 自动可用。

### 派生痕迹

人工转换不走 `transitionIssueStatus`（那是系统路径，会写 status_change comment）。**PATCH 路径当前不写 status_change comment**（现状：re-queue/打回/验收都不写，时间线无痕迹）。cancelled 转换沿用现状：不写 comment，保持与现有人工转换一致。

> 备选（不采纳）：给所有人工转换补 status_change comment。超出本任务 scope，时间线现状已可接受。

## 3. Migration

`004_issue.up.sql` 的 CHECK 是匿名约束（PG 默认名 `issue_status_check`）。

**016_issue_cancelled.up.sql**：
```sql
ALTER TABLE issue DROP CONSTRAINT issue_status_check;
ALTER TABLE issue ADD CONSTRAINT issue_status_check
    CHECK (status IN ('open','in_progress','in_review','done','cancelled'));
```

**016_issue_cancelled.down.sql**（先清数据再收约束，保证可逆）：
```sql
UPDATE issue SET status = 'open' WHERE status = 'cancelled';
ALTER TABLE issue DROP CONSTRAINT issue_status_check;
ALTER TABLE issue ADD CONSTRAINT issue_status_check
    CHECK (status IN ('open','in_progress','in_review','done'));
```

注：013_task_archive 先例里 task 表的 status CHECK 是怎么改的（如有更惯用的约束重命名模式，实现时对齐先例）。

## 4. 前端状态镜像（`issue-status.ts` + `protocol.ts`）

- `IssueStatus = 'open' | 'in_progress' | 'in_review' | 'done' | 'cancelled'`（protocol.ts:224）
- `STATUS_VIEW` 加 `cancelled: { label: '已取消', dot: 'off', badge: 'danger' }`（danger 与 done 的 success 区分废弃语义）
- `IssueFilter` 加 `'cancelled'`；`ISSUE_FILTER_OPTIONS` 追加 `{ value: 'cancelled', label: '已取消' }` 为第 5 个 tab；`matchIssueFilter` 加 `case 'cancelled': return issue.status === 'cancelled'`（cancelled 在现有 'open'/'all' 等所有 tab 的行为由穷尽 switch 保证）
- `issueActions` 加 `case 'cancelled'`：重新打开（next: 'open'，variant 'secondary'，description 与 done→open 同款）。IssueDetail header 的 transition 按钮由 `issueActions` 驱动（IssueDetail.tsx:202/252-261），**零改动自动出现「重新打开」**
- 兼容性：`issueStatusView` 已有 `?? { label: status, dot: 'unknown', badge: 'neutral' }` 兜底（issue-status.ts:20-22），旧前端撞到新状态字符串不崩；`Record<IssueStatus, ...>` 穷尽性由 TS 编译器强制。

## 5. 行尾 hover 按钮交互

项目 hover 惯例（沿用，不发明新样式）：`opacity-0 transition-opacity group-hover:opacity-100`（`WorkspaceSwitcher.tsx:112-125`、`MessageStream.tsx:70-105`）。

### 5a. issue 行（`IssuesPage.tsx`）

`ToggleRow` 的 `ContextMenu.Trigger asChild > div` 已带 `group` class（IssuesPage.tsx:92）。结构：

```
<ToggleRow issue>                    // div.group + 右键菜单
  <SelectCell className="min-w-0 flex-1">  // button：badge / title / run 状态；删行尾时间 span
  <RowActionIcon issue>              // 新组件：shrink-0，opacity-0 group-hover:opacity-100
  {issue.auto_run && <AutoRunIcon/>}
</ToggleRow>
```

`RowActionIcon`（新函数组件，同文件内）行为：
- `status ∈ {open, in_progress, in_review}` → 图标按钮「取消」（X 形图标），title="取消 issue"，点击 `updateIssue(issue.id, { status: 'cancelled' })`
- `status == 'cancelled'` → 「重新打开」（RotateCcw 形图标），title="重新打开"，点击 `updateIssue(issue.id, { status: 'open' })`
- `status == 'done'` → 渲染 null
- 点击后 toast：成功「已取消 issue」/「已重新打开」；`ApiError` 直接 toast 其 message（409 "issue has active runs" 自然透出）；模式复刻 `ToggleRow.toggle`（toggling 防抖 + finally 复位）
- **不弹 confirm**（PRD 决议：可逆操作）
- 不更新 `realtimeStore` 乐观状态——服务器 `NotifyIssueUpserted` 回推 `ui:issue` 帧驱动（handler UpdateIssue 末尾已有）

### 5b. chat 行（`ConversationList.tsx`）

`ConversationRow` 整行是 `<button>`（:242-247），嵌套按钮非法。改造：

```
<li ... className={selecting ? 'flex items-center gap-2 py-1.5' : 'group flex items-center gap-1'}>
  {selecting && <Checkbox .../>}
  <ConversationRow .../>   // button 保持 flex-1（className 加 min-w-0 flex-1），删行尾时间 span
  {selecting ? null : <RowActionIcon filter={filter} conversation={...}/>}
</li>
```

`RowActionIcon`（同文件内新组件）：
- `filter == 'active'` → 「归档」（Archive 形图标），title="归档对话"，点击 `archiveConversation(conversation.id)`
- `filter == 'archived'` → 「恢复」图标，title="恢复对话"，点击 `restoreConversation(conversation.id)`
- toast：成功「已归档」/「已恢复」；ApiError 透出
- **无乐观更新**：archive 走 WS archived 帧（realtime.ts:658-666 已处理）；restore 走 `notifyConversationUpserted`（handler/conversation.go:329）回活跃列表 + `useArchivedConversations` 的 snapshotRevision refetch（:39-64）——与 bulk archive/restore 完全同链路，无手动刷新
- `selecting` 模式（bulk 多选）下不渲染，避免误触

### 5c. 删除项

- IssuesPage.tsx:196-201 时间 span（`formatRelativeTime(issue.updated_at)` + `formatAbsoluteTime` title）
- ConversationList.tsx:251-254 时间 span
- 两文件的 `formatRelativeTime` import 若再无他用则删（`formatAbsoluteTime` 同查）
- hover 失去时间后：更新时间仅存于详情页（IssueDetail meta chips；ConversationView.tsx:304），行级 tooltip 不保留

## 6. 测试策略

**Go**（`DATABASE_URL=… go test -race -count=1 ./...`，无 DB 时相关测试跳过）：
- `internal/service/issue_transition_test.go`：`CanTransitionIssue` 表驱动加 cancelled 全组合（3 个 from ✓、done ✗、cancelled→open ✓、cancelled→done/in_review ✗）
- `internal/handler/issue_test.go`（DB-backed）：PATCH status=cancelled 成功（open/in_progress/in_review 各一）；in_progress + 活跃 run → 409；done → 409；cancelled→open 往返；list `?status=cancelled` 过滤

**Renderer**（`cd desktop && npm run typecheck && npm run test`）：
- `issue-status.test.ts`：STATUS_VIEW/matchIssueFilter/issueActions 的 cancelled 用例
- `IssuesPage.test.tsx`：非终态行 hover 出现取消按钮（getByTitle）；cancelled 行出现重新打开；done 行无按钮；点击取消触发 `updateIssue({status:'cancelled'})` mock；时间文案不再渲染
- `ConversationList.test.tsx`：active 行 hover 归档按钮 + 点击 `archiveConversation`；archived 行恢复按钮；selecting 模式无按钮；时间文案不再渲染

## 7. 风险与回滚

| 风险 | 缓解 |
|---|---|
| 约束名与实际不符（004 匿名 CHECK） | PG 默认名 `issue_status_check`；若环境已重命名，migration 失败于第一个语句，`golang-migrate` 事务回滚，无半应用状态 |
| 旧前端（部署分叉）收到 cancelled | `issueStatusView` fallback 不崩；filter tabs 无「已取消」但「全部」可见 |
| 用户误点取消 | 可逆（重新打开），无 confirm 是有意决策 |
| 行点击与行尾按钮点击冲突 | 按钮 `event.stopPropagation()` 或按 DOM 结构天然分离（button 外层 li/div），实现时以测试覆盖 |

回滚：migration down（§3）+ 各层改动按文件独立 revert；状态机白名单收缩即恢复原语义，已写的 cancelled 行被 down 脚本归一为 open。
