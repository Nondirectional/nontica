# Implement: Issue 作为话题

> 执行清单。每步末尾的验证命令必须绿才进下一步；标注 **[R]** 的是回滚点（该步独立可 revert）。顺序：后端数据 → 后端服务 → daemon → HTTP → CLI → 桌面端 → 文档 / spec。
>
> 12-03 复审后同步修订（对应 design 的 §2.2 / §3.2 / §4.2 / §5 重写）：dispatched 期间评论走新建 run、coalesce 带 CAS、auto-run 不吸收评论、评论 insert 下沉 service 层、评论追加挂 `advanceIssueAndNotify`、降级触发改为「续接失败即重跑」、`run_issue` 扩展改调 `/comments`。

## 0. 前置

- [ ] `trellis-before-dev`：读 `.trellis/spec/backend/index.md` 清单（Database §Query conventions / §Issue layer / §Archive、Quality §Workspace scoping / §Human-side WebSocket / §Agent instruction）、`.trellis/spec/frontend/index.md`。
- [ ] 确认 `sqlc` 可用（`make sqlc` 或 `sqlc generate`），`DATABASE_URL` 指向测试库。

## 1. 数据层 **[R]**

- [ ] `pkg/db/migrations/015_issue_thread.up.sql` / `.down.sql`：`issue_comment` 表（design §1 列 + CHECK（type 含 `run_cancelled`）+ 三个索引，含 `issue_comment_one_result_per_task` 部分唯一索引 `WHERE type IN ('run_result','run_error','run_cancelled')`）、`task.trigger_comment_id` / `task.coalesced_comment_ids UUID[]`、`issue.session_ref JSONB NOT NULL DEFAULT '{}'`。`agent_id` 不加 FK。
- [ ] `pkg/db/queries/issue_comment.sql`：`InsertIssueComment`、`UpdateIssueCommentBody(id, body)`（供 R5.4 编辑首评）、`ListIssueComments(issue_id)`（升序）、`GetIssueComment`、`ListIssueCommentsByTask(source_task_id)`、`GetFirstMemberComment(issue_id)`（首评，auto-run prompt 与 R5.4 用）。
- [ ] `pkg/db/queries/issue.sql` 增：`GetIssueSessionRef(issue_id)`、`SetIssueSessionRef(issue_id, agent_id, filename)`（`jsonb_set`）、`GetIssueForUpdate(workspace_id, id)`（`FOR UPDATE`，**带 workspace 守卫**）。
- [ ] `pkg/db/queries/task.sql` 增 / 改：`ListActiveRunsByIssueAgent(issue_id, agent_id)`（`status IN ('queued','dispatched','running') AND source <> 'auto'`，`running` 优先、`created_at ASC`）、`AppendCoalescedComment(task_id, comment_id, addition)`（`:one`，**`WHERE id = @task_id AND status = 'queued'`**，`RETURNING *`；调用方按 `pgx.ErrNoRows` 回退）、`ClaimNextTask` 加 (issue, agent) NOT EXISTS 互斥（design §2.3）、`CreateRetryTask` 复制 `trigger_comment_id` **和 `coalesced_comment_ids`**、`MarkTaskCancelled` 增 `result = COALESCE(@result, result)` 参数、`UpdateIssueStatusIfCurrent` 不变（`in_review` 起跑由 Go 侧传目标状态实现）、`ListTasksByIssue` / `GetTask` RETURNING 自然带新列。
- [ ] **`task_supplement.sql` 不动**（`ClaimPendingSupplements` 的 `status='running'` 守卫保持；dispatched 期间评论走新建 run，不走 supplement）。
- [ ] `sqlc generate`；提交 `pkg/db/generated`。
- 验证：`go build ./...`；`DATABASE_URL=… go test ./pkg/db/...`（若有）。

## 2. 服务层 / 协议

- [ ] `internal/protocol/messages.go`：`ClaimedTask` 增 `IssueID string omitempty`、`IssueSessionPath string omitempty`；`TaskCompleteRequest` / `TaskFailRequest` **/ `TaskCancelAckRequest`** 增 `SessionFile string omitempty`；`EventUIComment = "ui:comment"` + `UICommentPayload{WorkspaceID, IssueID, Comment json.RawMessage}`。
- [ ] **`internal/service/comment.go`（新，评论 insert 的唯一底层）**：`insertRunComment(q *db.Queries, ctx, p InsertIssueCommentParams) (db.IssueComment, error)`（`ErrUniqueViolation` 吞掉 → 返回零值 + `inserted=false`，幂等靠唯一索引）；`insertStatusChange(q, ctx, issueID, from, to)`。`q` 既可以是 tx 绑定也可以是 pool。
- [ ] `internal/handler/comment.go`（新）：`commentResponse`、`newCommentResponse(db.IssueComment)`、`CreateComment`（design §2.2 事务：`GetIssueForUpdate(ws, id)` → insert → notify 判定 → `resolveCommentAgent`（`req.AgentID` → `issue.default_agent_id` → `resolveAgentForTaskCtx`）→ `ListActiveRunsByIssueAgent` → running=supplement / **queued=`AppendCoalescedComment` CAS，`ErrNoRows` 回退新建** / dispatched=新建 / 新建 → commit → notify 三帧）、`ListIssueComments`、`AppendRunCommentForTask`（薄封装：用 `s.DB` 调 `service.insertRunComment`，按 `task.Status` 选 `run_result|run_error|run_cancelled`，供 `advanceIssueAndNotify`）。
- [ ] `internal/handler/issue.go`：`CreateIssue` 事务内 description → 首评（`dispatch=none`）；`UpdateIssue` 改 description 时同步首评（有则 `UpdateIssueCommentBody`，无则 insert）；`GetIssue` 响应增 `comments[]`，`runs[]` 增 `trigger_comment_id` / `coalesced_comment_ids`；`UpdateIssue` 人工转移 `UpdateIssueStatusIfCurrent` rows > 0 时 `service.insertStatusChange`；`DeleteIssue` 级联由 FK 处理（验证 `DetachTasksFromIssue` 顺序不变）；**`CreateIssueRun` 下线：先删 `cmd/server/main.go:190` 的 `r.Post("/issues/{id}/runs", …)`，再 `r.HandleFunc` 404 tombstone（chi 重复注册会 panic）；删 `CreateIssueRun` 函数**；**`advanceIssueAndNotify` 内调 `AppendRunCommentForTask`**（它是 5 条终态路径的公共汇点：`CompleteIssueRun` 与 `FailTaskWithRetry` 在事务内已插过评论，这里靠唯一索引幂等不重复）。
- [ ] `internal/service/issue.go`：`advanceIssueOnStart` CAS 改为 `open | in_review → in_progress`（design §2.3），rows > 0 时 `insertStatusChange`；`advanceIssueOnTerminal` 增失败回退分支（latest IN failed|cancelled 且当前 in_progress → open）+ `completed → in_review` 转移成功时 `insertStatusChange`；新增 `CompleteIssueRun(ctx, taskID, req)`（design §3.1：事务内 `CompleteTask` CAS → `insertRunComment(run_result)` → `SetIssueSessionRef` → `advanceIssueOnTerminal`）。
- [ ] `internal/service/task.go` `FailTaskWithRetry`：`transitioned` 时 `insertRunComment(run_error, 含「将重试 #n」)` + `SetIssueSessionRef(req.SessionFile)`；`claimForRuntime` 对 `IssueID.Valid` 的 claimed 行调 `GetIssueSessionRef` 填 `IssueSessionPath`（取 map[agent_id]）。
- [ ] `internal/handler/daemon.go`：`CompleteTask` 改走 `Svc.CompleteIssueRun`（CAS + 合成 `run_result` 评论 + session_ref + advance；commit 后 notify `ui:comment` + `ui:issue` + `ui:task`）；`FailTask` 把 `req.SessionFile` 传进 `FailTaskWithRetry`；**`AckTaskCancelled`**（不是 `AckCancel`）把 `req.Output` 传给 `MarkTaskCancelled`、`req.SessionFile` 在 transitioned 时 `SetIssueSessionRef`，评论由 `advanceIssueAndNotify` 统一追加。
- [ ] `internal/handler/task.go` `CancelTask` queued 分支：`CancelQueuedTask` 后现有 `advanceIssueAndNotify` 自动带出 `run_cancelled` 评论，无需额外代码（验证）。
- [ ] `internal/handler/autorun.go`：`EnqueueAutoRun` prompt = `GetFirstMemberComment` body（回退 title），`trigger_comment_id` = 首评 id，`source='auto'`；`UpdateIssueStatusIfCurrent(open→in_progress)` rows > 0 时 `insertStatusChange`（design §3.3 入口 3）。
- [ ] `internal/handler/notifier.go`：`Notifier` 接口增 `NotifyIssueComment(workspaceID, issueID, comment)`；`HubNotifier` 发 `ui:comment`；`noopNotifier` 补方法。**`AdvanceIssuesForTasks` 循环不单独追加评论**（它调 `advanceIssueAndNotify`，评论在那里）。
- 验证：`go build ./... && go vet ./... && golangci-lint run ./...`；`DATABASE_URL=… go test -race -count=1 ./internal/...`（新增 `comment_test.go`：queued / coalesced / steered / none / `/note` / 并发两评论一 run / **dispatched 期间评论 → 新建 run** / **auto run 排队期间评论 → 新建 run** / **coalesce CAS 回退**；`issue_test.go`：失败回退 open、完成合成评论、session_ref 写回、**取消 ack 带 Output → `run_cancelled` 含部分输出**、**`CancelQueuedTask` 路径有 `run_cancelled`**、**重试子任务各自一条终态评论**、**`in_review` 上评论 → claim 起跑**；`task_test.go`：同 (issue, agent) 串行 claim、不同 agent 并行；`router_test.go`：`/runs` 404 tombstone）。**[R]**
- [x] 实现决策（12-03 实现）：
  - 实现决策：`insertRunComment` 直接接收 `db.Task`（而非 `InsertIssueCommentParams`）并按 `task.Status` 选 `run_result|run_error|run_cancelled`、按 `SourceTaskID` 的唯一部分索引吞 `23505` 返回 `inserted=false`；重试子任务与父 run 的 `source_task_id` 不同，天然各一条。
  - 实现决策：`/runs` 路由保留 `r.Post("/issues/{id}/runs", h.CreateIssueRun)` 但函数体改为 404 tombstone（文案指向 `/comments`），而非删路由——未改路由的客户端（旧 CLI / 旧桌面端）得到明确的迁移提示而不是裸 404；CORS 预检照旧命中。
  - 实现决策：`IssueSessionPath` 在 `buildClaimedTasks`（claim 事务提交后、pool 上）读取 `issue.session_ref`，不在 `claimForRuntime` 事务内——指针只由终态报告写入，而本 run 此刻已是该 (issue, agent) 唯一活跃 run，读取结果等价且不扩大 claim 事务。
  - 实现决策：`dispatchComment` 的新建分支 `source='api'`（经 handler 与 `POST /tasks` 同类），auto-run 仍为 `'auto'`；`prompt` = 评论正文（不带 title，brief 已含 issue 上下文），`context_files` 继承 issue，`model`/`thinking_level` 取请求。
  - 实现决策：`parent_id` 非法 UUID → 400 `parent_id must be a UUID`（而非静默置空）；`/note` 仅在后跟空格或行尾时识别为前缀（`/noteful` 是普通评论）。
  - 实现决策：`ListIssueComments` 排序 `created_at, id`，`InsertIssueStatusChange` 显式写 `created_at = clock_timestamp()`——同一事务里 `now()` 冻结在事务开始，随机 uuid 兜底会把 status_change 排到它所跟随的 run_result 之前（`TestIssueLifecycle` 抓到的真实乱序）。
  - 实现决策：`EnqueueAutoRun` 仍显式传 `AgentRawID = issue.default_agent_id`（保留 12-02「悬空默认 agent → 本 issue 本 tick 跳过」契约，`TestAutoRunSchedulerRobustness`），首评缺失（12-03 前的旧 issue）时用 `title + "\n\n" + description` 现场补一条首评再入队。
  - 实现决策：`UpdateIssue` 同步首评抽成 `syncFirstComment`（无首评且新 description 非空 → insert `dispatch=none`；有首评且正文变化 → `UpdateIssueCommentBody`；两者都推 `ui:comment`）。
  - 实现决策：取消路径的 `run_cancelled` 评论统一由 `advanceIssueAndNotify → AppendRunCommentForTask` 兜底（`AckTaskCancelled` 已把 `req.Output` 写进 `task.result`，评论正文从中取「已产出」）；`CancelQueuedTask` 同路径，无需额外代码。
  - 实现决策（reviewer 复审后）：auto run 在三路分派里对 queued / dispatched / running **全部**跳过（不只 queued 合并分支）——design §2.2 :107「用户评论对 auto run 一律走新建」的理由（人工介入不该并进被告知无人可问的 run）对 running 同样成立；design :109 与 PRD R2.1.1 原写「auto-queued / 排队期间」偏窄，已回写为「任何状态」保持三处一致。给 running auto run 发言会新起一个同 agent 的 run，由 claim 的 (issue, agent) 串行守卫排在它后面（`TestCommentDuringRunningAutoRunStartsNewRun`）。
  - 实现决策（reviewer 复审后）：`session_file` 的 `filepath.Base` + `""`/`.`/`..` 拒绝下沉为 `service.SessionFileName`（唯一信任边界），`setIssueSessionRef` 与 cancel-ack 的 `recordIssueSessionFile` 都经它；coalesce 合并格式补测试 pin（`inherit me\n\n---\n[追加评论 <RFC3339>]\noverride`）。
  - 实现决策（reviewer 复审后）：`enqueueIssueRun` 的 `AdvanceIssue` 分支改调 `service.TransitionIssueStatus`（导出封装），自动入队 `open → in_progress` 也落一条 `status_change` 评论（design §3.3「每次系统转态都写一条」）；`EnqueueAutoRun` 恢复 `context_files` 继承（首版重构漏掉，`TestAutoRunScheduler` 已加断言）。
  - 实现决策（reviewer 复审后）：合并格式按 design §2.2 原文 `

---
[追加评论 <created_at RFC3339>]
<body>`（首版只写 `---` 分隔，agent 无法区分多轮追加）；`recordIssueSessionFile` 自身做 `filepath.Base`（cancel-ack 路径与 complete/fail 对称，不信任 daemon 传的路径段）；`ListIssueComments` 无游标，注释已改；新增 sqlc `ListIssueCommentsByType`（按类型取时间线，供测试与后续 UI）。

## 3. daemon

- [x] `internal/daemon/daemon.go`：`sessionPathFor` 优先 `IssueSessionPath`；`handleTask` 的 `Execute` 错误**且 `task.IssueSessionPath != ""`（本次尝试了续接）** → 换 `issue-<issue>-<agent>-<task>.jsonl` 重跑一次（Warn）；**首次会话（`IssueSessionPath` 为空）的 `Execute` 失败不重跑**；不做错误字符串匹配（`ensurePiSessionFile` 不检测损坏，损坏在 pi 进程内报错无固定文案；`pi session file %q is already in use` 仅作 Warn 分类标签）。终端报告带 `SessionFile: filepath.Base(actualPath)`（complete / fail / **cancel ack** 三条路径，`daemon.go:1162-1226` 附近）。
- [x] `internal/daemon/prompt_files.go`：`briefOptions` 增 `issue bool`；`taskBrief` 按 design §5 分流（`taskBriefHeader` 仅裸 task）；`issueToolsEnabled = (ConversationID != "" || IssueID != "") && HumanToken != ""`（`daemon.go:662-663`）。
- [x] `internal/daemon/issue_tool_extension.go`：
  - `run_issue` JS（`:142-158`）**改调 `POST …/issues/{id}/comments`，body `{body: prompt, agent_id: cfg.AgentID}`**，返回文案用响应 `dispatch` / `trigger_task_id`（design §5）。
  - `run_issue` 对 `input.issue_id === cfg.IssueID` 返回 `isError: true`「不能对当前 issue 调用 run_issue」；`issueToolExtensionConfig` 增 `IssueID`。
  - `create_issue`（`:133`）来源 trailer 分流：conversation 保持 `来源：对话 <cid>`，issue run 里 `来源：run <cfg.TaskID>`；`IssueToolConfig` 增 `TaskID`；`:151` `run_issue` 剥 trailer 改为 `indexOf('\n\n来源：')`。
  - brief 的工具说明补一句。
- 验证：`go test ./internal/daemon/...`（`sessionPathFor` 优先级、**续接失败重跑 / 首次失败不重跑**、`taskBrief` issue 分支、`run_issue` 调 `/comments`、`run_issue` 自指拒绝、`create_issue` trailer 分流——更新 `issue_tool_extension_test.go:63,82,143,161`）；`CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` + `GOOS=windows`。**[R]**

  - 实现决策：session-degrade 重试实现为 handleTask 内两段式调用——`Execute` 抽成 `executeTaskAttempt(...)` helper（仅 `SessionPath` 参数在两次尝试间变化），第一次失败且 `degradePath != ""` 时 Warn（带 `task_id` / `old_session_path` / `new_session_path` / `error`）后换 `issueDegradeSessionPath(home, task)` 生成的文件再调一次；`degradePath` 仅在 `IssueSessionPath != ""` 时非空，首次会话失败自然不重跑。
  - 实现决策：终端报告的 `SessionFile` 统一在 `finishTask` 签名上加参（调用点传 `filepath.Base(sessionPath)`，即降级后实际使用的路径），六个终端字面量（runtime_recovery / complete / aborted-cancel-ack / aborted-fail / failed-cancel-ack / default fail）全部填充；`interruptedFailure` 同样加 `sessionFile` 参，Execute 失败路径传降级后的 base name，其余 8 个 pre-Execute 失败点传 `""`（无会话）。
  - 实现决策：`taskBrief` 的 issue 分支置于 plain 分支之后——`ConversationID == "" && opts.issue` 时返回 `conversationBriefPrefix + (issueTools ? Tools : NoTools)`，`unattended` 时追加 `taskBriefUnattended`；`conversation && issue` 同时为真时走原 conversation 路径；projectless 变体不适用 issue（issue 恒有项目）。
  - 实现决策：`run_issue` 自指拒绝返回 isError result（文案 `this run belongs to that issue; reply in your final message instead`）而不是 throw——模型能看到可读引导文案，且与扩展既有 catch 形态一致。
  - 实现决策：create_issue 的 trailer 分流在 JS 内做（`conversationId !== '' ? '来源：对话 '+conversationId : '来源：run '+currentTaskId`），不新增 Go 侧分支；config 常量名用 `currentIssueId` / `currentTaskId`，避免与工具入参 `issue_id` 语义混淆。
  - 实现决策：`run_issue` 返回文案只用响应的 `dispatch` 字段（`res.dispatch || 'none'`），`trigger_task_id` 不进文案；comments body 的 `agent_id` 取 config 的 `agentId`（本 run 的 agent），与 design §5 一致。

## 4. CLI

- [ ] `cmd/nontica/issue_comment.go`（新）：`issue comment add <issue> <body>`（`--agent --model --thinking --no-notify --parent`，打印 `dispatched: <dispatch> (run <id>)`）、`issue comment list <issue> [--tail N]`。
- [ ] `cmd/nontica/issue.go`：`run` 改为 `comment add` 别名（`Hidden: true`，Short 注明 deprecated）；`show` 增 `comments (N):` 段；`issue` Short →「Issues（话题：评论驱动 agent 推进）」；`issueDetailView` 增 `Comments`。
- [ ] `cmd/nontica/task.go`：`task` Short →「Runs（一次执行；高级 / 排障）」；`task create` 帮助加「= 直接创建 run，不经评论」。
- 验证：`go test ./cmd/nontica/`；`CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` + `GOOS=windows`。**[R]**

实现决策：
- `issue comment add` 正文三入口：`--body`、第二个位置参数（与 `--body` 互斥则报错）、`--body -` / 位置参数 `-` 读 stdin；沿用 `issue run` 原 `--prompt`/`--prompt-file` 的读法但不再保留旧 flag。
- `--agent` 复用 `resolveAgentIDIn`（UUID 直传，否则按 name 匹配 `/agents`），与 `issue run` 原行为一致。
- dispatch 中文标签按任务规格输出为 `已添加评论 <id8>（<标签>）`：none→不触发 run、queued→已排队 run、coalesced→已合并到排队中的 run、steered→已注入运行中的 run（未实现 implement.md 草稿中的英文 `dispatched: … (run <id>)` 格式，以任务派发说明为准）。
- 时间线行格式 `<HH:MM> [author[/type]] <正文>`：普通 comment 只显 `[member]`/`[agent]`，类型化行显 `[system/status_change]` 等；`run_error`/`run_cancelled` 保留前两行正文（` ⏎ ` 连接），每行 rune 截断 120；时间用本地 HH:MM（RFC3339Nano 解析失败时原样输出）。
- 复用既有 `truncate`（task.go）与短 id 前缀：新增 `id8(string)`（`agent.go` 的 `shortID(*string)` 签名不适用）；触发 id 打印统一 8 字符。
- `issue run` 隐藏别名保留全部旧 flag（`--prompt/--prompt-file/--agent/--model/--thinking/--context`），正文经共享 `postIssueComment` 发到 `/comments`（`notify:true`），stderr 打印一次性提示；`/issues/{id}/runs` 全 CLI 无调用。
- `issue show` 评论段标题用全角 `评论（N）：`（中文运行时文案规范）；run 行尾追加 8 字符 `trigger_comment_id`（仅非空时）。
- `issue create` 用新 `issueCreateView` 解码响应（`issueView` + `comments`），仅当响应含非空 `comments` 时打印 `首评已写入时间线`；旧服务器不回 comments 时静默跳过。
- 术语 R6：`task` 组 Short → "Manage runs (one pi execution each; the API path is /tasks)"，各子命令 task→run 措辞，`task create` 注明直接创建 run 不经评论；`task` 组名与 flag 名不变。
- 测试新建独立 `fakeIssueAPI` + `runIssueCmd` / `runIssueCmdCaptureStderr` runner（仅注册 `newIssueCmd()`），复用 `conversation_test.go` 的 `captureStdout`；覆盖 add 正文/dispatch、--no-notify、list `limit=5`、run 隐藏+POST /comments、show 评论段+trigger_comment_id、create 首评提示。
- lint 收敛：govet shadow 报 `err` 重复声明，别名命令内改用 `agentID, err = …` / `var files []map[string]string; files, err = …` 复用外层 `err`；stderr 提示用 `_, _ = fmt.Fprintln(...)` 过 errcheck。

## 5. 桌面端

- [ ] `desktop/src/shared/protocol.ts`：`IssueComment` 类型（id, issue_id, author_type, type, body, agent_id?, source_task_id?, trigger_task_id?, dispatch, parent_id?, created_at）；`Task` 增 `trigger_comment_id?`, `coalesced_comment_ids?`；`IssueDetail` 增 `comments: IssueComment[]`；UI 帧联合增 `ui:comment`。
- [ ] `desktop/src/renderer/src/api/client.ts`：`createComment(issueId, input)`、`listComments(issueId)`；`createIssueRun` 删除（`client.test.ts:124` 用例改为 comments）；`CreateIssueRunInput` → `CreateCommentInput`。
- [ ] `store/realtime.ts`：`commentsByIssue: Map<string, IssueComment[]>`（不进 snapshot，切工作区清空）；`ui:comment` 分支追加 + bump `comments`；**`useIssueComments` 加载响应后 merge 而非 replace**（按 `id` 去重、`created_at` 排序；Map 未初始化时帧入 pending 队列，design §6）。
- [ ] `features/issues/CommentTimeline.tsx`（新）+ `RunBlock.tsx`（新，复用 transcript 展开组件）：member / agent / system / status_change 四种渲染（`run_error` / `run_cancelled` 都归 system 样式）；member 评论下挂 `trigger_task_id` 的 RunBlock；`dispatch=steered` 回执。
- [ ] `features/issues/IssueDetail.tsx` 重写：左时间线 + composer（调 `createComment`，notify 开关，agent 沿用 `nextAgentId`），右「Runs」侧栏（现有 run 列表 + 取消）。
- [ ] `features/conversations/ConversationsPage.tsx`：`selectedProject != null` 时隐藏「新建对话」并提示「project 内请使用 issue」；`NewConversationDialog` 无 project 时仍可用。
- [ ] 文案：侧栏「Runs」、composer 占位「发言，agent 会接着推进」、`issue-status.ts` 不动。
- 验证：`cd desktop && npm run lint && npm run typecheck && npm test -- --run`（重写 `IssueDetail.test.tsx`、`IssuesPage.test.tsx` 相关断言；新增 `realtime.test.ts` 的 `ui:comment` 用例（含 **merge 不丢帧**）、`ConversationsPage` 入口隐藏用例）。**[R]**

### 第 5 步

- [x] 实现决策（12-03 实现）：
  - `Comment`/`IssueDetail.comments`/`Task.trigger_comment_id`/`coalesced_comment_ids` 在 wire 类型上做成 optional（`?` + null 兼容）：服务端（step 2–4）并发实现中，老响应缺字段时消费端回退 null/[]，不阻塞桌面端先行。
  - `createComment` 的默认 body 与旧 `createIssueRun` 对齐：`agent_id/model/thinking_level` 空时发 `''`（服务端按空串走调度器/继承语义），`notify` 默认 `true`。
  - store 形态：`commentsByIssue: Map<issueId, Comment[]>` 不进 snapshot；`upsertComment`（帧）与 `setIssueComments`（getIssue 拉取）都走 `mergeComments`——按 `id` 去重新值胜、`created_at` 升序 + `id` 决胜负、copy-on-write 后 bump `comments`；getIssue 往返中的帧因此存活（design §6 竞态注）。指令中的「pending 队列」未实现：merge 语义已覆盖同一竞态，帧先入 Map、拉取响应合并不丢行。
  - 清空点：`setCurrentWorkspace`、`removeProject` 的级联 issue、`reset()` 清 `commentsByIssue` 并 bump `comments`；`removeWorkspace` 当前路径经 `setCurrentWorkspace('')` 复用同一清空逻辑；`applySnapshot` 不触碰该 Map。
  - 展开 transcript 的 subscribe 边：App 的 subscribe-on-select effect 依赖 App 本地 `clientRef`，组件不可达；沿用 `requestRealtimeRedial` 的模块级单订阅者通道先例，在 `realtime/ws.ts` 增 `onTaskSubscribe(handler)`/`requestTaskSubscribe(taskId)`，`connectRealtime` 内注册 `(taskId) => client.subscribe(taskId, store.lastSeq(taskId))`。`client.subscribe` 已记 `subscribedTaskId`，重连 snapshot 自动重放，无需 unsubscribe。
  - run 链接：`openRun(taskId)` = `realtimeStore.selectTask(taskId)` + `setView('tasks')`（TaskDetail issue 链接的反向路径）。
  - CommentTimeline member 行外层 div 同时承载 `comment-row-*` testid 与气泡 + 触发 runs 区域（Fragment 会让 run-block 成为兄弟节点，`within(row)` 查询不到）；`runsForComment` 直连 run 用 filter（一个 member 评论可 fan-out 多个 run），coalesced run 只挂在最早引用它的 member 评论下（`created_at,id` 排序取首个引用者）。
  - IssueDetail 提交成功后乐观 `upsertComment(issue.id, comment)`：时间线立即出行，后续同名 `ui:comment` 帧被 id 去重吞掉；`/note ` 前缀原样发送（服务端剥前缀，且隐含不触发），前缀命中时不再叠加 `notify:false`；「仅记录」开关发 `notify:false`。
  - ConversationsPage 的 project 上下文：store 无 `selectedProject` 概念，以「当前 workspace 有 projects（`useCurrentProjects().length > 0`）」近似 R3.1 语义；`ConversationList` 空态的「新建第一个对话」按钮不在本次范围，未动。
  - `npm run lint` 不存在：desktop package.json 无 lint script、无 eslint 依赖/配置（仓库根 Makefile 的 lint 是 golangci-lint），验证以 typecheck + vitest 全量替代。
  - 测试基建：组件测试中 store 更新必须 `act()` 包裹（useSyncExternalStore 同步断言）；测试用 store 直种（`realtimeStore.upsert*`）而非 mock store；`@testing-library/react` 的 JSX 返回类型用 `ReactElement`（无全局 JSX namespace）。

## 6. 文档 / spec（Phase 3.3）

- [x] `README.md`：issue 段改为「话题 + 评论驱动」，`issue run` → `issue comment add`，task 段标注「= run，高级」。
- [x] `.trellis/spec/backend/database-guidelines.md` §Issue layer 增：评论表约束、`session_ref` JSONB 契约、(issue, agent) 串行、三路分派规则（queued 合并 CAS / running steer / dispatched 与 auto 任何状态新建）。同时把过时的 11-28 契约（failure 不回 open、description 不进 prompt、CompleteTask 走 AdvanceIssueForTask）改写为 12-03 版本。
- [x] `.trellis/spec/backend/quality-guidelines.md` §Agent instruction 增：issue run 的 brief 分流；§Issue / project tools 增 `run_issue` 调 `/comments`、自指拒绝、`create_issue` trailer 分流。新小节 `#### Issue runs: brief, session, tools (since 12-03-issue-as-thread)`；`task.cwd` 段 `CreateIssueRun` → `createRunFromComment`。
- [x] `.trellis/spec/frontend/`（若有对应指南）：时间线 / `ui:comment` merge 拉取模式。
  - 实现决策：frontend spec 的 `state-management.md` 已有「WS 帧 merge 不丢帧」的通用模式（messages 的 pending 队列），在 `state-management.md` 追加 `ui:comment` / `commentsByIssue` 一条，不新建文件。
- 验证：`trellis-check`（reviewer 子代理）全量：lint / type / test / 跨层数据流 / 复用。

## 7. 收尾

- [x] 全量质量门（AC9）：`go build ./... && go vet ./... && golangci-lint run ./...` → 0 issues；`DATABASE_URL=… go test -race -count=1 ./...` → 10 包 ok；`sqlc generate` 无 diff；`CGO_ENABLED=0 GOOS=darwin|windows go vet ./cmd/nontica/` ok；desktop `npm run typecheck` 0 errors、`npm test -- --run` 51 files / 692 passed（`npm run lint` 脚本不存在，见第 5 步）。
- [ ] 人工走查 AC1–AC8（起 daemon，桌面端发评论 → run → 时间线出现 agent 回复 → 第二条评论复用会话）——留待 non 走查，见最终报告。
- [x] 收尾前 reviewer 子代理（`del_mx7n84de_yv2r`）全量 check：gate 全绿；8 项发现中 1/2/3/4/5/7 已修（commit `b87a40e` / `e3e9125`），6（多个 RunBlock 展开时重连只回填最后一个 `subscribedTaskId`）记为遗留 nit，8 为既有注释问题未动。补了 AC1 coalesced 路径与 AC4 `run_cancelled` 评论体的测试 pin。
- [x] `task.py archive`，journal 记录。
  - 实现决策（收尾）：README / spec 中「run_issue 由目标 issue 的 agent 起 run」为 12-03 复审前措辞，实际按 design §5 = 当前 run 的 agent（`cfg.AgentID`），文档已改齐；`Comment` TS 可空字段改为 optional（Go 侧 `*string` + omitempty → 缺席而非 null）；`listComments` 的 `after` 游标服务端从未实现，删除而非补实现（prd 未要求分页）。
