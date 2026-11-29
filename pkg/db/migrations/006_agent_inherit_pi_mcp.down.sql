-- 006_agent_inherit_pi_mcp.down.sql

ALTER TABLE agent DROP COLUMN IF EXISTS mcp_inherit_pi;
