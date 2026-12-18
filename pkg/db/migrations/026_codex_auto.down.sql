DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM task WHERE provider = 'codex' AND source = 'auto'
               AND status IN ('queued','dispatched','running')) THEN
        RAISE EXCEPTION 'drain unattended Codex tasks before reverting 026';
    END IF;
END $$;
ALTER TABLE agent_runtime DROP COLUMN codex_auto;
