-- Conversation queries (11-29-agent-chat). A conversation groups the tasks
-- that make up one chat inside a project; every message is one task that
-- resumes the conversation-level pi session file. Deleting = archiving.

-- name: CreateConversation :one
-- workspace_id is the project's own (the handler reads the project first and
-- the consistency trigger double-checks). agent_id has no FK on purpose.
INSERT INTO conversation (workspace_id, project_id, agent_id, title)
VALUES (@workspace_id, @project_id, @agent_id, @title)
RETURNING *;

-- name: GetConversation :one
SELECT * FROM conversation WHERE id = @id;

-- name: GetConversationInWorkspace :one
-- Workspace-scoped fetch for the human API: a UUID that exists but belongs to
-- another workspace is indistinguishable from a missing one (404, no leak).
SELECT * FROM conversation WHERE id = @id AND workspace_id = @workspace_id;

-- name: GetConversationForUpdate :one
-- Transactional read for the send / archive paths: serialises concurrent
-- senders on the same conversation so the "one active task per conversation"
-- guard (ConversationHasActiveTask) cannot be raced by two parallel inserts.
SELECT * FROM conversation WHERE id = @id AND workspace_id = @workspace_id FOR UPDATE;

-- name: ListConversations :many
-- Conversations of one workspace, most recently active first; project_id is an
-- optional filter for the sidebar. archived is a tri-state since 013 and its
-- UNSET default differs from ListTasks on purpose: NULL lists only active rows
-- (every existing caller — the desktop sidebar and ui snapshot — expects
-- exactly that), false is the same, true lists only archived rows
-- newest-archived-first (restore picker and CLI --archived).
SELECT sqlc.embed(c), s.provider FROM conversation c
JOIN execution_session s ON s.conversation_id = c.id AND s.workspace_id = c.workspace_id
WHERE c.workspace_id = @workspace_id
  AND ((sqlc.narg('archived')::boolean IS NULL AND archived_at IS NULL)
       OR (sqlc.narg('archived')::boolean IS NOT NULL AND (archived_at IS NOT NULL) = sqlc.narg('archived')::boolean))
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY CASE WHEN sqlc.narg('archived')::boolean IS TRUE THEN archived_at END DESC NULLS LAST, updated_at DESC, c.id
LIMIT @lim OFFSET @off;

-- name: ListConversationTasks :many
-- Every task of one conversation in creation order: the transcript replay
-- concatenates them in this order.
SELECT * FROM task WHERE conversation_id = @conversation_id ORDER BY created_at, id;

-- name: ListConversationTasksDesc :many
-- Same as ListConversationTasks but newest first: the tail-first replay
-- (11-30-fix-conversation-replay-truncation) fills its capped window from the
-- latest turn backwards, then reverses the buffer before responding.
SELECT * FROM task WHERE conversation_id = @conversation_id ORDER BY created_at DESC, id DESC;

-- name: UpdateConversationTitle :one
-- A human rename: title_state becomes 'user' so a model-generated title that
-- lands afterwards can never overwrite it (12-11 §3.3).
UPDATE conversation SET title = @title, title_state = 'user', updated_at = now()
WHERE id = @id
RETURNING *;

-- name: SetConversationPendingTitle :one
-- First turn of a conversation (12-11 D2): store the first-line fallback
-- immediately — the list never shows an empty title — and mark it pending so
-- the workspace's tool model may replace it. Only the send path calls this,
-- and only when the conversation has no title yet.
UPDATE conversation SET title = @title, title_state = 'pending', updated_at = now()
WHERE id = @id
RETURNING *;

-- name: SetConversationGeneratedTitle :one
-- Model-generated title, conditional on the row still being pending: a
-- concurrent human rename ('user') or an earlier generation ('auto') matches
-- zero rows, which the handler answers with 409 to the daemon.
UPDATE conversation SET title = @title, title_state = 'auto', updated_at = now()
WHERE id = @id AND title_state = 'pending'
RETURNING *;

-- name: ListConversationsTitlePending :many
-- Claim-time batch (12-11 §3.2): which of these conversations still want a
-- model title. Zero ids means the caller skips the query entirely.
SELECT * FROM conversation
WHERE id = ANY(@ids::uuid[]) AND title_state = 'pending';

-- name: GetFirstTaskID :one
-- The earliest task of one conversation: the only turn allowed to carry a
-- model title generation (12-11) and the one whose failure/cancel retires the
-- pending title.
SELECT id FROM task
WHERE conversation_id = @conversation_id
ORDER BY created_at, id
LIMIT 1;

-- name: SetConversationTitleStateUser :one
-- Converge a pending title when the first turn ended without completing
-- (12-11 D2): no generation will ever come, so the row must stop advertising
-- one. The first-line fallback is already stored and updated_at is left alone
-- (the terminal touch already bumped it). Zero rows = already converged or a
-- human rename won the race.
UPDATE conversation SET title_state = 'user'
WHERE id = @id AND title_state = 'pending'
RETURNING *;

-- name: ListFirstTaskIDsByConversation :many
-- Claim-time batch (12-11 §3.2): the earliest task of each conversation, so
-- only the FIRST turn ever triggers a title generation run.
SELECT DISTINCT ON (conversation_id) conversation_id, id FROM task
WHERE conversation_id = ANY(@ids::uuid[])
ORDER BY conversation_id, created_at, id;

-- name: TouchConversation :execrows
-- Bump updated_at so the sidebar sorts by last activity. Called when a task
-- joins the conversation and when a conversation task reaches a terminal state.
UPDATE conversation SET updated_at = now() WHERE id = @id;

-- name: ArchiveConversation :one
-- Soft delete: the row and the task transcripts stay readable through the API.
UPDATE conversation SET archived_at = now(), updated_at = now()
WHERE id = @id AND archived_at IS NULL
RETURNING *;

-- name: RestoreConversation :one
-- Un-archives only an archived row; a never-archived conversation matches zero
-- rows so the handler can answer 404. updated_at moves so the restored row
-- re-enters the active list at the top.
UPDATE conversation SET archived_at = NULL, updated_at = now()
WHERE id = @id AND archived_at IS NOT NULL
RETURNING *;

-- name: CountActiveConversationsByAgent :one
-- Guard for DeleteAgent: unarchived conversations keep the agent as their
-- fixed identity (PRD D2), so the agent may only go once they are archived.
SELECT count(*) FROM conversation WHERE agent_id = @agent_id AND archived_at IS NULL;

-- name: ConversationHasActiveTask :one
-- Guard for SendMessage / ArchiveConversation: one active task per
-- conversation (PRD D7) — the conversation-level session file cannot be
-- opened by two pi processes at once.
SELECT EXISTS (
    SELECT 1 FROM task
    WHERE conversation_id = @conversation_id AND status IN ('queued', 'dispatched', 'running')
) AS has_active;

-- name: UpdateConversationContextUsage :one
-- One context-window sample for a conversation (12-13-context-usage-ring).
-- The daemon asks pi for get_session_stats while a run is alive and reports the
-- contextUsage block here. NULL tokens/window is a real value — pi reports null
-- right after compaction until a fresh assistant response lands — so the sample
-- overwrites whatever was there and the stamp is taken after acquiring session locks.
UPDATE conversation
SET context_tokens = sqlc.narg('context_tokens')::bigint,
    context_window = sqlc.narg('context_window')::bigint,
    context_sampled_at = clock_timestamp()
WHERE id = @id
RETURNING *;

-- name: ListActiveConversationTurns :many
-- Reconnect must restore live controls without loading closed transcripts or
-- mixing conversation history into the paged task list.
-- Full attachment metadata comes from the selected conversation's REST
-- replay. Keep context_files (base64), result and suggestions out of this
-- workspace-wide query, including the transfer from Postgres.
SELECT id, agent_id, workspace_id, project_id, conversation_id, provider,
       runtime_id, target_runtime_id, session_generation, status, source,
       prompt, cwd, priority, model, thinking_level, attempt, max_attempts,
       created_at, dispatched_at, started_at, cancel_requested_at
FROM task WHERE workspace_id = @workspace_id
  AND conversation_id IS NOT NULL AND status IN ('queued','dispatched','running')
ORDER BY created_at, id;
