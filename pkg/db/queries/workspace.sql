-- Workspace queries (11-29-workspace-project). A workspace is a human's
-- isolation scope: agents, projects and every task / issue live under exactly
-- one. It is a namespace, not an auth boundary (static server-level token).

-- name: ListWorkspaces :many
-- MVP: no pagination — the workspace count stays small and the desktop
-- switcher needs every row anyway.
SELECT * FROM workspace ORDER BY name ASC;

-- name: ListWorkspacesWithAutoRun :many
-- Workspaces whose idle auto-run schedule is switched on; the scheduler
-- ticks over these.
SELECT * FROM workspace
WHERE auto_run_config->>'enabled' = 'true'
ORDER BY name ASC;

-- name: GetWorkspace :one
SELECT * FROM workspace WHERE id = @id;

-- name: CreateWorkspace :one
INSERT INTO workspace (name)
VALUES (@name)
RETURNING *;

-- name: UpdateWorkspace :one
-- auto_run_config is a whole-value replace gated by a flag (same shape as
-- issue's clear_description): absence keeps the stored JSON untouched.
-- tool_model is nullable and clearable (12-11 §3.1): clear_tool_model sets
-- NULL, an omitted value keeps the column, anything else replaces it.
UPDATE workspace
SET name = COALESCE(sqlc.narg('name'), name),
    auto_run_config = CASE WHEN sqlc.arg('set_auto_run_config')::boolean THEN sqlc.narg('auto_run_config')::jsonb ELSE auto_run_config END,
    codex_tool_model = CASE WHEN @clear_codex_tool_model::boolean THEN NULL ELSE COALESCE(sqlc.narg('codex_tool_model'), codex_tool_model) END,
    tool_model = CASE WHEN sqlc.arg('clear_tool_model')::boolean THEN NULL ELSE COALESCE(sqlc.narg('tool_model'), tool_model) END,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteWorkspace :exec
-- Cascades to project / agent / task / issue / task_message / task_supplement
-- via the FKs created in 008. Callers must refuse while non-terminal tasks
-- exist — see CountActiveTasksByWorkspace.
DELETE FROM workspace WHERE id = @id;

-- name: GetWorkspaceForUpdate :one
-- Transactional read for the delete path: FOR UPDATE conflicts with the FK
-- key-share that a concurrent task insert takes on the workspace row, so a
-- task created between the active-count and the DELETE either lands before
-- the count (409) or blocks until the delete commits — never cascades
-- mid-flight.
SELECT * FROM workspace WHERE id = @id FOR UPDATE;

-- name: CountActiveTasksByWorkspace :one
-- Guard for DeleteWorkspace: queued / dispatched / running tasks would be
-- killed by the cascade mid-flight.
SELECT count(*) FROM task
WHERE workspace_id = @workspace_id
  AND status IN ('queued', 'dispatched', 'running');

-- name: LockAutoRunBudget :one
-- Serialize admissions without conflicting with foreign-key key-share locks.
SELECT auto_run_config FROM workspace WHERE id = @id FOR NO KEY UPDATE;
