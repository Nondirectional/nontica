-- Queries for task_supplement (steering messages).
-- Derived from Multica (https://github.com/multica-ai/multica) supplement flow.

-- name: CreateSupplement :one
INSERT INTO task_supplement (task_id, message)
VALUES (@task_id, @message)
RETURNING *;

-- name: CreateCodexSupplement :one
-- A Codex steer must not land after the task left running. The task row is
-- locked first so a concurrent terminal transition waits, and the running
-- guard is rechecked under that lock. Pi keeps CreateSupplement unchanged.
WITH locked_task AS (
    SELECT id
    FROM task
    WHERE id = @task_id::uuid
      AND provider = 'codex'
      AND status = 'running'
    FOR UPDATE
)
INSERT INTO task_supplement (task_id, message)
SELECT id, @message::text
FROM locked_task
RETURNING *;

-- name: ClaimPendingSupplements :many
-- Hands every pending supplement of a running task to the daemon and returns it.
-- delivered_at is the claim marker and prevents repeated delivery. Pi keeps
-- its immediate delivered status; Codex stays pending until the daemon acks
-- that the steer reached the turn, so it is never briefly shown as delivered.
-- The task-status guard is inside the UPDATE: supplements for a task that is no
-- longer running are never handed to the daemon (it would have nothing to steer).
UPDATE task_supplement s
SET status = CASE WHEN t.provider = 'codex' THEN 'pending' ELSE 'delivered' END,
    delivered_at = now()
FROM task t
WHERE t.id = s.task_id
  AND t.source <> 'auto'
  AND t.status = 'running'
  AND s.task_id = @task_id
  AND s.status = 'pending'
  AND s.delivered_at IS NULL
RETURNING s.*;

-- name: AckSupplement :one
-- Pi keeps the original overwrite-any-status contract. A Codex row is only
-- acked while claimed but unconfirmed, so a delayed ack cannot overwrite a
-- rejection performed after the task finished.
UPDATE task_supplement s
SET status = @status::text
FROM task t
WHERE t.id = s.task_id
  AND s.id = @id
  AND (
      t.provider <> 'codex'
      OR (s.status = 'pending' AND s.delivered_at IS NOT NULL)
  )
RETURNING s.*;

-- name: RejectPendingSupplementsForTask :execrows
UPDATE task_supplement
SET status = 'rejected'
WHERE task_id = @task_id AND status = 'pending';

-- name: CountPendingSupplements :one
SELECT count(*)::bigint FROM task_supplement
WHERE task_id = @task_id AND status = 'pending';
