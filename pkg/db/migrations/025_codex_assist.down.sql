DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM task WHERE codex_skill IS NOT NULL)
       OR EXISTS (SELECT 1 FROM workspace WHERE codex_tool_model IS NOT NULL) THEN
        RAISE EXCEPTION 'cannot roll back 025 while Codex skill inputs or tool model settings exist';
    END IF;
END;
$$;
DELETE FROM runtime_commands c USING agent_runtime r
WHERE c.runtime_id=r.id AND (NOT c.catalog_ready OR r.provider='codex');
ALTER TABLE runtime_commands DROP COLUMN probe_id, DROP COLUMN catalog_ready;
ALTER TABLE task DROP CONSTRAINT task_codex_skill_target, DROP COLUMN codex_skill;
ALTER TABLE workspace DROP COLUMN codex_tool_model;
