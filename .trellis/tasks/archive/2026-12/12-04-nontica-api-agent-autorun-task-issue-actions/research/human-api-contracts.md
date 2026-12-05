Trellis SessionStart 上下文已加载 ✓（当前无活动任务，本轮为只读调研，未创建 Trellis 任务）

调研完成。以下是 nontica server human API 的完整 HTTP 契约报告，全部结论附 `file:line`。

---

# nontica human API 契约报告（为 nontica_api 新增 7 个 action 准备）

## 1. 路由注册总表

路由装配函数：`cmd/server/main.go:108 func router(h *handler.Handler, cfg config.Config) http.Handler`（chi）。human 组在 `cmd/server/main.go:135`，中间件 `r.Use(appmw.HumanCORS(), appmw.HumanAuth(cfg.HumanToken))` 在 `:144`，workspace 子路由 `r.Route("/api/workspaces/{workspace_id}", …)` 在 `:157`，其内 `r.Use(h.RequireWorkspace)` 在 `:158`。

| method + path | handler | 行号 |
|---|---|---|
| `GET /api/workspaces` | ListWorkspaces | cmd/server/main.go:151 |
| `POST /api/workspaces` | CreateWorkspace | :152 |
| `GET /api/workspaces/{wid}/` | GetWorkspaceHandler | :160 |
| `PATCH /api/workspaces/{wid}/` | UpdateWorkspace | :161 |
| `DELETE /api/workspaces/{wid}/` | DeleteWorkspace | :162 |
| `GET/POST /api/workspaces/{wid}/projects`，`GET/PATCH/DELETE …/projects/{id}` | List/Create/Get/Update/DeleteProject | :165-169 |
| **`POST /api/workspaces/{wid}/agents`** | **CreateAgent** | **:173** |
| `POST /api/workspaces/{wid}/agents/nino` | BootstrapNino | :174 |
| **`PATCH /api/workspaces/{wid}/agents/{id}`** | **UpdateAgent** | **:175** |
| **`DELETE /api/workspaces/{wid}/agents/{id}`** | **DeleteAgent** | **:176** |
| **`GET /api/workspaces/{wid}/agents`** | **ListAgents** | **:177** |
| `GET /api/workspaces/{wid}/runtimes` | ListRuntimes | :182 |
| `POST /api/workspaces/{wid}/tasks` | CreateTask | :185 |
| **`GET /api/workspaces/{wid}/tasks`** | **ListTasks** | **:186** |
| **`GET /api/workspaces/{wid}/tasks/{id}`** | **GetTask** | **:187** |
| `DELETE /api/workspaces/{wid}/tasks/{id}`（= 归档） | ArchiveTask | :188 |
| `POST /api/workspaces/{wid}/tasks/{id}/restore` | RestoreTask | :189 |
| `GET /api/workspaces/{wid}/tasks/{id}/messages` | ListTaskMessages | :190 |
| `POST /api/workspaces/{wid}/tasks/{id}/cancel` | CancelTask | :191 |
| `POST /api/workspaces/{wid}/tasks/{id}/steer` | SteerTask | :192 |
| `POST /api/workspaces/{wid}/issues` | CreateIssue | :195 |
| **`GET /api/workspaces/{wid}/issues`** | **ListIssues** | **:196** |
| **`GET /api/workspaces/{wid}/issues/{id}`** | **GetIssue** | **:197** |
| **`PATCH /api/workspaces/{wid}/issues/{id}`** | **UpdateIssue** | **:198** |
| `DELETE /api/workspaces/{wid}/issues/{id}` | DeleteIssue | :199 |
| `POST /api/workspaces/{wid}/issues/{id}/runs` | CreateIssueRun（404 墓碑） | :202 |
| `POST /api/workspaces/{wid}/issues/{id}/comments` | CreateComment | :203 |
| `GET /api/workspaces/{wid}/issues/{id}/comments` | ListIssueComments | :204 |
| conversations 一组 | :209-216 | |

对 7 个新 action 的关键确认：

- **agents 确实在 `/api/workspaces/{wid}/agents` 下**，且**没有 `GET /agents/{id}` 单条端点**——取单个 agent 只能靠 `list_agents` 后客户端过滤。
- **`GET /tasks/{id}` 的精确路径 = `GET /api/workspaces/{workspace_id}/tasks/{id}`**（main.go:187）。**顶层 `/api/tasks/*` 已被移除**，命中 404 墓碑：`not found; tasks, issues, agents and runtimes live under /api/workspaces/{workspace_id}`（cmd/server/main.go:224-230，前缀列表 `{"tasks","issues","agents","runtimes","ws"}`）。
- issues 的 list / get / patch = `GET /issues`、`GET /issues/{id}`、`PATCH /issues/{id}`（:196-198）。
- **ListIssues 没有 `?project_id=` 过滤参数**，只有 `status` / `limit` / `offset`（internal/handler/issue.go:206-252；sqlc 参数结构 `ListIssuesParams{WorkspaceID, Status, Off, Lim}` 见 pkg/db/generated/issue.sql.go:248-253）。详见 §4。

错误响应统一形状：`{"error":"<文案>"}` —— `internal/handler/handler.go:91 func writeError(w http.ResponseWriter, status int, message string)` → `writeJSON(w, status, map[string]string{"error": message})`。

---

## 2. Agent 端点细节

### 2.1 `createAgentRequest`（internal/handler/agent.go:19-50，全部非指针，缺省即零值）

| json key | Go 类型 | 说明 / 行号 |
|---|---|---|
| `name` | string | TrimSpace 后空 → 400 `name is required`（:64-67）；**无唯一约束**（唯一索引只在 `system_key`，pkg/db/migrations/007_agent_system_key.up.sql:16-17） |
| `model` | string | 空串 → 列存 NULL（:91） |
| `thinking_level` | string | 空串 → NULL（:92） |
| `runtime_id` | string | 空 → 见 2.5；非空必须是 UUID，否则 400 `runtime_id must be a UUID`（:105） |
| `max_concurrent_tasks` | int | `<0` → 400 `max_concurrent_tasks must not be negative`（:69-71）；`==0` → 归一为 `1`（:82-84） |
| `instruction` | string | 空串 → NULL（:93） |
| `skills` | []string | ≤20 条，每条必须绝对路径，否则 400 `skills[%d] must be an absolute path on the runtime: %q`（:402-415，`maxAgentSkills = 20` :418）；空 → 存 JSON `[]` |
| `mcp` | []protocol.MCPServerConfig | ≤20 条、name 不可重复（:445-457，`maxAgentMCPServers = 20` :462）；结构见 internal/protocol/messages.go:250+（name/transport/command/args/env/cwd/url/headers/exposure/timeout） |
| `mcp_enabled` | bool | 默认 false |
| `mcp_inherit_pi` | bool | 默认 false |
| `extensions_inherit_pi` | bool | 默认 false |
| `followup_suggestions` | bool | 默认 false |

注意：`provider` 由服务端硬编码为 `"pi"`（agent.go:90），不可从请求传入；`system_key` 也不在请求里。

响应：**201** + `agentResponse`（agent.go:128-129），并推送 `NotifyAgentUpserted`。

### 2.2 `updateAgentRequest`（internal/handler/agent.go:133-156，**全字段指针**）

```go
Name               *string `json:"name"`
Model              *string `json:"model"`
ThinkingLevel      *string `json:"thinking_level"`
RuntimeID          *string `json:"runtime_id"`
MaxConcurrentTasks *int32  `json:"max_concurrent_tasks"`
Instruction        *string `json:"instruction"`
Skills             *[]string `json:"skills"`
MCPServers         *[]protocol.MCPServerConfig `json:"mcp"`
MCPEnabled         *bool `json:"mcp_enabled"`
MCPInheritPi       *bool `json:"mcp_inherit_pi"`
ExtensionsInheritPi *bool `json:"extensions_inherit_pi"`
FollowupSuggestions *bool `json:"followup_suggestions"`
```

PATCH 语义（`updateAgentParams`，agent.go:164-232）：

- **nil = 不动该列**（注释 :158-163 明确说明）。
- **`nullableText`（agent.go:254-260）：空串不是写 `''`，而是置 clear 标志 → 列变 NULL**。适用字段：**`model`（:175-177）、`thinking_level`（:178-180）、`instruction`（:181-183）**。
- **`name`**：非 nil 时 TrimSpace，空 → 400 **`name must not be empty`**（:167-170）。
- **`max_concurrent_tasks`**：`< 1` → 400 **`max_concurrent_tasks must be at least 1`**（:184-186）。注意与 create 不同（create 允许 0 并归一为 1）。
- **`runtime_id`**：`""` → `params.UnsetRuntime = true` 并**立即 return**（:220-225，runtime_id 是最后一个分支所以无副作用）；非空必须 UUID，否则 `runtime_id must be a UUID`（:227）。
- **`skills` / `mcp`**：键存在即整体替换（`SetSkills` / `SetMcp`，:190-201），空数组 = 清空。
- **四个 bool**：键存在即覆盖（:202-212）。

额外约束：

- 工作区 agent（`system_key` 非空，即 nino）**不可改名**：400 `the workspace agent cannot be renamed`（agent.go:312-315）。
- **model 校验**：只在 model 或 runtime 变化时执行 `validateAgentModel`（agent.go:334-364）；runtime 未绑定或无 models 列表时是 no-op（agent.go:238-249，错误文案 `model must be one of the runtime's available models` :248）。
- 响应 **200** + `agentResponse`（:374-376）；`pgx.ErrNoRows` → 404 `agent not found`（:369-371）。

### 2.3 `agentResponse`（internal/handler/handler.go:214-246，构造器 :281-302）

| json key | 类型 | 是否 omitempty | 行号 |
|---|---|---|---|
| `id` | string | 否 | :215 |
| `workspace_id` | string | 否 | :217 |
| `name` | string | 否 | :218 |
| `system_key` | string | **是**（用户 agent 缺席） | :221 |
| `provider` | string | 否（恒 `"pi"`） | :222 |
| **`model`** | ***string*** | **是 → NULL 时字段缺席** | :223 |
| **`thinking_level`** | ***string*** | **是** | :224 |
| **`runtime_id`** | ***string*** | **是** | :225 |
| `max_concurrent_tasks` | int32 | 否 | :226 |
| **`instruction`** | ***string*** | **是**；且 `instructionPtr`（handler.go:180-184）**把 NULL 和空串都当"无指令"** | :227 |
| `skills` | []string | 否（无则 `[]`） | :229 |
| `mcp` | []MCPServerConfig | 否（无则 `[]`） | :231 |
| `mcp_enabled` | bool | 否 | :233 |
| `mcp_inherit_pi` | bool | 否 | :236 |
| `extensions_inherit_pi` | bool | 否 | :240 |
| `followup_suggestions` | bool | 否 | :243 |
| `created_at` / `updated_at` | string | 否，RFC3339Nano UTC（`timestamp` handler.go:187-192） | :244-245 |

→ **JS 侧务必用 `agent.model ?? '（未设置）'` 之类兜底**：字段缺席与显式 null 都不会出现，只有"键不存在"。

### 2.4 `ListAgents`（internal/handler/agent.go:381-396）

- 请求：**无任何查询参数**（`h.DB.ListAgents(r.Context(), ws.ID)`，:392；生成代码签名 `func (q *Queries) ListAgents(ctx, workspaceID pgtype.UUID)`，pkg/db/generated/agent.sql.go:223）。
- 响应：**`{"agents":[agentResponse, …]}`**（:395 `writeJSON(w, 200, map[string]any{"agents": out})`），`out` 预分配且**永不返回 null**（:390 `make([]agentResponse, 0, len(agents))`）。
- **无分页**。排序由 SQL 决定：`ORDER BY (system_key IS NULL), created_at DESC`（pkg/db/queries/agent.sql:21-26）→ **工作区 agent（nino）恒排第一，其后用户 agent 按创建时间倒序**。

### 2.5 `DeleteAgent`（internal/handler/agent_delete.go:27-87）

四条前置检查，顺序固定：

1. 工作区 agent → **409 `workspace agent cannot be deleted`**（:41-44）
2. 有未归档对话 → **409 `agent has %d conversation(s); archive them first`**（:50；计数 SQL `SELECT count(*) FROM conversation WHERE agent_id=@agent_id AND archived_at IS NULL`，pkg/db/queries/conversation.sql:76-79）
3. 有活跃任务 → **409 `agent has %d active task(s); cancel or wait for them first`**（:59；"活跃" = `status IN ('queued','dispatched','running')`，pkg/db/queries/agent.sql:57-63）
4. 通过后：**单事务**内先 `ClearDefaultAgent`（清同工作区内所有 project 的 default_agent_id，:70-77）再 `DeleteAgent`（:78），**响应 204 无 body**（:84），并 `NotifyAgentDeleted`（:83）。

**创建时省略 `runtime_id` 的行为**：`params.RuntimeID` 保持零值 `pgtype.UUID{}` → INSERT 写 NULL（列注释 `-- bound runtime; NULL = any online runtime`，pkg/db/migrations/001_init.up.sql:19）。对派发的影响在 `ClaimNextTask`：**`AND (a.runtime_id IS NULL OR a.runtime_id = @runtime_id::uuid)`，注释 "An unbound agent may run on any online runtime"**（pkg/db/queries/task.sql:84-86）→ 未绑定 runtime 的 agent 可以在任意在线 runtime 上被领取。副作用：create 时若不传 runtime_id，**model 校验被整体跳过**（校验块在 `if req.RuntimeID != ""` 内部，agent.go:104-124）。

---

## 3. Task 端点细节

### 3.1 `taskResponse`（internal/handler/handler.go:341-384，构造器 :386-433）

| json key | 类型 | omitempty | 行号 |
|---|---|---|---|
| `id`, `agent_id` | string | 否 | :342-343 |
| `workspace_id` | string | 否 | :349 |
| `project_id` | *string | **无 omitempty** → 恒存在，可能 `null` | :350 |
| `runtime_id` | *string | 是 | :351 |
| `source` | string | 否（`api`/`cli`/`auto`） | :352 |
| `status` | string | 否 | :353 |
| `priority` | int32 | 否 | :354 |
| `prompt` | string | 否 | :355 |
| `cwd` | string | 否 | :356 |
| `model`, `thinking_level` | *string | 是 | :357-358 |
| `session_id`, `work_dir` | *string | 是 | :359-360 |
| `attempt`, `max_attempts` | int32 | 否 | :361-362 |
| `parent_task_id` | *string | 是 | :363 |
| `issue_id` | *string | 是 | :364 |
| `conversation_id` | *string | 是 | :367 |
| `trigger_comment_id` | *string | 是 | :371 |
| `coalesced_comment_ids` | []string | 是（空则缺席） | :372 |
| `failure_reason` | *string | 是 | :373 |
| `context_files` | []{path,size} | 是（空则缺席） | :374 |
| **`result`** | **json.RawMessage** | **是（无 result 时缺席）** | **:375** |
| `error` | *string | 是 | :376 |
| `created_at` | string | 否 | :377 |
| `dispatched_at`/`started_at`/`completed_at`/`cancel_requested_at`/`archived_at` | *string | 是 | :378-383 |
| `archived` | bool | 否（= `archived_at` 有效） | :382 |

### 3.2 `result` 是原样透传的 JSONB

`newTaskResponse` 里 `if len(t.Result) > 0 { resp.Result = json.RawMessage(t.Result) }`（handler.go:424-426）——**不做任何结构转换**。写入侧形状固定为 `protocol.TaskResult`（internal/protocol/messages.go:425-431）：

```go
type TaskResult struct {
	Output    string           `json:"output,omitempty"`
	SessionID string           `json:"session_id,omitempty"`
	WorkDir   string           `json:"work_dir,omitempty"`
	Usage     []TaskUsageEntry `json:"usage,omitempty"`
}
```

`TaskUsageEntry{model,omitempty, input, output, cache_read, cache_write}`（messages.go:417-423）。

**`result.output` 的典型内容 = 该 run 的最终回复全文**：pi 适配器把所有 assistant 文本增量累积进 `strings.Builder`（internal/agent/pi.go:415、494-495、621-622），封进 `Result.Output`（pi.go:760），daemon 原样上报（internal/daemon/daemon.go:1265-1271），server 只去掉 `\x00` 后 JSONB 落库（`sanitizeText`，internal/handler/daemon.go:841-843 + :589-594）。**无长度截断**（截断只作用于逐条 tool_result 的预览，daemon.go:1077-1080）。

### 3.3 更轻量的"拿最终消息"途径

- `GET /tasks/{id}/messages`（handler/task.go:353-392）：**唯一查询参数 `after_seq`**（非负整数，错误文案 `after_seq must be a non-negative integer` :370），**没有 limit**，SQL `WHERE task_id=@task_id AND seq>@after_seq ORDER BY seq ASC`（pkg/db/queries/task_message.sql:52-55）→ 返回整条 transcript，**比 result 重得多**，不适合"只要最终结果"。
- **推荐**：`GET /tasks/{id}` 读 `result.output`；对 issue run，等价且带上下文的是 issue comment 里的 `run_result`——`GET /issues/{id}/comments` 中 `type:"run_result"` 那条的 `body` 就是 `result.output`（`taskResultOutput` 直接取 `result.output`，internal/service/comment.go:101-113；runCommentBody :77-99）。唯一索引保证每个 terminal run 恰好一条 run_result（pkg/db/migrations/015_issue_thread.up.sql:20-22）。

### 3.4 任务列表过滤能力（"查某 issue 的最新 run"）

`GET /api/workspaces/{wid}/tasks`（handler/task.go:233-311）支持：

| 参数 | 语义 | 行号 |
|---|---|---|
| `include_conversations` | 默认 **隐藏**对话轮次（`truthyParam` 认可 `1/true/yes/on`，其它为假，conversation.go:117-123） | :239-241 |
| `archived` | 三态，`parseTriStateBool`（handler.go:141-156），非法 → 400 `archived must be 1 or 0`（:243） | :242-247 |
| `status` | 合法值 `queued/dispatched/running/completed/failed/cancelled`（task.go:19-26），否则 400 `unknown status` | :249-253 |
| `agent_id` / `issue_id` / `project_id` | 必须 UUID，否则 400 `<name> must be a UUID` | :254-275 |
| `limit` | 默认 **100**，上限 **500**（超过则夹到 500），非正整数 → 400 `limit must be a positive integer` | :276-286 |
| `offset` | 默认 0，负数 → 400 `offset must be a non-negative integer` | :287-296 |

→ **`?issue_id=<uuid>` 可用，且这就是"查某 issue 的 run 列表"的最轻量方式**：配合 `limit=1` 即得最新一条（排序 `ORDER BY CASE WHEN archived IS TRUE THEN archived_at END DESC NULLS LAST, created_at DESC`，pkg/db/queries/task.sql:42-43，非归档查询等价于 `created_at DESC`）。响应 `{"tasks":[taskResponse,…]}`（task.go:309）。
（`conversation_id` **不是**列表过滤参数——`ListTasksParams` 里没有该字段，pkg/db/generated/task.sql.go:939-949。）

另注：`GetIssue` 已经内嵌 `runs`（见 §4.3），查单个 issue 的所有 run 用它更省一次往返。

`GetTask`（task.go:332-350）：404 文案 `task not found`（loadTaskInWorkspace :325），成功 200 + 单个 `taskResponse`。

---

## 4. Issue 端点细节

### 4.1 `issueResponse`（internal/handler/issue.go:34-48，构造器 :50-67）

| json key | 类型 | omitempty | 行号 |
|---|---|---|---|
| `id` | string | 否 | :35 |
| `workspace_id` | string | 否 | :36 |
| **`project_id`** | **string（非指针，恒有值）** | 否 | :37 |
| `title` | string | 否 | :38 |
| `description` | string | 否（可为 `""`） | :39 |
| `status` | string | 否 | :40 |
| `default_agent_id` | *string | **是** | :41 |
| `cwd` | string | 否 | :42 |
| `context_files` | []{path,size} | **是**（无文件时整键缺席，:59-61 注释） | :43-44 |
| `auto_run` | bool | 否 | :46 |
| `created_at` / `updated_at` | string | 否 | :47-48 |

（`project_id` NOT NULL：pkg/db/migrations/008_workspace_project.up.sql:76-78。）

### 4.2 `updateIssueRequest`（internal/handler/issue.go:82-92）与清除语义

```go
Title          *string `json:"title"`
Description    *string `json:"description"`
DefaultAgentID *string `json:"default_agent_id"`
Cwd            *string `json:"cwd"`     // 出现即 400
Status         *string `json:"status"`
AutoRun        *bool   `json:"auto_run"`
```

- **`cwd` 键存在即 400**，文案 `cwd is derived from project; send project_id instead`（常量 `cwdIsDerived`，internal/handler/task.go:46；使用点 issue.go:327-330）。
- **`title`**：TrimSpace 后空 → 400 **`title must not be empty`**（issue.go:339-343）。
- **`description`**：**空串 = 清除**（`params.ClearDescription = *req.Description == ""`，issue.go:351-352）；SQL 侧 `CASE WHEN clear_description THEN '' ELSE COALESCE(...) END`（pkg/db/queries/issue.sql:51-52）。同时同步首条 member comment（`syncFirstComment`，issue.go:434-472）：清除时把 comment body 置空（行保留以维持时间线顺序），无首条 comment 时补一条 `dispatch=none` 的。
- **`default_agent_id`**：**空串 = unset**（`UnsetDefaultAgent`，issue.go:363-373；SQL `CASE WHEN unset_default_agent THEN NULL …` issue.sql:53）；非空要经 `workspaceAgentID` 校验（见 §5.4）。
- **`status`**：走 `service.CanTransitionIssue`，非法迁移 → **409 `cannot move issue from %s to %s`**（issue.go:376-379）。白名单（internal/service/issue.go:49-56）：`in_review→{done,open,cancelled}`、`done→{open}`、`in_progress→{open,cancelled}`、`open→{cancelled}`、`cancelled→{open}`。另有两条"有活跃 run 就拒绝"：`to==cancelled` 一律查（:383-394）、`in_progress→open` 也查（:400-409），均为 409 **`issue has active runs`**。
- **`auto_run`**：`*bool`，缺省不动，`true/false` 直接覆盖（issue.go:413-415）。
- **`context_files` 不在 PATCH 里**（createIssueRequest 才有，issue.go:78）。
- 响应 200 + `issueResponse`（:428）；并发删除 → 404 `issue not found`（:418-421）。

### 4.3 `GetIssue`（issue.go:272-313）

响应是匿名结构体（:305-311）：**`issueResponse` 内嵌 + `runs: []taskResponse` + `comments: []commentResponse`**。
- `runs` = `ListTasksByIssue`，**`ORDER BY created_at ASC, id ASC`（最旧在前，pkg/db/queries/issue.sql:68-69）**；
- `comments` 用 `Lim: maxCommentLimit`（=1000，internal/handler/comment.go:86），SQL `ORDER BY created_at ASC, id ASC`（pkg/db/queries/issue_comment.sql:18-22）。
- `commentResponse`（comment.go:36-52）：`id, issue_id, author_type, type, body, agent_id?, source_task_id?, trigger_task_id?, dispatch, parent_id?, created_at, run?`；**`run` 是完整 `taskResponse`**，仅在创建评论时回填（comment.go:187-189），列表里读历史 run 时不会带 `run`。

### 4.4 `ListIssues` 查询参数全集（issue.go:206-252）

- **只有 `status` / `limit` / `offset` 三个**。
- `status` 合法值 = `validIssueStatuses`（issue.go:25-32）：`open` / `in_progress` / `in_review` / `done` / `cancelled`（常量来自 internal/service/issue.go:41-45）；非法 → 400 `unknown status`。
- `limit` 默认 **100**、上限 **500**；`offset` 默认 0（:219、:225-236）。
- 排序 `ORDER BY updated_at DESC LIMIT @lim OFFSET @off`（pkg/db/queries/issue.sql:37-43）。
- 响应 `{"issues":[issueResponse,…]}`（issue.go:251），同样保证非 null 切片（:245）。
- **确认不支持 project 过滤**：`ListIssuesParams` 只有 `WorkspaceID/Status/Off/Lim`（pkg/db/generated/issue.sql.go:248-253）。
- **客户端能否自行按 project 过滤：可以**。`issueResponse.project_id` 恒存在（§4.1），且当前 run 的 project 就来自环境变量 `NONTICA_PROJECT_ID`（internal/daemon/daemon.go:771）。建议做法：`list_issues` 用 `?limit=500`（或分页），JS 侧 `res.issues.filter(i => i.project_id === projectId)`；空结果文案要区分"本工作区没有 issue"与"本 project 没有 issue"。
- `DeleteIssue` 的 409 文案：`issue has %d active run(s); cancel or wait for them first`（issue.go:474-490）。
- `CreateIssue`（issue.go:99+）：`title` 空 → 400 `title is required`（:115），`project_id` 空 → `project_id is required`（:119）、非 UUID → `project_id must be a UUID`（:124），`cwd` 键 → 400 cwdIsDerived（:105），project 不存在或跨工作区 → **404 `project not found`**（:145-148）。

---

## 5. 鉴权与 workspace 作用域

1. **中间件名：`middleware.HumanAuth(token string) func(http.Handler) http.Handler`**（internal/middleware/human_auth.go:13-30），挂在 human 组上（cmd/server/main.go:144）。逻辑：配置 token 为空 → **直接放行**（本地回环开发）；否则常量时间比较 `Authorization: Bearer <token>`，失败 → 401 + `{"error":"unauthorized"}`（:24-28）。WebSocket 另有 `HumanAuthWS`（human_auth_ws.go:15-38，允许 `?token=`）。
2. **token 是服务器级静态值，不绑定任何 workspace**：`HUMAN_TOKEN` 来自环境变量（internal/config/config.go:48），非回环 `BIND_ADDR` 必须配 token（config.go:57-59，默认 `127.0.0.1` config.go:34）。daemon 把它原样注入扩展：`NONTICA_TOKEN=d.cfg.HumanToken`（internal/daemon/daemon.go:769）。
3. **`{workspace_id}` 是路径参数，任意 workspace 都可访问**：`RequireWorkspace`（internal/handler/workspace.go:31-53）把 UUID 解析成 workspace 行放进 ctx；文件头注释明说 workspace 是"namespace，不是 auth 边界"（workspace.go:20-21）。因此**同一个 human token 可以读写任意 workspace**——但对扩展而言 `NONTICA_WORKSPACE_ID` 已固定，实际不会跨。
4. **跨 workspace 一律 404，从不 403**（设计明确"no existence leak"）：
   - agent：`loadAgentInWorkspace` → 404 `agent not found`（agent.go:265-278；SQL `WHERE id=@id AND workspace_id=@workspace_id`，pkg/db/queries/agent.sql:9-12）
   - issue：`loadIssueInWorkspace` → 404 `issue not found`（issue.go:255-270；pkg/db/queries/issue.sql:25-28）
   - task：`loadTaskInWorkspace` → 404 `task not found`（task.go:316-330）
   - workspace 本身：非法 UUID → 400 **`invalid workspace id`**（workspace.go:37-40）；未知 workspace → 404 `workspace not found`（:44-47）
   - `requireWorkspaceValue`（workspace.go:64-71）：ctx 里没值 → **500 `workspace context missing`**（说明路由漏挂中间件，属编程错误）
   - **唯一例外是 400**：把 agent 当"默认 agent"引用而它属于别的 workspace → 400 `default agent belongs to another workspace`（`workspaceAgentID`，internal/handler/project.go:342-363；issue 与 project 的 default_agent 都走它，issue.go:156/368）。所以 **`update_issue` 传了跨 workspace 的 `default_agent_id` 会得到 400，而不是 404**。
5. 请求体上限：`maxRequestBodyBytes = 1 << 20`（1 MiB，handler.go:98），`decodeJSON` 默认用它（:104-106）；超限或坏 JSON → 400 `invalid JSON body`（:110-113）。路径参数 UUID 非法 → 400 `<name> must be a UUID`（`pathUUID`，:118-125）。

---

## 6. 现有 JS 资产的调用惯例（新增 action 必须逐条沿用）

文件：`internal/daemon/assets/nontica-issue-tools.js`（342 行），模块形态 `export default function (pi) { … }`。

| # | 惯例 | 证据 |
|---|---|---|
| 1 | **配置来自 env，顶部一次性读取**；`server` 去掉尾部斜杠；`server/token/workspaceId` 缺失就在**加载期 throw**（不是每次调用 throw） | :9-11、:22-24 `throw new Error('nontica-issue-tools: NONTICA_SERVER_URL / NONTICA_TOKEN / NONTICA_WORKSPACE_ID are required')` |
| 2 | **每次请求都带 15s 超时**，pi 没有 per-tool timeout | :30 `const requestTimeoutMs = 15000`；:36 `signal: AbortSignal.timeout(requestTimeoutMs)` |
| 3 | **统一 header**：`Authorization: 'Bearer ' + token` + `Content-Type: application/json` | :37-40 |
| 4 | **非 2xx → throw，把服务端 body 原文塞进文案**：`'nontica server returned ' + res.status + ': ' + text`（服务端的 `{"error":"…"}` 因此原样呈现给模型） | :41-44 |
| 5 | **204 → `callServer` 返回 `null`**，成功文案必须由**请求侧**自己拼 | :45-47；用例见 deleteProject :195-206（注释 :196-199 明说"success text is built from the request, not the response"） |
| 6 | **路径手工拼接**：`'/api/workspaces/' + workspaceId + '/…'`，不用 URL builder | :70、:91、:103、:132、:182、:204 |
| 7 | **list 类响应渲染成"一行一条"**：`array.map(fn).join('\n')`，字段用 ` — `（em dash + 空格）分隔，当前项目标 `(current)`；空列表返回整句 `'No projects in this workspace yet.'` | :139-152（`p.id + ' — ' + String(p.name||'') + ' — ' + String(p.root_path||'') + (p.id === projectId ? ' (current)' : '')`） |
| 8 | **list 响应做防御性取值**：`Array.isArray(res && res.projects) ? res.projects : []` | :143 |
| 9 | **PATCH 只发"出现且非 undefined/null"的字段**，逐字段 `if (input.x !== undefined && input.x !== null) body.x = …`；全部为空 → `throw new Error('nothing to update: pass name, root_path or instruction')` | :154-193（守卫 :172-189） |
| 10 | **PATCH 里的空串是真实值（清除），null 才是"不发"**，注释显式区分 | :155-158 |
| 11 | **必填 id 一律 `String((input && input.x) || '').trim()`，空则 `throw new Error('project_id is required')`** | :159-162、:198-201 |
| 12 | **create 成功文案含 id + 关键属性 + 一句"下一步"** | :136 `'Created project … in this workspace. See it in the Projects page; …'` |
| 13 | **更新成功文案只描述本次调用改了什么**，不回显未改字段（`if (body.instruction !== undefined) text += … '; instruction cleared' / '; instruction updated'`） | :186-191 |
| 14 | **两层校验**：`nonticaApiValidationError(action, input)` 先跑，返回 `''` 表示通过，否则作为 isError 文本；业务函数内再留自己的守卫 | :238-273、execute 里 :294-297 |
| 15 | **校验层用两个局部 helper**：`hasText(key)`（string 且 trim 非空）与 `isStringOrNull(key)`（undefined/null/string 都放行） | :239-246 |
| 16 | **校验文案格式固定**：`'<action> requires: <key> (string), <key> (string)'` / `'<action>: <key> must be a string'`；**default 分支要列出全部合法 action** | :249-252、:268-271 `return 'unknown action "' + action + '": expected create_project, list_projects, update_project or delete_project';` |
| 17 | **execute 开头 `input = input || {}`，action 先 `String(input.action || '').trim()`** | :291-293 |
| 18 | **返回值形状统一**：成功 `{ content:[{type:'text', text}], details:{}, isError:false }`；失败 `{ …, isError:true }`，文案 `String(err && err.message ? err.message : err)` | :299-312（catch :310-312） |
| 19 | **工具级"拒绝"用带 `__error` 的对象**（只有 nontica_run_issue 用；execute 里 `typeof text === 'object'` 分支转 isError） | :89 `return { __error: refusal, isError: true };`、:223-225 |
| 20 | **registerTool 的 schema 扁平化**：所有 action 的参数并列成 `properties`，每个字段的 description 用 `"<action1> / <action2>: 说明"` 前缀标注归属；`required` 只写 `['action']`；`action` 带 `enum` | :281-289 |
| 21 | **工具 description 是一整段字符串，逐 action 用括号写清"需要什么 + 副作用 + 风险"**（破坏性操作要写 `**不可恢复**，调用前必须向用户确认`） | :278-280 |
| 22 | **条件注册**：需要 project 的工具包在 `if (projectId !== '')` 里 | :320-341 |
| 23 | 中文用户可见文案用中文，代码注释用英文 | 例 :74、:136 vs :196-199 |

> 补充：改 `action` 枚举后，**必须同步改三处文案**——`nontica_api` 的 `description`（:278-280）、`parameters.properties.action.enum`（:282）、`nonticaApiValidationError` 的 default 分支（:271）；另外 daemon 的提示词常量里逐条描述了 `nontica_api` 的 action（internal/daemon/prompt_files.go:39、:47），以及 README.md:107/134/331 有同源代码说明。

---

## 附：与 "autorun" 相关的端点（任务名里提到，但你未单列，补充以免遗漏）

- **没有独立的 autorun 路由**。issue 级开关 = `PATCH /issues/{id}` 的 `auto_run: bool`（issue.go:413-415；列 `issue.auto_run BOOLEAN NOT NULL DEFAULT false`，pkg/db/migrations/014_idle_auto_run.up.sql:12）。
- **工作区级排程 = `PATCH /api/workspaces/{wid}/`** 的 `auto_run_config`（`updateWorkspaceRequest.AutoRunConfig *json.RawMessage`，internal/handler/workspace.go:152-160；校验在 :182-197）。结构 `AutoRunConfig{enabled bool, timezone string, max_in_flight int, busy []BusyInterval}`（internal/handler/autorun.go:34-40），`BusyInterval{days []int(1..7), start, end "HH:MM"}`（:43-51）。校验错误文案：`auto_run_config must be a JSON object`（:131）、`auto_run_config: unknown key %q`（:136）、`auto_run_config: %v`（:144）、`auto_run_config: unknown timezone %q`（:152）、`max_in_flight must be between 1 and 10`（:160/:165）、`auto_run_config: busy[%d]: %v`（:170）；默认 `max_in_flight = 2`（:25）、上限 10（:20）；**整个 JSON 替换、不合并**（workspace.go:156-158）。
- 调度器产出的 run 用 `task.source = 'auto'`（autorun.go:26）。

## 标注为"不确定 / 需要你拍板"的点

1. **`list_issues` 的 project 过滤**：服务端确实不支持（已确认）。若要"只看本 project"，只能客户端过滤 + 最多 500 条/页；issue 多时会漏。**是否要在 server 侧加 `?project_id=`** 属于设计决策，不在本次只读调研范围内。
2. **`get_task` 是否够用**：`result.output` 是全文但可能很长；如果模型只想要"最后一句结论"，没有现成的轻量端点（`GET /tasks/{id}` 必带完整 prompt + result）。
3. **`delete_agent` / `delete_issue` 的破坏性提示文案**需要产品侧定调（现有 delete_project 的措辞可参照 :280）。
4. 我未逐一核对 agent/issue/task 的 `*_test.go`（如 internal/handler/agent_delete_test.go、issue_test.go），行为以 handler 代码为准；如需测试层面的契约确认（例如 409 的确切触发条件在并发下的表现），需再读测试。