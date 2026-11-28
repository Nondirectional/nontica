-- Issue queries (11-28-issue-layer). The issue row carries the human-facing
-- status; the task rows under it are the runs. Status advancement lives in
-- internal/service/issue.go, in the same transaction as the task transition.

-- name: CreateIssue :one
INSERT INTO issue (title, description, status, default_agent_id, cwd, context_files)
VALUES (@title, @description, @status, @default_agent_id, @cwd, @context_files::jsonb)
RETURNING *;

-- name: GetIssue :one
SELECT * FROM issue WHERE id = @id;

-- name: ListIssues :many
SELECT * FROM issue
WHERE (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
ORDER BY updated_at DESC
LIMIT @lim OFFSET @off;

-- name: UpdateIssue :one
-- Same shape as UpdateAgent: narg for "absent or set", a flag for the one
-- value whose cleared state ('' description) is indistinguishable from absent.
UPDATE issue
SET title = COALESCE(sqlc.narg('title'), title),
    description = CASE WHEN sqlc.arg('clear_description')::boolean THEN '' ELSE COALESCE(sqlc.narg('description'), description) END,
    default_agent_id = CASE WHEN sqlc.arg('unset_default_agent')::boolean THEN NULL ELSE COALESCE(sqlc.narg('default_agent_id'), default_agent_id) END,
    cwd = COALESCE(sqlc.narg('cwd'), cwd),
    status = COALESCE(sqlc.narg('status'), status),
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
