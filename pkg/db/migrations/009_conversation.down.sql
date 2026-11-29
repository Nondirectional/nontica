-- 009_conversation.down.sql
-- Structural rollback. Conversation rows are dropped with the table; task rows
-- keep everything except the link (conversation_id).

-- Triggers first: BEFORE ... UPDATE OF <col> depends on the columns.
DROP TRIGGER IF EXISTS task_conversation_project_check ON task;
DROP TRIGGER IF EXISTS conversation_project_workspace_check ON conversation;
DROP FUNCTION IF EXISTS assert_task_conversation_project();
DROP FUNCTION IF EXISTS assert_conversation_project_workspace();

-- Then the index, then the column it indexes (and its FK).
DROP INDEX IF EXISTS idx_task_conversation;
ALTER TABLE task DROP COLUMN IF EXISTS conversation_id;

DROP TABLE IF EXISTS conversation;
