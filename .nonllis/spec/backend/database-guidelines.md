# Database Guidelines

> Conventions for `pkg/db` (sqlc + pgx/v5) and `pkg/db/migrations` in nontica.
> Derived from Multica's `server/pkg/db` conventions (https://github.com/multica-ai/multica), trimmed to what this MVP actually uses.

---

## Stack

| Piece | Choice | Where |
|---|---|---|
| Database | PostgreSQL 17 (docker compose, port **5433**; prod: `postgres:17-alpine` with no host port, see [Deployment Guidelines](./deployment-guidelines.md)) | `deploy/docker-compose.yml` / `deploy/prod/docker-compose.prod.yml` |
| Driver | `github.com/jackc/pgx/v5` (`pgxpool`) | `cmd/server/main.go`, `internal/service` |
| Query generator | `sqlc` v1.31, `engine: postgresql`, `sql_package: pgx/v5` | `sqlc.yaml` |
| Migrations | Numbered SQL files, `go:embed`-ded into `cmd/migrate` | `pkg/db/migrations/NNN_*.up.sql` / `.down.sql` |

Generated code lives in `pkg/db/generated/` and is **committed**. Run `make sqlc` after editing anything in `pkg/db/queries/`.

---

### `task.context_files` 的 `kind`（since 12-13-conversation-attachments）

- JSONB 里的每个条目是 `{path, content_base64, kind?}`；`kind` 为 `"image"` 表示该条目同时作为多模态图片送给模型，空或 `"file"` 是普通文件。
- **不需要迁移**：老行的 JSON 没有这个键，Go 反序列化零值是 `""`，语义等于普通文件。读路径（`decodeContextFiles` / `contextFileViews`）对 `""` 与 `"file"` 一视同仁；写路径存原值（`omitempty`，所以客户端发 `""` 时键不会落库）。
- handler 只接受 `""` / `"file"` / `"image"`，其他值 400 —— 这张列不接受任意字符串。
- `CreateRetryTask` 用 `INSERT … SELECT parent.context_files` 复制整列，`kind` 随之复制，无需额外处理。
- 新字段进这一列时记住：它是**回显给客户端的视图来源**（`taskContextFileView` 只出 `{path, size, kind}`，内容永不出服务端），所以任何新增字段都要同步 `contextFileViews` 与 `desktop/src/shared/protocol.ts` 的 `TaskContextFileView`。

---
## Migrations

- File naming: `NNN_short_name.up.sql` + matching `.down.sql`. Applied so far: `001_init`, `002_agent_capabilities` (adds `agent.instruction / skills / mcp / mcp_enabled`), `008_workspace_project` (workspace / project two-level entities; see the FK note below), `011_agent_extensions_inherit_pi` (adds `agent.extensions_inherit_pi`; `012_followup_suggestions` (adds `agent.followup_suggestions BOOLEAN NOT NULL DEFAULT false`, and `task.followup_suggestions JSONB` + `task.followup_suggestions_at TIMESTAMPTZ`; NULL vs `[]` on the JSONB column is the distinction "never generated" vs "generated, nothing suggested"), `013_task_archive` (adds `task.archived_at TIMESTAMPTZ` + index `task_archived_idx ON task (workspace_id, archived_at DESC)`; see §Archive layer below), `014_idle_auto_run` (adds `issue.auto_run BOOLEAN NOT NULL DEFAULT false` + `workspace.auto_run_config JSONB NOT NULL DEFAULT '{}'`, and rebuilds `task_source_check` to allow `'auto'` next to api/cli; the down migration **refuses** while any `task.source='auto'` row exists — terminal rows included, the CHECK validates the whole table — with `cannot roll back 014: auto-run tasks exist; delete them first`; see the idle auto-run block in §Issue layer below), `016_issue_cancelled` (since 12-04-row-hover-archive-cancel-button; rebuilds `issue_status_check` — the anonymous column CHECK from `004_issue`, which PG names `{table}_{column}_check`, same rebuild-with-default-name precedent as 014's `task_source_check` — to allow `'cancelled'` next to the four lifecycle values; the down migration first `UPDATE issue SET status='open' WHERE status='cancelled'` then restores the 4-value CHECK, so it never refuses and stays reversible; no queries touched, so no sqlc regen), `019_workspace_tool_model` (adds `workspace.tool_model TEXT` — one `provider/id` utility-model selector per workspace, NULL = unconfigured; behaviour-preserving upgrade, no row rewritten) and `020_conversation_title_state` (adds `conversation.title_state TEXT NOT NULL DEFAULT 'user'` + `conversation_title_state_check`; see §Conversation title provenance below).
- `sqlc.yaml` points `schema` at the **directory** `pkg/db/migrations` (relative path only — sqlc appends it to the config's directory, an absolute path doubles). sqlc v1.31 reads every `*.sql` in order **including the `.down.sql` files**; `DROP COLUMN IF EXISTS` on a column the up file just added parses fine, so keep up/down pairs side by side and never add a down statement sqlc cannot parse (e.g. `DROP TABLE` of a table later files reference).
- `make migrate` / `make migrate-down` wrap `go run ./cmd/migrate`. Applied versions are recorded in `schema_migrations(version, applied_at)`.
- **No foreign keys** between domain tables (inherited from Multica). Relationships are application-level; `ON DELETE CASCADE` is therefore unavailable, so cleanup code must delete children explicitly (`task_message`, `task_supplement` before `task`).
  - **Since `11-29-workspace-project` this is no longer absolute: the ownership tree now uses real FKs with `ON DELETE CASCADE`.** Migration `008` introduces `workspace` and `project` tables and adds FK-bearing columns: `project.workspace_id → workspace`, `agent.workspace_id → workspace`, `task.project_id → project`, `task.workspace_id → workspace`, `issue.project_id → project`, `issue.workspace_id → workspace` — all `NOT NULL REFERENCES … ON DELETE CASCADE`, so deleting a workspace / project removes its whole subtree including `task_message` / `task_supplement` — the child rows got their own `task_message_task_fkey` / `task_supplement_task_fkey` (`task_id REFERENCES task(id) ON DELETE CASCADE`, added in 008 after the orphan probes proved the pre-008 schema let transcripts outlive their task; no more explicit child deletes on these paths; `CountActiveTasksByWorkspace` / `CountActiveTasksByProject` gate the delete with 409 first). `task.agent_id` and `project.default_agent_id` **still have no FK** (original convention preserved: historical rows survive agent deletion; `DeleteAgent` clears `project.default_agent_id` via `ClearDefaultAgent` in the same transaction instead). Consistency beyond the FKs is enforced by three BEFORE triggers (001-style CHECK cannot span tables): `task_project_workspace_check` / `issue_project_workspace_check` (row's `workspace_id` must equal the project's) and `project_default_agent_check` (a non-NULL `default_agent_id` must belong to the same workspace). `agent_system_key_key` is replaced by the partial unique index `agent_workspace_system_key ON agent (workspace_id, system_key) WHERE system_key IS NOT NULL` (Nino is per-workspace). Migration 008's `TRUNCATE` of all domain tables is the deliberate no-data-migration cut (PRD W5, test data only). Gotchas learned in 008's down migration: drop order is triggers → indexes → FK columns → tables (`BEFORE … UPDATE OF <col>` makes a trigger depend on the column, so dropping the column under a live trigger fails with `2BP01`, same for indexes), and `TRUNCATE` parses fine in sqlc v1.31 (schema dir includes it before any FK exists).
- If you add a `CONCURRENTLY` index it must be the only statement in its migration (it cannot run inside the multi-statement transaction `cmd/migrate` uses).

### sqlc gotchas hit during this task

| Symptom | Cause | Fix |
|---|---|---|
| `@param::type` rejected, error line points at the wrong query | sqlc's parser dislikes cast-after-annotation in some positions | Write `sqlc.arg('x')::uuid`, or cast in a CTE |
| `column "id" is ambiguous` in `INSERT … SELECT … FROM task` | source and target share column names | alias the source (`FROM task parent`) and qualify every column |
| `override: go_type: "[]byte"` → "not a Go basic type" | sqlc wants a slice spec | `{type: "byte", slice: true}` |
| `FOR UPDATE cannot be applied to the nullable side of an outer join` | `LEFT JOIN agent_runtime … FOR UPDATE SKIP LOCKED` | use `NOT EXISTS (…)` anti-join instead |
| `FOR UPDATE SKIP LOCKED` on a subquery that `JOIN`s `agent_runtime` locks the runtime row too | lock propagates to joined tables | keep the locked subquery on `task` only; put agent/runtime checks inside `EXISTS (...)` |
| `sqlc.yaml` `schema` as an absolute path → "file not found" at a doubled path | sqlc joins `schema` onto the `sqlc.yaml` directory | use the relative `pkg/db/migrations` |
| optional-cursor SQL `($2 IS NULL OR col < $2)` → runtime `could not determine data type of parameter $2` (SQLSTATE 42P08), handler logs and answers 500 | an untyped `@param` used twice: Postgres cannot infer the parameter's type through the `IS NULL` coercion, and pgx sends it with an unknown OID | write `sqlc.narg('after_seq')::int4` so the parameter is typed once; sqlc then generates a `pgtype` field (`pgtype.Int4`) the caller fills with `{Int32: n, Valid: true}` (12-08, `ListTaskMessagesDesc`) |
| an upsert keyed on a **nullable** column inserts a new row on every call | `PRIMARY KEY` implies `NOT NULL`, and a plain `UNIQUE` index treats NULLs as *distinct*, so `ON CONFLICT` never matches the row with the NULL key | declare the key as `CREATE UNIQUE INDEX … ON t (a, b, nullable_col, c) NULLS NOT DISTINCT` (PostgreSQL 15+) with **no** `PRIMARY KEY`; `ON CONFLICT (a, b, nullable_col, c)` infers that index and rewrites the row. Read it back with `nullable_col IS NOT DISTINCT FROM sqlc.narg('x')::uuid`. Verify with `count(*)` per key shape, not only with the returned row (12-13, `runtime_commands`) |

---

## Query conventions

### Conversation title provenance (since 12-11-conversation-title-tool-model)

`conversation.title_state` is the who-may-write state machine behind the workspace tool model:

| value | written by | meaning |
|---|---|---|
| `user` | `CreateConversation` with a title, `UpdateConversationTitle` (rename) | a human owns the title; the model path can never touch it |
| `pending` | `SetConversationPendingTitle` (first send, `conv.Title == ""` under `FOR UPDATE`) | the first-line `autoTitle` fallback is stored, a model title may still replace it |
| `auto` | `SetConversationGeneratedTitle` | a model title was stored; never regenerated |

- The **only** protection against overwriting a human rename is the conditional UPDATE:
  `UPDATE conversation SET title=@title, title_state='auto' … WHERE id=@id AND title_state='pending' RETURNING *`.
  Zero rows (rename raced ahead, or already generated) is answered **409** by the daemon endpoint and the
  daemon drops the run — never retry, never write unconditionally.
- `UpdateConversationTitle` sets `title_state='user'` in the same statement; do not add a second UPDATE for it.
- Claim-time candidates are batched (`buildClaimedTasks`, `internal/handler/daemon.go`): one
  `ListConversationsTitlePending` (ids of claimed conversation turns) + one `ListFirstTaskIDsByConversation`
  (`DISTINCT ON (conversation_id) … ORDER BY conversation_id, created_at, id`) + a lazy per-workspace
  `GetWorkspace` for the tool model. Only `title_state='pending' AND firstTaskID == task.ID AND tool_model <> ''`
  puts `ClaimedTask.ToolModel` / `ConversationNeedsTitle` on the wire, so a **second** turn can never re-trigger
  a generation and an unconfigured workspace costs zero queries.
- Pre-12-11 rows default to `'user'`: history is never rewritten and can never be overwritten. The 020 down
  migration drops the CHECK **before** the column (dropping a column a CHECK depends on fails).

### Partial update with "clear" semantics (PATCH endpoints)

`COALESCE(sqlc.narg('col'), col)` implements "absent → keep" but **cannot express "set to NULL"**: a NULL parameter is indistinguishable from "not sent". Any PATCH whose contract says `""` clears the field needs an explicit flag per clearable column.

```sql
-- name: UpdateAgent :one
UPDATE agent
SET name = COALESCE(sqlc.narg('name'), name),                              -- NOT NULL, never cleared
    model = CASE WHEN sqlc.arg('clear_model')::boolean THEN NULL ELSE COALESCE(sqlc.narg('model'), model) END,
    runtime_id = CASE WHEN sqlc.arg('unset_runtime')::boolean THEN NULL ELSE COALESCE(sqlc.narg('runtime_id'), runtime_id) END,
    ...
```

Handler mapping (`internal/handler/agent.go` `updateAgentParams`): request fields are **pointers**; `nil` → zero `pgtype` value (keep), `""` → raise the `Clear*` / `Unset*` bool and leave the value invalid, anything else → valid value. Use the `nullableText(s, &params.ClearX)` helper rather than hand-writing the three branches. The runtime existence check runs only when `params.RuntimeID.Valid && !params.UnsetRuntime`.
For `skills`, `UpdateAgent` uses `CASE WHEN sqlc.arg('set_skills')::boolean THEN sqlc.narg('skills')::jsonb ELSE skills END`. An empty array clears the list. Omitting the field preserves it. Store `[]` for an empty list so the desktop always receives an array.

Since 12-17-agent-inheritance the MCP columns remain for compatibility. New Agents (including Nino) store `mcp=[]` and three true flags. Never set `SetMcp` on PATCH, even when an old client supplies `mcp: []`. Historical data stays in the database. Project the fixed [Pi inheritance policy](quality-guidelines.md#agent-skills-and-pi-inheritance-12-17-agent-inheritance) on every read and dispatch.

The regression this prevents was real: the first cut mapped `runtime_id: ""` to a NULL `pgtype.UUID`, the COALESCE swallowed it, and the API silently ignored the unbind. `TestUpdateAgentNotifiesAgentUpserted` step 4 asserts the **column** (`row.RuntimeID.Valid == false`), not just the 200 — a status-only test would have passed the bug.

**Second shape of the same bug — the early `return` in the params builder (since 12-08-agent-project-binding).** `updateAgentParams` (`internal/handler/agent.go`) is a straight-line walk over the pointer fields; a `""` branch that does `params.UnsetX = true; return params, nil` **drops every flag that a later branch would have raised from the same body**. The `runtime_id: ""` branch carried that `return` since 11-28 and was harmless only because runtime happened to be the *last* branch; the moment `project_id` (`agent.project_id`, migration 017) was appended after it, `{"runtime_id":"","project_id":""}` unbound the runtime and silently kept the project (200, column unchanged). Rule: **a clear / unset branch sets its flag and falls through — never `return` from the middle of the builder**; the only returns are validation errors. Test shape that pins it: `TestAgentProjectBinding` binds runtime + project, PATCHes both `""` in one body and reads **both** columns (`row.ProjectID.Valid || row.RuntimeID.Valid → Fatal`). Related as-built contract: JSON `null` on a `*string` PATCH field decodes to nil = "key absent" = **unchanged** (same as `runtime_id`); `""` is the only spelling that clears. Documented that way in README / PRD — do not "fix" it to unbind without a `json.RawMessage` redesign.

- Every query has a `-- name: X :one|:many|:exec` line and a short comment explaining **why** when the SQL is non-obvious (claim CAS, retry whitelist).
- Nullable columns map to `pgtype.Text` / `pgtype.Timestamptz` / `pgtype.UUID`; always check `.Valid` before `.String` / `.Time`.
- Timestamps round-trip through the daemon as **RFC3339Nano strings**. `dispatched_at` is the claim generation: the server compares it with `= @dispatched_at` (microsecond precision), so the handler validates `Nanoseond()%1000 == 0` before touching the DB (`internal/handler/daemon.go` StartTask).

### Skill catalogs and dispatch

Apply `025_codex_assist` before upgrading the server, then upgrade daemons and clients. Rollback rejects existing Codex tool selectors and skill inputs, including terminal tasks. Preserve the schema when disabling Codex.

- Resolve the workspace through the Agent. For history use the session's provider and original or bound runtime. Issues retain their creation cwd. A conversation uses the current project root or the workspace directory. Never take a probe cwd from the UI.
- Reserve each (runtime, Agent, nullable project, cwd) with `BeginCommandProbe` before notifying. `FinishCommandProbe` requires the exact tuple and latest probe ID, stamps server time and consumes the ID. Publish only successful writes. Keep the last ready catalog while refreshing. A placeholder reads as `null`, a completed empty probe as `commands: []`. A legacy Pi report cannot overwrite a correlated row. Filter by the joined runtime's provider.
- Attach `codex_skill` and `target_runtime_id` inside the new message/comment transaction, after the session trigger. A mismatch rolls back both writes. A skill requires `codex-skills-v1` in addition to session support. Retries retain the skill and machine.
- A queued skill can pin a machine before the first claim binds the session. Check later overrides against that machine. Only ordinary siblings wait for queued skills in the same generation. Two skills can coexist if orphan recovery and a new comment interleave. Blocking both would deadlock the queue. Preserve the normal single-active-run check. See `TestCodexCatalogAndSkillDispatch`.

### Task routing

- Validate explicit overrides in the write transaction after the trigger fixes the session owner. A coalesced queued comment needs the same check as a new queued run. Roll back both comment and prompt edits on rejection. Existing Pi glob support remains.
- Claim checks the selected Codex model and effort on the same machine. Normalize legacy effort whitespace and case as the adapter does. For inherited models, use that machine’s designated default if known. Without an acknowledged catalog, stop dispatch. See `TestClientEngineSelection` and `TestCoalescedOverrideChecksCurrentCatalog`.

Migration `023_task_provider` defaults existing rows to Pi. Apply it before upgrading the server.
Keep the routing-aware server when disabling Codex. The down migration refuses any Codex Agent,
runtime or task, including terminal history.

Apply `024_execution_session` before deploying the session-aware server. Keep it when disabling
Codex. The down migration refuses to discard Codex sessions or saved engine settings.

- Only Nino can change engines. Lock the Agent for a PATCH. On a switch, omitted selectors and
  runtime binding come from the destination's `agent_engine_config`, or start empty. Explicit
  fields override saved values. The trigger remembers the outgoing configuration.
- Snapshot one owner per conversation at creation and per (Issue, Agent) at first enqueue.
  The task insert trigger freezes provider, model, thinking level, target runtime and generation.
  Explicit model and thinking overrides apply to that task. NULL uses the engine default.
  Retries copy the snapshot. Never resolve a blank selector against a later Nino configuration.
- Keep `bound_runtime_id` (configured binding) separate from `runtime_id` (actual machine).
  Backfill ownership only from started tasks with matching runtime evidence. The session lock,
  generation check and first binding belong to the claim transaction. A busy Issue must never
  make a claimant wait while holding its task lock. Use `TryLockClaimIssue` before binding,
  roll back on contention and poll again. Lock the parent before the task and session on
  comment, completion and failure paths. Lock the parent before writing a context sample.
  See `TestIssueSteerAndTerminalLockOrder` and `TestIssueCommentSerializesClaimAndFirstSample`.

```go
// Wrong after a Nino switch. This can send the wake-up to another engine.
h.notifyTaskQueued(ctx, uuidString(agent.RuntimeID), uuidString(task.ID))
// Correct. Wake the target from the enqueue snapshot.
h.notifyTaskQueued(ctx, uuidString(task.TargetRuntimeID), uuidString(task.ID))
```

- Require `t.provider = r.provider` even for an unbound Agent. Preserve binding, freshness,
  capacity, issue serialization and claim generation checks. Codex requires a nonblank catalog
  ID, matching the frozen task model if specified. Re-registration clears the Codex catalog.
- Resolve the effective Issue session inside the transaction. Recheck the inserted
  task before committing. Follow [unattended admission](#unattended-issue-admission)
  for Codex `auto`. Require `codex-sessions-v1` in the current
  claim for conversations and Issues. Validate the source and session again in the daemon.
  Coalesce or steer only compatible manual tasks of the same engine and generation.
  Reject a lost session with HTTP 409 even when a queued sibling still exists.
- Before any Run MCP mutation commits, use `commitWorkspaceWrite`. Acquire
  `LockRunMCPAuthority` on the source task, session and runtime, then use a fresh
  READ COMMITTED statement to recheck `GetRunMCPScope` including wall clock freshness.
  Roll back on cancellation, terminal state, stale identity, changed source or lost
  ownership. Notify only after commit. A check before waiting on target locks is insufficient.
- For Issue-to-Issue dispatch, lock the pair in UUID order with `LockRunMCPIssuePair`
  before inserting a comment. Otherwise the source task FK takes a key-share lock
  while a reciprocal dispatch waits for its target task. Preserve `source_task_id`
  when inserting the first member comment, including a later description PATCH.
- Use `CreateCodexSupplement` to lock the running task before insert. A terminal race returns
  no row and HTTP 409. On claim, `delivered_at` marks the claim and prevents another delivery.
  Codex keeps `status='pending'` until a daemon acknowledgement sets delivered or rejected.
  Allow the acknowledgement only while claimed and pending. Reject remaining pending rows on
  completion, failure, cancellation and orphan recovery. A late acknowledgement cannot undo a
  rejection. Pi still marks rows delivered on claim and may update the status on acknowledgement.
- Test both directions with unbound Agents and higher priority on the wrong engine.
  Test a default-model change between claim and response, including an original NULL.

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

### No foreign key from task to agent — gate deletes on active tasks (since 11-28-agent-delete)

`task.agent_id` deliberately has **no FK** to `agent`: historical tasks must survive agent changes and the claim path only needs the id. The cost is that nothing at the DB level stops an agent row from disappearing while tasks still point at it, and `ClaimNextTask`'s `EXISTS (... FROM agent a ...)` means such tasks would sit `queued` forever — never claimed, never failed, invisible to every sweeper (the runtime is still online).

So `DELETE /api/agents/{id}` (`Handler.DeleteAgent`) is a guarded path, not a bare delete:

1. `GetAgent` → 404 when missing.
2. `system_key IS NOT NULL` → 409 `workspace agent cannot be deleted` (since 11-29-workspace-default-agent; was `name == 'default'`). `resolveAgent` creates the workspace agent on demand for requests without `agent_id`, so deleting it would just resurrect it.

### Workspace agent identity: `agent.system_key` (since 11-29-workspace-default-agent)

- `agent.system_key TEXT NULL` (migration `007`) is the **identity** of a server-owned agent; user agents are NULL. Since migration `008` the uniqueness scope is per workspace: partial unique index `agent_workspace_system_key ON agent (workspace_id, system_key) WHERE system_key IS NOT NULL` (the global `agent_system_key_key` is dropped), so each workspace has at most one row per key. It is an index, not an FK, so the no-FK convention holds. The only key today is `'nino'` (constants `NinoSystemKey` / `NinoName` / `NinoInstruction` in `internal/handler/nino.go`); the display name and instruction are **user-editable defaults**, identity follows the key, never the name (an upgraded row may still be called `default`).
- Migration 007 backfilled the oldest `name='default'` row (and only when no `nino` existed yet) so old installs keep their agent id; the UPDATE runs **before** the unique index is created.
- `GetAgentBySystemKey(workspace_id, system_key)` replaces the former `GetAgentByName` (deleted — never resolve a system agent by name); per-workspace since 008. `ListAgents(workspace_id)` orders `(system_key IS NULL), created_at DESC`, so the workspace agent is always first.
- `ensureNino` (`Handler.ensureNino`, `nino.go`) is the one lazy-create path: read by key → INSERT from the constants → on `23505` re-read the winner. `resolveAgent` (no `agent_id` on `POST /api/tasks` / the comment-dispatch run creator behind `POST /api/issues/{id}/comments`) and `POST /api/agents/nino` both go through it; the lazy path does **not** broadcast, the bootstrap endpoint broadcasts `ui:agent` only when it created the row.
3. `CountActiveTasksByAgent` (`status IN ('queued','dispatched','running')`) > 0 → 409 with the count. Terminal tasks (`completed` / `failed` / `cancelled`) do not block.
4. Since `11-29-agent-chat`: `CountActiveConversationsByAgent` (`archived_at IS NULL`) > 0 → 409 `agent has N conversation(s); archive them first`. A conversation's agent is fixed for its whole life (PRD D2), so an unarchived conversation is as blocking as an active task; archived conversations keep the bare `agent_id` for display.
5. Only then `DeleteAgent` + `Notifier.NotifyAgentDeleted(id)` → `ui:agent_deleted`.

Callers that read the agent row by task (`NotifyRetryQueued`, `ClaimTasks`'s retry branch) already tolerate `pgx.ErrNoRows`; keep that invariant when adding new `GetAgent` call sites. There is no `--force`: the only correct resolution for an agent with active tasks is to cancel them first.

### Issue layer: derived status, no FK, detach-on-delete (since 11-28-issue-layer)
- Deleting an issue detaches its runs in the same tx and **re-broadcasts each detached task**
  (`notifyTaskUpserted` with `IssueID` cleared) *before* `ui:issue_deleted`. Do not use
  `NotifyTasksChanged` here: it is gated on `UIHub` (nil in tests, bound only on the live
  server) and would silently drop the push.
- `PATCH default_agent_id`: `""` → `UnsetDefaultAgent`, otherwise must resolve to an existing
  agent (400 otherwise). Same three-state rule as `clear_model` on agents.

`issue` is a human-facing request (`open → in_progress → in_review → done`); every `task` created under it is one *run* (`task.issue_id`, plain `UUID` column, **no FK** — same rule as `task.agent_id`; `004_issue`). The issue status is **derived on the server, never sent by the agent path**:

| trigger | transition | where |
|---|---|---|
| a run is claimed (queued → dispatched) | `open → in_progress` and, since 12-03-issue-as-thread, **`in_review → in_progress`** (CAS on `status IN ('open','in_review')`, one row per `from`) | `claimForRuntime` tx, `internal/service/issue.go advanceIssueOnStart` |
| a run reaches a terminal state and **no** active run remains and the latest terminal run is `completed` | `in_progress → in_review` (CAS) | `Service.CompleteIssueRun` tx (complete, since 12-03) / `FailTaskWithRetry` tx (fail) / `Service.AdvanceIssueForTask` (cancel-ack / queued-cancel / orphan recovery / sweeper) |
| latest terminal run is `failed` / `cancelled` and **no** active run remains | `in_progress → open` (CAS, since 12-03-issue-as-thread — replaced the 11-28 "stays `in_progress`" rule) | same |
| issue already `in_review` / `done` | never touched by the automated path | — |
| human `PATCH {status}` | `in_progress → open` when `CountActiveRuns == 0` (else 409 `issue has active runs`), `in_review → done|open`, `done → open`; since 12-04 also `open|in_progress|in_review → cancelled` and `cancelled → open` — the `cancelled` gate is **unconditional on `to`, whatever the `from`**: one `CountActiveRuns` query after `CanTransitionIssue` covers every “cancelled with an active run” combination (`Handler.UpdateIssue`); anything else 409 | `Handler.UpdateIssue` via `service.CanTransitionIssue` |

Every automated transition that updates a row (`UpdateIssueStatusIfCurrent` → `:execrows` > 0) also inserts a `system` / `status_change` comment (`InsertIssueStatusChange`, body `"<from> → <to>"`) **in the same tx** (`transitionIssueStatus`), so the timeline explains every status move. `InsertIssueStatusChange` writes `created_at = clock_timestamp()` explicitly: inside one tx `now()` is frozen at tx start, and the list query's `created_at ASC, id ASC` tie-break (random uuid) would otherwise sort the status_change *before* the `run_result` it follows.

**`cancelled` — the human terminal (since 12-04-row-hover-archive-cancel-button, `016_issue_cancelled`):** a fifth status outside the linear lifecycle. Only humans reach it (`PATCH {status:'cancelled'}` from `open`/`in_progress`/`in_review`; `done → cancelled` rejected — done is a verdict, not a queue) and only humans leave it (`cancelled → open`, the single way out). The automated path never touches it structurally: claim CAS advances only `IN ('open','in_review')`, terminal advances write `in_review`/`open` only, so `UpdateIssueStatusIfCurrent` CAS is a no-op on a cancelled row without any new guard; `ListOpenAutoRunIssues` selects `status='open'` so a cancelled issue is never picked up by idle auto-run. The 409 gate: `to == cancelled` → `CountActiveRuns > 0` → 409 `issue has active runs`, checked after `CanTransitionIssue` and **unconditional on `from`** (one query covers every combination); humans cancel or wait out the runs first. Human PATCHes write status via the plain sqlc `UpdateIssue` — they do **not** go through `transitionIssueStatus` and therefore never insert a `status_change` comment, same as the pre-existing `in_progress → open` re-queue: the timeline records run events, not human status moves. `?status=cancelled` list filter works via `validIssueStatuses`; CLI help texts mention it (`cmd/nontica/issue.go`), a `cancel` subcommand is out of scope. Tests: `internal/service/issue_transition_test.go` `TestCanTransitionIssue_Cancelled` (3 sources → cancelled ✓, done → cancelled ✗, cancelled → open ✓, cancelled → done/in_progress/in_review/self ✗) and `internal/handler/issue_test.go` `TestIssueCancelAndReopen` (open→cancelled 200 + re-open round-trip; in_progress with an active run → 409 asserting body `issue has active runs`; in_review→cancelled 200; done→cancelled 409; `?status=cancelled` filter).
- `UPDATE … WHERE id=@id AND status=@current` (`UpdateIssueStatusIfCurrent`, `:execrows`) is the only write the automated path uses, so concurrent terminal events (a retry child queued in the same tx as the parent's `failed`) cannot double-advance. `CountActiveRuns` (`queued|dispatched|running`) gates the terminal transition: a retry child keeps the issue `in_progress`.
- **Always run the terminal advance in the same transaction as the task transition when there is one** (`claimForRuntime`, `FailTaskWithRetry`, and since 12-03 `CompleteIssueRun`, which also writes the `run_result` comment and the session ref); handlers that do a single-statement transition (`AckTaskCancelled`, `CancelQueuedTask`, `FailActiveTasksForRuntime` + `RetryFailedTask`) go through `Handler.advanceIssueAndNotify`, which calls `AppendRunCommentForTask` (idempotent via the unique index) and then `Service.AdvanceIssueForTask`. A missed call site means an issue stuck in `in_progress` **and a terminal run without a comment** — grep for `CompleteTask` , `AckTaskCancelled` , `CancelQueuedTask` , `MarkTaskCancelled` when touching terminal paths.
- `DELETE /api/issues/{id}`: `CountActiveRuns > 0` → 409; otherwise one tx: `DetachTasksFromIssue` (`issue_id = NULL`) then `DeleteIssue`. Runs are never deleted with their issue.
- `issue.context_files` is `NOT NULL`; `encodeContextFiles` returns `nil` for an empty list, so wrap it in `nonNilJSONB` (→ `[]`) on every insert. The `task.context_files` column is nullable and keeps the old behaviour.
- `description` **is** the first member comment (since 12-03-issue-as-thread; replaced decision D4): `CreateIssue` inserts it as `type='comment', dispatch='none'` in the same tx, `UpdateIssue` keeps it in sync via `syncFirstComment` (insert when missing / `UpdateIssueCommentBody` when changed, both re-broadcast `ui:comment`), and the idle auto-run's prompt is that comment's body (a pre-12-03 issue without one gets it synthesised as `title + "\n\n" + description` on the first tick). A run inherits `cwd` / `default_agent_id` / `context_files` from the issue when the request field is empty; `context_files` on the run **replaces** (does not merge with) the issue's.
- sqlc: `to` / `from` are reserved words — name the CAS params `sqlc.arg('new_status')` / `sqlc.arg('current_status')`.

**Issue thread (since 12-03-issue-as-thread):** an issue is a topic; members, agents and the system all write to one timeline, and a member comment **is** the way to start a run.

- Table `issue_comment` (`015_issue_thread`): `issue_id … ON DELETE CASCADE` (a hard `DELETE /issues/{id}` drops the thread with it; no archive — same as issue), `author_type member|agent|system`, `type comment|status_change|run_result|run_error|run_cancelled`, `body TEXT NOT NULL`, `agent_id UUID NULL` (**no FK** — the agent whose run produced / was addressed by it; kept after `DeleteAgent`), `source_task_id UUID NULL REFERENCES task(id) ON DELETE SET NULL` (the run that produced a `run_*` comment; deleting the task nulls the pointer, the comment survives), `trigger_task_id UUID NULL REFERENCES task(id) ON DELETE SET NULL` (the run a member comment started / steered / coalesced into), `dispatch none|queued|steered|coalesced` (member comments only), `parent_id UUID NULL REFERENCES issue_comment ON DELETE SET NULL` (a `run_*` comment hangs off the member comment that triggered its run; **not** a thread tree — no reply-to-reply). Unique partial index `issue_comment_one_result_per_task ON (source_task_id) WHERE type IN ('run_result','run_error','run_cancelled')` is the idempotency key for terminal comments: `service.insertRunComment` turns `23505` into `inserted=false`, so the in-tx insert (`CompleteIssueRun` / `FailTaskWithRetry`) and the fallback in `advanceIssueAndNotify → AppendRunCommentForTask` never double-post. `run_result` is `author_type='agent'` with body = the run's text output (`（run <id8> 完成，无文本输出）` when empty); `run_error` / `run_cancelled` are `system` (`错误: …\n原因: <failure_reason>` + `（将重试 #n）` when a retry child was queued; `（run 已取消）` + `\n\n已产出：\n<output>` when the cancel-ack carried partial output). A retry child has its own `source_task_id` → its own terminal comment; `CreateRetryTask` copies `trigger_comment_id` and `coalesced_comment_ids` so the chain stays attached to the member comment.
- `issue.session_ref JSONB NOT NULL DEFAULT '{}'` is a map `agent_id → pi session file base name`, written (`SetIssueSessionRef`, `jsonb_set`) by every terminal report that carries `session_file` (`TaskCompleteRequest` / `TaskFailRequest` / `TaskCancelAckRequest`); `service.SessionFileName` is the single trust boundary — `filepath.Base`, rejecting `""` / `.` / `..` and read in `buildClaimedTasks` into `ClaimedTask.IssueSessionPath` for the **same (issue, agent)**. The daemon resumes that file first and retries once with a fresh `issue-<issue>-<agent>-<task>.jsonl` when `Execute` errors (§ session degrade in quality-guidelines).
- **(issue, agent) serialisation** is enforced at claim time in `ClaimNextTask`: `NOT EXISTS (sibling with same issue_id AND agent_id AND status IN ('dispatched','running'))`. Different agents on one issue run in parallel; a retry child is not starved because its parent is already terminal. Two members commenting at once is serialised by `GetIssueForUpdate` in `CreateComment`, not by this predicate.
- **Three-way dispatch** (`Handler.dispatchComment`, design §2.2) — after `ListActiveRunsByIssueAgent(issue, agent)` (queued / dispatched / running, oldest first): runs with `source='auto'` are skipped **in every state** (an unattended auto run never absorbs, steers or otherwise joins a human comment — it was told nobody can answer; the new run queues behind it via the claim guard); then the oldest **`queued`** run of that agent → `AppendCoalescedComment` (`UPDATE task SET prompt = prompt || @addition, coalesced_comment_ids = array_append(…) WHERE id=@task_id AND status='queued'` — the CAS; `@addition` = `"\n\n---\n[追加评论 <created_at RFC3339>]\n<body>"` so the agent can tell the rounds apart; `pgx.ErrNoRows` means it was claimed in between → fall through to a new run) → `dispatch='coalesced'`; the oldest **`running`** run → `CreateSupplement` (the daemon's supplement poll delivers it) → `dispatch='steered'`; a **`dispatched`** run (pi not up yet, nothing polls supplements) or nothing → `CreateTask{source='api', prompt=<body>, trigger_comment_id=<comment>}` → `dispatch='queued'`. `/note` prefix (followed by space or end) or `notify:false` → no dispatch. The response carries `run` (the started / steered / coalesced task) and, **after commit**, the handler broadcasts `ui:comment` then `ui:task` (`notifyTaskQueued` / `notifyTaskUpserted`) and `NotifyTaskSupplement` for a steer — never before `Commit`.
- `POST /issues/{id}/runs` is a **404 tombstone** (message points at `/comments`); the route stays registered so stale clients get the migration hint and the CORS preflight still matches. `GET /issues/{id}` embeds `comments[]` (asc, `maxCommentLimit = 1000`) and `runs[]` carries `trigger_comment_id` / `coalesced_comment_ids`; `GET /issues/{id}/comments?limit=` (`defaultCommentLimit = 200`) is the paged form.

**Idle auto-run (since 12-02-idle-auto-run):** `issue.auto_run` (boolean opt-in; `PATCH …/issues/{id}` and `POST …/issues` accept `auto_run`, CLI `issue update --auto-run|--no-auto-run`) marks an issue eligible for the idle auto-run scheduler. The per-workspace schedule lives in `workspace.auto_run_config` JSONB, shape `{enabled, timezone, max_in_flight, busy: [{days: ISO 1..7, start, end}]}` — validated server-side in `internal/service/autorun.go ValidateAutoRunConfig` (400 with a readable message: unknown keys rejected, `max_in_flight` 1–10 with absent key defaulting to `defaultAutoRunMaxInFlight = 2`, timezone must parse, busy windows strict `HH:MM`; `{}` = disabled, matching the column default). `UpdateWorkspace` stores it with the `CASE WHEN sqlc.arg('set_auto_run_config')::boolean THEN sqlc.narg('auto_run_config')::jsonb ELSE auto_run_config END` pattern (`pkg/db/queries/workspace.sql`) — **key present = whole replace**, same pointer-rule family as `agent.skills`; the response round-trips the stored JSON byte-for-byte as `json.RawMessage` (`internal/handler/workspace.go`). The scheduler's dedup is the enqueue tx itself: `enqueueIssueRun` with `issueRunParams.AdvanceIssue` moves the issue `open → in_progress` via `UpdateIssueStatusIfCurrent` (CAS on `status='open'`) inside the same transaction that inserts the task (`internal/handler/issue.go`) — *before* the run is ever claimed, so `ListOpenAutoRunIssues` (`status='open' AND auto_run`, no LIMIT, `ORDER BY created_at ASC`, `pkg/db/queries/issue.sql`) cannot pick the issue again on the next tick; the claim-time `advanceIssueOnStart` CAS is then a silent no-op (0 rows). After commit the handler broadcasts `ui:task` (`notifyTaskQueued` + `notifyTaskUpserted`) **and** `ui:issue` (`notifyIssueChanged`). A cancelled last run reopens an in-progress Issue once no active runs remain. `CountActiveAutoRunTasks` (`pkg/db/queries/task.sql`) = `source='auto'` in `queued/dispatched/running` per workspace — the scheduler's `max_in_flight` budget; `CreateRetryTask` copies `parent.source`, so a retried auto run still counts toward it.

### Unattended Issue admission

- Lock the Issue first. For delegation, lock both Issues in UUID order. Recheck opt-in, eligibility and active tasks. Call `service.AdmitAutoRun` within the insert transaction for ticks, delegation and retries. Lock the workspace with `LockAutoRunBudget` (`FOR NO KEY UPDATE`), read the clock after waiting, then count active automatic tasks in a fresh READ COMMITTED statement. A tick snapshot alone allows two different Issues to take the final slot.
- Migration 026 defaults `agent_runtime.codex_auto` to false. Refresh it on each registration. Require the executor, sessions and `codex-auto-v1` capabilities at claim. Codex auto is limited to Issues without skills. A known capable owner can wait offline. An unbound task needs an online compatible model. Never let a later manual comment claim the session first on a manual-only machine. Cover both enqueue orders in `autorun_codex_test.go` and `codex_assist_test.go`.
- Keep source, generation, owner and submitted state across retry and orphan recovery. Only one retry child may exist. Refuse replay of a submitted Codex turn. On a failed or cancelled automatic Codex task without a child, call `PauseExhaustedAutoRun` when reconciling the Issue. Otherwise reopening it lets a later tick bypass the retry limit. Only an explicit opt-in should restart automatic scheduling. Drain active automatic Codex tasks before downgrading 026.

### Conversation layer: a remembered task sequence inside a project (since 11-29-agent-chat)

`conversation` (`009_conversation`) is not a runtime entity: every chat message is one ordinary `task` (`source = 'api'`) whose `conversation_id` links it to the conversation, and the daemon derives the pi session file from that id (`~/.nontica/pi-sessions/conversation-<id>.jsonl`), so a new pi process per turn still resumes the same context. Shape: `workspace_id` / `project_id` are `NOT NULL … ON DELETE CASCADE` (same ownership tree as task / issue), `agent_id UUID NOT NULL` has **no FK** (like `task.agent_id`; `DeleteAgent` gates on `CountActiveConversationsByAgent`), `archived_at TIMESTAMPTZ NULL` is the soft delete (PRD D11: delete = archive, transcripts stay readable). `task.conversation_id UUID NULL REFERENCES conversation(id) ON DELETE SET NULL` + `idx_task_conversation (conversation_id, created_at)`; `CreateRetryTask` copies it so a retried turn lands on the same session file. Two BEFORE triggers follow the 008 convention: `conversation_project_workspace_check` (project must be in the conversation's workspace) and `task_conversation_project_check` (a task may only join a conversation of its own project — the daemon trusts `task.cwd` / `conversation_id`, a mismatch would run one project's chat in another directory). **Since migration 010 (`11-30-projectless-conversation`) both `conversation.project_id` and `task.project_id` are nullable** and all three cross-table triggers pass a NULL project through (`task_project_workspace_check` / `assert_conversation_project_workspace` return early on `NEW.project_id IS NULL`; `assert_task_conversation_project` accepts "equal or both NULL" and still rejects a NULL/non-NULL mix). A NULL `task.project_id` is only ever written for the turns of a project-less conversation (`CreateTask` takes `sqlc.narg('project_id')`; `CreateIssue` / `CreateTask` handlers still require one). The 010 down migration **refuses** while any project-less conversation or task exists (`cannot roll back 010: … delete them first`) — there is no project to backfill.
- Guards live in the handler and must run **inside the `FOR UPDATE` transaction** on the conversation row (`GetConversationForUpdate`): `ConversationHasActiveTask` (`status IN ('queued','dispatched','running')`) → 409 `conversation is busy` for `SendMessage` and `409 conversation has active tasks` for `ArchiveConversation`. `FOR UPDATE` is what serialises two parallel sends; without it both pass the EXISTS check and the second pi process would fail on the session file lock (`tryLockPiSessionFile`) — a DB guard is cheaper to explain than a runtime `agent_error`.
- `TouchConversation :execrows` (bump `updated_at`) is called when a task joins a conversation and on every terminal transition of a conversation task (`CompleteTask`, `FailTask`, `AckTaskCancelled`, `CancelQueuedTask`) so `ListConversations ORDER BY updated_at DESC` is also the sidebar's "last activity" order. Best-effort: a failed touch logs a `Warn` and never fails the terminal transition.
- `ListTasks` takes `sqlc.narg('hide_conversations')::boolean` (PRD D10): `ui:snapshot` and `GET /tasks` default to `true` (chat turns are hidden from the task list); `include_conversations=1` / `task list --all` pass `false`. Any new `ListTasks` call site must decide explicitly — the zero value of `pgtype.Bool{}` means **not** hidden.
- Transcript replay (`GET /conversations/{id}/messages`) is **tail-first** (since 11-30-fix-conversation-replay-truncation): it walks `ListConversationTasksDesc` (`ORDER BY created_at DESC, id DESC`) newest-wards and fills the row cap `conversationReplayLimit = 5000` from the LATEST turn backwards with `ListTaskMessagesDesc` (`sqlc.narg('after_seq')::int4` — see the gotcha table — plus `LIMIT @max_rows`), overfetching by one row to detect truncation without an extra probe. The buffer is reversed before responding: tasks old→new, each task's messages seq ascending — the fill direction flipped, the wire order did not. When older rows exist beyond the cap, `truncated: true` + `next_after = "<task_id>:<seq>"` name the **earliest delivered row**; `?after=` pages strictly **older-wards** (the cursor task is located by position in the DESC list, not by created_at — same-millisecond turns would replay twice). The old head-first fill answered the OLDEST window, so a >5000-row conversation silently dropped the newest turns the user was reading — the exact bug this fixed.
- **Follow-up suggestion storage** (since `12-01-chat-followup-suggestions`): `task.followup_suggestions` JSONB (`[{"label","prompt"}]`, max 3) + `task.followup_suggestions_at`. Written ONLY by the daemon report endpoint through `SetTaskFollowupSuggestions` — its `WHERE id=@id AND conversation_id IS NOT NULL AND status='completed'` is the CAS that guarantees no non-completed or non-conversation row ever carries suggestions; zero rows → 409, and the handler never distinguishes "unknown id" from "not eligible" (no existence leak on a daemon endpoint). Repeat reports overwrite (latest wins) and re-broadcast; there is no history and no human-API write path. `agent.followup_suggestions` is FK-free per-agent state read at claim time; turning it off never deletes stored rows (R1d).

---

### Archive layer: soft delete for `task` and `conversation` (since 12-02-archive-bulk)

Both lists hide rows the user no longer wants to see by setting `archived_at = now()`; nothing is ever deleted. `conversation.archived_at` arrived with `009_conversation`, `task.archived_at` with `013_task_archive`. **Issue has no archive** (its `open → done` workflow is the equivalent; `DeleteIssue` stays a hard delete).

Signatures (`pkg/db/queries/task.sql`, `conversation.sql`):

```sql
-- name: ArchiveTask :one
UPDATE task SET archived_at = now()
WHERE id = @id AND archived_at IS NULL AND status IN ('completed', 'failed', 'cancelled')
RETURNING *;
-- name: RestoreTask :one
UPDATE task SET archived_at = NULL WHERE id = @id AND archived_at IS NOT NULL RETURNING *;
-- name: RestoreConversation :one
UPDATE conversation SET archived_at = NULL, updated_at = now() WHERE id = @id AND archived_at IS NOT NULL RETURNING *;
```

Contracts:
- **Terminal-only archive for tasks.** The `status IN (…)` predicate is the atomic guard: the handler pre-checks the loaded row (`loadTaskInWorkspace` → 409 `task is not terminal; cancel it first` before touching the DB), and if the status changed between that load and the UPDATE the predicate makes the UPDATE return no row. The handler maps `pgx.ErrNoRows` to **204** when the loaded row was already archived (idempotent, **no push**) and to the **same 409** otherwise. Never rely on the handler check alone — a queued task can be claimed between the two statements. `RestoreTask` / `RestoreConversation` have no status guard (any archived row is restorable).
- **Restore on an unarchived row = 404, not 200.** `RestoreX :one` returns no row and the client cannot distinguish "not archived" from "nothing to restore"; the desktop only offers restore on rows it loaded from the archived Tab, so this is a double-click race at worst. The bulk loop (`Promise.allSettled`) counts it as a skipped entry.
- `RestoreConversation` bumps `updated_at` so the row re-enters the active list at the top (`ORDER BY updated_at DESC`). `RestoreTask` does not bump anything — the task list is `created_at DESC`.
- **Tri-state `archived` list filter, and the unset default differs per table.** Both `ListTasks` and `ListConversations` take `sqlc.narg('archived')::boolean` (sqlc generates `pgtype.Bool`; fill with `pgtype.Bool{Bool: v, Valid: true}`). The shared handler helper `parseTriStateBool(r, name) (*bool, error)` (`internal/handler/handler.go`) accepts `1|true` / `0|false`, returns `(nil, nil)` when absent and `"<name> must be 1 or 0"` otherwise (handler → 400).

| `archived` | `ListTasks` | `ListConversations` |
|---|---|---|
| unset / NULL | **all rows** (CLI `task list` keeps listing archived rows) | **active only** (today's behaviour preserved) |
| `false` | active only | active only |
| `true` | archived only, `ORDER BY archived_at DESC` | archived only, `ORDER BY archived_at DESC` |

  SQL shape: `AND (sqlc.narg('archived')::boolean IS NULL OR (archived_at IS NOT NULL) = sqlc.narg('archived')::boolean)` and `ORDER BY CASE WHEN sqlc.narg('archived')::boolean IS TRUE THEN archived_at END DESC NULLS LAST, created_at DESC` (tasks; conversations tie-break on `updated_at DESC, id`). Conversations add the explicit unset branch `(sqlc.narg('archived')::boolean IS NULL AND archived_at IS NULL) OR (… IS NOT NULL AND (archived_at IS NOT NULL) = …)`. The asymmetry is deliberate: the task side had no archive before 013 so "all" is the compatible default; the conversation side always hid archived rows so "active" is. Any new `ListTasks` / `ListConversations` call site must set `Archived` explicitly (same rule as `hide_conversations`: the zero `pgtype.Bool{}` means **unset**, i.e. all rows / active rows respectively).
- `ui:snapshot` lists tasks with `Archived: pgtype.Bool{Bool: false, Valid: true}` (`internal/handler/ui_ws.go`) — the snapshot carries **active rows only** (D4); archived rows are fetched lazily over REST by the desktop 已归档 Tab. `CountActiveConversationsByAgent` and `ConversationHasActiveTask` are untouched (they already filter on `archived_at IS NULL` / task status).

Tests (`internal/handler/task_archive_test.go`, `conversation_test.go`, `ui_ws_test.go`; all DB-skip without `DATABASE_URL`): `TestTaskArchiveAndRestore` (204 + one `ui:task` frame with `archived=true` / `archived_at` set; running → 409 exact message, no frame; second archive → 204, no second frame; restore → 200 `archived=false` + frame; restore unarchived → 404), `TestArchiveTaskSQLStatusPredicate` (a direct `q.ArchiveTask` on a queued row returns `pgx.ErrNoRows`), `TestListTasksArchivedFilter` (two archived rows come back `archived_at DESC`; unset → all; `archived=0` → active; `archived=maybe` → 400), `TestSnapshotExcludesArchivedTasks`, `TestConversationRestoreAndList` (two archived rows, DESC order asserted, `archived=0` excludes them).

Wrong vs correct:

```go
// WRONG: check-then-update without a status predicate — a queued task claimed by the
// scheduler between the load and the UPDATE gets archived while running.
if !isTerminal(task.Status) { writeError(w, 409, ...) }
q.ArchiveTask(ctx, id) // WHERE id=@id AND archived_at IS NULL  ← no status guard

// CORRECT: same handler flow, but the UPDATE carries the guard and ErrNoRows is classified.
updated, err := q.ArchiveTask(ctx, id) // WHERE … AND status IN (terminal)
if errors.Is(err, pgx.ErrNoRows) {
    if task.ArchivedAt.Valid { w.WriteHeader(204); return } // idempotent, no push
    writeError(w, 409, "task is not terminal; cancel it first"); return
}
```

---

## Tests

- `internal/service/task_test.go` connects to `TEST_DATABASE_URL` or `DATABASE_URL` and **skips** if neither is set. Run with `DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race ./internal/service/`.
- Tests seed their own `agent_runtime` with a unique `daemon_id` (`test-<name>-<timestamp>`) so parallel runs never share rows; assertions filter by `agent_id` for the same reason.
- `go test -race -count=1 ./...` is the gate; the concurrency test (`TestClaimTasksForRuntimes_Concurrent`) is the one that fails if the advisory lock or `SKIP LOCKED` is removed.