-- 003_task_context_files.up.sql
-- Task-level context files (11-28-task-context-files): reference material the
-- submitter attaches to a task. Shape on the wire and in this column is
-- [{path, content_base64}]; the daemon materialises them under
-- <cwd>/.nontica/context/ before starting the agent. NULL = no files.

ALTER TABLE task
    ADD COLUMN IF NOT EXISTS context_files JSONB;
