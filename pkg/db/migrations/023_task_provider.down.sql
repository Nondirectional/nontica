-- 023_task_provider.down.sql
-- 回滚会删除 provider 并恢复只接受 Pi 的约束，因此任何 Codex 信息都必须
-- 显式清理后才能继续，包括终态任务历史。
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM task
        WHERE provider = 'codex'
    ) THEN
        RAISE EXCEPTION 'cannot roll back 023: Codex tasks exist; delete them first';
    END IF;
    IF EXISTS (SELECT 1 FROM agent WHERE provider = 'codex') THEN
        RAISE EXCEPTION 'cannot roll back 023: Codex agents exist; delete them first';
    END IF;
    IF EXISTS (SELECT 1 FROM agent_runtime WHERE provider = 'codex') THEN
        RAISE EXCEPTION 'cannot roll back 023: Codex runtimes exist; delete them first';
    END IF;
END;
$$;

DROP INDEX IF EXISTS idx_task_claim_provider;
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_provider_check;
ALTER TABLE agent ADD CONSTRAINT agent_provider_check CHECK (provider IN ('pi'));
ALTER TABLE task DROP CONSTRAINT IF EXISTS task_provider_check;
ALTER TABLE task DROP COLUMN IF EXISTS provider;
