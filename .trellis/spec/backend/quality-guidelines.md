# Quality Guidelines

> Code standards and review checklist for nontica (Go). Everything here was learned the hard way during `pi-scheduler-mvp`; see "Review findings that became rules" at the end.

---

## Toolchain

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin   # Go 1.26.9 is not on the default PATH
go build ./... && go vet ./... && golangci-lint run ./...   # gate: 0 issues
DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./...
```

- `.golangci.yml` enables `errcheck`, `govet` (incl. `shadow`), `staticcheck`, `ineffassign`, `unused`. Do not add `//nolint` without a one-line reason.
- Go must be installed from `https://golang.google.cn/dl/` (go.dev times out from this network). `GOPROXY=https://goproxy.cn,direct`, `GOSUMDB=sum.golang.google.cn` are persisted via `go env -w`.
- Any `go install` / `go get` inside an automated run needs an explicit `timeout` and must **not** pipe through `| tail` (a silent 5 minutes trips the no-output watchdog).

---

## Project layout

```
cmd/server          HTTP + WS server (chi), runtime sweeper
cmd/nontica         CLI: daemon start | task … | agent … | runtime list
cmd/migrate         embedded SQL migrations runner
internal/protocol   wire types shared by server and daemon (JSON tags are the contract)
internal/handler    HTTP handlers (human API + daemon API); no business transactions here
internal/service    transactional task state machine (claim, retry, fail)
internal/daemonws   WebSocket hub (zero DB access; heartbeat logic injected)
internal/uiws       human-side WebSocket hub (GET /api/ws; zero DB access, snapshot/subscribe injected)
internal/daemon     the machine agent: poll loop, pi execution, outbox, cancel watcher
internal/agent      Backend interface + pi RPC implementation (stdlib only)
internal/execenv    workdir / worktree preparation
pkg/db/queries      sqlc sources      pkg/db/generated  sqlc output (committed)
```

Dependency direction: `handler → service → db`; `daemonws` must not import `handler` (inject `HeartbeatHandler` instead); `uiws` likewise takes a `SnapshotFunc` / `SubscribeHandler` instead of importing `handler`. `internal/agent` must stay import-free of the rest so it can be tested alone.

---

## Attribution (license requirement)

Multica is Apache-2.0 + additional conditions (Multica License). Internal use is free, but condition (c) requires retaining notices. Therefore:

- Every file ported from Multica carries a header like
  `// Adapted from multica server/internal/daemon/wakeup.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.`
- Original files (handlers, CLI, tests) need no header.
- `README.md` and `LICENSE` both state "基于 multica" with the link. Keep it that way.

---

## Conventions

### Errors and status codes (daemon API)

| Situation | Response | Daemon action |
|---|---|---|
| claim generation mismatch / cancel requested before start | 409 `task claim is stale` / `task cancel requested` | drop the task, release the slot (optionally cancel-ack) |
| complete/fail/cancel-ack on an already-terminal task | **200** + current row | delete the outbox record (idempotent) |
| 4xx other than 408/429 | permanent | outbox counts toward quarantine (3 rejections ≥ 10 min) |
| 5xx / network | transient | retry with backoff |

Never make a 409 mean "permanent failure" for a terminal report; that was the cancel-ack wedge.

### Cancellation semantics

- **Two-phase**: `cancel_requested_at` first, `cancelled` only after the daemon acks. The status stays `running` while pi is being killed so the UI never shows "cancelled" with a live process.
- Any retry path must check `cancel_requested_at IS NULL`; a cancelled task must never spawn a retry child.
- When the daemon itself shuts down (SIGTERM), interrupted tasks are reported as `failed(runtime_recovery)` — retryable — **not** `agent_error`.

### Process handling (pi)

- Always `Setpgid` + kill the whole group: SIGTERM → 2 s grace → SIGKILL. Track `Session.Pid` so a shutdown timeout can still SIGKILL.
- stdout of an RPC child must be read until EOF; closing it early makes pi die with `EPIPE` (verified on pi 1.6.0).
- Prompt goes over stdin as a `prompt` command, never argv. stdin stays open in RPC mode and is closed exactly once (`sync.Once`).
- Terminal state is `agent_settled`, not `agent_end`. A turn ending with `stopReason=error` gets a 10-minute grace window because pi retries internally with the same stopReason.

### Goroutine hygiene in the daemon

- Every task goroutine has `defer recover()` that logs the stack and reports `failed(agent_error)`; one panic must not take down sibling tasks.
- `taskWG.Add/Done`, slot release, and `activeTasks` bookkeeping all live in the same `defer` chain so panic paths still release resources.
- `consumeSession` listens on `runCtx.Done()` but gives `session.Result` a 10 s grace before declaring "backend did not finalize".

### Logging

- Key is `task_id` / `runtime_id` (not `task`). `slog` JSON to stderr plus `~/.nontica/daemon.log`.
- Server logs every state transition at Info: `slog.Info("task transitioned", "task_id", …, "status", …)`.
- WS disconnect and steer failures are **Warn**, not Debug: they explain most "nothing happened" reports.

---

## Testing rules

- `internal/agent` and `internal/daemon` unit tests must not need the real `pi`; the one integration test is gated by `NONTICA_PI_INTEGRATION=1`.
- DB-backed tests skip without `DATABASE_URL`; never fail a `go test ./...` on a machine without Postgres.
- Use unique `daemon_id`/`agent` names per test (timestamp suffix) and assert only on your own rows.
- `go test -race` is part of the gate; the hub and outbox both had real races caught this way.

---

## Review findings that became rules (2026-11-26)

1. Orphaned `dispatched/running` rows after a lost claim response or a fast daemon restart → added `ReclaimStaleActiveTasks` + `FailActiveTasksForRuntime` + `runtime_recovery` retry.
2. Cancelled tasks spawned retries → `cancel_requested_at IS NULL` on every retry path.
3. cancel-ack 409 wedged the outbox forever → server-side idempotent 200.
4. SIGTERM lost tasks (`agent_error`, not retried) → `runtime_recovery`.
5. No `recover` in task goroutines → one panic killed all tasks.
6. Human API unauthenticated on `:8080` → default `BIND_ADDR=127.0.0.1` + optional `HUMAN_TOKEN`; **since 11-26-server-expose `config.Load()` refuses any non-loopback `BIND_ADDR` while `HUMAN_TOKEN` is empty** (see §Listener exposure below).

7. Human-side realtime had no channel → `internal/uiws` hub + `ui:*` frames; every task/runtime/agent mutation in a handler broadcasts **after** the DB call succeeds (see §Human-side WebSocket).

### Human-side WebSocket (`GET /api/ws`, `internal/uiws`)

- **Hook rule**: a handler notifies through `h.Notifier` only after the row is committed, and a notify failure is logged, never returned to the caller. Task mutations call `NotifyTaskUpserted(newTaskResponse(row))`; message inserts call `NotifyTaskMessages(taskID, rows)` with the rows actually returned by `CreateTaskMessages` (`:many` + `RETURNING *`, so `ON CONFLICT DO NOTHING` re-reports push nothing). The sweeper does not build DTOs — it calls `h.NotifyTasksChanged(ctx, ids...)` / `h.NotifyRuntimesChanged(ctx, ids...)`, which re-read the rows and broadcast.
- **Heartbeat throttle**: `notifyRuntimeHeartbeat` pushes `ui:runtime` immediately on status change, otherwise at most once per 30 s; never broadcast on every 5 s heartbeat.
- **Snapshot ordering**: the hub registers a client in `buffering` state under `h.mu`, renders the snapshot, queues it, then flushes the frames broadcast during rendering in order before starting the write pump. The snapshot is therefore always the first frame and no increment is lost or reordered. All reads/writes of `buffering` happen under `h.mu` (an unsynchronised write here was a real review finding). Regression tests: `TestSnapshotPrecedesFramesBroadcastDuringRender`, `TestSnapshotFirstUnderConcurrentBroadcast`.
- **Delivery semantics**: at-most-once, lossy. Per-client `sendBuffer = 64`; a full queue evicts the client (it reconnects → `ui:snapshot` → `ui:subscribe{after_seq}`). `writeWait` 10 s, `pingPeriod` 20 s, `pongWait` 60 s, `maxFrameBytes` 64 KiB. `ui:subscribe` replays `ListTaskMessages(after_seq)` in frames of ≤ 2000 rows.
- **Auth**: `appmw.HumanAuthWS` checks `Authorization: Bearer` first, then the `token` query parameter (browsers cannot set headers on `WebSocket`), and rejects with a plain 401 **before** the upgrade. Empty `HUMAN_TOKEN` disables auth, same as `HumanAuth` — but only reachable on a loopback listener because `config.Load` enforces it (next section).
- **Origin**: `allowLocalOrigin` is the only barrier when no token is configured (cross-site WS handshakes are not subject to CORS). Admit only loopback origins (`127.0.0.1`, `localhost`, `*.localhost`, `[::1]`), `file://` (packaged Electron), and requests with no `Origin` header (CLI/tests). Do not widen it.
- **Upstream frame**: only `ui:subscribe` and `ui:pong` are accepted; every write goes over HTTP. Reuse the `protocol.Message` envelope and the `ui:` prefix; never add a field to a `daemon:*` frame from this code path.

Other conventions worth keeping: request bodies capped (`decodeJSON` 1 MiB, message batches 32 MiB), NUL stripped from every string column, tool `input` truncated to a `{"truncated":true,"preview":…}` JSON object (never cut a JSONB string mid-way), WS heartbeat handler runs with a 5 s timeout, `daemon:task_cancelled` only broadcasts when it lacks a `task_id`.

## Listener exposure (`internal/config/config.go`, since 11-26-server-expose)

Contract — one rule, one knob pair:

```go
// Load(): after the DATABASE_URL check
if !IsLoopbackBind(cfg.BindAddr) && cfg.HumanToken == "" {
    return Config{}, fmt.Errorf("BIND_ADDR %q is not loopback; set HUMAN_TOKEN to expose the server", cfg.BindAddr)
}

// IsLoopbackBind reports whether addr only accepts connections from this machine.
// Bare IP literals only: "127.0.0.1", "127.5.4.3", "::1" → true.
// "" / "0.0.0.0" / "::" / any other IP / hostnames (incl. "localhost") / anything bracketed → false.
func IsLoopbackBind(addr string) bool
```

| `BIND_ADDR` | `HUMAN_TOKEN` | `Load()` |
|---|---|---|
| `127.0.0.1` / `::1` | empty | OK (unauthenticated, loopback only — `main.go` logs `(loopback only)`) |
| `127.0.0.1` / `::1` | set | OK (authenticated) |
| `0.0.0.0` / `::` / LAN or ZeroTier IP / `localhost` / hostname | empty | **error**, exit 1 |
| same | set | OK |

- **Hostnames are deliberately not loopback** (`localhost` included): `net.Listen` resolves them via `/etc/hosts`, which may not point at loopback. README says "use `127.0.0.1` / `::1`, not `localhost`".
- **Brackets are deliberately rejected**: `net.ParseIP("[::1]")` fails, so `[::1]` / `[[::1]]` / `]::1[` → false. `net.Listen` would turn `[::1]` into `[[::1]]:port` (`missing port`) anyway; failing in `Load()` gives a message that names `BIND_ADDR`.
- **Do not "fix" `HumanAuth`/`HumanAuthWS` to be fail-closed on empty token** — desktop dev (`bind_addr=127.0.0.1`, no token) and the integration tests rely on it; the listener rule above is the guard. `DaemonAuth` is separately fail-closed by design.
- Error copy is an English key like `"DATABASE_URL is required"`; the desktop shows its own Chinese reason text.

Runtime sweeper knobs (`cmd/server/runtime_sweeper.go`) — two independent values, do not merge them again:

| env | default | feeds | meaning |
|---|---|---|---|
| `RUNTIME_STALE_SECONDS` | 150 | `MarkRuntimesOffline` + `@stale_secs` in `ReclaimStaleActiveTasks` | heartbeat age after which a runtime is offline; also the "runtime is gone" threshold for zombie reclaim |
| `RUNNING_STALE_SECONDS` | 150 | `ReclaimStaleActiveTasks.RunningStaleSecs` | a `running` task with no heartbeat for this long is a zombie → `failed`, retry allowed |
| `RUNTIME_RECONNECT_GRACE_SECONDS` | 900 | `FailTasksForOfflineRuntimes.ReconnectGraceSecs` | how long an offline runtime's tasks stay alive waiting for it to come back (ZeroTier / WAN blips must not kill work) |

History: the two sweeper calls used to share `RuntimeReconnectGraceSeconds`; a single 150 s value meant "one parameter, opposite requirements" (grace should be wide, zombie detection tight).

Tests that pin this: `internal/config/config_test.go` — `TestIsLoopbackBind` (table incl. bracketed and hostname rows), `TestLoad_BindAddrRequiresToken` (matrix rows via `t.Setenv`), `TestLoad_RunningStaleSeconds` (default / override / invalid). Add a row whenever you widen the matrix.
