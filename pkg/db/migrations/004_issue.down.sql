-- 004_issue.down.sql

DROP INDEX IF EXISTS idx_task_issue;
DROP INDEX IF EXISTS idx_issue_status;
ALTER TABLE task DROP COLUMN IF EXISTS issue_id;
DROP TABLE IF EXISTS issue;
