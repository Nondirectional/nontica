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
-- Active (unarchived) conversations of one workspace, most recently active
-- first; project_id is an optional filter for the sidebar.
SELECT * FROM conversation
WHERE workspace_id = @workspace_id
  AND archived_at IS NULL
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
ORDER BY updated_at DESC, id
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
UPDATE conversation SET title = @title, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: TouchConversation :execrows
-- Bump updated_at so the sidebar sorts by last activity. Called when a task
-- joins the conversation and when a conversation task reaches a terminal state.
UPDATE conversation SET updated_at = now() WHERE id = @id;

-- name: ArchiveConversation :one
-- Soft delete: the row and the task transcripts stay readable through the API.
UPDATE conversation SET archived_at = now(), updated_at = now()
WHERE id = @id AND archived_at IS NULL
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
