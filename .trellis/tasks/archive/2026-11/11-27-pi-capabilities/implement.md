# Implement：pi 能力解锁 v1

> 执行顺序按依赖排：迁移 → sqlc → 协议 → server → daemon → execenv → CLI → 文档。每步末尾有验证命令；标注 `[R]` 的是回滚点。

## 0. 前置

- [x] 读 `.trellis/spec/backend/index.md` 的 Pre-Development Checklist；重点 `database-guidelines.md` §Migrations / §Query conventions、`directory-structure.md` §Platform seams。
- [x] `DATABASE_URL` 可用（docker compose 端口 5433）：`make dev-up` 或确认 Postgres 在跑。

## 1. 迁移 + sqlc `[R]`

- [x] 新建 `pkg/db/migrations/002_agent_capabilities.up.sql` / `.down.sql`（内容见 `design.md` §2.1）。
- [x] `sqlc.yaml`：`schema: "pkg/db/migrations/001_init.up.sql"` → `schema: "pkg/db/migrations"`（保持相对路径）。
- [x] `pkg/db/queries/agent.sql`：
  - `CreateAgent` 的列与 VALUES 加 `instruction`；
  - `UpdateAgent` 加 `instruction = COALESCE(sqlc.narg('instruction'), instruction),`。
- [x] `make sqlc`；确认 `pkg/db/generated/models.go` 的 `Agent` 多出 `Instruction pgtype.Text / Skills []byte / Mcp []byte / McpEnabled bool`，`UpdateAgentParams` 多出 `Instruction pgtype.Text`。
- [x] 此步之后 `go build ./...` 会因为 `CreateAgentParams` / `UpdateAgentParams` 字段变化而**可能**报错——若报错，先让 build 过（`CreateAgent` 调用处 `Instruction: pgtype.Text{}`），不改行为。

验证：
```bash
make sqlc && go build ./... && go vet ./...
go run ./cmd/migrate            # 期望输出 applied 002_agent_capabilities
go run ./cmd/migrate            # 第二次：无输出（幂等）
psql "$DATABASE_URL" -c '\d agent'   # 四列存在
```

回滚：`make migrate-down` → 四列消失；`git checkout pkg/db sqlc.yaml`。

## 2. 协议 + server

- [x] `internal/protocol/messages.go`：`ClaimedTask` 加 `AgentInstruction string \`json:"agent_instruction,omitempty"\``。
- [x] `internal/handler/handler.go`：`agentResponse` 加 `Instruction *string \`json:"instruction,omitempty"\``；`newAgentResponse` 填充（`pgtype.Text` → `*string`，`Valid=false` 为 nil）。
- [x] `internal/handler/agent.go`：
  - `createAgentRequest` 加 `Instruction string`；`CreateAgent` 填 `pgtype.Text{String, Valid: != ""}`。
  - 新增 `updateAgentRequest`（指针字段，见 `design.md` §4.2）与 `UpdateAgent` handler：
    - `pathUUID` 取 id；`decodeJSON`（空 body 与其它 JSON 端点一致返回 400，`{}` 才是「返回当前值」）；
    - `name` 非空校验、`runtime_id` 存在性校验（空串 = 解绑）、`max_concurrent_tasks ≥ 1`；
    - `h.DB.UpdateAgent(ctx, params)`；`pgx.ErrNoRows` → 404；
    - 成功：`h.Notifier.NotifyAgentUpserted(newAgentResponse(agent))` 后 `writeJSON(w, 200, …)`。
- [x] `internal/handler/daemon.go` `buildClaimedTasks`：`AgentInstruction: agent.Instruction.String`。
- [x] `cmd/server/main.go`：`r.Patch("/api/agents/{id}", h.UpdateAgent)`。

验证：
```bash
go build ./... && go vet ./...
go test ./internal/handler/... ./internal/protocol/...
# 手测（server 跑起来后）：
curl -s localhost:8080/api/agents -X POST -H 'content-type: application/json' \
  -d '{"name":"instr-probe","instruction":"Always answer in Chinese."}' | jq .
curl -s localhost:8080/api/agents/<id> -X PATCH -H 'content-type: application/json' \
  -d '{"instruction":""}' | jq .   # instruction 字段消失
curl -s localhost:8080/api/agents/<id> -X PATCH -d '{}' | jq .   # 不变
```

## 3. daemon：prompt 文件注入

- [x] `internal/agent/agent.go` `ExecOptions` 加 `AppendSystemPrompts []string`（注释说明：文件路径、调用方负责删除）。
- [x] `internal/agent/pi.go` `buildPiArgs`：
  - `--no-extensions` 之后追加 `--no-approve`, `--no-skills`, `--no-mcp`；
  - `--model/--thinking` 之后，按顺序为每个 `AppendSystemPrompts[i]` 追加 `--append-system-prompt <path>`（空串跳过）；
  - 仍在 `ExtraArgs` 之前。
- [x] `internal/agent/pi_test.go` `TestPiArgs`：三个现有用例的 `want` 加三个新 flag；新增用例「append system prompts」覆盖两文件顺序与空串跳过。
- [x] 新建 `internal/daemon/prompt_files.go`：
  - `const taskBriefHeader = "You are an agent scheduled by nontica. Work only inside this directory. When the task is complete, report the result in your final message."`；
  - `func writePromptFiles(task protocol.ClaimedTask) ([]string, error)`：`os.MkdirTemp("", "nontica-prompt-")` 下写 `brief.md`（header + `\n\n## Task\n\n` + prompt），`task.AgentInstruction != ""` 时再写 `agent-instruction.md`；两文件 `0600`；任一失败则清理已创建目录并返回 err；
  - `func removePromptFiles(files []string)`：删除文件与父目录（`os.RemoveAll` 父目录），失败 `slog.Warn`。
- [x] `internal/daemon/daemon.go` `handleTask`：`execenv.Prepare` 之后调用 `writePromptFiles`，失败走 `reportTerminal(... "agent_error")`；`defer removePromptFiles`；`ExecOptions.AppendSystemPrompts = promptFiles`。
- [x] `internal/daemon/prompt_files_test.go`：有 / 无指令两种情况，断言文件数量、权限 `0600`、brief 内容含 prompt、`removePromptFiles` 后目录不存在。

验证：
```bash
go test ./internal/agent/... ./internal/daemon/... ./internal/execenv/...
NONTICA_PI_INTEGRATION=1 go test ./internal/agent/ -run TestPiExecuteIntegration -v   # 可选，需 pi
```

## 4. execenv：去掉 AGENTS.md 简报

- [x] `internal/execenv/prepare.go`：删除 `agentsFileName`、`ensureAgentsFile` 及 `Prepare` 中的调用；更新包注释（去掉「写 AGENTS.md」相关措辞）。
- [x] `internal/execenv/prepare_test.go`：
  - `TestPrepareCreatesWorktree`：把「读 AGENTS.md 含 prompt」改为断言 `AGENTS.md` **不存在**；
  - `TestPrepareNonGitRunsInPlace`：保持「非 worktree 不写」断言；
  - 删除 `TestEnsureAgentsFileDoesNotOverwrite`。

验证：
```bash
go test ./internal/execenv/...
```

## 5. CLI

- [x] `cmd/nontica/client.go`：加 `func (c *apiClient) patch(ctx, path, body, out any) error`。
- [x] `cmd/nontica/task.go` `agentView`：加 `Instruction *string \`json:"instruction"\``。
- [x] `cmd/nontica/agent.go`：
  - `newAgentCreateCmd`：`--instruction`、`--instruction-file`（互斥；file 读取 `os.ReadFile`，读失败返回 err）；非空才放进 body。
  - 新增 `newAgentUpdateCmd`：`Use: "update <id>"`；flags `--name --model --thinking --runtime --max-concurrent --instruction --instruction-file`；只把 `cmd.Flags().Changed(x)` 的放进 body；`--instruction ""` 显式清空；调用 `client.patch(..., "/api/agents/"+id, body, &agent)`；打印 `agent <name> updated`。
  - `newAgentListCmd`：表头与行加 `INSTR` 列（`yes` / `-`）。
- [x] `cmd/nontica/agent_test.go`（若不存在则新建）：测 `--instruction-file` 读文件与 `Changed` 过滤逻辑（可把 body 组装抽成纯函数 `buildUpdateBody(flags)`）。

验证：
```bash
go test ./cmd/nontica/...
CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/
```

## 6. 类型镜像与文档

- [x] `desktop/src/shared/protocol.ts` `Agent` 接口加 `instruction?: string`（仅类型，无 UI）。
- [x] `README.md`：
  - API 表 `POST /api/agents` 加 `instruction?`；新增一行 `PATCH /api/agents/{id}`；
  - 「已知限制」加：agent 配置变更对新任务生效、运行中任务不受影响；v1 固定 `--no-skills --no-mcp`，skills / MCP 为 v2。
  - 架构段提到 pi 启动参数的地方（若写了 `--no-extensions`）补上三个新 flag。

验证：
```bash
cd desktop && npx tsc --noEmit -p .   # 或项目的 typecheck 脚本
```

## 7. 收尾检查（最后一轮全量）

```bash
export PATH="$HOME/go/bin:$PATH"
go build ./... && go vet ./... && golangci-lint run ./...
DATABASE_URL=... go test -race -count=1 ./...
```

- [x] 所有 AC（`prd.md` AC1–AC8）逐条勾选，AC4 用 `NONTICA_PI_INTEGRATION=1` 真跑一次或在 daemon 日志里确认 argv。
- [x] `python3 .trellis/scripts/task.py` 的 check 流程（`trellis-check`）。

## 回滚点

| 阶段 | 回滚方式 |
|---|---|
| 1 之后 | `make migrate-down` + `git checkout pkg/db sqlc.yaml` |
| 2 之后 | `git checkout internal/protocol internal/handler cmd/server`（daemon 仍兼容：字段 omitempty） |
| 3–4 之后 | `git checkout internal/agent internal/daemon internal/execenv` |
| 全部 | 单个 commit 前整体 `git stash`；分 commit 则按阶段 revert |

## 给 sub-agent 的上下文清单

见同目录 `implement.jsonl`（实现时注入）与 `check.jsonl`（检查时注入）。
