-- 002_agent_capabilities.down.sql

ALTER TABLE agent
    DROP COLUMN IF EXISTS instruction,
    DROP COLUMN IF EXISTS skills,
    DROP COLUMN IF EXISTS mcp,
    DROP COLUMN IF EXISTS mcp_enabled;
