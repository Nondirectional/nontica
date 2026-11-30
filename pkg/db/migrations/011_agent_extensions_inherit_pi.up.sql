-- 011_agent_extensions_inherit_pi.up.sql
-- agent.extensions_inherit_pi: when true the daemon starts pi without
-- --no-extensions, so pi loads the runtime user's (~/.pi/agent/extensions,
-- settings packages) and the trusted task directory's (.pi/extensions)
-- extensions — hooks included, they are extension callbacks — plus pi's
-- builtin extensions (builtin:mcp, builtin:codemode, ...). Off by default:
-- extensions run JS inside the pi process, so inheriting them is an explicit
-- per-agent operator decision, independent of --approve (project trust).
ALTER TABLE agent ADD COLUMN IF NOT EXISTS extensions_inherit_pi BOOLEAN NOT NULL DEFAULT false;
