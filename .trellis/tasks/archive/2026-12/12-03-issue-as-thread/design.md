# Design: Issue 作为话题

> 对应 `prd.md` R1–R6 / AC1–AC9。本文只写技术边界、契约、数据流、取舍与回滚形态；执行清单在 `implement.md`。

## 0. 设计原则

1. **task 表与状态机不动**（它就是 multica 的 `agent_task_queue`，调研确认同构：queued → dispatched → running → terminal，`FOR UPDATE SKIP LOCKED` claim）。改的是「谁创建它、为什么创建、记忆归谁、结果落到哪」。
2. **评论是唯一写入面**：人类 API 不再有「创建执行」的入口；`POST …/tasks` 保留给排障 / 脚本（README 已标注高级用法），但桌面端与 `issue` 命令组不再触达它。
3. **一切推导在事务内**：评论落库 + 分派（合并 / steer / 新建 run）同一事务；run 终态 + 合成评论 + issue 状态同一事务。UI 帧一律 commit 后发（spec：hook rule）。
4. **daemon 协议只增不改**：`ClaimedTask` 新增字段全部 `omitempty`，旧 daemon 忽略；`TaskCompleteRequest` / `TaskFailRequest` 新增 `session_file` 可选字段。desktop 与 daemon 同版发布，但协议保持向后兼容以便 `deploy-daemon` 回滚。

## 1. 数据层（migration `015_issue_thread`）

```sql
CREATE TABLE issue_comment (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    issue_id        UUID NOT NULL REFERENCES issue(id) ON DELETE CASCADE,
    author_type     TEXT NOT NULL CHECK (author_type IN ('member','agent','system')),
    type            TEXT NOT NULL CHECK (type IN ('comment','status_change','run_result','run_error','run_cancelled')),
    body            TEXT NOT NULL,
    agent_id        UUID,                      -- 评论指向的 agent（member 评论的分派目标 / agent 评论的作者）；无 FK，沿用 task.agent_id 规则（spec database-guidelines：历史行存活 agent 删除）
    source_task_id  UUID REFERENCES task(id) ON DELETE SET NULL,  -- 产出它的 run
    trigger_task_id UUID REFERENCES task(id) ON DELETE SET NULL,  -- 本评论触发的 run（queued / coalesced / steered 指向那个 run）
    dispatch        TEXT NOT NULL DEFAULT 'none' CHECK (dispatch IN ('none','queued','coalesced','steered')),
    parent_id       UUID REFERENCES issue_comment(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX issue_comment_one_result_per_task ON issue_comment(source_task_id) WHERE type IN ('run_result','run_error','run_cancelled');
CREATE INDEX issue_comment_issue_idx ON issue_comment(issue_id, created_at);
CREATE INDEX issue_comment_source_task_idx ON issue_comment(source_task_id);

ALTER TABLE task
    ADD COLUMN trigger_comment_id UUID REFERENCES issue_comment(id) ON DELETE SET NULL,
    ADD COLUMN coalesced_comment_ids UUID[] NOT NULL DEFAULT '{}';

ALTER TABLE issue ADD COLUMN session_ref JSONB NOT NULL DEFAULT '{}';   -- {agent_id: "issue-<issue>-<agent>.jsonl"}
```

**取舍**：
- `trigger_task_id` + `dispatch` 放在评论行而不是只放 task 侧：时间线渲染「这条发言产生了哪个 run」一次查询可得，不必反查 task；task 侧 `trigger_comment_id` 用于 run 块挂载（R4.3）与合成评论的 `parent_id`。
- `coalesced_comment_ids` 是 UUID[]（multica 用 JSONB）：sqlc 对 `[]pgtype.UUID` 支持完整，`array_append` 原子更新，无需 JSONB 函数。
- `issue_comment` 对 `task` 有 FK（`ON DELETE SET NULL`）：task 归档不删行（12-02-archive-bulk），只有硬删才会触发；与 `task.issue_id` 无 FK 的现状不冲突（issue 删除级联删评论，task 行仅 detach）。
- `session_ref` JSONB（PRD 已定）：key = agent_id，value = 会话文件**名**（不含目录，daemon 自己拼 `~/.nontica/pi-sessions/`，避免服务端知道 daemon 的 HOME）。
- `issue_comment.agent_id` **不加 FK**：沿用 `task.agent_id` 的既有规则（spec database-guidelines：历史行在 agent 删除后存活），与 `source_task_id` / `trigger_task_id` 的 `ON DELETE SET NULL` 一致。
- `task.trigger_comment_id → issue_comment ON DELETE SET NULL`：`DeleteIssue` 级联删评论时，已 detach 的 task 的 `trigger_comment_id` 变 NULL（预期：issue 没了，「谁触发」也没意义）；`coalesced_comment_ids` 是无 FK 的 UUID[]，保留原值（UI 按 `parent_task_id` 链追溯时不依赖它）。
- `issue.description` 列保留，语义 = 首评的只读投影（PRD R5.4）：`CreateIssue` 同时写 description 列与首评；`UpdateIssue` 改 description 时同步改首评（有则 UPDATE body，无则 INSERT `dispatch=none`）。`create_issue` 工具 / CLI / 桌面端继续写 description，不在三处各写一份评论。
- 不新建 `issue_agent_session` 表；不迁移旧 task 的会话（旧 run 的 `<task-id>.jsonl` 继续可读，不进 `session_ref`）。

**down migration**：drop 三列 + drop table；不可逆数据（评论）在 down 时丢失，`deploy.sh` 回滚前备份已含 DB dump（见 deployment-guidelines）。

## 2. 评论创建与三路分派（`POST …/issues/{id}/comments`）

### 2.1 请求 / 响应

```go
type createCommentRequest struct {
    Body          string `json:"body"`                     // 必填，TrimSpace 后非空
    AgentID       string `json:"agent_id,omitempty"`       // 可选；缺省 → issue.default_agent_id → project 默认 → Nino
    Model         string `json:"model,omitempty"`
    ThinkingLevel string `json:"thinking_level,omitempty"`
    Notify        *bool  `json:"notify,omitempty"`         // false = 只留评论（等价 /note 前缀）
    ParentID      string `json:"parent_id,omitempty"`      // 可选，回复某条评论
}
// 201 → commentResponse{..., dispatch: "queued"|"coalesced"|"steered"|"none", trigger_task_id}
```

- body 以 `/note ` 开头（大小写不敏感，首个 token）→ 等价 `notify=false`，服务端剥掉前缀后存正文。
- `notify=false` 或解析不到 agent → `dispatch=none`，201。
- agent 评论（`author_type=agent`）永不进入分派（R2.3）——该路径只由服务端合成，不接受人类 API 传 `author_type`。

### 2.2 事务（`internal/handler/comment.go` `CreateComment`）

```
BEGIN
  issue   := GetIssueForUpdate(workspace_id, issue_id)   -- FOR UPDATE，带 workspace 守卫（spec §Workspace scoping：跨 workspace 的 UUID 存在也 404）
                                                         -- 串行化同 issue 的分派决策（替代 multica 的 lock_task_owner_rows）
  comment := InsertIssueComment(...)                  -- dispatch 先写 'none'
  if !notify: COMMIT; notify ui:comment; return
  agent   := resolveCommentAgent(issue, req.AgentID)  -- 见下
  active  := ListActiveRunsByIssueAgent(issue.ID, agent.ID) -- running 优先，再 queued；排除 source='auto'；按 created_at
  switch:
    有 running   → CreateSupplement(task_id=running.ID, message=comment.body, status pending)
                   comment.dispatch='steered', trigger_task_id=running.ID
                   NotifyTaskSupplement(task, runtime)  [commit 后]
    有 queued    → AppendCoalescedComment(task_id, comment.id, addition)   -- CAS：WHERE id=$1 AND status='queued'，:one RETURNING *
                   若 ErrNoRows（恰在此刻被 daemon 认领）→ 退到「新建」分支
                   comment.dispatch='coalesced', trigger_task_id=task.ID
    有 dispatched（无 running / queued）→ 退到「新建」分支（见下「dispatched 的处理」）
    新建         → CreateTask(prompt=comment.body, trigger_comment_id=comment.id, source='api'|'cli', agent_id=agent.ID, issue_id)
                   comment.dispatch='queued', trigger_task_id=task.ID
                   advanceIssueOnStart 不在此处做（留给 claim 路径，与现状一致）
COMMIT
notify: ui:comment（评论行，含 dispatch）、ui:task（新建或合并的 run）、daemon:task_available（新建时）、daemon:task_supplement_available（steer 时）
```

**agent 解析** `resolveCommentAgent`：`req.AgentID` 非空 → 解析该 agent（须在 workspace 内）；否则 `issue.default_agent_id`（现有 `CreateIssueRun` 在 `internal/handler/issue.go:592-596` 就是先手填 issue default 再调 `resolveAgentForTaskCtx`）；再否则 `resolveAgentForTaskCtx`（`internal/handler/task.go:193`，project 默认 → Nino）。注意 `resolveAgentForTaskCtx` 内部走 `h.DB` 连接池而非 tx——只读，可接受；是 §0 原则 3「一切推导在事务内」的唯一例外，不持有任何跨事务的写状态。解析不到 → `dispatch=none`。

**coalesce 的 CAS（12-03 复审补）**：评论事务锁的是 **issue 行**，`ClaimNextTask` 的 `FOR UPDATE SKIP LOCKED` 锁的是 **task 行**，两者无交集。读 `queued` 与 `UPDATE task` 之间 daemon 可能已 claim 并 commit——`UPDATE` 若无守卫会成功改掉一个已被 daemon 以旧 prompt 快照启动的 task，评论丢失。所以 `AppendCoalescedComment` 必须是 `:one` + `WHERE id = @task_id AND status = 'queued'`；返回 `pgx.ErrNoRows` 即表示已被认领，走新建分支。反方向（daemon 在 `UPDATE` 之后 claim）是正确的：claim 读到合并后的 prompt。单向守卫足够，因为同一 issue 的评论事务已被 issue 行锁串行。

**dispatched 的处理 —— 关键取舍（12-03 复审重写）**：`dispatched` 表示 daemon 已 claim（`StartTaskForClaim` 已把 status 置 dispatched）但 pi 尚未启动。daemon 侧时序（`internal/daemon/daemon.go`）：`:734 StartTask`（status→running）→ `:772 sessionPathFor` → `:776 backend.Execute`（fork pi，`tryLockPiSessionFile`）→ `:804 supplementLoop` 启动后**才开始轮询** supplement。因此：

- dispatched 窗口内 daemon **不轮询** supplement，写入的 supplement 只是 pending；若放宽 `ClaimPendingSupplements` 守卫到 dispatched，首轮 poll 若 pi 尚未发 `agent_start`，`session.SupplementReady()`（`internal/agent/pi_supplement.go:126-130` `ready() = active && !stopped`，`active` 仅在 agent_start 置位）为 false → `pollSupplements`（`daemon.go:1059-1062`）立即 ack `rejected`，评论被静默丢弃。
- daemon 的 `task.Prompt` 是 claim 响应里的快照，改 `task.prompt` 不会到达 agent。

两条路都不通，所以 **dispatched 期间评论 → 新建一个 `queued` run**。`ClaimNextTask` 的 (issue, agent) 串行守卫（§2.3）保证它排在前一个 run 终态之后才被认领；`dispatch='queued'`，`trigger_task_id` 指向新 run。时间线诚实显示「排了下一条」。代价：dispatched 窗口（通常 < 1s，上限 `dispatchedStaleSecs = 300`）内连发会多一个 run——可接受。`task_supplement.sql` **不动**（`ClaimPendingSupplements` 的 `status='running'` 守卫保持）。

**auto-run 不吸收用户评论（12-03 复审补，PRD R2.1.1）**：auto-run 入队的 run 是 `source='auto'`、prompt = 首评、brief = `taskBriefUnattended`（告诉 agent 无人可问）。用户在它排队期间发言若被 coalesce 进去，就是人工介入被并进无人值守 run，语义错误。`ListActiveRunsByIssueAgent` 加 `AND source <> 'auto'`，用户评论对 auto run 一律走「新建」（NOT EXISTS 守卫保证串行）。反向（auto-run 调度器对已有用户 run 的 issue）由现有 `UpdateIssueStatusIfCurrent(open→in_progress)` 去重 + NOT EXISTS 守卫兜住。

- **三路分派的最终定义 = 「queued 才合并 prompt（CAS），running 走 supplement，dispatched / auto（任何状态）一律新建」**（12-03 实现时统一：上文「auto-run 不吸收用户评论」的理由——人工介入不该并进一个被告知无人可问的 run——对 running 的 auto run 同样成立，故 auto 在 `dispatchComment` 里对 queued / dispatched / running 全部跳过；`TestCommentDuringQueuedAutoRunStartsNewRun` / `TestCommentDuringRunningAutoRunStartsNewRun`）。PRD R2.1 已同步回写；AC1「连发两条相同 agent 的评论只产生一个 queued run」仍成立（第二条被合并进第一条的 prompt，此时第一条仍 queued）。
- `prompt` 合并格式：`<原 prompt>\n\n---\n[追加评论 <created_at>]\n<body>`；daemon 的 brief 已经把 `task.prompt` 放进 `## Task` 段，无需改 brief。
- `/note` 前缀检查在服务端，CLI 不做客户端剥离（CLI 只传 notify=false）。

### 2.3 (issue, agent) 串行（R2.4）

`ClaimNextTask` 候选子查询新增：

```sql
AND NOT EXISTS (
    SELECT 1 FROM task sibling
    WHERE sibling.issue_id = t.issue_id
      AND sibling.agent_id = t.agent_id
      AND sibling.status IN ('dispatched','running')
)
```

- `t.issue_id IS NULL`（普通 task / conversation 轮次）时 `sibling.issue_id = NULL` 恒 false，自然不受影响。
- 多个 queued 同 (issue, agent) **会存在**（§2.2：dispatched 期间评论、auto run 排队期间评论、重试子任务），此条件把它们排成串行——不是防御，是主机制。
- 不同 agent 同 issue 并行不受限。
- **`in_review` 起跑**：现有 `advanceIssueOnStart` 只 CAS `open → in_progress`。R5.2 引入 `in_review → open` 自动回退后，用户在 `in_review` 上发评论（新 run）claim 时 CAS 失败，issue 停在 `in_review` 直到 run 结束回 `in_review`——无害但时间线上少一条 `status_change`。改 `advanceIssueOnStart` 的 CAS 为 `WHERE status IN ('open','in_review')`，让「有人在 in_review 上发言」也表示「重新开工」（产品决策，12-03 定：改）。

### 2.4 `EnqueueAutoRun`（R5.1）

- 候选查询 `ListOpenAutoRunIssues` 不变；入队改为：取该 issue 最早一条 member 评论（首评 = description）作 prompt；没有评论（description 为空的旧 issue）回退 `title`。
- 仍走 `enqueueIssueRun(AdvanceIssue=true)`（它就是新建分支的事务版），但 `trigger_comment_id` = 首评 id、`source='auto'`、brief 用 `taskBriefUnattended`。
- 调度器**不**写新评论（它是替 issue 的首评派活，不是发言）。但 `UpdateIssueStatusIfCurrent(open→in_progress)` 成功（rows > 0）时要插一条 `status_change` 评论（§3.3）。

## 3. 终态 → 时间线（R4 / R5.2）

### 3.1 `CompleteTask`（`internal/handler/daemon.go`）

```
现有: h.DB.CompleteTask → advanceIssueAndNotify → touchConversation → notifyTaskUpserted
改:   事务 (新 service 方法 Service.CompleteIssueRun):
        CompleteTask (CAS)
        若 task.IssueID.Valid 且 task.ConversationID == "":
            body := 首选 req.Output；空则 task.result.output
            InsertIssueComment(author_type='agent', type='run_result', body, agent_id=task.agent_id,
                               source_task_id=task.id, parent_id=task.trigger_comment_id)
            若 req.SessionFile != "" → SetIssueSessionRef(issue_id, agent_id, filename)
            advanceIssueOnTerminal（现有规则：无活跃 run 且 completed → in_review）
        若 task.ConversationID != "": touchConversation（现有）
      COMMIT
      notify ui:comment + ui:issue + ui:task
```

- `TaskCompleteRequest` 新增 `SessionFile string json:"session_file,omitempty"`（daemon 报**实际使用**的文件名；降级新建会话时与认领时的 `IssueSessionPath` 不同，服务端据此刷新 JSONB）。
- `Output` 为空（agent 没给最终文本）时 body 用占位 `（run <id> 完成，无文本输出）`，保证「每个完成的 run 至少一条 agent 评论」不变量（multica task.go:5077 注释同义）。
- `CompleteTask` 的幂等重放（已终态 → 200 返回当前行）保持；合成评论只在 CAS 成功（transitioned）时插入，重放不重复。
- CAS 守卫（12-03 复审校正）：`CompleteTask` 是 `WHERE status='running'`（`pkg/db/queries/task.sql:126-128`），`FailTask` 是 `status IN ('dispatched','running')`（`:138-139`）；两者都**不**比较 `dispatched_at`（只有 `StartTaskForClaim` 比较）。与 `FailTaskWithRetry` 并发时靠 status 单向 CAS + task 行锁串行化，只有一方 transitioned。
- **评论 insert 的唯一底层函数放 service 层** `internal/service/comment.go`：`insertRunComment(q *db.Queries, ctx, params)`、`insertStatusChange(q, ctx, issueID, from, to)`，接受 tx 绑定的 `q`（也接受 pool）。handler 层只保留薄封装 `appendRunCommentForTaskDB(ctx, task)`（用 `s.DB`，供 `advanceIssueAndNotify`）。避免 §3.1 / §3.2 / sweeper 三处各写一份 insert；implement.md 第 2 步「`appendStatusChangeComment` 放 handler 层」作废——handler 层 helper 无法在 service tx 内调用。

### 3.2 `FailTask` / 取消 / sweeper（R4.2 / R5.2）

- `FailTaskWithRetry`（service，已是事务：`internal/service/task.go:172-215` Begin → `FailTask` CAS → `ErrNoRows` 则 GetTask 返回 `transitioned=false` → 可选 `CreateRetryTask` → `advanceIssueOnTerminal` → Commit）内在 `advanceIssueOnTerminal` 之前、仅 `transitioned` 时调 `insertRunComment(q, …)`：`type='run_error'`、`author_type='system'`，body = `错误: <error>\n原因: <failure_reason>`，挂 `source_task_id` + `parent_id=trigger_comment_id`。有重试子任务时评论末尾加 `（将重试 #<attempt>）`。
- `advanceIssueOnTerminal` 规则扩展：无活跃 run 时 `latest == 'completed'` → in_review；`latest IN ('failed','cancelled')` 且 issue 当前 `in_progress` → 回退 `open`（R5.2）。`in_review` / `done` 不回退（人类所有）。

**所有到达终态的路径与评论追加位置（12-03 复审补全）**。评论 insert 不散落在各 handler，而是统一挂在 `advanceIssueAndNotify`（`internal/handler/issue.go:615-623`）——它是下面 5 条路径里 4 条的公共汇点；第 5 条（`FailTaskWithRetry`）本身就在事务里，用同一底层 `insertRunComment`：

| 路径 | SQL | 调用方 | 评论追加方式 |
|---|---|---|---|
| 完成 | `CompleteTask` | `Service.CompleteIssueRun`（§3.1，事务） | 事务内 `insertRunComment`（`run_result`） |
| 失败（daemon 报） | `FailTask` | `FailTaskWithRetry`（事务） | 事务内 `insertRunComment`（`run_error`） |
| 取消 ack | `MarkTaskCancelled` | `AckTaskCancelled`（`internal/handler/daemon.go:662-713`，**函数名是 `AckTaskCancelled`**）→ `advanceIssueAndNotify:707` | `advanceIssueAndNotify` 内 best-effort insert（`run_cancelled`） |
| 用户取消 queued | `CancelQueuedTask`（`pkg/db/queries/task.sql:151-155`） | `CancelTask`（`internal/handler/task.go:410-420`）→ `advanceIssueAndNotify:416` | 同上（`run_cancelled`，无 output） |
| sweeper offline / stale | `FailTasksForOfflineRuntimes` / `ReclaimStaleActiveTasks`（`:many` 单语句） | `cmd/server/runtime_sweeper.go:83,107` → `AdvanceIssuesForTasks`（`internal/handler/notifier.go:205`）→ 循环内 `advanceIssueAndNotify` | 同上（`run_error`，body 用 `error` + `failure_reason` 列） |
| daemon 重启孤儿 | `FailActiveTasksForRuntime` | `RecoverOrphans`（`internal/handler/daemon.go:192-220`）→ **直接** `advanceIssueAndNotify:219` | 同上——这就是为什么挂在 `advanceIssueAndNotify` 而不是 `AdvanceIssuesForTasks` 循环 |

- `advanceIssueAndNotify` 内的 insert 是**事务外 best-effort**（这些路径本身是单语句 SQL，没有 tx 可挂），幂等靠部分唯一索引 `issue_comment_one_result_per_task (source_task_id) WHERE type IN ('run_result','run_error','run_cancelled')`：重放 / 并发时 `ErrUniqueViolation` 吞掉。评论类型由 `task.Status` 决定：`completed` → `run_result`（正常不会走到这里，兜底）；`failed` → `run_error`；`cancelled` → `run_cancelled`。
- **取消评论的 body**：`（run 已取消）`；`TaskCancelAckRequest`（`internal/protocol/messages.go:439-443`）已有 `Output string`，但现有 `AckTaskCancelled` 解码后**完全忽略 req**（`:668-673`），`MarkTaskCancelled` 只写 `status/completed_at`。要让取消评论带上部分输出，需把 `MarkTaskCancelled` 改为同时 `result = COALESCE(@result, result)` 并在 ack 路径传 `req.Output`。**决策（12-03）：做**——被取消的 run 已产出的文本对用户有价值，且改动很小。`Output` 非空时 body = `（run 已取消）\n\n<已产出：>\n<output>`。
- **`TaskCancelAckRequest` 增 `SessionFile string omitempty`**（同 `TaskCompleteRequest` / `TaskFailRequest`）：降级新建会话的 run 若被取消，JSONB 也要刷新，否则下次 run 再降级一次。`AckTaskCancelled` 在 `MarkTaskCancelled` transitioned 时 `SetIssueSessionRef`。
- **重试子任务各发一条**（12-03 复审修正）：`CreateRetryTask`（`pkg/db/queries/task.sql:174-190`）复制 `issue_id` / `conversation_id`，**补 `trigger_comment_id` 与 `coalesced_comment_ids`**。重试子任务结束有自己的 `source_task_id`，唯一索引按它去重，所以父 failed 一条 + 子 completed 一条 = 两条，`parent_id` 都指向同一触发评论——与 multica 一致，时间线上「失败 → 重试 → 完成」清晰可见。原「不另发评论」与唯一索引矛盾，作废。

### 3.3 状态变更评论（`status_change`）

- `UpdateIssue` 的人工转移（`humanIssueTransitions` 白名单）与自动转移（on start / on terminal）都插一条 `type='status_change'`、`author_type='system'`、body=`open → in_progress` 的评论。时间线上作为分隔线渲染。底层统一用 `insertStatusChange(q, issueID, from, to)`（§3.1 末尾）。
- 自动转移的三个入口，**`UpdateIssueStatusIfCurrent` 返回 rows > 0 即插评论**：
  1. claim 事务内 `advanceIssueOnStart`（`internal/service/task.go:130`，`q` 已传入）——`open | in_review → in_progress`（§2.3）。
  2. `advanceIssueOnTerminal`（`FailTaskWithRetry` / `CompleteIssueRun` 事务内）——`completed → in_review`、`failed|cancelled → open` 回退。
  3. **auto-run 入队** `enqueueIssueRun(AdvanceIssue=true)`（`internal/handler/issue.go:504-513`）——`open → in_progress`。原 design 漏了这条。
- 人工转移（`UpdateIssue`）：`UpdateIssueStatusIfCurrent` rows > 0 时插；用 pool（`insertStatusChange` 接受 pool 或 tx），不需要与 PATCH 其他字段原子。

## 4. 会话归属（R2.5）

### 4.1 认领

```sql
-- ClaimNextTask RETURNING 增加（sqlc 需要 JOIN issue 取 jsonb）：
SELECT t.*, i.session_ref ->> $agent_id_text ...
```

sqlc 的 `->>` 参数化麻烦，改为两步：`ClaimNextTask` 不变；`claimForRuntime` 事务内对每个 `claimed[i].IssueID.Valid` 调 `GetIssueSessionRef(issue_id)`（一次 SELECT session_ref），在 Go 层 `sessionRef[agentID]` 取值填入 `ClaimedTask.IssueSessionPath`。每次 claim 多一条主键查询，代价可忽略。

### 4.2 daemon

- `sessionPathFor(home, task)`：`task.IssueSessionPath != ""` → `filepath.Join(home, ".nontica", "pi-sessions", task.IssueSessionPath)`；否则按现有逻辑（conversation / `<task-id>.jsonl`）。
- **降级（12-03 复审重写触发条件）**：`Execute` 返回错误**且本次尝试了续接**（`task.IssueSessionPath != ""`，即 `sessionPath` 来自 `session_ref`）→ 不立即 fail：改用 `issue-<issue>-<agent>-<task-id>.jsonl` 重试一次 `Execute`，taskLog Warn。
  - **不**按错误字符串判断。原因：`ensurePiSessionFile`（`internal/agent/pi.go:204-213`）只做 `MkdirAll + OpenFile(O_WRONLY|O_CREATE)`，**不读文件、不检测损坏**，它失败只有权限 / 磁盘 / 路径原因；「文件损坏（非法 JSONL 行）」是 **pi 进程内**报的错，走 `Execute` 的通用错误路径（非零退出 / stderr），文案不固定、不含 `pi session file:` 前缀，字符串匹配永远打不到。
  - `pi session file %q is already in use by another execution`（`pi.go:261`，flock 冲突）是**串行被破坏**的信号（例如 daemon A 还在跑、run 被 sweeper 判 stale 后重试到 daemon B）——降级到新文件是正确兜底，仅把这条文案作为 Warn 日志的分类标签，不作为触发条件。
  - 条件收紧为「尝试了续接」而非「任何 Execute 错误」：首次会话（`IssueSessionPath` 为空）的 `Execute` 失败是真实错误，不该被重跑掩盖。
- 终端报告带 `session_file: filepath.Base(actualPath)`（complete / fail / **cancel ack** 三条路径）；服务端 `CompleteIssueRun` / `FailTaskWithRetry` / `AckTaskCancelled` 都在 transitioned 时写回 `session_ref`（失败 / 取消的 run 也可能有可续的会话）。
- 首次会话文件名由 daemon 决定（`issue-<issue>-<agent>.jsonl`），服务端只存不算——JSONB 的 value 是 daemon 上报的事实，不是服务端的计划。

### 4.3 conversation 轮次不受影响

`sessionPathFor` 的 conversation 分支保持；`IssueSessionPath` 对 conversation 轮次为空。

## 5. brief 统一（R3.3）

- `taskBrief`：
  - `task.ConversationID != ""` → 现有 conversation brief（不动）。
  - `task.IssueID != ""`（新增字段 `ClaimedTask.IssueID`，omitempty）→ `conversationBriefPrefix + (issueTools ? Tools : NoTools)` + 若 `Source=="auto"` 追加 `taskBriefUnattended`。`projectless` 变体不适用于 issue（issue 必有 project）。
  - 其余（`POST /tasks` 直建、无 issue 的重试子任务）→ `taskBriefHeader`（保留；PRD R3.3 已同步回写为「仅裸 task」）。
- `issueToolsEnabled = (ConversationID != "" || IssueID != "") && HumanToken != ""`（`internal/daemon/daemon.go:662-663`）。issue run 的 `create_issue` 工具照常注册（它有 project）。

**issue 工具扩展的同步改造（12-03 复审补，`internal/daemon/issue_tool_extension.go`）**——`/issues/{id}/runs` 变 404 tombstone 后，不改扩展代码 = 所有 conversation 轮次和 issue run 里的 `run_issue` 全部 404：

- `run_issue`（`:142-158`）：JS 内的 `callServer('.../issues/' + issueId + '/runs', {prompt})` **改为** `callServer('.../issues/' + issueId + '/comments', {body: prompt, agent_id: cfg.AgentID})`；返回文案用响应的 `dispatch` / `trigger_task_id`：`dispatch === 'none' ? 'Comment left on issue ' : 'Run ' + dispatch + ' on issue '` + issueId。`agent_id` 传 **当前 run 的 agent**（`IssueToolConfig.AgentID`）：agent 自己在派活，执行者就是它自己，否则会落到 issue / project 默认 agent（可能是别人）。自指拒绝（`input.issue_id === cfg.IssueID` → `isError`）保留。
- `create_issue`（`:133`）：description 的来源 trailer 分流——conversation 里保持 `来源：对话 <conversationId>`；issue run 里 `conversationId` 为空，trailer 变成 `来源：对话 `（尾部空，`issue_tool_extension_test.go:82` 断言了这个字面量）。改为：`IssueToolConfig` 增 `TaskID`，issue run 里 trailer = `来源：run <taskId>`；`:151` `run_issue` 剥 trailer 的 `split('\n\n来源：对话 ')` 相应改为同时识别两种前缀（或改为 `indexOf('\n\n来源：')`）。按 PRD R5.4，description 列与首评由服务端 `CreateIssue` 同步，工具侧只管传 description。
- 测试：`issue_tool_extension_test.go:63,82,143,161` 的断言随上述改动更新（新增 `run_issue` 调 `/comments` 的用例、`create_issue` 在 issue run 里的 trailer 用例）。

## 6. HTTP 面

| 方法 | 路径 | 变化 |
|---|---|---|
| POST | `…/issues/{id}/comments` | 新增（§2） |
| GET | `…/issues/{id}/comments` | 新增，`?after=<created_at>&limit=` 升序；默认全量（一 issue 评论量级 < 1k） |
| POST | `…/issues/{id}/runs` | **404 tombstone**：先**删掉** `r.Post("/issues/{id}/runs", h.CreateIssueRun)`（`cmd/server/main.go:190`），再 `r.HandleFunc` 同 11-29 顶层路由做法（body 提示 `use POST …/comments`）。chi 对同一路径重复注册会 panic，不能只改 handler 保留 `r.Post` 行 |
| GET | `…/issues/{id}` | `runs[]` 每项增 `trigger_comment_id`、`coalesced_comment_ids`；响应增 `comments[]`（与 `/comments` 同形）——详情页一次拉取 |
| POST | `…/tasks` | 保留（排障 / 脚本），桌面端不再调用 |
| WS | `ui:comment` | 新帧：`{workspace_id, issue_id, comment}`；`ui:task` 不变；`ui:snapshot` **不含** comments（同 conversations 原则：按需拉取） |

**`ui:comment` 与 `getIssue` 响应的竞态（12-03 复审补）**：`ui:comment` 只追加到内存 Map；若客户端正在 `getIssue` 网络往返中，响应到达后整段 replace Map 会丢掉这期间收到的帧。前端 `useIssueComments` 加载后对响应 **merge 而非 replace**（按 `id` 去重、按 `created_at` 排序），或 Map 未初始化时把帧存入 pending 队列、加载后合并。`GetIssue` 的 `runs[]` 与 `comments[]` 是两次查询无事务包裹——详情响应是尽力一致的快照，前端 merge 即可。

CORS / OPTIONS：新路由挂在同一 `r.Route("/api/workspaces/{workspace_id}")` 组，组级 `Options("/*")` 自动覆盖。

## 7. 桌面端

- `IssueDetail.tsx` 重写为两栏：左「时间线」（`CommentTimeline`：按 `created_at` 升序渲染 member / agent / system / status_change；每条 member 评论下方挂 `trigger_task_id` 对应的 `RunBlock`——状态徽标、耗时、展开看 `messages`（复用现有 transcript 组件）；`dispatch=steered` 的评论显示「已注入运行中 run」回执），右「Runs」侧栏（现有 run 列表 + 取消按钮，排障视角）。
- composer 调 `createComment`；`notify` 开关（默认开）；agent 选择沿用 `nextAgentId` 逻辑。
- `realtime.ts`：`comments: Map<issueId, Comment[]>` 不进 snapshot；`ui:comment` 按 issue 追加 + bump `comments`；切 issue 时 `getIssue` 拉全量。
- 「新建 issue」对话框不变（description 落首评，不触发）。
- conversation：`ConversationsPage` 的「新建对话」在 `selectedProject != null` 时隐藏并提示「project 内请使用 issue」；工作区层（无 project）保留。`AppView` 不变。
- 文案：`issue-status.ts` 不动；侧栏标题「Runs」；composer 占位「发言，agent 会接着推进」。

## 8. CLI

- `issue comment add <issue> <body> [--agent] [--model] [--thinking] [--no-notify] [--parent]` → POST comments，打印 `dispatched: queued|coalesced|steered|none (run <id>)`。
- `issue comment list <issue> [--tail N]` → 时间线。
- `issue run` 保留为 `comment add` 的别名（`Hidden: true`，帮助文案「deprecated: use issue comment add」），下个版本删。
- `issue show` 在 runs 之前打印时间线（`comments (N):` 段）。
- 文案 task → run：`task` 命令组 Short 改为「Runs（一次执行；高级 / 排障」；`issue` Short 改「Issues（话题：评论驱动 agent 推进）」。

## 9. 风险与回滚

| 风险 | 缓解 |
|---|---|
| dispatched 期间的评论 | 不合并不 steer，新建 queued run；`ClaimNextTask` 串行守卫保证顺序（§2.2） |
| 合并 prompt 时 daemon 恰好 claim | `AppendCoalescedComment` 带 `status='queued'` CAS，`ErrNoRows` 回退新建（§2.2） |
| 用户评论被并进 auto-run | `ListActiveRunsByIssueAgent` 排除 `source='auto'`（§2.2） |
| `session_ref` 指向损坏文件 | daemon 续接失败即换文件重跑一次（不依赖错误文案，§4.2），服务端按上报刷新 |
| `CompleteIssueRun` 事务化后与 `FailTaskWithRetry` 并发 | 两者都走 `status` CAS（不比较 `dispatched_at`），行锁串行，只有一方 transitioned，合成评论只在 transitioned 时插入（§3.1） |
| 非事务终态路径（取消 / sweeper / 孤儿）漏评论 | 评论追加统一挂 `advanceIssueAndNotify`（5 条路径公共汇点），唯一索引保证幂等（§3.2） |
| `/runs` tombstone 后 `run_issue` 工具 404 | 扩展 JS 同步改调 `/comments`，`create_issue` trailer 分流（§5） |
| 旧 daemon 忽略 `IssueSessionPath` | 协议 omitempty；旧 daemon 每次新会话，行为同现状 |
| 评论表膨胀 | 按 issue 查询走 `(issue_id, created_at)` 索引；不做分页 UI |
| 回滚 | migration 015 down（丢评论）；handler 路由 tombstone 可单独 revert；daemon 字段可选 |

## 10. 测试策略

- Go：`internal/handler/comment_test.go`（三路分派各一例 + `/note` + 无 agent → none + 并发两条评论只一个 run + **dispatched 期间评论 → 新建 run** + **auto run 排队期间评论 → 新建 run 而非 coalesce** + **coalesce CAS 回退**（用 tx 模拟 claim 竞争））；`internal/service/task_test.go` 增「同 (issue, agent) 串行 claim」「不同 agent 并行」「失败回退 open」「完成合成评论 + session_ref 写回」「取消 ack 带 Output → `run_cancelled` 评论含部分输出」「`CancelQueuedTask` 路径也有 `run_cancelled`」「重试子任务各自一条终态评论」；`internal/daemon/daemon_test.go` 增 `sessionPathFor` 优先级、**续接失败 → 换文件重跑一次（不依赖错误文案）**、**首次会话失败不重跑**；`internal/daemon/issue_tool_extension_test.go` 更新 `run_issue` 调 `/comments`、`create_issue` 在 issue run 里的 trailer。
- desktop：`IssueDetail.test.tsx` 重写（时间线渲染 / steer 回执 / composer 调 comments）；`realtime.test.ts` 增 `ui:comment`。
- e2e（若有 daemon 集成测试）：发评论 → daemon 跑 → 时间线出现 agent 评论 → 第二次评论复用会话。
