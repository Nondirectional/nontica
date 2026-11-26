## 最小移植清单（WS 唤醒 + claim + 终态上报 + 取消 + 心跳）

### 必须移植（按依赖顺序，行数为原文件规模，可大幅裁剪）

| # | multica 文件/函数 | 原行数 | 移植建议 |
|---|---|---|---|
| 1 | `pkg/protocol/messages.go` 的 `Message` + `TaskAvailablePayload` + `DaemonHeartbeatRequestPayload` + `DaemonHeartbeatAckPayload` + `RPCRequestPayload`/`RPCResponsePayload` | ~1200（只取片段） | 只抄这 6 个结构 + 事件常量 |
| 2 | `pkg/protocol/events.go:188-211`（`daemon:heartbeat/heartbeat_ack/task_available/rpc_request/rpc_response`）与 `claim.go:8`（5s 预算） | ~25 | 直接抄 |
| 3 | `internal/daemonws/hub.go`：`Hub`/`client`/`NewHub`/`HandleWebSocket`/`NotifyTaskAvailable`/`notifyTask`/`notifyFrame`/`register`/`unregister`/`readPump`/`writePump`/`handleHeartbeatFrame`/`handleRPCFrame`/`sendRPCResponse`/`trySend`/`markSeen` | 1173 | 保留 `byRuntime` 一张索引即可；`byWorkspace`/`byUser`、Redis relay、去重可用简单 LRU 或直接去掉 |
| 4 | `internal/handler/daemon_ws.go`：`DaemonWebSocket` + `buildDaemonWebSocketIdentity` + `parseRuntimeIDs` | ~180 | 必须保留“upgrade 前批量鉴权 + lease 固化” |
| 5 | `internal/handler/daemon.go`：`ClaimTasksByRuntime`（2157）+ `batchClaimDeadlines`（2479）+ `requeueUndeliveredBatchClaims`（2493）+ `finalizeClaimDelivery`（2552）+ `StartTask`（4838）+ `CompleteTask`（5080）+ `FailTask`/`failTask`（5845）+ `ReportTaskMessages`（5936）+ `DaemonHeartbeat`（1535）+ `HandleDaemonWSHeartbeat`（1661）+ `recordHeartbeat*`（1706-1820）+ `DaemonRegister`（596） | 7182 | **最大裁剪点**：skill/plugin/worktree/chat/doc/autopilot/remote-MCP/token 相关分支全部删掉，只留 `dispatch→running→terminal` 主干 |
| 6 | `internal/service/task.go`：`ClaimTasksForRuntimes`（4335）+ `claimTask`（3813）+ `FinalizeTaskClaim`（4178）+ `RequeueTaskAfterClaimFailure`（4259）+ `StartTask(ForClaim)`（4685/4712）+ `CompleteTaskWithTransition`（4914）+ `FailTaskWithTransition`（5366）+ `notifyRuntimeMayHaveWork`（7859） | ~4000（函数级） | 可删 promote 释放的 deferred/autopilot 逻辑、`syncQoderIssue`、chat 会话、`settleTerminalTaskState` |
| 7 | SQL（sqlc 源）：`ClaimAgentTask`、`ReclaimStaleDispatchedTasksForRuntimes`、`ListQueuedClaimCandidatesByRuntimes`、`CompleteAgentTask`、`FailAgentTask`、`RecoverOrphanedTasksForRuntime`、`GetAgentForClaimUpdate`、`LockRuntimeClaimCapacity`、`CountRunningTasks`、`CountActiveTasksByRuntime`、`GetAgentRuntimeMaxConcurrentTasks`、`LockAgentRuntimeForClaimDelivery`、`CreateTaskMessages`、`CreateTaskToken`、`FailTasksForOfflineRuntimes`、`MarkRuntimesOfflineByIDs` | `agent.sql` / `runtime.sql` / `task_message.sql` 片段 | 只需 8-10 条 SQL 就能跑通闭环 |
| 8 | `internal/daemon/wakeup.go`：`taskWakeupLoop`/`runTaskWakeupConnection`/`runWSWriter`/`runWSHeartbeatSender`/`readTaskWakeupMessages*`/`signalTaskWakeup`/`taskWakeupURL`/`jitterDuration` | 564 | 结构性文件，几乎整份照搬（可删 supplement/profiles/workspaces/pending_work 分支） |
| 9 | `internal/daemon/wsrpc.go`：`wsRPCClient`（`attach`/`call`/`deliver`/`supportsRPCV1`）+ `ClaimTasksWSFirst`/`claimTasksWSFirst` + `wsOutbound` | 434 | **建议整份移植**，双 claim 保护是这套协议最易写错的地方 |
| 10 | `internal/daemon/daemon.go`：`pollLoop`（5565）+ `runBatchPoller`（5620）+ `noteWokenRuntime`/`consumeForceRecheckHints`（5760-5800）+ `taskClaimPollInterval`（5867）+ `watchTaskCancellation`/`shouldInterruptAgent`（6017/6028）+ `taskWakeupLoop` 启动段（2227-2242）+ `heartbeatLoop`/`runRuntimeHeartbeat`（4615/4652） | 11824（取 ~700 行） | force-recheck(#7452) 与 poll hints 可先省略；`watchTaskCancellation` 必须保留 |
| 11 | `internal/daemon/terminal_report_queue.go` 全部 + `terminal_report_queue_sync_{unix,windows}.go` + `daemon.go:6829 reportTerminalTask` | 863 + 20 | 建议整份移植：单文件/-taskID 的 outbox 是这套协议最难自己写对的部分 |
| 12 | `internal/daemon/processtree/*`（`run.go` + `controller_unix.go`；Windows 可延后） | ~200 | 若 pi 进程用 `exec.Command` 启动，只需 `Setpgid + Kill(-pid)` 三步 |
| 13 | `cmd/server/runtime_sweeper.go`：`sweepStaleRuntimes` + `sweepOfflineRuntimeTasks` + 常量块 | ~330（取 ~120 行） | 单机版可只留“offline 标记 + FailTasksForOfflineRuntimes”两段 |
| 14 | `internal/middleware/daemon_auth.go` | ~250 | 只需 `mdt_`/PAT 两条分支 + ctx 注入 |

### 可以省略（明确不影响最小闭环）

| 省略项 | 位置 | 理由 |
|---|---|---|
| Redis relay / 多节点广播 | `internal/daemonws/notifier.go`、`internal/realtime/*` | 单节点只需本地 Hub 直投 |
| `force-recheck-v1`（#7452）整条链 | `ClaimTasksForRuntimes` 的 force 分支、`ackNone/ackAll`、`consumeForceRecheckHints` | 属缓存一致性优化，非正确性前提；没有 Redis 空缓存时本就不需要 |
| `claim-poll-hints-v1` / `next_deferred_task_after_ms` | `handler/daemon.go:2440-2470`、`daemon.go:5867-5900` | 只是轮询节奏优化 |
| 自适应 WS/HTTP 轮询间隔 | `DefaultWSClaimPollInterval`、`taskClaimPollInterval` | 可用固定 30s |
| `task:supplement` / `runtime_profiles_changed` / `workspaces_changed` / `pending_work` 四类 WS 帧 | `wakeup.go:409-460`、`hub.go:462-492` | 与任务闭环无关 |
| claim 响应里的 skill bundle、plugin hooks、worktree、chat/doc/autopilot、`remote_mcp_daemon_token` | `buildClaimedTaskResponse`（~1500 行）、`remoteMCPDaemonTokenForClaim` | 业务扩展，协议骨架不需要 |
| daemon 自动更新 / 模型探测 / 本地 skill 导入队列（heartbeat 携带项） | `handler/daemon.go:1836-1970`、`daemon.go:autoUpdateLoop` | `heartbeat_ack` 只需 `server_capabilities` |
| `RecoverOrphanedTasksForRuntime` 之外的 GC | `daemon/gc*.go`、`reconcile.go` | 可选 |
| `TerminalReportStore` 的 `otherNamespaceStats`、recoverTempFiles 复杂恢复 | `terminal_report_queue.go:352-420, 606-640` | 首版可只做“读目录 + 重放 + 删除” |
| `LockAgentRuntimeForClaimDelivery` 的 owner/visibility 二次校验 | `handler/daemon.go:2560-2660` | 单用户/单 owner 部署可简化为“claim 时校验一次” |

### 移植时最易踩的三个坑（来自源码注释）

1. **双 claim**：WS 帧“已出站但响应丢失”时**绝不能**立刻 HTTP 兜底 —— 必须像 `errWSRPCUncertain` 那样冷却 `5s + 2s` 后再兜底（`wsrpc.go:24-32, 387-400`）。
2. **写队列与脱钩顺序**：断连时必须先 `conn.Close()`、再 `wsRPC.attach(nil)`、再关闭写通道，否则排队中的 `tasks.claim` 会在 HTTP 兜底后仍被投递（`wakeup.go:227-247`）。
3. **部分成功不回滚**：批量 claim 只要有一个任务已提交，就必须把它返回给 daemon，否则 daemon 兜底会重复占坑（`service/task.go:4486-4496`、`handler/daemon.go:2493-2523`）。