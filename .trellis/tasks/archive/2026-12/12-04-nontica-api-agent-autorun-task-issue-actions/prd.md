# PRD: nontica_api 扩展 agent / task / issue 管理 actions

> Status: planning 完成（三件套齐备，等 review 后 `task.py start`）
> 前置任务: 12-04-optimize-issue-tool-extension（静态资产 + env 通道 + 工具分层已落地）

## Goal

让 pi 模型在无人值守执行中具备四组低频管理能力（A+B+C+D）：

- **A. Agent 管理**：create / list / update / delete agent（字段白名单治理）
- **B. Autorun 管理**：模型能给 issue 开 / 关自动推进（issue 级 `auto_run`）
- **C. 任务观测**：`get_task`——异步发起的 run 能查到结果，闭环
- **D. Issue 观测 / 整理**：`list_issues` + `update_issue`

用户价值：模型从「只能报告不能收拾」变成能自主补齐执行环境（开 agent、配自动推进、确认派活的成败）。

## 背景（已确认事实，代码证据）

### 现有模型侧工具面（12-04-optimize 产物）

- `nontica_run_issue`（独立 direct）：POST issue comments，文案 `'Run <dispatch> on issue <id>'`，不带 task_id
- `nontica_create_issue`（独立 direct，有 project 时注册）
- `nontica_api`（4 action：create / list / update / delete_project）
- 通道：go:embed 静态资产 `internal/daemon/assets/nontica-issue-tools.js` + `NONTICA_*` env + human token

### HTTP 契约（全文见 `research/human-api-contracts.md`）

- agents：`POST /agents`(201) / `GET /agents` / `PATCH /agents/{id}` / `DELETE /agents/{id}`(204)，**无单条 GET**；`ListAgents` 无分页，workspace agent 恒排首
- `agentResponse` 的 `model` / `thinking_level` / `instruction` 是 `*string` + omitempty（NULL 时键缺席）
- PATCH 语义：nil = 不动；`model` / `thinking_level` / `instruction` 空串 = 清除（置 NULL）；`name` 空串 400；`max_concurrent_tasks < 1` 400
- `DeleteAgent` 409 保护：workspace agent / 有未归档对话 / 有活跃任务
- `GET /tasks/{id}`：`result.output` = run 最终回复全文（落库无截断）；无更轻量端点
- `GET /issues`：只有 `status` / `limit`(默认 100 上限 500) / `offset`，**无 `project_id`**
- `updateIssueRequest`：`title` 空串 400；`description` 空串 = 清除；`default_agent_id` 空串 = unset；`status` 走迁移白名单；`auto_run` *bool
- `NONTICA_TOKEN` 是服务器级全权 human token，无 per-action 权限层

## 决议（brainstorm Q1-Q6）

| # | 问题 | 决议 |
|---|---|---|
| Q1 | 权限闸门 | **全开**：全部 action（含 `delete_agent`）直接上线，不加开关 / 分级；约束只靠 description 文案（不可逆操作写明 confirm with the user first） |
| Q2 | Autorun 形态 | 只做 issue 级 `auto_run` 布尔，并入 `update_issue`；workspace 级 `auto_run_config` 不进模型面 |
| Q3 | `run_issue` 返回 task_id | POST comments 响应已含 `run`（comment.go:49-51），JS 文案带上即可，零 handler 改动 |
| Q4 | `update_agent` 白名单 | `name` / `model` / `thinking_level` / `instruction` / `max_concurrent_tasks` / `followup_suggestions` 全开；`mcp` / `mcp_enabled` / `mcp_inherit_pi` / `extensions_inherit_pi` / `skills` / `runtime_id` 永不进模型面。`create_agent` 同白名单（`name` 必填） |
| Q5 | `get_task` output 截断 | 4000 字符保头部 + 截断标注指路全文位置 |
| Q6 | `list_issues` project 过滤 | **server 加 `?project_id=`**（sqlc narg + handler + 重新生成），不做客户端过滤 |

## Requirements

- **R1** `nontica_api` 新增 7 action：`create_agent` / `list_agents` / `update_agent` / `delete_agent` / `get_task` / `list_issues` / `update_issue`（B 组落点 = `update_issue.auto_run`）
- **R2** 字段白名单：凭据 / 信任开关 / skills / runtime_id 不进 schema、不透传；显式传入越界键 → isError 报错（不静默丢弃）
- **R3** `nontica_run_issue` 文案带 task_id（dispatch ≠ none 时），`run` 缺席降级旧文案
- **R4** `get_task`：非终态短文案；终态带 output（4000 截断）+ failure_reason / error
- **R5** `ListIssues` 加 `project_id` 过滤（非法 400 `project_id must be a UUID`；不传 = 旧行为）
- **R6** brief 文案同步（`prompt_files.go:39 / :47`）；README 工具说明同步
- **R7** node harness 扩展覆盖全部新 action；handler 测试覆盖 `project_id` 过滤

## Acceptance criteria

- **AC1** node harness 全绿（node 缺失可 skip）；旧工具面（`run_issue` / `create_issue` / 4 project action）零回归
- **AC2** 白名单外字段：不出现在 `nontica_api` 的 schema；显式传入 → isError 且零 fetch（有测试断言）
- **AC3** `get_task` 对 completed / failed / cancelled 分别返回正确形状；超 4000 字符截断并带标注（有测试断言）
- **AC4** `list_issues`：project 内运行默认带当前 project_id；`?project_id=` 服务端过滤生效（handler 测试）；非法 UUID → 400
- **AC5** `go build / vet / test ./...` 全绿；sqlc 生成物已提交且与查询一致
- **AC6** brief 文案列出 11 个 action 且与资产 enum 一致

## Out of scope

- conversation 管理（E）、followup 工具（F）、workspace 管理（含 `auto_run_config`）
- MCP 凭据 / runtime 绑定 / skills 经模型上下文的任何路径
- 列表 task 的 action（`GET /tasks` 过滤能力已存在但本期不开给模型）
- pi 上游改动

## 技术细节

见 `design.md`（工具面终态、`get_task` 形状、server 改动、权衡）与 `implement.md`（3 阶段派发、验收命令）。
