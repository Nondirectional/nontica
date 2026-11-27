-- name: CreateAgent :one
INSERT INTO agent (name, provider, model, thinking_level, runtime_id, max_concurrent_tasks, instruction)
VALUES (@name, @provider, @model, @thinking_level, @runtime_id, @max_concurrent_tasks, @instruction)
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
    -- COALESCE cannot tell "absent" from "explicitly cleared": the clear_*
    -- booleans are only true when the caller sent an empty string.
    model = CASE WHEN sqlc.arg('clear_model')::boolean THEN NULL ELSE COALESCE(sqlc.narg('model'), model) END,
    thinking_level = CASE WHEN sqlc.arg('clear_thinking_level')::boolean THEN NULL ELSE COALESCE(sqlc.narg('thinking_level'), thinking_level) END,
    runtime_id = CASE WHEN sqlc.arg('unset_runtime')::boolean THEN NULL ELSE COALESCE(sqlc.narg('runtime_id'), runtime_id) END,
    max_concurrent_tasks = COALESCE(sqlc.narg('max_concurrent_tasks'), max_concurrent_tasks),
    instruction = CASE WHEN sqlc.arg('clear_instruction')::boolean THEN NULL ELSE COALESCE(sqlc.narg('instruction'), instruction) END,
    updated_at = now()
WHERE id = @id
RETURNING *;
