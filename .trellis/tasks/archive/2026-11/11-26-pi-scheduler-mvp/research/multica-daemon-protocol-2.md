## 5. server 侧任务终态：`StartTask` / `CompleteTask` / `FailTask` / `ReportTaskMessages`

**结论**
- **状态机**：`queued → dispatched（claim）→ running（start）→ completed | failed`，另有 `waiting_local_directory`。
- `CompleteTask` 的 CAS 是 **`WHERE id=$1 AND status='running'`**（`pkg/db/queries/agent.sql:1096-1118`）；命中 0 行视为**已终态 = 幂等成功**（`transitioned=false`，返回当前行、不重发副作用）。
- `FailTask` 的 CAS 是 **`status IN ('dispatched','running','waiting_local_directory')`**（`agent.sql:1256-1280`），因此 dispatched 未 start 也能 fail。
- `StartTask` 不做 DB CAS 字段判断，而是用 **claim generation（runtime_id + dispatched_at）** 做前置校验：客户端必须回传 claim 响应里给的 `runtime_id`/`dispatched_at`，且 `dispatched_at` 的**纳秒必须能被 1000 整除**（Postgres 时间戳精度指纹），否则 400/409；再由 `StartTaskForClaim` 用同一组参数做真正的 CAS。
- `ReportTaskMessages` **没有 seq 单调校验**：seq 由 daemon 侧 `atomic.Int32` 单调分配；服务端只用 `idempotency_key → uuid.NewSHA1(taskID, key)` + `ON CONFLICT (id) DO NOTHING` 去重，返回时 `ORDER BY seq` 恢复顺序。截断发生在 **daemon 侧**（工具输出预览 8192 字节，三态 `output_truncated`），服务端只做 NUL 清洗与时间戳一致性处理。

**证据**

落库 SQL（`pkg/db/queries/agent.sql:1096-1118`，仅主干）：
```sql
UPDATE agent_task_queue
SET status = 'completed', completed_at = now(), result = $2,
    session_id = CASE WHEN sqlc.arg('session_rollout_missing') THEN NULL ELSE $3 END,
    work_dir = $4,
    durable_work_dir   = COALESCE(sqlc.narg('durable_work_dir'), durable_work_dir),
    branch_name        = COALESCE(sqlc.narg('branch_name'), branch_name),
    session_rollout_missing = sqlc.arg('session_rollout_missing'),
    retired_session_id = COALESCE(sqlc.narg('retired_session_id'), retired_session_id),
    prepare_lease_expires_at = NULL
WHERE id = $1 AND status = 'running'
RETURNING *;
```
```sql
UPDATE agent_task_queue
SET status = 'failed', completed_at = now(), error = $2,
    failure_reason = COALESCE(sqlc.narg('failure_reason'), 'agent_error'),
    session_id = CASE WHEN sqlc.arg('session_rollout_missing') THEN NULL ELSE COALESCE(sqlc.narg('session_id'), session_id) END,
    work_dir = COALESCE(sqlc.narg('work_dir'), work_dir),
    branch_name = COALESCE(sqlc.narg('branch_name'), branch_name),
    prepare_lease_expires_at = NULL
WHERE id = $1 AND status IN ('dispatched', 'running', 'waiting_local_directory')
RETURNING *;
```

`CompleteTask` handler（`internal/handler/daemon.go:5080-5186`）：
```go
_, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, taskID)
sanitizeTaskCompleteRequest(&req)                       // 去 NUL，防 JSONB 22P05
if taskfailure.ContextExhaustedCompletion(req.Output) { // 旧 daemon 的“上下文耗尽”改走 fail
	h.failTask(w, r, taskID, workspaceID, protocol.TaskFailRequest{...}); return
}
result, _ := json.Marshal(req)
task, transitioned, err := h.TaskService.CompleteTaskWithTransition(ctx, parseUUID(taskID), result,
	req.SessionID, req.WorkDir, req.BranchName, req.SessionRolloutMissing, req.RetiredSessionID, req.DurableWorkDir)
if err != nil { writeError(w, 500, "failed to complete task"); return }  // 5xx 让 daemon 重试
if !transitioned { writeJSON(w, 200, taskToResponse(*task, workspaceID)); return }
h.emitIssueExecutedOnFirstCompletion(r, task)
h.reconcileCommentsOnCompletion(r.Context(), task)
h.TaskService.NotifyTaskFinished(*task)                  // 唤醒运行时（终态也能解锁排队工作）
h.Queries.DeleteTaskTokensByTask(r.Context(), task.ID)   // 尽力回收 mat_ token
```
`CompleteTaskWithTransition`（`service/task.go:4914-5000`）：`runInTx` → `lockChatSessionForTaskWrite` → `CompleteAgentTask` → `syncQoderIssue` → `settleTerminalTaskState` →（chat 任务）`UpdateChatSessionSession`/`ClearChatSessionSessionIfMatches`/`writeChatCompletionOutcome`；`pgx.ErrNoRows` → 回读 `GetAgentTask` 判“已终态”作幂等成功。

`FailTask`（`handler/daemon.go:5845-5905`）：解码 `protocol.TaskFailRequest`（字段见 `pkg/protocol/messages.go:241-255`：`error/session_id/work_dir/durable_work_dir/failure_reason/branch_name/session_rollout_missing/retired_session_id/no_tool_calls_started`）→ `sanitizeTaskFailRequest` → `FailTaskWithTransition`；错误一律 5xx（让 daemon 重试），成功后同样 `NotifyTaskFinished` + 删 token。

`StartTask`（`handler/daemon.go:4838-4968`，claim generation 校验节选）：
```go
var req struct{ Capabilities []string `json:"capabilities"`; RuntimeID string `json:"runtime_id"`; DispatchedAt string `json:"dispatched_at"` }
legacy := req.RuntimeID == "" && req.DispatchedAt == ""
if !legacy {
	runtimeID, ok := parseUUIDOrBadRequest(w, req.RuntimeID, "runtime_id")
	generation, parseErr := time.Parse(time.RFC3339Nano, req.DispatchedAt)
	if parseErr != nil || generation.Nanosecond()%1000 != 0 {
		writeError(w, 400, "dispatched_at must be a PostgreSQL claim timestamp"); return
	}
	if startTask.RuntimeID != runtimeID || !startTask.DispatchedAt.Valid || !startTask.DispatchedAt.Time.Equal(generation) {
		writeError(w, 409, "task claim is stale"); return
	}
	claim = db.LockAgentTaskStartClaimParams{ID: startTask.ID, RuntimeID: runtimeID, DispatchedAt: pgtype.Timestamptz{Time: generation, Valid: true}}
}
// 进程清理门：TaskWaitingForProcessCleanup → RequeueTaskAfterClaimFailure + 409；TaskBlockedByProcessCleanup → FailTask + 409
offered := service.TaskStartCapabilities{Supplement: ..., ProcessCleanup: ...}
if legacy { task, err = h.TaskService.StartTask(ctx, startTask.ID, offered) } else { task, err = h.TaskService.StartTaskForClaim(ctx, claim, offered) }
// 响应回显服务端实际提交的 process_cleanup_capability / supplement_capability（旧服务端缺字段 → 新 daemon fail closed）
```

`ReportTaskMessages`（`handler/daemon.go:5936-6099`）+ SQL（`pkg/db/queries/task_message.sql:6-90`）：
```go
n := len(req.Messages)                     // 空数组直接 200
params := db.CreateTaskMessagesParams{ /* 列式数组：Ids/Seqs/Types/... */ }
createdAts := taskMessageCreatedAts(req.Messages, time.Now().UTC())  // 任一条时间不可信 → 整批用 DB 时间
for i, msg := range req.Messages {
	if len(msg.IdempotencyKey) > 512 { 400 }
	if msg.IdempotencyKey != "" { id = uuid.NewSHA1(uuid.UUID(task.ID.Bytes), []byte(msg.IdempotencyKey)) } else { id, _ = uuid.NewV7() }
	msg.Content = redact.Text(msg.Content); msg.Output = redact.Text(msg.Output); msg.Input = redact.InputMap(msg.Input)
	msg.Type = util.SanitizeTextForPostgres(msg.Type) // ... NUL 清洗（GH #7098）
}
created, err := h.Queries.CreateTaskMessages(r.Context(), params)   // 单语句原子批量
```
```sql
INSERT INTO task_message (id, task_id, seq, type, tool, content, input, output, created_at, output_truncated, call_id)
SELECT m.id, sqlc.arg('task_id')::uuid, m.seq, m.type, NULLIF(m.tool,''), NULLIF(m.content,''),
       NULLIF(m.input,'')::jsonb, NULLIF(m.output,''), COALESCE(NULLIF(m.created_at,'')::timestamptz, now()),
       NULLIF(m.output_truncated,'')::bool, NULLIF(m.call_id,'')
FROM incoming AS m
ON CONFLICT (id) DO NOTHING
RETURNING *
```
截断在 daemon 侧（`internal/daemon/tool_output_preview.go:11-35`，预算 8192 字节、按 rune 边界切）：
```go
const toolOutputPreviewBudget = 8192
func toolOutputPreview(raw string) (preview string, truncated bool) {
	output := util.SanitizeTextForPostgres(raw)
	if len(output) <= toolOutputPreviewBudget { return output, false }
	end := toolOutputPreviewBudget
	for !utf8.RuneStart(output[end]) { end-- }
	return output[:end], true
}
```
seq 分配（`internal/daemon/daemon.go:10554` 等）：`s := msgSeq.Add(1)`，`msgSeq` 是每次 run 的 `atomic.Int32`（`daemon.go:9611`），flush 间隔 `taskMessageFlushInterval = 150ms`（`daemon.go:184`），单次上报超时 5s 且**不重试**（`client.ReportTaskMessages` 用 `postJSON` 而非 `postJSONWithRetry`）。

---

## 6. daemon 终态上报的持久化队列

**结论**
- 结构：**每个 taskID 一个文件**的 outbox（不是单一大文件）。文件名 `sha256(taskID)+".json"`，避免 taskID 变成路径穿越原语；目录 `"<WorkspacesRoot>/.pending-terminal-reports/v1/<namespace>/"`，`namespace = sha256(serverBaseURL \0 profile \0 daemonID)[:16]`，隔离不同 daemon 身份；失败隔离目录 `failed/`。
- 写入：`CreateTemp` + `Chmod(0o600)` + `Write` + `Sync` + `Close` + `Rename` + `fsync(dir)`（原子发布）；同名文件已存在且 payload 不同 → 报冲突（绝不覆盖）；记录**不含任何 auth token**，重放用当前凭证。
- 重放：`terminal_report_replay_loop` 首次 0 延迟（启动即重放，`wakeup` 信号也会把 backoff 重置为 5s），退避 5s ×2 → 上限 5min；每次 `replayPendingTerminalReports` 用 **4 个 worker**，每条只尝试一次 HTTP（外层 backoff 拥有节奏）；成功后删除文件并 fsync。
- quarantine：只有**明确的永久拒绝**才计数 —— 400 / 403 恒永久，404 仅当 body 表明 "task not found"（401/408/409/429/generic-404 一律视作暂时）。同一份未变 payload 需累计 **≥3 次**永久拒绝且**首次拒绝距今 ≥10 分钟**才移入 `failed/`；移入后若原报告是 `complete`，额外发一次 `fail` 补偿（把服务端 running 行收敛），原成功结果仍保留在 `failed/` 里不删。

**证据**

常量与磁盘结构（`internal/daemon/terminal_report_queue.go:20-33, 89-118`）：
```go
const (
	terminalReportRecordVersion = 1
	terminalReportReplayWorkers = 4
	terminalReportReplayInitialBackoff = 5 * time.Second
	terminalReportReplayMaxBackoff     = 5 * time.Minute
	terminalReportPermanentRejectionLimit = 3
	terminalReportPermanentRejectionAge   = 10 * time.Minute
)
func newTerminalReportStore(cfg Config) *terminalReportStore {
	identity := strings.TrimRight(cfg.ServerBaseURL, "/") + "\x00" + cfg.Profile + "\x00" + cfg.DaemonID
	sum := sha256.Sum256([]byte(identity)); namespace := hex.EncodeToString(sum[:16])
	root := filepath.Join(cfg.WorkspacesRoot, ".pending-terminal-reports", "v1")
	return &terminalReportStore{root: root, namespace: namespace, dir: filepath.Join(root, namespace)}
}
func (s *terminalReportStore) failedDir() string { return filepath.Join(s.dir, "failed") }
func terminalReportFileName(taskID string) string { sum := sha256.Sum256([]byte(taskID)); return hex.EncodeToString(sum[:]) + ".json" }
```

原子写（`:249-289`）：
```go
tmp, _ := os.CreateTemp(dir, "."+strings.TrimSuffix(name, ".json")+"-*.tmp")
tmp.Chmod(0o600); tmp.Write(body); tmp.Sync(); tmp.Close()
os.Rename(tmpPath, filepath.Join(dir, name))
syncTerminalReportDir(dir)     // 平台相关 fsync(dir)
```

永久拒绝判定（`:442-459`）：
```go
func terminalReportPermanentRejection(err error) (int, bool) {
	var reqErr *requestError
	if !errors.As(err, &reqErr) { return 0, false }
	switch reqErr.StatusCode {
	case http.StatusBadRequest, http.StatusForbidden: return reqErr.StatusCode, true
	case http.StatusNotFound: return reqErr.StatusCode, isTaskNotFoundError(err)
	default: return 0, false
	}
}
```

quarantine 门槛 + 移动（`:495-530`）：
```go
record.PermanentRejectionCount++
age := now.Sub(*record.FirstPermanentRejectionAt)
quarantine := record.PermanentRejectionCount >= terminalReportPermanentRejectionLimit && age >= terminalReportPermanentRejectionAge
if quarantine { record.QuarantinedAt = &now }
writeTerminalReportRecord(s.dir, item.fileName, record)
if quarantine { os.Rename(path, filepath.Join(s.failedDir(), item.fileName)) /* + fsync 两个目录 */ }
```

发送路径（`daemon.go:6829-6875`）：先校验 + 落盘（磁盘失败仅告警，继续直接投递），再 `sendTerminalTaskReport`（bounded retry schedule）；失败时若已落盘 → `handleTerminalReportDeliveryError`（可能 quarantine），否则 `signalTerminalReportReplay`。

---

## 7. daemon 取消：`watchTaskCancellation`

**结论**
- `daemon.go:6028`：按 `d.cancelPollInterval`（默认 **5s**）轮询 `GET /api/daemon/tasks/{id}/status`；另外订阅 **WS 重连广播**（`reconcile.notify()`）做“立即补查”，避免等一个 tick。
- 触发条件（`shouldInterruptAgent`，`daemon.go:6017-6022`）：状态是 `completed|failed|cancelled`（任何终态），或 404 且错误文本是 "task not found"。**其它错误（网络/5xx）不中断**。
- 中断链路：`close(cancelled)` → 上层 goroutine `runCancel()`（`daemon.go:6190-6197`）→ agent 的 exec 因 ctx cancel 走到进程组终止：`processtree.run` 在 `<-ctx.Done()` 时先给 **`-pgid` 发 SIGTERM**，等 `gracefulStopTimeout = 1s`，未退出再 **`-pgid` SIGKILL**，最后 `finish()` 再补一次 SIGKILL 并等 5s 确认组消失。进程组由 `Setpgid = true` 建立。
- runner 返回后，daemon 会再查一次是否被 poll 取消，走 `AckTaskCancelled`（`/cancel-ack`）并把 `branch/durable_work_dir/error` 带回。

**证据**

轮询体（`internal/daemon/daemon.go:6028-6080`）：
```go
func (d *Daemon) watchTaskCancellation(ctx context.Context, taskID string, pollInterval time.Duration, taskLog *slog.Logger) <-chan struct{} {
	cancelled := make(chan struct{})
	var reconcileCh <-chan struct{}
	if d.reconcile != nil { reconcileCh = d.reconcile.notify() }
	go func() {
		ticker := time.NewTicker(pollInterval); defer ticker.Stop()
		check := func() bool {
			status, err := d.client.GetTaskStatus(ctx, taskID)
			if !shouldInterruptAgent(status, err) { return false }
			close(cancelled); return true
		}
		for {
			select {
			case <-ctx.Done(): return
			case <-reconcileCh:                       // WS 重连 → 立即补查
				if d.reconcile != nil { reconcileCh = d.reconcile.notify() }
				if check() { return }
			case <-ticker.C:
				if check() { return }
			}
		}
	}()
	return cancelled
}
```

绑定到 run ctx（`daemon.go:6182-6198`）：
```go
pollInterval := d.cancelPollInterval
if pollInterval == 0 { pollInterval = 5 * time.Second }
cancelledByPoll := d.watchTaskCancellation(runCtx, task.ID, pollInterval, taskLog)
go func() {
	select {
	case <-cancelledByPoll: runCancel()
	case <-runCtx.Done():
	}
}()
result, err := d.runner.run(runCtx, task, provider, slot.index, taskLog)
```

杀进程组（`internal/daemon/processtree/run.go:60-90`，`controller_unix.go:20-55`）：
```go
select {
case err = <-waitDone:
case <-ctx.Done():
	cancelled = true
	stopErr = controller.interrupt(cmd)      // syscall.Kill(-pid, SIGTERM)
	timer := time.NewTimer(gracefulStopTimeout) // 1s
	select {
	case err = <-waitDone: timer.Stop()
	case <-timer.C: stopErr = errors.Join(stopErr, controller.stop(cmd)) // Kill(-pid, SIGKILL)
	}
}
finishErr := controller.finish(cmd)   // 再补 SIGKILL(-pgid) 并轮询 5s 确认消失
if cancelled { return context.Cause(ctx) }
```
```go
func newController(cmd *exec.Cmd) (*controller, error) {
	cmd.SysProcAttr.Setpgid = true      // 独立进程组 = 可整组 kill
}
func (*controller) interrupt(cmd *exec.Cmd) error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
func (*controller) stop(cmd *exec.Cmd) error      { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
```

---

## 8. runtime 心跳 / 离线判定

**结论**
- 服务端“多久没心跳算 offline”只有一个常量：`service.RuntimeClaimFreshnessSeconds = 150.0`（秒），被 sweeper 以 `staleThresholdSeconds` 别名复用（`internal/service/task.go:193`、`cmd/server/runtime_sweeper.go:37`）。Redis liveness TTL 更短：90s（`handler/daemon.go:1510`）。
- 任务终止阈值与 offline 阈值**分离**：`FailTasksForOfflineRuntimes` 用的是 `reconnect_grace_secs`，默认 **3 小时**（`defaultRuntimeReconnectGrace`，下限被 clamp 到 ≥150s），条件：任务处于 `dispatched|running|waiting_local_directory` **且** runtime `status='offline'` **且** `COALESCE(last_seen_at, updated_at) < now() - reconnect_grace`，每 tick 最多 500 条，`FOR UPDATE OF task SKIP LOCKED`。
- sweeper 每 **30s** 跑一次（`sweepInterval`）。
- daemon 侧：HTTP 心跳 `HeartbeatInterval` 默认 **15s**（`MULTICA_DAEMON_HEARTBEAT_INTERVAL` 可覆盖），每 runtime 一个独立 goroutine + 首跳随机抖动（≤1 interval）；WS 心跳同样 15s 一批（每个 runtime 一帧）；WS ack 新鲜度窗口 = `2 × HeartbeatInterval`（30s），窗口内抑制该 runtime 的 HTTP 心跳。

**证据**

常量（`internal/service/task.go:186-193`）：
```go
// RuntimeClaimFreshnessSeconds is the maximum DB heartbeat age accepted by
// every task release path ... Keep the runtime sweeper threshold aligned.
RuntimeClaimFreshnessSeconds = 150.0
```

sweeper 常量（`cmd/server/runtime_sweeper.go:24-50`）：
```go
sweepInterval = 30 * time.Second
staleThresholdSeconds = service.RuntimeClaimFreshnessSeconds      // 150s
defaultRuntimeReconnectGrace = 3 * time.Hour
minimumRuntimeReconnectGrace = time.Duration(staleThresholdSeconds) * time.Second
offlineTaskFailBatchSize = 500
```
标记离线是“SELECT → Redis liveness 过滤 → 条件 UPDATE”，UPDATE 自带 `last_seen_at < now() - stale` 以防被刷新的行被误降级（`pkg/db/queries/runtime.sql:300-311`）。

任务终止 SQL（`pkg/db/queries/runtime.sql:312-333`）：
```sql
WITH victims AS (
  SELECT task.id FROM agent_task_queue task JOIN agent_runtime runtime ON runtime.id = task.runtime_id
  WHERE task.status IN ('dispatched','running','waiting_local_directory')
    AND runtime.status = 'offline'
    AND COALESCE(runtime.last_seen_at, runtime.updated_at) < now() - make_interval(secs => @reconnect_grace_secs)
  ORDER BY COALESCE(runtime.last_seen_at, runtime.updated_at), task.created_at
  LIMIT @max_per_tick FOR UPDATE OF task SKIP LOCKED
)
UPDATE agent_task_queue AS task
SET status='failed', completed_at=now(), error='runtime went offline',
    failure_reason='runtime_offline', wait_reason=NULL
FROM victims WHERE task.id = victims.id AND task.status IN ('dispatched','running','waiting_local_directory')
RETURNING task.*;
```

daemon 间隔（`internal/daemon/config.go:25-30, 328-333`）：
```go
DefaultPollInterval        = 30 * time.Second
DefaultWSClaimPollInterval = 3 * time.Minute   // WS 健康时的“兜底漏事件”轮询
DefaultHeartbeatInterval   = 15 * time.Second
```
```go
func (d *Daemon) runRuntimeHeartbeat(ctx context.Context, rid string) {
	interval := d.cfg.HeartbeatInterval
	if interval <= 0 { interval = 15 * time.Second }
	if jitter := time.Duration(rand.Int63n(int64(interval))); jitter > 0 { /* 首跳抖动 */ }
	tick(); ticker := time.NewTicker(interval); ...
}
```
WS 心跳与新鲜度（`internal/daemon/wakeup.go:293-310`；`internal/daemon/daemon.go:2064-2072`）：
```go
func (d *Daemon) wsHeartbeatFreshness() time.Duration {
	if d.cfg.HeartbeatInterval <= 0 { return 30 * time.Second }
	return 2 * d.cfg.HeartbeatInterval
}
```
服务端热路径：WS 心跳读连接级 lease（不读 DB），仅当 `status != online` 或 `last_seen_at` 超过 `runtimeHeartbeatDBFlushInterval = 60s` 才写库（`internal/handler/daemon.go:1516, 1741-1790`）。

---

## 9. daemon 注册：`DaemonRegister`

**结论**
- 路由：`POST /api/daemon/register`（`cmd/server/router.go:1769`），中间件 `DaemonAuth`（`mdt_` 优先，否则回退 PAT/JWT）。
- 请求体 `DaemonRegisterRequest`（`handler/daemon.go:332-362`）：`workspace_id`、`daemon_id`、`legacy_daemon_ids[]`、`device_name`、`cli_version`、`launched_by`、`runtimes[{name, runtime_mode, type, version, status, profile_id}]`、`failed_profiles[{profile_id, command_name, reason}]`。必需：`daemon_id`、`workspace_id`、至少 1 个 runtime 或 failed_profile。
- 响应体（`handler/daemon.go:1128-1140`）：`{runtimes: [...], repos: [...], repos_version, settings?, ca_certs?}` —— **没有 daemon token**。
- `daemon_id` 与 runtime 的关系：`daemon_id` 是“一台机器/一个 daemon 进程”的稳定 UUID（旧版是 hostname），一个 daemon 拥有 **N 个 `agent_runtime` 行**（每个 provider / 每个 profile 一行）；`agent_runtime.daemon_id` 是这对关系的外键式列，claim/WS/heartbeat 全部以 **runtime_id** 为粒度，`daemon_id` 只用于机器级归属校验。
- 注册整个流程在一个事务里，先取 `pg_advisory_xact_lock(hashtextextended(workspace_id+"/"+daemon_id, 8154))` 串行化同一 daemon 的注册（`beginDaemonRegistration`，`handler/daemon.go:576`），再按 provider/profile 做 `UpsertAgentRuntimeWithProfile`；`mdt_` **不在这里签发**：daemon token 存在 `daemon_token(token_hash, workspace_id, daemon_id, owner_id, expires_at)`，仅两处产生 —— 云端 Qoder 连接（`handler/qoder_connection.go:336-343`，1 小时有效，无 owner）与每次 claim 附带的 Remote-MCP 短时 token（`handler/daemon.go:2782-2801`，24 小时，owner 绑定）。自托管场景 daemon 直接用用户 PAT/JWT 走 `DaemonAuth` 回退分支。

**证据**

请求/响应（`internal/handler/daemon.go:332-362`，`1122-1140`）：
```go
type DaemonRegisterRequest struct {
	WorkspaceID string `json:"workspace_id"`
	DaemonID    string `json:"daemon_id"`
	LegacyDaemonIDs []string `json:"legacy_daemon_ids"`
	DeviceName  string `json:"device_name"`
	CLIVersion  string `json:"cli_version"`
	LaunchedBy  string `json:"launched_by"`
	Runtimes []struct {
		Name, RuntimeMode, Type, Version, Status, ProfileID string
	} `json:"runtimes"`
	FailedProfiles []struct{ ProfileID, CommandName, Reason string } `json:"failed_profiles"`
}
```
```go
body := map[string]any{
	"runtimes":      resp,                       // 每项是 runtime 行（含 id/daemon_id/status/...）
	"repos":         repoResp.Repos,
	"repos_version": repoResp.ReposVersion,
	"settings":      repoResp.Settings,
}
if repoResp.CACerts != "" { body["ca_certs"] = repoResp.CACerts }
writeJSON(w, http.StatusOK, body)
```

注册串行化（`handler/daemon.go:576-594`）：
```go
tx, err := h.TxStarter.Begin(ctx)
if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 8154))`, workspaceID+"/"+daemonID); err != nil {
	_ = tx.Rollback(context.Background()); return nil, fmt.Errorf("acquire registration lock: %w", err)
}
```

owner 解析（`handler/daemon.go:700-735`，节选）：
```go
if daemonWsID := middleware.DaemonWorkspaceIDFromContext(r.Context()); daemonWsID != "" {
	if daemonWsID != req.WorkspaceID { writeError(w, 404, "workspace not found"); return }
	if !isQoderManagedDaemonID(req.DaemonID) {
		tokenOwner := middleware.DaemonTokenOwnerIDFromContext(r.Context())
		if tokenOwner == "" { writeError(w, 403, "daemon credential is not bound to a runtime owner"); return }
		ownerID = ownerUUID                 // mdt_ 路径：owner 来自 token
	}
} else {
	member, ok := h.requireWorkspaceMember(w, r, req.WorkspaceID, "workspace not found")
	ownerID = member.UserID; mergeOwnerID = member.UserID   // 用户凭证路径
}
```

token 生成与存储（`internal/auth/jwt.go:69-75`；`pkg/db/queries/daemon_token.sql:1-6`）：
```go
func GenerateDaemonToken() (string, error) {
	b := make([]byte, 20)                  // 20 字节 → 40 hex
	rand.Read(b)
	return "mdt_" + hex.EncodeToString(b), nil
}
```
```sql
-- name: CreateDaemonToken :one
INSERT INTO daemon_token (token_hash, workspace_id, daemon_id, expires_at, owner_id)
VALUES (@token_hash, @workspace_id, @daemon_id, @expires_at, sqlc.narg('owner_id'))
RETURNING *;
```
鉴权侧（`internal/middleware/daemon_auth.go:159-190`）：`mdt_` → `auth.HashToken` → 缓存/`GetDaemonTokenByHash` → 注入 `workspace_id`/`daemon_id`/`owner_id` 到 ctx；否则回退 PAT/JWT。

---

