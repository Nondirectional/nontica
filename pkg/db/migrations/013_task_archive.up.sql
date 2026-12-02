ALTER TABLE task ADD COLUMN archived_at TIMESTAMPTZ;
CREATE INDEX task_archived_idx ON task (workspace_id, archived_at DESC);
