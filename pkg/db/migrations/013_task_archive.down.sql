DROP INDEX IF EXISTS task_archived_idx;
ALTER TABLE task DROP COLUMN IF EXISTS archived_at;
