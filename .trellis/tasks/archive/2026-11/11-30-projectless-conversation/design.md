# Design — Project-less conversations (workspace chat)

## 0. 原则

- `project_id IS NULL` 是**一等公民**，不是「待修复」状态：工作区对话不会被引导去绑定项目。
- server 仍然是 cwd 的唯一决定者：daemon 不推导路径，只按 `ClaimedTask.Cwd` 执行；daemon 只负责**把 server 指定的、属于工作区目录的 cwd 创建出来**（R2）。
- 一致性由 trigger 保证（和 008/009 同一约定）：要么 conversation 和 task 都没有 project，要么 project 完全一致。

## 1. 数据层

### 1.1 迁移 010_projectless_conversation

```sql
-- up
ALTER TABLE conversation ALTER COLUMN project_id DROP NOT NULL;
ALTER TABLE task        ALTER COLUMN project_id DROP NOT NULL;

CREATE OR REPLACE FUNCTION assert_conversation_project_workspace() ... AS $$
BEGIN
    IF NEW.project_id IS NULL THEN RETURN NEW; END IF;   -- 工作区对话
    IF NOT EXISTS (SELECT 1 FROM project p WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id) THEN
        RAISE EXCEPTION 'conversation workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END; $$;

CREATE OR REPLACE FUNCTION assert_task_conversation_project() ... AS $$
BEGIN
    IF NEW.conversation_id IS NULL THEN RETURN NEW; END IF;
    IF NOT EXISTS (
        SELECT 1 FROM conversation c
        WHERE c.id = NEW.conversation_id
          AND (c.project_id = NEW.project_id OR (c.project_id IS NULL AND NEW.project_id IS NULL))
    ) THEN
        RAISE EXCEPTION 'task conversation_id does not belong to task project_id';
    END IF;
    RETURN NEW;
END; $$;

-- down
-- 有工作区对话时拒绝回滚（它们没有 project 可回填）。
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM conversation WHERE project_id IS NULL) THEN
        RAISE EXCEPTION 'cannot roll back 010: project-less conversations exist; archive/delete them first';
    END IF;
END $$;
ALTER TABLE task        ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE conversation ALTER COLUMN project_id SET NOT NULL;
CREATE OR REPLACE FUNCTION ... (009 原版) ...;
```

`task_project_workspace_check`（008）也要改成 `IF NEW.project_id IS NULL THEN RETURN NEW`，否则 INSERT NULL project 的 task 会被它拦下。

### 1.2 sqlc 变化

- `conversation.project_id` → `pgtype.UUID`（nullable）；`CreateConversationParams.ProjectID` 变成 `pgtype.UUID`。
- `task.project_id` → `pgtype.UUID`（原本就是 nullable 的 pgtype，因为 sqlc 对 NOT NULL 列也生成 `Valid`，只需确认）。
- 新查询：无。`ListConversations` 的 `narg project_id` 过滤天然不匹配 NULL。
- `CreateTask` 的 `@project_id` 改成 `sqlc.narg('project_id')`。

## 2. 服务端

### 2.1 路由（不变）

`POST/GET /api/workspaces/{wid}/conversations`、`GET/PATCH/DELETE …/{id}`、`POST …/{id}/messages`、`GET …/{id}/messages`。

### 2.2 DTO

```go
type createConversationRequest struct {
    ProjectID string  `json:"project_id"`   // "" 或 null → 工作区对话
    AgentID   string  `json:"agent_id"`
    Title     string  `json:"title"`
}
type conversationResponse struct {
    ...
    ProjectID *string `json:"project_id"`   // nil → null
    ...
}
```

`project_id` 发送为 `null`、空串或省略 → 工作区对话。TS 类型：`Conversation.project_id: string | null`、`Task.project_id: string | null`。

### 2.3 CreateConversation

```
if req.ProjectID != "":
    解析 UUID → GetProjectForShare → 校验 workspace → 404/400 与现在一致
    project := &row
else:
    project := nil  // 工作区对话
agent := resolveAgentForTask(w, ws, req.AgentID, project)  // project 为 nil 时跳过 project.default_agent_id 这一级
tx: CreateConversation{WorkspaceID, ProjectID: uuid-or-NULL, AgentID, Title}
201 conversationResponse
```

`resolveAgentForTask` 签名改为接收 `*db.Project`（nil = 无项目）。调用方：CreateTask、CreateIssueRun、CreateConversation（CreateIssue 用的是 `workspaceAgentID`，不经过它）。

### 2.4 SendMessage

`conv.ProjectID.Valid` 时 `GetProjectForShare(conv.ProjectID)`，`Cwd = project.RootPath`；否则 `Cwd = workspaceDir(ws.ID)`：

```go
// internal/handler/conversation.go
func workspaceCwd(workspaceID uuid.UUID) string {
    return filepath.Join(workspacesRoot(), workspaceID.String())  // workspacesRoot() = $HOME/.nontica/workspaces（可用 env NONTICA_WORKSPACES_ROOT 覆盖，与 daemon 的 workspaces_root 对齐）
}
```

`CreateTask` 参数 `ProjectID: conv.ProjectID`（可能 Invalid → NULL）。

### 2.5 ListConversations / GetConversation / replay / archive

只改 DTO 序列化（`*string`）。`?project_id=` 过滤不变。

### 2.6 buildClaimedTasks

`task.ProjectID.Valid == false` → `Cwd` 仍是 `task.Cwd`（已经由 server 写好），不设置 `ProjectID` / `ProjectInstruction` / `ProjectContextFiles`（现有 `if !task.ProjectID.Valid { continue? }` 分支要检查：当前代码对 Invalid project 是跳过 project 填充，不影响 Cwd）。

### 2.7 错误码（新增 / 变化）

| 场景 | 码 | 文案 |
|---|---|---|
| 带 project_id 但不存在 / 跨 workspace | 404 | `project not found`（不变） |
| 不带 project_id | 201 | 工作区对话 |

不再有 `project_id is required`（CreateConversation）。

## 3. daemon

### 3.1 工作目录

`handleTask` 在 `os.Stat(workDir)` 之前：

```go
if task.ProjectID == "" {           // protocol.ClaimedTask.ProjectID 为 omitempty，空 = 无项目
    if err := os.MkdirAll(workDir, 0o755); err != nil { fail "create workspace dir: …" }
}
```

只有 server 下发的 cwd 会被创建；对有项目的 task 目录不存在仍然报错（保持 AC 「project root_path does not exist」）。

### 3.2 简报

`briefOptions{conversation: true, issueTools: bool, projectless: task.ProjectID == ""}`：

- projectless + tools：`[对话模式] … 当前对话不属于任何项目，工作目录是本工作区的默认目录（agent 不要在这里建代码工程；用户想建项目时用 create_project，建好后告诉用户到新项目下新开一个对话）。` + 工具行（只列 create_project / run_issue）。
- projectless + 无 token：同上 + 「没有配置工具，建项目请用户在界面里手动操作」。

### 3.3 工具扩展

`IssueToolConfig.ProjectID == ""` → 只渲染 `create_project` + `run_issue` 的 `pi.registerTool` 块，跳过 `create_issue`（模板块拆成三段按需拼接）。

## 4. 桌面端

- `shared/protocol.ts`：`Conversation.project_id: string | null`，`Task.project_id: string | null`。
- `api/client.ts`：`createConversation(input: { project_id: string | null; … })`，body 里 `project_id` 为 null 时发 `null`。
- `NewConversationDialog`：「项目」下拉第一项固定为「工作区对话（不选项目）」；没有 project 时默认选它；hint 文案随选择变化；提交不再要求 project。
- `ConversationList`：badge 文案 `project_id === null ? '工作区' : '对话'`（现有 `=== ''` 判断是死代码，顺手修）。
- `ConversationView`：`project === null && conversation.project_id === null` → badge「工作区对话」。
- `store/realtime.ts`：`removeProject` 的 `c.project_id === id` 比较对 null 天然安全。

## 5. CLI

- `conversation create`：`--project` 可选；不带 → body 不含 project_id。
- `conversation list`：PROJECT 列为 `-` 当 `ProjectID` 为 nil（结构体字段改 `*string`）。

## 6. 测试

- 迁移往返；trigger NULL 语义（Go 测试里直接 SQL 插入）。
- handler：CreateConversation 无 project → 201 + null；SendMessage 的 task cwd = workspace dir；ListConversations 过滤不含工作区对话。
- daemon：projectless task → MkdirAll + 简报 + 工具集（扩展源码不含 `name: 'create_issue'`）。
- 桌面端：NewConversationDialog 无 project 时可提交且 body `project_id: null`；ConversationList badge；ConversationView badge。
- CLI：create 无 --project。

## 7. 兼容与回滚

- 旧客户端（带 project_id）行为不变。
- daemon 旧版本遇到 `project_id` 为空的 ClaimedTask：会 `os.Stat` 失败 → agent_error（不会误跑）；回滚 daemon 前先回滚 server。
- 迁移 010 down 拒绝有工作区对话的库。
