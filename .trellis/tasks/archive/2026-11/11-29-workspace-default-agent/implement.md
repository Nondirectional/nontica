# Implement — 工作区默认 Agent（Nino）

## 前置

- 读 `prd.md`、`design.md`；读 `.trellis/spec/backend/database-guidelines.md`（迁移命名、sqlc 读 down 文件、无 FK）、`.trellis/spec/backend/quality-guidelines.md` §Testing（DB 测试无 `DATABASE_URL` 时 skip；`-race`；新 mutation 后广播 `ui:*`）、`.trellis/spec/frontend/type-safety.md`（wire 与 `shared/protocol.ts` 同一提交同步）、`.trellis/spec/frontend/state-management.md`（WS 是唯一数据源，不轮询 HTTP）。
- 本机 `sqlc` 不在 PATH 时用 `go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate`（与 11-29-agent-model-selector 一致），生成结果提交。
- 本地 Postgres（docker `nontica-postgres`，`:5433`）已运行；`make migrate` 可直接执行。

## M1 迁移 + sqlc（后端数据层）

- [x] `pkg/db/migrations/007_agent_system_key.up.sql` / `.down.sql`（design §2.1）。
- [x] `pkg/db/queries/agent.sql`：`CreateAgent` 加 `system_key`；新增 `GetAgentBySystemKey :one`；`ListAgents` 改 `ORDER BY (system_key IS NULL), created_at DESC`；删除 `GetAgentByName`。
- [x] `sqlc generate`；确认 `pkg/db/generated/models.go` 的 `Agent.SystemKey pgtype.Text`、`agent.sql.go` 的 `CreateAgentParams.SystemKey`。
- [x] `go build ./...`（`GetAgentByName` 被删后 `task.go` 会编译失败——这是 M3 的改动点，M1 与 M3 在同一提交内完成）。
- [x] `make migrate`；`make migrate-down` 再 `make migrate` 验证幂等；在已有 `default` 行的库上验证回填（AC2）。
- 验证：`go build ./... && go vet ./...`
- 回滚点：删除 007 两个文件 + `git checkout pkg/db/generated pkg/db/queries`

## M2 后端 handler

- [x] 新建 `internal/handler/nino.go`：常量 `NinoSystemKey` / `NinoName` / `NinoInstruction`；`ensureNino(ctx) (db.Agent, bool, error)`（先 `GetAgentBySystemKey`，未命中 `CreateAgent`，23505 冲突时重读）；`BootstrapNino` handler（201/200，仅新建时 `NotifyAgentUpserted`）。
- [x] `internal/handler/handler.go`：`agentResponse.SystemKey string json:"system_key,omitempty"`；`newAgentResponse` 填充。
- [x] `internal/handler/task.go`：删除 `defaultAgentName`；`resolveAgent` 无 id 分支改 `ensureNino`。
- [x] `internal/handler/agent_delete.go`：守卫改 `agent.SystemKey.Valid`，文案 `"workspace agent cannot be deleted"`，注释同步。
- [x] `internal/handler/agent.go` `UpdateAgent`：`updateAgentParams` 后立刻 `GetAgent`（404 处理保留）；Nino 改名 → 400 `"the workspace agent cannot be renamed"`；runtime / model 校验复用该 `current`，删除条件加载。
- [x] `cmd/server/main.go:133`：加 `r.Post("/api/agents/nino", h.BootstrapNino)`。
- [x] `internal/handler/ui_ws_test.go` `newUIHandler`：加 `r.Post("/api/agents/nino", h.BootstrapNino)`、`r.Get("/api/agents", h.ListAgents)`。
- 验证：`go build ./... && go vet ./...`
- 回滚点：`git checkout internal/handler cmd/server`

## M3 后端测试

- [x] 新建 `internal/handler/nino_test.go`（design §6.1）：`TestBootstrapNinoIdempotent`、`TestCreateTaskWithoutAgentFallsToNino`、`TestListAgentsPutsNinoFirst`、`TestNinoGuards`（DELETE 409 / PATCH name 400 / PATCH instruction 200）。
- [x] `internal/handler/agent_delete_test.go:33` 子测试改为 `SystemKey: nino` 的行 + 新文案。
- 验证：`DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./internal/handler/...`
- 回滚点：`git checkout internal/handler/*_test.go`

## M4 CLI

- [x] `cmd/nontica/agent.go`：`agentView` 加 `SystemKey string json:"system_key"`；`agent list` 表头 / 行加 `KEY` 列（`-` / `nino`）；`newAgentDeleteCmd` Long 文案改为描述 workspace agent。
- [x] `cmd/nontica/agent_test.go`：若有 `agent list` 输出测试则同步；`mcpMark` 表驱动不变。
- 验证：`CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/`
- 回滚点：`git checkout cmd/nontica`

## M5 桌面端协议 + bootstrap

- [x] `desktop/src/shared/protocol.ts`：`Agent.system_key?: string`。
- [x] `desktop/src/renderer/src/api/client.ts`：`bootstrapNino()`；`deleteAgent` 注释改。
- [x] `desktop/src/renderer/src/realtime/ws.ts`：`EventUISnapshot` 分支后做 bootstrap（in-flight 标记、失败静默、成功 `upsertAgent`）。
- [x] `desktop/src/renderer/src/realtime/ws.test.ts`：快照含 Nino 不调；不含调一次并 upsert；连续快照只调一次。
- 验证：`pnpm -C desktop exec tsc --noEmit && pnpm -C desktop exec vitest run src/renderer/src/realtime`（21 passed）
- 回滚点：`git checkout desktop/src/shared desktop/src/renderer/src/realtime desktop/src/renderer/src/api`

## M6 桌面端 UI

- [x] `AgentsPage.tsx`：排序（system agent 置顶）、badge「工作区」、删除按钮条件、说明文案。
- [x] `AgentDialog.tsx`：system agent 时 name `Input` disabled + hint。
- [x] `NewTaskDialog.tsx` / `NewIssueDialog.tsx`：agentId 默认选中 Nino（快照晚到也要能自动选中）；hint 文案「留空则交给工作区 agent（Nino）」。
- [x] `IssueDetail.tsx`：`defaultAgentName` 回退到 Nino 的名字。
- [x] 测试：`AgentsPage.test.tsx`（badge / 无删除 / 置顶）、`AgentDialog.test.tsx`（name disabled）、`NewTaskDialog.test.tsx` / `NewIssueDialog.test.tsx`（默认选中 Nino）、`IssueDetail.test.tsx`（如有相关断言）。
- 验证：`pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test && pnpm -C desktop build`（tsc 0 错误；35 文件 / 420 用例全绿；build 产出 out/main/preload `.cjs`）
- 回滚点：`git checkout desktop/src/renderer/src/features`

## M7 收尾

- [ ] 手动：启动 server + desktop，Agents 页第一行是 Nino 带「工作区」badge，编辑器 name 灰掉；新建任务 / issue 默认选中 Nino；不带 agent 用 CLI `nontica task create` 落到 Nino。
- [x] 对照 prd.md AC1–AC8 逐条勾选。
- [x] spec 更新：`.trellis/spec/backend/database-guidelines.md`（system_key 身份列 + 部分唯一索引模式；resolveAgent 按 key 不按 name）、`.trellis/spec/backend/quality-guidelines.md`（工作区 agent 守卫：不可删 / 不可改名；mutation 后广播）、`.trellis/spec/frontend/component-guidelines.md`（system agent 的 UI 规则：置顶 / badge / name 只读 / 新建入口默认选中）。
- [x] 全量：`go vet ./... && golangci-lint run ./... && go test -race ./... && pnpm -C desktop typecheck && pnpm -C desktop test`
  实测：golangci-lint 0 issues、tsc 0 错误、vitest 35 文件 / 422 用例、build 成功；仓库没有 `lint` script（只有 `typecheck` / `test`）。
- 回滚点：`git checkout .trellis/spec`

## 风险文件 / 重点审查

- `pkg/db/migrations/007_agent_system_key.up.sql`：回填子查询只取最早一条；索引建在 UPDATE 之后（若先建索引、两条 `default` 都会被 UPDATE 命中而违反唯一）。
- `internal/handler/nino.go` `ensureNino`：23505 分支要重读而不是返回错误；`BootstrapNino` 只在 created 时广播。
- `internal/handler/agent.go` `UpdateAgent`：改为无条件 `GetAgent` 后，`needsCurrentModel || needsCurrentRuntime` 的重复加载要删掉；404 路径不回归。
- `desktop/src/renderer/src/realtime/ws.ts`：bootstrap 失败不能影响快照应用；重连风暴时不能重复 POST。
- `NewTaskDialog.tsx`：默认选中 Nino 后 `handleAgentChange` 的 model 回退逻辑不能被自动选中误触发。
