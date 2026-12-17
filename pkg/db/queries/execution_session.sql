-- name: GetExecutionSession :one
SELECT * FROM execution_session WHERE id = @id;

-- name: GetConversationSession :one
SELECT * FROM execution_session WHERE conversation_id = @conversation_id AND workspace_id = @workspace_id;

-- name: GetIssueAgentSession :one
SELECT * FROM execution_session
WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND agent_id = @agent_id;

-- name: LockSessionConversation :exec
-- Match SendMessage's conversation -> session lock order before usage writes.
SELECT c.id FROM conversation c JOIN execution_session s ON s.conversation_id=c.id
WHERE s.id = @id FOR UPDATE OF c;

-- name: LockSessionIssue :exec
-- A first usage sample also takes a key share lock via the Issue FK. Match
-- comment dispatch by locking this parent before the session.
SELECT i.id FROM issue i JOIN execution_session s ON s.issue_id=i.id
WHERE s.id = @id FOR UPDATE OF i;

-- name: LockExecutionSession :one
SELECT * FROM execution_session WHERE id = @id FOR UPDATE;

-- name: BindExecutionSession :one
UPDATE execution_session SET runtime_id = @runtime_id, last_task_id = @last_task_id
WHERE id = @id AND generation = @generation
  AND (runtime_id IS NULL OR runtime_id = @runtime_id)
RETURNING *;

-- name: SessionHasActiveTask :one
SELECT EXISTS (
    SELECT 1 FROM task WHERE execution_session_id = @execution_session_id
      AND status IN ('queued','dispatched','running')
)::boolean;

-- name: SessionHasOtherClaim :one
SELECT EXISTS (
    SELECT 1 FROM task WHERE execution_session_id = @execution_session_id
      AND id <> @id AND status IN ('dispatched','running')
)::boolean;

-- name: RestartCodexSession :one
UPDATE execution_session
SET generation = generation + 1, runtime_id = NULL, last_task_id = NULL, thread_id = NULL, thread_state = 'fresh'
WHERE id = @id AND generation = @generation AND provider = 'codex'
RETURNING *;

-- name: CheckpointCodexSession :one
UPDATE execution_session SET thread_state = @thread_state, thread_id = @thread_id
WHERE id = @id AND provider = 'codex' AND generation = @generation AND runtime_id = @runtime_id
RETURNING *;

-- name: MarkCodexSubmitted :exec
UPDATE task SET codex_submitted = TRUE WHERE id = @id;

-- name: LockTaskForCheckpoint :one
SELECT * FROM task WHERE id = @id FOR UPDATE;

-- name: GetNextSessionModel :one
-- Match the first queued task's selector and claim order, including a
-- per-turn override that differs from the default stored on the session.
SELECT model, thinking_level FROM task
WHERE execution_session_id = @execution_session_id AND session_generation = @session_generation
  AND status = 'queued'
ORDER BY priority DESC, created_at, id LIMIT 1;

-- name: LockTaskIssue :exec
-- Comment dispatch takes issue -> task -> session locks. Complete/fail
-- must do the same before updating the task and appending a run comment.
SELECT i.id FROM issue i JOIN task t ON i.id=t.issue_id
WHERE t.id = @task_id FOR UPDATE OF i;

-- name: TryLockClaimIssue :one
-- A queue reader must skip a busy parent before touching its session.
SELECT id FROM issue WHERE id = @id FOR UPDATE SKIP LOCKED;
