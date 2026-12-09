# Design：Agent 绑定到项目

对应 `prd.md` 的 R1–R6、D1–D9。

## 1. 边界与总览

```
┌─ DB ──────────────────────────┐   ┌─ server ────────────────────────────────┐
│ agent.project_id UUID NULL    │   │ POST/PATCH .../agents  ──► project_id 校验 │
│   REFERENCES project(id)      │──►│ POST .../conversations ──► 推导 / 400     │
│   ON DELETE SET NULL          │   │ DELETE .../projects/{id} ─► 重播受影响 agent│
└───────────────────────────────┘   └────────────────────────────┬───────────┘
                                                                   │ ui:agent / ui:project_deleted
              ┌─ desktop ─────────────────────────────────────────┼──────────┐
              │ AgentDialog（所属项目）│ AgentsPage（项目列）        ◄─────────┘
              │ NewConversationDialog（选 agent → 自动带出项目）    │
              └────────────────────────────────────────────────────┘
┌─ CLI ───────────────────────┐   ┌─ nontica_api（daemon asset）──────────────┐
│ agent create/update --project│   │ create_agent {project_id?}（缺省当前项目）  │
│ agent list  PROJECT 列       │   │ list_agents 标注项目；update_agent 可解绑   │
└─────────────────────────────┘   └───────────────────────────────────────────┘
```

不碰：`task` / `issue` 的 `cwd` 派生、`ClaimNextTask`、daemon 运行时、issue / 评论 / 项目默认 agent 的校验路径（D5）。

## 2. 数据层

### 2.1 迁移 `017_agent_project`

```sql
-- up
ALTER TABLE agent
    ADD COLUMN project_id UUID REFERENCES project(id) ON DELETE SET NULL;
CREATE INDEX idx_agent_project ON agent (project_id);

-- down
DROP INDEX IF EXISTS idx_agent_project;
ALTER TABLE agent DROP COLUMN IF EXISTS project_id;
```

- 可空 + `ON DELETE SET NULL`：删项目时绑定的 agent 保留并回到工作区级（D6）。这是 ownership 树上带真实 FK 的约定（`database-guidelines.md` §Migrations），且 `agent → project` 是「软归属」而非「级联删除」关系，所以是 `SET NULL` 而不是 `CASCADE`。
- 不加 `CHECK (system_key IS NULL OR project_id IS NULL)`：Nino 的行只能由服务端写入，且 `ensureNino` 从不设置 `project_id`；API 层的 400（R2.3）足够，避免给未来可能的服务端 agent 埋雷。**若评审希望 DB 兜底，可追加 `CHECK (project_id IS NULL OR system_key IS NULL)`，down 对称处理**——留作 implement 阶段的开关。
- down 顺序：索引 → 列（008 的教训：先删被依赖对象）。`DROP … IF EXISTS` 保证 sqlc 读 down 文件也能解析。
- 不需要一致性触发器：`agent.project_id` 与 `agent.workspace_id` 的跨表一致性由 handler 校验（项目必须属于同一 workspace，R2.1），与 `project.default_agent_id` 的处理方式一致。

### 2.2 sqlc

`agent.sql`：

```sql
-- CreateAgent：列清单加 project_id
INSERT INTO agent (workspace_id, project_id, name, …) VALUES (@workspace_id, @project_id, @name, …)

-- UpdateAgent：三态
project_id = CASE WHEN sqlc.arg('unset_project')::boolean THEN NULL
                  ELSE COALESCE(sqlc.narg('project_id'), project_id) END,

-- 新增：DeleteProject 之后重播受影响 agent 之前先把它们找出来（见 §4）
-- name: ListAgentsByProject :many
SELECT * FROM agent WHERE project_id = @project_id;
```

`make sqlc` 后 `db.Agent` 多出 `ProjectID pgtype.UUID`（`Valid=false` = 未绑定）；`CreateAgentParams.ProjectID`、`UpdateAgentParams.ProjectID / UnsetProject`。

## 3. 人类 API

### 3.1 `POST .../agents`（`CreateAgent`）

`createAgentRequest` 增加 `ProjectID string \`json:"project_id"\``。校验与 `runtime_id` 对称：

```go
if req.ProjectID != "" {
    projectID, err := parseUUID(req.ProjectID)          // 400 "project_id must be a UUID"
    project, err := h.DB.GetProjectInWorkspace(ctx, {ID: projectID, WorkspaceID: ws.ID})
    // ErrNoRows → 400 "project not found"（跨 workspace 同样 404→400，不泄露存在性）
    params.ProjectID = projectID
}
```

用 workspace 限定的查询 `GetProjectInWorkspace`（**新增**，`project.sql` 里现在只有 `GetProject` / `GetProjectForShare` / `GetProjectForUpdate`；写法等价于 `GetAgentInWorkspace`），而不是先 `GetProject` 再比对 `WorkspaceID`——避免把「存在但属于别的 workspace」与「不存在」区分开。

### 3.2 `PATCH .../agents/{id}`（`UpdateAgent`）

`updateAgentRequest` 增加 `ProjectID *string`；`updateAgentParams`：

| 请求 | 参数 |
|---|---|
| 键不出现 | 零值（不改） |
| `""` | `UnsetProject = true`，`ProjectID` 无效 |
| `null` | 解成 nil 指针 → 与「键不出现」同义，**不改**（与 `runtime_id` 一致；要解绑必须发 `""`） |
| 非空 | 解析 UUID（失败 → 400 `project_id must be a UUID`），`ProjectID.Valid = true` |

handler 在 `loadAgentInWorkspace` 之后：

1. `current.SystemKey.Valid && (params.ProjectID.Valid)` → 400 `the workspace agent cannot be bound to a project`。解绑 Nino（`""`）不报错——它本来就没绑定，写 NULL 是幂等的；也可以同样拒绝，取「不报错」是为了让 CLI `--project ""` 在 Nino 上不至于失败。
2. `params.ProjectID.Valid` → 存在性 + workspace 校验（同 §3.1）。

顺序放在 rename guard 之后、runtime 校验之前，与其他「需要 current 行」的校验同一处。

### 3.3 响应

`agentResponse` 增加 `ProjectID *string \`json:"project_id,omitempty"\``（`uuidPtr(a.ProjectID)`）。未绑定省略键——与 `runtime_id` 一致；桌面端类型为 `project_id?: string | null`。`ui:agent`、`ui:snapshot.agents`、`ui:agent` 的全部来源都是 `newAgentResponse`，无需单独改 notifier。

### 3.4 `POST .../conversations`（核心推导，R3）

在 `CreateConversation` 的事务里，`resolveAgentForTask` 返回 `agent` 之后插入一段：

```go
// agent 固定后，项目可以由 agent 带出（R3.2）；显式项目与 agent 绑定的
// 项目冲突则拒绝（R3.3 / D4）。
if agent.ProjectID.Valid {
    switch {
    case !projectID.Valid:
        // 自动带出：与显式路径同一把 FOR SHARE 锁与同一个 404。
        row, shareErr := q.GetProjectForShare(ctx, agent.ProjectID)
        if errors.Is(shareErr, pgx.ErrNoRows) || (shareErr == nil && row.WorkspaceID != ws.ID) {
            writeError(w, http.StatusNotFound, "project not found")
            return
        }
        if shareErr != nil { 500 }
        projectID, project = agent.ProjectID, &row
    case projectID.Bytes != agent.ProjectID.Bytes:
        writeError(w, http.StatusBadRequest, "agent belongs to another project")
        return
    }
}
```

要点：

- **顺序**：agent 解析在前（它决定「是否推导」），项目行加载在后。未给 `project_id` 时 `project` 原本是 `nil`，自动带出后必须把 `project` 指向加载的行——`resolveAgentForTask` 已在此前调用过（此时 `project == nil`，所以 agent 来源只能是显式 `agent_id` 或 Nino；**Nino 永不绑定，因此「自动带出」只会发生在显式指定了绑定 agent 的情况下**，逻辑上不会出现「项目默认 agent 绑定了该项目却要推导项目」的循环）。
- **一致性**：`case` 里比较 `Bytes`（`pgtype.UUID` 的值比较）；`projectID.Valid` 为真但请求给的是别的 workspace 的项目时，原有路径已经 404，不会走到这里。
- **显式且一致**（AC6）：不改 `projectID`，`project` 已由原路径加载。
- **400 不留痕**：校验发生在 `CreateConversation` 之前，事务未提交（`defer Rollback`）。
- `resolveAgentForTask` 的签名不变；推导逻辑只在 `CreateConversation`，**`POST /tasks` 不推导**（`project_id` 本来必填，D5）。

### 3.5 `DELETE .../projects/{id}`：重播受影响 agent（R2.5 的可见性）

`ON DELETE SET NULL` 是 DB 侧静默修改；`ui:project_deleted` 只有一帧，store 不会更新 agent 行（`realtime.ts:760` 只清 task / issue / conversation）。因此 `DeleteProject` 在 `DeleteProject` 之后、`Commit` 之前：

```go
bound, err := q.ListAgentsByProject(ctx, id)   // 必须在 DeleteProject 之前读！
… q.DeleteProject(ctx, id)
… Commit
for _, a := range bound { a.ProjectID = pgtype.UUID{}; h.Notifier.NotifyAgentUpserted(wsID, newAgentResponse(a)) }
h.Notifier.NotifyProjectDeleted(…)
```

- 读取在删除**之前**（删除后 `project_id` 已被置空，查不到了），重播在提交**之后**（与现有 `notifyTaskUpserted` 的顺序约定一致：先子行、后 `*_deleted`），帧内的 agent 用 `ProjectID` 置零后的视图，避免把旧值再推回 store。
- 顺序：`ui:agent`×N 先于 `ui:project_deleted`，store 先更新 agent（项目名暂时还在），再删项目——最终态正确。反过来则 Agents 页会残留已删除项目名直到刷新。
- 与 `NotifyTasksChanged` 不同，`NotifyAgentUpserted` 不受 `UIHub` nil 门控（`DeleteAgent` 在测试里用它断言帧），测试可用 `fakeNotifier` 断言帧数与顺序。

## 4. 桌面端

### 4.1 类型与 API（`shared/protocol.ts`、`api/client.ts`）

```ts
export interface Agent { …; project_id?: string | null }
export interface CreateAgentInput { …; project_id?: string }
export interface UpdateAgentInput { …; project_id?: string }   // '' = 解绑
```

### 4.2 `AgentDialog`

- `FormState.projectId: string`（`''` = 不绑定）；`formFromAgent` 取 `agent.project_id ?? ''`；`emptyForm` 为 `''`。
- `diffAgentForm`：`if (current.projectId !== initial.projectId) patch.project_id = current.projectId`。
- 新字段放在「名称」之后：`Select` 选项「不绑定（整个工作区可用）」+ `useCurrentProjects()` 的项目列表。工作区 agent（`agent?.system_key`）禁用并提示「工作区 agent 不绑定项目」。
- `AgentDialog` 需要项目列表：直接在组件内 `useCurrentProjects()`（与 `NewConversationDialog` 一致），不新增 prop。
- `handleSubmit` 的 create 分支带 `project_id: form.projectId`。

### 4.3 `AgentsPage`

- 「名称」后新增「项目」列：`projectById.get(agent.project_id)?.name ?? '—'`。项目 Map 来自 `useCurrentProjects()`。
- 未绑定显示 `—`，不加徽章（避免与「工作区」徽章混淆：「工作区」= 服务端拥有的 Nino，「—」= 普通的未绑定 agent）。

### 4.4 `NewConversationDialog`（D3 的交互）

状态：`projectId`（现有）、新增 `manualProjectId`（用户手选的项目，可为 `''` 表示未手选）。

- **选中 agent**（`onValueChange`）：查 `agents.find(a => a.id === v)`；若 `project_id` 非空 → `setProjectId(project_id)`；否则 → `setProjectId(manualProjectId || 默认)`（默认 = `projects[0]?.id ?? WORKSPACE_LEVEL`，即现有缺省）。
- **手选项目**：`setProjectId(v)` 且 `setManualProjectId(v)`。这样「选了绑定 agent → 再切回 Nino」时项目字段回到用户原来的选择，而不是停在 agent 带出的项目（AC12）。
- **Agent 选项文案**：`agent.name` +（绑定项目时）` · ${projectName}`，让用户在下拉里就知道选它会落在哪。
- **项目字段**：绑定 agent 时仍可编辑（用户可以改选别的项目，服务端 400 `agent belongs to another project` 会以 toast 原样显示，现有错误处理已覆盖）；hint 改为「已由 agent「X」带出；要与 agent 所属项目一致」。
- **提交体**：恒发 `project_id`（`null` 表示工作区对话）+ `agent_id`。显式发送让请求自解释；服务端两条路径结果一致（R3.2 / 一致放行）。不在前端做「一致就省略」的优化——少一个分支。
- 初始化缺省不变（`projects[0]` / 工作区对话）。

### 4.5 store

`realtime.ts` 不改：agent 行由 `ui:agent` 帧驱动；§3.5 的重播保证删项目后 agent 行被更新。项目名在 `removeProject` 后查不到时（理论上不会发生，因为 `ui:agent` 先到），显示 `—` 是可接受的退化。

## 5. `nontica_api`（`nontica-issue-tools.js`）

- `createAgent`：`const requested = String(input.project_id || '').trim(); const project = requested !== '' ? requested : (projectId !== '' ? projectId : '')`；`project_id` 非空才放进 body。返回文案追加 `bound to project <id>` / `unbound`。
- `agentBodyFromInput('update_agent')`：`project_id` 接受字符串；`''` 表示解绑（进入 body），`null` 不进 body。
- `listAgents`：行尾追加 ` — project <name>`。项目名通过已有的 `GET .../projects` 取一次（`listProjects` 内部已有调用，抽成小函数 `projectNameById()`），失败时退化为 id。
- `validateInput`（`switch (action)` 处）：`create_agent` / `update_agent` 增加 `isStringOrNull('project_id')`。
- 工具描述（`prompt_files.go:39,47` 与 schema `description`）：在 `create_agent` 后补「可附 project_id 绑定项目，缺省为当前对话所在项目」，`update_agent` 补「project_id 传空字符串解绑」。

## 6. CLI（`cmd/nontica/agent.go`、`task.go`）

- `agentView` 增加 `ProjectID *string \`json:"project_id"\``（`cmd/nontica/task.go:492`）。
- `agent create --project`：`resolveProjectRef(ctx, client, ws, projectRef)` → `body["project_id"] = project.ID`；flag 缺省 `""` 不放进 body。
- `agent update --project`：`flags.Changed("project")` 时，`""` → `body["project_id"] = ""`（解绑），否则解析后放 id。`buildAgentUpdateBody` 需要 `ws`（解析项目要用）——把它作为参数传入，或在 `RunE` 里解析完 ws 之后再构造 body（现有代码先 `buildAgentUpdateBody` 再 `resolveWorkspaceRef`，需要调换顺序；`buildAgentUpdateBody` 目前不需要 ws，所以调整顺序无副作用）。
- `agent list`：表头加 `PROJECT`（`%-16s`），每行 `valueOr(projectName, "-")`。项目名需要另一次 `GET .../projects`：在 `list` 的 `RunE` 里拉一次并建 `id → name` Map；失败时退化为短 id。
- `conversation create`：不改 flag；成功输出里的项目信息改为以**服务端返回的** `conversation.project_id` 为准（自动带出时 CLI 未传 `--project` 却会得到项目对话，输出必须反映真实结果）。

## 7. 兼容性与回滚

- **server 旧 + 客户端新**：`decodeJSON`（`internal/handler/handler.go:108`）用普通 `json.Decoder`，**不拒绝未知键**，所以新桌面端 / CLI 发 `project_id` 给旧 server 不会 400——只是被静默忽略（agent 建出来不带项目；对话不会被自动带出而是落到请求显式给的项目或工作区对话）。桌面应用内嵌 server 二进制，两者总是一同升级；CLI 对旧 server 的行为是「绑定静默失效」，README 的 agent 命令说明里注明需要 server ≥ 017。
- **server 新 + 客户端旧**：`project_id` 是可选响应键，旧客户端忽略；旧桌面端新建对话永远显式发 `project_id`，推导路径不会触发。
- **迁移回滚**：down 删列即丢失绑定关系，agent 行保留；可接受（绑定是便利信息，不是数据）。
- **Android 客户端（12-07）**：按本设计 §3 的 API 契约实现，`project_id` 为可选字段，旧 server 省略该键。

## 8. 取舍记录

| 决策 | 选择 | 放弃的方案与原因 |
|---|---|---|
| FK 删除行为 | `SET NULL` | `CASCADE` 会连带删掉用户配置；`RESTRICT` 要求解绑后才能删项目，多一步操作 |
| 冲突处理 | 400 | 「以显式 project_id 为准」会让 agent 身份与 cwd 脱钩，违背 D1 的初衷 |
| 删项目后 agent 刷新 | 服务端重播 `ui:agent` | 前端在 `ui:project_deleted` 里自行清 `agent.project_id` 也可行，但把 DB 的 `SET NULL` 语义复制到客户端，两处都要维护 |
| 对话推导位置 | 仅 `CreateConversation` | `POST /tasks` 的 `project_id` 必填，没有推导空间；issue 路径 cwd 由 issue 决定 |
| Nino 绑定校验 | API 层 400 | DB `CHECK` 也可，但 Nino 只由 `ensureNino` 写入；保留为可选开关 |
| `updateAgentParams` 的 `""` 分支 | 置标志后**不**提前 return（评审 N1） | 原实现 `return params, nil`：`{"runtime_id":"","project_id":""}` 会在 runtime 分支早退、project 静默不解绑；早退在 HEAD 上无害只因 runtime 曾是最后一个分支 |
| PATCH 的 JSON `null` | = 不改（按实现为准，评审 N2） | 让 `null` 也解绑需要 `json.RawMessage` 区分 absent / null，改动更大且无调用方需要 |
| 对话提交体 | 恒发 `project_id` | 「一致则省略」多一个分支且无收益 |
