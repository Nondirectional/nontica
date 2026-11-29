# Design: Agent 聊天（conversation + pi session 续聊 + issue 工具）

## 0. 原则

- **对话是 project 下的一个「带记忆的 task 序列」**，不是新运行时。所有执行语义（claim、并发上限、取消、重试、orphan recovery）全部复用 task；本任务只增加三样东西：一张表、一条「用对话级 session 文件」的规则、一个只在对话 task 上注入的工具扩展。
- **server 永远不隐式选择**：conversation 的 project / agent 在创建时确定（PRD D2 / D6），发消息只是「在已有 conversation 下建 task」。
- **daemon 拥有文件路径**：session 文件路径由 daemon 决定（D8），server 只传 `conversation_id`。
- **失败要可解释**：对话忙（409）、无 human_token（工具不注入 + 日志 + 首轮提示）、session 文件锁冲突（现有 `tryLockPiSessionFile` 错误直接变成 `agent_error`）都要在 UI / CLI 上有明确文字。

## 1. 数据层

### 1.1 迁移 `009_conversation.up.sql`

```sql
CREATE TABLE conversation (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    project_id  UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    agent_id    UUID NOT NULL,              -- 无 FK：agent 删除前必须先归档/删除对话（handler 守卫）
    title       TEXT NOT NULL DEFAULT '',
    archived_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_conversation_workspace ON conversation (workspace_id, updated_at DESC);
CREATE INDEX idx_conversation_project   ON conversation (project_id, updated_at DESC);

ALTER TABLE task
    ADD COLUMN conversation_id UUID REFERENCES conversation(id) ON DELETE SET NULL;
CREATE INDEX idx_task_conversation ON task (conversation_id, created_at);

-- 一致性：conversation.project 必须属于 conversation.workspace
CREATE OR REPLACE FUNCTION assert_conversation_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM project p WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id) THEN
        RAISE EXCEPTION 'conversation workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER conversation_project_workspace_check
    BEFORE INSERT OR UPDATE OF project_id, workspace_id ON conversation
    FOR EACH ROW EXECUTE FUNCTION assert_conversation_project_workspace();

-- 一致性：task 的 conversation 必须属于 task 的 project
CREATE OR REPLACE FUNCTION assert_task_conversation_project() RETURNS trigger AS $$
BEGIN
    IF NEW.conversation_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM conversation c WHERE c.id = NEW.conversation_id AND c.project_id = NEW.project_id
    ) THEN
        RAISE EXCEPTION 'task conversation_id does not belong to task project_id';
    END IF;
    RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER task_conversation_project_check
    BEFORE INSERT OR UPDATE OF conversation_id, project_id ON task
    FOR EACH ROW EXECUTE FUNCTION assert_task_conversation_project();
```

`down`：DROP TRIGGER/FUNCTION，DROP COLUMN task.conversation_id，DROP TABLE conversation。

### 1.2 sqlc 查询（`pkg/db/queries/conversation.sql`）

| 名称 | 说明 |
|---|---|
| `CreateConversation :one` | 全列插入 |
| `GetConversationInWorkspace :one` | `WHERE id=@id AND workspace_id=@wid`（跨 workspace = 无行 → 404） |
| `ListConversations :many` | `WHERE workspace_id=@wid AND archived_at IS NULL AND (narg project_id)`，`ORDER BY updated_at DESC LIMIT/OFFSET` |
| `UpdateConversationTitle :one` | 仅 title |
| `ArchiveConversation :one` | `SET archived_at = now()` WHERE id AND archived_at IS NULL |
| `CountActiveConversationsByAgent :one` | 删除 agent 守卫（未归档引用计数） |
| `ConversationHasActiveTask :one` | `SELECT EXISTS(SELECT 1 FROM task WHERE conversation_id=@cid AND status IN ('queued','dispatched','running'))`；发消息 / 归档前的守卫 |
| `GetConversationForUpdate :one` | `SELECT … WHERE id=@id AND workspace_id=@wid FOR UPDATE`；把同一对话的并发「发消息」串行化（D7） |
| `TouchConversation :exec` | `UPDATE conversation SET updated_at = now() WHERE id=@id`；发消息 / 新 task 进入对话时调用，让列表按最近活动排序 |

对话内 task 终态时也调 `TouchConversation`（在 `CompleteTask` / `FailTask` / `AckCancelled` 的终态路径上，task 有 `conversation_id` 时），这样桌面端列表的「最近活动」排序与 WS 事件一致。

`task.sql` 追加：
- `CreateTask` 增加 `conversation_id`（narg）；`CreateRetryTask` 复制 `parent.conversation_id`。
- `ListTasks` 增加 `sqlc.narg('hide_conversations')::boolean`：为 true 时 `AND conversation_id IS NULL`。
- `ListConversationTasks :many`：`WHERE conversation_id=@cid ORDER BY created_at, id`。
- 发消息 / 归档前的守卫用 `ConversationHasActiveTask :one`（`SELECT EXISTS(… WHERE conversation_id=@cid AND status IN ('queued','dispatched','running'))`），放在 `conversation.sql`；两个调用点在同一事务内执行，且 `SendMessage` 的 `CreateTask` 也在此事务内，所以两个并发「发消息」会在 `INSERT task` 时由 `ConversationHasActiveTask` 之后的行锁序列化 —— 为可靠起见，`SendMessage` 先 `GetConversationForUpdate`（`SELECT … FOR UPDATE`）再查守卫，把同一对话的并发发送串行化。

`task_message.sql` 追加：
- `ListTaskMessagesOfTasks :many`：`WHERE task_id = ANY(@task_ids::uuid[]) ORDER BY task_id (按传入顺序无法保证) …` —— **改为** Go 侧按 task 顺序逐 task 调用现有 `ListTaskMessages`（N 个 task = N 次查询，对话通常 < 100 轮，可接受；且复用现有去重 / 分页语义）。不新增 SQL。

## 2. Server

### 2.1 路由（`cmd/server/main.go`，位于 `/api/workspaces/{workspace_id}` 下）

```
POST   /conversations                       CreateConversation
GET    /conversations?project_id=            ListConversations
GET    /conversations/{id}                   GetConversation
PATCH  /conversations/{id}                   UpdateConversation
DELETE /conversations/{id}                   ArchiveConversation
POST   /conversations/{id}/messages          SendMessage (创建 task)
GET    /conversations/{id}/messages?after=   ConversationMessages (回放)
```

### 2.2 DTO（`internal/handler/conversation.go`）

```go
type conversationResponse struct {
    ID          string `json:"id"`
    WorkspaceID string `json:"workspace_id"`
    ProjectID   string `json:"project_id"`
    AgentID     string `json:"agent_id"`
    Title       string `json:"title"`
    Archived    bool   `json:"archived"`   // 列表里永远 false；单条读归档对话时为 true
    CreatedAt   string `json:"created_at"`
    UpdatedAt   string `json:"updated_at"`
}
type createConversationRequest struct {
    ProjectID string  `json:"project_id"`
    AgentID   string  `json:"agent_id"`
    Title     string  `json:"title"`
}
type sendMessageRequest struct {
    Prompt        string `json:"prompt"`
    Model         string `json:"model"`         // 可覆盖 conversation 的默认（默认 agent.model）
    ThinkingLevel string `json:"thinking_level"`
}
```

`taskResponse` 增加 `ConversationID *string json:"conversation_id,omitempty"`。

### 2.3 Handler 要点

- **CreateConversation**：tx → `GetProjectForShare`（跨 ws → 404）→ `resolveAgentForTask`（同 task 的优先级：显式 → project 默认 → Nino）→ Create → commit → `NotifyConversationUpserted(wid, resp)`；201。
- **SendMessage**：tx → `GetConversationForUpdate`（404）→ archived → 409 `conversation is archived` → `ConversationHasActiveTask`（true → 409 `conversation is busy`）→ `GetProjectForShare`（防止 project 并发删除）→ CreateTask(agent=conv.agent_id, cwd=project.root_path, project/workspace 来自 project, conversation_id) → 若 conv.title == "" 则 `UpdateConversationTitle(first40(prompt))` 否则 `TouchConversation` → commit → `notifyTaskQueued` + `notifyTaskUpserted` + `NotifyConversationUpserted`（标题 / updated_at 可能变化）→ 201 task DTO。
- **ConversationMessages**：`GetConversationInWorkspace` → `ListConversationTasks` → 对每个 task 调 `ListTaskMessages(after_seq)`：解析 `after=<task_id>:<seq>`：找到该 task 在列表中的位置，之前的 task 全量，之后的 task 跳过；该 task 本身用 `after_seq=seq`。返回 `[{conversation_id, messages:[{…, task_id}]}]` 按 task 顺序。上限 `conversationReplayLimit = 5000` 行 / 次，超出截断并返回 `truncated: true` + `next_after`。
- **ArchiveConversation**：tx → `GetConversationForUpdate`（404）→ `ConversationHasActiveTask` → 409 → `ArchiveConversation`（archived_at = now()）→ commit → `NotifyConversationUpserted`（payload 带 `archived: true`，desktop 从列表移除）。
- **ListConversations**：`archived_at IS NULL` + 可选 project_id；`limit/offset` 同 issues。
- **UpdateConversation**：仅 title（trim，非空，≤ 200 字）。
- **NotifyConversationUpserted / Deleted**：`ui:conversation`（payload = conversationResponse，含 workspace_id）→ `BroadcastToWorkspace`。

### 2.4 删除 agent 守卫

`DeleteAgent`（`internal/handler/agent_delete.go`）在 `CountActiveTasksByAgent` 之后增加 `CountActiveConversationsByAgent`（未归档）→ 409 `agent has N conversation(s); archive them first`。

### 2.5 buildClaimedTasks

`ClaimedTask` 增加 `ConversationID string json:"conversation_id,omitempty"`；`buildClaimedTasks` 填充 `uuidString(task.ConversationID)`（Valid 时）。不加任何 token 字段（§5）。

### 2.6 WS

不新增事件类型给 transcript（D12）。桌面端按现有方式对活动 task `ui:subscribe`。新增 `ui:conversation` 实体事件（同 `ui:issue`）。

### 2.7 source

对话内 task 的 `source = "api"`（PRD Constraint）。`buildSnapshot` 不含 conversations（列表走 REST，见 §6.1）。

## 3. 测试（server）

- `TestConversationCRUD`：create（默认 agent = project 默认 / Nino）、list（归档的消失、project_id 过滤）、patch、archive。
- `TestSendMessageCreatesTaskWithConversation`：task 的 agent/cwd/project/conversation_id 正确；title 自动 = prompt 前 40 字；第二条消息 409 busy；归档后 409 archived。
- `TestConversationIsolationAcrossWorkspaces`：跨 ws GET/PATCH/DELETE/messages → 404。
- `TestConversationMessagesReplayOrder`：两个 task 各 2 条消息 → 拼接顺序 + `after` 增量。
- `TestDeleteAgentGuardConversations`：有对话 → 409；归档后可删。
- `TestClaimCarriesConversationID`：claim 响应含 conversation_id。
- `TestListTasksHidesConversationTasks`：`hide_conversations` 参数。
- `cmd/server/router_test.go`：新路由存在 + 跨 ws 404。

## 4. Daemon

### 4.1 session 路径（`internal/daemon/daemon.go` handleTask）

```go
sessionPath := ""
if home, homeErr := homeDir(); homeErr == nil {
    name := task.ID + ".jsonl"
    if task.ConversationID != "" {
        name = "conversation-" + task.ConversationID + ".jsonl"
    }
    sessionPath = filepath.Join(home, ".nontica", "pi-sessions", name)
}
```

`tryLockPiSessionFile` 已存在 → 同一对话两个 task 并发会在 Execute 阶段失败（`pi session file %q is already in use`）→ `agent_error`。这是 D7 在 daemon 侧的兜底。

### 4.2 工具扩展（`internal/daemon/issue_tool_extension.go`）

- `writeIssueToolExtension(logger *slog.Logger, cfg IssueToolConfig) (path string, err error)`，`IssueToolConfig{ServerURL, Token, WorkspaceID, ConversationID string}`（与 `writeMCPExtension` 同一模式：`os.MkdirTemp("", "nontica-issue-tools-")` + `nontica-issue-tools.js` 0600）。仅在 `task.ConversationID != "" && d.cfg.HumanToken != ""` 时调用；否则跳过（无 token 时记一条 `Debug`）。
- 生成 `nontica-issue-tools.js`（ESM，`export default function (pi) { … }`），内容：
  - 常量：`const SERVER = <json>, TOKEN = <json>, WS = <json>, PROJECT = <json>, CONV = <json>, AGENT = <json>;`
  - `async function call(method, path, body)`：`fetch(SERVER + path, { headers: { 'content-type': 'application/json', authorization: 'Bearer ' + TOKEN } })`；非 2xx → throw `HTTP <status>: <error text>`；204 → null。
  - `pi.registerTool({ name: "create_issue", label: "Create issue", description: "在当前项目中创建一个 issue（status=open，继承对话的默认 agent）。需要落实的工作请用它，不要只在回复里描述。", parameters: {type:"object", properties:{title:{type:"string", description:"一句话标题"}, description:{type:"string", description:"详情；可含文件路径与复现步骤"}}, required:["title"]}, execute })`
    - execute：`call('POST', '/api/workspaces/' + WS + '/issues', { project_id: PROJECT, title, description: (input.description ?? "") + "\n\n来源：对话 " + CONV })`（与桌面端 `NewIssueDialog` 走同一 handler：agent = project 默认 → Nino，cwd = project.root_path）。成功 → `content: [{type:"text", text:"issue created: <id> <title>"}], details: {issue_id}`；`call` 抛错 → `return { content:[{type:"text", text:"create_issue failed: " + err.message}], isError: true }`（pi 把 isError 当作工具失败展示给模型，进程不退出）。MVP **不**支持附件（PRD D5 的 `context_files?` 可选参数去掉：对话里的文件已在 pi 的工作目录下，issue 的 run 会在同一 root_path 执行）。
  - `pi.registerTool({ name: "run_issue", label: "Run issue", description: "派发一次 issue 的运行（等价于用户在界面上点「运行」）。运行是独立任务，不继承本对话的上下文，所以 issue 描述必须自洽。", parameters: {type:"object", properties:{issue_id:{type:"string"}, prompt:{type:"string", description:"可选；省略时用 issue 的标题+描述"}}, required:["issue_id"]}, execute })`
    - `CreateIssueRun` 要求 prompt 非空（`internal/handler/issue.go:442-445`）→ execute 在 `input.prompt` 为空时先 `call('GET', '/api/workspaces/' + WS + '/issues/' + issue_id)` 取 `title` / `description`，拼成 `title + "\n\n" + description`；GET 失败 → `isError` 文本要求模型提供 prompt。然后 `call('POST', '…/issues/' + issue_id + '/runs', { prompt })` → 返回 `run scheduled: task <id>`。
  - 所有 `fetch` 都带 `AbortSignal.timeout(15_000)`，避免模型卡在挂掉的 server 上。
- **不**需要 `-e builtin:mcp`；但 `buildPiArgs` 当前逻辑：`MCPExtensionPath != ""` 才加 `-e`。需扩展 `ExecOptions`：新增 `ExtensionPaths []string`（每个 `-e <path>`），与 `MCPExtensionPath` 并存（后者带 `builtin:mcp`）。`buildPiArgs` 在 `--no-extensions` 之后、skill 之前追加 `for p in ExtensionPaths { args = append(args, "-e", p) }`。`TestBuildPiArgs` 增加用例。
- 清理：与 prompt 文件同一模式（`defer os.RemoveAll(dir)`）。

### 4.3 首轮提示（brief）

`writePromptFiles` 的 brief 当前 = task.Prompt。对话 task 增加 2 行前缀（放在 brief 开头）：

```
[对话模式] 你在一个持续对话中。可用工具：create_issue / run_issue。
```

仅在 `ConversationID != ""` 时；无 token 时改为「本对话未配置 issue 工具（daemon 未设置 human_token）」。

## 5. 鉴权与配置

**决定：human_token 来自 daemon 自己的 config，不经 claim 响应下发。** 理由：server 不应把 human token 写进 daemon 协议（daemon WS/HTTP 响应会落日志、也可能被其他 runtime 的管理员看到）；而 daemon 本来就持有 `daemon_token`，再持有一个 `human_token` 不增加新的信任边界 —— 它运行在用户自己的机器上，以用户身份调 human API 是预期行为。`ClaimedTask` 不加 `ToolToken`；`Handler` 不改。

- `internal/daemon/config.go`：`fileConfig` 增加 `HumanToken string yaml:"human_token"`；`Config.HumanToken`；env 覆盖 `NONTICA_HUMAN_TOKEN`；`validate` 不要求非空（空 = 对话无 issue 工具）。
- 桌面端 `renderDaemonYaml`（`desktop/src/main/config.ts:86`）追加 `human_token: <cfg.human_token>`（本地模式 supervisor 已把 `HUMAN_TOKEN` 传给 server，同一值）。
- daemon 调 human API 时带 `Authorization: Bearer <human_token>`；`HumanCORS` 只约束浏览器，`HumanAuth` 读 Bearer 即可。
- README 写明：CLI 部署时 `human_token` 等于「能以用户身份调 human API」，只配在自己信任的 daemon 上。

### 替代方案（未选）

- 新增 daemon-only 的 `POST /api/daemon/issues` + 用 `daemon_token`：更「正确」（daemon 不需要 human token），但要么复制 `CreateIssue` / `CreateIssueRun` 逻辑，要么把两者抽成 service 层；还会让 daemon token 拥有「以任意 workspace 创建 issue」的能力。MVP 不做，留作后续。
- 通过 claim 响应下发 `ToolToken`：被否，理由见上。

## 6. 桌面端

### 6.1 数据流

- REST：`listConversations(projectId?)`, `createConversation`, `updateConversation`, `archiveConversation`, `sendConversationMessage`, `conversationMessages(id, after?)`（client.ts）。
- WS：`ui:conversation` → `upsertConversation`；归档 → `removeConversation`。`ui:snapshot` **不含** conversations（列表小、走 REST + 事件）；reconnect 后 `listConversations` 重新拉取（App.tsx 效果同 workspaces 的做法）。
- store：`conversations: Map<id, Conversation>`；`useConversations()`（过滤 archived）；`selectedConversationId`；`conversationMessagesById: Map<convId, Message[]>`；切换对话时清空并 REST 回放；`ui:messages` 到达时：若 `task.conversation_id` 存在 → append 到 `conversationMessagesById[convId]`（store 已有 `tasks` map，可以由 `taskId` 反查 task → `conversation_id`）；活动 task 变终态时 `notify…`。`selectedTaskId` 不变（「任务」页仍用）。

### 6.2 组件

- `features/conversations/ConversationList.tsx`（SidebarPanel，标题「对话」+ 新建按钮，按 project 筛选）
- `features/conversations/NewConversationDialog.tsx`（ProjectSelect + AgentSelect + 标题）
- `features/conversations/ConversationView.tsx`（聊天气泡：`MessageStream`/`transcript.ts` 复用：user → 左侧气泡、assistant text → 右侧、tool_use/tool_result 折叠）
- `ConversationComposer`（textarea，Enter 发送 / Shift+Enter 换行；busy 时禁用 + 状态徽标「生成中…」；失败 toast）
- `AppView` 增加 `'conversations'`；`AppRail` 项 `{view:'conversations', label:'对话', icon: IconMessageSquare}`。
- 「任务」页：`ListTasks` 调用时 `include_conversations=false`（默认），TaskList 不变。

## 6.3 对话页消息拼接规则

- 回放（REST）返回 `[{task_id, messages:[…]}]`；前端按 task 顺序 flatten，保留 `task_id` 字段在每条消息上。
- 实时：对「当前对话的活动 task」`ui:subscribe(taskId, lastSeq)`；`ui:messages` 帧 `task_id` 属于当前对话 → 追加。切换对话 / 切换 workspace 清空 `conversationMessagesById` + 停止订阅（现有 `subscribe` 没有取消语义，订阅后服务端一次性回放，服务端 `ui:subscribe` 是一次性回放而非持续订阅 —— 确认：`handleUISubscribe` 只做回放，`ui:messages` 实时推送走 `BroadcastToWorkspace` 到整个 workspace 的所有连接，所以「订阅」= 一次性 backfill；对话页只要监听 `ui:messages` 并按 task→conversation 归属过滤即可）。

## 7. CLI（`cmd/nontica/conversation.go`）

- `conversation list [--project <id>]`、`create <project> [--agent] [--title]`、`show <id>`（元信息 + 拼接 transcript）、`send <id> <message>`（打印 task id + 状态；`--follow` 可选 → 轮询 `GET /conversations/{id}/messages`，MVP 不做）、`archive <id>`。
- `task list --all`：默认加 `include_conversations=0`。

## 8. 测试策略

- Go：§3 的 handler 测试（用 `seedEnv` / `newTestPool`），`internal/daemon` 的 `writeIssueToolExtension` 单测（文件内容含 `registerTool`、两个工具名、SERVER/TOKEN 常量、`来源：对话`），`buildPiArgs` ExtensionPaths 用例，session 路径单测（`sessionPathFor(task)` 抽成函数）。
- 桌面端：store 测试（upsert/remove/过滤 archived），ConversationList / NewConversationDialog / ConversationView 的渲染 + 交互测试（mock client）。
- 手动 e2e：本地起 server+daemon（需修 pi 路径 → `pi_executable`），发两条消息验证记忆；`create_issue` 工具在真实 pi 中被调用一次。

## 9. 兼容与回滚

- `009 down` 删除列/表/触发器；对话数据丢失（可接受，功能新增）。
- 旧 daemon + 新 server：旧 daemon 忽略 `conversation_id` 字段 → 用 `<task_id>.jsonl` → 记忆丢失但不崩；新 daemon + 旧 server：无 conversation_id → 行为同现在。
- 旧 CLI / 桌面端：不识别 `conversation_id`，忽略。
