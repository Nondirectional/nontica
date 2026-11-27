# Design：pi 能力解锁 v1

> 对应 `prd.md`。取证依据：`research/current-state.md`（代码库）、`research/pi-capabilities.md`（pi v1.6.1）、`research/advice.md`（架构建议）。

## 1. 设计目标与边界

| 目标 | 手段 |
|---|---|
| agent 指令对所有任务稳定生效 | agent 表加 `instruction` 列，claim 时随 `ClaimedTask` 下发，daemon 以 `--append-system-prompt <tmpfile>` 注入 |
| 修复任务简报丢失 | 删除 `ensureAgentsFile`；简报改由 daemon 以另一个 `--append-system-prompt` 注入 |
| 不让仓库自带 `.pi/*` 静默执行 | 固定 `--no-approve --no-skills --no-mcp` |
| 为 v2 留位 | 迁移一次建 `skills / mcp / mcp_enabled` 三列，v1 不读写 |

**不做**：配置目录隔离（`PI_CODING_AGENT_DIR`）、skills / MCP 加载、桌面端、热更新。理由见 `research/advice.md` A / C / G。

## 2. 数据层

### 2.1 迁移 `002_agent_capabilities.up.sql`

```sql
ALTER TABLE agent
    ADD COLUMN IF NOT EXISTS instruction  TEXT,
    ADD COLUMN IF NOT EXISTS skills       JSONB,
    ADD COLUMN IF NOT EXISTS mcp          JSONB,
    ADD COLUMN IF NOT EXISTS mcp_enabled  BOOLEAN NOT NULL DEFAULT false;
```

`002_agent_capabilities.down.sql`：

```sql
ALTER TABLE agent
    DROP COLUMN IF EXISTS instruction,
    DROP COLUMN IF EXISTS skills,
    DROP COLUMN IF EXISTS mcp,
    DROP COLUMN IF EXISTS mcp_enabled;
```

- 单事务、无 `CONCURRENTLY`，符合 `database-guidelines.md` §Migrations。
- `mcp_enabled` 默认 `false`：v2 打开时需显式开启（`advice.md` F）。

### 2.2 sqlc schema 指向目录

`sqlc.yaml` 当前 `schema: "pkg/db/migrations/001_init.up.sql"`（单文件），新增 002 后 sqlc 看不到新列。改为：

```yaml
schema: "pkg/db/migrations"
```

sqlc 会按文件名顺序读取目录下所有 `*.sql`，**包括 `.down.sql`**。已实测（sqlc v1.31.1，临时目录中放 001 + 002.up + 002.down）：`DROP COLUMN IF EXISTS` 不报错，生成的 `Agent` 结构体为 `Instruction pgtype.Text / Skills []byte / Mcp []byte / McpEnabled bool`。无需子目录退路。

注意：sqlc 把 `schema` 的相对路径再拼到 `sqlc.yaml` 所在目录后面，所以**只能用相对路径 `pkg/db/migrations`**（绝对路径会变成 `<绝对路径>/<绝对路径>`）。

### 2.3 查询 `pkg/db/queries/agent.sql`

`UpdateAgent` 已是 COALESCE 风格的部分更新，追加一行：

```sql
instruction = COALESCE(sqlc.narg('instruction'), instruction),
```

`CreateAgent` 追加 `instruction` 列与参数。`sqlc.narg` 生成的 Go 类型是 `pgtype.Text`（可空）——与现有 `Model` / `ThinkingLevel` 一致，无需 override。

**取舍**：`instruction` 用 `TEXT` 而非 `JSONB`——它就是一段文本，无结构。

## 3. 协议层

### 3.1 `ClaimedTask`（`internal/protocol/messages.go`）

新增一个字段：

```go
AgentInstruction string `json:"agent_instruction,omitempty"`
```

- 放在 `ClaimedTask` 而非新加 `GET /api/daemon/agents/{id}/config`：claim 是 daemon 已有的唯一拉取点，多一次往返没有收益；配置体量小（指令通常 < 10 KB）。
- 不传 `skills / mcp`：v1 daemon 不消费，避免协议里出现「有字段但没人读」。

### 3.2 `buildClaimedTasks`（`internal/handler/daemon.go`）

已有 per-claim 的 `agents map[string]db.Agent` 缓存，直接取 `agent.Instruction.String`。

### 3.3 `agentResponse` DTO（`internal/handler/handler.go`）

新增：

```go
Instruction *string `json:"instruction,omitempty"`
```

`omitempty` + 指针：空指令不出现在 JSON 里，与 `model` / `thinking_level` 一致。

## 4. HTTP 层

### 4.1 `POST /api/agents` — 扩展

`createAgentRequest` 新增 `Instruction string \`json:"instruction"\``；`CreateAgent` 填 `pgtype.Text{String: req.Instruction, Valid: req.Instruction != ""}`。

### 4.2 `PATCH /api/agents/{id}` — 新增

```go
type updateAgentRequest struct {
    Name               *string `json:"name"`
    Model              *string `json:"model"`
    ThinkingLevel      *string `json:"thinking_level"`
    RuntimeID          *string `json:"runtime_id"`
    MaxConcurrentTasks *int32  `json:"max_concurrent_tasks"`
    Instruction        *string `json:"instruction"`
}
```

语义：

- **指针 = 是否出现**。`nil` → `sqlc.narg` 传 `pgtype.Text{Valid: false}`（保持原值）；非 `nil` → 更新，其中空字符串 `""` 表示**清空**（`pgtype.Text{String: "", Valid: true}`）。这样 `PATCH {"instruction": ""}` 能清掉指令，而不传则不动。
- `name` 若给出必须非空（TrimSpace 后），否则 400。
- `runtime_id` 若给出：空字符串 = 解绑（`pgtype.UUID{Valid: false}`）；非空必须是对应 runtime 存在的 UUID，否则 400 / 404 沿用 `CreateAgent` 的 400。
- `max_concurrent_tasks` 若给出必须 ≥ 1。
- 404：agent 不存在（`pgx.ErrNoRows`）。
- 成功：200 + `agentResponse`，**先写库再广播** `NotifyAgentUpserted`（spec 的 commit → notify 规则）。

路由（`cmd/server/main.go`）：`r.Patch("/api/agents/{id}", h.UpdateAgent)`，放在 `r.Post("/api/agents", ...)` 之后。chi 自动给新路由配 OPTIONS（`r.Options("/*", …)` 已兜底）。

### 4.3 为什么 PATCH 用指针而不是 COALESCE 直传

`sqlc.narg` 的 `pgtype.Text{Valid:false}` 正是「不更新」的信号，与指针语义一一对应，不需要额外的 `fields []string` 参数。

## 5. CLI（`cmd/nontica`）

- `agentView`（`cmd/nontica/task.go:318`）加 `Instruction *string \`json:"instruction"\``。
- `apiClient` 加 `patch(ctx, path, body, out)`（一行转发到 `do`）。
- `agent create` 新增 `--instruction <text>`、`--instruction-file <path>`（二者互斥，file 优先级高，读失败报错）。
- 新增 `agent update <id>`：`--name / --model / --thinking / --runtime / --max-concurrent / --instruction / --instruction-file`；**只把用户显式改过的 flag 放进 body**（cobra `Flags().Changed(name)`），未改的不传 → 服务端保持原值。
- `agent list` 新增 `INSTR` 列：有指令显示 `yes`，否则 `-`。

跨平台：`cmd/nontica` 的 vet 规则（spec：`GOOS=darwin` / `GOOS=windows` 都要 vet）照常执行。

## 6. daemon 与 pi 启动

### 6.1 `ExecOptions`（`internal/agent/agent.go`）

```go
// AppendSystemPrompts lists text files appended to Pi's system prompt via
// --append-system-prompt, in order. Files are owned by the caller and must
// be removed by it after the run.
AppendSystemPrompts []string
```

选「文件路径列表」而非「文本列表」：`internal/agent` 不负责落盘，daemon 控制生命周期；且规避 pi 的 `resolvePromptInput` 歧义（文本恰等于已存在路径会被当文件读）。

### 6.2 `buildPiArgs`（`internal/agent/pi.go`）

新 argv 顺序：

```
--mode rpc
--session <path> | --no-session
--no-extensions
--no-approve --no-skills --no-mcp          ← 新增，固定
[--model M] [--thinking L]
--append-system-prompt <brief-file>       ← 新增，若有简报
--append-system-prompt <agent-file>       ← 新增，若有 agent 指令
...ExtraArgs
```

pi 装配顺序（`dist/core/system-prompt.js:70-109`）：`--append-system-prompt` 按 argv 顺序依次追加，都在仓库 AGENTS.md（project_context）之后、位于 system prompt 最末。简报在前、指令在后 → 指令离 user prompt 更近，且两段不互相覆盖。

### 6.3 daemon `handleTask`（`internal/daemon/daemon.go`）

在 `execenv.Prepare` 之后、`backend.Execute` 之前：

```go
promptFiles, err := writePromptFiles(task)   // 0600，位于 os.TempDir() 下 nontica-<task-id>/ 
defer removePromptFiles(promptFiles)
```

- `writePromptFiles` 返回 `[]string`：
  1. **简报文件**（总是存在）：内容 = 固定三句（"You are an agent scheduled by nontica. Work only inside this directory. When the task is complete, report the result in your final message."）+ `## Task` + prompt。**不含 cwd 路径**（pi 的 system prompt 已有独立 cwd 段）。
  2. **agent 指令文件**（`task.AgentInstruction != ""` 时）。
- 传 `AppendSystemPrompts: promptFiles`。
- `removePromptFiles` 在 `defer` 中执行，成功 / 失败 / 取消路径都覆盖；删除失败只打 Warn 日志。
- 临时文件不放在 worktree 内（避免出现在 diff 里），不放在 `~/.nontica` 下（无需持久）。

### 6.4 为什么保留简报（而不是只靠 user prompt）

简报承载的是**行为约束**（"只在当前目录工作"、"结果写在最终消息"），这些在 system prompt 层比在 user message 里更稳定；原实现把它塞进 worktree 的 `AGENTS.md` 是借用 pi 的 context file 机制，但会被仓库自带 `AGENTS.md` 挡掉。改走 `--append-system-prompt` 后，仓库 `AGENTS.md` 与简报**并存**：仓库规范（project_context）→ 简报 → agent 指令，三层各司其职。

### 6.5 `execenv.Prepare`（`internal/execenv/prepare.go`）

删除 `ensureAgentsFile` 及其调用、`agentsFileName` 常量。`Prepare` 的签名与返回值不变。对应测试（`prepare_test.go:59-64, 76-87, 90-105`）改为断言 **不写** `AGENTS.md`，并删除 `TestEnsureAgentsFileDoesNotOverwrite`。

## 7. 配置生效语义

- agent 配置变更（含指令）对**新 claim 的任务**生效；运行中任务不受影响。
- 依据：pi RPC 无运行期改 prompt 的命令（`research/pi-capabilities.md` D 节），每任务一个新进程。
- 这一点写进 README「已知限制」。

## 8. 安全考量

| 风险 | 处置 |
|---|---|
| 仓库自带 `.pi/mcp.json` / extensions 以 daemon 用户执行 | `--no-approve` 固定，不读用户 settings 的 `defaultProjectTrust` |
| 用户 `~/.pi/agent/skills/` 被自动加载 | `--no-skills`（v2 显式 `--skill` 仍可穿透） |
| 用户 `~/.pi/agent/mcp.json` 被连接 | `--no-mcp`（v2 走扩展 `registerMcpServer`） |
| agent 指令泄露到进程列表 | 走临时文件而非 argv 文本；文件 0600，任务结束删除 |
| 临时文件残留 | `defer` 删除；daemon 异常退出时残留于 `os.TempDir()`，由系统 tmp 清理 |
| 指令长度 | v1 不限制（pi 侧无上限）；若后续出问题再加 server 侧上限 |

## 9. 兼容性与回滚

- **协议**：`agent_instruction` 带 `omitempty`，旧 daemon 忽略未知字段（Go `encoding/json` 默认行为）→ 新 server + 旧 daemon 可共存；旧 server + 新 daemon 时字段缺失 → 不注入指令，等价于无指令。
- **数据库**：002 只加列、有 down；旧 server 对新列无感。
- **sqlc**：`schema` 改目录后重新生成，`pkg/db/generated` 提交。
- **回滚点**：迁移 002 之前（R1–R5 全部依赖它）。

## 10. 对比过的替代方案

| 方案 | 否决原因 |
|---|---|
| `PI_CODING_AGENT_DIR` 每 agent 隔离 | 凭据路径随之变化且无回退（`dist/config.js:510-516`），本机凭据在 `models.json` 非 `auth.json`，复制成本高（`advice.md` A） |
| 指令写进 worktree `AGENTS.md`（multica 做法） | 仓库已有 `AGENTS.md` 时被挡（现存缺陷）；worktree 一次性；与仓库规范混在一起 |
| 指令用 `--system-prompt` | 会**替换**默认 prompt，丢掉 pi 的工具说明与安全段 |
| 协议加 `GET /api/daemon/agents/{id}/config` | 多一次往返，配置体量不值得 |
| 把 `--append-system-prompt` 塞进 `ExtraArgs` | `internal/agent` 无法保证文件生命周期，且 flag 顺序不可控（简报必须在指令前） |
