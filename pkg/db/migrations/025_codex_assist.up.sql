-- Existing tool_model values remain Pi selectors. Codex uses native model IDs.
ALTER TABLE workspace ADD COLUMN codex_tool_model text;
ALTER TABLE task ADD COLUMN codex_skill jsonb,
    ADD CONSTRAINT task_codex_skill_target CHECK (
        codex_skill IS NULL OR (provider='codex' AND target_runtime_id IS NOT NULL AND
            (codex_skill->>'runtime_id' = target_runtime_id::text) IS TRUE)
    );

-- A refresh reserves the cache key before dispatch. Keep the previous result
-- visible until the new answer arrives. A placeholder alone is not a catalog.
ALTER TABLE runtime_commands
    ADD COLUMN probe_id text NOT NULL DEFAULT '',
    ADD COLUMN catalog_ready boolean NOT NULL DEFAULT true;
