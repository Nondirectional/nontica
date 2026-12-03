-- Comments are the timeline of an issue: member comments, agent run results
-- and status changes. Terminal task rows stay the source of truth for runs;
-- comments are the human-facing projection.

-- name: InsertIssueComment :one
INSERT INTO issue_comment (issue_id, author_type, type, body, agent_id, source_task_id, trigger_task_id, dispatch, parent_id)
VALUES (@issue_id, @author_type, @type, @body, @agent_id, @source_task_id, @trigger_task_id, @dispatch, @parent_id)
RETURNING *;

-- name: SetIssueCommentDispatch :one
-- Used by the queued and steered paths: the comment records the run that
-- absorbed it. Rows are always matched by id, so ErrNoRows is not expected.
UPDATE issue_comment
SET trigger_task_id = @trigger_task_id, dispatch = @dispatch
WHERE id = @id
RETURNING *;

-- name: ListIssueComments :many
SELECT * FROM issue_comment
WHERE issue_id = @issue_id
ORDER BY created_at ASC, id ASC
LIMIT @lim;

-- name: GetIssueComment :one
SELECT * FROM issue_comment
WHERE id = @id;

-- name: ListIssueCommentsByTask :many
SELECT * FROM issue_comment
WHERE source_task_id = @source_task_id
ORDER BY created_at ASC, id ASC;

-- name: GetFirstMemberComment :one
SELECT * FROM issue_comment
WHERE issue_id = @issue_id AND author_type = 'member'
ORDER BY created_at ASC, id ASC
LIMIT 1;

-- InsertIssueStatusChange writes the system row for an automated issue
-- transition. created_at is clock_timestamp() rather than the column default
-- now(): the transition is inserted in the same transaction as the run's
-- terminal comment, and now() is frozen at transaction start, so the random
-- uuid tie-break could otherwise place the status change BEFORE the result
-- it follows. clock_timestamp() is strictly later than every now() of the
-- same transaction, which keeps the timeline reading "result → transition".
-- name: InsertIssueStatusChange :one
INSERT INTO issue_comment (issue_id, author_type, type, body, created_at)
VALUES (@issue_id, 'system', 'status_change', @body, clock_timestamp())
RETURNING *;

-- name: AppendCoalescedComment :one
-- Folds a comment into a queued run. The status guard makes the write a CAS:
-- a run that was already claimed (or cancelled) between the read and this
-- update returns no row and the comment falls back to a new run.
UPDATE task
SET prompt = prompt || @addition,
    coalesced_comment_ids = array_append(coalesced_comment_ids, @comment_id)
WHERE id = @task_id AND status = 'queued'
RETURNING *;

-- name: UpdateIssueCommentBody :one
-- R5.4: the issue description is a read-only projection of the first member
-- comment, so PATCH description = edit that comment's body. Matched by id;
-- ErrNoRows is not expected (the caller loaded the row first).
UPDATE issue_comment
SET body = @body
WHERE id = @id
RETURNING *;

-- name: ListIssueCommentsByType :many
SELECT * FROM issue_comment
WHERE issue_id = @issue_id AND type = @type
ORDER BY created_at ASC, id ASC;
