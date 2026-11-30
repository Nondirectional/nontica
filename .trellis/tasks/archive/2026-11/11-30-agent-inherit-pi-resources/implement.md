# Implement Plan: Agent 继承 Pi 扩展能力并修复 MCP 继承缺陷

Task: `.trellis/tasks/11-30-agent-inherit-pi-resources`
Preconditions: `prd.md` + `design.md` reviewed; `task.py start` done.

## Step 0 — 基线

- [x] `go build ./... && go vet ./...` 通过；`go test ./internal/agent/ ./internal/daemon/ ./internal/handler/ ./cmd/...` 通过（改动前：161 passed / 6 packages）。
- [x] desktop: `npm test -- --run` 通过基线。

## Step 1 — DB + sqlc（backend spec §Migrations）

- [x] 新建 `pkg/db/migrations/011_agent_extensions_inherit_pi.up.sql`：
      `ALTER TABLE agent ADD COLUMN IF NOT EXISTS extensions_inherit_pi BOOLEAN NOT NULL DEFAULT false;`
- [x] 新建 `pkg/db/migrations/011_agent_extensions_inherit_pi.down.sql`：
      `ALTER TABLE agent DROP COLUMN IF EXISTS extensions_inherit_pi;`
- [x] `pkg/db/queries/agent.sql`：`CreateAgent` INSERT 列+VALUES；`UpdateAgent` SET `extensions_inherit_pi = COALESCE(sqlc.narg('extensions_inherit_pi'), extensions_inherit_pi)`；所有 SELECT 为 `SELECT *`，无需改。
- [x] `make sqlc`；`pkg/db/generated/models.go` 的 `Agent` 结构含 `ExtensionsInheritPi bool`，`agent.sql.go` 的 `UpdateAgentParams.ExtensionsInheritPi pgtype.Bool`。

验证：`go build ./...` ✅

## Step 2 — internal/agent（argv 核心）

- [x] `internal/agent/agent.go` `ExecOptions` 加 `InheritPiExtensions bool` + doc。
- [x] `internal/agent/pi.go` `buildPiArgs`：
      - `if !opts.InheritPiExtensions { args = append(args, "--no-extensions") }`
      - MCP 块：`MCPExtensionPath != ""` → `-e builtin:mcp -e <path>`；否则 `InheritPiMCP` → `!InheritPiExtensions` 时 `-e builtin:mcp`，否则不加；否则 `--no-mcp`。
      - doc comment 已更新。
- [x] `internal/agent/pi_test.go` `TestPiArgs`：改写 inherit-mcp 用例；新增 inherit-extensions / both / both+servers 用例（13 子用例）。
- [x] 真实 Pi 实证（AC3）：见文末表。

验证：`go test ./internal/agent/ -run TestPiArgs -v` ✅ 13/13

## Step 3 — protocol + handler + daemon

- [x] `internal/protocol/messages.go` `ClaimedTask` 加 `AgentExtensionsInheritPi bool json:"agent_extensions_inherit_pi,omitempty"`。
- [x] `internal/handler/daemon.go` `buildClaimedTasks` 加 `AgentExtensionsInheritPi: agent.ExtensionsInheritPi`。
- [x] `internal/handler/agent.go`：`createAgentRequest.ExtensionsInheritPi bool`、`CreateAgent` 赋值、`updateAgentRequest.ExtensionsInheritPi *bool`、`updateAgentParams` 映射。
- [x] `internal/handler/handler.go` `agentResponse.ExtensionsInheritPi bool json:"extensions_inherit_pi"` + `newAgentResponse` 赋值。
- [x] `internal/daemon/daemon.go` `ExecOptions.InheritPiExtensions = task.AgentExtensionsInheritPi`。
- [x] `internal/handler/agent_test.go`：新增 `TestAgentExtensionsInheritPiAPI`（DB 用例，无 DATABASE_URL 跳过）+ params 透传表用例。

验证：`go build ./... && go vet ./... && go test ./internal/...` ✅

## Step 4 — CLI

- [x] `cmd/nontica/agent.go`：`agentUpdateFlags` 两字段；`buildAgentUpdateBody` 互斥校验 + `flags.Changed`；update/create 注册 flag；`agentView.ExtensionsInheritPi`；`agent list` 新增 `EXT` 列 + `extensionsMark`。
- [x] `cmd/nontica/task.go` `agentView` 加 `ExtensionsInheritPi`。
- [x] `cmd/nontica/agent_test.go`：`TestBuildAgentUpdateBodyExtensionsInheritPi`、`TestExtensionsMark`。

验证：`go test ./cmd/...` ✅ + darwin/windows 交叉 vet ✅

## Step 5 — Desktop

- [x] `desktop/src/shared/protocol.ts` `Agent` 加字段；`CreateAgentInput` / `UpdateAgentInput` 实际定义在 `api/client.ts`（design.md §4.6 写错位置），已在该处加字段。
- [x] `AgentCapabilities.tsx` 新增 `ExtensionsInheritSwitch`（含风险提示文案）。
- [x] `AgentDialog.tsx`：FormState / emptyForm / formFromAgent（`?? false` 旧 server 兼容）/ diffAgentForm / handleSubmit / render。
- [x] `AgentsPage.tsx` badge。
- [x] 更新所有 Agent fixture（10 个文件，比清单多 `store/realtime.test.ts`、`realtime/ws.test.ts`）。
- [x] 新增测试：AgentDialog 4 个（开关渲染 / create payload / diff-only patch / 关闭发 false）；AgentsPage 1 个（badge）。

验证：`pnpm exec tsc --noEmit` ✅ / `pnpm test -- --run` ✅ 513 passed / `pnpm build` ✅

## Step 6 — 文档与 spec

- [x] `README.md:33` argv 规则。
- [x] `.trellis/spec/backend/quality-guidelines.md` §Agent instruction & task brief delivery argv 句、§Pi MCP inheritance 语义句、新增「Pi extension inheritance (since 11-30-agent-inherit-pi-resources)」条目；ExecOptions 代码块加 `InheritPiExtensions`。
- [x] `.trellis/spec/backend/database-guidelines.md:23` 补 011。
- [x] `.trellis/spec/frontend/component-guidelines.md:98` 补第三 gate（单句编辑，文件其余部分属其他任务的未提交改动）。

## Step 7 — 质量门

- [x] `golangci-lint run ./...` → No issues found。
- [x] `go test -race -count=1 ./...` → 无 DB：219 passed / 14 packages；带 DATABASE_URL（dev 库已应用 011）：10 packages ok，`TestAgentExtensionsInheritPiAPI` 真实通过。
- [x] desktop `pnpm exec tsc --noEmit` 0 error / `pnpm test -- --run` 41 files, 513 passed / `pnpm build` OK。
- [x] 派 `trellis-check`（reviewer，del_mx2mcmyu_yzda）全量检查 → **PASS（有条件）**：代码层无 blocker；真实 Pi 1.7.0 独立复现 A–G 全部行。
  - M1（必修，已修）：`quality-guidelines.md:145-146` MCP 继承条目被截断、其 Semantics/Desktop 段落被误粘到 extensions 条目末尾 → 已移回。
  - m1（已修）：`cmd/nontica/agent.go` extensions 互斥校验移到 mcp-inherit-pi 映射之前，与其余 gate 的「校验→映射」顺序一致。
  - m2/n1-n3：非阻塞，不改。dev 库迁移 011 已执行（`go run ./cmd/migrate`）。
- [x] 完整复跑（修 M1/m1 后）：lint / vet / `-race` 带 DB / 交叉 vet / gofmt / tsc / 513 tests / build → 全绿。

## 回滚点

- Step 1 后：down migration + `git checkout pkg/db/generated`。
- Step 2 后：`git checkout internal/agent`。
- 任一 Step 失败不影响其他已验证 Step。

## 实证记录（AC3，Pi 1.7.0，`--mode rpc --no-session` + `get_commands`，cwd=仓库根）

| 变体 | 对应 Agent 配置 | argv（信任/扩展/MCP 块） | `mcp` | `cache`/`btw`/`acp`（用户级 ext） | 命令总数 |
|---|---|---|---|---|---|
| A | 全 false（改动前） | `--no-extensions --approve` | ❌ | ❌ | 23 |
| B | mcp_inherit_pi（修复后） | `--no-extensions --approve -e builtin:mcp` | ✅ | ❌ | 24 |
| C | 两者 true | `--approve` | ✅ | ✅ | 39 |
| D | extensions_inherit_pi only | `--approve --no-mcp` | ❌ | ✅ | 38 |
| E | 两者 true（= C） | `--approve` | ✅ | ✅ | 39 |
| F | mcp_inherit_pi only（= B，复测） | `--no-extensions --approve -e builtin:mcp` | ✅ | ❌ | 24 |
| G | 两者 true + 自定义 servers | `--approve -e builtin:mcp` | ✅ | ✅ | 39（与 E 相同 → mergePaths 去重，无重复加载） |

结论：
- 修复前 A 的 `mcp` 不存在 → 11-29 的 `mcp_inherit_pi` 实际不可用，缺陷确认。
- B/F 证明 `-e builtin:mcp` 修复有效；D 证明单独开 `extensions_inherit_pi` 不会意外连 MCP（`--no-mcp` 仍在）；G 与 E 命令集完全一致，`builtin:mcp` 显式给出与自动发现等价。
- `codemode` 在所有变体都是 false：它不是命令而是 tool，`get_commands` 不列出；用户级扩展命令（`cache`/`btw`/`acp`/`submodel`）按预期只在无 `--no-extensions` 时出现。
- skills（`skill:*`）在全部变体都存在，与「context files / skills 不受本次改动影响」一致。
