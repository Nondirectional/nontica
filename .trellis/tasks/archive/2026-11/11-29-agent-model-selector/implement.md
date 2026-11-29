# Implement — agent 模型选择器

## 前置

- 读 `prd.md`、`design.md`；读 `.trellis/spec/backend/database-guidelines.md`（JSONB → `[]byte`、up/down 成对、sqlc 读取 down 文件）、`.trellis/spec/backend/quality-guidelines.md` §Testing（单测不得依赖真实 pi；DB 测试无 `DATABASE_URL` 时 skip；`-race`）。
- 本机 `sqlc` 不在 PATH：用 `go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate`，生成结果提交。
- 本地 Postgres（docker `nontica-postgres`，`:5433`）已运行，`make migrate` 可直接执行。

## M1 协议 + 存储

- [x] `internal/protocol/messages.go`：新增 `RuntimeModel` 结构体 + `Selector()`；`DaemonHeartbeatRequestPayload` 增加 `Models []RuntimeModel \`json:"models,omitempty"\``。
- [x] `pkg/db/migrations/005_runtime_models.up.sql` / `.down.sql`（`ADD COLUMN IF NOT EXISTS models JSONB NOT NULL DEFAULT '[]'` / `DROP COLUMN IF EXISTS`）。
- [x] `pkg/db/queries/runtime.sql`：新增 `UpdateRuntimeModels :exec`。
- [x] `sqlc generate`；确认 `pkg/db/generated/models.go` 中 `AgentRuntime.Models []byte`。
- [x] `make migrate` 到本地库；`make migrate-down` 再 `make migrate` 验证幂等（AC11）。
- 验证：`go build ./... && go vet ./...`
- 回滚点：删除 005 迁移 + `git checkout pkg/db/generated pkg/db/queries`

## M2 daemon 探测与上报

- [x] 新建 `internal/daemon/pi_models.go`：`piModelLister` 接口、`rpcModelProbe.ListModels`（`--mode rpc --no-session --offline --no-extensions`，写命令后关 stdin，逐行解析 response 帧，排序结果）、`setModels` / `pendingModels` / `markModelsReported` / `notifyModelsProbe` / `modelProbeLoop`。
- [x] `internal/daemon/daemon.go`：Daemon 增加字段（`models piModelLister`、`modelsMu`、`modelsJSON`、`modelsSent`、`modelsCond`）；`New` 默认 `rpcModelProbe{}`；`run()` 在 `registerWithRetry` 成功后 `go d.modelProbeLoop(ctx)`；`runRuntimeHeartbeat.tick` 传 `pendingModels()` 并在成功后 `markModelsReported()`；`reregister()` 成功后 `notifyModelsProbe()`。
- [x] `internal/daemon/client.go`：`Heartbeat(ctx, runtimeID, models)`。
- [x] `internal/daemon/config.go`：`ModelsRefreshInterval`（两个结构体 + 默认 `5m`）；`README.md` 配置表加 `models_refresh_interval`。
- [x] `internal/daemon/pi_models_test.go`：`#!/bin/sh` 假 pi（噪音帧 + response 帧）→ 解析正确；无输出 / `success:false` / 超时 → 错误；`setModels` 字节相同时返回 false；`pendingModels` 在 `markModelsReported` 后为 nil。
- 验证：`go test -race ./internal/daemon/...`
- 回滚点：`git checkout internal/daemon README.md`

## M3 server

- [x] `internal/handler/daemon.go` `DaemonHeartbeat`：`len(req.Models) > 0` → `UpdateRuntimeModels`，失败 Warn，`row.Models = raw` 后再 `notifyRuntimeHeartbeat`。
- [x] `internal/handler/handler.go`：`runtimeResponse.Models []protocol.RuntimeModel \`json:"models"\``、`decodeRuntimeModels`、`newRuntimeResponse` 填充。
- [x] `internal/handler/agent.go`：`validateAgentModel`；`CreateAgent` 与 `UpdateAgent` 接入（Update 按 design §5.3 处理"只改 runtime"的情况）。
- [x] 测试：`TestValidateAgentModel`（空 model / 无模型信息 / 命中 / 未命中）；DB 测试 `TestDaemonHeartbeatUpdatesModels`（带 models → `GetAgentRuntime.Models` 往返；不带 → 保持原值）。
- 验证：`go test -race ./internal/handler/...`（有 `DATABASE_URL`）
- 回滚点：`git checkout internal/handler`

## M4 桌面端

- [x] `desktop/src/shared/protocol.ts`：`RuntimeModel`、`Runtime.models?`。
- [x] 新建 `desktop/src/renderer/src/features/agents/model-options.ts`（`INHERIT_MODEL`、`modelSelector`、`formatContextWindow`、`modelLabel`、`modelOptions`、`modelBelongsTo`、`toModelValue`、`fromModelValue`、`runtimeLabel` 从 `AgentsPage.tsx` 迁入并由其 re-export）；`model-options.test.ts`。
- [x] `AgentDialog.tsx`：runtime 切换清空不属于新 runtime 的 model；模型 FormField 改为 `Select searchable` + 哨兵项 + "当前值（不在列表中）"项 + 空列表禁用提示。
- [x] `NewTaskDialog.tsx`：`useRuntimes()`，模型改为 `Select searchable`，第一项"跟随 agent"，选项来源跟随所选 agent 的 `runtime_id`。
- [x] 更新 `AgentDialog.test.tsx`、`NewTaskDialog.test.tsx`（见 design §6.5）。
- 验证：`cd desktop && pnpm vitest run && pnpm typecheck && pnpm lint`
- 回滚点：`git checkout desktop/src`

## M5 收尾

- [x] 手动：启动 daemon + desktop，打开 Agent 对话框确认下拉出现本机 56 个模型；选一个保存；改 `pi_executable` 为错误路径重启 daemon，确认列表保持（AC3）。
- [x] 对照 AC1–AC11 逐条勾选 prd.md。
- [x] 更新 `.trellis/spec/backend/quality-guidelines.md`（新增 "Runtime models (since 11-29-agent-model-selector)" 小节）与 `.trellis/spec/frontend/component-guidelines.md`（Select 的空值哨兵规则）。
- [x] `go vet ./... && go test -race ./... && cd desktop && pnpm lint && pnpm typecheck && pnpm test`

## 风险文件 / 重点审查

- `internal/daemon/pi_models.go`：stdin 关闭时机、ctx 超时后进程是否被 `cmd.Cancel` 正确回收（保持 `configureProcessGroup`）。
- `internal/handler/agent.go` `UpdateAgent`：只在 model/runtime 变化时校验，且 400 时不写库。
- `@non/ui` `Select` searchable 路径：选项 children 必须是单一字符串。
- `desktop/src/renderer/src/store/realtime.ts`：不改；确认 `upsertRuntime` 对新字段透传。
