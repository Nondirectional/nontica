# Implement: archive & bulk-archive for tasks and conversations

Execution plan for `design.md`. Ordered so that each step leaves the tree green (`make vet` + `go test ./...` + `pnpm -C desktop typecheck && test`) and the server is forward-compatible before the desktop lands.

## 0. Pre-flight

- [ ] `python3 ./.trellis/scripts/get_context.py --mode phase --step 2.1` (role instructions) — read `.trellis/spec/backend/index.md` §Pre-Development Checklist (sqlc / workspace scoping rows) and `.trellis/spec/frontend/index.md`.
- [ ] Confirm the DB is reachable: `DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable` (the spec's test DSN). `make migrate` prints the current version — expect `12`.

## 1. Backend — schema & queries (`make sqlc` gate)

- [ ] **1.1** `pkg/db/migrations/013_task_archive.up.sql` / `.down.sql` exactly as design §2. Down is plain `DROP INDEX IF EXISTS` + `DROP COLUMN IF EXISTS` (parses under sqlc v1.31, which also reads `.down.sql` — spec `database-guidelines.md` §Migrations).
- [ ] **1.2** `pkg/db/queries/task.sql`: add `ArchiveTask :one`, `RestoreTask :one`; extend `ListTasks` with the `archived` tri-state predicate + `CASE WHEN … archived_at END DESC NULLS LAST` ORDER (design §3). Keep every existing comment.
- [ ] **1.3** `pkg/db/queries/conversation.sql`: add `RestoreConversation :one`; extend `ListConversations` with the `archived` predicate whose **unset = active only** (design §3 — differs from the task default on purpose).
- [ ] **1.4** `make sqlc` → `pkg/db/generated/` regenerated. Confirm `db.Task.ArchivedAt pgtype.Timestamptz`, `ListTasksParams.Archived *bool`, `ListConversationsParams.Archived *bool`.
- [ ] **1.5** `make migrate` → version 13. **Validate rollback once**: `make migrate-down` → 12, `make migrate` → 13 (document the result in the task journal).
- [ ] Gate: `make vet` (sqlc output compiles).

Rollback point: revert the four files + `git checkout pkg/db/generated` + `make migrate-down`.

## 2. Backend — handlers & routes

- [ ] **2.1** `internal/handler/handler.go`: `taskResponse` += `Archived bool json:"archived"`, `ArchivedAt *string json:"archived_at,omitempty"`; `newTaskResponse` fills both. Add `parseTriStateBool(r *http.Request, name string) (*bool, error)` (`1|true` → true, `0|false` → false, absent → nil, else error) next to `parseUUID`.
- [ ] **2.2** `internal/handler/task.go`:
  - `ListTasks` (`:212-282`): parse `archived` with `parseTriStateBool` → `400 archived must be 1 or 0`; set `params.Archived` (nil → leave `Valid:false`).
  - `ArchiveTask` (new, modelled on `CancelTask` `:367-398`): `loadTaskInWorkspace` → 404 `task not found`; `task.ArchivedAt.Valid` → 204 without notify; `!isTerminalTaskStatus(task.Status)` → 409 `task is not terminal; cancel it first`; `h.DB.ArchiveTask` → 204; `h.notifyTaskUpserted(newTaskResponse(updated))`. Terminal set = `completed|failed|cancelled` — add a small `isTerminalTaskStatus` helper (reuse whatever `internal/service` already exposes; if nothing does, define it in `task.go` beside the handler).
  - `RestoreTask` (new): `loadTaskInWorkspace` → 404; `h.DB.RestoreTask` → `pgx.ErrNoRows` → 404 `task not found`; notify; `writeJSON(200, newTaskResponse)`.
- [ ] **2.3** `internal/handler/conversation.go`: `RestoreConversation` (new, mirrors `ArchiveConversation` `:327-385` minus the FOR UPDATE / active-turn guard — restore needs neither): `GetConversationInWorkspace` → 404; `RestoreConversation` query → `ErrNoRows` → 404; `h.notifyConversationUpserted(restored)`; 200 `conversationResponse`. `ListConversations` (`:228-274`): `archived` param via `parseTriStateBool`; when `archived == true` set `Lim = min(limit, conversationListMax)` as today.
- [ ] **2.4** `internal/handler/ui_ws.go:55-95`: snapshot `ListTasksParams` gets `Archived: pgtype.Bool{Bool: false, Valid: true}` (D4).
- [ ] **2.5** `cmd/server/main.go` (~`:172-204`): `r.Delete("/tasks/{taskID}", h.ArchiveTask)`, `r.Post("/tasks/{taskID}/restore", h.RestoreTask)`, `r.Post("/conversations/{conversationID}/restore", h.RestoreConversation)` — match the existing `{id}` param naming used by the file.
- [ ] **2.6** Tests — `internal/handler/task_test.go` (extend or create next to the existing handler tests; follow the file's DB-skip convention `t.Skip` without `TEST_DATABASE_URL`/`DATABASE_URL`):
  - archive terminal → 204 + one `ui:task` frame with `archived=true` + `archived_at` set
  - archive `running` → 409 with the exact message, no frame
  - archive twice → second 204, no second frame
  - restore → 200 body `archived=false` + frame; restore unarchived → 404
  - `GET /tasks?archived=1` → only archived rows, `archived_at` DESC; `GET /tasks` → all rows (unchanged); `GET /tasks?archived=0` → active only
  - `GET /tasks?archived=maybe` → 400
  - snapshot (`ui_ws_test.go` if a harness exists, else assert via the `ListTasks` params in a unit test): no `archived=true` row in the task map
  - `conversation_test.go`: `RestoreConversation` 200/404 + frame; `GET /conversations?archived=1` → archived only, `archived_at` DESC; no param → active only (regression).
- [ ] Gate: `DATABASE_URL=… go test -race -count=1 ./...` + `make lint` + `make vet`.

Rollback point: revert §2 files only (schema stays — additive column).

## 3. CLI

- [ ] **3.1** `cmd/nontica/task.go`: `task archive <id>` (`:400` region next to `cancel`), `task restore <id>`, and a `--archived` bool flag on `task list` (`:196`) that sets `archived=1` on the query string; **default unset** so `task list` output is byte-identical to today (AC5).
- [ ] **3.2** `cmd/nontica/conversation.go`: `conversation restore <id>` (mirror `archive` `:260-274`), `--archived` flag on `conversation list` (`:52`) → `archived=1`; default unset → active only (today's behaviour).
- [ ] **3.3** Tests: `cmd/nontica/task_test.go` — `TestTaskArchiveDeletesAndPrints`, `TestTaskRestorePosts`, `TestTaskListArchivedFlag` (httptest asserts `archived=1` present / absent); `conversation_test.go` — `TestConversationRestorePosts`, `TestConversationListArchivedFlag`. Follow the existing `f.handler()` + JSON fixture pattern.
- [ ] **3.4** Spec gate for CLI: `go test ./cmd/nontica/` **and** `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` **and** `CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/`.
- [ ] **3.5** `README.md`: CLI section `:85-102` (five rows), API table `:139-141` (three routes + `archived` param), fix the concept note at `:309` ("`task list --all` 可见" → "`task list` 默认仍列出归档行；`--archived` 只看归档行").

## 4. Desktop — protocol, client, store

- [ ] **4.1** `desktop/src/shared/protocol.ts` `Task` (`:122-150`): `archived: boolean`, `archived_at?: string | null` (type-safety spec: mirror the Go wire type).
- [ ] **4.2** `desktop/src/renderer/src/api/client.ts`: `listTasks(opts?: { archived?: boolean; limit?: number })` (new), `listConversations(projectId?, opts?: { archived?: boolean; limit?: number })` (extend `:394`), `archiveTask(id)` (`DELETE /tasks/{id}`), `restoreTask(id)`, `restoreConversation(id)` (POST …/restore). Keep `archiveConversation` `:424`.
- [ ] **4.3** `desktop/src/renderer/src/store/realtime.ts`:
  - `ui:task` handling: if `task.archived` → `removeTaskFromList(task.id)` (delete from `tasks`, and if `selectedTaskId === id` set `selectedTaskId = null`), else `upsertTask` as today. Keep `bump('tasks','task')`.
  - `removeConversationFromList` (`:609-616`): keep marking `archived: true` (defence path), **clear `selectedConversationId` when it equals `id`**. Update the doc comment.
  - `setConversations` (`:598-606`) unchanged (keeps archived rows for the defence path).
- [ ] **4.4** Tests: `store/realtime.test.ts` — archived `ui:task` removes row + clears `selectedTaskId`; unarchived frame upserts (regression); `removeConversationFromList` clears selection when it points at the row, leaves another selection alone; `setConversations` still retains archived rows.
- [ ] Gate: `pnpm -C desktop typecheck` + `pnpm -C desktop test`.

Rollback point: revert §4 files (server untouched).

## 5. Desktop — shared bulk selection

- [ ] **5.1** `desktop/src/renderer/src/features/shared/bulk-selection.tsx` (folder is new; `features/shared/` is the natural home for a cross-feature hook+component — if the repo already has a shared folder under `features/`, use that name): `useBulkSelection<K extends string>()` → `{ mode, selected, enter, exit, toggle, selectAll, clear, isSelected }` (`mode: 'idle' | 'selecting'`, `selected: ReadonlySet<K>`, `exit()` clears) and `BulkActionBar` (design §6.3: `Checkbox` select-all · 「已选 n 项」 · `Button` action · `IconButton` 取消).
- [ ] **5.2** `bulk-selection.test.tsx`: toggle / selectAll / exit clears / `isSelected` after exit; action button disabled at `n === 0` and while `busy`.
- [ ] Gate: `pnpm -C desktop typecheck && test`.

## 6. Desktop — task list

- [ ] **6.1** `features/tasks/task-status.ts`: `TaskFilter` += `'archived'`; `TASK_FILTER_OPTIONS` += `{ value: 'archived', label: '已归档' }`; `matchTaskFilter` for `'archived'` → `true` only when called with archived rows (the archived Tab is data-source-switched, not filtered — keep `filterTasks` consistent). Update `task-status.test.ts`.
- [ ] **6.2** `features/tasks/TaskList.tsx`:
  - props += `selecting: boolean`, `onToggleSelecting`, plus the bulk hook wired inside (or in `App.tsx` — keep the hook where the action fires; see 6.4).
  - Tabs: existing five + 已归档. On 已归档: render `useArchivedTasks()` rows (local `useState`, `listTasks({ archived: true, limit: 200 })`, refetch on `workspaceId` / `snapshotRevision` / after a bulk restore), `EmptyState` 「没有已归档的任务」, loading → existing pattern.
  - Row (D5): `<li>` wrapper → [`<Checkbox>` when `selecting`] + existing `<button>` untouched. Checkbox `checked={isSelected(task.id)}`, `onCheckedChange={() => toggle(task.id)}`, `disabled={tab !== 'archived' && !isTerminalStatus(task.status)}` (D2/R10), `aria-label={`选择任务 ${summary}`}`.
  - `BulkActionBar` above the list when `selecting`: active Tabs → action 「归档 (n)」; 已归档 Tab → 「恢复 (n)」. `selectAll` only over selectable (terminal / archived) rows.
  - Archive action: `Promise.allSettled(ids.map(archiveTask))` → toast `归档 ${ok} 条，跳过 ${fail} 条` → `exit()`. Restore: same with `restoreTask`, `恢复 n 条，跳过 m 条`, then refetch archived page.
- [ ] **6.3** `features/tasks/TaskDetail.tsx`: `task.archived` → `<Banner>` 「该任务已归档」 (variant per kit; `data-testid="task-archived-banner"`), cancel / retry buttons `disabled` when archived. `TaskDetail.test.tsx` + case.
- [ ] **6.4** `App.tsx:444-452`: `SidebarPanel actions` gets a second `IconButton aria-label={selecting ? '退出多选' : '多选'} aria-pressed={selecting}` next to 新建 (and the same inside `SidebarCollapsedBar` actions `:456-461`). Thread `selecting` / `onToggleSelecting` down to `TaskList`. Prefer owning `useBulkSelection` in `TaskList` and lifting only the toggle via a callback pair — avoid duplicating the hook in `App.tsx`.
- [ ] **6.5** `TaskList.test.tsx`: 已归档 Tab renders REST rows; checkbox disabled on `running` row in 全部 Tab, enabled in 已归档 Tab; 归档 fires N `DELETE`s and toasts the summary; `App.test.tsx`: archive the selected row → detail pane becomes the empty state (AC9 wiring test — spec `state-management.md` §Rules of thumb: cross-component edges get an `App.test.tsx` case).

## 7. Desktop — conversation list

- [ ] **7.1** `features/conversations/ConversationsPage.tsx`: Tabs 活跃 / 已归档 above the list (or inside `ConversationList` — pick the spot that matches `TaskList`'s layout); `useArchivedConversations()` = `listConversations(undefined, { archived: true, limit: 200 })`, refetch on `workspaceId` / `snapshotRevision` / after bulk restore. Multi-select toggle `IconButton` beside 新建对话 (`:56-60` `newAction`) with `aria-pressed`.
- [ ] **7.2** `features/conversations/ConversationList.tsx`: `<li>` + `Checkbox` + existing `<button>` (D5); the `!c.archived` filter at `:19` becomes the 活跃 Tab's data source; `BulkActionBar` with 「归档 (n)」 on 活跃 (no status gate — `ArchiveConversation` already 409s on an active turn; the loop's `跳过 m 条` reports it) and 「恢复 (n)」 on 已归档.
- [ ] **7.3** Tests: `ConversationList.test.tsx` (new): tabs, checkbox, archive N → toasts; `ConversationsPage`/`App.test.tsx`: archive the selected conversation → `effective` falls to another row or empty (AC9 — note `ConversationsPage.tsx:52-53` already falls back when the stored selection is archived; the store change in 4.3 makes `storeSelectedId` null, so both paths converge).
- [ ] Gate: `pnpm -C desktop typecheck && test && build` (build = the `.cjs` main/preload check from the frontend spec).

## 8. Full-scope check (Phase 2.2)

- [ ] Dispatch `acp_delegate({ agent: 'reviewer' })` with the task path + prd/design/this file; require file:line findings against AC1–AC11.
- [ ] Re-run every gate: `make sqlc` (no diff), `make vet`, `make lint`, `DATABASE_URL=… go test -race -count=1 ./...`, `go test ./cmd/nontica/` + the two cross-OS `go vet` lines, `pnpm -C desktop typecheck && test && build`.
- [ ] Manual e2e (AC6–AC9): multi-select 3 terminal tasks → 归档 → toast, rows gone, detail closed if selected; 已归档 Tab → 恢复 2 → back in 全部; same for conversations; `nontica task archive <running-id>` → exit 1 with the 409 message.

## 9. Phase 3

- [x] 3.3 Spec update (`trellis-update-spec`): `backend/database-guidelines.md` §Migrations (013 row + the tri-state `archived` convention + the "unset default differs per table" note), `backend/quality-guidelines.md` (DELETE = archive + `POST …/restore` route pair), `frontend/state-management.md` §Conversations (selection is now **cleared** on archive, not kept) + new §Archived rows (REST lazy-load, not in snapshot), `frontend/component-guidelines.md` §Light sidebar lists (`<li>` + `Checkbox` + `<button>` multi-select row shape, `BulkActionBar`). Done 12-02: also added the Radix Tabs double-`onValueChange` guard rule and both `index.md` pre-dev checklist entries.
- [ ] 3.4 Commit: suggested split — `feat(db): task archived_at + archive/restore queries (013)`, `feat(api): archive/restore endpoints + archived list filter`, `feat(cli): task archive/restore, --archived flags`, `feat(desktop): archived tabs, multi-select bulk archive/restore`.
- [ ] 3.5 Wrap-up: archive the task with `task.py archive` after the user confirms.

## Risky files / rollback points

| file | risk | mitigation |
|---|---|---|
| `pkg/db/queries/task.sql` `ListTasks` | ORDER BY change touches snapshot + CLI + desktop | `CASE … NULLS LAST` keeps `created_at DESC` for non-archived callers; tests 2.6 cover all three param states |
| `pkg/db/queries/conversation.sql` `ListConversations` | must stay active-only when unset | explicit `IS NULL AND archived_at IS NULL` branch; regression test |
| `internal/handler/ui_ws.go` | snapshot stops carrying archived tasks (intended) | only rows the new API creates are affected |
| `store/realtime.ts` `removeConversationFromList` | behaviour reversal (selection cleared) | `ConversationView` defence path kept; test 4.4 |
| `TaskList.tsx` / `ConversationList.tsx` row shape | `<button>` → `<li>` + `<button>` can break existing selectors in tests | keep `data-task-selected` / `aria-current` on the inner `<button>`; run the existing test files first |
| `README.md:309` | stale concept note | fixed in 3.5 |

## Validation commands (single copy)

```bash
make sqlc                                   # no diff after commit
make vet && make lint
DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./...
go test ./cmd/nontica/ && CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/
pnpm -C desktop typecheck && pnpm -C desktop test && pnpm -C desktop build
```
