DROP INDEX IF EXISTS agent_system_key_key;
ALTER TABLE agent DROP COLUMN IF EXISTS system_key;
