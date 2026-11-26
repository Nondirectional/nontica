# Database Guidelines

> Conventions for `pkg/db` (sqlc + pgx/v5) and `pkg/db/migrations` in nontica.
> Derived from Multica's `server/pkg/db` conventions (https://github.com/multica-ai/multica), trimmed to what this MVP actually uses.

---

## Stack

| Piece | Choice | Where |
|---|---|---|
| Database | PostgreSQL 17 (docker compose, port **5433**) | `deploy/docker-compose.yml` |
| Driver | `github.com/jackc/pgx/v5` (`pgxpool`) | `cmd/server/main.go`, `internal/service` |
| Query generator | `sqlc` v1.31, `engine: postgresql`, `sql_package: pgx/v5` | `sqlc.yaml` |
| Migrations | Numbered SQL files, `go:embed`-ded into `cmd/migrate` | `pkg/db/migrations/NNN_*.up.sql` / `.down.sql` |

Generated code lives in `pkg/db/generated/` and is **committed**. Run `make sqlc` after editing anything in `pkg/db/queries/`.

---

## Migrations

- File naming: `NNN_short_name.up.sql` + matching `.down.sql`. `001_init` is the only migration so far.
- `make migrate` / `make migrate-down` wrap `go run ./cmd/migrate`. Applied versions are recorded in `schema_migrations(version, applied_at)`.
- **No foreign keys** between domain tables (inherited from Multica). Relationships are application-level; `ON DELETE CASCADE` is therefore unavailable, so cleanup code must delete children explicitly (`task_message`, `task_supplement` before `task`).
- If you add a `CONCURRENTLY` index it must be the only statement in its migration (it cannot run inside the multi-statement transaction `cmd/migrate` uses).

### sqlc gotchas hit during this task

| Symptom | Cause | Fix |
|---|---|---|
| `@param::type` rejected, error line points at the wrong query | sqlc's parser dislikes cast-after-annotation in some positions | Write `sqlc.arg('x')::uuid`, or cast in a CTE |
| `column "id" is ambiguous` in `INSERT … SELECT … FROM task` | source and target share column names | alias the source (`FROM task parent`) and qualify every column |
| `override: go_type: "[]byte"` → "not a Go basic type" | sqlc wants a slice spec | `{type: "byte", slice: true}` |
| `FOR UPDATE cannot be applied to the nullable side of an outer join` | `LEFT JOIN agent_runtime … FOR UPDATE SKIP LOCKED` | use `NOT EXISTS (…)` anti-join instead |
| `FOR UPDATE SKIP LOCKED` on a subquery that `JOIN`s `agent_runtime` locks the runtime row too | lock propagates to joined tables | keep the locked subquery on `task` only; put agent/runtime checks inside `EXISTS (...)` |

---

## Query conventions

- Every query has a `-- name: X :one|:many|:exec` line and a short comment explaining **why** when the SQL is non-obvious (claim CAS, retry whitelist).
- Nullable columns map to `pgtype.Text` / `pgtype.Timestamptz` / `pgtype.UUID`; always check `.Valid` before `.String` / `.Time`.
- Timestamps round-trip through the daemon as **RFC3339Nano strings**. `dispatched_at` is the claim generation: the server compares it with `= @dispatched_at` (microsecond precision), so the handler validates `Nanoseond()%1000 == 0` before touching the DB (`internal/handler/daemon.go` StartTask).

### State-machine CAS pattern (task table)

```sql
-- claim: lock the runtime's capacity slot, then SKIP LOCKED over the queue
UPDATE task SET status='dispatched', runtime_id=@runtime_id, dispatched_at=now()
WHERE id = (SELECT t.id FROM task t WHERE t.status='queued' AND EXISTS (...) 
            ORDER BY t.priority DESC, t.created_at ASC LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- start: generation CAS; a stale handler cannot overwrite a newer claim
UPDATE task SET status='running', started_at=now()
WHERE id=@id AND status='dispatched' AND runtime_id=@runtime_id AND dispatched_at=@dispatched_at
  AND cancel_requested_at IS NULL;

-- complete: only from running; 0 rows = already terminal (idempotent 200)
UPDATE task SET status='completed', ... WHERE id=@id AND status='running';
-- fail: dispatched OR running
UPDATE task SET status='failed', ... WHERE id=@id AND status IN ('dispatched','running');
```

Rules:
- **Lock order**: `LockRuntimeClaimCapacity` (`pg_advisory_xact_lock(hashtextextended(runtime_id || ':runtime_claim_capacity', 0))`) **before** `ClaimNextTask`, inside the same transaction (`internal/service/task.go` `claimForRuntime`). Never take `agent_runtime` row locks on the claim path.
- **Partial success is committed**: if a batch claim already committed N rows and the (N+1)th fails, return the N rows together with the error. Dropping them would strand `dispatched` tasks no daemon knows about.
- **Retry whitelist** is in Go, not SQL: `retryableFailureReasons = {runtime_offline, runtime_recovery, timeout, provider_network}` **and** `attempt < max_attempts` **and** `cancel_requested_at IS NULL`. The child row is created in the same transaction as the `failed` update (`CreateRetryTask`, `runtime_id = NULL` so any runtime may pick it up).
- Two-phase cancel: humans call `RequestTaskCancel` (sets `cancel_requested_at`, status unchanged); only the daemon's `cancel-ack` moves the row to `cancelled`. `AckTaskCancelled` is idempotent for already-terminal rows (200, not 409) so a late ack never wedges the outbox.

### Orphan recovery (the bug class the reviewer caught)

Three sweepers guard against tasks stuck in `dispatched`/`running` when the daemon that owned them died or never got the claim response:

| Query | Trigger | Condition |
|---|---|---|
| `FailTasksForOfflineRuntimes` | sweeper tick, runtime `offline` | `COALESCE(last_seen_at, updated_at) < now() - reconnect_grace` |
| `ReclaimStaleActiveTasks` | sweeper tick | dispatched > 300 s without start, or running longer than reconnect grace, **and** runtime missing/offline/stale |
| `FailActiveTasksForRuntime` | daemon start, right after `register` (`POST /api/daemon/runtimes/{id}/recover-orphans`) | all `dispatched/running` rows on that runtime → `failed(runtime_recovery)` |

All three feed the same retry path (`Service.RetryFailedTask` + `Notifier.NotifyRetryQueued`).

---

## Tests

- `internal/service/task_test.go` connects to `TEST_DATABASE_URL` or `DATABASE_URL` and **skips** if neither is set. Run with `DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race ./internal/service/`.
- Tests seed their own `agent_runtime` with a unique `daemon_id` (`test-<name>-<timestamp>`) so parallel runs never share rows; assertions filter by `agent_id` for the same reason.
- `go test -race -count=1 ./...` is the gate; the concurrency test (`TestClaimTasksForRuntimes_Concurrent`) is the one that fails if the advisory lock or `SKIP LOCKED` is removed.

## Related

- Design rationale: `.trellis/tasks/11-26-pi-scheduler-mvp/design.md` §2–§3
- Multica reference: `.trellis/tasks/11-26-pi-scheduler-mvp/research/multica-daemon-protocol-2.md` §5, §8
