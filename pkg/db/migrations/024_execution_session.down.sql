DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM execution_session WHERE provider='codex')
       OR EXISTS (SELECT 1 FROM agent_engine_config) THEN
        RAISE EXCEPTION 'cannot roll back 024 while Codex sessions or engine settings exist';
    END IF;
END;
$$;
DROP TRIGGER task_session_snapshot ON task;
DROP FUNCTION snapshot_task_session();
DROP TRIGGER conversation_session ON conversation;
DROP FUNCTION create_conversation_session();
ALTER TABLE task DROP COLUMN execution_session_id, DROP COLUMN session_generation, DROP COLUMN target_runtime_id, DROP COLUMN codex_submitted;
DROP TABLE execution_session;
DROP TRIGGER nino_engine_change ON agent;
DROP FUNCTION remember_nino_engine();
DROP TABLE agent_engine_config;
