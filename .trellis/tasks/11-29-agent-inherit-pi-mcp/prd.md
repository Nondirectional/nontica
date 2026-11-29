# Agent 继承 Pi 用户级 MCP 配置

## Goal

为 nontica agent 增加「继承 Pi MCP」模式：开启后 daemon 启动 pi 时不再传 `--no-mcp`，让 Pi 自动加载 runtime 用户的 `~/.pi/agent/mcp.json`（以及任务目录下受信任的 `.pi/mcp.json`），无需在桌面端逐个手填 MCP 服务器。该模式与现有自定义 MCP 服务器（agent 级 `mcp` 配置）共存，默认关闭。

## Background

- daemon 现在以 `pi --mode rpc --no-extensions --approve --no-mcp` 启动（`internal/agent/pi.go` buildPiArgs）。只有 agent 配置了自定义 MCP 服务器且 `mcp_enabled=true` 时，才改为 `-e builtin:mcp -e <生成的临时 extension>` 注入。
- Pi 用户级 `~/.pi/agent/mcp.json` 由 pi 内置 mcp 扩展无条件读取（项目级 `<cwd>/.pi/mcp.json` 需目录受信任；`--approve` 已信任任务目录）。`--no-extensions` 不会禁用内置 mcp 扩展，只有 `--no-mcp` 才会。
- 因此“继承”只需在启动参数上去掉 `--no-mcp`，无需解析或转译 mcp.json。

## Requirements

### R1 数据模型

- agent 表新增布尔列 `mcp_inherit_pi`，`NOT NULL DEFAULT false`；新增迁移 `006_agent_inherit_pi_mcp`（含 down），sqlc 重新生成。

### R2 API

- `POST /agents` 接受可选 `mcp_inherit_pi`（缺省 false）。
- `PATCH /agents/{id}` 接受可选 `mcp_inherit_pi`，未传则保持原值。
- agent 响应体新增 `mcp_inherit_pi: boolean`。
- `ClaimedTask`（daemon 领任务时下发）新增 `agent_mcp_inherit_pi`，随 `agent_mcp_servers` / `agent_mcp_enabled` 一起传递。

### R3 daemon / pi 启动参数

- `agent.ExecOptions` 新增 `InheritPiMCP bool`。
- `buildPiArgs` 规则：
  - `MCPExtensionPath != ""` → `-e builtin:mcp -e <path>`（现状不变，不传 `--no-mcp`）。
  - `MCPExtensionPath == ""` 且 `InheritPiMCP == true` → 不传 `--no-mcp`，也不传 `-e`。
  - 否则 → `--no-mcp`。
- daemon 组装 ExecOptions 时传入 `InheritPiMCP: task.AgentMCPInheritPi`。
- 两种模式可共存：开启继承且配置了自定义服务器并启用时，pi 同时连接用户级配置与注入的服务器。

### R4 CLI

- `nontica agent create` 新增 `--mcp-inherit-pi` 开关。
- `nontica agent update` 新增 `--mcp-inherit-pi` / `--mcp-inherit-pi-disabled`。
- `nontica agent list` 的 MCP 列：继承时显示 `继承` 标记（有自定义服务器时仍显示数量与启用状态）。

### R5 桌面端

- 协议类型 `Agent` / `CreateAgentInput` / `UpdateAgentInput` 新增 `mcp_inherit_pi`。
- Agent 对话框在「启用 MCP」开关下方新增「继承 Pi MCP」开关，hint 说明：开启后 pi 自动加载 runtime 用户的 `~/.pi/agent/mcp.json` 与任务目录 `.pi/mcp.json`；工具按 pi 配置的 exposure 暴露（默认 codemode）。
- Agents 列表在 MCP 徽标旁显示「继承 Pi MCP」徽标。
- 仅在值变化时随 PATCH 发送（与现有 `mcp_enabled` 一致）。

### R6 文档与规范

- README 中三处 `--no-mcp` 描述（daemon 启动参数、Agents 页面字段、MCP 下发说明）更新。
- `.trellis/spec/backend/quality-guidelines.md` 的 ExecOptions / buildPiArgs 说明补充 `InheritPiMCP` 分支。
- `.trellis/spec/frontend/component-guidelines.md` 的 Agent 设置表单条目补充新开关。

## Decisions

- **D1 不解析、不转译 mcp.json**：继承完全交给 pi 原生行为，nontica 不复制 Pi 的 override / `${ENV}` 插值 / OAuth 语义，避免与 Pi 真实行为漂移。
- **D2 继承与自定义共存而非互斥**：自定义服务器仍走现有 `-e` extension 通道，继承只决定是否去掉 `--no-mcp`，两条通道独立。
- **D3 默认关闭**：继承意味着 runtime 用户级配置中的全部服务器（含带凭据的 HTTP 服务）对该 agent 可见，默认关闭并要求显式开启。
- **D4 exposure 不做统一**：自定义服务器仍强制 `direct`；继承的服务器按 pi 配置的 exposure（默认 codemode）暴露，nontica 不介入。
- **D5 列名/字段名用 `mcp_inherit_pi`**，与现有 `mcp_enabled` 命名风格一致。

## Acceptance Criteria

- [ ] AC1 `make sqlc` 后 `pkg/db/generated` 含 `McpInheritPi` 字段；迁移 006 在空库与已有 005 的库上都能执行、可回滚。
- [ ] AC2 `POST /agents` 不传 `mcp_inherit_pi` 时为 false；`PATCH` 传 `true` 后响应返回 true，再次不传保持 true。
- [ ] AC3 daemon 下发的 ClaimedTask 含 `agent_mcp_inherit_pi`，值与 agent 配置一致。
- [ ] AC4 `TestPiArgs` 覆盖三分支：继承且无 extension → 无 `--no-mcp`；继承且有 extension → `-e builtin:mcp -e <path>`；未继承且无 extension → `--no-mcp`。
- [ ] AC5 CLI `agent create --mcp-inherit-pi` 与 `agent update --mcp-inherit-pi` / `--mcp-inherit-pi-disabled` 正确发送字段；`agent list` 对继承 agent 显示 `继承`。
- [ ] AC6 桌面端对话框可切换继承开关并随 create/update 发送；列表显示「继承 Pi MCP」徽标；既有测试（含 create payload 精确匹配）已更新。
- [ ] AC7 README 与 spec 文档已更新；`go test ./...`、`go vet`、`golangci-lint`、`tsc --noEmit`、桌面端 vitest 全部通过。

## Out of Scope

- 继承服务器的过滤、改名、exposure 覆盖（如需，后续可基于 `writeMCPExtension` 做方案 C）。
- daemon 级全局继承开关。
- Pi MCP 服务器的 OAuth 凭据管理。
