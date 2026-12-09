# Implement：Agent 绑定到项目

对应 `prd.md` R1–R6 / AC1–AC15、`design.md` §2–§6。按依赖顺序分 7 步；每步末尾的验证命令必须通过再进入下一步。

## 前置

```bash
make dev-up            # Postgres（若未启动）
make migrate           # 应用到 016；017 在步骤 1 加入
export DATABASE_URL='postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable'   # handler 测试需要
```

## 步骤 1 — 迁移 + sqlc（R1，AC1）

- [ ] 1.1 新增 `pkg/db/migrations/017_agent_project.up.sql`：
  ```sql
  -- 017_agent_project.up.sql
  -- agent.project_id：agent 可选地归属到一个项目（12-08-agent-project-binding，PRD R1）。
  -- 可空 + ON DELETE SET NULL：删除项目时绑定的 agent 保留并回到工作区级（D6）。
  -- 工作区 agent（system_key 非空）从不绑定——由 API 层保证（R2.3），不加 CHECK。
  ALTER TABLE agent
      ADD COLUMN project_id UUID REFERENCES project(id) ON DELETE SET NULL;
  CREATE INDEX idx_agent_project ON agent (project_id);
  ```
- [ ] 1.2 新增 `017_agent_project.down.sql`：先 `DROP INDEX IF EXISTS idx_agent_project;` 再 `ALTER TABLE agent DROP COLUMN IF EXISTS project_id;`。
- [ ] 1.3 `pkg/db/queries/agent.sql`：
  - `CreateAgent` 列清单与 VALUES 加 `project_id` / `@project_id`。
  - `UpdateAgent` 加 `project_id = CASE WHEN sqlc.arg('unset_project')::boolean THEN NULL ELSE COALESCE(sqlc.narg('project_id'), project_id) END,`。
  - 新增 `-- name: ListAgentsByProject :many  SELECT * FROM agent WHERE project_id = @project_id;`（注释：DeleteProject 在删除前读取、提交后重播）。
- [ ] 1.4 `pkg/db/queries/project.sql` 新增：
  ```sql
  -- name: GetProjectInWorkspace :one
  -- Workspace-scoped fetch for agent.project_id validation: a UUID that
  -- exists under another workspace is indistinguishable from a missing one.
  SELECT * FROM project WHERE id = @id AND workspace_id = @workspace_id;
  ```
- [ ] 1.5 `make sqlc && git status --short pkg/db/generated`（生成物已提交，diff 应只涉及 Agent / Project 相关）。

验证：
```bash
make migrate && make migrate-down && make migrate      # 往返各一次，最终停在 017
make build && make vet
```

回滚点：`git checkout -- pkg/db`（迁移尚未在任何共享库上应用的阶段）。

## 步骤 2 — 人类 API：agents（R2.1–R2.4，AC2 / AC3）

文件：`internal/handler/agent.go`、`internal/handler/handler.go`。

- [ ] 2.1 `createAgentRequest` 加 `ProjectID string \`json:"project_id"\``；`CreateAgent` 在 runtime 校验之前调用新 helper `h.projectIDInWorkspace(w, r, ws.ID, req.ProjectID) (pgtype.UUID, bool)`：`""` → 无效 UUID + true；非法 UUID → 400 `project_id must be a UUID`；`GetProjectInWorkspace` ErrNoRows → 400 `project not found`；其他错误 → 500 `failed to load project`。
- [ ] 2.2 `updateAgentRequest` 加 `ProjectID *string`；`updateAgentParams`：`nil` 不动；`""` → `params.UnsetProject = true`；非空 → `parseUUID`（失败返回 `errors.New("project_id must be a UUID")`）。
- [ ] 2.3 `UpdateAgent`：在 rename guard 之后——
  - `current.SystemKey.Valid && params.ProjectID.Valid` → 400 `the workspace agent cannot be bound to a project`；
  - `params.ProjectID.Valid` → `h.projectIDInWorkspace` 校验存在性。
- [ ] 2.4 `agentResponse` 加 `ProjectID *string \`json:"project_id,omitempty"\``；`newAgentResponse` 填 `uuidPtr(a.ProjectID)`。
- [ ] 2.5 `ensureNino` 不设置 `ProjectID`（零值 = NULL），无需改动，但加一行注释说明「工作区 agent 永不绑定」。

测试（`internal/handler/agent_test.go` 新增 `TestAgentProjectBinding`）：
- create 带 `project_id` → 201 且响应 `project_id == env.Project.ID`；**读列**：`q.GetAgent` 断言 `row.ProjectID.Valid`。
- create 带不存在 UUID / 其他 workspace 的项目 → 400 `project not found`；带 `not-a-uuid` → 400。
- PATCH 改绑到第二个项目 → 200 且列更新；PATCH `{"project_id":""}` → 200 且 `!row.ProjectID.Valid`；PATCH `{}`（不带键）→ 列不变。
- PATCH Nino `{"project_id":"<uuid>"}` → 400；之后 Nino 的列仍为 NULL。
- 用 `seedEnv` + `q.CreateProject` 造第二个项目（`root_path` 需不同）。

验证：
```bash
go test ./internal/handler/ -run 'TestAgentProjectBinding|TestUpdateAgent|TestAgent' -count=1
```

## 步骤 3 — 对话推导（R3，AC5–AC9）

文件：`internal/handler/conversation.go`（`CreateConversation`）。

- [ ] 3.1 在 `agent, ok := h.resolveAgentForTask(ctx, w, ws.ID, req.AgentID, project)` 之后、`q.CreateConversation` 之前插入 design §3.4 的推导块（`agent.ProjectID.Valid` 时：`!projectID.Valid` → `GetProjectForShare` 自动带出并设置 `projectID` / `project`；`projectID.Bytes != agent.ProjectID.Bytes` → 400 `agent belongs to another project`）。
- [ ] 3.2 `createConversationRequest.ProjectID` 的注释补上「缺省时若 agent 绑定了项目则由 agent 带出」。

测试（`internal/handler/conversation_test.go` 新增 `TestCreateConversationAgentProject`）：
- 绑定 agent A→P：`{"agent_id":A}` → 201，`conv.ProjectID == P`、`conv.AgentID == A`（**AC5**）。
- `{"agent_id":A,"project_id":P}` → 201，同上（**AC6**：显式且一致放行）。
- `{"agent_id":A,"project_id":Q}` → 400 `agent belongs to another project`；`q.ListConversations` 数量不变（不留痕）。
- 绑定 agent 但不带 `agent_id`、只带 `{"project_id":P}` → 仍是 Nino（推导只跟随显式 agent；确认不会误把项目默认逻辑搅进来）。
- 自动带出的对话发一条消息（沿用 `TestSendMessageProjectlessCwd` 的方式 claim 一轮），断言 `task.Cwd == P.RootPath` 且 `task.ProjectID == P.ID`。
- 回归：`TestCreateConversationProjectless`、`TestConversationCRUD` 继续通过（**AC8**：未绑定 agent 与 Nino 的三种 `project_id` 写法行为不变）。

验证：
```bash
go test ./internal/handler/ -run 'TestCreateConversation|TestSendMessage|TestConversation' -count=1
```

## 步骤 4 — 删项目重播 agent（R2.5 可见性，AC4）

文件：`internal/handler/project.go`（`DeleteProject`）。

- [ ] 4.1 `GetProjectForUpdate` 之后、`q.DeleteProject` 之前：`bound, err := q.ListAgentsByProject(ctx, id)`（错误 → 500 `failed to delete project`）。
- [ ] 4.2 `Commit` 之后：`for _, a := range bound { a.ProjectID = pgtype.UUID{}; h.Notifier.NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(a)) }`，然后再 `NotifyProjectDeleted`。

测试：
- `agent_delete_test.go` 旁新增或扩展 `project_test.go`：创建绑定 agent → `DELETE .../projects/{id}` → 204；`q.GetAgent` 断言行仍在且 `!ProjectID.Valid`；`fakeNotifier` 收到的 agent 帧里该 agent 的 `ProjectID == nil`，且 `project_deleted` 帧在 agent 帧之后（若 fakeNotifier 不记录顺序，则加一个时间序号字段）。

验证：
```bash
go test ./internal/handler/ -run 'TestDeleteProject|TestAgentProject' -count=1
```

## 步骤 5 — 桌面端（R4，AC10–AC13）

文件：`desktop/src/shared/protocol.ts`、`desktop/src/renderer/src/api/client.ts`、`features/agents/{AgentDialog,AgentsPage}.tsx`、`features/conversations/NewConversationDialog.tsx` 及各自 `.test.tsx`。

- [ ] 5.1 类型：`Agent.project_id?: string | null`；`CreateAgentInput.project_id?: string`；`UpdateAgentInput.project_id?: string`（注释：`''` 解绑）。
- [ ] 5.2 `AgentDialog`：`FormState.projectId`、`emptyForm`、`formFromAgent`、`diffAgentForm`；「名称」之后加「所属项目」Select（`不绑定` + `useCurrentProjects()`）；`agent?.system_key` 时 `disabled` + hint；create 分支带 `project_id`。
- [ ] 5.3 `AgentsPage`：`useCurrentProjects()` 建 `projectById`；「名称」后加 `<TableHead>项目</TableHead>`，单元格 `projectById.get(agent.project_id ?? '')?.name ?? '—'`。
- [ ] 5.4 `NewConversationDialog`：新增 `manualProjectId` 状态；agent `onValueChange` 按 design §4.4 设置项目；项目 `onValueChange` 同时写 `manualProjectId`；agent 选项文案加 ` · 项目名`；项目字段 hint 在绑定 agent 时提示「已由 agent 带出」；提交体恒发 `project_id`（`WORKSPACE_LEVEL → null`）。
- [ ] 5.5 测试：
  - `AgentDialog.test.tsx`：新建时选择项目 → `createAgent` 被调时带 `project_id`；编辑已绑定 agent 改为「不绑定」→ `updateAgent` 收到 `project_id: ''`；未改动 → patch 不含 `project_id`；Nino 编辑时项目 Select 禁用。
  - `AgentsPage.test.tsx`：绑定 agent 的行显示项目名；未绑定显示 `—`。
  - `NewConversationDialog.test.tsx`：选绑定 agent → 项目 Select 的值为该项目；再切回 Nino → 项目回到之前的值；提交体带 `project_id` 与 `agent_id`。
  - `client.test.ts`：`createAgent` / `updateAgent` 透传 `project_id`（若现有用例是按 body 快照断言，更新快照）。

验证：
```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test -- AgentDialog AgentsPage NewConversationDialog realtime client
pnpm -C desktop test
```

## 步骤 6 — `nontica_api` 工具（R5，AC14）

文件：`internal/daemon/assets/nontica-issue-tools.js`、`internal/daemon/prompt_files.go`、`internal/daemon/assets_issue_tools_node_test.go`。

- [ ] 6.1 `agentBodyFromInput`：`update_agent` 分支接受 `project_id`（`''` 进 body 表示解绑，`null` 不进 body）。
- [ ] 6.2 `createAgent`：`const requested = String(input.project_id || '').trim()`；`const bound = requested !== '' ? requested : projectId`；`bound !== ''` 才 `body.project_id = bound`；返回文案追加 `(project <id>)` / `(workspace-level)`。
- [ ] 6.3 `listAgents`：取项目 Map（抽 `fetchProjectNames()`，复用 `listProjects` 的请求），行尾 ` — project <name>`；请求失败时用 id。
- [ ] 6.4 `validateInput` 的 `create_agent` / `update_agent` 加 `isStringOrNull('project_id')`。
- [ ] 6.5 schema `description`（工具文件内）与 `prompt_files.go:39,47` 的文案：`create_agent` 补「可附 project_id 绑定到项目，缺省为当前对话所在项目」；`update_agent` 补「project_id 传空字符串解绑」。
- [ ] 6.6 node 测试：项目对话里 `create_agent` 不带 `project_id` → 请求体 `project_id == NONTICA_PROJECT_ID`；工作区对话（env 为空）→ 请求体无 `project_id`；`update_agent {project_id:''}` → body 含 `project_id:''`；`list_agents` 文本含 ` — project <name>`。

验证：
```bash
go test ./internal/daemon/ -run 'IssueTools|Tools' -count=1
```

## 步骤 7 — CLI（R6，AC15）

文件：`cmd/nontica/agent.go`、`cmd/nontica/task.go`（`agentView`）、`cmd/nontica/agent_test.go`、`cmd/nontica/conversation.go`。

- [ ] 7.1 `agentView` 加 `ProjectID *string \`json:"project_id"\``。
- [ ] 7.2 `agent create --project`：`resolveProjectRef` → `body["project_id"] = project.ID`。
- [ ] 7.3 `agent update --project`：`agentUpdateFlags` 加 `project`；`buildAgentUpdateBody` 在 `flags.Changed("project")` 时写 `body["project_id"] = f.project`（`""` 即解绑——保持该函数**纯函数可测**，不在里面解析 ws）；`RunE` 里若 `f.project != ""` 则先 `resolveProjectRef` 再覆盖 `body["project_id"] = project.ID`。为此把 `resolveWorkspaceRef` 提到 `buildAgentUpdateBody` 之前。`newUpdateFlagSetForTest` 加 `--project`。
- [ ] 7.4 `agent list`：`GET .../projects` 一次建 `id→name`；表头加 `PROJECT`（`%-16s`），行里 `valueOr(name, "-")`。
- [ ] 7.5 `conversation create`：输出改为基于服务端返回的 `c.ProjectID`（自动带出时提示 `(project auto-bound from agent)`）。
- [ ] 7.6 测试（纯函数）：`TestBuildAgentUpdateBodyProjectExplicitEmpty`（`--project ""` → `body["project_id"] == ""`）、`TestBuildAgentUpdateBodyProjectUnchanged`（不带 flag → 无键）。
- [ ] 7.7 README：`agent create/update --project`、`agent list` 新列、`POST/PATCH .../agents` 的 `project_id`、`POST .../conversations` 的推导与 400 规则、概念段落里「agent 可绑定项目」一句；CLI 说明注明需要 server ≥ 017。

验证：
```bash
go test ./cmd/nontica/ -count=1
go test ./internal/daemon/ -run PromptFiles -count=1     # 若有提示词快照测试
```

## 全量收尾（Phase 2.2 之前）

```bash
make fmt 2>/dev/null || gofmt -l ./cmd ./internal ./pkg
make vet && make lint
go test ./... -count=1
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
```

## 风险文件与回滚点

| 文件 | 风险 | 回滚 |
|---|---|---|
| `pkg/db/migrations/017_*` | 已在共享库应用后 down 会丢绑定 | 仅在本地 / 开发库往返；共享库只前进 |
| `pkg/db/queries/agent.sql` `UpdateAgent` | 三态写错会让 `""` 被 COALESCE 吞掉（历史 bug，见 database-guidelines） | 步骤 2 的「读列」断言必须覆盖 `""` |
| `internal/handler/conversation.go` `CreateConversation` | 推导块放在 `resolveAgentForTask` 之前会拿到 `project == nil` 的错误上下文 | 放在其后、`CreateConversation` 之前；400 路径在事务内，天然不留痕 |
| `internal/handler/project.go` `DeleteProject` | `ListAgentsByProject` 放在删除之后会读到空集 | 必须在 `DeleteProject` 之前读 |
| `NewConversationDialog.tsx` | 自动带出覆盖了用户手选的项目 | `manualProjectId` 保留用户选择；AC12 用例守住 |
| `cmd/nontica/agent.go` update | 调换 `resolveWorkspaceRef` 与 `buildAgentUpdateBody` 顺序 | 两者无数据依赖；现有 `TestBuildAgentUpdateBody*` 保持纯函数 |

## 评审门（进入 2.2 前）

- [ ] design §3.4 的推导块与 §3.5 的重播顺序各由一个测试钉住（AC7、AC4）。
- [ ] `UpdateAgent` 的 `""` 解绑有「读列」断言（AC3），不是只看 200。
- [ ] 前端三个对话框的测试覆盖「自动带出」与「切回 Nino 恢复原项目」（AC11、AC12）。
- [ ] README 与 `prompt_files.go` 文案与实际行为一致（工具描述是模型的行为契约）。
