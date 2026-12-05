# Design: nontica_api 扩展 agent / task / issue 管理 actions

任务：`.trellis/tasks/12-04-nontica-api-agent-autorun-task-issue-actions` · 状态：planning

## 0. 一句话

在既有静态扩展资产 `internal/daemon/assets/nontica-issue-tools.js` 上**纯增量**扩展模型侧工具面：`nontica_api` 从 4 个 project action 扩到 11 个，`nontica_run_issue` 回传 `task_id`；server 侧唯一改动是 `ListIssues` 加 `project_id` 过滤。

## 1. 边界

| 层 | 改动 | 不改 |
|---|---|---|
| JS 资产（主战场） | `nontica_api` +7 action；`nontica_run_issue` 文案带 task_id | `nontica_create_issue`、MCP 扩展、env 契约、`callServer` 运行时 |
| Go server | `ListIssues` 查询加 `project_id` narg + handler 解析 + sqlc 重新生成 | 其余 handler 零改动（全部复用现有端点） |
| Go daemon | brief 文案（`prompt_files.go:39/:47`） | 编排、env、解包器 |
| 测试 | node harness 扩展；handler 测试加 `project_id` 过滤用例 | — |
| pi 上游 | 零改动 | — |

依据：`.trellis/tasks/12-04-nontica-api-agent-autorun-task-issue-actions/research/human-api-contracts.md`（HTTP 契约 + 23 条 JS 调用惯例）。

## 2. 工具面（终态）

### 2.1 `nontica_run_issue`（独立 direct，增强）

POST comments 响应含 `run: taskResponse`（dispatch ≠ none 时）。文案从 `'Run <dispatch> on issue <id>'` 改为带 id：

```
dispatch=queued : Comment folded into the queued run <task_id> on issue <issue_id>.
dispatch=running: Comment folded into the running run <task_id> on issue <issue_id>.
dispatch=new    : Started run <task_id> on issue <issue_id>. Poll it with nontica_api get_task.
dispatch=none   : Comment left on issue <issue_id>.
```

`run` 缺席时降级为旧文案（不构造假 id）。这给 C 组 `get_task` 提供了 id 来源。

### 2.2 `nontica_api` action 全集（11 个）

**A. Agent（4）**

| action | HTTP | 入参 | 出参文案 |
|---|---|---|---|
| `create_agent` | `POST /agents` → 201 | `name`(必填) / `model` / `thinking_level` / `instruction` / `max_concurrent_tasks` / `followup_suggestions` | `Created agent <id> — <name>` + 一句「用 update_agent 调整」 |
| `list_agents` | `GET /agents` | — | 一行一条：`<id> — <name> — model=<m> thinking=<t> max=<n>`；缺席字段渲染 `(default)`；workspace agent 标 `(workspace agent)`；标当前 agent `(current)` |
| `update_agent` | `PATCH /agents/{id}` | `agent_id`(必填) + 上表任意子集 | 只描述本次改了什么（沿用 update_project 惯例） |
| `delete_agent` | `DELETE /agents/{id}` → 204 | `agent_id` | `Deleted agent <id>.`；description 写 **不可恢复** + confirm with the user first |

白名单硬边界（R2）：`mcp` / `mcp_enabled` / `mcp_inherit_pi` / `extensions_inherit_pi` / `skills` / `runtime_id` 六个字段**不出现在 schema、不透传**——`createAgent` / `updateAgent` 的 body 构造函数只捡白名单键（显式列举，不是黑名单过滤），所以即使模型传了也被静默丢弃；`nonticaApiValidationError` 对显式传入的越界键返回 isError：`update_agent: runtime_id is not settable through this tool`。server 侧校验原样透传（`name must not be empty`、`max_concurrent_tasks must be at least 1`、`model must be one of the runtime's available models`、工作区 agent `cannot be renamed`）。

空串语义（与 server 一致，description 里写明）：`model` / `thinking_level` / `instruction` 传 `""` = 清除（列置 NULL）；其余键缺席 = 不动。`thinking_level` 枚举 `off|minimal|low|medium|high|xhigh`，JS 侧先校验（server 不校验枚举）。

**B+D. Issue（2）**

| action | HTTP | 入参 | 说明 |
|---|---|---|---|
| `list_issues` | `GET /issues?project_id=&status=&limit=&offset=` | `project_id` / `status` / `limit` / `offset` | project 内运行且未显式传 `project_id` 时默认带当前 project；status ∈ `open/in_progress/in_review/done/cancelled`；一行一条 `<id> — [<status>] <title> — auto_run=<on/off>` |
| `update_issue` | `PATCH /issues/{id}` | `issue_id`(必填) + `title` / `description` / `status` / `default_agent_id` / `auto_run` | B 组落点 = `auto_run` 布尔；`status` 走 server 迁移白名单（409 `cannot move issue from X to Y` 原样透传） |

`list_issues` 空结果文案区分：工作区无 issue / 本 project 无 issue / 该 status 无 issue。

**C. Task（1）**

| action | HTTP | 入参 | 说明 |
|---|---|---|---|
| `get_task` | `GET /tasks/{id}` | `task_id`(必填) | 见 §3 |

### 2.3 action 分组与 schema

11 个 action 仍在一个 `nontica_api` 里（不拆工具）：低频管理类共享一个入口，`action` 枚举是唯一必填项。description 按「project / agent / issue / task」四组分段，每组一句话 + 各 action 语义与风险。schema 的 `properties` 扁平并列（沿用惯例 20），字段 description 前缀标注归属 action。

**同名异义字段的处理**：`agent_id` / `issue_id` / `task_id` / `project_id` 四个 id 键语义唯一，直接复用；`name`（agent 与 project 都用）、`description`（issue 用）、`title`（issue 用）、`status`（issue 用）、`limit` / `offset`（issue 用）、`instruction`（agent 与 project 都用）按字段 description 写清各 action 下的含义。`nonticaApiValidationError` 按 action 分支校验各自必填项。

## 3. `get_task` 返回形状

```
task <id> — <status> — source=<source> — agent=<agent_id>[ — issue=<issue_id>]
[attempt <attempt>/<max_attempts>]
[failed: <failure_reason> — <error>]            ← 仅 failed
[output]
<result.output 前 4000 字符>
[output truncated: N chars total; the full report is in the task's run_result comment on the issue]
```

- 非终态（queued / dispatched / running）：只回头两行 + `Still running; poll again later with get_task.`，不取 output
- 终态 completed：output 存在才截断；短于 4000 原样
- 终态 failed / cancelled：`failure_reason` / `error` 存在则带；output 仍带（failed 的 run 也可能有部分报告）
- 截断只发生在 JS 资产层（server 落库无截断，`human-api-contracts.md` §3）

## 4. server 侧改动：`ListIssues` 加 `project_id`

```sql
-- pkg/db/queries/issue.sql
-- name: ListIssues :many
SELECT * FROM issue
WHERE workspace_id = @workspace_id
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY updated_at DESC
LIMIT @lim OFFSET @off;
```

- handler（`internal/handler/issue.go:206-252`）：在 `status` 之后解析 `project_id`，`parseUUID` 失败 → 400 `project_id must be a UUID`（照搬 `ListTasks` 的 `task.go:272-277` 写法）
- `sqlc generate` 后 `ListIssuesParams` 多一个 `ProjectID pgtype.UUID`；两个现有调用方（`issue.go:211`、`ui_ws.go:82`）零值兼容，无需改
- desktop / CLI 不传参 = 旧行为，零影响
- `DELETE`/`GetIssue` 等其它 issue 端点不动

## 5. brief 文案（`prompt_files.go:39 / :47`）

`可用工具：…` 段落里 `nontica_api` 的括号说明从 4 个 action 扩到 11 个，每个一句话，保持现有中文风格（顿号分隔、`**不可恢复**` 加粗、结尾「用户明确要求…时使用；日常问答不要调用」）。新增一句 `get_task` 用法引导：「`nontica_run_issue` 返回 run id 后，用 `nontica_api` 的 `get_task` 查询结果」。

## 6. 兼容性与回滚

- 每次任务都是新 pi 进程，无会话迁移负担
- server 改动是纯增量查询参数，可与 daemon 独立回滚；daemon 新资产对旧 server 只是 `list_issues` 的 `project_id` 被忽略（返回全量），降级可接受
- 无 DB schema 变更、无 wire 协议变更（`ClaimedTask` 不动）

## 7. 权衡记录

| 决策 | 备选 | 理由 |
|---|---|---|
| 11 action 仍单工具 | 拆成 project / agent / issue / task 四个工具 | Q2（上任务）已定单工具路线；11 个枚举值的误选成本由分组 description + per-action 校验兜底 |
| 白名单显式列举而非黑名单 | 黑名单过滤危险字段 | 新增危险字段时黑名单会漏；白名单新增字段需显式决策 |
| 越界键报错而非静默丢弃 | 静默丢弃 | 模型能知道「这个工具不管 runtime_id」，而不是以为改了 |
| `list_issues` server 加参数 | 客户端 filter | Q6 决议 b；精确、可分页；照搬 `ListTasks` 同形 narg，改动面小 |
| `get_task` 截 4000 保头 | 不截 / 取尾部 | Q5 决议；结论先行是 run 报告惯例 |
| `delete_agent` 上模型面 | 不上 | Q1 决议全开；409 保护（活跃任务/未归档对话）由 server 兜底 |

## 8. 风险与缓解

| 风险 | 缓解 |
|---|---|
| action 枚举 11 个，模型选错 | description 四组分段；校验错误文案列出全部合法 action；同名异义字段 description 写清归属 |
| `create_agent` 未绑 runtime → 跳过 model 校验 | 工具不开放 runtime_id，创建的 agent 可在任意在线 runtime 被领取；description 说明「新 agent 未绑定 runtime，model 可留空」 |
| `update_agent` 清空 instruction 不可逆 | description 写明空串 = 清除；成功文案显式说 `instruction cleared` |
| `get_task` 对子 run 的 output 仍可能很大 | 4000 字符硬上限 + 指路全文位置 |
| `delete_agent` 误删 | description confirm with the user first；server 409 三道保护 |
