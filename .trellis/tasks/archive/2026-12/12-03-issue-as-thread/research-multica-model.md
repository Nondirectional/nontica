# multica 领域模型与交互模式调研报告

> 调研对象：https://github.com/multica-ai/multica（commit 1845e9b，main，2026-12-03 克隆到 /tmp/multica-research）
> 性质：只读源码调研。所有结论均给出仓库内文件路径 + 行号/函数名/字段名证据；「推断」单独标注。

## 0. 仓库结构（monorepo）

| 目录 | 内容 |
|---|---|
| `server/` | Go 后端：`cmd/`（multica CLI、server、daemon、migrate 等二进制）、`internal/`（handler/service）、`migrations/`（500+ 个 SQL 迁移）、`pkg/db/`（sqlc 生成层 + queries） |
| `apps/web/` | Next.js Web 前端（`app/[workspaceSlug]/(dashboard)/...`） |
| `apps/desktop/`、`apps/mobile/`、`apps/collab/`、`apps/docs/` | 桌面端（Tauri/Electron）、移动端、协同、文档站 |
| `packages/views/` | 共享 UI 组件库（issue 全部视图组件在此） |
| `packages/core/` | 共享类型（`types/agent.ts` 的 `AgentTask` 等） |
| `packages/ee/`、`packages/plugin-sdk/`、`packages/ui/` | 企业版、插件 SDK、UI 基础件 |

README 定位：**"Shared task board where people and AI coding agents work as teammates. Source-available, self-hostable."**

## A. 领域模型

### A.1 核心实体（源码确认）

schema 权威来源：`server/migrations/001_init.up.sql`（后 500 余个迁移增量演化）。

```
workspace（工作区）
 ├─ member（人类成员）
 ├─ agent（AI agent：max_concurrent_tasks、runtime_mode local/cloud、runtime_id）
 │   └─ agent_runtime（daemon 运行时，status online/offline，mig 004）
 ├─ issue ★核心用户可见单元（话题/工单二合一）
 │   ├─ status/priority/assignee_type(member|agent)/assignee_id
 │   ├─ parent_issue_id（子问题树 + stage 分层）
 │   ├─ issue_dependency（--blocked-by 依赖图）
 │   ├─ comment ★交互单元（author_type member|agent；type comment|status_change|progress_update|system；
 │   │    parent_id 线程树；source_task_id → 产出本评论的 run）
 │   ├─ issue_label / 自定义 property / metadata / attachment / PR 关联
 │   └─ agent_task_queue ★执行记录（内部名 "task"，对外名 "run"）
 │        status: queued→dispatched→running→completed/failed/cancelled (+deferred/waiting_local_directory)
 │        issue_id、agent_id、runtime_id、priority、context JSONB（daemon 执行载荷）
 │        session_id/work_dir（会话恢复指针）、trigger_comment_id（由哪条评论触发）
 │        coalesced_comment_ids / delivered_comment_ids（排队期合并进来的后续评论）
 │        attempt/max_attempts/parent_task_id/failure_reason/last_heartbeat_at（租约与重试）
 │        chat_session_id（chat 任务专用，issue_id 为 NULL）
 ├─ chat_session（独立聊天，不走 issue）
 ├─ task_message（task_id FK；seq/type/tool/content/input/output — 一次 run 的逐条日志/转录，用户可见）
 ├─ inbox_item / activity_log / autopilot / squad / doc …
```

### A.2 「task」概念存在吗？——验证用户假设 1

**结论：内部有、对外改名并收进二级界面；主交互面上它不占一个独立概念位。用户假设 1 基本成立，但「完全不存在」不准确。**

- 表名就叫 `agent_task_queue`（001_init.up.sql），后端路由 `/api/tasks/{taskId}/...`，TS 类型 `AgentTask`（`packages/core/types/agent.ts:323`）。
- 但**面向用户的文案全部叫 "Run"**：
  - Web：`packages/views/locales/en/issues.json` → `runs_timeline.title = "Runs"`、`execution_log.section = "Execution log"`、`status_dispatched = "Starting"`、`status_running = "Working"`；
  - CLI：`multica issue runs <issue-id>`（"List execution history for an issue"，`server/cmd/multica/cmd_issue.go:471-472`）、`multica issue run-messages <run-id>`（:483-484）、`multica issue rerun-task <run-id>`（:509）、`multica issue cancel-task <run-id>`（:520）。
- 也就是说：**issue 是一等公民，run（= 内部 task）是 issue 下的执行史**，从 issue 详情页 / `issue runs` 命令可达，不与 issue 并列竞争用户心智。

### A.3 issue : task（run）关系 —— 1 : N（源码确认）

- 证据 1：`GET /api/issues/{id}/task-runs`（`server/cmd/server/router.go` ListTasksByIssue）— 一个 issue 列出多个 run。
- 证据 2：`multica issue usage <issue-id>` 文档明说 "summed across all of its task runs"（`CLI_AND_DAEMON.md:957-964`）。
- 证据 3：并发约束反过来证明 1:N —— 同时最多一个活跃 run，但历史上任意多条：`agent.sql` ClaimAgentTask 的 NOT EXISTS 子查询（`server/pkg/db/queries/agent.sql:877`）限定「同 issue 同 agent 无活跃 run 才能认领」；唯一索引 `idx_one_pending_task_per_issue`（migration 022，后细化为 per issue+agent+thread，migration 452）只约束 pending 状态。
- 触发方式决定新建 run 还是并入已有 run：见 B 节。`issue rerun`（`cmd_issue.go:500`）强制新 run；run 失败重试生成 `parent_task_id` 指回的兄弟 run（migration 055）。

### A.4 与 nontica 模型最本质的区别

**multica 没有独立的「用户发起一次执行」操作。** 用户永远只做「写 issue / 发评论」，是否产生新 run、是否并入运行中的 run、是否排队合并，由服务端 trigger 逻辑推导。nontica 的 `POST .../issues/{id}/runs {prompt}`（用户显式创建 run）在 multica 中不存在——最接近的是 `issue assign --to <agent>`（`CLI_AND_DAEMON.md:772-780`）和 @-mention，但它们语义上是「把工作指派给队友」，不是「创建任务对象」。

## B. 多轮交互（验证用户假设 2 —— 成立）

用户在 issue 下发一条评论后的完整管线（`server/internal/handler/comment.go`，~2580 行）：

1. `CreateComment`（comment.go:1662）：校验评论类型 ∈ `clientAuthorableCommentTypes = {comment, progress_update}`；`/note` 前缀 = 纯人读笔记，永不触发 agent。
2. `triggerTasksForComment`（comment.go:2037）→ `computeCommentAgentTriggers`：三类触发 —— ① @-mention 某 agent；② issue 当前 assignee 是 agent（assign-trigger）；③ 回复（reply）某条 agent 评论。
3. `steerCommentAgentTriggers`：若作者勾选了运行中的 turn，评论改为 **steer（注入运行中的 run 作为补充消息）**，通过 `POST /api/issues/{id}/tasks/{taskId}/supplements` 下发，仅当 `task.status == "running"`；UI 文案 "Add to current run"（issues.json:797）"{{name}} reads it after the current step and keeps working"（:798）。评论上保留 steer 回执（steer-receipts.tsx；"steer_waiting": "Waiting for {{name}} to read it"，issues.json:38）。
4. `resolveCommentTriggerEnqueue`（comment.go:~2215）三路分派，**评论永不静默丢失**（MUL-4195）：
   - `coalesced`：已有同线程头的 QUEUED 未启动 run → 并入（`coalesced_comment_ids` 记录，migration 150）；
   - `deferred`：有活跃 running run 且勾选「完成后接续」→ 完成后 reconcile；
   - `queued`：新建 run（`trigger_comment_id` 指回这条评论，migration 028）。

**会话/记忆保持（源码确认）**：
- migration 020 注释原文：session_id + work_dir 字段 *"enable resuming the same Claude Code session across multiple tasks for the same (agent, issue) pair via --resume <session_id>"* —— **同一 (agent, issue) 对的多次 run 复用同一个 provider 会话**，agent 记得前文。
- 会话恢复指针的生命周期管理：`session_rollout_missing`（mig 224，Codex rollout 文件丢失→降级新会话）、`retired_session_id`（mig 234，证明不可恢复的会话永不复用）、daemon 端 `TaskContextForEnv.PriorSessionResumed / NewCommentsSince`（`server/internal/daemon/execenv/execenv.go:152`——新 run 的 prompt 里带「自上次运行以来的新评论」）。
- 阻塞依赖：有未完成 blocker 时 assign/status 变更不启动 run，但「Direct @-mentions and comment replies still start runs」（CLI_AND_DAEMON.md:722）。

**→ 用户假设 2 成立**：multica 的核心交互单元就是 issue 这个「话题」，用户通过评论/回复持续对话，run 是话题下被推导出来的执行，支持排队合并、运行中 steer、失败重试。

## C. 状态机

### issue 状态（源码确认，`server/internal/issuestatus/issuestatus.go:28-34`）

7 个内建 key：`backlog, todo, in_progress, in_review, done, blocked, cancelled`；4 个 lifecycle 分类 `unstarted / started / done / closed`（docs/issue-status-lifecycle-rollout.md，MUL-7240）；每个 workspace 可自定义状态目录（`/api/issue-statuses` CRUD，MUL-6243，自定义终态投影到 done/cancelled）。

### 谁改状态

- **人**：`multica issue status <id> <status>`（cmd_issue.go:332；CLI_AND_DAEMON.md:782）、Web 拖板、`/api/issues/{id}` PUT。
- **agent（受限自动转移，源码确认）**：`server/internal/service/qoder_issue_lifecycle.go:30 syncQoderIssue`——任务认领时若 issue 处于 `todo/backlog` 且无 triage 标记 → 自动推进到 `in_progress`（记录 revision 乐观锁）；任务完成事务里 `CompleteTaskWithTransition`（task.go:4960）内调用 `syncQoderIssue(completing=true)` → 仅当本 run 认领时记录的 revision 仍匹配（即无人手动改过）才推进到 `in_review`。**done/cancelled 永不由 agent 自动设置**——留给人在 review 后手动完成。
- **失败回退（源码确认）**：`task.go:6740-6770` —— run 失败后若 issue 停在 `in_progress` 且无其他活跃 run → 服务端自动回退到 `todo`（MUL-7240：只有 in_progress 会被回收，in_review/blocked 属于人类/外部依赖所有，不回退）。
- 状态变更产出 `status_change` 类型评论 + activity（`ActorType: "agent"`, `Action: "status_changed"`，qoder_issue_lifecycle.go:70-74），进 issue 时间线。

run 状态机：`queued → dispatched → running → completed | failed | cancelled`，另有 `deferred`（fire_at 定时）、`waiting_local_directory`。UI 显示名映射：dispatched→"Starting"、running→"Working"（issues.json execution_log）。

## D. 用户交互面

### CLI（`server/cmd/multica/`，文档 `CLI_AND_DAEMON.md`）

- issue：`list / get / create / update / assign / status / reorder / children / link-pr / search / rerun / rerun-task / cancel-task / runs / run-messages / usage / wakeup`。
- comment 子命令（cmd_issue.go:367-429）：`list`（含 `--thread`/`--recent`/`--tail`/`--since`/`--before` 游标分页，专为 agent 上下文窗口设计）、`add`（`--parent` 回复、`--steer <run-id>` 注入运行中 run、`--idempotency-key`）、`update/delete/resolve/unresolve`。
- chat：`multica chat ...`（cmd_chat.go，独立于 issue 的直接聊天）。
- daemon/agent/config/auth/autopilot/squad/quick-actions/docs 等。

### Web UI（`apps/web/app/[workspaceSlug]/(dashboard)/`）

页面：`issues/`（看板+列表）、`issues/[id]/`（详情）、`issues/[id]/deliverables/[name]/`（run 产出的文件交付物）、`my-issues/`、`projects/`、`chat/`、`inbox/`、`agents/`、`runtimes/`、`docs/`、`autopilots/`、`skills/`。

issue 详情页（`packages/views/issues/surface/issue-surface.tsx`）自上而下：
- 描述 + 元数据 + 子问题/依赖/PR；
- **时间线（timeline）**：评论（人类+agent 混排、线程树、可 resolve）、status_change 系统评论、activity、**run 块**（`comment-runs.ts` `buildCommentRunView` 把 run 关联到触发它的评论下方，`CommentRun {task, commentId, anchorCommentId, hasReply}`）；
- 评论框（comment-composers）：@-mention agent、勾选 steer 目标 run、附件；
- 侧栏 `Runs` 对话框（`issue-runs-dialog.tsx`，标题即 "Runs"）：按天成本条形图（宽=时长）、每 run 触发来源标签（`run-trigger-label.tsx`：`trigger_comment` / `trigger_initial` / `trigger_retry_attempt` / `trigger_autopilot`）、重试按钮（`retry-run-button.tsx`）、取消按钮、View transcript（跳转 run 转录）。
- `quiet-run-fold.tsx`：完成且无产出的重复 run（如定时巡检）折叠成一行，避免刷屏（MUL-10549）。

## E. agent 回复的呈现

- **agent 的回复就是一条 comment**（author_type=agent）。完成事务里的不变量（task.go:5077-5090 注释）：*"every completed issue task must have at least one agent comment on the issue, so the user always sees something when a run ends"*——若 agent 运行期间没发过评论，服务端用 `task.result.comment`（`comment-runs.ts:17 commentRunOutput`）合成一条回帖；评论触发型 run 的合成评论挂在触发评论的线程下。
- **失败/取消**：平台以 agent 身份发一条 `type=system` 的评论承载原始错误（`isRunFailureNotice`，comment-runs.ts:33-39，MUL-7692），时间线上 run 块渲染在该处，不重复显示两份。
- **逐条执行日志单独一层**：`task_message` 表 + `GET /api/tasks/{taskId}/messages`（用户路由）+ `multica issue run-messages` + UI "View transcript"（execution_log.transcript_tooltip）。即：**结论进时间线（评论），过程进执行日志（转录）**。用户不主动看转录也能在时间线读完整故事。
- 重试链：`parent_task_id` + UI 标签 "Retry #{{attempt}}"（issues.json execution_log.trigger_retry_attempt）；重试 run 在 Runs 面板可见，失败原因 `failure_reason`（agent_error.*/timeout/runtime_offline/runtime_recovery/manual）。

## F. 调度层（对应 nontica 的 task claim）

- **claim 单位 = task（run），不是 issue**。daemon（= nontica 的 provider）轮询 `POST /runtimes/{runtimeId}/tasks/claim` / 批量 `POST /claim`（router.go:1824-1869 区段，daemon.go:2210 ClaimTasksByRuntime）。
- 核心 SQL（`server/pkg/db/queries/agent.sql:877 ClaimAgentTask`）：单条 UPDATE ... WHERE id = (SELECT ... WHERE status='queued' AND agent/runtime 匹配 AND **NOT EXISTS 同 (issue, agent) 的活跃 run**（同 issue_id / 同 chat_session_id / 同 doc_id 互斥）ORDER BY priority DESC, created_at ASC LIMIT 1 **FOR UPDATE SKIP LOCKED**) RETURNING。
- **串行化单位 = (issue, agent)**（后细化为 (issue, agent, comment_thread)）：同一 issue+agent 同时只有一个 run 在跑，但不同 agent 可以同时在同一 issue 上跑（`issue runs --siblings` 命令就是给 agent 查「有没有别的 agent 在旁边干活」的，CLI_AND_DAEMON.md:950-955）。
- 批量 claim 服务端管线（`server/internal/service/task.go:4381 ClaimTasksForRuntimes`）：①提升到期 deferred 任务 → ②回收丢失响应的 stale dispatched → ③空结果缓存短路 → ④列候选 → ⑤标记空 → ⑥执行 claim。
- 入队幂等：enqueue 先写 agent 行再经 `lock_task_owner_rows`（migration 284）对 workspace/issue/runtime 行取 FOR KEY SHARE（AGENTS.md:90-92 锁序契约）。
- 租约与心跳：`last_heartbeat_at` + `prepare_lease_expires_at`；stale dispatched 由 ② 回收；失败自动重试 attempt/max_attempts（默认 1/2）。

## 对 nontica 的映射/启示

### 概念映射

| multica | nontica 现状 | 备注 |
|---|---|---|
| issue（话题+工单合一，唯一用户可见单元） | issue + conversation 两个并列概念 | multica 里「和 agent 聊一个需求」就是在这个 issue 的评论区里回帖，没有单独的 conversation 实体 |
| run（=内部 agent_task_queue，对外叫 Run） | task（用户可见、可显式 POST 创建） | multica 用户不能「创建 run」，只能触发它（assign/@mention/评论） |
| comment（member|agent 混排时间线） | conversation message | multica 的 comment 承担了 nontica conversation message 的全部职责 |
| task_message（run 转录） | pi 会话文件（daemon 侧） | multica 把转录落到服务端、用户可回看；nontica 靠共享 pi session 文件 |
| steer / supplement | （无） | 运行中注入消息的正式协议 |
| coalesced_comment_ids | （无对应） | 排队未启动的 run 吸收后续评论而非新建 run |

### 用户感觉「不合理」的根源

1. **nontica 把「执行」做成了用户可见、可显式创建的一等实体**（`POST issues/{id}/runs`），而 multica 的执行是被评论/指派**推导**出来的影子记录。用户心智里「我在话题下说一句话」vs「我创建了一个任务」是两套动作，nontica 要求用户区分，multica 不要求。
2. **conversation 与 issue 割裂**：同一需求的聊天记录在 conversation、需求本体在 issue、执行在 task——三处。multica 中三者统一在 issue 的评论时间线里，agent 回复（comment）与用户回复（comment）天然混排、可互相 reply、可 steer。
3. **nontica 的 run 共享 pi 会话文件但会话归属 conversation**，issue 下的 run 与 conversation 的 run 是两个世界；multica 的会话归属 (agent, issue) 对，同一话题的每一次执行天然接续记忆，且不可恢复时安全降级（retired_session_id）。

### 最小改动路径（方向，不实现）

1. **把 run 的创建入口从 API 面板里藏起来（收敛而非删除）**：保留 task 表与状态机（它就是 multica 的 agent_task_queue），但把 `POST issues/{id}/runs` 改造/包装为「在 issue 下发言」的语义——入参 prompt 变成一条 member comment，服务端由 comment trigger 逻辑决定新建 run / 并入排队 run / steer 进运行中 run（对应 multica 的 resolveCommentTriggerEnqueue 三路分派）。UI 上 issue 详情页出现评论时间线，run 块挂在触发评论下。
2. **conversation 并入 issue 或降级为 issue 的一种**：短路径是把 conversation 的消息流呈现为 issue 时间线（或反之，issue 详情页顶部即是聊天流）；更短路径是仅在 UI/心智层统一——conversation 的每条消息落为某 issue 的 comment，pi 会话指针从「conversation 持有」改为「(agent, issue) 持有」。chat_session（multica 的独立聊天）可以作为 issue 之外仍保留的逃生舱（multica 自己也保留 chat，但 chat 的 task issue_id=NULL，模型一致）。
3. **术语对齐**：对外把 task 改称 run（CLI/README/API 文案），`task.list` 变成 `issue runs <id>` 视角；task 状态机不变（multica 的 run 状态机与 nontica 几乎同构，含 queued→dispatched→running→terminal + SKIP LOCKED claim），这部分移植是对的，不用动。
4. **分期吸收 multica 的三个增量机制**（按性价比排序）：a) 失败自动回退 issue 状态（task.go:6740 模式，简单）；b) agent 完成时自动 in_review（revision 乐观锁模式，qoder_issue_lifecycle.go）；c) 排队 run 合并评论（coalesced_comment_ids，避免用户连发三条消息开三个 run——这是 multica 多轮体验顺畅的关键）。
5. **不建议照搬的**：自定义状态目录（/api/issue-statuses）、squad、autopilot、doc/deliverables —— 对 nontica 当前规模是过度设计；steer/supplement 可后置到第 4 步之后。

### 关键文件索引（供后续查阅）

- schema：`server/migrations/001_init.up.sql`；关键增量迁移 003/004/020/022/026/028/055/120/122/150/157/143/224/234/451/452
- 评论触发/合并/steer：`server/internal/handler/comment.go`（CreateComment:1662、triggerTasksForComment:2037、resolveCommentTriggerEnqueue:~2215）
- claim：`server/pkg/db/queries/agent.sql:877`（ClaimAgentTask）、`server/internal/service/task.go:4381`（ClaimTasksForRuntimes）、`server/internal/handler/daemon.go:2210`
- 状态自动转移：`server/internal/service/qoder_issue_lifecycle.go:30`（syncQoderIssue）、`server/internal/service/task.go:4960`（CompleteTaskWithTransition）、`task.go:6740`（失败回退）
- 会话恢复：`server/internal/daemon/execenv/execenv.go:152`（TaskContextForEnv）
- run↔评论关联 UI：`packages/views/issues/components/comment-runs.ts`、`issue-runs-dialog.tsx`、`retry-run-button.tsx`、`quiet-run-fold.tsx`
- 类型：`packages/core/types/agent.ts:323`（AgentTask）、`:299`（TaskAttribution）
- 文案：`packages/views/locales/en/issues.json`（runs_timeline/execution_log 节）
- CLI 命令定义：`server/cmd/multica/cmd_issue.go`
- 路由：`server/cmd/server/router.go`
