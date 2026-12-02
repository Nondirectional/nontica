-- 014_idle_auto_run.up.sql
-- Idle auto-run (闲时自动推进 issue).
--
-- issue.auto_run      marks an issue as eligible for automatic advancement
--                     while its workspace is idle.
-- workspace.auto_run_config
--                     JSON schedule: {"enabled","timezone","max_in_flight","busy"}.
--                     Validated in the Go layer (internal/handler/autorun.go).
-- task.source 'auto'  distinguishes scheduler-created runs from api/cli ones
--                     (column is TEXT since 001; only the CHECK changes).

ALTER TABLE issue ADD COLUMN auto_run BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE workspace ADD COLUMN auto_run_config JSONB NOT NULL DEFAULT '{}';
ALTER TABLE task DROP CONSTRAINT task_source_check;
ALTER TABLE task ADD CONSTRAINT task_source_check
    CHECK (source IN ('api','cli','auto'));
