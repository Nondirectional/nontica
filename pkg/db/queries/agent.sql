-- Queries for the agent table.
-- Derived from Multica (https://github.com/multica-ai/multica).

-- name: CreateAgent :one
INSERT INTO agent (name, provider, model, thinking_level, runtime_id, max_concurrent_tasks)
VALUES (@name, @provider, @model, @thinking_level, @runtime_id, @max_concurrent_tasks)
RETURNING *;

-- name: GetAgent :one
SELECT * FROM agent WHERE id = @id;

-- name: GetAgentByName :one
SELECT * FROM agent WHERE name = @name ORDER BY created_at ASC LIMIT 1;

-- name: ListAgents :many
SELECT * FROM agent ORDER BY created_at DESC;

-- name: UpdateAgent :one
UPDATE agent
SET name = COALESCE(sqlc.narg('name'), name),
    model = COALESCE(sqlc.narg('model'), model),
    thinking_level = COALESCE(sqlc.narg('thinking_level'), thinking_level),
    runtime_id = COALESCE(sqlc.narg('runtime_id'), runtime_id),
    max_concurrent_tasks = COALESCE(sqlc.narg('max_concurrent_tasks'), max_concurrent_tasks),
    updated_at = now()
WHERE id = @id
RETURNING *;
