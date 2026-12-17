-- name: CreateAgent :one
-- project_id is the agent's optional project binding (12-08-agent-project-binding):
-- NULL = workspace-level (the workspace agent / Nino is always NULL).
INSERT INTO agent (workspace_id, project_id, name, provider, model, thinking_level, runtime_id, max_concurrent_tasks, instruction, skills, mcp, mcp_enabled, mcp_inherit_pi, extensions_inherit_pi, followup_suggestions, system_key)
VALUES (@workspace_id, @project_id, @name, @provider, @model, @thinking_level, @runtime_id, @max_concurrent_tasks, @instruction, @skills::jsonb, @mcp::jsonb, @mcp_enabled, @mcp_inherit_pi, @extensions_inherit_pi, @followup_suggestions, @system_key)
RETURNING *;

-- name: GetAgent :one
SELECT * FROM agent WHERE id = @id;

-- name: GetAgentInWorkspace :one
-- Workspace-scoped fetch for the human API: a UUID that exists but belongs to
-- another workspace is indistinguishable from a missing one (404, no leak).
SELECT * FROM agent WHERE id = @id AND workspace_id = @workspace_id;

-- name: GetAgentBySystemKey :one
-- Identity of a server-owned agent (e.g. the workspace agent 'nino'), scoped
-- to one workspace: Nino is per-workspace since 008. The (workspace_id,
-- system_key) partial unique index guarantees at most one row; ErrNoRows =
-- not created yet.
SELECT * FROM agent WHERE workspace_id = @workspace_id AND system_key = @system_key;

-- name: ListAgents :many
-- The workspace agent (system_key set) always sorts first, user agents after
-- it by created_at descending. Scoped to one workspace — agents are never
-- listed across workspaces.
SELECT * FROM agent WHERE workspace_id = @workspace_id
ORDER BY (system_key IS NULL), created_at DESC;

-- name: UpdateAgent :one
UPDATE agent
SET provider = CASE WHEN system_key = 'nino' THEN COALESCE(sqlc.narg('provider')::text, provider) ELSE provider END,
    name = COALESCE(sqlc.narg('name'), name),
    -- COALESCE cannot tell "absent" from "explicitly cleared": the clear_*
    -- booleans are only true when the caller sent an empty string.
    model = CASE WHEN sqlc.arg('clear_model')::boolean THEN NULL ELSE COALESCE(sqlc.narg('model'), model) END,
    thinking_level = CASE WHEN sqlc.arg('clear_thinking_level')::boolean THEN NULL ELSE COALESCE(sqlc.narg('thinking_level'), thinking_level) END,
    runtime_id = CASE WHEN sqlc.arg('unset_runtime')::boolean THEN NULL ELSE COALESCE(sqlc.narg('runtime_id'), runtime_id) END,
    -- project_id follows the same three-state rule as runtime_id: absent key
    -- keeps the binding, '' raises unset_project (unbind), a real id rebinds.
    -- A plain COALESCE would swallow the '' → NULL unbind (the historical
    -- runtime_id bug), so the flag is required.
    project_id = CASE WHEN sqlc.arg('unset_project')::boolean THEN NULL ELSE COALESCE(sqlc.narg('project_id'), project_id) END,
    max_concurrent_tasks = COALESCE(sqlc.narg('max_concurrent_tasks'), max_concurrent_tasks),
    instruction = CASE WHEN sqlc.arg('clear_instruction')::boolean THEN NULL ELSE COALESCE(sqlc.narg('instruction'), instruction) END,
    -- JSONB lists are replaced whole: set_skills / set_mcp are true only when
    -- the key was present in the PATCH body (an empty array is a real value).
    skills = CASE WHEN sqlc.arg('set_skills')::boolean THEN sqlc.narg('skills')::jsonb ELSE skills END,
    mcp = CASE WHEN sqlc.arg('set_mcp')::boolean THEN sqlc.narg('mcp')::jsonb ELSE mcp END,
    mcp_enabled = COALESCE(sqlc.narg('mcp_enabled'), mcp_enabled),
    mcp_inherit_pi = COALESCE(sqlc.narg('mcp_inherit_pi'), mcp_inherit_pi),
    extensions_inherit_pi = COALESCE(sqlc.narg('extensions_inherit_pi'), extensions_inherit_pi),
    followup_suggestions = COALESCE(sqlc.narg('followup_suggestions'), followup_suggestions),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteAgent :exec
-- Deletes the row only. task.agent_id has no foreign key (deliberately:
-- historical tasks keep their agent_id), so callers must refuse to delete an
-- agent that still has non-terminal tasks — see CountActiveTasksByAgent.
DELETE FROM agent
WHERE id = @id;

-- name: ListAgentsByProject :many
-- Agents bound to one project. DeleteProject reads them BEFORE the delete
-- (the FK ON DELETE SET NULL empties project_id during it) and re-broadcasts
-- each agent AFTER the commit, so UI stores drop the stale project name.
SELECT * FROM agent WHERE project_id = @project_id;

-- name: CountActiveTasksByAgent :one
-- Non-terminal tasks that would be orphaned (never claimed, never failed) if
-- the agent row disappeared: ClaimNextTask's EXISTS requires the agent row.
SELECT count(*)
FROM task
WHERE agent_id = @agent_id
  AND status IN ('queued', 'dispatched', 'running');


-- name: GetAgentForUpdate :one
SELECT * FROM agent WHERE id = @id FOR UPDATE;

-- name: GetEngineConfig :one
SELECT * FROM agent_engine_config WHERE agent_id = @agent_id AND provider = @provider;
