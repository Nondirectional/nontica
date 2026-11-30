# 设计：tail 优先重放 + 向上分页

## 现状与缺陷

```
服务端 ConversationMessages (internal/handler/conversation.go:515)
  ListConversationTasks (ORDER BY created_at, id ASC, 无 LIMIT)
  → 从最旧 task 装填 → 每任务 ListTaskMessages(seq ASC)
  → remaining = conversationReplayLimit(5000)
  → 超限 → 丢弃尾部（最新轮次），NextAfter = "<task_id>:<seq>"（指向已返回的最后一行）
```

前端 `ConversationView.tsx` 只调 `conversationMessages(id)`，不传 `after`、不读 `truncated/next_after`。多轮长会话（流式 delta 每条成 task_message 行，一轮回复轻松上千行）超 5000 行时**最新轮次直接丢失**。

## 目标语义（方案②：tail 优先 + 向上分页）

| 方面 | 现状 | 新语义 |
|---|---|---|
| 默认窗口 | 最旧 5000 行 | **最新** 5000 行 |
| 截断方向 | 丢最新 | 丢最旧，`truncated=true` + `next_after` 指向已返回的最早行 |
| `?after=` | 向更新方向续拉 | **向更旧方向**续拉 |
| 响应顺序 | tasks 旧→新，seq 升序 | 不变（只改装填方向，不改展示顺序） |
| 游标格式 | `<task_id>:<seq>` | 不变 |

自底向上装填但响应保持正序，客户端拼接时天然「前向插入」到现有列表头部。

## 服务端设计

### SQL（pkg/db/queries/）

新查询两个（现有 `ListConversationTasks` / `ListTaskMessages` 保留，其他调用方不动）：

```sql
-- name: ListConversationTasksDesc :many
SELECT * FROM task WHERE conversation_id = @conversation_id
ORDER BY created_at DESC, id DESC;

-- name: ListTaskMessagesDesc :many
SELECT * FROM task_message
WHERE task_id = @task_id AND (@after_seq IS NULL OR seq < @after_seq)
ORDER BY seq DESC
LIMIT @max_rows;
```

- `@after_seq IS NULL` 分支让同一查询覆盖「无游标」（取尾部）与「有游标」（取更旧）两种情况。
- 不给 task 层 LIMIT：conversation 轮数有限（spec 原判断仍成立），行数上限在 handler 层计。
- `make sqlc` 重生成 `pkg/db/generated`，与查询同 commit。

### handler 重写装填逻辑（conversation.go ConversationMessages）

```
tasks := ListConversationTasksDesc(convID)
if cursor 已知: 定位游标所在 task（afterTaskIndex），从该 task 起向更旧遍历
remaining := conversationReplayLimit
遍历（新→旧）:
    rows := ListTaskMessagesDesc(taskID, cursorInTask?cursor.Seq:NULL, remaining)
    累积到 buf（此时 buf 内是 新→旧 顺序）
    remaining -= len(rows)
    if remaining == 0 → truncated = len(rows 满额)…（见下）
最后: 反转 buf → 正序; tasks 结构同理按时间正序输出
```

截断判定：当 `remaining` 归零且仍有未读更旧内容时 `Truncated=true`，`NextAfter = fmt.Sprintf("%s:%d", 当前task.ID, 当前task最早已返回行.Seq)`。注意边界：恰好装满（remaining 归零但已无更旧内容）时再多拉一行验证，或在循环外做一次 `EXISTS` 探测 —— 采用**多拉一行法**（`LIMIT @max_rows` 传 `remaining+1`，多出的一行仅用于判定截断并构成 next 游标），避免额外查询。

> 验证点：`ListTaskMessagesDesc` 传 `min(remaining+1, cap)`，超出 remaining 的首行（seq 最小）即截断证据，丢弃该行本身、用其 seq 做 `NextAfter`。

游标解析复用 `parseConversationCursor`（:590，`LastIndex(":")`）。

### 响应结构（protocol 不变）

`conversationMessagesResponse{Tasks, Truncated, NextAfter}` 字段与 JSON tag 均不变；`conversationTaskMessages` 内 messages 仍为 seq 正序数组。语义变化仅体现在服务端装填方向上 —— 无 wire 契约破坏，protocol.ts 无需改动（可选：注释更新）。

### 测试重写（conversation_test.go）

`TestConversationMessagesReplay` 现有断言按旧（head 优先）语义写死，需要按新语义重写：

- full replay：默认请求 → 断言返回**最后** N 行（含最新 task）、`truncated=false`（当行数 < limit）。
- 超限：seed 足量行（或临时调小 conversationReplayLimit，沿用现有手法）→ 断言返回尾部窗口、`truncated=true`、`next_after` 指向最早已返回行；带 `?after=` 续拉得到更旧行、继续直到 `truncated=false`。
- 游标语义：`?after=<task>:<seq>` 只返回该 task 内 seq 更小行 + 更旧 task 的行。
- malformed cursor → 400；未知 conversation → 404；空会话 → 空 tasks。

## 前端设计（ConversationView.tsx）

### 状态

```ts
// 分页状态（新）
const [olderCursor, setOlderCursor] = useState<string | null>(null); // null = 没有更旧可拉 / 未开始
const [loadingOlder, setLoadingOlder] = useState(false);
// replay 数据仍存 turns，已加载的更旧轮次 merge 进同一 turns 状态
```

初次 replay（现有 effect，`[conversation.id, activeId]` deps）：
1. 拉 `conversationMessages(id)`（不带 after）。
2. `setTurns(groupTurns(...))` 之外，读 `res.truncated`：`truncated → setOlderCursor(res.next_after)` else `setOlderCursor(null)`。
3. **refetch 不清空旧历史**：refetch 时若 `olderCursor !== null`（已有更旧历史加载过），首屏窗口仍是全量重放 + 保留已加载旧轮次 —— 简单做法：refetch 结果 merge 进现有 turns（按 task_id 合并、消息按 seq 去重），不整体覆盖。用现成的 `mergeTurns(prevTurns, newTasks)` 辅助（新写，测试覆盖）。

「加载更早消息」按钮（列表顶部）：

```tsx
{olderCursor && (
  <Button variant="ghost" size="sm" disabled={loadingOlder}
    onClick={async () => {
      setLoadingOlder(true);
      const res = await getApi().conversationMessages(conversation.id, olderCursor);
      // 更旧方向: 前向拼接（unshift 语义），seq 去重
      setTurns(prev => mergeTurns(res.tasks → turns, prev));
      setOlderCursor(res.truncated ? res.next_after : null);
      setLoadingOlder(false);
    }}>
    {loadingOlder ? '加载中…' : `加载更早消息${olderCount ? `（还有 ${olderCount} 轮）` : ''}`}
  </Button>
)}
```

交互模式对齐 MessageStream 的「加载更多（前 N 条）」按钮（component-guidelines 已认可的窗口模式）。olderCount 可先不做（后端不返回剩余计数）——按钮文案就「加载更早消息」。

### 与直播轮的拼接

不变：replay 行跳过 `task_id === activeId`，直播轮走 `useMessages(activeId)`。refetch merge 时同样跳过 activeId 的 replay 行。

### 前端测试（ConversationView.test.tsx 复用现有基建）

- mock 首次 `conversationMessages(id)` → `{tasks:[turns A,B], truncated:true, next_after:'tA:1'}`；点按钮 → mock 二次 `(id, 'tA:1')` → `{tasks:[turns 更旧], truncated:false}` → 断言旧轮次渲染在顶部、按钮消失。
- mock refetch（activeId 变化）后已加载旧轮次仍在。
- mock `truncated:false` → 按钮不渲染。

## CLI 设计（cmd/nontica/conversation.go show）

循环：打印 → truncated? 续拉 after=next_after → 直到 false。转义处理保持现有逻辑，仅加循环 + 去掉手拼提示文案（保留 stderr 提示当 API 异常）。

## 兼容与迁移

- 无 DB schema 变更（新查询只读既有表）。
- 无 wire 契约变更（响应字段不变，语义翻转已在 R1 说明）。CLI 与前端同步升级，同 commit 落地。
- 旧客户端（若有第三方直接消费该 API 并依赖 head 语义）不在考虑范围（单仓库自产自销）。

## 风险与回滚

- 主要风险：截断判定的 off-by-one（多拉一行法的边界）。测试覆盖：恰好 5000 行、5001 行、跨 task 边界截断。
- 回滚：单 commit revert 即可（SQL + generated + handler + 前端 + CLI + spec 全在一个 commit）。
