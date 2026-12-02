# 闲时自动推进 issue（auto-run）

## Goal

无人值守时让系统自动「替人按运行键」：在用户 configured 的闲时时段内，server 按空闲槽位为标记了 `auto_run` 的 `open` issue 自动入队 run，把待办队列往前推；用户回来时看到的是一批 `in_review` 的 issue 而不是一堆没动过的 `open`。配置在 workspace 级，桌面端提供可视化的配置界面。

## Background（已确认的事实）

- 现有唯一「入队一次执行」路径是 `POST /api/workspaces/{wid}/issues/{id}/runs`（`internal/handler/issue.go:415` `CreateIssueRun`）：继承 issue 的 `default_agent_id` / `context_files`，`cwd` / `project_id` / `workspace_id` 来自 issue，`notifyTaskQueued` 唤醒 daemon，`notifyTaskUpserted` 推 UI。它就是自动推进要复用的落点。
- issue 状态机（`internal/service/issue.go:1-17`）：`open →(run 被领取)→ in_progress →(最后一个 run 成功)→ in_review →(人工)→ done | open`；失败的 run 让 issue **停在 `in_progress`** 等人决定。`issue.status` 没有记录「上次为什么停」的字段。
- 并发上限已存在于 agent（`max_concurrent_tasks`，默认 1，`internal/handler/agent.go:69`）与 runtime（默认 4）两层，`ClaimNextTask`（`pkg/db/queries/task.sql`）只领取容量未满的任务，按 `priority DESC, created_at ASC`。
- `task.source` CHECK 仅允许 `api` / `cli`（`pkg/db/migrations/001_init.up.sql:40`）；`task.priority INT NOT NULL DEFAULT 0`；`issue` 表无 `priority`、无 `auto_run`（`pkg/db/migrations/004_issue.up.sql`）。
- server 已有后台 tick 骨架 `cmd/server/runtime_sweeper.go`（30s ticker，`startRuntimeSweeper(ctx, h, cfg)` 在 `cmd/server/main.go:74` 启动），sweeper 在 HTTP 请求外入队重试时用 `h.NotifyRetryQueued`（`internal/handler/notifier.go:90`）唤醒 runtime。
- `workspace` 表目前只有 `id / name / created_at / updated_at`（`pkg/db/migrations/008_workspace_project.up.sql`），`PATCH /api/workspaces/{id}` 只接 `name`。
- `issue` 的 CLI 没有子命令（`cmd/nontica/issue.go` 只有 create / list / show / run / close / reopen）；`issueResponse` 见 `internal/handler/issue.go:15`。
- 桌面端：workspace 切换器 `desktop/src/renderer/src/components/shell/WorkspaceSwitcher.tsx`（下拉列表 + 删除项）；设置类对话框范式 `desktop/src/renderer/src/features/connection/ConnectionSettings.tsx`（`AppDialog` + `FormField` / `Input` / `Select`）；API 客户端 `desktop/src/renderer/src/api/client.ts` 经 `wsPath()` 走 workspace 作用域路径；`realtimeStore.upsertWorkspace` 消费 `ui:workspace` 帧。
- server 时区不可靠（Docker 里通常为 UTC）：代码库中没有任何 `time.LoadLocation` / `TZ` 处理。

## Decisions（已与用户确认）

- **D1 选取范围 = issue 显式 opt-in**：issue 新增 `auto_run BOOLEAN NOT NULL DEFAULT false`；只有 `auto_run = true AND status = 'open'` 的 issue 会被自动执行。手写 issue 默认不会被半夜跑掉；`in_progress`（上次失败 / 等人决定）与 `in_review`（等人验收）**永不**自动重跑。
- **D2 入队节奏 = 按空闲槽位节流补充**：调度器每个 tick 统计本 workspace 自动 run 的 queued+dispatched+running 数量，低于 `max_in_flight` 就补一个；队列里永远只有少量自动 run，不会溢出到工作时间。窗口结束时停止补充，在跑 / 已排队的自然结束（不在窗口边界取消）。
- **D3 配置位置 = workspace 级 JSONB**，存「忙时」区间列表 + 时区（忙时列表为空 = 全天闲时）。通过 API 可改，server 广播 `ui:workspace`，无需重启。
- **D4 UI**：入口在 workspace 切换器下拉（每个 workspace 一个「闲时推进设置」项），`AppDialog` 表单：`enabled` 开关、`timezone` 下拉（`Intl.supportedValuesOf('timeZone')`，默认 `Asia/Shanghai`）、`max_in_flight`（1–10，默认 2）、忙时区间列表（星期多选 + 起/止时间，可增删行）、用同一份判定函数回显「现在是闲时 / 忙时」徽标。issue 侧：issue 列表 / 详情加「自动推进」开关；CLI 新增 `issue update <id> --auto-run | --no-auto-run`。不做周历网格。- **D5 「现在」徽标 = 客户端时间，每 30s 刷新**：浏览器 `new Date()` 按配置的 `timezone` 过同一份判定函数；与调度器 tick（30s）对齐，边界处最多晚一个 tick。
- **D6 入队即推进（实现修正）**：自动 run 入队事务内用 `UpdateIssueStatusIfCurrent`（CAS `open → in_progress`）直接推进 issue，而不是等 daemon 领取时由 `advanceIssueOnStart` 推进。理由：把「已入队」状态立刻从候选池摘除是调度器去重——候选查询 `ListOpenAutoRunIssues` 只看 `status='open'`，若等领取才推进，两个 tick 之间可能重复入队；领取时的 CAS 因此退化为静默 no-op。入队提交后广播 `ui:issue`，桌面端不会一直显示「待处理」。已排队（未被领取）的自动 run 被取消后，issue 停留 `in_progress`（终态推导规则），由人工 `in_progress → open`（还回队列，要求无活跃 run，否则 409）送回候选池。

## Requirements

- **R1 schema**：迁移 `014_idle_auto_run`——`issue.auto_run BOOLEAN NOT NULL DEFAULT false`；`workspace.auto_run_config JSONB NOT NULL DEFAULT '{}'`；`task.source` CHECK 增加 `'auto'`（含 down 迁移）。
- **R2 配置模型**：`auto_run_config` 形状 `{enabled: bool, timezone: string, max_in_flight: int, busy: [{days: [1..7], start: "HH:MM", end: "HH:MM"}]}`；`days` 用 ISO（1=周一 … 7=周日）；`end <= start` 视为跨午夜（到次日）；server 端校验（时区可加载、`max_in_flight` 1–10、时间格式、days 范围），非法 → 400 原文说明。空对象 `{}` = 关闭。
- **R3 API**：
  - `PATCH /api/workspaces/{id}` 接受可选 `auto_run_config`（出现即整体替换），成功广播 `ui:workspace`；`GET /api/workspaces` / `GET /api/workspaces/{id}` 与 `ui:workspace` 帧均带 `auto_run_config`。
  - `POST /api/workspaces/{wid}/issues` 接受 `auto_run?: bool`；`PATCH /api/workspaces/{wid}/issues/{id}` 接受 `auto_run?: bool`（指针语义，不出现 = 不改）；issue 响应带 `auto_run`。
- **R4 调度器**：`cmd/server` 新增 `startAutoRunScheduler(ctx, h)`，与 sweeper 同 tick（30s）或独立 ticker；每个 enabled 的 workspace：判定当前是否闲时（`now` 按配置时区）→ 统计 `source='auto'` 且 status in (queued, dispatched, running) 的本 workspace task 数 → 若 `< max_in_flight`，按 `created_at ASC` 取一个 `auto_run = true AND status = 'open'` 的 issue，以与 `CreateIssueRun` 相同的规则入队一个 `source='auto'` 的 run（继承 issue agent / context files；prompt 见 R5），`notifyTaskQueued` + `notifyTaskUpserted`。入队在同一个事务内把 issue 从 `open` 推进到 `in_progress`（调度器的去重：下个 tick 的候选查询只看 `status='open'`），提交后广播 `ui:issue`。一次 tick 最多补到 `max_in_flight`。
- **R5 自动 run 的 prompt 与简报**：`task.prompt` = issue 标题 + 描述（与 `run_issue` 对话工具的默认 prompt 一致，UI 上与手动 run 无异）；「无人值守」语义**不**放进 prompt，而是 daemon 在任务简报（`internal/daemon/prompt_files.go` 的 `briefOptions`，按 `task.source == 'auto'`）追加一段固定文案：没有人会回答追问，遇歧义按最合理解释继续、不要停下等待；完成后把结论写进最终回复；不超出 issue 描述范围。
- **R6 失败与重试**：不做自动重试（没有 `max_auto_attempts` 之类的计数器）。自动 run 失败 → issue 停在 `in_progress`，等人处理；偶发故障由已有的 runtime 层重试（`FailTaskWithRetry` / `RetryFailedTask`，`max_attempts = 2`）兜底，与自动推进解耦。补一个状态机缺口：`humanIssueTransitions` 加 `in_progress → open`（要求该 issue 当前没有活跃 run），让用户能把失败 issue「还回队列」，下个闲时窗口自动重试。
- **R7 CLI**：`nontica issue update <id> [--auto-run|--no-auto-run] [--title ...] [--description ...]`（至少支持 `auto_run`）；`issue list` / `issue show` 显示自动推进标记；`workspace show <id>` 输出 `auto_run_config`。
- **R8 桌面端**：D4 的对话框 + issue 开关 + client.ts 方法 + realtime 类型；测试覆盖判定函数、表单提交体、开关 PATCH。

## Acceptance Criteria

- **AC1 配置校验**：`PATCH /api/workspaces/{id}` 带 `auto_run_config`，对以下每一项服务端都返回 400 且错误原文可读：`timezone` 不是 IANA 名称（如 `Mars/Olympus`）；`max_in_flight` 为 0 / 11 / 非整数；`busy[].start` 形如 `25:00` / `9:00`（非 `HH:MM` 24h）；`days` 含 0 或 8；JSON 中出现未知顶层键。
- **AC2 配置读写与广播**：配置保存后 `GET /api/workspaces/{id}` 返回同一份 `auto_run_config`；所有已连接客户端收到 `ui:workspace` 叧且 `auto_run_config` 与保存值一致；`auto_run_config` 缺省 / 为 `{}` 时等价于 `enabled = false`。
- **AC3 判定函数**（Go 与 TS 各一份，行为一致）：
  - `busy = []` → 任意时刻为闲时；`enabled = false` → 任意时刻为忙时。
  - 配置「周一至周五 09:00–12:00、14:00–18:00」时：周一 08:59:59 闲时，09:00:00 忙时，11:59:59 忙时，12:00:00 闲时，13:59:59 闲时，14:00:00 忙时，17:59:59 忙时，18:00:00 闲时；周六 10:00 闲时。
  - 襄午夜：`days=[6], start=23:00, end=02:00` → 周六 23:30 与**周日** 01:00 均为忙时（跨到 `days+1`），周日 02:00:00 起闲时；`start == end` 视为不覆盖任何时间（不视为襄午夜全天）。
  - 全部判定按配置的 `timezone` 取星期与时刻，不受 server / 安户端本地时区影响（如 `Asia/Shanghai` 下 UTC 时间 `2026-12-01T22:30Z` = 周二 06:30）。
  - Go 判定函数的表驱动测试覆盖上述每一行；TS 判定函数（`isIdleAt(config, date)` 与 `nextBoundary(config, date)`）表驱动测试覆盖同一组用例，并包含「客户端本地时区 ≠ 配置时区」的用例（如本地 `America/New_York`，配置 `Asia/Shanghai`）。
- **AC4 issue 开关**：`POST .../issues` 带 `auto_run: true` 创建后 `issue show` / GET 返回 `auto_run = true`；不带时为 `false`；`PATCH .../issues/{id}` 带 `auto_run: false` 后返回 `false`；不带 `auto_run`的 PATCH（如只改 title）不改变 `auto_run`；`issue list` 输出里有可见的自动推进标记。
- **AC5 调度器入队**：workspace 配置 `enabled` 且当前为闲时，存在 `auto_run = true AND status = 'open'` 的 issue 且自动 run 在途数为 0 → 下一个 tick 内入队一个 `source = 'auto'` 的 task，该 task 的 `workspace_id / project_id / cwd / agent_id / context_files` 继承 issue，prompt = 标题 + 描述；入队事务内 issue 即变为 `in_progress` 并广播 `ui:issue`（不是等 run 被领取）；daemon 领取时 wake-up 帧包含该 task。
- **AC6 调度器节流**：在途自动 run 数 = `max_in_flight` 时不入队；在途 1 且 `max_in_flight = 2` 时只补 1 个；在途 0 且 `max_in_flight = 3`、有 5 个候选 issue 时一个 tick 内入队 3 个，按 issue `created_at ASC`；忙时 / `enabled = false` / 候选为空时不入队。
- **AC7 调度器作用域**：自动 run 的 `task.workspace_id` 等于配置所在的 workspace；workspace B 的在途数不影响 workspace A 的入队判定；workspace B 的 issue 不会被 A 入队；workspace 关闭 `enabled` 后不再补新 run，已排队的照常被 daemon 领取执行。
- **AC8 无人值守简报**：`source = 'auto'` 的 task，daemon 生成的任务简报包含「无人值守」段落（含「没有人会回答追问」「不要停下等待」语义的关键词）；`source = 'api'` / `'cli'` 的 task 简报不含该段。
- **AC9 状态机 `in_progress → open`**：issue 当前有活跃 run 时 PATCH 为 `open` 返回 409；无活跃 run（最后一个 run 终态为 failed / cancelled）时 PATCH 为 `open` 成功；成功后若 `auto_run = true` 则下个闲时窗口会被调度器再次入队（即 AC5 路径）。已排队的自动 run 被取消后 issue 停留 `in_progress`，由人工「还回队列」（`in_progress → open`）处理。
- **AC10 调度器健壮性**：调度器入队失败（如 issue 默认 agent 不存在）不 panic、记 error 日志、下一 tick 重试同一 issue；同 tick 内多个 workspace 槽位计算互不影响；调度器循环对单个 workspace 的错误不终止其他 workspace 的处理。
- **AC11 桌面端配置界面**：
  - WorkspaceSwitcher 下拉中每个 workspace 有「闲时推进设置」项，点开为 `AppDialog`，字段与 D4 一致（`enabled` 开关、`timezone` 下拉、`max_in_flight` 1–10、忙时区间增删行）；默认值：`Asia/Shanghai` / 2 / 空列表。
  - 「现在是闲时 / 忙时」徽标用客户端时间 + 同一份判定函数，每 30s 刷新；保存成功后徽标与表单值一致。
  - 徽标反映的是**表单当前值**（不是已保存的配置），跨过窗口边界（模拟 30s 定时器）时徽标更新。
  - 保存 → `PATCH /api/workspaces/{id}` body 为 `{ auto_run_config: {...} }`，`name` 不出现在 body 中；收到 `ui:workspace` 帧后 store 中的 `auto_run_config` 更新。
  - issue 列表 / 详情中的「自动推进」开关 → `PATCH /api/workspaces/{wid}/issues/{id}` body 为 `{ auto_run: true|false }`；`in_progress` 状态的 issue 开关可正常切换（仅影响是否参与后续自动推进）。

## Out of Scope

- 不在窗口边界取消已排队的自动 run（D2）。
- 不做 webhook / 事件触发、链式流水线、agent 自主决定。
- 不做 project 级或 server env 级的闲时配置。
- 不改 daemon / 协议的**语义**：自动 run 是普通 task；协议仅增量加 `ClaimedTask.source` 字段（老 daemon 忽略），daemon 侧只是简报多一段。
- 不做 168 格周历。

## Open Questions

（无——R5 / R6 / Q3 均已定稿。）
