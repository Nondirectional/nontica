-- Project queries (11-29-workspace-project). A project is a workspace-scoped
-- code directory; task / issue rows derive their cwd from project.root_path.

-- name: ListProjects :many
SELECT * FROM project
WHERE workspace_id = @workspace_id
ORDER BY created_at DESC;

-- name: GetProject :one
SELECT * FROM project WHERE id = @id;

-- name: GetProjectInWorkspace :one
-- Workspace-scoped fetch for agent.project_id validation: a UUID that
-- exists under another workspace is indistinguishable from a missing one
-- (400, no existence leak) — same shape as GetAgentInWorkspace.
SELECT * FROM project WHERE id = @id AND workspace_id = @workspace_id;

-- name: ListProjectsByIDs :many
-- Batch fetch for the daemon claim path (buildClaimedTasks): one query for
-- every distinct project among the claimed tasks, instead of one per task.
SELECT * FROM project
WHERE id = ANY(@ids::uuid[]);

-- name: CreateProject :one
INSERT INTO project (workspace_id, name, root_path, default_agent_id, instruction, context_files)
VALUES (@workspace_id, @name, @root_path, sqlc.narg('default_agent_id'), @instruction, @context_files::jsonb)
RETURNING *;

-- name: UpdateProject :one
-- Same shape as UpdateAgent: narg = "absent or set", an explicit flag for the
-- values whose cleared state is indistinguishable from absent. instruction is
-- NOT NULL DEFAULT '' so COALESCE alone is enough ('' is a real value = no
-- instruction); context_files follows the set_skills pattern — the key present
-- in the PATCH body (even as []) replaces the whole list.
UPDATE project
SET name = COALESCE(sqlc.narg('name'), name),
    root_path = COALESCE(sqlc.narg('root_path'), root_path),
    default_agent_id = CASE WHEN sqlc.arg('clear_default_agent')::boolean THEN NULL ELSE COALESCE(sqlc.narg('default_agent_id'), default_agent_id) END,
    instruction = COALESCE(sqlc.narg('instruction'), instruction),
    context_files = CASE WHEN sqlc.arg('set_context_files')::boolean THEN sqlc.narg('context_files')::jsonb ELSE context_files END,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: GetProjectForShare :one
-- Transactional read for the task / issue create path: FOR SHARE keeps the
-- project row alive until the insert commits, so a concurrent DeleteProject
-- (which takes row locks via CountActiveTasksByProject + DELETE) serialises
-- against task creation instead of cascading the row out from under it.
SELECT * FROM project WHERE id = @id FOR SHARE;

-- name: GetProjectForUpdate :one
-- Transactional read for the delete path: mirrors GetWorkspaceForUpdate.
SELECT * FROM project WHERE id = @id FOR UPDATE;

-- name: DeleteProject :exec
-- Cascades to the project's tasks / issues and their messages / supplements
-- via the FKs created in 008. Callers must refuse while non-terminal tasks
-- exist — see CountActiveTasksByProject.
DELETE FROM project WHERE id = @id;

-- name: CountActiveTasksByProject :one
-- Guard for DeleteProject: queued / dispatched / running tasks would be
-- killed by the cascade mid-flight. (Issues under the project have no
-- non-task state to guard.)
SELECT count(*) FROM task
WHERE project_id = @project_id
  AND status IN ('queued', 'dispatched', 'running');

-- name: ClearDefaultAgent :execrows
-- DeleteAgent side effect (design §3.3): historical tasks keep the deleted
-- agent's id (no FK by convention), but a project must not keep pointing new
-- tasks at it. Runs in the DeleteAgent transaction, before the row is gone.
-- Scoped to the agent's workspace: agents are never referenced across
-- workspaces, and the workspace of the agent being deleted is known to the
-- caller.
UPDATE project
SET default_agent_id = NULL, updated_at = now()
WHERE default_agent_id = @agent_id AND workspace_id = @workspace_id;
