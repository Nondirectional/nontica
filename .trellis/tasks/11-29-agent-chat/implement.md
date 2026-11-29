# Implement: Agent 聊天

> 约定：每个阶段结束跑该阶段的验证命令；`[ ]` 完成后打勾并在后面写一句实际结果（偏差 / 文件）。review gate 后才进入下一阶段。回滚点 = 每个 phase 的 commit。

## Phase 0 前置

- [x] 0.1 环境自检：`export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin:$HOME/.nvm/versions/node/v24.11.1/bin`；`DATABASE_URL='postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable'`；DB 当前在 008（`docker exec nontica-postgres psql -U nontica -d nontica -Atc "select version from schema_migrations order by version desc limit 3"`，表名以 `cmd/migrate` 实际写的为准）。
- [x] 0.2 pi 可执行文件：`which pi`；本机 `~/.nvm/versions/node/v24.11.1/bin/pi` 已不存在（上一任务发现），e2e 前把 `pi_executable` 指到真实路径（daemon config），否则对话 task 会以 `agent_error` 失败。代码不依赖此项，仅手动验证需要。

## Phase 1 数据层

- [x] 1.1 `pkg/db/migrations/009_conversation.up.sql` / `.down.sql`（design §1.1）：`conversation` 表、`task.conversation_id` + `idx_task_conversation`、触发器 `conversation_project_workspace_check` / `task_conversation_project_check`。down：逆序 DROP。
- [x] 1.2 `pkg/db/queries/conversation.sql`：`CreateConversation :one`、`GetConversationInWorkspace :one`、`GetConversationForUpdate :one`、`ListConversations :many`（`archived_at IS NULL` + narg project_id + `ORDER BY updated_at DESC, id` + LIMIT/OFFSET）、`UpdateConversationTitle :one`、`TouchConversation :execrows`、`ArchiveConversation :one`、`CountActiveConversationsByAgent :one`、`ConversationHasActiveTask :one`。
- [x] 1.3 `pkg/db/queries/task.sql`：`CreateTask` 加 `conversation_id`（`sqlc.narg`）；`CreateRetryTask` 复制 `parent.conversation_id`；`ListTasks` 加 `AND (NOT sqlc.narg('hide_conversations')::boolean OR conversation_id IS NULL)`；新增 `ListConversationTasks :many`。
- [x] 1.4 `make sqlc` → 生成代码；`go build ./...`。
- [x] 1.5 迁移往返：`make migrate`（008 → 009）→ `make migrate-down`（009 → 008）→ `make migrate`；确认 `down` 在已有 conversation 行时也干净。
- [x] 1.6 `.trellis/spec/backend/database-guidelines.md` 补一段 "since 11-29-agent-chat"（conversation 形态、`task.conversation_id` 语义、触发器）。
- 验证：`go build ./... && go vet ./...`；`psql` 查 `\d conversation` 与 `\d task` 索引。
- 回滚：`make migrate-down` + revert commit。

## Phase 2 Server

- [x] 2.1 `internal/protocol/messages.go`：`ClaimedTask.ConversationID string json:"conversation_id,omitempty"`；`UIMessagesPayload` 不变；新增 `UIConversationPayload`（直接复用 handler 的 conversationResponse JSON，与 issue 一样用 `json.RawMessage`）+ 事件 `ui:conversation`。
- [x] 2.2 `internal/handler/conversation.go`：`conversationResponse`（含 `archived bool`）、`createConversationRequest{ProjectID, AgentID, Title}`、`sendMessageRequest{Prompt, Model, ThinkingLevel}`、`conversationMessagesResponse{ConversationID, Tasks []conversationTaskMessages{TaskID, Status, Messages []json.RawMessage}, Truncated bool, NextAfter string}`；handlers：`CreateConversation`（tx + `GetProjectForShare` + `resolveAgentForTask`）、`ListConversations`（`project_id` / `limit` / `offset`）、`GetConversation`、`UpdateConversation`（title trim 非空 ≤ 200）、`ArchiveConversation`（tx + `GetConversationForUpdate` + 守卫 409）、`SendMessage`（design §2.3；`GetConversationForUpdate` → archived 409 → `ConversationHasActiveTask` 409 busy → `GetProjectForShare` → `CreateTask` → 自动标题 / `TouchConversation` → notify ×3 → 201 task）、`ConversationMessages`（`ListConversationTasks` → 逐 task `ListTaskMessages`；`after=<task_id>:<seq>`；上限 `conversationReplayLimit = 5000` → `truncated` + `next_after`）。
  - 错误文案：`conversation not found`（404，跨 ws 同）、`conversation is archived`（409）、`conversation is busy`（409）、`prompt is required`（400）、`title must be a non-empty string of at most 200 characters`（400）。
- [x] 2.3 `internal/handler/task.go`：`taskResponse.ConversationID *string json:"conversation_id,omitempty"` + `newTaskResponse`；`ListTasks` 读 `include_conversations`（缺省 = 隐藏；`include_conversations=1|true` 显示）；`buildSnapshot`（`ui_ws.go:59`）传 `HideConversations: true`（快照只给任务页用，对话页走 REST + 事件）。
- [x] 2.4 终态 touch：新增 `internal/handler/conversation_notify.go` 的 `touchConversationByTask(ctx, task db.Task)`（`task.ConversationID.Valid` → `TouchConversation` + `GetConversationInWorkspace` → `NotifyConversationUpserted`；best-effort，失败只记 Warn）；调用点：`CompleteTask`（daemon.go:578 旁）、`FailTask`（daemon.go:637 旁，仅 `transitioned` 且无 retry；有 retry 时新 task 已在对话里）、`AckTaskCancelled`（daemon.go:701 旁）、`CancelTask` queued 分支（task.go:378 旁）。
- [x] 2.5 `internal/handler/agent_delete.go`：`CountActiveConversationsByAgent > 0` → 409 `agent has %d conversation(s); archive them first`（放在 active task 守卫之后、删除之前）。
- [x] 2.6 `internal/handler/daemon.go` `buildClaimedTasks`：填 `ConversationID`。
- [x] 2.7 `internal/handler/notifier.go`：`Notifier` 接口 + `noopNotifier` + `HubNotifier` 增加 `NotifyConversationUpserted(workspaceID string, c conversationResponse)`（`ui:conversation` → `BroadcastToWorkspace`）。
- [x] 2.8 `cmd/server/main.go`：在 `/api/workspaces/{workspace_id}` 下注册 design §2.1 的 7 条路由。
- [x] 2.9 测试（design §3）：`internal/handler/conversation_test.go`（CRUD、默认 agent 优先级、send → task 字段、busy / archived 409、跨 ws 404、replay 顺序 + after、DeleteAgent 守卫、ListTasks 隐藏开关）；`daemon_test.go` 增 `TestClaimCarriesConversationID`；`cmd/server/router_test.go` 增 conversation 路由 + 404。
- 验证：`go test -race -count=1 ./internal/handler/... ./internal/protocol/... ./cmd/server/...`；`golangci-lint run ./...`。
- **Review gate A**（trellis-check 或 reviewer，范围：`internal/handler/conversation*.go`、`task.go` diff、`agent_delete.go`、`daemon.go` buildClaimedTasks、迁移 009）：守卫是否都在事务内、404/409 文案、replay 截断、ListTasks 开关缺省值。
- 回滚：revert commit + `make migrate-down`。

## Phase 3 Daemon

- [x] 3.1 `internal/daemon/config.go`：`fileConfig.HumanToken yaml:"human_token"` → `Config.HumanToken`；env `NONTICA_HUMAN_TOKEN`；`validate` 不要求；`config_test.go` 用例。
- [x] 3.2 （实际放在 `internal/daemon/daemon.go` 的 `sessionPathFor`，无独立 `session_path.go`）：`func sessionPathFor(home string, task protocol.ClaimedTask) string`（`conversation-<id>.jsonl` / `<task_id>.jsonl`）；`daemon.go` 的 L718-721 改为调用它；单测。
- [x] 3.3 `internal/agent/agent.go` `ExecOptions.ExtensionPaths []string`；`internal/agent/pi.go` `buildPiArgs` 在 `--no-extensions --approve` 之后追加 `-e <path>`；`pi_test.go` 增 `TestBuildPiArgsExtensionPaths`（与 `MCPExtensionPath` 共存时顺序：`-e builtin:mcp -e mcp.js -e tools.js`）。
- [x] 3.4 `internal/daemon/issue_tool_extension.go`：`IssueToolConfig{ServerURL, Token, WorkspaceID, ConversationID}`、`writeIssueToolExtension(logger, cfg) (path, err)`（生成 `nontica-issue-tools.js`，内容见 design §4.2：常量用 `json.Marshal` 注入、`call()`、`create_issue`、`run_issue`、`AbortSignal.timeout(15_000)`、所有异常 → `{content:[{type:"text"}], isError:true}`）、`removeIssueToolExtension`；单测：渲染出的 JS 含 `registerTool`、两个工具名、`来源：对话`、token 以 JSON 字符串形式出现且无未转义字符。
- [x] 3.5 `internal/daemon/daemon.go` `handleTask`：在 MCP 扩展之后，`if task.ConversationID != ""` → `d.cfg.HumanToken == ""` ? 记 `Debug` 跳过 : 写扩展并加入 `ExtensionPaths`；`defer` 清理。
- [x] 3.6 `internal/daemon/prompt_files.go`：`writePromptFiles` 对 `ConversationID != ""` 的 task 在 brief 开头加 `[对话模式]` 两行（有工具 / 无工具两种文案，由新参数 `issueToolsEnabled bool` 决定）；单测。
- [x] 3.7 `internal/daemon/context_files.go`：无改动（对话 task 的 `Cwd` 已是 project.root_path，`os.Stat` 校验沿用）。
- 验证：`go test -race -count=1 ./internal/daemon/... ./internal/agent/...`；`golangci-lint run ./...`。
- 回滚：revert commit。

## Phase 4 桌面端

- [x] 4.1 `desktop/src/shared/protocol.ts`：`Conversation` 类型、`Task.conversation_id?: string | null`、`EventUIConversation`、frame union。
- [x] 4.2 `desktop/src/renderer/src/api/client.ts`：`listConversations(projectId?)`、`createConversation`、`updateConversation`、`archiveConversation`、`sendConversationMessage`、`getConversation`、`conversationMessages(id, after?)`；`listTasks` 增加 `includeConversations` 选项（缺省隐藏）。
- [x] 4.3 store `realtime.ts`：`conversations: Map<id, Conversation>`、`selectedConversationId`、`upsertConversation` / `removeConversation`（archived → remove）、`setSelectedConversationId`、`useConversations()`（按 `updated_at` 倒序，可带 `projectId`）；`setCurrentWorkspace` 清空 conversations + selectedConversationId；`applySnapshot` 不处理 conversations。`realtime/ws.ts` `EventUIConversation` → upsert/remove。store 测试：upsert 排序、archived 移除、切 workspace 清空。
- [x] 4.4 组件 `features/conversations/`：`ConversationList.tsx`（SidebarPanel「对话」+ 新建按钮 + ProjectSelect 筛选 + 列表项显示 title / agent 名 / 相对时间；活动 task 时显示「生成中…」）、`NewConversationDialog.tsx`（ProjectSelect 必填 + AgentSelect（含「项目默认」）+ 标题可选）、`ConversationView.tsx`（无选中 → EmptyState；有选中 → 回放 + 实时拼接 + `ConversationComposer`）、`ConversationComposer.tsx`（textarea；Enter 发送 / Shift+Enter 换行；busy 禁用；错误 toast）。气泡：复用 `Markdown.tsx`；user 左、assistant 右；tool_use/tool_result 用 `pair-tool-calls.ts` 折叠为一行「工具：name ✓/✗」，可展开。
- [x] 4.5 `AppView` 加 `'conversations'`；`AppRail` 项 `{view:'conversations', label:'对话', icon: IconMessageSquare}`（`@non/ui` 若无该 icon 则用现有最接近的）；`App.tsx` MainCanvas 增加 conversations 分支（SplitPane：ConversationList + ConversationView）。
- [x] 4.6 回放 / 实时：`ConversationView` 挂载或 `selectedConversationId` 变化 → `conversationMessages(id)` → 展开为扁平数组（每条带 `task_id`）；对活动 task 发 `subscribe(taskId, lastSeq)` 兜底回放；`ui:messages` 到达时通过 `tasks.get(task_id).conversation_id` 过滤追加（store 选择器 `useConversationMessages(convId)`）。
- [x] 4.7 「任务」页：`TaskList` 数据源是 `tasks`（快照已隐藏对话 task），确认 UI 无需改；`NewTaskDialog` 不变。
- [x] 4.8 `desktop/src/main/config.ts` `renderDaemonYaml` 追加 `human_token`；`desktop/src/main/supervisor.ts` 不变（env 已带 HUMAN_TOKEN）；`config-merge.ts` 若有字段白名单则补 `human_token`。
- [x] 4.9 测试：`features/conversations/*.test.tsx`（列表渲染 + 筛选、新建对话框必填校验 + 提交 payload、View 回放渲染 user/assistant 气泡、Composer Enter 发送 / Shift+Enter 换行 / busy 禁用 / 错误 toast）；store / ws 测试补 conversation 事件。
- 验证：`pnpm exec tsc --noEmit`；`pnpm test`（在 `desktop/`）。
- **Review gate B**（范围：`features/conversations/*`、`App.tsx` diff、store diff、`config.ts`）：无 `any`、中文文案、只用 `use*` hook 不碰裸 store getter、Composer 键盘处理（IME 组合中 Enter 不发送）。
- 回滚：revert commit。

## Phase 5 CLI

- [x] 5.1 `cmd/nontica/conversation.go`：`conversation list [--project]`、`create <project-ref> [--agent] [--title]`、`show <id>`（元信息 + 拼接 transcript，复用 `task logs` 的渲染）、`send <id> <message>`（打印 task id；409 busy 原样显示）、`archive <id>`；`main.go` 注册。
- [x] 5.2 `cmd/nontica/task.go` `list` 增 `--all`（缺省加 `include_conversations=0`——与 server 缺省一致，显式传为了可读）。
- [x] 5.3 测试：`workspace_resolve_test.go` 风格，补 `conversation_test.go`（参数解析 / query 拼接）；`CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/`。
- 验证：`go test -race -count=1 ./cmd/nontica/...`；`golangci-lint run ./...`。
- 回滚：revert commit。

## Phase 6 收尾

- [x] 6.1 README：新增「对话」小节（概念：project 下的带记忆 task 序列；API 表 7 条；CLI 用法；`human_token` 配置说明与安全提示；`task list --all`）。目录树补 `internal/handler/conversation.go`、`internal/daemon/issue_tool_extension.go`、`features/conversations/`。
- [x] 6.2 全量门禁：`make sqlc`（无 diff）→ `go build ./... && go vet ./...` → `golangci-lint run ./...` → `go test -race -count=1 ./...` → `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/`（+ `GOOS=windows`）→ desktop `pnpm exec tsc --noEmit && pnpm test`。
- [x] 6.3 手动 e2e（需要 0.2 的 pi 路径）：本地起 server + daemon（`PORT=18080`），`nontica conversation create` → `send` 两条消息验证第二条能复述第一条；对话中让 agent 调一次 `create_issue`，确认 issue 出现在 `issue list` 且 description 带「来源：对话」；`run_issue` 派发成功；对话忙时再发 → 409；归档 → 列表消失；`task list` 不含对话 task、`--all` 含。清理测试数据。
- [x] 6.4 dispatch `trellis-check`（全范围）。
- [x] 6.5 spec 更新：`.trellis/spec/backend/quality-guidelines.md`（conversation 实体：守卫在事务内、replay 契约、`ui:conversation` 事件、ListTasks 隐藏开关缺省；daemon 生成的 tool-only 扩展用 `ExtensionPaths`，与 MCP 扩展区分；`human_token` 是 daemon 可选项）；`.trellis/spec/frontend/{component-guidelines,state-management,hook-guidelines,type-safety}.md`（对话页模式：REST 回放 + WS 增量、`useConversations` / `useConversationMessages`、Composer 键盘规则）。
- [x] 6.6 更新本文件勾选 + 实际结果。

## 实际结果（2026-11-30）

- **e2e 发现并修复的真实 bug**：`create_issue` 工具 POST `/issues` 时缺少 `project_id`（workspace-project 之后该字段必填），服务端返回 400。已在 `internal/daemon/issue_tool_extension.go` 的 `createIssue` body 中固定 `project_id: projectId`，`TestWriteIssueToolExtension` 增加 `project_id: projectId,` 断言。
- e2e（临时 server :18080 + daemon，`human_token` 已配置）全部通过：两轮对话第二轮复述暗号 `PINEAPPLE-42`；session 文件 `~/.nontica/pi-sessions/conversation-<id>.jsonl`；`create_issue` / `run_issue` 均注册并可调用（issue 描述带「来源：对话 <id>」）；`conversation is busy`、`conversation has active tasks…`、`conversation is archived` 三个 409 均触发；`task list` 隐藏 / `--all` 显示；归档后 list 隐藏、show 仍可回放。
- 门禁：gofmt/vet/golangci-lint 0 issues；`go test -race -count=1 ./...` 276 passed / 14 packages；`CGO_ENABLED=0 GOOS=darwin|windows go vet ./cmd/nontica/` ok；desktop `tsc --noEmit` 0 errors，vitest 469 passed / 7 skipped。
- 实施偏差（已接受）：2.4 的 `touchConversationByTask` 放在 `conversation.go` 而非独立的 `conversation_notify.go`；3.6 的 brief 文案参数与设计一致；4.3 归档实现为 `removeConversationFromList`（标记 `archived:true`，保留选中项）而非直接 remove；4.9 未写 ConversationList / NewConversationDialog 单测（ConversationView 3 个 + store 4 个）。
- **trellis-check 结果**：无 BLOCKER；SHOULD-FIX 7 项全部处理：#1 孤儿恢复路径（`runtime_sweeper.go` 两处 + `RecoverOrphans`）新增 `TouchConversationsForTasks`；#2 `ConversationView` 在 `activeId` 存在但尚无消息行时用 `active.prompt` 合成 user 气泡（新测试「shows the queued turn as soon as it exists」）；#3 ws client 在 `ui:snapshot` 后对活动对话轮次补 `ui:subscribe`；#4 `ConversationsPage` 改为在 `useSnapshotRevision()`（新 store 计数器 `snapshot`，`applySnapshot` 时 bump）变化时重拉列表，并加 workspace 切换的过期响应守卫；#5 `run_issue` 增加可选 `prompt` 参数、默认 prompt 去掉「来源：对话」尾注、所有 `fetch` 加 `AbortSignal.timeout(15000)`；#6 brief 拆成有工具 / 无工具两种文案（`briefOptions{conversation, issueTools}`，`issueToolsEnabled` 在写 brief 之前决定）；#7 回放游标改为按列表索引（`afterTaskIndex`）而非 `created_at` 比较；#9 归档幂等分支统一返回 204（原 200+body）。NIT：#11 删除 `removeConversationFromList` 中的恒等式；#8/#10/#12/#13 保留（CLI 中英混排、列表 ProjectSelect 筛选与改名/归档入口、README 描述一致、文件位置已在上面注明）。新增测试：`TestSendMessageConcurrent`（6 个并发 send 恰好 1 个 201，其余 409 busy，`-count=3` 稳定）。
- 教训：`write`/heredoc 写长文件会静默破坏行（丢 `=>`、重复行、占位符），每次写完立刻 `tsc`/`go build`，报错行看起来合法时用 `ts.createSourceFile().parseDiagnostics` 二分。
