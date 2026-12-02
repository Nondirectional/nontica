# Design: archive & bulk-archive for tasks and conversations

Decisions D1–D8 live in `prd.md`; this document turns them into boundaries, contracts, data flow and a rollout shape. Line anchors are valid as of commit `ca5054c`.

## 1. Scope boundary

| | task | conversation |
|---|---|---|
| archive column | **new** `archived_at TIMESTAMPTZ` (migration `013`) | existing `archived_at` (`009_conversation.up.sql:20`) |
| new server work | archive / restore handlers + `archived` filter | restore handler + `archived` filter |
| desktop | 已归档 Tab, multi-select archive/restore | 已归档 Tab, multi-select archive/restore |
| issue | **not touched** (D1) | |

Archive = soft delete (`archived_at = now()`), nothing is deleted. Restore = `archived_at = NULL`. D2 guarantees an archived task is always terminal (`completed|failed|cancelled`), so the daemon never has a live claim on an archived row.

## 2. Schema — migration `013_task_archive`

```sql
-- pkg/db/migrations/013_task_archive.up.sql
ALTER TABLE task ADD COLUMN archived_at TIMESTAMPTZ;
CREATE INDEX task_archived_idx ON task (workspace_id, archived_at DESC);

-- pkg/db/migrations/013_task_archive.down.sql
DROP INDEX IF EXISTS task_archived_idx;
ALTER TABLE task DROP COLUMN IF EXISTS archived_at;
```

- Nullable column, no default → metadata-only `ADD COLUMN` on Postgres ≥ 11, no table rewrite.
- Index serves the archived Tab query (`WHERE workspace_id = ? AND archived_at IS NOT NULL ORDER BY archived_at DESC LIMIT 200`) and the active filter (`archived_at IS NULL` is served by the same btree, NULLs sort last in `DESC` so active rows are the tail — acceptable at ≤ 500 rows; if it ever matters, a partial index `WHERE archived_at IS NULL` is the follow-up).
- Down migration is plain structural rollback (no `DO $$` data guard like `010`): the column holds only a nullable timestamp and has no dependents.
- `sqlc generate` (Makefile `make sqlc`) regenerates `pkg/db/generated/*.go` → `db.Task.ArchivedAt pgtype.Timestamptz` (sqlc override already maps timestamptz → `pgtype.Timestamptz`).

## 3. sqlc queries

### `pkg/db/queries/task.sql`

```sql
-- name: ArchiveTask :one
-- Soft delete. The handler rejects non-terminal tasks (409, D2); the
-- status predicate makes the UPDATE itself atomic so a status change between
-- the handler's load and this UPDATE cannot archive a running task (the
-- handler maps ErrNoRows on a non-archived row to the same 409). The
-- archived_at predicate keeps a second archive a no-op (handler → 204).
UPDATE task SET archived_at = now()
WHERE id = @id AND archived_at IS NULL
  AND status IN ('completed', 'failed', 'cancelled')
RETURNING *;

-- name: RestoreTask :one
UPDATE task SET archived_at = NULL
WHERE id = @id AND archived_at IS NOT NULL
RETURNING *;

-- name: ListTasks :many   (extended; archived is tri-state)
SELECT * FROM task
WHERE workspace_id = @workspace_id
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
  AND (sqlc.narg('agent_id')::uuid IS NULL OR agent_id = sqlc.narg('agent_id')::uuid)
  AND (sqlc.narg('issue_id')::uuid IS NULL OR issue_id = sqlc.narg('issue_id')::uuid)
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
  AND (sqlc.narg('hide_conversations')::boolean IS NOT TRUE OR conversation_id IS NULL)
  AND (sqlc.narg('archived')::boolean IS NULL OR (archived_at IS NOT NULL) = sqlc.narg('archived')::boolean)
ORDER BY
  CASE WHEN sqlc.narg('archived')::boolean IS TRUE THEN archived_at END DESC NULLS LAST,
  created_at DESC
LIMIT @lim OFFSET @off;
```

`archived` param semantics (single query, single handler, single TS client method — snapshot, active Tab, archived Tab and CLI share one code path):

| `archived` | rows returned | ORDER | used by |
|---|---|---|---|
| `NULL` (unset) | **all** rows incl. archived | `created_at DESC` | CLI `task list` (today's meaning preserved) |
| `false` | active only | `created_at DESC` | snapshot (`ui_ws.go`), desktop active Tab, CLI `--archived=false` |
| `true` | archived only | `archived_at DESC` | desktop 已归档 Tab, CLI `task list --archived` |

sqlc note: `sqlc.narg('archived')::boolean` generates a nullable `*bool` field; `CASE WHEN … THEN archived_at END DESC NULLS LAST` compiles to `ORDER BY CASE … END DESC NULLS LAST, created_at DESC` — when `archived` is not `true` the `CASE` is `NULL` for every row so the tie-break falls through to `created_at DESC`.

### `pkg/db/queries/conversation.sql`

```sql
-- name: RestoreConversation :one
-- updated_at moves so the row re-joins the active list (updated_at DESC) at the top.
UPDATE conversation SET archived_at = NULL, updated_at = now()
WHERE id = @id AND archived_at IS NOT NULL
RETURNING *;

-- name: ListConversations :many   (extended; archived is tri-state, default false)
SELECT * FROM conversation
WHERE workspace_id = @workspace_id
  AND ((sqlc.narg('archived')::boolean IS NULL AND archived_at IS NULL)
       OR (sqlc.narg('archived')::boolean IS NOT NULL AND (archived_at IS NOT NULL) = sqlc.narg('archived')::boolean))
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY
  CASE WHEN sqlc.narg('archived')::boolean IS TRUE THEN archived_at END DESC NULLS LAST,
  updated_at DESC, id
LIMIT @lim OFFSET @off;
```

Difference from the task side: an **unset** `archived` on conversations keeps today's behaviour (active only), because the existing handler (`conversation.go:228-274`) never sets the field and the sidebar must keep hiding archived rows without a code change. The task side defaults to "all" because `ListTasks` today returns every row and `task list` (CLI) relies on that.

`ConversationHasActiveTask` (`conversation.sql:68`) and `CountActiveConversationsByAgent` (`:64-66`) are unchanged — they already filter on task status / `archived_at IS NULL` respectively and the archive semantics do not move.

## 4. HTTP API (`/api/workspaces/{ws}/…`, routes in `cmd/server/main.go`)

| Method | Path | Handler | Success | Errors |
|---|---|---|---|---|
| `DELETE` | `/tasks/{id}` | `ArchiveTask` **(new)** | `204` | `404 task not found`; `409 task is not terminal; cancel it first` |
| `DELETE` | `/tasks/{id}` on an already archived row | `ArchiveTask` | `204` (idempotent) | — |
| `POST` | `/tasks/{id}/restore` | `RestoreTask` **(new)** | `200 taskResponse` | `404 task not found` |
| `POST` | `/conversations/{id}/restore` | `RestoreConversation` **(new)** | `200 conversationResponse` | `404 conversation not found` |
| `GET` | `/tasks?archived=1` | `ListTasks` (extended) | `200 {tasks:[…]}` | — |
| `GET` | `/tasks` (no `archived`) | `ListTasks` | unchanged (all rows) | — |
| `GET` | `/conversations?archived=1` | `ListConversations` (extended) | `200 {conversations:[…]}` | — |
| `GET` | `/conversations` (no `archived`) | `ListConversations` | unchanged (active only) | — |

`archived` query param parsing (both list handlers): accept `1`/`true` → `true`, `0`/`false` → `false`, absent → unset (nil). Anything else → `400 archived must be 1 or 0`. Shared helper `parseTriStateBool(r, name) (*bool, error)` in `internal/handler/handler.go`.

`DELETE /tasks/{id}` chosen over `POST /tasks/{id}/archive` to mirror the existing `DELETE /conversations/{id}` (`cmd/server/main.go:202`). `restore` is a POST sub-resource because there is no HTTP verb for "undo delete" and `DELETE` cannot carry a body reliably through proxies.

### `ArchiveTask` (`internal/handler/task.go`, modelled on `CancelTask` `:367-398`)

```
loadTaskInWorkspace → 404
if task.ArchivedAt.Valid → 204 (idempotent, no notify)
if !terminal(task.Status) → 409 "task is not terminal; cancel it first"
q.ArchiveTask(ctx, id) → 204
h.notifyTaskUpserted(newTaskResponse(archived))      // ui:task carries archived=true
```

No transaction: a single `UPDATE … WHERE archived_at IS NULL AND status IN (terminal)` is atomic. The handler first checks the status of the row loaded by `loadTaskInWorkspace` and answers 409 without touching the DB; if a task's status changed between that load and the UPDATE (a queued task claimed by the scheduler), the status predicate makes the UPDATE return no row, and the handler maps `pgx.ErrNoRows` to 204 when the row was already archived, otherwise to the same 409 — so a running task can never be archived even under a race.

### `RestoreTask` / `RestoreConversation`

```
loadXInWorkspace → 404
q.RestoreTask(ctx, id) → pgx.ErrNoRows → 404 (not archived)   // RestoreConversation: same, 404
h.notifyTaskUpserted(newTaskResponse(restored)) / h.notifyConversationUpserted(restored)
200 + JSON body
```

Restore on an unarchived row answers **404**, not 200: `RestoreTask :one` returns no row, and "not archived" is indistinguishable from "nothing to restore" for the client. The desktop only offers restore on rows it loaded from the archived Tab, so the only path here is a double-click race; the bulk loop (D6) tolerates it as a skipped entry.

### `taskResponse` (`internal/handler/handler.go:320-357`)

Add `Archived bool json:"archived"` and `ArchivedAt *string json:"archived_at,omitempty"`, populated in `newTaskResponse` from `t.ArchivedAt`. Mirrors `conversationResponse.Archived` (`conversation.go:38-62`).

### Snapshot (`internal/handler/ui_ws.go:55-95`)

`ListTasks` params gain `Archived: pgtype.Bool{Bool: false, Valid: true}` next to the existing `HideConversations` — **this is the one behaviour change for existing clients**: the snapshot stops carrying archived tasks. Intended (D4).

## 5. Realtime push

| event | when | payload |
|---|---|---|
| `ui:task` | archive / restore | full `taskResponse` with `archived` + `archived_at` |
| `ui:conversation` | archive (existing) / restore | full `conversationResponse` with `archived` |

No new event type: the existing `notifyTaskUpserted` (`notifier.go:130`) and `notifyConversationUpserted` are reused. Archive and restore are row mutations, exactly what upsert semantics express.

## 6. Desktop

### 6.1 Protocol & client

- `desktop/src/shared/protocol.ts` `Task` (`:122-150`): add `archived: boolean`, `archived_at?: string | null`.
- `desktop/src/renderer/src/api/client.ts`:
  - `listTasks(opts?: { archived?: boolean; limit?: number })` — new; today the desktop never lists tasks over REST (snapshot only), the archived Tab is the first caller.
  - `listConversations(projectId?: string, opts?: { archived?: boolean })` — extended (`:394`); archived Tab calls with `{ archived: true, limit: 200 }`.
  - `archiveTask(id)` → `DELETE /tasks/{id}`; `restoreTask(id)` → `POST /tasks/{id}/restore`; `restoreConversation(id)` → `POST /conversations/{id}/restore`. `archiveConversation(id)` (`:424`) already exists.

### 6.2 Store (`desktop/src/renderer/src/store/realtime.ts`)

- `applySnapshot` (`:450-497`): unchanged — the server already excludes archived tasks; wholesale replace keeps the invariant "map = active rows" after every snapshot.
- `ui:task` upsert (`:544`): **change** — if `task.archived`, delete the id from `tasks` (instead of keeping it) and, if `selectedTaskId === task.id`, set `selectedTaskId = null` (D8 auto-close). Add `removeTaskFromList(id)` next to `removeConversationFromList`.
- `removeConversationFromList` (`:609-616`): **change** — mark `archived: true` is kept (so `ConversationView` can still render the CLI-archive defence path) but selection is cleared when it points at the archived id. `setConversations` (`:598-606`) keeps its "retain archived rows" rule.
- `selectTask` / `selectConversation(null)` = close detail (`App.tsx:440-468` `TaskDetailOrEmpty`, `ConversationsPage.tsx:52-53` fallback). No new "adjacent row" logic.
- Bulk auto-close rule (D8): after `Promise.allSettled`, the per-row `ui:task`/`ui:conversation` frames already cleared selection if the selected row was archived — the store does it row by row, so the page needs no extra code. Document this in the hook (§6.3).

### 6.3 Shared bulk-selection (`desktop/src/renderer/src/features/shared/bulk-selection.tsx`)

```ts
export function useBulkSelection<K extends string>() {
  // mode: 'idle' | 'selecting'
  // selected: ReadonlySet<K>
  // enter(), exit() (clears), toggle(id), selectAll(ids), clear(), isSelected(id)
}
export function BulkActionBar({ count, selectAllChecked, onToggleSelectAll, actionLabel, onAction, onCancel, busy })
```

- Extracted because `TaskList` and `ConversationList` need identical state; keeps both lists thin.
- `BulkActionBar` renders: `Checkbox` (select all) · 「已选 n 项」 · `Button` (归档 (n) / 恢复 (n), disabled when `n === 0 || busy`) · `IconButton` (取消 → `exit()`).
- Rule: archive is fired with `Promise.allSettled(ids.map(archiveX))`; results → `toast` summary `归档 n 条，跳过 m 条` (D6). On settle: `exit()` multi-select mode; the archived Tab reloads its REST page.

### 6.4 `TaskList.tsx` (`desktop/src/renderer/src/features/tasks/`)

- Tabs: `全部 / 进行中 / 已完成 / 失败 / 已取消 / **已归档**` (`TASK_FILTER_OPTIONS` + `'archived'` in `task-status.ts`). The archived Tab is **not** a filter over the store map (archived rows are not there, D4) — it is a separate data source: `useArchivedTasks()` (local `useState` + `listTasks({ archived: true, limit: 200 })`, refetched on workspace change / snapshot revision bump / after a bulk action).
- Row structure (D5): `<li>` wrapper → [`<Checkbox>` when selecting] + existing `<button>` (unchanged inside). `TaskRow` gets `selecting`, `selected`, `archived`, `onToggle`. Checkbox `disabled` when `!isTerminalStatus(task.status)` on the active Tabs (D2) — never disabled on the archived Tab.
- Header: the 新建 `IconButton` in `App.tsx:444-452` `SidebarPanel actions` gets a sibling `IconButton` (多选 / 退出多选, `aria-pressed`). Prop `selecting` + `onToggleSelecting` threaded from `App.tsx` (owner of the `actions` slot).
- Archive action lives in the `BulkActionBar` only (D8 — no per-row archive button, no archive button in `TaskDetail`).
- `TaskDetail.tsx`: add a `Banner` 「该任务已归档」 when `task.archived` (defensive — only reachable via CLI archive), cancel/retry buttons disabled. Not the primary path.

### 6.5 `ConversationList.tsx` / `ConversationsPage.tsx`

- `ConversationsPage.tsx:29-42` REST effect: unchanged for the active list. Add `useArchivedConversations()` for the 已归档 Tab (`listConversations(undefined, { archived: true, limit: 200 })`).
- `ConversationList.tsx`: add Tabs `活跃 / 已归档` (today there are none, `:19` filters `!c.archived` — that filter moves into "活跃 Tab"). Same `<li>` + `Checkbox` restructure, same `BulkActionBar` (restore on the archived Tab).
- Multi-select toggle `IconButton` goes into the conversations `SidebarPanel actions` slot (the slot exists for the tasks page; conversations page header is in `ConversationsPage.tsx` — confirm the slot during implementation, else add one).
- `ConversationView.tsx:324,:383-384` archived read-only state stays as the CLI-archive defence (D8).

### 6.6 Empty / loading states

- Archived Tab with no rows → `EmptyState` 「没有已归档的任务」/「没有已归档的对话」.
- REST load in flight → existing list skeleton/`正在加载…` pattern used in the feature.

## 7. CLI (`cmd/nontica/`)

| command | HTTP | notes |
|---|---|---|
| `nontica task archive <id>` | `DELETE /tasks/{id}` | prints `任务 <id> 已归档`; 409 → exit 1 with the server message |
| `nontica task restore <id>` | `POST /tasks/{id}/restore` | prints `任务 <id> 已恢复` |
| `nontica task list --archived` | `GET /tasks?archived=1` | `--archived` is a `bool` flag; default (unset) keeps listing all rows as today |
| `nontica conversation restore <id>` | `POST /conversations/{id}/restore` | mirrors `conversation archive` (`conversation.go:260-274`) |
| `nontica conversation list --archived` | `GET /conversations?archived=1` | default keeps active-only as today |

Each subcommand gets a `*_test.go` case following `cmd/nontica/conversation_test.go` (httptest server + JSON fixture + assert on status/flags). README CLI section (`README.md:85-102`) and the API table (`:139-141`) updated; the concept note at `:309` ("归档只隐藏不删除…`task list --all` 可见") is corrected — after this task `task list` still shows archived rows (default `archived` unset), while `--archived=true` narrows to them.

## 8. Compatibility & rollout

- **Server first**: migration `013` + queries + handlers + routes ship together in one binary; old desktop builds keep working (snapshot excludes archived tasks, which old clients could never create).
- **Desktop second**: needs the new server for `DELETE /tasks/{id}`, `restore`, `?archived=1`. Multi-select is hidden behind nothing (no feature flag) — if the server is older, the archive call 404s and the toast reports `跳过 n 条`.
- **Rollback**: `013 down` drops the column; archived rows become ordinary rows (no data loss beyond the archive bit). Desktop rollback: no persisted state, the 已归档 Tab simply fails to load (toast) — acceptable for a one-release window.
- **No batch endpoint** (D6): N rows = N requests. For a 200-row archived Tab this is bounded; the allSettled loop runs them concurrently, which the single-row `UPDATE`s tolerate.

## 9. Testing shape

| layer | test |
|---|---|
| migration | `make migrate` up/down on a scratch DB (manual, documented in implement.md) |
| sqlc | `make sqlc` compiles; `go vet ./...` |
| handlers | `internal/handler/task_test.go`: archive terminal → 204 + `ui:task` frame with `archived=true`; archive non-terminal → 409; archive twice → 204; restore → 200 + frame; restore unarchived → 404; `ListTasks archived=1` returns only archived rows ordered by `archived_at DESC`. `conversation_test.go`: restore + `archived=1` list. |
| CLI | `cmd/nontica/task_test.go` (new) + `conversation_test.go` additions: flag → query string, status passthrough |
| desktop | `task-status.test.ts`: `'archived'` filter option; `realtime.test.ts`: archived `ui:task` removes row + clears selection; `removeConversationFromList` clears selection; `bulk-selection.test.tsx`: toggle/selectAll/exit clears |
| e2e | manual: multi-select 3 terminal tasks → 归档 → toast, rows gone, detail closed if selected; 已归档 Tab → 恢复 → back in 全部 |

## 10. Trade-offs accepted

- **Per-row requests instead of a batch endpoint** (D6): simpler server, idempotent retries, matches per-row WS pushes; cost = N round-trips on a LAN/localhost API.
- **Tri-state `archived` with different defaults** (tasks: all; conversations: active): preserves both existing callers verbatim; the asymmetry is documented in §3 and in the query comments.
- **Task rows removed from store on archive, conversation rows kept**: tasks are snapshot-backed (wholesale replace would drop them anyway), conversations are REST+incremental and `ConversationView` still needs the row to render the defence path. The selection-clearing rule is identical on both sides.
