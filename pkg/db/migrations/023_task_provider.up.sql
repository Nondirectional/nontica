-- 023_task_provider.up.sql
-- 入队时固化 agent 的执行引擎：旧行按 Pi 回填，后续行默认 Pi。
-- agent 的 CHECK 放宽到 pi/codex；claim SQL 比较 task.provider 与 runtime.provider。
ALTER TABLE task ADD COLUMN IF NOT EXISTS provider TEXT NOT NULL DEFAULT 'pi';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'task_provider_check' AND conrelid = 'task'::regclass
    ) THEN
        ALTER TABLE task ADD CONSTRAINT task_provider_check CHECK (provider IN ('pi', 'codex'));
    END IF;
END;
$$;

ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_provider_check;
ALTER TABLE agent ADD CONSTRAINT agent_provider_check CHECK (provider IN ('pi', 'codex'));

CREATE INDEX IF NOT EXISTS idx_task_claim_provider ON task (provider, status, priority DESC, created_at);
