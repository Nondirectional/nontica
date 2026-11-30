# Design: Agent 继承 Pi 扩展能力并修复 MCP 继承缺陷

Task: `.trellis/tasks/11-30-agent-inherit-pi-resources`
Scope: DB → sqlc → handler → protocol → daemon → `internal/agent` → CLI → Desktop → docs/spec

## 1. 问题陈述

`internal/agent/pi.go` `buildPiArgs`（pi.go:131-170）固定输出 `--no-extensions --approve`。Pi 1.7.0 `dist/core/resource-loader.js:426`：

```js
const extensionPaths = (this.noExtensions ? cliEnabledExtensions
  : this.mergePaths(cliEnabledExtensions, enabledExtensions)).filter(...disabledBuiltin...)
```

含义：
- `--no-extensions` 下 **只有** `-e` 显式给出的路径加载；`builtin:mcp` / `builtin:codemode` / `builtin:tool-search` 等内置扩展一律不启用。
- 没有独立 hook 配置：Pi 的 hooks 是 extension 内的事件回调（`extensions.md` §`pi.on(...)`），所以 `--no-extensions` 同时禁掉所有用户级/项目级 hooks。
- `mergePaths` 去重，所以 `-e builtin:mcp` 与自动发现同时存在时只加载一次。

两个后果：
1. **缺口**：没有任何开关能让 Agent 使用操作者的 extensions / hooks / packages。
2. **缺陷**：`InheritPiMCP=true && MCPExtensionPath==""` 分支只去掉 `--no-mcp`，没有 `-e builtin:mcp` → 内置 MCP 连接器根本没加载。实证：该 argv 下 RPC `get_commands` 无 `mcp`；加 `-e builtin:mcp` 后出现。

## 2. 目标与非目标

见 `prd.md`。核心：新增 per-agent 布尔 `extensions_inherit_pi`（默认 false）；修复 `mcp_inherit_pi` 使其真正可用；不改 `--approve`；不做反向开关、不做 daemon 级开关、不做细粒度过滤。

## 3. 契约

### 3.1 命名

沿用既有模式 `<resource>_inherit_pi` / `agent_<resource>_inherit_pi`：

| 层 | 字段 |
|---|---|
| DB 列 | `agent.extensions_inherit_pi BOOLEAN NOT NULL DEFAULT false` |
| HTTP JSON | `extensions_inherit_pi` |
| ClaimedTask JSON | `agent_extensions_inherit_pi` |
| ExecOptions | `InheritPiExtensions bool` |
| CLI flag | `--extensions-inherit-pi` / `--extensions-inherit-pi-disabled` |
| Desktop | `Agent.extensions_inherit_pi`, `FormState.extensionsInheritPi` |

### 3.2 argv 规则（`buildPiArgs`）

固定前缀 `--mode rpc` → session 不变。信任/扩展/MCP 块改为：

```
if !InheritPiExtensions:        append "--no-extensions"
append "--approve"
mcpFlag:
  switch {
  case MCPExtensionPath != "":  "-e builtin:mcp -e <MCPExtensionPath>"      // 自定义 servers 优先
  case InheritPiMCP:            if InheritPiExtensions → (无)  else → "-e builtin:mcp"
  default:                      "--no-mcp"
  }
```

不变量：
- `InheritPiExtensions=false` 时 argv 与改动前**逐字相同**（回归基线）。
- `builtin:mcp` 在任何组合下至多出现一次（自定义 servers 分支与 inherit 分支互斥；extensions 继承时内置自动加载，无需再 `-e`）。
- `--approve` 始终存在。
- 其余顺序（ExtensionPaths → Skills → model/thinking → append-system-prompt → ExtraArgs）不变。

四种组合结果：

| extensions_inherit_pi | mcp_inherit_pi | 自定义 servers | argv 片段 |
|---|---|---|---|
| false | false | 无 | `--no-extensions --approve --no-mcp` |
| false | true | 无 | `--no-extensions --approve -e builtin:mcp` |
| false | * | 有 | `--no-extensions --approve -e builtin:mcp -e <gen>` |
| true | false | 无 | `--approve --no-mcp` |
| true | true | 无 | `--approve`（内置全部自动加载，含 mcp） |
| true | * | 有 | `--approve -e builtin:mcp -e <gen>`（mergePaths 去重） |

### 3.3 HTTP

- `POST /api/agents` body 新增可选 `extensions_inherit_pi: bool`（缺省 false）。
- `PATCH /api/agents/{id}` body 新增可选 `extensions_inherit_pi?: bool`，指针规则：省略=不变，`false`=关闭。
- 响应 `agentResponse` 总是回显 `extensions_inherit_pi: boolean`。
- 提交后照旧广播 `ui:agent`。

### 3.4 ClaimedTask

`AgentExtensionsInheritPi bool json:"agent_extensions_inherit_pi,omitempty"`，`omitempty` 保证旧 daemon 忽略；`buildClaimedTasks` 从 `agent.ExtensionsInheritPi` 填充。

### 3.5 Daemon

`ExecOptions.InheritPiExtensions = task.AgentExtensionsInheritPi`。`mcpExtPath` 的写入门槛不变（`AgentMCPEnabled && len(AgentMCPServers)>0`）。

## 4. 各层改动

### 4.1 DB / sqlc

- `pkg/db/migrations/011_agent_extensions_inherit_pi.up.sql`：
  `ALTER TABLE agent ADD COLUMN IF NOT EXISTS extensions_inherit_pi BOOLEAN NOT NULL DEFAULT false;`
- `.down.sql`：`ALTER TABLE agent DROP COLUMN IF EXISTS extensions_inherit_pi;`
- `pkg/db/queries/agent.sql`：`CreateAgent` INSERT 列与 VALUES、`UpdateAgent` SET 加 `extensions_inherit_pi = COALESCE(sqlc.narg('extensions_inherit_pi'), extensions_inherit_pi)`；所有 `GetAgent/ListAgents/…` 的 SELECT 列表加列。
- `sqlc generate` 重新生成 `pkg/db/generated/{models,agent}.sql.go`。

### 4.2 Handler（`internal/handler/agent.go`）

- `createAgentRequest` 加 `ExtensionsInheritPi bool json:"extensions_inherit_pi"`；`CreateAgent` 赋值。
- `updateAgentRequest` 加 `ExtensionsInheritPi *bool`；`updateAgentParams` 按 `mcp_inherit_pi` 的写法 `if req.ExtensionsInheritPi != nil { params.ExtensionsInheritPi = pgtype.Bool{...} }`。
- `handler.go` `agentResponse` 加字段，`newAgentResponse` 赋值。

### 4.3 `internal/agent`

- `agent.go` `ExecOptions` 加 `InheritPiExtensions bool`，doc comment 说明：为 true 时不传 `--no-extensions`，Pi 自行加载用户级/项目级 extensions、settings packages、内置扩展与 hooks。
- `pi.go` `buildPiArgs` 按 §3.2 重写信任/MCP 块；同步更新函数 doc comment（`--no-extensions` 从"always"改为"unless InheritPiExtensions"）。
- `pi_test.go` `TestPiArgs`：
  - 改写 "inherit pi mcp drops --no-mcp without loading any extension" → 期望 `--no-extensions --approve -e builtin:mcp`。
  - 新增 "inherit pi extensions drops --no-extensions, keeps --no-mcp"。
  - 新增 "inherit both: no --no-extensions, no mcp flag at all, builtin:mcp absent"。
  - 新增 "inherit extensions + custom servers: builtin:mcp exactly once"。
  - 既有 "mcp extension wins over inherit" 用例保持（argv 不变）。

### 4.4 Daemon

`daemon.go:788` 附近 `InheritPiExtensions: task.AgentExtensionsInheritPi`。

### 4.5 CLI（`cmd/nontica`）

- `agent.go` `agentUpdateFlags` 加 `extensionsInheritPi / extensionsInheritPiDisabled bool`；`buildAgentUpdateBody` 加互斥校验与 `flags.Changed` 映射；`newAgentUpdateCmd` / `newAgentCreateCmd` 注册 flag。
- `agentView` 加 `ExtensionsInheritPi bool json:"extensions_inherit_pi"`；`agent list` 新增列 `EXT`：`-` / `继承`。`mcpMark` 不动。
- `cmd/nontica/agent_test.go` 补 create/update body 断言。

### 4.6 Desktop

- `shared/protocol.ts` `Agent` 加 `extensions_inherit_pi`；`CreateAgentInput` / `UpdateAgentInput` 定义在 `api/client.ts`（非 protocol.ts），各加 `extensions_inherit_pi?`。
- `AgentDialog.tsx` `FormState` 加 `extensionsInheritPi: boolean`；`emptyForm` false；`formFromAgent` 读 `agent.extensions_inherit_pi`；`diffAgentForm` diff；`handleSubmit` create 分支带上；render 在 `MCPInheritSwitch` 下方加 `<ExtensionsInheritSwitch>`。
- `AgentCapabilities.tsx` 新增 `ExtensionsInheritSwitch`，复用 `MCPSwitchProps`，文案「继承 Pi 扩展」+ 风险提示（在 runtime 用户身份下执行扩展代码 / hooks）。
- `AgentsPage.tsx` 徽标 `<Badge variant="success">继承 Pi 扩展</Badge>`。
- 测试 fixtures（Agent 对象）补字段：`App.test.tsx`、`NewTaskDialog.test.tsx`、`NewConversationDialog.test.tsx`、`IssueDetail.test.tsx`、`NewIssueDialog.test.tsx`、`api/client.test.ts`、`AgentDialog.test.tsx`、`AgentsPage.test.tsx`；新增断言：开关渲染、diff 只在翻转时发字段、create 载荷、badge。

### 4.7 文档 / spec

- `README.md:33` argv 规则句：`--no-extensions` 改为条件描述；MCP 四分支改为真实行为。
- `.trellis/spec/backend/quality-guidelines.md` §Agent instruction & task brief delivery（:122 段）与 §Pi MCP inheritance（:139 段）：更新 argv 规则、修正"no MCP flag at all"描述、新增 `extensions_inherit_pi` 段。
- `.trellis/spec/backend/database-guidelines.md:23` 迁移列表补 011。
- `.trellis/spec/frontend/component-guidelines.md:98` 补第三个 gate 开关。

## 5. 安全模型

- 默认 false：升级后所有现有 Agent 行为逐字不变。
- `--approve` 与 `--no-extensions` 是两个正交维度：前者管"信任哪些**配置/资源**"，后者管"是否在 pi 进程内执行**代码**"。`extensions_inherit_pi=true` 是操作者对某个 Agent 的显式授权，允许其在 runtime 用户身份下加载并执行 `~/.pi/agent/extensions/`、`<cwd>/.pi/extensions/`、settings `packages` 与 Pi 内置扩展。文案必须说明这一点。
- 修复后的 `mcp_inherit_pi`：`-e builtin:mcp` 只启用连接器，servers 仍由 Pi 按 `mcp.json` 读取，nontica 不过滤——与 11-29 的既定设计一致。
- 不改 `--approve`：沿用 11-27 决策。

## 6. 兼容性

- 旧 daemon ← 新 server：`agent_extensions_inherit_pi` omitempty 被忽略，仍 `--no-extensions`。
- 新 daemon ← 旧 server：字段零值 false，行为同今天。
- 旧 Desktop ← 新 server：多出的 JSON 字段忽略。
- 新 Desktop ← 旧 server：`extensions_inherit_pi` undefined → `?? false`。

## 7. 验证策略

1. `TestPiArgs` 表驱动覆盖 §3.2 全部 6 行。
2. 真实 Pi 1.7.0 实证（RPC `get_commands`）：三种 argv 分别确认 `mcp` / `cache` 等命令存在与否，记录到 implement.md。
3. handler / CLI / Desktop 既有测试全绿；新增字段相关断言。
4. `go build/vet/golangci-lint`、`go test ./...`、desktop `npm test` + `npm run build`。

## 8. 风险

- 用户级 extension 与 nontica 注入的 `-e` 扩展共存：Pi `mergePaths` 去重，顺序为 CLI 优先、发现路径随后；nontica 的 MCP/issue-tools 扩展不受影响。
- 某些用户 extension 可能假设交互式 TUI（如 pi-btw 的 `/btw`），在 RPC 模式下注册命令无害，只是不可触发。
- 内置 `builtin:codemode` 启用后，继承来的 MCP 工具会以 codemode 形式暴露，模型可调用；这是预期行为，与交互式 Pi 一致。
