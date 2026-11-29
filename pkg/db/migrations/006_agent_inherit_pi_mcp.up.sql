-- 006_agent_inherit_pi_mcp.up.sql
-- agent.mcp_inherit_pi: when true the daemon starts pi without --no-mcp, so
-- pi loads the runtime user's ~/.pi/agent/mcp.json (and the trusted task
-- directory's .pi/mcp.json) itself. Off by default; independent of the
-- per-agent server list (mcp / mcp_enabled), which still goes through the
-- generated extension.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS mcp_inherit_pi BOOLEAN NOT NULL DEFAULT false;
