-- 021_context_usage.up.sql
-- Context-window usage sampling for the composer ring
-- (12-13-context-usage-ring).
--
-- The daemon asks pi for get_session_stats while a run is alive and reports
-- get_session_stats.data.contextUsage back. Two shapes, because a conversation
-- has exactly one pi session (conversation-<id>.jsonl) while an issue has one
-- session PER AGENT (issue.session_ref is keyed by agent).
--
-- All three conversation columns are nullable on purpose: a row that was never
-- sampled carries no value, and pi itself reports tokens/percent as null right
-- after compaction. NULL therefore means "unknown, show a placeholder" — never
-- "0% used".
ALTER TABLE conversation
    ADD COLUMN IF NOT EXISTS context_tokens     BIGINT,
    ADD COLUMN IF NOT EXISTS context_window     BIGINT,
    ADD COLUMN IF NOT EXISTS context_sampled_at TIMESTAMPTZ;

-- agent_id stays FK-free, the same convention as task.agent_id /
-- conversation.agent_id / issue.default_agent_id (008): archived transcripts
-- must survive an agent deletion. Rows die with their issue.
CREATE TABLE IF NOT EXISTS issue_context_usage (
    issue_id            UUID NOT NULL REFERENCES issue(id) ON DELETE CASCADE,
    agent_id            UUID NOT NULL,
    context_tokens      BIGINT,
    context_window      BIGINT,
    context_sampled_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, agent_id)
);
