-- Queries for task_supplement (steering messages).
-- Derived from Multica (https://github.com/multica-ai/multica) supplement flow.

-- name: CreateSupplement :one
INSERT INTO task_supplement (task_id, message)
VALUES (@task_id, @message)
RETURNING *;

-- name: ClaimPendingSupplements :many
-- Marks every pending supplement of a running task as delivered and returns it.
-- The task-status guard is inside the UPDATE: supplements for a task that is no
-- longer running are never handed to the daemon (it would have nothing to steer).
UPDATE task_supplement
SET status = 'delivered', delivered_at = now()
WHERE task_id = @task_id
  AND status = 'pending'
  AND EXISTS (
      SELECT 1 FROM task t WHERE t.id = @task_id AND t.status = 'running'
  )
RETURNING *;

-- name: AckSupplement :one
UPDATE task_supplement
SET status = @status
WHERE id = @id
RETURNING *;

-- name: RejectPendingSupplementsForTask :execrows
UPDATE task_supplement
SET status = 'rejected'
WHERE task_id = @task_id AND status = 'pending';

-- name: CountPendingSupplements :one
SELECT count(*)::bigint FROM task_supplement
WHERE task_id = @task_id AND status = 'pending';
