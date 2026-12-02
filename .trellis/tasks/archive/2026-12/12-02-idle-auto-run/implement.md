# 闲时自动推进 issue（auto-run）— 执行计划

对应 `prd.md` / `design.md`。路径相对仓库根。每步含验证命令；DB 测试在无 `DATABASE_URL` 时自动跳过，提交前必须带库跑一遍。

## 0. 前置

- 读 `.trellis/spec/backend/index.md` checklist：§Toolchain（PATH / GOPROXY / lint 门禁）、`sqlc generate` 后提交 `pkg/db/generated`、`cmd/nontica` 需 darwin + windows 双 vet。
- 读 `.trellis/spec/frontend/index.md` checklist：`@non/ui` 优先、业务组件放 `features/`、`shared/protocol.ts` 镜像 Go wire 类型、UI 文案简体中文（D10）。

## 1. 数据层（R1 / R2）

- [x] 1.1 `pkg/db/migrations/014_idle_auto_run.up.sql`：`issue.auto_run BOOLEAN NOT NULL DEFAULT false`；`workspace.auto_run_config JSONB NOT NULL DEFAULT '{}'`；`task` source CHECK 扩为 `('api','cli','auto')`（先 `DROP CONSTRAINT task_source_check` 再 ADD）。
- [x] 1.2 `014_idle_auto_run.down.sql`：（实际：不改写数据而是拒绝——存在任何 `task.source='auto'` 行时 `RAISE EXCEPTION 'cannot roll back 014: auto-run tasks exist; delete them first'`，再收回 CHECK `('api','cli')`、删两列）→ CHECK 收回 `('api','cli')` → 删两列。
- [x] 1.3 `pkg/db/queries/issue.sql`：`CreateIssue` / `UpdateIssue` 加 `auto_run`（Update 用 `sqlc.narg('auto_run')::boolean`）；新增 `ListOpenAutoRunIssues :many`（`workspace_id` + `auto_run = true AND status = 'open' ORDER BY created_at ASC`）（实际：无 LIMIT，取全候选由 Go 循环 `slots <= 0` break 控量）。
- [x] 1.4 `pkg/db/queries/workspace.sql`：`UpdateWorkspace` 加 `auto_run_config`（`sqlc.narg`）；新增 `ListWorkspacesWithAutoRun :many`（`auto_run_config->>'enabled' = 'true'`）。
- [x] 1.5 `pkg/db/queries/task.sql`：新增 `CountActiveAutoRunTasks :one`（`workspace_id` + `source='auto'` + status in queued/dispatched/running）。
- 验证：`make sqlc`（`sqlc generate`）→ `go build ./...`。

## 2. 配置模型与判定函数（R2 / AC3）

- [x] 2.1 `internal/handler/autorun.go`（实际：不在 internal/service/auto_run.go）：`AutoRunConfig` / `BusyInterval` 类型、`validateAutoRunConfig(raw []byte)`（`json.Decoder.DisallowUnknownFields` + 校验：时区 `time.LoadLocation`、`max_in_flight` 1–10、`HH:MM` 且 `00:00`–`23:59`、days ⊆ 1..7 且非空）、`IsIdleAt(cfg, now)`；缺省值在验证时补齐（timezone 空 → UTC，`max_in_flight` 缺键 → `defaultAutoRunMaxInFlight = 2`），无 `DefaultAutoRunConfig()`（表单默认值由桌面端 `DEFAULT_AUTO_RUN_CONFIG` 承担）。
- [x] 2.2 `internal/handler/autorun_test.go`（实际：不在 internal/service/auto_run_test.go）：表驱动覆盖 AC3 全部用例（含 `2026-12-01T22:30Z` → Asia/Shanghai 周二 06:30、跨午夜 `days=[6] 23:00–02:00` 含周日 01:00 忙时、`start==end` 不覆盖、`enabled=false` 恒忙、`busy=[]` 恒闲）——`TestIsIdleAt` / `TestParseHHMM` / `TestValidateAutoRunConfig`。注意 Go `time.Weekday` 周日=0 → ISO 转换。
- 验证：`go test ./internal/service/`。

## 3. API 层（R3 / AC1 / AC2 / AC4 / AC9）

- [x] 3.1 `internal/handler/workspace.go`：`updateWorkspaceRequest.AutoRunConfig *json.RawMessage`；`validateAutoRunConfig` 失败 → 400 原文；`workspaceResponse.AutoRunConfig json.RawMessage`（实际：原样回传存储 JSON，非结构体反序列化；列为 `{}` 时回 `{}`）；沿用 `NotifyWorkspaceUpserted` 广播。
- [x] 3.2 `internal/handler/issue.go`：`createIssueRequest.AutoRun bool`、`updateIssueRequest.AutoRun *bool`、`issueResponse.AutoRun`；`CreateIssue` / `UpdateIssue` 填 `params.AutoRun`。
- [x] 3.3 `internal/service/issue.go` `humanIssueTransitions` 加 `IssueStatusInProgress: {IssueStatusOpen: true}`；`UpdateIssue` 在 `to == open && current.Status == in_progress` 时先 `CountActiveRuns(issueID)`，`> 0` → 409 `"issue has active runs"`。
- [x] 3.4 测试（实际：集中在 `autorun_db_test.go`——`TestUpdateWorkspaceAutoRunConfigValidation` / `TestUpdateWorkspaceAutoRunConfigBroadcast`（AC1 每项 400、AC2 往返 + `ui:workspace` 帧含 config）、`TestIssueAutoRunFlag`（AC4 指针语义）、`TestUpdateIssueInProgressToOpen`（AC9 409 与成功路径），不在 workspace_test.go / issue_test.go）。
- 验证：`DATABASE_URL=… go test -race -count=1 ./internal/handler/ ./internal/service/`。

## 4. 调度器（R4 / AC5–AC7 / AC10）

- [x] 4.1 `internal/handler/task.go` + `internal/handler/issue.go`（实际：抽出的是 `resolveAgentForTaskCtx`（task.go）与共享入队路径 `enqueueIssueRun(ctx, ws, issue, issueRunParams)`（issue.go），无 `createIssueRunTx`；`CreateIssueRun` 与自动调度都走它，行为不变）。
- [x] 4.2 `internal/handler/autorun.go`（实际：新文件为 autorun.go，非 issue.go 内）`(*Handler).EnqueueAutoRun(ctx, ws db.Workspace, issue db.Issue) (db.Task, error)`：prompt = `title + "\n\n" + description`（description 为空则只用 title），`Source: "auto"`，继承 cwd / project / workspace / context_files，事务内 `AdvanceIssue: true` 把 issue `open → in_progress`（CAS，调度器去重），commit 后 `notifyTaskQueued` + `notifyTaskUpserted` + 广播 `ui:issue`。
- [x] 4.3 `cmd/server/autorun_scheduler.go`（实际：文件名 autorun_scheduler.go）：`runAutoRunTick(ctx, h, now time.Time)`（主体，可测）+ `startAutoRunScheduler(ctx, h)`（30s ticker，`go` 起在 `cmd/server/main.go` 与 sweeper 并列）。每 ws：`AutoRunTick` → `validateAutoRunConfig`（失败返回 error）→ `IsIdleAt` → `CountActiveAutoRunTasks` → slots → `ListOpenAutoRunIssues(ws.ID)` → 逐个 `EnqueueAutoRun`，单 issue 失败记 error 继续下一个。
- [x] 4.4 `internal/handler/autorun_db_test.go`（实际：无 cmd/server 测试文件——tick 主体在 handler 的 `AutoRunTick`，从 handler 包直接测）：`TestAutoRunScheduler`（AC5 入队含继承字段 + prompt、AC6 节流满 / 补 1 / 补 3 按 created_at、AC7 作用域两 workspace 互不影响、关闭后不补）、`TestAutoRunSchedulerRobustness`（AC10 agent 缺失不 panic 下一 tick 重试）、`TestAutoRunTickSkipsUnparsedConfig`。用测试库 + 直接调用 `runAutoRunTick` 注入 `now`。
- 验证：`DATABASE_URL=… go test -race -count=1 ./cmd/server/ ./internal/handler/`。

## 5. daemon 简报（R5 / AC8）

- [x] 5.1 `internal/protocol/messages.go` `ClaimedTask` 加 `Source string \`json:"source,omitempty"\``；`internal/handler/daemon.go` claim 构造处填充。
- [x] 5.2 `internal/daemon/prompt_files.go`：`briefOptions.unattended bool`；`taskBriefUnattended` 常量（英文，含 `unattended` / `no human` / `do not stop` 语义）；`taskBrief` 在非对话 task 且 `unattended` 时追加。
- [x] 5.3 `internal/daemon/daemon.go:667`（实际行号）：`unattended: task.Source == "auto"`。
- [x] 5.4 `prompt_files_unattended_test.go`（实际：文件名 prompt_files_unattended_test.go）：auto task 简报含该段；api / cli 不含。
- 验证：`go test ./internal/daemon/ ./internal/protocol/`。

## 6. CLI（R7）

- [x] 6.1 `cmd/nontica/issue.go`（实际：命令实现在现有 issue.go，未新建 issue_update.go）：`issue update <id> [--auto-run|--no-auto-run] [--title T] [--description D]`；至少一个 flag 必填；只 PATCH 出现的字段。
- [x] 6.2 `issue list` / `issue show` 输出加自动推进标记（AUTO 列 / `auto_run: true`）；`workspace show` 打印 `auto_run_config`（JSON 缩进）。
- 验证：`go test ./cmd/nontica/` + darwin / windows 双 `go vet`（见 spec）。

## 7. 协议兼容说明

- `protocol.ClaimedTask` 加 `source` 是 wire 增量变更：老 daemon 忽略未知字段；新 daemon 对老 server 收到空 source 当作非 auto。无需其他协议改动。

## 8. 桌面端（R8 / AC11）

- [x] 8.1 `desktop/src/shared/protocol.ts`：`Issue.auto_run: boolean`、`Workspace.auto_run_config: AutoRunConfig`、`BusyInterval` 类型（与 Go DTO 对齐）。
- [x] 8.2 `desktop/src/renderer/src/lib/autoRun.ts`：`BusyInterval` / `AutoRunConfig` 类型、`DEFAULT_AUTO_RUN_CONFIG`、`isIdleAt(cfg, now)`、`nextBoundary(cfg, now)`；用 `Intl.DateTimeFormat(…, { timeZone, hourCycle: 'h23' })` 取配置时区下的星期与时刻（先解析时区再判 busy，坏 zone fail-closed，与 Go 一致）。
- [x] 8.3 `desktop/src/renderer/src/lib/autoRun.test.ts`：与 Go 版同一组 AC3 用例 + 「本地 `America/New_York`，配置 `Asia/Shanghai`」用例。
- [x] 8.4 `desktop/src/renderer/src/api/client.ts`：`updateWorkspace(wsId, { auto_run_config })`、`updateIssue(wsId, id, { auto_run })`（已有 `updateIssue` 则扩字段）。
- [x] 8.5 `desktop/src/renderer/src/features/autorun/IdleAutoRunDialog.tsx`（实际：目录为 features/autorun/）：`AppDialog` 表单（enabled Switch / timezone Select(`Intl.supportedValuesOf('timeZone')`) / max_in_flight 1–10 / 忙时行增删）+ `useNow(30_000)` 徽标（表单当前值 → `isIdleAt`）；保存 PATCH，400 显示服务端原文。
- [x] 8.6 `WorkspaceSwitcher.tsx` 下拉每项加「闲时推进设置」入口按钮。
- [x] 8.7 issue 列表 / 详情加「自动推进」`Switch` → `PATCH { auto_run }`。
- [x] 8.8 测试：`autoRun.test.ts`（8.3）+ `features/autorun/IdleAutoRunDialog.test.tsx`（默认值、徽标随表单值与 30s 定时器变化、PATCH body 仅含 `auto_run_config`、收到 `ui:workspace` 帧后 store 更新）+ `IssuesPage.test.tsx` / `IssueDetail.test.tsx` issue 开关 PATCH 测试。
- 验证：`pnpm -C desktop exec tsc --noEmit` && `pnpm -C desktop test`。

## 9. 测试矩阵与提交

- [x] 9.1 全量：`DATABASE_URL=… go test -race -count=1 ./...`、`make vet`、`make lint`（实际：race 全量 + `make vet` 通过；本机未装 golangci-lint，`make lint` 未跑）。
- [x] 9.2 `cmd/nontica`：`go test ./cmd/nontica/` + `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` + `CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/`。
- [x] 9.3 README 补 `issue update` / `auto_run` / 闲时推进说明；`.trellis/spec/backend/database-guidelines.md` 补迁移 014 与 `task.source='auto'`（Phase 3.3 spec 更新时一并做）。

## 回滚点

- 迁移 014 有 down；`auto_run_config` 默认 `{}` = 关闭，老 workspace 升级后行为不变。
- 调度器是独立 goroutine，出错只记日志不影响 HTTP；最坏情况停用调度器（不启 goroutine）即回到旧行为，schema 变更可保留。
