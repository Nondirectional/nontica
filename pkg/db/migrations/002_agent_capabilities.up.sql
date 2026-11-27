-- 002_agent_capabilities.up.sql
-- Agent capabilities v1: per-agent system-prompt instruction (consumed by the
-- daemon via --append-system-prompt) plus reserved columns for v2 (skills,
-- MCP). v1 code never reads or writes skills / mcp / mcp_enabled.

ALTER TABLE agent
    ADD COLUMN IF NOT EXISTS instruction  TEXT,
    ADD COLUMN IF NOT EXISTS skills       JSONB,
    ADD COLUMN IF NOT EXISTS mcp          JSONB,
    ADD COLUMN IF NOT EXISTS mcp_enabled  BOOLEAN NOT NULL DEFAULT false;
