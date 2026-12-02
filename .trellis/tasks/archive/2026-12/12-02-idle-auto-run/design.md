# 闲时自动推进 issue（auto-run）— 技术设计

对应 `prd.md` 的 R1–R8 / AC1–AC11。所有路径相对仓库根 `nontica/`。

## 0. 设计原则

- **复用而非复制**：自动 run 就是一个普通 task（`source='auto'`），走与手动 run 相同的 `CreateTask` + notify 路径；daemon / 协议零改动，只有任务简报按 source 加一段文案。
- **节流而非排空**：调度器每 tick 只「补到」`max_in_flight`，不一次性入队全部候选，队列里永远只有少量自动 run。
- **时区进配置**：server 跑在 Docker 里通常是 UTC，判定用的 `now` 必须按配置的 `timezone` 解释；Go 与 TS 两份判定函数共享同一组表驱动用例。

## 1. 数据层

### 1.1 迁移 `014_idle_auto_run`

`pkg/db/migrations/014_idle_auto_run.up.sql`：

```sql
ALTER TABLE issue ADD COLUMN auto_run BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE workspace ADD COLUMN auto_run_config JSONB NOT NULL DEFAULT '{}';
ALTER TABLE task DROP CONSTRAINT task_source_check;
ALTER TABLE task ADD CONSTRAINT task_source_check CHECK (source IN ('api','cli','auto'));
```

> CHECK 约束名以 `001_init.up.sql` 里的实际名字为准（ inline CHECK 的默认名是 `<table>_<column>_check`，即 `task_source_check`）。（实现修正）down 迁移**不改写数据而是拒绝**：存在任何 `task.source='auto'` 行（含终态）时 `RAISE EXCEPTION 'cannot roll back 014: auto-run tasks exist; delete them first'`，由人先删任务再回滚。

### 1.2 sqlc 查询

- `pkg/db/queries/issue.sql`：`CreateIssue` / `UpdateIssue` 加 `auto_run`（`UpdateIssue` 用 `sqlc.narg('auto_run')` 保持指针语义）；新增 `ListOpenAutoRunIssues :many`（`WHERE workspace_id = @workspace_id AND auto_run = true AND status = 'open' ORDER BY created_at ASC`）。（实现修正）**无 LIMIT**：一次取全候选，Go 循环里 `slots <= 0` 时 break，补满即停。
- `pkg/db/queries/workspace.sql`：`UpdateWorkspace` 加 `auto_run_config`（`sqlc.narg`）；新增 `ListWorkspacesWithAutoRun :many`（`WHERE auto_run_config->>'enabled' = 'true'`，避免每 tick 全表扫 workspace）。
- `pkg/db/queries/task.sql`：新增 `CountActiveAutoRunTasks :one`（`SELECT count(*) FROM task WHERE workspace_id = @workspace_id AND source = 'auto' AND status IN ('queued','dispatched','running')`）。

### 1.3 配置类型 `internal/handler/autorun.go`（实现修正：不在 internal/service）

```go
// AutoRunConfig is the workspace-level idle-window configuration (prd R2).
// The zero value / "{}" is "disabled": Enabled=false and nothing else matters.
type AutoRunConfig struct {
	Enabled     bool         `json:"enabled"`
	Timezone    string       `json:"timezone"`
	MaxInFlight int          `json:"max_in_flight"`
	Busy        []BusyWindow `json:"busy"` //（实现修正：实际类型名 BusyInterval）
}

// BusyWindow is a recurring weekly busy interval. Days are ISO weekdays
// (1=Mon … 7=Sun); End <= Start spans midnight into the next day.
type BusyWindow struct {
	Days  []int  `json:"days"`
	Start string `json:"start"` // "HH:MM", 24h
	End   string `json:"end"`
}
```

- （实现修正）验证函数名为 `validateAutoRunConfig(raw []byte) (AutoRunConfig, error)`（handler 包内，非 `ParseAutoRunConfig`）：`Unmarshal`（`DisallowUnknownFields`）→ 校验（时区 `time.LoadLocation`、`max_in_flight` 1–10、时间 `HH:MM` 且 00:00–23:59、days ⊆ 1..7 且非空、未知字段 → 错误）；`{}` / 空 → 关闭。缺省值在验证时补齐：`timezone` 空字符串 → `UTC`，`max_in_flight` 键缺失 → 常量 `defaultAutoRunMaxInFlight = 2`（显式 `0` 报 400）。
- `IsIdleAt(cfg AutoRunConfig, now time.Time) bool`：`!Enabled → false`；`len(Busy)==0 → true`；否则 `now` 先 `In(loc)`，取 ISO weekday + 当日秒数，对每个 window 判断「当日落在 start..end」或「昨日 window 跨午夜且 now < end」。
- `DefaultAutoRunConfig()`：`{Enabled:false, Timezone:"Asia/Shanghai", MaxInFlight:2, Busy:[]}`，供 UI 默认值与 `ui:workspace` 帧填充。（实现修正：server 侧无此函数；server 在 `validateAutoRunConfig` 内补齐缺省（UTC / 2），`Asia/Shanghai` 表单默认值由桌面端 `DEFAULT_AUTO_RUN_CONFIG` 承担。）
- **英文文案（供 AC8 测试断言）**：简报段标题 `Unattended run`；测试用关键词 `unattended`、`no human`、`do not stop`。

## 2. API 层

### 2.1 workspace

- `updateWorkspaceRequest` 加 `AutoRunConfig *json.RawMessage \`json:"auto_run_config"\``；非 nil 时 `ParseAutoRunConfig` → 失败 `writeError(400, err)`；成功 `params.AutoRunConfig = raw`。
- （实现修正）`workspaceResponse` 的 `AutoRunConfig` 用 `json.RawMessage`（存储 JSON 原样回传，写时已验证），非结构体反序列化；请求侧 `AutoRunConfig *json.RawMessage` 出现即整体替换，响应 / `ui:workspace` 帧直接回 `json.RawMessage`（列为 `{}` 时也回 `{}`）。
- 成功后已有的 `h.Notifier.NotifyWorkspaceUpserted` 广播 `ui:workspace`。
- `GET /api/workspaces`、`GET /api/workspaces/{id}` 复用同一 `newWorkspaceResponse`，自动带上。

### 2.2 issue

- `createIssueRequest` 加 `AutoRun bool \`json:"auto_run"\``；`updateIssueRequest` 加 `AutoRun *bool \`json:"auto_run"\``。
- `issueResponse` 加 `AutoRun bool \`json:"auto_run"\``。
- `UpdateIssue` handler：`req.AutoRun != nil` → `params.AutoRun = pgtype.Bool{Bool: *req.AutoRun, Valid: true}`（sqlc 对 `sqlc.narg('auto_run')::boolean` 生成 `pgtype.Bool`）。
- 状态机：`internal/service/issue.go` 的 `humanIssueTransitions` 加 `in_progress → open`；`UpdateIssue` 里 `status` 变更的分支增加校验「目标 `open` 且当前 `in_progress` 时，`CountActiveRuns(issueID) == 0`」，否则 409 "issue has active runs"。

## 3. 调度器 `cmd/server/autorun_scheduler.go`（实现修正：文件名 autorun_scheduler.go）

```go
// startAutoRunScheduler tops up idle auto-runs every tick: for each workspace
// with auto-run enabled, if now (in its timezone) is idle, enqueue up to
// (max_in_flight - active auto-run tasks) runs for the oldest open issues
// flagged auto_run. Never cancels at the window edge (prd D2).
func startAutoRunScheduler(ctx context.Context, h *handler.Handler)
```

- 与 `startRuntimeSweeper` 并列，在 `cmd/server/main.go` 里 `go startAutoRunScheduler(ctx, h)`；独立 ticker，间隔复用 `runtimeSweepInterval`（30s）。
- 每 tick：`h.DB.ListWorkspacesWithAutoRun(ctx)` → 对每个 ws：`h.AutoRunTick(ctx, ws, now)`（实现修正：tick 主体在 handler 的 `AutoRunTick`，注入 `now`）→ `validateAutoRunConfig`（出错返回 error）→ `!IsIdleAt(cfg, now)` 跳过 → `active := CountActiveAutoRunTasks(ws.ID)` → `slots := cfg.MaxInFlight - active`，`<=0` 跳过 → `issues := ListOpenAutoRunIssues(ws.ID)`（无 LIMIT，循环里 `slots <= 0` break）→ 逐个 `h.EnqueueAutoRun(ctx, ws, issue)`；单个 issue 失败只记 error 日志（slog.Error），继续下一个。**workspace 级错误同样只记日志、循环继续**，不影响其他 workspace。
- **入队逻辑放在 handler**：`(*Handler).EnqueueAutoRun(ctx context.Context, ws db.Workspace, issue db.Issue) (db.Task, error)`，与 `CreateIssueRun` 共用 `enqueueIssueRun`（实现修正：抽成的是带 `issueRunParams` 的 `enqueueIssueRun`，非 `createIssueRunTx`；自动路径传 `AdvanceIssue: true`）。**（实现修正，prd D6）自动入队在同一个事务内用 `UpdateIssueStatusIfCurrent`（CAS `open → in_progress`）推进 issue——这是调度器去重（候选查询只看 `status='open'`）；提交成功且确有推进时广播 `ui:issue`（`notifyIssueChanged`），否则桌面会一直显示「待处理」。手动 run 仍走领取时推进（`advanceIssueOnStart`），其 CAS 此时是静默 no-op。

> `EnqueueAutoRun` 不写 HTTP 响应，`resolveAgentForTask` 现有签名带 `http.ResponseWriter`，需要抽出一个不写响应的 `resolveAgentForTaskCtx(ctx, wsID, agentRaw, project) (agent, error)` 供两条路径复用。

## 4. daemon 简报 `internal/daemon/prompt_files.go`

- `briefOptions` 加 `unattended bool`；调用处按 `task.Source == "auto"` 置位（`ClaimedTask` 已带 `Source` 字段，确认 `protocol.ClaimedTask` 有该字段，若无则加）。
- `taskBrief` 对非对话 task：`unattended` 时在 `taskBriefHeader` 之后追加常量 `taskBriefUnattended`（固定文案，含「无人值守」「没有人会回答追问」「按最合理解释继续，不要停下等待」「结论写进最终回复」「不超出 issue 描述范围」）。
- 文案中英文各一？——**仅中文**（与现有简报 `taskBriefHeader` 同语种，核对后保持一致）。

## 5. CLI `cmd/nontica`

- 新文件 `cmd/nontica/issue_update.go`：`nontica issue update <id> [--auto-run|--no-auto-run] [--title T] [--description D]`；至少 3 个 flag 之一必填；只发 PATCH body 中出现的字段。（实现修正：命令实现在现有 `cmd/nontica/issue.go`，未拆新文件）
- `issue list` / `issue show`：输出加 `AUTO` 标记列（`auto_run=true` 时显示）。
- `workspace show <id>`：打印 `auto_run_config`（JSON 缩进）。
- 注册到 `cmd/nontica/issue.go` 的子命令表。

## 6. 桌面端

### 6.1 判定函数 `desktop/src/renderer/src/lib/autoRun.ts`

```ts
export interface BusyWindow { days: number[]; start: string; end: string }
export interface AutoRunConfig { enabled: boolean; timezone: string; max_in_flight: number; busy: BusyWindow[] }
export const DEFAULT_AUTO_RUN_CONFIG: AutoRunConfig
export function isIdleAt(cfg: AutoRunConfig, now: Date): boolean
export function nextBoundary(cfg: AutoRunConfig, now: Date): Date | null  // 下一个闲↔忙切换时刻，用于徽标 tooltip
```

- （实现修正）`isIdleAt` **先解析时区再判 busy**：unloadable 的 zone 直接判忙（fail-closed），即使 `busy = []`——与 Go 版 `IsIdleAt`（先 `LoadLocation` 再看 busy 列表）行为一致，两份判定函数在坏配置上也不分歧。

### 6.2 对话框 `desktop/src/renderer/src/features/autorun/IdleAutoRunDialog.tsx`（实现修正：目录是 features/autorun/，非 features/workspace/）

- `AppDialog` 表单：`enabled`（Switch）、`timezone`（Select，options = `Intl.supportedValuesOf('timeZone')`）、`max_in_flight`（number 1–10）、忙时列表（每行：7 个星期 toggle + `<input type="time">` × 2 + 删除；「添加时段」按钮）。
- 徽标：`useNow(30_000)` hook（`setInterval` 30s，测试里用 vi.useFakeTimers 推进）→ `isIdleAt(formValues, now)` → 「闲时 / 忙时」Badge，tooltip = `nextBoundary`。
- 保存：`client.updateWorkspace(wsId, { auto_run_config: formValues })` → 成功 toast + 关闭；400 显示服务端错误原文。

### 6.3 issue 开关

- `client.ts`：`updateIssue(wsId, id, { auto_run })`；类型 `Issue.auto_run: boolean`、`Workspace.auto_run_config: AutoRunConfig`。
- issue 列表 / 详情：复用现有 `Switch` 组件，`in_progress` 状态也可切换（仅影响后续参与）。

### 6.4 WorkspaceSwitcher 入口

- 下拉每项右侧加「闲时推进设置」按钮（图标按钮），打开 6.2 的对话框；`realtimeStore` 已有的 `upsertWorkspace` 自动消费新字段，无需改动。

## 7. 测试策略

| 层 | 测试 | 要点 |
|---|---|---|
| service | `auto_run_test.go` 表驱动 | AC3 全部用例（含跨午夜、`start==end`、时区换算、`enabled=false`） |
| handler | `workspace_test.go` / `issue_test.go` | AC1 校验 400、AC2 往返、AC4 开关指针语义、AC9 409 |
| scheduler | `cmd/server/auto_run_scheduler_test.go` | AC5–AC7、AC10：用测试库，手动调用 `runAutoRunTick(ctx, h, now)`，`now` 可注入以便不依赖真实时间。（实现修正：tick 测试放 handler 包，见下） |
| daemon | `prompt_files_test.go` | AC8 |
| TS | `lib/autoRun.test.ts`（同 AC3 用例 + 本地时区 ≠ 配置时区）+ 对话框 / 开关交互测试 | AC11 |

> 调度器把 tick 主体抽成 `runAutoRunTick(ctx, h, now time.Time)`，`startAutoRunScheduler` 只是 ticker 包装，便于测试注入时间。

## 8. 兼容与回滚

- 迁移有 down；`auto_run_config` 默认 `{}` = 关闭，老 workspace 升级后行为不变。
- `task.source='auto'` 的历史行：down 前需手动处理（down 迁移里已 `UPDATE … SET source='api'`）。
- CLI / 桌面端旧版本：新字段 `omitempty`/可选，老客户端忽略即可。
- UI 帧字段新增为增量，老客户端忽略。
