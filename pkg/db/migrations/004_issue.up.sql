-- 004_issue.up.sql
-- Issue layer (11-28-issue-layer): a human-written request that tasks ("runs")
-- belong to. task.issue_id is deliberately a plain column, not a foreign key
-- (project convention, see 001_init); deleting an issue nulls the column in
-- the same transaction. NULL = a one-off task created through POST /api/tasks.

CREATE TABLE IF NOT EXISTS issue (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'open'
        CHECK (status IN ('open','in_progress','in_review','done')),
    default_agent_id UUID,                -- default agent for new runs; NULL = default agent
    cwd TEXT NOT NULL,                    -- shared by every run under the issue
    context_files JSONB NOT NULL DEFAULT '[]',  -- same {path, content_base64} shape as task.context_files
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_issue_status ON issue (status, updated_at DESC);

ALTER TABLE task
    ADD COLUMN IF NOT EXISTS issue_id UUID;

CREATE INDEX IF NOT EXISTS idx_task_issue ON task (issue_id, created_at);
