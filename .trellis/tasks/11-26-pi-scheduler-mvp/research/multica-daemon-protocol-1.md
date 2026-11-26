
# multica daemon ↔ server 实时唤醒 + 任务协议 技术报告

> 代码根：`/home/non/Projects/multica/server`（下文路径均相对此目录）
> 关键包：`internal/daemon`（客户端）、`internal/daemonws`（服务端 WS Hub）、`internal/handler`（HTTP/WS 入口）、`internal/service`（claim 事务）、`pkg/protocol`（线协议）、`cmd/server`（路由 + sweeper）

---

## 1. daemon 侧 WS 客户端

**结论**
- 连接由 `internal/daemon/wakeup.go` 负责（不是 client.go）。URL：`<base>` 的 scheme `http→ws` / `https→wss`，path 拼 `/api/daemon/ws`，query `runtime_ids=` 为**排序后用逗号拼接**的 runtime 集合（`wakeup.go:524-550`）。
- 握手 header 4 个：`Authorization: Bearer <token>`、`X-Client-Platform`、`X-Client-Version`、`X-Client-OS`、`X-Client-Capabilities`（`wakeup.go:104-121`）。
- 重连退避：初始 **1s**，每次 ×2，上限 **30s**（`taskWakeupMaxBackoff`），每次 sleep 加 **±20% 抖动**；连接持续 ≥ **10s** 则把退避重置回 1s；runtime 集合变化（注册/删除 runtime）立即重连且重置退避。
- 唤醒通道：`chan taskWakeup`，容量 **256**，元素是 `taskWakeup{runtimeID string}`；`daemon:task_available` 携带 `runtime_id`，并**先记入 force-recheck 集合再非阻塞投递**；通道满时丢弃该次投递但仍记录 runtime（等价合并，因为下一次 claim 会带上 force 提示）。pollLoop 内部还有一层容量 1 的 `wakeup chan struct{}` 做最终合并。

**证据**

URL 构造（`internal/daemon/wakeup.go:524`）：
```go
func taskWakeupURL(baseURL string, runtimeIDs []string) (string, error) {
	...
	u.Path = strings.TrimRight(u.Path, "/") + "/api/daemon/ws"
	q := u.Query()
	ids := append([]string(nil), runtimeIDs...)
	sort.Strings(ids)
	if len(ids) > 0 {
		q.Set("runtime_ids", strings.Join(ids, ","))
	}
	u.RawQuery = q.Encode()
```

握手 header + Dialer（`wakeup.go:103-128`）：
```go
headers := http.Header{}
if token := d.client.Token(); token != "" {
	headers.Set("Authorization", "Bearer "+token)
}
headers.Set("X-Client-Platform", d.client.platform)  // 各字段非空才设
headers.Set("X-Client-Version", d.client.version)
headers.Set("X-Client-OS", d.client.os)
headers.Set("X-Client-Capabilities", daemonClientCapabilities())
dialer := websocket.Dialer{
	HandshakeTimeout: 10 * time.Second,
	Proxy:            http.ProxyFromEnvironment,
}
conn, _, err := dialer.DialContext(ctx, wsURL, headers)
```

capabilities 内容（`internal/daemon/client.go:188-215`）：WS 用 `daemonClientCapabilities()` = 公共集 + `claim-poll-hints-v1`；HTTP 用 `daemonHTTPClientCapabilities()` = 公共集（不含 poll hints）。公共集含 `rpc-v1`、`force-recheck-v1`、`skill-bundles-v1` 等。

退避/抖动（`wakeup.go:22-39, 46-97`）：
```go
const taskWakeupMaxBackoff = 30 * time.Second
var (
	taskWakeupPongWait          = 60 * time.Second
	taskWakeupWriteWait         = 10 * time.Second
	taskWakeupBackoffResetAfter = 10 * time.Second
)
func (d *Daemon) taskWakeupLoop(ctx context.Context, taskWakeups chan<- taskWakeup) {
	backoff := time.Second
	...
		connectedFor, err := d.runTaskWakeupConnection(...)
		if errors.Is(err, errRuntimeSetChanged) { backoff = time.Second; continue }
		if shouldResetTaskWakeupBackoff(connectedFor) { backoff = time.Second }
		if err := sleepWithContextOrRuntimeChange(ctx, jitterDuration(backoff), runtimeSetCh); err != nil { return }
		if backoff < taskWakeupMaxBackoff { backoff *= 2; if backoff > taskWakeupMaxBackoff { backoff = taskWakeupMaxBackoff } }
}
func jitterDuration(d time.Duration) time.Duration { // ±20%
	spread := d / 5
	delta := time.Duration(rand.Int63n(int64(spread)*2+1)) - spread
	return d + delta
}
```

收到 `daemon:task_available`（`wakeup.go:396-408`）：
```go
case protocol.EventDaemonTaskAvailable:
	var payload protocol.TaskAvailablePayload
	if len(msg.Payload) > 0 { json.Unmarshal(msg.Payload, &payload) ... }
	d.signalTaskWakeup(taskWakeups, payload.RuntimeID)
```

投递语义（`wakeup.go:511-522`）：
```go
func (d *Daemon) signalTaskWakeup(taskWakeups chan<- taskWakeup, runtimeID string) {
	if runtimeID != "" { d.noteWokenRuntime(runtimeID) } // 先记录，再投递
	select {
	case taskWakeups <- taskWakeup{runtimeID: runtimeID}:
	default: // 通道满 → 合并（丢弃本次），runtime 已在 force 集合里
	}
}
```

通道创建 + 消费（`internal/daemon/daemon.go:2227-2242`，`daemon.go:5565-5605`）：
```go
taskWakeups := make(chan taskWakeup, 256)
go d.taskWakeupLoop(ctx, taskWakeups)
...
err = d.pollLoop(ctx, taskWakeups)

// pollLoop 内：
wakeup := make(chan struct{}, 1)          // 最终合并点
case wk := <-taskWakeups:
	d.noteWokenRuntime(wk.runtimeID)
	nudge()                               // 非阻塞 send 到 cap-1 wakeup
```
连接建立时还会投递一次空 runtime 的“catch-up”唤醒（`wakeup.go:145`），并在断连时再投一次以让 poller 立刻恢复 HTTP 节奏（`wakeup.go:246`）。

---

## 2. daemon 侧 claim 客户端：`ClaimTasksWSFirst`

**结论**
- 实现在 `internal/daemon/wsrpc.go:334`（导出包装）/ `:339`（内部），WS RPC 客户端本体也在同文件（`:181 call`）。
- 决策顺序：`batchClaimUnsupported`（曾收到 404）→ 直接 legacy 逐 runtime；否则若“上次 WS 结果不确定”的安全窗口未过，**本轮直接跳过不 claim**；窗口到期则本周期强制走一次 HTTP（`bypassWSOnce`）；否则若 `wsRPC.supportsRPCV1()`（由 `heartbeat_ack.server_capabilities` 协商）→ 走 WS `tasks.claim`；WS 失败按错误类别决定是否 HTTP 兜底。
- `errWSRPCUncertain` 定义在 `wsrpc.go:24`，只在**帧已经交给 writer 之后**才可能产生：连接 detach（pending channel 被 close）、请求超时、`item.cancel()` 返回 false（writer 已 beginWrite）时触发。触发后**不做 HTTP 兜底**，而是写 `wsClaimHTTPFallbackAfter = now + batchClaimRequestTimeout + 2s`（`wsrpc.go:32`），本轮返回空 claim，并把 force 集合整体“确认”掉（ackAll），避免重放提示造成双 claim。
- 反向安全点：帧还在 writer 队列里时可被 `cancel()` 撤销（`wsOutbound.beginWrite/cancel`，`wsrpc.go:61/74`），撤销成功返回 `errWSRPCUnavailable`，可安全兜底。

**证据**

`errWSRPC*` 与常量（`wsrpc.go:18-36`）：
```go
var errWSRPCUnavailable = errors.New("ws rpc: no active connection")
var errWSRPCUncertain   = errors.New("ws rpc: sent but outcome unknown (connection lost)")
const wsRPCResponseGrace = 2 * time.Second
var wsClaimUncertainFallbackDelay = batchClaimRequestTimeout + wsRPCResponseGrace
var errWSRPCWriteBufferFull = errors.New("ws rpc: write buffer full")
```

决策主干（`wsrpc.go:339-410` 节选）：
```go
if d.batchClaimUnsupported.Load() { ... legacy ... }
bypassWSOnce := false
if retryAfterNanos := d.wsClaimHTTPFallbackAfter.Load(); retryAfterNanos > 0 {
	retryAfter := time.Unix(0, retryAfterNanos)
	if time.Now().Before(retryAfter) {
		return claimTasksResult{ForceRecheckedRuntimeIDs: ackNone()}, nil // 本轮什么都不发
	}
	if d.wsClaimHTTPFallbackAfter.CompareAndSwap(retryAfterNanos, 0) { bypassWSOnce = true }
}
if !bypassWSOnce && d.wsRPC.supportsRPCV1() {
	var resp claimTasksResult
	_, err := d.wsRPC.CallIfRPCV1Supported(ctx, "tasks.claim", batchClaimRequestTimeout,
		claimTasksBody(daemonID, runtimeIDs, maxTasks, forceRecheckIDs...), &resp)
	if err == nil { resp.ClaimedOverWS = true; return resp, nil }
	if errors.Is(err, errWSRPCUncertain) {
		d.wsClaimHTTPFallbackAfter.Store(time.Now().Add(wsClaimUncertainFallbackDelay).UnixNano())
		return claimTasksResult{ForceRecheckedRuntimeIDs: ackAll(forceRecheckIDs)}, nil
	}
}
result, err := d.client.claimTasksWithHints(ctx, daemonID, runtimeIDs, maxTasks, forceRecheckIDs...)
```

`errWSRPCUncertain` 的产生点（`wsrpc.go:236-283`）：
```go
giveUp := func() error {
	if item.cancel() { return errWSRPCUnavailable } // 帧未发出 → 可兜底
	return errWSRPCUncertain                        // 帧已出站 → 不许兜底
}
timeout := serverTimeout + c.grace   // grace = 2s（客户端比服务端预算多等 2s）
select {
case resp, ok := <-ch:
	if !ok { return 0, giveUp() }      // 连接断开
	...
case <-timer.C:
	if err := giveUp(); errors.Is(err, errWSRPCUncertain) { return 0, err }
	return 0, fmt.Errorf("ws rpc: timeout after %s: %w", timeout, errWSRPCUnavailable)
case <-ctx.Done():
	item.cancel(); return 0, ctx.Err()
}
```
请求体三传输共用（`internal/daemon/client.go:324-349`）：`{daemon_id, runtime_ids, max_tasks, force_recheck_runtime_ids?}`，HTTP 路径 `/api/daemon/tasks/claim`，超时 `batchClaimRequestTimeout = protocol.DaemonBatchClaimRequestTimeout = 5s`（`pkg/protocol/claim.go:8`）。

---

## 3. server 侧 WS Hub（`internal/daemonws`）

**结论**
- Hub 用三张索引：`clients`（全量）、`byRuntime[runtimeID]→set[*client]`（唤醒路由主索引）、`byWorkspace` / `byUser`（其它广播）。每连接还有一个 `runtimes map[string]struct{}` 白名单，用于校验心跳的 `runtime_id`。
- `NotifyTaskAvailable(runtimeID, taskID)` → `notifyTask`（组帧）→ `notifyFrame(runtimeID, …)`：对 `byRuntime[runtimeID]` 的每个连接做事件去重（`markSeen(eventID)`）+ **非阻塞** `c.send <- data`；发送缓冲满的连接直接 `unregister + conn.Close()`（slow eviction）。
- 鉴权在 upgrade **之前**完成（`handler/daemon_ws.go`）：一次查询批量加载 runtime 行、校验归属、把每个 runtime 的 `workspace/status/last_seen_at` 固化为**连接级 lease**，写进 `ClientIdentity`。
- `daemon:heartbeat` 用 lease 走“无 DB 读”热路径；`heartbeat_ack` 返回 `{runtime_id, status:"ok", server_capabilities:["rpc-v1"], pending_update?, pending_model_list?, pending_local_skills?, …}`；runtime 行被删时返回 `{runtime_id, status:"runtime_gone", runtime_gone:true}`。
- 写：每连接单 goroutine `writePump`（`send` cap 16）+ 30s 级别 ping（`pingPeriod = pongWait*9/10`，`pongWait=60s`）；读：`readPump`，`SetReadLimit(64KiB)`，收到 RPC 帧时**另起 goroutine**（`maxInFlightRPCPerClient = 8`）并在请求方给的 `TimeoutMs` 上加 `context.WithTimeout`。

**证据**

Hub 结构（`internal/daemonws/hub.go:321-343`）：
```go
type Hub struct {
	upgrader websocket.Upgrader
	mu          sync.RWMutex
	clients     map[*client]bool
	byRuntime   map[string]map[*client]bool
	byWorkspace map[string]map[*client]bool
	byUser      map[string]map[*client]bool
	...
	hbMu        sync.RWMutex
	onHeartbeat HeartbeatHandler
	rpcMu sync.RWMutex
	onRPC RPCHandler
}
```

路由（`hub.go:455-510, 692-719`）：
```go
func (h *Hub) NotifyTaskAvailable(runtimeID, taskID string) {
	h.notifyTask(protocol.EventDaemonTaskAvailable, runtimeID, taskID, "")
}
func (h *Hub) notifyTask(eventType, runtimeID, taskID, eventID string) {
	data, err := taskWakeupFrame(eventType, runtimeID, taskID)
	delivered, deduped := h.notifyFrame(runtimeID, data, eventID)
	...
}
func (h *Hub) notifyFrame(runtimeID string, data []byte, eventID string) (delivered, deduped bool) {
	h.mu.RLock()
	clients := h.byRuntime[runtimeID]
	for c := range clients {
		if !c.markSeen(eventID) { deduped = true; continue }
		select {
		case c.send <- data: delivered = true
		default: slow = append(slow, c)   // 背压 → 逐出
		}
	}
	h.mu.RUnlock()
	for _, c := range slow { h.unregister(c); c.conn.Close() }
}
```

帧格式（`hub.go:776-784`）：
```go
type TaskAvailablePayload struct{ RuntimeID, TaskID string }
json.Marshal(protocol.Message{Type: eventType, Payload: {...}})
```

进来帧分发 + RPC（`hub.go:979-1010, 1011-1062`）：
```go
switch msg.Type {
case protocol.EventDaemonHeartbeat:  c.handleHeartbeatFrame(msg.Payload)
case protocol.EventDaemonRPCRequest: c.handleRPCFrame(msg.Payload)
}
// handleRPCFrame:
select { case c.rpcSem <- struct{}{}: default: c.sendRPCResponse(id, 429, nil, "too many in-flight rpc requests"); return }
go func() {
	defer func(){ <-c.rpcSem }()
	hctx := c.ctx
	if req.TimeoutMs > 0 { hctx, cancel = context.WithTimeout(c.ctx, time.Duration(req.TimeoutMs)*time.Millisecond); defer cancel() }
	status, body, err := handler(hctx, c.identity, req.Method, req.Body)
	...
	c.sendRPCResponse(req.RequestID, status, body, "")
}()
```

`daemon:heartbeat` → ack（`hub.go:1087-1145`）：
```go
if !c.allowsRuntime(payload.RuntimeID) { /* 拒绝未注册 runtime */ return }
ack, err := handler(context.Background(), c.identity, payload.RuntimeID, payload)
if ack == nil { return }
frame, _ := json.Marshal(protocol.Message{Type: protocol.EventDaemonHeartbeatAck, Payload: mustMarshalRaw(ack)})
c.trySend(frame)  // 缓冲满则丢；HTTP 心跳兜底
```

ack 形状（`pkg/protocol/messages.go:507-530`）：
```go
type DaemonHeartbeatAckPayload struct {
	RuntimeID          string  `json:"runtime_id"`
	Status             string  `json:"status"`
	ServerCapabilities []string `json:"server_capabilities,omitempty"` // 服务端唯一权威协商
	RuntimeGone        bool    `json:"runtime_gone,omitempty"`
	PendingUpdate      *DaemonHeartbeatPendingUpdate `json:"pending_update,omitempty"`
	... // pending_model_list / pending_local_skills / ...
}
const HeartbeatStatusRuntimeGone = "runtime_gone"
```
服务端填 `ServerCapabilities: []string{protocol.DaemonCapabilityRPCV1}`（`internal/handler/daemon.go:1828-1832`），daemon 收到后才允许走 WS RPC（`internal/daemon/wakeup.go:360-376`）。

upgrade 入口（`internal/handler/daemon_ws.go:15-60` + `internal/handler/daemon.go:1769` 路由 `r.Get("/ws", h.DaemonWebSocket)`）：
```go
identity := daemonws.ClientIdentity{
	DaemonID: middleware.DaemonIDFromContext(r.Context()),
	DaemonTokenHash: ..., DaemonTokenOwnerID: ...,
	UserID: userID, RuntimeIDs: runtimeIDs,
	RuntimeLeases: make(map[string]*daemonws.RuntimeLease, len(runtimeIDs)),
	ClientVersion: r.Header.Get("X-Client-Version"),
	Capabilities:  r.Header.Get("X-Client-Capabilities"),
}
h.DaemonHub.HandleWebSocket(w, r, identity)
```

OTA 提示也可以从别处分发：`RelayNotifier` 同时做本地投递和 Redis 广播（`internal/daemonws/notifier.go:14-60`），单机部署可只保留 Hub 直投。

---

## 4. server 侧 claim handler：`ClaimTasksByRuntime`

**结论**
- `handler/daemon.go:2157` 自身**不开事务、不取锁**：解析体 → 机器级授权过滤 → `TaskService.ClaimTasksForRuntimes`（事务/锁都在 service）→ 逐个 `finalizeClaimDelivery`（每任务一个事务）→ 组响应 → 对未投递的 claim 做回收。
- 锁顺序（service 内，两步两个事务）：
  1. **claim 事务**（`service/task.go:3813 claimTask`）：`GetAgentForClaimUpdate`（`agent` 行 `FOR UPDATE`，`agent.sql:1751`）→ `LockRuntimeClaimCapacity`（**pg_advisory_xact_lock**，`runtime.sql:736`）→ `ClaimAgentTask`（子查询 `FOR UPDATE SKIP LOCKED`，`agent.sql:822`）。
  2. **投递事务**（`finalizeClaimDelivery` → `FinalizeTaskClaim`，`service/task.go:4178`）：`LockAgentRuntimeForClaimDelivery`（runtime 行 **`FOR NO KEY UPDATE`**，`runtime.sql:62`）→ `GetAgentForUpdate`（agent 行 `FOR UPDATE`）→ 写 token。
  注释明确解释了为什么 claim 路径用 advisory lock 而不是锁 runtime 行：避免与“runtime 行 → agent 行”的其它路径形成死锁（`runtime.sql:736-746`）。
- 容量检查有三层：agent 级 `CountRunningTasks >= agent.max_concurrent_tasks`（`task.go:3855-3864`）；runtime 级 `max_concurrent_tasks` + `CountActiveTasksByRuntime`（`task.go:3866-3902`，`runtime.sql:749`）；SQL 内 `r.status='online' AND COALESCE(r.last_seen_at,r.updated_at) >= now()-150s` 与 per-(issue|chat|doc|quick-create, agent) 串行化（`agent.sql:850-880`）。
- 响应体：`{"tasks":[AgentTaskResponse...]}`，可选追加 `force_rechecked_runtime_ids`、`claim_poll_hint_supported`、`next_deferred_task_after_ms`。
- `finalizeClaimDelivery` = **投递前的最后授权闸门 + token 铸造**，与 claim 决策同事务：重读 runtime owner / visibility、确认 agent 仍绑定该 runtime、刷新 `requesting_user_*`、把 `token.UserID` 改成锁定行 owner；授权失败则走 `failClaimedTaskBeforeLaunch`（任务被 fail 或 requeue），**绝不返回给 daemon**。

**证据**

handler 主干（`internal/handler/daemon.go:2157-2478` 摘要）：
```go
buildCtx, cancelBuild := context.WithDeadline(r.Context(), buildDeadline) // 5s 预算内给 build/response 留位
var req struct{ DaemonID string; RuntimeIDs []string; MaxTasks int; ForceRecheckRuntimeIDs []string }
// daemon_id 必填；与 mdt_ token 的 daemon_id 不一致 → 403
wantAck := len(req.ForceRecheckRuntimeIDs) > 0 || requestHasClientCapability(r, protocol.DaemonCapabilityForceRecheckV1)
if req.MaxTasks < 0 { 400 }; if req.MaxTasks == 0 { respondEmpty() }
foundByID, err := h.getAgentRuntimes(ctx, ..., ids)
for _, rt := range ... {
	if !h.verifyDaemonRuntimeAuthorized(r, rt) { continue }
	if rt.DaemonID.Valid && rt.DaemonID.String != req.DaemonID { continue }
	authorized = append(authorized, rt.ID); runtimeByID[...] = rt
}
claimed, forceRechecked, err := h.TaskService.ClaimTasksForRuntimes(r.Context(), authorized, maxTasks, forceRecheck...)
for i := range claimed {
	rt, ok := runtimeByID[uuidToString(claimed[i].RuntimeID)]; if !ok { continue }
	repairStaleCommentPlanIfNeeded(...)                       // 必须在 batch 也跑
	resp, deliveredCommentIDs, issueSnapshot, _, _, failure := buildClaimedTaskResponse(...)
	if failure != nil { continue }
	tokenStr, err := auth.GenerateAgentTaskToken(); if err != nil { continue }
	remoteMCPToken, daemonTokens, derr := remoteMCPDaemonTokenForClaim(resp, rt); if derr != nil { continue }
	receipt, deliveryFailure, ferr := h.finalizeClaimDelivery(r.Context(), &task, rt, uuidToString(task.RuntimeID),
		rtWorkspaceID, &resp, db.CreateTaskTokenParams{ /* hash-only, ExpiresAt: now+24h */ }, deliveredCommentIDs, commentBackedTask, issueSnapshot, daemonTokens...)
	...
}
if len(out) != len(claimed) {
	w.Header().Set("Connection", "close")
	writeMeasuredJSON(w, 200, response)
	cleanup := func(){ h.requeueUndeliveredBatchClaims(r.Context(), claimed, out, responseDeadline) }
	if !daemonws.AfterRPCResponse(r.Context(), cleanup) { _ = http.NewResponseController(w).Flush(); cleanup() }
}
```

service 步骤（`internal/service/task.go:4335-4620`）：
```go
s.cancelSupersededDeferredRetries(ctx, uniqueIDs)
promoted, err := s.Queries.PromoteDueDeferredTasksForRuntimes(...)     // 1. 到期 deferred 提升
if due := s.ReclaimCheck.DueRuntimeIDs(...); len(due) > 0 {
	reclaimed, err = s.Queries.ReclaimStaleDispatchedTasksForRuntimes(...) // 2. 回收丢响应的 dispatched
	if len(claimed) >= maxTasks { return claimed[:maxTasks], nil, nil }
}
for _, rid := range uniqueIDs {                                        // 3. 空缓存短路（force 的跳过）
	if !forced && s.EmptyClaim.IsEmpty(ctx, key) { continue }
	versions[key] = s.EmptyClaim.CurrentVersion(ctx, key); nonEmpty = append(nonEmpty, rid)
}
candidates, err := s.Queries.ListQueuedClaimCandidatesByRuntimes(ctx, nonEmpty)  // 4. 一次 SELECT
for _, rid := range nonEmpty { /* 5. 零候选 → MarkEmpty + 若被 force 则 ack */ }
for i := range candidates {                                            // 6. 按 agent 去重逐个 claim
	if _, tried := triedAgents[agentKey]; tried { continue }
	task, err := s.claimTask(ctx, candidates[i].AgentID, candidates[i].RuntimeID, ...)
}
```
部分成功策略：任一步在已有 `claimed` 后失败，都 **返回已提交的部分批次**（否则 daemon HTTP 兜底会双 claim）。

`finalizeClaimDelivery`（`handler/daemon.go:2552-2693`）：
```go
authorize := func(qtx *db.Queries, tokenParams *db.CreateTaskTokenParams) error {
	locked, lerr := qtx.LockAgentRuntimeForClaimDelivery(ctx, runtime.ID) // FOR NO KEY UPDATE
	response.RequestingUserName, response.RequestingUserProfileDescription = "", ""
	agent, aerr := qtx.GetAgentForUpdate(ctx, task.AgentID)
	if agent.RuntimeID != task.RuntimeID { return &service.ClaimDeliveryAuthzError{Reason: "error_agent_runtime_changed", ...} }
	if locked.Visibility == "private" && locked.OwnerID.Valid && !service.RuntimeAllowsUser(locked, agent.OwnerID) {
		return &service.ClaimDeliveryAuthzError{Reason: "error_runtime_access_denied", ...}
	}
	if !locked.OwnerID.Valid { return &service.ClaimDeliveryAuthzError{Reason: "error_runtime_owner_missing", ...} }
	tokenParams.UserID = locked.OwnerID       // token 身份取自锁定行
	return nil
}
receipt, err = h.TaskService.FinalizeTaskClaim(ctx, *task, token, deliveredCommentIDs, recordCommentReceipt, authorize, issueSnapshot, daemonTokens...)
// 授权失败 → h.failClaimedTaskBeforeLaunch(...) ；任务不回给 daemon
```
`FinalizeTaskClaim`（`service/task.go:4178-4256`）：单事务内 `authorize()` → `CreateTaskToken`（只存 hash）→（可选）`DeleteExpiredDaemonTokens` + `CreateDaemonToken`（owner 绑定到同一 token.UserID）→ `SetTaskIssueSnapshot`（CAS: task_id + runtime_id + dispatched_at）→ `SetTaskDeliveredCommentIDs`（CAS + 子集校验，仅 `status='dispatched' AND started_at IS NULL`）。

`requeueUndeliveredBatchClaims`（`handler/daemon.go:2493`）：对响应里没出现的 claim 调 `TaskService.RequeueTaskAfterClaimFailure`（CAS 含 `runtime_id + dispatched_at` 且必须仍未开始），超出预算就交给 stale reclaim（`claimResponseRecoveryWindow = 90s`）。

---

