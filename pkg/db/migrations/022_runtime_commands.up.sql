-- 022_runtime_commands.up.sql
-- pi command catalog per (runtime, agent, project, cwd)
-- (12-13-composer-slash-commands).
--
-- The composer's slash-command menu must list the commands pi can actually run
-- on the daemon machine: the runtime user's prompt templates / skills /
-- extension commands, the trusted project directory's `.pi/prompts|skills`, and
-- whatever the agent's `skills` / extension switches add. Only the daemon can
-- enumerate that, so the server caches the last probe answer per configuration
-- and serves it over REST (first paint) plus the `ui:commands` frame (live).
--
-- The natural key is a four-tuple whose project_id is NULL for a workspace-level
-- conversation. A PRIMARY KEY implies NOT NULL on every column, so this tuple
-- cannot be the primary key — and a plain UNIQUE index treats NULLs as distinct,
-- which would store one extra row per probe instead of collapsing them. The key
-- therefore lives in a UNIQUE NULLS NOT DISTINCT index (PostgreSQL 15+):
-- `ON CONFLICT (runtime_id, agent_id, project_id, cwd)` infers it, and the same
-- (runtime, agent, NULL project, cwd) report rewrites the existing row. This is
-- the only spelling that keeps project_id nullable and still upserts.
--
-- agent_id stays FK-free, the same convention as task.agent_id /
-- issue_context_usage.agent_id (008): a probe answer is a cache and must not
-- block (or cascade on) an agent deletion; the client simply stops asking.
-- Rows die with their runtime, so a daemon that goes away cannot leave a stale
-- catalog behind forever.
CREATE TABLE IF NOT EXISTS runtime_commands (
    runtime_id  UUID NOT NULL REFERENCES agent_runtime(id) ON DELETE CASCADE,
    agent_id    UUID NOT NULL,
    project_id  UUID,
    -- cwd is part of the key: changing a project's root_path is a different
    -- catalog (different .pi/ directory), and the old row is harmless.
    cwd         TEXT NOT NULL,
    commands    JSONB NOT NULL DEFAULT '[]',
    pi_version  TEXT NOT NULL DEFAULT '',
    fetched_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS runtime_commands_key
    ON runtime_commands (runtime_id, agent_id, project_id, cwd) NULLS NOT DISTINCT;
