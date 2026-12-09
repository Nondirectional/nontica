# 后端实现报告：Agent 绑定到项目（步骤 1–4）

> 执行者：backend worker（12-08-agent-project-binding 的 implement.md 步骤 1、2、3、4）。
> 步骤 5–7（desktop / nontica_api 工具 / CLI）由并行工作者完成，本报告不覆盖。
> 环境注意：本机 5433 被另一个项目的 Postgres 占用，本次用 nontica 的数据卷（deploy_nontica_pg）起在 **127.0.0.1:5434**（容器 nontica-postgres-tmp），全部测试经 `TEST_DATABASE_URL` 指向它。迁移 017 已在该库应用并往返验证。

## 1. 改动文件清单

| 文件 | 说明 |
|---|---|
| `pkg/db/migrations/017_agent_project.up.sql` | 新增：`agent.project_id UUID NULL REFERENCES project(id) ON DELETE SET NULL` + 索引 `idx_agent_project`（保留 implement.md 1.1 的注释） |
| `pkg/db/migrations/017_agent_project.down.sql` | 新增：先 `DROP INDEX IF EXISTS` 再 `DROP COLUMN IF EXISTS`（008 的 down 教训：先删被依赖对象；`IF EXISTS` 保证 sqlc 能解析 down 文件） |
| `pkg/db/queries/agent.sql` | `CreateAgent` 列清单/VALUES 加 `project_id`；`UpdateAgent` 加三态 `project_id = CASE WHEN sqlc.arg('unset_project')::boolean THEN NULL ELSE COALESCE(sqlc.narg('project_id'), project_id) END`（带注释说明 COALESCE 吞 `""` 的历史 bug）；新增 `ListAgentsByProject :many`（注释：DeleteProject 删除前读、提交后重播） |
| `pkg/db/queries/project.sql` | 新增 `GetProjectInWorkspace :one`（`SELECT * FROM project WHERE id = @id AND workspace_id = @workspace_id`，注释：跨 workspace 的存在性不泄露，等价 `GetAgentInWorkspace`） |
| `pkg/db/generated/*`（agent.sql.go / models.go / project.sql.go） | `make sqlc` 生成物：`db.Agent.ProjectID pgtype.UUID`、`CreateAgentParams.ProjectID`、`UpdateAgentParams.UnsetProject/ProjectID`、`ListAgentsByProject`、`GetProjectInWorkspace`。已留在工作区（未 commit） |
| `internal/handler/agent.go` | `createAgentRequest` 加 `ProjectID string`；`CreateAgent` 在 runtime 校验后调用新 helper；新增 `projectIDInWorkspace(w, r, workspaceID, raw)`（`""`→无效 UUID+true；非法→400 `project_id must be a UUID`；ErrNoRows→400 `project not found`；其他→500 `failed to load project`）；`updateAgentRequest` 加 `ProjectID *string`，`updateAgentParams` 三态映射（`""`→`UnsetProject`，非空 parseUUID，失败 `project_id must be a UUID`）；`UpdateAgent` 在 rename guard 之后加工作区 agent 400 `the workspace agent cannot be bound to a project`（解绑 Nino 的 `""` 不报错，幂等）+ `params.ProjectID.Valid` 时的存在性校验 |
| `internal/handler/handler.go` | `agentResponse` 加 `ProjectID *string \`json:"project_id,omitempty"\``（未绑定省略键，与 `runtime_id` 一致）；`newAgentResponse` 填 `uuidPtr(a.ProjectID)` |
| `internal/handler/nino.go` | `ensureNino` 的 `CreateAgentParams` 加注释「工作区 agent 永不绑定项目」，`ProjectID` 保持零值 NULL，无逻辑改动 |
| `internal/handler/conversation.go` | `CreateConversation` 在 `resolveAgentForTask` 之后、`CreateConversation` 之前插入推导块（design §3.4）：`agent.ProjectID.Valid` 且请求未给项目 → `GetProjectForShare`（同一把 FOR SHARE 锁；ErrNoRows 或跨 workspace → 404 `project not found`；其他错 → 500），成功后 `projectID = agent.ProjectID`；请求显式给了别的项目（`projectID.Bytes != agent.ProjectID.Bytes`）→ 400 `agent belongs to another project`；显式且一致 → 放行。`createConversationRequest.ProjectID` 注释补充「缺省时若 agent 绑定了项目则由 agent 带出」。**与 design 的偏差（见 §3）**：自动带出分支不再把 `project = &row`（该指针在 `resolveAgentForTask` 之后无任何读点，赋值触发 ineffassign lint；FOR SHARE 锁保留到 commit，`projectID` 携带项目进入 insert，行为完全一致） |
| `internal/handler/project.go` | `DeleteProject`：`GetProjectForUpdate` 之后、`DeleteProject` 之前 `q.ListAgentsByProject(ctx, id)`（错误 → 500 `failed to delete project`）；`tx.Commit` 之后、`NotifyProjectDeleted` 之前，对每个 bound agent 置 `a.ProjectID = pgtype.UUID{}` 后 `NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(a))`（design §3.5：删除前读、提交后播、帧置零、agent 帧先于 project_deleted 帧） |
| `internal/handler/agent_test.go` | 新增 `TestAgentProjectBinding`（AC2/AC3 全量：create 绑定/未知 UUID/跨 workspace/非 UUID；PATCH 改绑、`""` 解绑读列、缺键不动；Nino 非空 → 400 且列仍 NULL） |
| `internal/handler/conversation_test.go` | 新增 `TestCreateConversationAgentProject`（AC5–AC9：推导、显式一致、冲突 400 不留痕、未绑定 agent 行为不变、推导对话的 turn claim 后 `cwd == P.RootPath` 且列 `project_id == P`） |
| `internal/handler/project_test.go` | 新增 `TestDeleteProjectRebindsAgents`（AC4：两个绑定 agent → DELETE 项目 → 204；行仍在且列 NULL；重播帧 `ProjectID == nil`；agent 帧先于 `ui:project_deleted`） |
| `internal/handler/ui_ws_test.go` | `fakeNotifier` 加 `seq` 计数字段 + `agentSeqs` / `deletedProjectSeqs` 切片（只加字段与记录，不改任何既有断言），用于跨类型帧顺序断言 |

## 2. 验证命令与实际输出

环境：`export PATH=$PATH:$HOME/go/bin:/usr/local/go/bin`、`TEST_DATABASE_URL=postgres://nontica:nontica@127.0.0.1:5434/nontica?sslmode=disable`。

### 迁移往返（步骤 1.5，AC1）
```
$ make migrate && make migrate-down && make migrate
2026/12/08 21:43:12 applied 017_agent_project
2026/12/08 21:43:12 rolled back 017_agent_project
2026/12/08 21:43:12 applied 017_agent_project

$ docker exec nontica-postgres-tmp psql -U nontica -d nontica -t -c \
  "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1;"
 017_agent_project

$ psql "\d agent" | grep project_id
 project_id            | uuid                     |           |          |
```

### make sqlc
```
$ make sqlc && git status --short pkg/db/generated
sqlc generate
 M pkg/db/generated/agent.sql.go
 M pkg/db/generated/models.go
 M pkg/db/generated/project.sql.go
# diff 只涉及 Agent / Project（ProjectID / UnsetProject / ListAgentsByProject / GetProjectInWorkspace）
```

### build / vet / fmt / lint
```
$ go build ./... && go vet ./... && echo VET_OK
VET_OK

$ gofmt -l ./cmd ./internal ./pkg
（无输出，全部已格式化）

$ golangci-lint run ./internal/handler/ ./pkg/...
golangci-lint: 1 issues in 1 files   ← 唯一 1 条是 internal/handler/issue_test.go 的 govet shadow
  issue_test.go (1 issues)           ← 基线问题：git show HEAD 与工作区 diff 为空，
    → if got := listIssues(...)        本次未触碰该文件；未加 //nolint
$ golangci-lint run ./pkg/...
golangci-lint: No issues found
```
本次引入的 ineffassign（推导块 `project = &row` 无读点）已修复（见 §3 偏差 1），修复后 handler 包 lint 只剩上述基线 1 条。

### handler 全量（含三个新用例）
```
$ go test ./internal/handler/ -count=1
Go test: 198 passed in 1 packages
（前一次输出为 ok nontica/internal/handler 4.673s — 198 个全绿，含新增
  TestAgentProjectBinding / TestCreateConversationAgentProject / TestDeleteProjectRebindsAgents，
  以及回归 TestCreateConversationProjectless / TestConversationCRUD / TestSendMessage* / TestClaimProjectless*）

$ go test ./internal/handler/ -run 'TestAgentProjectBinding|TestCreateConversationAgentProject|TestDeleteProjectRebindsAgents' -count=1 -v
--- PASS: TestAgentProjectBinding (0.03s)
--- PASS: TestCreateConversationAgentProject (0.04s)
--- PASS: TestDeleteProjectRebindsAgents (0.02s)
```

### 不回归（cmd/nontica + daemon）
```
$ go test ./cmd/nontica/ -count=1
ok  nontica/cmd/nontica  0.168s
$ go test ./internal/daemon/ -count=1
ok  nontica/internal/daemon  2.074s
```
（daemon 的 node 测试在并行工作者更新 `assets_issue_tools_node_test.go` 后全绿，包括它的 `TestAssetsIssueToolsNodeAgentProjectBinding`。）

## 3. 与 design.md 的偏差

1. **`CreateConversation` 推导块不再写 `project = &row`**（design §3.4 代码为 `projectID, project = agent.ProjectID, &row`）。原因：`project` 指针在 `resolveAgentForTask` 之后没有任何读点（agent 已解析完，insert 只用 `projectID`），赋值是死存储，`golangci-lint` 的 ineffassign 直接报错（门槛 0 issues 且禁止 //nolint）。**FOR SHARE 锁保留**——`GetProjectForShare` 在同一事务里执行，行锁活到 commit，404/500 分支与 workspace 防御检查（`row.WorkspaceID != ws.ID`，防直连 DB 改绑定绕过校验）逐字保留，可观察行为与 design 完全一致。测试断言推导对话的 turn `cwd == P.root_path`、`project_id == P`，证明等价。
2. 无其他偏差。implement.md 步骤 2.1 要求 helper 处理 `""` → 「无效 UUID + true」、错误文案、`UpdateAgent` 两个 guard 的顺序（rename guard 之后、runtime 校验之前）均按文档落实。

## 4. 遗留问题 / 给前端、CLI、工具实现者的注意事项

### 最终 JSON 契约（以此为准）
- `agentResponse`：新增可选键 **`project_id`**（`*string` + `omitempty`）。**未绑定时键整个省略**（不是 `null`）——与 `runtime_id` 同款；前端类型应为 `project_id?: string | null`，读侧用 `agent.project_id ?? ''`。
- `ui:agent` 帧、`ui:snapshot.agents`、`POST/PATCH .../agents` 响应都走同一个 `newAgentResponse`，无需分别适配。删项目的重播帧同样省略该键（服务端已把帧内 ProjectID 置零）。
- `POST .../agents` 请求：`project_id` 缺省 / `null` / `""` 都是不绑定；非空必须是**本 workspace 内存在的项目 UUID**。
- `PATCH .../agents/{id}` 请求三态：**键不出现 = 不改；`""`（或 `null`，JSON null 解到 Go 的 `""`? 不——`null` 解成 nil 指针 = 不改；真正解绑要发 `""`）**。⚠️ 注意细节：Go 侧 `ProjectID *string`，JSON `null` → nil → **视为「键不出现」（不改）**，不是解绑；`""` 才是解绑。desktop 的 `UpdateAgentInput.project_id` 用 `''` 表达解绑即可，别发 `null`。
- 错误文案（逐字）：`project_id must be a UUID`（400）、`project not found`（400，跨 workspace 同款，不泄露存在性）、`failed to load project`（500）、`the workspace agent cannot be bound to a project`（400，仅 PATCH 工作区 agent 且非空 project_id 时）、`agent belongs to another project`（400，对话创建冲突）、`project not found`（404，对话推导时 agent 绑定的项目丢失/跨 workspace）。

### 对话推导（前端需要知道的语义）
- `POST .../conversations {agent_id}`（不带/空 `project_id`）且该 agent 绑定了项目 P → 对话落在 P（响应 `project_id == P`）；agent 未绑定或 Nino → 工作区对话（`project_id: null`），行为不变。
- 显式 `project_id` 与 agent 绑定不一致 → 400 `agent belongs to another project`，**不留任何行**；一致或未绑定 → 照常。前端「服务端会拒绝不一致」的 toast 依赖现有错误处理即可。
- 推导只跟随**显式 agent_id**：`{project_id}` 缺省且没给 `agent_id` 时走 Nino（永不绑定），不会有意外的项目带出。
- 自动带出的对话后续 turn 是普通项目任务：`cwd == P.root_path`、`project_id == P`（AC9 已断言）。

### 删项目（桌面 store 无需额外逻辑）
- `DELETE .../projects/{id}` 成功后，服务端先为每个原先绑定的 agent 推 `ui:agent`（帧内已无 `project_id` 键），再推 `ui:project_deleted`。store 按 `ui:agent` 正常 upsert 即可拿到解绑后的行；**不要**在 `ui:project_deleted` 分支里手动清 `agent.project_id`（两处维护会漂移）。

### 工具 / CLI 实现者
- `nontica_api.create_agent` 的缺省绑定（缺省 = 当前对话项目）是**工具侧行为**，服务端只按收到的 `project_id` 校验；工具把缺省值显式放进 body 即可，服务端不区分来源。
- CLI `agent update --project`：解绑必须发**空字符串** `project_id: ""`（不是省略键）；对 Nino 发非空 → 400 `the workspace agent cannot be bound to a project`（解绑 `""` 对 Nino 是幂等 200，故意放行以便 `--project ""` 不炸）。
- `GetProjectInWorkspace` 是新增的 workspace 限定查询；agent 绑定校验用的是它而不是 `GetProject` + 手动比对，跨 workspace 的项目 id 一律 400 `project not found`（与 runtime_id 同款语义）。
- sqlc 参数：`UpdateAgentParams.UnsetProject bool` + `ProjectID pgtype.UUID`；`CreateAgentParams.ProjectID pgtype.UUID`（零值 = NULL = 不绑定）；`db.Agent.ProjectID` 用 `.Valid` 判断绑定。

### 环境注意事项（给在本机跑测试的人）
- 本机 **5433 端口当前被另一个项目（erp）的 Postgres 容器占用**，nontica 官方的 `nontica-postgres`（compose 端口 5433）起不来。本次临时用 `docker run -d --name nontica-postgres-tmp -p 127.0.0.1:5434:5432 -v deploy_nontica_pg:/var/lib/postgresql/data -e POSTGRES_PASSWORD=nontica postgres:17-alpine` 把 nontica 数据卷挂到 5434，测试经 `TEST_DATABASE_URL=postgres://nontica:nontica@127.0.0.1:5434/nontica?sslmode=disable` 跑。erp 容器释放 5433 后可直接 `docker start nontica-postgres` 回到标准路径，并删掉 `nontica-postgres-tmp`。
- git stash 事故说明：本会话中途一次 `git stash` / 失败的 `git stash pop` 短暂卷入了并行工作者未提交的 desktop/daemon 文件；已用 stash commit（e3c0848）按文件完整恢复，最终 `git status` 里 desktop/、cmd/、internal/daemon/ 的改动全部是并行工作者的工作 + 本次恢复，backend 步骤 1–4 的文件只含本报告 §1 清单的内容。无数据丢失。
