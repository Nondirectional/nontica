# Issue 作为话题：评论驱动的多轮推进模型

## Goal

把 task/issue/conversation 三层模型收敛为 multica 风格：issue 是唯一一等用户可见单元（话题），用户在 issue 下发言 = 发评论，服务端推导新建 run / 合并排队 run / steer 运行中 run；conversation 并入 issue；对外术语 task → run。先规划后实现。

## Background

### 现状（代码勘察，12-03）

- 三个并列的用户可见概念：`task`（一次 pi 执行，可 `POST /tasks` 显式创建）、`issue`（需求单，`POST …/issues/{id}/runs {prompt}` 让用户**显式创建执行**）、`conversation`（project 内多轮聊天，每条消息 = 一个 task 轮次，共用 pi 会话文件）。
- pi 会话指针归 **conversation**（`sessionPathFor` → `conversation-<id>.jsonl`，`internal/daemon/daemon.go:1439`），issue 下的 run 各自独立会话（`<task-id>.jsonl`），同一 issue 的多次执行不共享记忆。
- agent 在 conversation 轮次里拿到 issue/project 工具（`create_issue` / `run_issue` / `create_project` / `list_projects` / `update_project` / `delete_project`，需 daemon `human_token`）；issue 的 run 没有。
- agent 回复散落在 task 转录 / `task.result`，issue 详情页只有 run 列表，没有「对话」。
- 失败 run 让 issue 停在 in_progress 等人；排队中的 run 不会吸收后续发言（用户连发三条 = 三个 run）。

### multica 的模式（调研全文见 `research-multica-model.md`）

- issue = 话题 = 工单，唯一一等用户可见单元；`comment`（人 + agent 混排时间线，`author_type member|agent`，`source_task_id` 指回产出它的 run）；`run`（内部表 agent_task_queue，对外一律叫 Run）；`task_message` = run 转录。
- 用户**不能创建 run**，只能写 issue / 发评论；服务端 `resolveCommentTriggerEnqueue` 三路分派：已有排队 run → 合并（`coalesced_comment_ids`）；有运行中 run → steer（supplements）；否则新建 run（`trigger_comment_id`）。
- 会话记忆归 (agent, issue) 对，多次 run 复用同一 provider 会话；不可恢复时 `retired_session_id` 降级新会话。
- agent 回复 = 一条 comment；run 结束无评论则服务端用 `task.result` 合成一条；失败以 system 评论承载错误（multica 用 `type=system`；nontica 的 R1.1 改为 `type=run_error|run_cancelled` + `author_type=system`，避免 `system` 一词两义）。
- 状态：agent 只自动 todo→in_progress→in_review；失败自动回退 todo；done 永远留给人。

## Requirements

### R1 评论是 issue 下的唯一发言方式

- R1.1 新增 comment 实体：`issue_id`、`author_type member|agent|system`、`type comment|status_change|run_result|run_error|run_cancelled`、`body`、`source_task_id`（产出它的 run，可空）、`parent_id`（回复，可空）、`created_at`。（12-03 复审：type 枚举由 `system` 改为 `run_error` / `run_cancelled`——`system` 已是 `author_type` 值，同一词作两种含义会让 CHECK 与 UI 渲染分支混淆；`run_error` / `run_cancelled` 的 `author_type` 仍为 `system`。）
- R1.2 `POST …/issues/{id}/comments {body, agent_id?, model?, thinking_level?}` 是用户在 issue 下发言的入口；**不**直接创建 run，而是由 R2 的 trigger 逻辑推导。
- R1.3 `GET …/issues/{id}/comments` 返回时间线（升序）；`GET …/issues/{id}` 的 `runs` 保留并新增 `trigger_comment_id`。
- R1.4 `POST …/issues/{id}/runs`（显式创建 run）**下线**：路由返回 404 tombstone（同 11-29 的顶层路由做法），CLI `issue run` 改为 `issue comment add` 的别名（或提示迁移）。桌面端 composer 调 comments 接口。
- R1.5 创建 issue 时若带 `description`，写入一条 `author_type=member` 的首评（时间线起点），**不触发 run**（已定，12-03：建 issue = 开话题，派活 = 发评论，与 multica create / assign 分离一致；想立刻跑就在时间线发言，想闲时跑开 `auto_run`；不新增「立即运行」开关）。`auto_run` 调度器用首评作 prompt（见 R5）。

### R2 服务端推导 run（三路分派）

- R2.1 评论落库后在同一事务里决定：该 issue 下**同 agent**有 `queued` run → 把评论追加为该 run 的补充 prompt（`coalesced_comment_ids` / 合并进 prompt，CAS：只对仍为 `queued` 的行合并，若恰在此刻被 daemon 认领则改走新建 run）；有 `running` run → 创建 `task_supplement`（steer）；`dispatched`（已认领、pi 尚未启动）期间 daemon 还没有开始轮询 supplement，此时评论 → **新建一个 `queued` run**（`ClaimNextTask` 的串行守卫保证它排在前一个 run 终态之后），不合并不 steer（12-03 复审修正：原「视同 queued 合并」有竞态——daemon 认领时拿到的 prompt 是快照，之后改 `task.prompt` 不会到达 agent；原 design「视同 running 走 supplement」也不成立——daemon 在 pi 启动后才轮询，dispatched 期间写入的 supplement 会在首轮 poll 因 session 未 ready 被拒）。否则 → 新建 run，`trigger_comment_id` 指回这条评论。
- R2.1.1 auto-run 入队的 run（`source='auto'`，无人值守 brief）**不吸收**用户评论：用户在 auto run 排队 / 派发 / 运行期间发言，都走「新建 run」分支（multica 同：人工介入不该被并进一个被告知「无人可问」的 run；12-03 实现时把「排队期间」明确为「任何状态」）。
- R2.2 分派结果作为评论的 `dispatch` 字段回给调用方（`queued|coalesced|steered|none`），`none` 仅当评论不带 agent 且 issue 无默认 agent 可解析时，或 `notify=false`（返回 201 + dispatch=none，不报错）。
- R2.3 `/note` 前缀（或 `notify: false` 参数）只留评论不触发 agent；agent 评论（R4）永不触发新 run。
- R2.4 同一 issue 下**不同** agent 可并行（各走各的分派）；同一 (issue, agent) 串行：`ClaimNextTask` 新增 NOT EXISTS 同 issue 同 agent 活跃 run 的条件（multica `agent.sql:877` 模式）。
- R2.5 会话归属改为 (agent, issue)（已定，12-03）：`issue` 表新增 `session_ref JSONB`（map agent_id → pi 会话文件名），`claimForRuntime` 事务内按 issue 查出该 agent 的 path 填入 `ClaimedTask.IssueSessionPath`，`sessionPathFor` 优先用它；写竞争由 R2.4 的 (issue, agent) 串行消除（无需行锁）；`--session` 续接失败（任何原因：文件损坏、锁被占）时 daemon 用新文件重跑一次，终端报告带上实际 session 文件，服务端写回 JSONB（= multica `retired_session_id` 的「删 key 再写」等价）。

### R3 conversation 并入 issue

- R3.1 conversation 保留为**工作区层无 project 的逃生舱**（= multica 的 chat_session）：只能在没有 project 时创建，project 内不再提供「新建对话」，入口改为「新建 issue」。
- R3.2 现有 conversation 不迁移、不删除；列表/回放/归档照旧可用（只读式保留，仍可继续发消息）。
- R3.3 conversation 轮次与 issue run 使用同一套 brief（`conversationBrief*`）：issue run 也获得 issue/project 工具（仍需 daemon `human_token`）；`taskBriefHeader`（「报告结果」口吻）**仅保留给无 issue 的裸 task**（`POST /tasks` 直建 / 无 issue 的重试子任务），issue run 与 conversation 轮次不再使用；unattended 变体保留给 auto-run。（12-03 复审修正：原「退役」不可行，`POST /tasks` 保留（R6.1）则裸 task 必须有 brief。）
- R3.4 `task.list` / `--all` 语义不变（conversation 轮次仍默认隐藏）。

### R4 agent 回复落到时间线

- R4.1 run 完成（completed）时服务端用 `task.result` 的最终文本合成一条 `author_type=agent`、`source_task_id=<run>`、`parent_id=trigger_comment_id` 的评论；daemon 已在 `CompleteTask` 报告里带 result（现状），不改协议。
- R4.2 run 失败 / 取消：合成 `author_type=system` 评论承载错误摘要（失败 `type=run_error`，body = `error` + `failure_reason`；取消 `type=run_cancelled`，body = `（run 已取消）`，若 daemon 在取消 ack 里带回了部分输出则追加），同样挂 run。**每个 run 各一条**终态评论（含重试子任务：各自 `source_task_id` 不同，`parent_id` 都指向同一条触发评论）。
- R4.3 时间线 UI 中 run 块渲染在触发它的评论下方（multica `comment-runs.ts` 模式）。**桌面端 issue 详情页 = 评论时间线为主 + 侧栏「Runs」面板**（已定，12-03）：时间线承载人 / agent / system 评论与挂载的 run 块（状态、展开看转录）；侧栏 Runs 面板承载排障视角（全部 run、状态、耗时、失败原因、取消）；`IssueDetail.tsx` 重写。

### R5 auto-run 与状态机对齐

- R5.1 auto-run 调度器入队时不再拼 `title + description` 作 prompt，而是走 R2 的「新建 run」分支（实现上仍经 `enqueueIssueRun`——它是新建分支的事务版），prompt = 首评内容 + 「无人值守」brief；入队 run 的 `source='auto'`，`trigger_comment_id` = 首评 id，调度器不写新评论。
- R5.2 issue 状态：失败 run 结束且无活跃 run → 自动回退 `open`（现停在 in_progress）；completed → `in_review` 保持；`done` 只能人工。
- R5.3 `in_progress → open` 的人工转移在 R5.2 之后保留（有活跃 run 仍 409）。
- R5.4 issue 的 `description` 列保留，语义改为**首评的只读投影**：建 issue 带 description 时同时写首评（R1.5）；`PATCH …/issues/{id}` 改 description = 编辑首评 body（有首评则更新，无则插入 `dispatch=none`）；`GET …/issues/{id}` 的 `description` 字段继续返回，供列表 / 卡片等不拉时间线的地方使用。消除「description 列与首评两处真相」。

### R6 术语：对外 task → run

- R6.1 人类 API 路径保持 `/tasks/...`（兼容，不改路由），响应字段、CLI 帮助文案、桌面端文案中的「任务/task」改为「run / 运行」；daemon API（`/api/daemon/*`）与 `ClaimedTask` 字段名不动。
- R6.2 CLI：`issue run` → `issue comment add`（别名保留一个版本），新增 `issue comment list [--tail N]`；`task` 命令组保留（高级用户/排障），帮助文案注明「run = 一次执行」。

## Acceptance Criteria

- [ ] AC1 用户在 issue 下发评论后，时间线立刻出现该评论且 `dispatch` 字段正确反映 `queued / coalesced / steered`；连发两条相同 agent 的评论只产生一个 queued run。
- [ ] AC2 run 运行中再发评论 → 该评论成为 supplement（daemon `pollSupplements` 读到并 ack），不新建 run。
- [ ] AC3 同一 (issue, agent) 任何时刻最多一个活跃 run；不同 agent 可在同一 issue 上并行。
- [ ] AC4 run 完成后时间线出现一条 agent 评论（result 文本）；失败出现 system 评论含错误；两者都挂在触发评论线程下；重试子任务结束后各自有自己的终态评论。
- [ ] AC5 同一 (agent, issue) 的第二次 run 复用第一次的 pi 会话文件（`session_ref`），续接失败（文件损坏 / 锁被占）时 run 仍能完成并刷新指针。
- [ ] AC6 issue 失败且无活跃 run → 状态自动回到 `open`；桌面端/CLI 显示一致。
- [ ] AC7 `POST …/issues/{id}/runs` 返回 404 tombstone；桌面端 composer / CLI `issue comment add` 走 comments 接口；`issue show` 打印时间线。
- [ ] AC8 conversation 仍可列表/回放/发消息；project 内「新建对话」入口消失，改为新建 issue。
- [ ] AC9 质量门全绿：`go build ./... && go vet ./... && golangci-lint run ./...`、`DATABASE_URL=… go test -race -count=1 ./...`、`sqlc generate` 无 diff、desktop lint/typecheck/test 通过。

## Out of Scope

- 评论线程树 UI（`parent_id` 只用于挂 agent 回复到触发评论）；评论编辑/删除/resolve；@-mention 解析；附件。
- 自定义状态目录、squad、autopilot、deliverables（调研明确不建议照搬）。
- conversation 数据迁移到 issue（只做入口收敛）。
- run 转录落服务端（nontica 继续 daemon 侧 pi 会话文件 + `task_message`）。

## Open Questions

- （无 —— 产品决策已全部关闭，剩余为 design 阶段技术选型）
