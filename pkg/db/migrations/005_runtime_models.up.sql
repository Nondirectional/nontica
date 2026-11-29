-- 005_runtime_models.up.sql
-- agent_runtime.models: the pi model list the daemon probed on that machine
-- (RPC get_available_models). '[]' = unknown (old daemon / probe failed).
ALTER TABLE agent_runtime ADD COLUMN IF NOT EXISTS models JSONB NOT NULL DEFAULT '[]';
