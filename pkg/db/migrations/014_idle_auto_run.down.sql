-- 014_idle_auto_run.down.sql
-- Structural rollback. The restored CHECK only accepts api/cli, so the downgrade
-- refuses while any scheduler-created run exists (terminal rows included —
-- the constraint validates the whole table); delete those tasks first.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM task WHERE source = 'auto') THEN
        RAISE EXCEPTION 'cannot roll back 014: auto-run tasks exist; delete them first';
    END IF;
END;
$$;

ALTER TABLE task DROP CONSTRAINT IF EXISTS task_source_check;
ALTER TABLE task ADD CONSTRAINT task_source_check
    CHECK (source IN ('api','cli'));
ALTER TABLE workspace DROP COLUMN IF EXISTS auto_run_config;
ALTER TABLE issue DROP COLUMN IF EXISTS auto_run;
