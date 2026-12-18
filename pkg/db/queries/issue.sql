-- Issue queries (11-28-issue-layer). The issue row carries the human-facing
-- status; the task rows under it are the runs. Status advancement lives in
-- internal/service/issue.go, in the same transaction as the task transition.

-- name: CreateIssue :one
-- cwd stays a NOT NULL column but is a derived snapshot of
-- project.root_path since 008; the handler reads the project in the same
-- transaction and fills cwd / workspace_id. The consistency trigger
-- issue_project_workspace_check rejects a mismatched pair.
INSERT INTO issue (title, description, status, default_agent_id, cwd, context_files, project_id, workspace_id, auto_run)
VALUES (@title, @description, @status, @default_agent_id, @cwd, @context_files::jsonb, @project_id, @workspace_id, @auto_run)
RETURNING *;

-- name: GetIssue :one
SELECT * FROM issue WHERE id = @id;

-- name: ListOpenAutoRunIssues :many
-- Issues eligible for idle auto-run, oldest first: the scheduler enqueues in
-- this order until the workspace's max_in_flight budget is full.
SELECT * FROM issue
WHERE workspace_id = @workspace_id
  AND auto_run = true
  AND status = 'open'
ORDER BY created_at ASC;

-- name: GetIssueInWorkspace :one
-- Workspace-scoped fetch for the human API: a UUID that exists but belongs to
-- another workspace is indistinguishable from a missing one (404, no leak).
SELECT * FROM issue WHERE id = @id AND workspace_id = @workspace_id;

-- name: GetIssueForUpdate :one
-- Row lock for the comment dispatch transaction (design §2.2): serialises
-- comment creation on one issue so two comments cannot both read "no active
-- run" and spawn parallel runs. Same workspace guard as GetIssueInWorkspace.
SELECT * FROM issue WHERE id = @id AND workspace_id = @workspace_id FOR UPDATE;

-- name: ListIssues :many
-- Workspace-scoped since 008: callers must pass workspace_id. status and
-- project_id are optional filters (project_id since 12-04): NULL means no
-- filtering on that dimension.
SELECT * FROM issue
WHERE workspace_id = @workspace_id
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY updated_at DESC
LIMIT @lim OFFSET @off;

-- name: UpdateIssue :one
-- Same shape as UpdateAgent: narg for "absent or set", a flag for the one
-- value whose cleared state ('' description) is indistinguishable from absent.
-- No cwd parameter since 008: the column is a derived snapshot of
-- project.root_path and is only written at creation.
UPDATE issue
SET title = COALESCE(sqlc.narg('title'), title),
    description = CASE WHEN sqlc.arg('clear_description')::boolean THEN '' ELSE COALESCE(sqlc.narg('description'), description) END,
    default_agent_id = CASE WHEN sqlc.arg('unset_default_agent')::boolean THEN NULL ELSE COALESCE(sqlc.narg('default_agent_id'), default_agent_id) END,
    status = COALESCE(sqlc.narg('status'), status),
    auto_run = COALESCE(sqlc.narg('auto_run'), auto_run),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteIssue :exec
DELETE FROM issue WHERE id = @id;

-- name: DetachTasksFromIssue :exec
-- Deleting an issue never deletes runs: their issue_id is nulled so they stay
-- browsable as ordinary tasks.
UPDATE task SET issue_id = NULL WHERE issue_id = @issue_id;

-- name: ListTasksByIssue :many
SELECT * FROM task WHERE issue_id = @issue_id ORDER BY created_at ASC, id ASC;

-- name: CountActiveRuns :one
-- queued / dispatched / running runs under an issue.
SELECT count(*) FROM task
WHERE issue_id = @issue_id
  AND status IN ('queued', 'dispatched', 'running');

-- name: CountActiveAutoRunTasks :one
-- Guard for the idle auto-run scheduler: scheduler-created runs
-- (task.source = 'auto') that are still in flight in the workspace.
SELECT count(*) FROM task
WHERE workspace_id = @workspace_id
  AND source = 'auto'
  AND status IN ('queued', 'dispatched', 'running');

-- name: UpdateIssueStatusIfCurrent :execrows
-- Compare-and-set used by the system transitions; rows affected is 0 when the
-- issue already moved on, which callers treat as a no-op.
UPDATE issue SET status = sqlc.arg('new_status'), updated_at = now()
WHERE id = @id AND status = sqlc.arg('current_status');

-- name: LatestTerminalRun :one
-- The run whose terminal state decides where the issue goes: the most recently
-- finished one. status is one of completed|failed|cancelled.
SELECT status FROM task
WHERE issue_id = @issue_id
  AND status IN ('completed','failed','cancelled')
ORDER BY completed_at DESC, id DESC
LIMIT 1;

-- name: GetIssueSessionRef :one
-- agent_id -> session file name map for the runs that touched this issue.
SELECT session_ref FROM issue WHERE id = @issue_id;

-- name: SetIssueSessionRef :execrows
-- Records (or replaces) the session file of one agent on this issue. Only the
-- agent's own latest run wins; the key is the agent id so two agents on the
-- same issue keep separate sessions.
UPDATE issue
SET session_ref = jsonb_set(session_ref, ARRAY[@agent_id::text], to_jsonb(@filename::text))
WHERE id = @issue_id;

-- name: UpsertIssueContextUsage :one
-- One context-window sample for an (issue, agent) pair (12-13-context-usage-
-- ring): an issue's pi session is per agent (issue.session_ref), so the ring on
-- the issue page shows the selected agent's own session. NULL tokens/window is
-- a real value (pi reports null right after compaction) and overwrites the old
-- one; a later sample of any age simply wins because the stamp is taken after acquiring session locks.
INSERT INTO issue_context_usage (issue_id, agent_id, context_tokens, context_window, context_sampled_at)
VALUES (@issue_id, @agent_id, sqlc.narg('context_tokens')::bigint, sqlc.narg('context_window')::bigint, clock_timestamp())
ON CONFLICT (issue_id, agent_id) DO UPDATE
SET context_tokens = EXCLUDED.context_tokens,
    context_window = EXCLUDED.context_window,
    context_sampled_at = EXCLUDED.context_sampled_at
RETURNING *;

-- name: ListIssueContextUsage :many
-- Every agent's latest sample for one issue; the renderer picks the row for the
-- agent the composer currently targets.
SELECT * FROM issue_context_usage WHERE issue_id = @issue_id ORDER BY agent_id;

-- name: PauseExhaustedAutoRun :exec
UPDATE issue i SET auto_run = false, updated_at = now()
FROM task t
WHERE t.id = @task_id AND i.id = t.issue_id AND i.auto_run
  AND t.provider = 'codex' AND t.source = 'auto' AND t.status IN ('failed', 'cancelled')
  AND NOT EXISTS (SELECT 1 FROM task child WHERE child.parent_task_id = t.id);
