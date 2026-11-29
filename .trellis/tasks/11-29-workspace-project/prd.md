# 工作区与项目：引入 workspace / project 两层实体，统一 task / issue 的目录归属

## Goal

为 nontica 落实「工作区 / 项目」概念。当前项目维度只是散落在每个 `task` / `issue` 上的 `cwd` 字符串，没有实体、没有列表、没有默认值；「workspace」一词也只用于 Nino（工作区 agent）和 daemon 本地状态目录。本任务引入 **workspace ⊃ project** 两层实体：

- **workspace** = 人的隔离空间（agent 池、project、task / issue 的命名空间），MVP 可多开可切换、无鉴权隔离；
- **project** = workspace 下的一个代码目录，承载项目级默认配置（默认 agent / instruction / context 文件），是 task / issue / （后续的）conversation 的必填归属，`cwd` 由此派生。

本任务是 `11-29-agent-chat` 的前置：完成后对话的 cwd / agent 问题（chat Q7）自然解决。

## Background（规划阶段核实的事实）

- nontica **没有工作区/项目实体**。「workspace」目前仅指：(1) 工作区 agent = Nino（`agent.system_key='nino'`，`UNIQUE`）；(2) daemon 本地状态目录 `~/.nontica/workspaces/`（终态 outbox / 日志，README:135「不再承载 worktree」）。
- `task.cwd` / `issue.cwd` 均 NOT NULL；issue 的 cwd 由 `validateIssueCwd` 在 **server 端**用 `os.Stat` 校验目录存在；task 的 cwd 校验同理（`internal/handler/task.go`）。
- 鉴权：human / daemon 各一个 **server 级**静态 token（`internal/config/config.go:17-18`；`HumanAuth` / `DaemonAuth` 中间件；WS token 走 `?token=`；CLI `--token` / `NONTICA_DAEMON_TOKEN`）。无成员 / 多租户概念（README:255）。
- daemon 连接是 server 级的（`/api/daemon/ws`），一个 daemon 注册 N 个 runtime（`agent_runtime`）；agent 可绑定 `runtime_id`；claim 事务按 runtime 槽位领取——全部全局。
- 路由：`cmd/server/main.go:133-172`，顶层 `/api/agents`、`/api/tasks`、`/api/issues`、`/api/runtimes`、`/api/ws`、`/api/daemon/*`。
- 任务在 `cwd` 原地执行，不建 worktree（README:257）；上下文文件写到 `<cwd>/.nontica/context/`，不清理（README:260）；daemon 在 cwd 缺失时走 `task has no cwd` 失败路径（`internal/daemon/daemon.go:610-615`）。
- 桌面端：`desktop/src/renderer/src/store/realtime.ts` 的 `AppView = 'tasks' | 'agents' | 'issues'`，AppRail 三入口（`App.tsx:115`）；`api/client.ts` 单例 `HumanApi` 绑定 supervisor 提供的 URL 与 token；CLI `cmd/nontica/main.go` 用 `NONTICA_SERVER_URL` + `--token`。
- **现有数据均为测试数据**（用户确认），不需要迁移兼容。

## Requirements

### 已确认决策（brainstorm 收敛）

- **W1 两层模型：workspace ⊃ project**。workspace = 人的隔离空间；project = workspace 下的代码目录。现状「单 workspace、静态 token」意味着 workspace 层已隐含存在，本任务将其显式化。
- **W2 MVP 包含多 workspace 可切换，但无鉴权隔离**。`POST /api/workspaces`、桌面端 workspace 切换器、所有列表按当前 workspace 过滤、CLI 可指定 workspace。静态 token 仍为 server 级，workspace 只是命名空间，不是安全边界；按 workspace 的 token / 成员 / 邀请不在范围。
- **W3 runtime 全局共享，agent 决定归属**。`agent_runtime` 不加 workspace_id；claim / orphan recovery / heartbeat 不变。`agent.workspace_id` NOT NULL；Nino 每个 workspace 一个（唯一约束改为 `(workspace_id, system_key)`）。task / issue 通过 `project_id → project.workspace_id` 归属。
- **W4 project = 目录 + 名称 + 默认 agent + 项目级 instruction + context_files**。字段：`project(id, workspace_id NOT NULL, name, root_path, default_agent_id?, instruction?, context_files JSONB?, created_at, updated_at)`。选了 project 的 task / issue / conversation：`cwd = root_path`，`agent_id = default_agent_id`（为空退回该 workspace 的 Nino），并注入 `project.instruction` 与 `project.context_files`。项目级 MCP / skills / 默认模型不做。
- **W5 强制关联 project，cwd 变为派生字段**。`task.project_id` / `issue.project_id` NOT NULL；`cwd` 不再由用户直接提供，始终 = `project.root_path`（保留 cwd 列作为派生快照以兼容 daemon 协议）。**不做旧数据迁移**。CLI `--cwd` 改为「按路径查找 project，不存在则报错」，并提供 `project create`。
- **W6 root_path 存在性不在创建时硬校验**。server 只校验「绝对路径、非空、规范化」；目录不存在由 daemon 在 task 运行时报错。桌面端可在 server 为本地时做存在性提示（非硬校验）。
- **W7 「当前 workspace」由客户端显式传递**。REST 全部迁移到 workspace 前缀：`/api/workspaces`（列表 / 创建），`/api/workspaces/{wid}/projects|tasks|issues|agents|...`；顶层 `/api/tasks`、`/api/issues`、`/api/agents` 直接切换（无兼容期）。桌面端顶栏 workspace 切换器，选中 id 持久化 localStorage；API 与 WS 订阅带 `workspace_id`。CLI `--workspace <id|name>` + `NONTICA_WORKSPACE`；`workspace use` 持久化留待后续。daemon 路由 `/api/daemon/*` 保持 server 级。
- **W8 首个 workspace 不自动创建**。server 启动不预建 workspace；桌面端首次打开显示「创建你的第一个 workspace」引导页；CLI 在无 `--workspace` 且 server 无任何 workspace 时给出明确错误与创建命令提示。
- **W9 删除为级联删除**。删 workspace → 级联删除其 project / agent（含 Nino）/ task / issue / task_message / task_supplement；删 project → 级联删除其 task / issue / task_message / task_supplement。运行中的 task 需先取消（409），与现有「只能删空闲 agent」语义一致。

### 功能需求

**Workspace**
- R1 `GET /api/workspaces` 返回全部 workspace（无分页，MVP 数量少）。
- R2 `POST /api/workspaces {name}` 创建；name 非空、trim；同名校验由 design 决定（建议 UNIQUE）。
- R3 `DELETE /api/workspaces/{id}` 级联删除（W9）；有任何 queued / dispatched / running task 时 409。
- R4 桌面端顶栏 workspace 切换器：列出所有 workspace、创建新 workspace、切换；选中 id 存 localStorage；首次打开无 workspace 时显示引导页（W8）。
- R5 WS 推送按 workspace 过滤：`ui:snapshot` / `ui:task` / `ui:messages` / `ui:issue` / `ui:agent` 等只推送当前 `workspace_id` 的事件；订阅时必须带 `workspace_id`，缺失则拒绝。

**Project**
- R6 `GET /api/workspaces/{wid}/projects`、`POST /api/workspaces/{wid}/projects {name, root_path, default_agent_id?, instruction?, context_files?}`、`PATCH /api/workspaces/{wid}/projects/{id}`（部分更新，COALESCE 模式）、`DELETE /api/workspaces/{wid}/projects/{id}`（级联，W9）。同一 workspace 内 `root_path` 唯一（409）。
- R7 `root_path` 校验：非空、绝对路径、规范化（`filepath.Clean`、去尾斜杠）；**不**检查目录存在（W6）。同一 workspace 内 `root_path` 唯一。
- R8 桌面端「项目」页：列表（名称 / 路径 / 默认 agent）、新建 / 编辑对话框（含 instruction 与 context 文件选择，复用现有 context 文件上传组件与限制：≤ 20 个、单个 ≤ 1 MiB、合计 ≤ 8 MiB）、删除。
- R9 `default_agent_id` 必须属于同一 workspace。

**Task / Issue 归属与派生**
- R10 `POST .../tasks {project_id, prompt, ...}`：`project_id` 必填；server 读取 project，填 `cwd = root_path`、`agent_id = req.agent_id ?? project.default_agent_id ?? 该 workspace 的 Nino`、`project_id`；响应含 `project_id`。
- R11 `POST .../issues {title, project_id, ...}`：同上派生 cwd / default_agent_id；任何创建 / 更新请求体携带 `cwd` 键一律 **400**（design §0）。
- R12 `POST .../issues/{id}/runs` 继承 issue 的 `project_id`；仍允许 `--cwd`/`cwd` 覆盖？**不允许**——cwd 只能来自 project。
- R13 项目级 instruction 注入：task 启动时 daemon 把 `project.instruction` 作为 `--append-system-prompt` 文件，顺序：agent.instruction → project.instruction → 任务级 prompt files（后者覆盖前者冲突处）。通过 `ClaimedTask` 新增 `project_instruction` 字段下发。
- R14 项目级 context_files：与任务级 context_files 合并后写到 `<cwd>/.nontica/context/`；同路径时任务级覆盖项目级。通过 `ClaimedTask` 新增 `project_context_files` 字段下发。
- R13/R14 的「叠加顺序 / 冲突规则」在 design.md 给出精确表。
- R15 `GET .../tasks` / `GET .../issues` / `GET .../agents` 等所有列表只返回当前 workspace 的记录；`ListTasks` 支持按 `project_id` 筛选。

**Nino（工作区 agent）**
- R16 每个 workspace 有且仅有一个 Nino（`system_key='nino'`）；`POST /api/workspaces/{wid}/agents/nino` 幂等 bootstrap（与现有 `/api/agents/nino` 同语义）；创建 workspace 时**不**自动创建 Nino，首个无 `agent_id` 的 task 到来时 lazy-create（沿用现有机制）。
- R17 Nino 不可删除（`workspace agent cannot be deleted`），排序在该 workspace 的 agent 列表首位。

**CLI**
- R18 新增 `nontica workspace list|create|delete`；`nontica project list|create|update|delete`（`--workspace` 必填或来自 `NONTICA_WORKSPACE`）。
- R19 `nontica task create` / `issue create` 改为 `--project <id|name|root_path>` 必填；`--cwd` 移除。
- R20 所有现有子命令接受 `--workspace`（或 env）；缺失时若 server 恰有 1 个 workspace 则自动使用，否则报错并列出候选。

## Acceptance Criteria

- [ ] AC1 数据模型：新 migration 创建 `workspace`、`project` 表；`agent`、`task`、`issue` 增加 NOT NULL 的 `workspace_id` / `project_id`（含索引与级联删除外键）；`agent` 的唯一约束为 `(workspace_id, system_key)`；`sqlc generate` 通过。
- [ ] AC2 Workspace API：`GET/POST /api/workspaces`、`DELETE /api/workspaces/{wid}` 行为符合 R1–R3；删除有活跃 task 的 workspace → 409；级联删除后 `task_message` / `task_supplement` 无残留。
- [ ] AC3 Project API：CRUD 符合 R6–R9；`root_path` 非绝对 / 空 → 400；不存在的目录可创建（W6）；跨 workspace 的 `default_agent_id` → 400；同 workspace 重复 `root_path` → 409。
- [ ] AC4 Task / Issue 派生：`POST .../tasks` 带 `project_id` 后，task 的 `cwd == project.root_path`、`agent_id` 按 R10 优先级解析、`project_id` 落库；`issue run` 继承 project；`cwd` 不可被请求覆盖。
- [ ] AC5 项目级配置注入：task 运行时 `ClaimedTask` 含 `project_instruction` / `project_context_files`；daemon 注入顺序符合 design；pi 的 system prompt 中 project.instruction 出现在 agent.instruction 之后；`<cwd>/.nontica/context/` 同时含项目级与任务级文件，冲突时任务级覆盖。
- [ ] AC6 Nino per-workspace：两个 workspace 各自 lazy-create Nino，`system_key` 唯一约束生效；`ListAgents` 按 workspace 过滤且 Nino 置顶；Nino 不可删。
- [ ] AC7 列表隔离：workspace A 的 task / issue / agent / project 在 workspace B 的列表中不可见；WS 订阅带 `workspace_id`，A 的事件不会推给 B 的订阅者。
- [ ] AC8 桌面端：顶栏切换器可创建 / 切换 workspace（持久化）；无 workspace 时显示引导页；项目页 CRUD 可用；新建任务 / issue 对话框改为「项目选择器」（必填），不再有 cwd 输入框；task / issue 详情显示所属项目。
- [ ] AC9 CLI：`workspace` / `project` 子命令可用；`task create --project` 必填，`--cwd` 已移除；`--workspace` / env 生效；单 workspace 自动选用、多 workspace 缺失时报错列候选。
- [ ] AC10 旧路径移除：`/api/tasks`、`/api/issues`、`/api/agents`（顶层）返回 404；README / CLI help 同步更新。
- [ ] AC11 测试：Go 端 handler / service / daemon 测试覆盖上述 AC（含 `-race`）；桌面端 vitest 覆盖切换器、引导页、项目页、项目选择器；`sqlc`、`go vet`、`tsc --noEmit`、lint 全部通过。

## 约束与非目标

- 不做：按 workspace 的鉴权 / token / 成员 / 邀请；runtime 独占；项目级 MCP / skills / 模型；`workspace use` 持久化；旧数据迁移；conversation（在 `11-29-agent-chat` 中做，但本任务的 schema 需为其预留 `conversation.project_id` 的落点——design 说明即可，不建表）。
- 保持：daemon 协议尽量少改（只加字段，不改已有字段语义）；静态 token 模型；任务原地执行不建 worktree。

## Notes

- 本任务是 `11-29-agent-chat` 的前置；完成后回到该任务，把 D3 / D4 / Q7 改写为「对话归属 project」，收敛其 PRD。
- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
