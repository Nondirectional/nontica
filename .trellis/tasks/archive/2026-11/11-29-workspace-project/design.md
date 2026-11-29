# Design：workspace / project 两层实体

对应 PRD：`./prd.md`（W1–W9、R1–R20、AC1–AC11）

## 0. 设计原则

1. **workspace 是命名空间，不是安全边界**（W2）。所有人类侧读写都带 `workspace_id`，但 human token 仍为 server 级静态值；本设计不引入成员 / 邀请 / 按 workspace 的 token。
2. **cwd 是派生快照**（W5）。`task.cwd` / `issue.cwd` 列保留，值永远 = `project.root_path`，由 server 在插入时填充；请求体不再接受 `cwd`，带了就 400（静默忽略会让 CLI 用户误以为覆盖生效）。
3. **daemon 协议只加字段**：`ClaimedTask` 新增 `project_instruction` / `project_context_files`，已有字段语义不变。
4. **server 不隐式选择 workspace**（W7/W8）：请求缺 `workspace_id` 一律 400；「唯一 workspace 自动选用」只在 CLI 客户端侧实现。

## 1. 数据模型（migration `008_workspace_project`）

### 1.1 迁移策略

PRD W5 明确不做旧数据迁移（现有数据均为测试数据），且 `agent.workspace_id` / `task.project_id` / `issue.project_id` 需为 NOT NULL，无法在保留旧数据的前提下回填。因此 008 采用「先清空、再 ALTER」：

```sql
-- 顺序满足 FK 依赖
TRUNCATE task_message, task_supplement, task, issue, agent, agent_runtime;
-- agent_runtime 也清空：daemon 会在下次 heartbeat 时按 (daemon_id, provider) 重新 upsert。
```

down 迁移只做结构回滚（删表 / 删列 / 还原唯一索引），**不恢复数据**，并在文件头注明。

### 1.2 新表

```sql
CREATE TABLE workspace (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (name)
);

CREATE TABLE project (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    root_path TEXT NOT NULL,
    default_agent_id UUID,                 -- 无 FK：agent 可先于 project 被删（现有 DeleteAgent 语义保留）
    instruction TEXT NOT NULL DEFAULT '',
    context_files JSONB NOT NULL DEFAULT '[]',   -- 与 task.context_files 同形：[{path, content_base64}]
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, root_path)
);
CREATE INDEX idx_project_workspace ON project (workspace_id, created_at DESC);
```

`project.default_agent_id` **不加 FK**：沿用「task.agent_id 不加 FK」的项目约定，让历史记录在 agent 被删后仍可读；删除 agent 时在 service 层把引用它的 project 的 `default_agent_id` 置 NULL（见 §3.3）。

### 1.3 既有表变更

```sql
ALTER TABLE agent
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    DROP INDEX IF EXISTS agent_system_key_key;
CREATE UNIQUE INDEX agent_workspace_system_key
    ON agent (workspace_id, system_key) WHERE system_key IS NOT NULL;
CREATE INDEX idx_agent_workspace ON agent (workspace_id, created_at DESC);

ALTER TABLE task
    ADD COLUMN project_id UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    ADD CONSTRAINT task_workspace_project CHECK (false) NOT VALID;  -- 见下，改用触发器
ALTER TABLE issue
    ADD COLUMN project_id UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE;
```

**为什么 task / issue 同时带 `workspace_id` 和 `project_id`**：`project_id` 保证归属与级联；冗余的 `workspace_id` 让「按 workspace 过滤列表」不必 JOIN project，且 WS hub / Notifier 过滤只需读一行。一致性由 server 在插入时同时写入两者（同一事务读 project），并由 §1.4 的触发器兜底。

`issue.default_agent_id`：保留，语义改为「该 issue 的默认 agent；NULL = project.default_agent_id → workspace 的 Nino」。

### 1.4 一致性触发器

跨表约束（`task.workspace_id == project.workspace_id`）无法用 CHECK 表达，用 BEFORE INSERT OR UPDATE 触发器兜底（仅服务端写入，成本可忽略）：

```sql
CREATE OR REPLACE FUNCTION assert_task_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM project p WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id) THEN
        RAISE EXCEPTION 'task workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER task_project_workspace_check BEFORE INSERT OR UPDATE OF project_id, workspace_id ON task
    FOR EACH ROW EXECUTE FUNCTION assert_task_project_workspace();
-- issue 同样一个触发器
```

同理 `project.default_agent_id` 非空时必须属于同一 workspace（`agent.workspace_id = project.workspace_id`），也用触发器，避免 service 层遗漏（CLI / 测试直插）。

### 1.5 对 conversation 的预留

`11-29-agent-chat` 的 `conversation` 表将带 `project_id UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE` 与冗余 `workspace_id`，与 task / issue 完全同构。本任务**不建表**，但 §3.1 的路由前缀与 §3.6 的 hub 过滤都已按「所有实体都有 workspace_id」设计，届时无需改 hub / Notifier。

## 2. API 设计

### 2.1 路由总表（`cmd/server/main.go`）

| 方法 | 路径 | Handler | 备注 |
|---|---|---|---|
| GET | `/api/workspaces` | `ListWorkspaces` | 全量，按 name 排序 |
| POST | `/api/workspaces` | `CreateWorkspace` | `{name}` |
| GET | `/api/workspaces/{wid}` | `GetWorkspace` | |
| PATCH | `/api/workspaces/{wid}` | `UpdateWorkspace` | `{name}` |
| DELETE | `/api/workspaces/{wid}` | `DeleteWorkspace` | 活跃 task → 409 |
| — | `/api/workspaces/{wid}/...` | `r.Route` 子路由 | 以下全部挂在此下 |
| GET/POST | `/projects` | `ListProjects` / `CreateProject` | |
| GET/PATCH/DELETE | `/projects/{id}` | `Get/Update/DeleteProject` | |
| GET/POST | `/agents`，`POST /agents/nino` | 不变 | 需 `wid` 过滤 / 注入 |
| GET/PATCH/DELETE | `/agents/{id}` | 不变 | 校验 agent ∈ wid |
| GET | `/runtimes` | `ListRuntimes` | runtime 全局，挂在工作区下仅为路径一致（W3） |
| POST/GET | `/tasks` | 不变 | 创建需 `project_id` |
| GET | `/tasks/{id}` `/messages` `/cancel` `/steer` | 不变 | 校验 task ∈ wid |
| POST/GET | `/issues`，`/{id}`，`/{id}/runs` | 不变 | 校验 ∈ wid |
| GET | `/ws` | `UIWebSocket` | 改为 `/api/workspaces/{wid}/ws`，见 §3.6 |
| *移除* | `/api/agents`、`/api/tasks`、`/api/issues`、`/api/runtimes`、`/api/ws` | | 直接删，无兼容期（AC10） |

所有挂在 `{wid}` 下的 handler 通过 chi `r.Use(requireWorkspace)` 中间件：解析 `wid` 为 UUID（非法 → 400），`GetWorkspace` 不存在 → 404，并把 `*db.Workspace` 放进 `context`；子 handler 用 `h.workspaceFrom(ctx)` 取。

`/api/daemon/*` 完全不动（W3）。

### 2.2 请求 / 响应形状变化

- `CreateTaskRequest`：删除 `cwd`；新增 `project_id`（必填）。`agent_id` 可选。响应 `TaskResponse` 新增 `project_id`、`workspace_id`。
- `CreateIssueRequest`：删除 `cwd`；新增 `project_id`（必填）。`UpdateIssueRequest` 删除 `cwd`。
- `CreateIssueRunRequest`：删除 `cwd`（R12：cwd 只能来自 issue.project）。
- `AgentResponse` 新增 `workspace_id`。`ProjectResponse{id, workspace_id, name, root_path, default_agent_id, instruction, context_files, created_at, updated_at}`。`WorkspaceResponse{id, name, created_at, updated_at}`。
- 所有「创建」请求若 body 含 `cwd` 键 → 400 `cwd is derived from project; send project_id instead`。实现：请求结构体保留 `Cwd *string json:"cwd"` 仅用于报错。

### 2.3 agent 解析（R10 优先级）

```
resolveAgentForTask(ctx, wid, reqAgentID, project):
  if reqAgentID != ""   → 校验 agent存在 && agent.workspace_id == wid，否则 400
  elif project.default_agent_id.Valid → 用之
  else                  → bootstrapNino(wid)  (lazy-create，幂等)
```

`resolveAgent`（`internal/handler/task.go`）改为上述签名；`CreateIssue` 的 `default_agent_id` 解析同源（issue 上的 default_agent_id 为 NULL 时，运行期再走 project → Nino）。

### 2.4 错误码约定

| 场景 | 码 |
|---|---|
| `wid` 非 UUID | 400 `invalid workspace id` |
| workspace 不存在 | 404 `workspace not found` |
| 子资源不属于 wid | 404 `project not found`（不泄露存在性） |
| 删 workspace / project 时存在 queued/dispatched/running task | 409 `workspace has active tasks` / `project has active tasks` |
| 删 Nino | 409 `workspace agent cannot be deleted`（沿用现有文案） |
| `root_path` 非绝对 / 空 | 400 `root_path must be an absolute path` |
| 重复 `root_path`（同 workspace） | 409 `project root_path already exists` |
| `default_agent_id` 跨 workspace | 400 `default agent belongs to another workspace` |
| 重复 workspace name | 409 `workspace name already exists` |

## 3. 服务端实现

### 3.1 分层与文件

| 层 | 新增 / 变更 |
|---|---|
| `pkg/db/migrations/008_workspace_project.{up,down}.sql` | §1 |
| `pkg/db/queries/workspace.sql` | `ListWorkspaces`、`GetWorkspace`、`CreateWorkspace`、`UpdateWorkspace`(COALESCE)、`DeleteWorkspace`、`CountActiveTasksByWorkspace` |
| `pkg/db/queries/project.sql` | `ListProjects(wid)`、`GetProject`、`CreateProject`、`UpdateProject`(COALESCE + `clear_default_agent`)、`DeleteProject`、`CountActiveTasksByProject`、`ClearDefaultAgent(agent_id)` |
| `pkg/db/queries/agent.sql` | `ListAgents(wid)`、`GetAgent` 不变；`CreateAgent` 加 `workspace_id`；`GetAgentBySystemKey(wid, key)`；`CountActiveTasksByAgent` 不变 |
| `pkg/db/queries/task.sql` | `CreateTask` 加 `project_id, workspace_id`；`ListTasks(wid, project_id?)`；新增 `CountActiveTasksByProject/Workspace` |
| `pkg/db/queries/issue.sql` | `CreateIssue` 加 `project_id, workspace_id`；`ListIssues(wid)`；`UpdateIssue` 去掉 cwd |
| `internal/protocol/messages.go` | `ClaimedTask` 加 `ProjectInstruction string`、`ProjectContextFiles []TaskContextFile` |
| `internal/handler/workspace.go`（新） | CRUD + `requireWorkspace` 中间件 |
| `internal/handler/project.go`（新） | CRUD |
| `internal/handler/handler.go` | `Handler` 不变；`newTaskResponse/newAgentResponse/newIssueResponse` 加字段；`newProjectResponse/newWorkspaceResponse` |
| `internal/handler/task.go`、`issue.go`、`agent.go` | 改用 `resolveAgentForTask`，插入前读 project 填 cwd / wid |
| `internal/handler/daemon.go` | `buildClaimedTasks` 填 `ProjectInstruction` / `ProjectContextFiles`（按 project_id 批量查） |
| `internal/handler/notifier.go` | 见 §3.6 |
| `internal/uiws/hub.go` | 见 §3.6 |
| `cmd/server/main.go` | 路由表 |

### 3.2 事务边界

- `CreateTask` / `CreateIssue`：**单事务** `BEGIN; SELECT project FOR SHARE; (bootstrap nino if needed); INSERT task; COMMIT`。`FOR SHARE` 防止 project 在插入与提交之间被删；project 删除走 `CountActiveTasks` 检查 + `DELETE ... RETURNING`，与 `FOR SHARE` 互斥。
- `DeleteWorkspace`：`BEGIN; SELECT ... FOR UPDATE; CHECK no active tasks (join task.workspace_id); DELETE workspace; COMMIT`——级联由 FK `ON DELETE CASCADE` 完成（workspace→project→task→task_message/task_supplement；workspace→agent）。事务成功后再广播 `ui:workspace_deleted` + 对受影响 task 发 `ui:task`（status 不再变，只发 deleted）。
- `DeleteProject`：同上。
- sqlc 目前无显式 tx 封装；用 `db.WithTx(ctx, fn)`（sqlc 生成的 `Queries.WithTx`）。

### 3.3 删除 agent 的副作用

`DeleteAgent` 在事务内先 `UPDATE project SET default_agent_id = NULL WHERE default_agent_id = $1 AND workspace_id = $2`（新查询 `ClearDefaultAgent`），再 `DELETE agent`。Nino（`system_key != NULL`）照旧拒绝。

### 3.4 指令叠加顺序（R13）

daemon `writePromptFiles`（`internal/daemon/prompt_files.go:28`）产出的 `--append-system-prompt` 文件顺序即 pi 的拼接顺序，后者在前者之后追加：

| 序 | 文件 | 来源 | 现状 |
|---|---|---|---|
| 1 | `brief.md` | task prompt + context 文件清单 | 已有 |
| 2 | `agent-instruction.md` | `agent.instruction` | 已有 |
| 3 | `project-instruction.md`（新） | `project.instruction`，非空才写 | **新增** |

pi 对多个 `--append-system-prompt` 的语义是「依次拼接到 system prompt 末尾」，因此越靠后越接近用户消息、优先级越高（模型以更靠后的指令为准）。为了让 **project 覆盖 agent**（项目级比 agent 默认更具体），顺序必须是 agent → project。brief 保持第一（它同时是「任务说明」，由用户 prompt 直接可见，不参与覆盖语义）。

`taskContextFilesSection` 清单同时列出项目级与任务级文件，并标注来源：

```
## Context files
The following reference files were attached ... (existing text)
- /repo/.nontica/context/docs/arch.md        (project)
- /repo/.nontica/context/specs/feature.md    (task)
```

### 3.5 context 文件合并（R14）

`writeContextFiles(logger, workDir, files)`（`internal/daemon/context_files.go:26`）先清空 `<cwd>/.nontica/context/` 再写入。改为：

```
merged := mergeContextFiles(task.ProjectContextFiles, task.ContextFiles)
// 按 Path 去重，后者（任务级）覆盖前者（项目级）；保持「项目级在前」的稳定顺序
```

路径校验规则不变（不得逃逸 `contextDirName`、不得绝对路径）。限制在 **server 端**校验：project 级 ≤ 20 个 / 单个 ≤ 1 MiB / 合计 ≤ 8 MiB（与任务级现有 `validateContextFiles` 同一函数）；合并后总数不做二次限制（两级各自受控）。

### 3.6 WS 推送的 workspace 过滤（R5）

现状：`internal/uiws/hub.go`「every UI sees every task」，`Notifier` 广播到所有 client。改为：

1. `HandleWebSocket` 从 URL path 取 `wid`（chi route param 通过 `r.Context()` 的 ` chi.URLParam` 或 `requireWorkspace` 中间件注入），`client.workspaceID`。
2. `SnapshotFunc` 签名改为 `func(ctx, workspaceID uuid) ([]byte, error)`；`buildSnapshot` 只列该 wid 的 tasks / agents / issues（runtimes 全局不变）。
3. `Broadcast(msg)` 改为 `BroadcastToWorkspace(wid, msg)`；`Notifier` 每个方法在查询实体时已经持有 `workspace_id`（task / issue / agent 行上都有），直接传入。`NotifyRuntimeUpserted` 仍全局广播。
4. `ui:subscribe`：`SubscribeHandler` 签名加 `workspaceID`，`handleUISubscribe` 校验 `task.workspace_id == wid`，否则返回空（不泄露）。
5. 新增事件 `ui:workspace`（upsert）、`ui:workspace_deleted`、`ui:project`、`ui:project_deleted`：**这四个事件全局广播**（workspace 列表本身是跨 workspace 的元数据，切换器需要实时看到新建 / 删除），桌面端据此刷新切换器。

### 3.7 ClaimedTask 构造（`internal/handler/daemon.go:322 buildClaimedTasks`）

按本次 claim 的 tasks 收集 `project_id` 去重，一次 `ListProjectsByIDs`，填 `ProjectInstruction` 与 `ProjectContextFiles`（反序列化 JSONB）。旧 daemon 忽略新字段（JSON 向后兼容）。

## 4. Daemon

- `protocol.ClaimedTask` 新字段，`prompt_files.go` / `context_files.go` 按 §3.4 / §3.5 改。
- **不改**：claim 协议、状态机、outbox、pi 启动参数、session 路径（仍 `~/.nontica/pi-sessions/<task-id>.jsonl`）。
- cwd 缺失（W6）：目录不存在时 pi 启动失败 → 现有 `agent_error` 路径（`internal/daemon/daemon.go:610-615` 只处理空 cwd；目录不存在由 `os.StartProcess` 的 `Dir` 报错，已被 `Execute` 返回的 error 覆盖）。补一条更友好的错误：在 `handleTask` 开头 `os.Stat(workDir)`，不存在则 fail 并写 `project root_path does not exist on this runtime: <path>`。

## 5. 桌面端

### 5.1 状态

`realtime.ts` 新增：`workspaces: Workspace[]`、`currentWorkspaceId: string | null`（持久化 `localStorage['nontica.workspace_id']`）、`projects: Project[]`、`AppView` 加 `'projects'`。`applySnapshot` 接受 `{workspace_id, tasks, agents, issues, runtimes}`，若 `workspace_id !== current` 则丢弃（切换瞬间的旧帧）。切换 workspace 时：更新 `currentWorkspaceId` → 关闭旧 WS → 新建 `RealtimeClient(wsUrlFor(wid))` → `applySnapshot` → 清空 `messagesByTask` / `selectedTaskId`。

### 5.2 组件

| 组件 | 说明 |
|---|---|
| `components/shell/WorkspaceSwitcher.tsx`（新） | 顶栏下拉：列表、切换、「新建 workspace…」；空列表时渲染 `OnboardingPage` |
| `features/workspace/OnboardingPage.tsx`（新） | 「创建你的第一个 workspace」：输入 name → `createWorkspace` → 自动切换 |
| `features/projects/ProjectList.tsx` / `ProjectDialog.tsx`（新） | AppRail 新入口「项目」；对话框含 name / root_path / default_agent 选择 / instruction textarea / context 文件选择（复用 `ContextFilePicker`） |
| `features/tasks/CreateTaskDialog.tsx`、`features/issues/CreateIssueDialog.tsx` | `cwd` 输入框 → `ProjectSelect`（必填）；agent 下拉只列当前 workspace 的 agent |
| `TaskDetail.tsx` / `IssueDetail.tsx` | MetaRows 增加「项目」 |
| `api/client.ts` | `HumanApi` 增加 `workspaceId` 字段；所有路径带 `/workspaces/${wid}` 前缀（`p()` 辅助函数）；新增 workspace / project CRUD 方法 |
| `shared/protocol.ts` | `Workspace`、`Project` 类型；`Task.workspace_id/project_id`；新事件联合 |

server 为本地时（`supervisor.ts` 启动的 server）在「新建项目」对话框对 `root_path` 做 `fs.existsSync` 提示（Electron main 通过 IPC 暴露 `pathExists`），非本地 server 不提示（W6）。

## 6. CLI（`cmd/nontica`）

- 全局 flag `--workspace <id|name>`，env `NONTICA_WORKSPACE`；解析顺序：flag > env > （server 恰有 1 个 workspace 时自动选用）> 报错并列出候选。
- `resolveWorkspace(ctx, ref)`：是 UUID 则 `GET /workspaces/{id}`，否则 `GET /workspaces` 按名称匹配。
- 新子命令：`workspace list|create|delete`、`project list|create|update|delete`（`project create --name --root-path [--default-agent] [--instruction-file]`）。
- `task create --project <id|name|root_path>`（必填），移除 `--cwd`；`issue create` 同理；`issue run` 不再接受 `--cwd`。
- 其余子命令（`task list|get|cancel|steer`、`issue list|get`、`agent *`）透传 `--workspace`。

## 7. 测试策略

| 范围 | 测试 |
|---|---|
| migration | `make migrate-down && make migrate` 往返；008 up 后在空库上 001–007 + 008 可顺序执行 |
| handler | `workspace_test.go`（CRUD、409 活跃任务、级联后 task_message 无残留）、`project_test.go`（root_path 校验、409 重复、400 跨 workspace agent）、`task_test.go` 扩（派生 cwd / agent 优先级 / 404 跨 wid）、`issue_test.go` 扩、`ui_ws_test.go` 扩（A 的事件不到 B 的订阅者；subscribe 跨 wid 返回空） |
| daemon | `prompt_files_test.go`（三文件顺序）、`context_files_test.go`（合并覆盖）、`daemon_test.go`（cwd 不存在的失败文案） |
| 桌面端 | vitest：`WorkspaceSwitcher`、`OnboardingPage`、`ProjectDialog`、`realtime.test.ts`（snapshot 过滤 / 切换清理）、`CreateTaskDialog`（ProjectSelect 必填） |
| CLI | `cmd/nontica` 的 flag 解析与 workspace 自动选择 |

全部 Go 测试 `-race`；DB 测试沿用 `DATABASE_URL` 缺失即 skip。

## 8. 发布 / 回滚

- 无兼容期：server / desktop / CLI 同一 commit 发布；`README.md` 的 API、CLI、`.nontica` 目录说明同步。
- 回滚 = `make migrate-down`（008 down 只回滚结构）+ 回退二进制；数据已清空，无需恢复。
- daemon 与 server 版本不一致时：旧 daemon 忽略 `project_*` 字段，仅丢失项目级注入，不影响任务执行。
