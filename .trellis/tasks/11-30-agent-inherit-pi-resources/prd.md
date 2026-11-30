# PRD: Agent 继承 Pi 扩展能力（extensions / hooks）并修复 MCP 继承缺陷

## Goal

让 nontica 调度的 Agent 可以按需拥有操作者本机 Pi 的**扩展能力**（extensions、由 extension 实现的 hooks、settings 中声明的 packages、以及 Pi 内置扩展如 codemode / tool-search），并修复现有 `mcp_inherit_pi` 开关在实际运行中不生效的缺陷。

## Background

nontica 启动 Pi 时固定传入 `--no-extensions --approve`（`internal/agent/pi.go` buildPiArgs）。根据 Pi 1.7.0 的实现（`dist/core/resource-loader.js:426,522`），`--no-extensions` 下只有显式 `-e` 给出的路径会加载，内置扩展（`builtin:mcp`、`builtin:codemode`、`builtin:tool-search` 等）也不会自动启用。由此产生两个缺口：

1. **Extensions / hooks 缺口**：Pi 没有独立的 hook 配置文件，hooks 是 extension 内的事件回调。`--no-extensions` 使操作者用户级（`~/.pi/agent/extensions/`、settings `packages`）与项目级（`<cwd>/.pi/extensions/`）的扩展和 hooks 全部失效，且没有任何旁路开关。
2. **MCP 继承缺陷**：当 Agent 打开 `mcp_inherit_pi` 且未配置自定义 servers 时，buildPiArgs 只去掉 `--no-mcp`，但没有加回 `-e builtin:mcp`。实证（Pi 1.7.0，`--no-extensions --approve` 下通过 RPC `get_commands`）命令列表中没有 `mcp`，MCP 实际不可用。spec 中「omits --no-mcp, so pi connects whatever its builtin MCP extension finds」的描述与实际行为不符。

## Requirements

### R1 新增 per-agent 开关 `extensions_inherit_pi`

- Agent 新增布尔字段 `extensions_inherit_pi`，默认 `false`。
- 为 `true` 时，nontica 启动 Pi **不再传入 `--no-extensions`**，Pi 按自身规则加载用户级与项目级扩展、settings 中声明的 packages、以及内置扩展。
- 为 `false` 时行为与现在完全一致（仍传 `--no-extensions`）。
- nontica 自己显式注入的 `-e` 扩展（MCP 扩展、issue-tools 扩展）在两种取值下都照常加载，顺序不变。
- 该开关不改变 `--approve` 的行为：`--approve` 继续不可配置。

### R2修复 `mcp_inherit_pi` 缺陷

- 当 `mcp_inherit_pi == true` 且未生成自定义 MCP 扩展时，argv 中除去掉 `--no-mcp` 外，还必须包含 `-e builtin:mcp`，使 Pi 内置 MCP 支持真正可用（连接 `~/.pi/agent/mcp.json` 与 `<cwd>/.pi/mcp.json` 中的 servers）。
- 当 `mcp_inherit_pi == true` 且 `extensions_inherit_pi == true` 时，不需要显式 `-e builtin:mcp`（`--no-extensions` 已去掉，内置扩展自动加载），但加上也无害；实现需保证两条路径都只启用一次 MCP 支持、不重复。
- 当配置了自定义 servers（`mcp_enabled && len(mcp) > 0`）时维持现有行为：`-e builtin:mcp -e <generated>`，自定义扩展优先于继承。
- 修复后 spec / README 中关于 MCP 继承的描述必须与实际 argv 一致。

### R3 全链路贯通

新字段必须贯穿：migration → sqlc queries → 生成的 Go 代码 → handler 请求/响应（`POST /api/agents`、`PATCH /api/agents/{id}`）→ `ClaimedTask` 协议字段 → daemon → `ExecOptions` → `buildPiArgs` → CLI（flag 与 `agent list` 展示）→ Desktop（Agent 表单开关、详情/列表展示）。

### R4 向后兼容与默认安全

- 默认 `false`：现有 Agent 升级后行为不变。
- 已部署的旧 daemon 收到新字段时忽略之（JSON 可选字段），仍按 `--no-extensions` 运行；不产生错误。
- 文档需明确说明该开关等价于「允许 Agent 在操作者账号下执行 Pi 扩展代码」，是操作者的显式授权。

## Non-goals

- 不新增「禁用 AGENTS.md / skills」的反向开关（用户决策：本次不做）。
- 不新增 daemon 级全局开关（用户决策：per-agent）。
- 不改变 `--approve`、context files、skills 的现有加载规则。
- 不为继承来的扩展/MCP 提供按 server / 按 extension 的细粒度过滤。

## Acceptance Criteria

- AC1：migration `011` 新增 `agent.extensions_inherit_pi BOOLEAN NOT NULL DEFAULT false`，down 可回滚；`sqlc generate` 后 `pkg/db/generated` 已更新。
- AC2：`TestPiArgs` 覆盖并通过：
  - 仅 `extensions_inherit_pi=true` → argv 不含 `--no-extensions`；
  - 仅 `mcp_inherit_pi=true` → argv 含 `--no-extensions -e builtin:mcp`，不含 `--no-mcp`；
  - 两者同为 true → argv 不含 `--no-extensions`、不含 `--no-mcp`、`builtin:mcp` 至多出现一次；
  - `mcp_inherit_pi=true` + 自定义 servers → 与「自定义 servers 单独存在」的 argv 相同；
  - 全为 false → argv 与改动前完全一致（回归）。
- AC3：真实 Pi 1.7.0 实证：`extensions_inherit_pi=true` 的 Agent 运行时，用户级扩展命令（如 `/mcp`、`/cache`）可用；`mcp_inherit_pi=true` 单独打开时 `/mcp` 命令存在。记录在 implement.md 的验证段。
- AC4：`POST/PATCH /api/agents` 接受并返回 `extensions_inherit_pi`；PATCH 省略该字段时保持原值，传 `false` 可关闭。
- AC5：`ClaimedTask` JSON 含 `agent_extensions_inherit_pi`，daemon 把它传入 `ExecOptions.InheritPiExtensions`。
- AC6：Desktop Agent 对话框出现「继承 Pi 扩展」开关，列表/详情有对应徽标；相关单测更新并通过。
- AC7：CLI `agent create/update` 支持 `--extensions-inherit-pi` / `--extensions-inherit-pi-disabled`，`agent list` 展示继承标记；CLI 测试通过。
- AC8：`go build ./... && go vet ./... && golangci-lint run ./...` 通过；`go test ./...`（有 `DATABASE_URL` 时含 DB 测试）通过；desktop `npm test` 与 `npm run build` 通过。
- AC9：README 与 `.trellis/spec/backend/quality-guidelines.md` 更新：argv 规则表、`--no-extensions` 的条件说明、MCP 继承的真实行为。
