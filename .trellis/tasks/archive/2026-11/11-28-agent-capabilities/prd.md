# agent 级 skills / MCP 编辑上桌面端（全栈）

## Goal

把 `agent.skills` / `agent.mcp` / `agent.mcp_enabled` 三列从「迁移里预留、从不读写」变成完整链路：API 校验读写 → daemon 下发给 pi（`--skill` + 生成的 MCP 扩展）→ CLI flags → 桌面端 `AgentDialog` 可编辑、`AgentsPage` 显示 badge。

## Background

- `002_agent_capabilities` 迁移早已加列（`skills JSONB / mcp JSONB / mcp_enabled BOOLEAN NOT NULL DEFAULT false`），但 server / CLI / 桌面端三端都没有读写；`11-27-pi-auto-discover` 只决定「skills 自动发现，列继续闲置」。
- pi 1.6.1 **没有 `--mcp-config` flag**，MCP 配置只来自 `~/.pi/agent/mcp.json`（始终）+ `<cwd>/.pi/mcp.json`（需 trust）。daemon 之前写死 `--no-extensions --approve --no-mcp`。
- `--skill <path>` 可重复，值为目录或 SKILL.md；叠加在自动发现之后（first-wins）。
- 桌面端 `AgentDialog` 已是「创建/编辑二合一 + diff-only PATCH」模式，可复用。

## Requirements

- R1 **API**：`POST /api/agents` / `PATCH /api/agents/{id}` 接受 `skills: string[]`、`mcp: MCPServerConfig[]`、`mcp_enabled: bool`；PATCH 沿用指针语义（缺省不变，`[]` 清空）。校验：skills ≤ 20、trim、必须绝对路径（路径在 runtime 上解析，server 无法检查存在性）；MCP ≤ 20、每个通过 `MCPServerConfig.Validate()`（name `^[A-Za-z0-9_-]+$`、command/url 二选一、transport 与之一致）、名称不重复。响应回显三字段。
- R2 **daemon 下发**：`ClaimedTask` 新增 `agent_skills` / `agent_mcp_servers` / `agent_mcp_enabled`（`omitempty`，旧 daemon 忽略）。`buildPiArgs` 为每个 skill 加一条 `--skill`；MCP 走**生成的 pi 扩展**：`writeMCPExtension` 写临时 ESM 模块（`export default function (pi) { pi.registerMcpServer(...) }`，0600），pi 以 `-e builtin:mcp -e <file>` 替代 `--no-mcp` 启动，结束后删除。仅当 `agent_mcp_enabled && len(servers) > 0` 才写扩展；写失败 → `agent_error`，不启动 pi。
- R3 **CLI**：`agent create|update --skill <abs>`（可重复，替换列表）、`--mcp <json|file>`（可重复合并）、`--mcp-enabled`（update 另有 `--mcp-disabled`，两者同设报错）；`agent list` 新增 `SK` / `MCP` 列（gate 关时 `N*`）。
- R4 **桌面端**：`Agent` 类型加三字段；`AgentDialog` 新增「Skills」textarea（每行一个绝对路径）、「MCP 服务器」结构化编辑器（stdio / http 两形态，args 每行一个，env/headers 每行 `KEY=VALUE`）、「启用 MCP」开关；diff 比较**解析后**的列表；校验错误就地显示并阻止提交；`AgentsPage` 名称列显示 `skills N` / `MCP N[（未启用）]` badge。
- R5 **测试**：Go handler（skills trim / 相对路径拒绝 / mcp 校验 / 重名 / PATCH 指针语义）、`buildPiArgs` 两个新用例、`writeMCPExtension` 内容与空列表 no-op、CLI body 构造；桌面端 `AgentCapabilities.test.tsx`（解析器边界）+ `AgentDialog.test.tsx`（payload / diff / 校验阻止提交）+ `AgentsPage.test.tsx`（badge）。
- R6 **文档**：`quality-guidelines.md` buildPiArgs 顺序与新章节；`database-guidelines.md` JSONB 列的 `Set*` 语义；`component-guidelines.md` 列表值字段的 diff 规则。

## Decisions

| # | 决策 |
|---|---|
| D1 | **MCP 走 `-e` 生成的扩展，而不是写 `<cwd>/.pi/mcp.json` 或换 `PI_CODING_AGENT_DIR`**：前者污染用户仓库且仍受 trust 门控；后者会把 `auth.json` / 模型凭据一起搬家。`-e` 路径不受 `--no-extensions` 影响，`-e builtin:mcp` 重新启用连接器。 |
| D2 | **pi 扩展是默认导出的模块，没有全局 `pi`**：第一版顶层 `pi.registerMcpServer` 报 `pi is not defined`；生成内容必须是 `export default function (pi) {...}`。 |
| D3 | **`exposure` 缺省强制 `"direct"`**：pi 默认 `codemode` 会把工具藏起来（需 codemode 工具激活），agent 直接调用不了。 |
| D4 | **gate 与列表分离**：服务器配置可以先存（共享/审阅）但不开，避免 runtime 随意执行命令；桌面端和 CLI 都把 gate 当独立字段。 |
| D5 | **skills 存路径不存内容**：server 无法检查 runtime 上的文件存在性，所以只校验绝对路径，错误在桌面端 / CLI 提前给出。 |
| D6 | **桌面端 diff 比较解析后的列表**：textarea 末尾空行、误加的空白服务器行都不算改动，避免发无意义的 PATCH。 |
| D7 | **CLI 不重复 server 的路径规则**（只 trim 去空）：server 的 400 文案原样透出，一处维护。 |

## Acceptance Criteria

- [x] AC1 `POST /api/agents` 相对路径 → 400 `skills[0] must be an absolute path on the runtime`；无 command/url → 400；重名 → 400；正常创建响应含三字段。
- [x] AC2 daemon claim 响应携带 `agent_skills` / `agent_mcp_servers` / `agent_mcp_enabled`（真机 server 验证）。
- [x] AC3 `PATCH` 缺省不动、`[]` 清空、`mcp_enabled` 翻转、只改名时其余不变（真机验证）。
- [x] AC4 真实 pi 1.6.1 + stdio echo MCP server：`initialize` → `tools/list` → `mcp__echo__echo_upper` 调用成功（`/tmp/mcp-e2e/`）。
- [x] AC5 CLI：create 带两 `--skill` 两 `--mcp`（内联 + 文件）→ list `SK=2 MCP=2`；`--mcp-disabled` → `2*`；无字段 / 冲突 flag / 相对路径均报错退出 1。
- [x] AC6 桌面端：`tsc` 通过、`vitest` 308 passed、`build` 通过；对话框创建 payload 为解析后 skills + wire 形状 mcp + gate；相对路径与无 command 的行阻止提交。
- [x] AC7 `go build ./... && command go vet ./... && go test ./...` 全绿；spec 三处更新。

## Out of Scope

- 从 runtime 上传 skill 内容或浏览 skill 市场；MCP 服务器的 OAuth 配置（`oauth` 字段协议里保留但不进 UI）。
- 仓库级 / 用户级 MCP 配置的编辑（仍是 pi 自己的 `mcp.json`）。
- 任务级（非 agent 级）的 skills / MCP 覆盖。
