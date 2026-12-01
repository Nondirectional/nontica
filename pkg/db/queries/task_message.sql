-- Queries for task_message (append-only transcript).
-- Derived from Multica (https://github.com/multica-ai/multica),
-- pkg/db/queries/task_message.sql.

-- name: CreateTaskMessages :many
-- Batch insert in one statement: one commit per daemon flush instead of one
-- per message. Rows arrive as parallel arrays (same shape as Multica) because
-- content/output are routinely large and text[] elements are length-prefixed
-- by the wire protocol, so no double JSON escaping.
--
-- NULLIF reproduces the per-row NULL mapping: empty string means SQL NULL.
-- output_truncated is tri-state (NULL = the daemon did not measure it), which
-- is why it travels as text[] rather than bool[].
--
-- The caller must strip NUL bytes first: one NUL anywhere fails the whole
-- statement. Message ids are derived from a task-scoped idempotency key, so
-- ON CONFLICT (id) DO NOTHING makes retries harmless.
--
-- RETURNING * feeds the human-side ui:messages push: only the rows this
-- statement actually inserted come back, so a replayed batch (conflicting ids)
-- inserts nothing and is never broadcast twice.
WITH incoming AS (
    SELECT
        unnest(@ids::uuid[]) AS id,
        unnest(@seqs::int4[]) AS seq,
        unnest(@types::text[]) AS type,
        unnest(@tools::text[]) AS tool,
        unnest(@call_ids::text[]) AS call_id,
        unnest(@contents::text[]) AS content,
        unnest(@inputs::text[]) AS input,
        unnest(@outputs::text[]) AS output,
        unnest(@output_truncations::text[]) AS output_truncated
)
INSERT INTO task_message (
    id, task_id, seq, type, tool, call_id, content, input, output, output_truncated
)
SELECT
    m.id,
    @task_id::uuid,
    m.seq,
    m.type,
    NULLIF(m.tool, ''),
    NULLIF(m.call_id, ''),
    NULLIF(m.content, ''),
    NULLIF(m.input, '')::jsonb,
    NULLIF(m.output, ''),
    NULLIF(m.output_truncated, '')::boolean
FROM incoming AS m
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- name: ListTaskMessages :many
SELECT * FROM task_message
WHERE task_id = @task_id AND seq > @after_seq
ORDER BY seq ASC;

-- name: ListTaskMessagesDesc :many
-- Newest-first slice of one task's transcript for the tail-first replay:
-- after_seq NULL = no cursor yet (read from the newest row down), otherwise
-- only rows strictly older than the cursor. max_rows is limit+1 in the
-- caller: the (limit+1)-th row only proves more older content exists and
-- becomes the next cursor — it is never returned to the client.
SELECT * FROM task_message
WHERE task_id = @task_id AND (sqlc.narg('after_seq')::int4 IS NULL OR seq < sqlc.narg('after_seq'))
ORDER BY seq DESC
LIMIT @max_rows;

-- name: ListTaskTextMessages :many
-- The said text of one turn in seq order: what the follow-up excerpt renders
-- as the 助手 block (12-01-chat-followup-suggestions). Tool and thinking rows
-- are skipped on purpose — the excerpt is plain text and cheap.
SELECT * FROM task_message
WHERE task_id = @task_id AND type = 'text'
ORDER BY seq ASC;
