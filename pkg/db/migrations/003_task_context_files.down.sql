-- 003_task_context_files.down.sql

ALTER TABLE task
    DROP COLUMN IF EXISTS context_files;
