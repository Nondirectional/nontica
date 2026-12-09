# Agent 绑定到项目（工作区 Agent 除外）

## Goal

新建对话今天要**同时选项目和 Agent**。本任务让用户创建的 agent 可以记住自己属于哪个项目（`agent.project_id`，可空；工作区 agent / Nino 永远不绑定），从而在新建对话时**只选 Agent 就够了**：选了绑定项目的 agent，项目自动带出；agent 属于哪个项目写在它自己的指令里即可。

这是「省一步操作」，不是权限隔离（D1）：绑定在对话路径之外是纯信息，issue 下仍可选任意 agent。

## Background（已确认的代码事实）

- `agent.workspace_id UUID NOT NULL REFERENCES workspace ON DELETE CASCADE`（`pkg/db/migrations/008_workspace_project.up.sql`），**没有 `project_id`**；agent 目前只有工作区一层归属。
- 工作区 agent 的身份是 `agent.system_key = 'nino'`（迁移 007 / 008），由 `ensureNino` 懒创建（`internal/handler/nino.go:33`），每个 workspace 一行；不可改名、不可删（`internal/handler/agent.go:314`、`internal/handler/agent_delete.go:41`）。
- 项目与 agent 之间现有的唯一关系是反向的 `project.default_agent_id`（无 FK，`008_workspace_project.up.sql`），一个项目只能指向一个 agent。
- 对话：`POST .../conversations {project_id?, agent_id?, title?}`（`internal/handler/conversation.go:154`）。`project_id` 缺省 / null / `""` = 工作区对话；agent 由 `resolveAgentForTask`（显式 → 项目默认 → Nino）在创建时固定。**对话的 `project_id` 决定每一轮 task 的 `cwd`**（`project.root_path`；工作区对话为 `~/.nontica/workspaces/<workspace_id>/`）。
- Agent 选取链（显式 `agent_id` → `project.default_agent_id` → Nino）出现在：`internal/handler/task.go:197`（`resolveAgentForTaskCtx`）、`internal/handler/conversation.go:154`、`internal/handler/comment.go:333`（`resolveCommentAgent`）、`internal/handler/autorun.go:240`（以 issue 的默认 agent 为准）。
- issue 的 run `cwd` 恒为 `issue.cwd`（`internal/handler/comment.go:397`），与 agent 无关；`POST /tasks` 的 `cwd` 恒为 task 所属项目的 `root_path`（`internal/handler/task.go:128`）。
- 所有「显式 agent_id」校验只检查 workspace 归属：`workspaceAgentID`（`internal/handler/project.go:345`）、`resolveAgentForTaskCtx`、`resolveCommentAgent`。
- 桌面端新建对话 `NewConversationDialog.tsx`：项目缺省选第一个项目（`projects[0]`，L36-40），Agent 缺省「不指定」（L52），Agent 下拉直接用 `useAgents()` 全量列出（L130）。其余 agent 选择器同样全量：`NewIssueDialog.tsx:38`、`IssueDetail.tsx:102`、`ProjectDialog.tsx:70`。
- Agents 页 `AgentsPage.tsx:32` 平铺一张表，只有「工作区」徽章（L127）；`AgentDialog.tsx` 的 `FormState` / `emptyForm` / `formFromAgent` / `diffAgentForm` / `handleSubmit` 管理创建与编辑。
- 人类 API：`POST/PATCH .../agents`（`internal/handler/agent.go`），请求体 `createAgentRequest` / `updateAgentRequest`，sqlc 参数由 `updateAgentParams` 映射（指针字段：缺省不改、`""` 清除），响应由 `newAgentResponse` / `agentResponse`（`internal/handler/handler.go:214,281`）拼装；创建 / 更新广播 `ui:agent`。
- `UpdateAgent` 查询用 `COALESCE` + `clear_*` / `unset_runtime` 标志表达三态（`pkg/db/queries/agent.sql`；规范见 `.trellis/spec/backend/database-guidelines.md` §Partial update）。
- CLI：`cmd/nontica/agent.go`（create / list / update / delete；list 打印 KEY 列标识工作区 agent，**没有 `get` 子命令**）；`resolveAgentIDIn` 按「名称或 id」解析 agent，`resolveProjectRef`（`cmd/nontica/workspace_resolve.go:89`）按「id / name / root_path」解析项目。`conversation create --agent` 不带 `--project` 时为工作区对话。
- 对话内工具 `nontica_api`（`internal/daemon/assets/nontica-issue-tools.js`）：`create_agent` / `list_agents` / `update_agent` / `delete_agent`，只处理 name / model / thinking_level / instruction / max_concurrent_tasks / followup_suggestions；工具侧已有 `projectId = NONTICA_PROJECT_ID`（L12，当前 run 的项目，工作区对话为空串）。
- 删 agent：`DeleteAgent` 在一个事务里先 `ClearDefaultAgent` 再删行（`internal/handler/agent_delete.go:70`）；有活跃任务 / 未归档对话时 409。
- 删项目：`DeleteProject`（`internal/handler/project.go:291`）校验无活跃任务后删行，DB 级联到 task / issue / conversation；不涉及 agent。桌面端 store 在 `ui:project_deleted` 时清理项目及关联行（`desktop/src/renderer/src/store/realtime.ts:760`）。
- `task.agent_id` 与 `project.default_agent_id` 刻意不加 FK（历史任务保留 agent_id）；ownership 树上的关系用 `ON DELETE CASCADE` 的真实 FK（`.trellis/spec/backend/database-guidelines.md` §Migrations）。
- sqlc：`make sqlc` 重新生成 `pkg/db/generated`（已提交）；迁移文件 `NNN_short_name.up.sql` + `.down.sql`，下一个编号 `017`。

## Requirements

### R1 数据模型

- R1.1 新增迁移 `017_agent_project`：`agent.project_id UUID NULL REFERENCES project(id) ON DELETE SET NULL`，索引 `agent (project_id)`。
- R1.2 现有 agent 的 `project_id` 全部为 NULL（工作区级），无需回填；down 迁移删列与索引。
- R1.3 工作区 agent（`system_key` 非空）的 `project_id` 必须为 NULL：API 层拒绝（见 R2.3）。

### R2 人类 API（`.../agents`）

- R2.1 `POST .../agents` 接受可选 `project_id`：缺省 / null / `""` = 不绑定；非空必须是本 workspace 内存在的项目，否则 400 `project not found`（与 `runtime_id` 不存在同款 400，不泄露跨 workspace 项目存在性）。
- R2.2 `PATCH .../agents/{id}` 接受可选 `project_id`，三态：键不出现 = 不改；`""` = 解绑；非空 = 改绑（校验同 R2.1）。**JSON `null` 与键不出现同义（= 不改）**：Go 侧 `*string` 把 `null` 解成 nil 指针，与「缺键」不可区分；解绑只能发 `""`（评审 N2 后按实现为准修正，原稿写作「`""` / null = 解绑」）。
- R2.3 对工作区 agent 设置非空 `project_id`（create 不适用——Nino 只由 `ensureNino` 创建；PATCH 适用）→ 400 `the workspace agent cannot be bound to a project`。
- R2.4 agent 响应（`agentResponse`、`ui:agent` 帧、`ui:snapshot.agents`）新增 `project_id`（未绑定时省略或 null）。
- R2.5 删除项目时，DB FK 自动把绑定在该项目上的 agent 的 `project_id` 置空（D6）；handler 不需要额外逻辑。

### R3 对话创建推导（核心）

- R3.1 `POST .../conversations` 的 agent 解析顺序不变（显式 `agent_id` → 项目默认 → Nino）。
- R3.2 **请求未给 `project_id`（缺省 / null / `""`）且解析出的 agent 绑定了项目 → 对话的 `project_id` 取 agent 绑定的项目**（自动带出）。
- R3.3 **请求显式给了 `project_id` 且解析出的 agent 绑定了**另一个**项目 → 400 `agent belongs to another project`**（D4）。两者一致或 agent 未绑定 → 照常。
- R3.4 agent 未绑定（含 Nino）→ 行为完全不变：给了项目就是项目对话，没给就是工作区对话。
- R3.5 自动带出时，该项目必须在当前 workspace 内且可加载（`GetProjectForShare`，与现有路径同一把锁）；跨 workspace / 已删除 → 404 `project not found`。

### R4 桌面端

- R4.1 `Agent` 类型与 API 输入类型增加 `project_id`（`desktop/src/shared/protocol.ts`、`api/client.ts`）。
- R4.2 `AgentDialog`：新增「所属项目」Select（选项：不绑定 + 当前 workspace 的项目列表）；工作区 agent 编辑时该字段禁用并提示「工作区 agent 不绑定项目」。`diffAgentForm` 把变化放进 PATCH。
- R4.3 `AgentsPage` 表格新增「项目」列（显示项目名，未绑定显示「—」）。
- R4.4 `NewConversationDialog`：
  - Agent 下拉的每个选项附带项目信息（绑定项目的 agent 显示 `名称 · 项目名`）。
  - 选中绑定项目的 agent 时，项目字段自动填充为该项目并显示；用户仍可改选其他项目（服务端会按 R3.3 拒绝不一致）。
  - 选中 Nino / 未绑定 agent 时，项目字段恢复为用户此前选择或原缺省（首个项目 / 工作区对话）。
  - 提交时若选中的 agent 绑定了项目且项目字段与其一致，可只发 `agent_id`（服务端推导）；实现上任选其一，但 UI 必须让用户看到对话将落在哪个项目。

### R5 `nontica_api` 工具（`internal/daemon/assets/nontica-issue-tools.js`）

- R5.1 `create_agent` 接受可选 `project_id`；缺省 = 当前对话所在项目（`projectId` 非空时），工作区对话缺省不绑定。非空 `project_id` 必须是 `list_projects` 返回过的 id 形状（字符串），服务端负责存在性校验。
- R5.2 `list_agents` 每行标出所属项目：`… — project <name>`（名称从已有的项目列表接口取；取不到时显示 id），未绑定不标。
- R5.3 `update_agent` 接受可选 `project_id`（`""` 解绑）；工具描述文案同步。

### R6 CLI（`cmd/nontica/agent.go`）

- R6.1 `agent create --project <id|name|root_path>`（复用 `resolveProjectRef`），不带 = 不绑定。
- R6.2 `agent update <id> --project <ref>` 改绑；`--project ""` 解绑。
- R6.3 `agent list` 新增 PROJECT 列（项目名；`-` 表示未绑定）；`agentView` 增加 `ProjectID`。
- R6.4 `conversation create --agent` **不做**项目推导（D9）：`--project` 仍显式，缺省仍为工作区对话。但 CLI 若只给 `--agent` 且该 agent 绑定了项目，服务端会按 R3.2 自动带出——这是服务端行为，CLI 输出里把最终项目打印出来即可。

## Decisions（访谈结论）

- **D1 — 目标是省一步操作，不是权限隔离。** 不按项目过滤任何选择器。
- **D2 — 绑定 = agent 记住自己的项目（`agent.project_id`，可空）。** 工作区 agent 永远不绑定。
- **D3 — 对话创建交互：Agent 为主，项目自动带出（选项 ①）。** 未绑定 agent 行为不变。
- **D4 — 显式 `project_id` 与 agent 绑定的项目不一致 → 400 拒绝（选项 a）。**
- **D5 — 传播范围：只做对话路径。** issue、项目默认 agent 的行为不改；绑定在对话之外是纯信息。
- **D6 — 删除项目：绑定的 agent 解绑回工作区（`ON DELETE SET NULL`），不删 agent。**
- **D7 — 解绑 / 改绑已有的 agent 不做限制。** 已有对话的 `project_id` / `agent_id` 创建时已固定。
- **D8 — `nontica_api` 工具纳入**：`create_agent` 可选 `project_id`，缺省 = 当前对话所在项目；`list_agents` 标出所属项目。
- **D9 — CLI 纳入（最小）**：`--project` flag + PROJECT 列；`conversation create --agent` 不做 CLI 侧推导。

## Acceptance Criteria

> 收尾记录（2026-12-10）：AC1–AC15 全部达成。评审 PASS-with-nits（N1–N9 已处置，见 `research/review-report.md`）；提交为 `8b9e051`（db）、`5149da0`（api）、`ac030cc`（tools/CLI）、`d805386`（desktop）、`31c340c`（docs）。

### 数据与 API

- [x] AC1 迁移 017 在空库与已有数据的库上都能应用；`make migrate-down` 可回滚；`make sqlc` 无 diff。
- [x] AC2 `POST .../agents {name, project_id}` 创建出的 agent 响应带 `project_id`；`project_id` 为不存在的 UUID / 其他 workspace 的项目 → 400；`""` / 缺省 → 不绑定。
- [x] AC3 `PATCH .../agents/{id} {project_id: "<id>"}` 改绑、`{project_id: ""}` 解绑、键不出现不改、`{project_id: null}` 不改；`{"runtime_id":"","project_id":""}` 一次 PATCH 同时解绑两者（读两列）；对 Nino 发非空 `project_id` → 400。
- [x] AC4 删除项目后，原先绑定在该项目上的 agent 仍在，且 `project_id` 为 NULL（handler 测试断言列值，不只是状态码）。

### 对话推导

- [x] AC5 agent 绑定项目 P，`POST .../conversations {agent_id}` 不带 `project_id` → 201，`conversation.project_id == P`，`agent_id == 该 agent`。
- [x] AC6 同一 agent，`POST .../conversations {agent_id, project_id: P}` → 201（一致）。
- [x] AC7 同一 agent，`POST .../conversations {agent_id, project_id: Q}`（Q ≠ P）→ 400 `agent belongs to another project`，且不留下任何 conversation 行。
- [x] AC8 未绑定 agent 与 Nino：三种 `project_id` 写法的既有行为不变（现有 `TestCreateConversationProjectless` 等继续通过）。
- [x] AC9 自动带出的对话，其后续 turn 的 task `cwd == P.root_path`、`project_id == P`（沿用 `TestSendMessageProjectlessCwd` 的断言方式）。

### 桌面端

- [x] AC10 Agents 页显示「项目」列；AgentDialog 能选择 / 修改 / 清空所属项目，并以正确的 PATCH 体提交（`""` 解绑）。
- [x] AC11 新建对话：选中绑定项目的 agent 后，项目字段自动变为该项目；提交后创建的对话落在该项目。
- [x] AC12 新建对话：选中 Nino / 未绑定 agent 时项目字段不被改写为某个绑定项目。
- [x] AC13 现有 vitest 套件（`AgentDialog.test.tsx`、`AgentsPage.test.tsx`、`NewConversationDialog.test.tsx`、`realtime.test.ts`、`client.test.ts`）全部通过并有覆盖新行为的用例。

### 工具与 CLI

- [x] AC14 `nontica_api.create_agent` 不带 `project_id` 时在项目对话里建出的 agent 属于当前项目；在工作区对话里建出的 agent 不绑定；`list_agents` 输出带项目标注（`assets_issue_tools_node_test.go`）。
- [x] AC15 CLI `agent create/update --project` 能绑定 / 改绑 / 解绑；`agent list` 显示 PROJECT 列（`go test ./cmd/nontica/...`）。

## Out of Scope

- 按项目过滤 issue / 项目默认 agent 的 agent 选择器（D5）。
- 服务端在 issue / 评论 / 项目默认 agent 路径上校验「agent 项目 = 所在项目」（D5）。
- agent 绑定项目时固定 `cwd`（issue run 的 `cwd` 仍由 issue 决定）。
- 多个项目绑定到一个 agent（`project_id` 是单值）。
- CLI `conversation create` 侧的项目推导与交互改动（D9）。
- Android 客户端（12-07 父任务）对 `project_id` 的消费——由那边的子任务按本任务的 API 契约实现。
