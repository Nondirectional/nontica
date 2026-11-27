# 任务可观测性：failure_reason 分级展示、usage 统计、插话 WS 即时唤醒

父任务：`11-27-v15-agent-productivity`（v1.5）· 子任务 C · 优先级 P2

## Goal

三件事：(1) 任务详情页把 `failure_reason` 翻译成用户能行动的分级提示（哪些会自动重试、哪些要改配置）；(2) 成功与失败任务都展示 token 用量；(3) 插话（steer）从 5s 轮询改为 WS 唤醒即时送达，补齐 daemon 侧最后一个未接的唤醒事件。

## Background（HEAD c4c5707）

- **唤醒**：server `SteerTask`（`handler/task.go:347`）已 `NotifyTaskSupplement` → hub 发 `daemon:task_supplement_available`（payload `TaskSupplementAvailablePayload{TaskID}`），但 daemon `readTaskWakeupMessages`（`wakeup.go:284-310`）只处理 `task_available / task_cancelled / heartbeat_ack`；`supplementLoop`（`daemon.go:866-877`）硬编码 `time.NewTicker(5s)`。
- **failure_reason 词表**：daemon `classifyExecuteFailure` 产出 `timeout / provider_network / provider_auth / provider_quota / agent_error`；另有 `runtime_recovery`（daemon 关机）、`runtime_offline`（sweeper）、`cleanup_unconfirmed`（进程组残留）。server 重试白名单（`service/task.go:34-39`）：`runtime_offline / runtime_recovery / timeout / provider_network`——这四个会自动重试（`attempt < max_attempts`），其余不会。
- **usage**：`finishTask` 把 `usageEntries(result.Usage)` 放进 complete / fail 请求；但 `FailTask` SQL（`task.sql:87-96`）不写 `result`，失败任务的 usage 被丢弃。桌面端 `Task.result` 是 `unknown`，只以 JSON 折叠展示。
- 桌面端 `TaskDetail.tsx`：`task.error` 用 `Banner danger`；无 failure_reason 展示；`@non/ui` 提供 `Badge{variant: neutral|accent|success|warning|danger}`、`Banner{tone: info|warning|danger}`。

## Decisions

| # | 决策 | 理由 |
|---|---|---|
| D1 | 唤醒复用 `cancelBroadcaster`（改名 `taskSignal`），新增 `supplementSignal *cancelBroadcaster` 字段，`supplementLoop` 用 `subscribe(taskID)` + ticker 兜底（间隔从 5s 放宽到 `30s`） | 同一套「按 task 订阅、关闭 channel 唤醒、用完重订阅」语义已被 cancel 路径验证；不引入新类型。ticker 保留是为了 WS 断线时仍能收敛。 |
| D2 | `readTaskWakeupMessages` 新增 `case EventTaskSupplementAvailable`：解析 `TaskID`，`supplementSignal.Trigger(taskID)`；payload 缺 task_id → `Broadcast`（与 cancel 同策略） | 与 `task_cancelled` 处理完全对称。 |
| D3 | `FailTask` SQL 加 `result = COALESCE(@result::jsonb, result)`，handler 把 `{usage}` 以 jsonb 传入；`FailTaskInput` 加 `Result []byte` | 失败任务（比如跑了 20 分钟后 429）的 token 已经花了，不展示等于让用户猜。只放 usage，不放 output（失败没有 output）。 |
| D4 | 分级映射放桌面端纯函数 `failure-reason.ts`（可单测），五档：`retrying`（会自动重试且还有 attempt）/ `config`（provider_auth）/ `quota`（provider_quota）/ `infra`（provider_network、timeout、runtime_*、cleanup_unconfirmed）/ `agent`（agent_error、未知） | 词表是 daemon 侧契约，但「怎么解释给人听」是展示层的事；Go 侧不动词表（C4 默认不改重试白名单）。 |
| D5 | `provider_auth` / `provider_quota` 文案明确写「不会自动重试」，并给出行动建议（检查模型凭据 / 等额度恢复后手动重建任务） | 用户 m00115 原始诉求：一眼看出是「等一等」还是「要动手」。 |
| D6 | usage 展示：按 model 一行，列 input / output / cache_read / cache_write，合计一行；数据从 `task.result.usage` 读（complete 与 fail 都有） | 不新建表、不加字段；result JSONB 就是它的家。 |
| D7 | `TaskFailRequest` 的 `usage` 已经在线协议里；只改 SQL + handler。`TaskCancelAckRequest` 不加 usage（取消的用量意义不大，且 handler 没有写 result 的路径） | 控制范围。 |

## Requirements

- R1 daemon：`Daemon` 加 `supplementSignal *cancelBroadcaster`（`New` 初始化）；`supplementLoop(ctx, taskID, session, taskLog)` 改为：`wake, unsub := d.supplementSignal.subscribe(taskID)`，循环 `select { ctx.Done / wake / ticker(30s) }`，每次唤醒 `pollSupplements` 后**重新订阅**（channel 被关闭后不可复用）；`pollSupplements` 不变。
- R2 daemon：`readTaskWakeupMessages` 加 `case protocol.EventTaskSupplementAvailable`，解析 `TaskSupplementAvailablePayload`；`Trigger(taskID)` 或 `Broadcast()`。`cancelBroadcaster` 注释更新为通用「per-task wake signal」。
- R3 daemon 测试：`TestReadTaskWakeupMessagesSupplement`（用 `websocket.NewServer` + `httptest`，或直接构造 conn）——发 supplement 事件后 `subscribe` 的 channel 被关闭；发缺 task_id 的事件 → 全部关闭。`TestSupplementLoopWakesOnSignal`：subscribe 后 Trigger，断言 `ClaimSupplements` 被调用（httptest 计数）且在 100ms 内（而非等 ticker）。
- R4 SQL：`FailTask` 加 `result = COALESCE(NULLIF(@result::jsonb, 'null'::jsonb), result)` 与参数 `@result`；`sqlc generate`；`service.FailTaskInput` 加 `Result []byte`（nil → `[]byte("null")`？——用 pgtype：sqlc 对 jsonb 参数生成 `[]byte`，nil 会被当作 NULL，`COALESCE` 回退到旧值；确认 generated 签名后决定）。
- R5 handler `FailTask`：`req.Usage` 非空时 `Result = marshal(protocol.TaskResult{SessionID, WorkDir, Usage})`；传给 `FailTaskWithRetry`。
- R6 桌面端 `failure-reason.ts`：`export function failureReasonView(task): {tier, label, tone, hint, retryAuto} | null`；输入 `Pick<Task,'status'|'failure_reason'|'attempt'|'max_attempts'>`；单测覆盖五档 + 未知 reason + null。
- R7 桌面端 `usage-summary.ts`：`export function parseUsage(result: unknown): UsageRow[]`（防御性解析 `result.usage[]`，非数字跳过）；`TaskDetail` 新增 MetaRow「用量」渲染表格（有 usage 才显示）。
- R8 `TaskDetail`：在 Banner 下方、`<dl>` 之前渲染 `FailureReasonBanner`（tier → Banner tone：retrying=info、config/quota=warning、infra=info、agent=danger；文案含「不会自动重试」或「第 N 次重试中」）。
- R9 README：`:234` 已知限制删「插话靠 5s 轮询…」；架构段「任务不下推」那条列出的三个事件后补一句「supplement 唤醒接入后插话延迟 <1s，30s ticker 兜底」。
- R10 spec：`quality-guidelines.md` §Cancellation semantics 附近补 §Supplement delivery；`database-guidelines.md` 补「FailTask 写 result（仅 usage）」。

## Acceptance Criteria

- [x] AC1 单测：`TestReadTaskWakeupMessagesSupplement` 通过；`TestSupplementLoopWakesOnSignal` 在 100ms 内观察到 claim。
- [x] AC2 端到端：真 server + daemon + 假 pi（RPC，支持 steer 写回 stdout），运行中任务 `POST /api/tasks/{id}/steer` → 假 pi 在 **1s 内** 收到 `steer` 命令（日志时间戳差）。
- [x] AC3 失败任务 usage 落库：daemon 报 fail 且 `usage=[{model:"m",input:10,output:2}]` → `GET /api/tasks/{id}` 的 `result.usage[0].input == 10`；不带 usage 的 fail → `result` 保持 null（不写 `{}`）。
- [x] AC4 桌面端：`failure-reason.test.ts` 覆盖 `provider_auth → {tier:'config', retryAuto:false, 文案含「不会自动重试」}`、`provider_network attempt 1/3 → tier 'retrying'`、`provider_network attempt 3/3 → tier 'infra'`、`agent_error → danger`、null → null；`usage-summary.test.ts` 覆盖正常 / 缺字段 / 非数字。
- [x] AC5 `TaskDetail.test.tsx` 新增：failed+provider_auth 任务渲染「不会自动重试」文案；completed+usage 渲染 model 名与 input 数。
- [x] AC6 README / spec 更新；`grep -n '5s 轮询' README.md` 无结果。
- [x] AC7 门禁：go build/vet/test -race、golangci-lint 0、`sqlc generate` 后 generated diff 只含 FailTask、desktop tsc + vitest。

## Out of Scope

- 重试白名单调整（C4）：`provider_quota` 是否退避后重试留后续。
- 失败任务 output 落库。
- usage 跨任务汇总 / 成本估算（需要模型价目表）。
- 桌面端 usage 历史图表。
