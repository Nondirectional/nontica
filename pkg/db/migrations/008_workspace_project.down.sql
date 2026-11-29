-- 008_workspace_project.down.sql
-- Structural rollback only. Rows truncated (and columns dropped) by the up
-- migration are NOT restored — there is no way to reconstruct them.

-- Triggers first: BEFORE ... UPDATE OF <col> makes each trigger depend on
-- those columns, so dropping a column under a live trigger fails with 2BP01.
DROP TRIGGER IF EXISTS task_project_workspace_check ON task;
DROP TRIGGER IF EXISTS issue_project_workspace_check ON issue;

-- Then the indexes (a column with a live index cannot be dropped either).
DROP INDEX IF EXISTS idx_issue_workspace;
DROP INDEX IF EXISTS idx_issue_project;
DROP INDEX IF EXISTS idx_task_workspace;
DROP INDEX IF EXISTS idx_task_project;

-- FK-bearing columns next: dropping them removes the references that would
-- otherwise block the table drops below.
ALTER TABLE issue DROP COLUMN IF EXISTS workspace_id;
ALTER TABLE issue DROP COLUMN IF EXISTS project_id;
ALTER TABLE task DROP COLUMN IF EXISTS workspace_id;
ALTER TABLE task DROP COLUMN IF EXISTS project_id;

-- The message / supplement FKs added by the up file go first (drop order is
-- constraints → columns → tables).
ALTER TABLE task_message DROP CONSTRAINT IF EXISTS task_message_task_fkey;
ALTER TABLE task_supplement DROP CONSTRAINT IF EXISTS task_supplement_task_fkey;

-- Restore the pre-008 agent shape (007): global system_key identity.
-- The unique index can only be rebuilt when no two workspaces both created
-- a workspace agent (the per-workspace partial index allows exactly that),
-- so the agent table is emptied first — the up file already declared the
-- existing rows forfeit (structural rollback only).
TRUNCATE agent;
DROP INDEX IF EXISTS idx_agent_workspace;
DROP INDEX IF EXISTS agent_workspace_system_key;
ALTER TABLE agent DROP COLUMN IF EXISTS workspace_id;
CREATE UNIQUE INDEX IF NOT EXISTS agent_system_key_key
    ON agent (system_key) WHERE system_key IS NOT NULL;

-- Dropping project also drops its trigger and indexes; workspace follows.
-- (sqlc parses this down file before 008 up, so these IF EXISTS drops of
-- not-yet-created tables must stay in the proven DROP TABLE IF EXISTS form.)
DROP TABLE IF EXISTS project;
DROP TABLE IF EXISTS workspace;

DROP FUNCTION IF EXISTS assert_task_project_workspace();
DROP FUNCTION IF EXISTS assert_issue_project_workspace();
DROP FUNCTION IF EXISTS assert_project_default_agent_workspace();
