-- 001_init.up.sql
-- Initial schema for nontica.
--
-- Derived from Multica (https://github.com/multica-ai/multica),
-- Copyright Index Labs (Hong Kong) Limited.
--
-- Notes:
--   * No foreign keys by design (matches Multica's convention); integrity is
--     enforced by the application layer. Only indexes are created.
--   * task.status is the coarse lifecycle; task.failure_reason carries the
--     vocabulary and is intentionally kept separate.

CREATE TABLE agent (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT 'pi' CHECK (provider IN ('pi')),
    model TEXT,
    thinking_level TEXT,
    runtime_id UUID,                       -- bound runtime; NULL = any online runtime
    max_concurrent_tasks INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_runtime (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    daemon_id TEXT NOT NULL,               -- machine-level stable ID (~/.nontica/daemon.id)
    provider TEXT NOT NULL DEFAULT 'pi',
    device_name TEXT,
    cli_version TEXT,
    status TEXT NOT NULL DEFAULT 'offline' CHECK (status IN ('online','offline')),
    last_seen_at TIMESTAMPTZ,
    max_concurrent_tasks INT NOT NULL DEFAULT 4,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (daemon_id, provider)
);

CREATE TABLE task (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    agent_id UUID NOT NULL,
    runtime_id UUID,
    source TEXT NOT NULL DEFAULT 'api' CHECK (source IN ('api','cli')),
    status TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued','dispatched','running','completed','failed','cancelled')),
    priority INT NOT NULL DEFAULT 0,
    prompt TEXT NOT NULL,
    cwd TEXT NOT NULL,
    model TEXT,                            -- overrides agent.model
    thinking_level TEXT,
    session_id TEXT,                       -- pi session JSONL path
    work_dir TEXT,
    attempt INT NOT NULL DEFAULT 1,
    max_attempts INT NOT NULL DEFAULT 2,
    parent_task_id UUID,
    failure_reason TEXT,
    result JSONB,
    error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    dispatched_at TIMESTAMPTZ,
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    cancel_requested_at TIMESTAMPTZ
);

CREATE INDEX idx_task_claim ON task (runtime_id, status, priority DESC, created_at);
CREATE INDEX idx_task_active ON task (agent_id, status);

CREATE TABLE task_message (
    id UUID PRIMARY KEY,
    task_id UUID NOT NULL,
    seq INT NOT NULL,
    type TEXT NOT NULL,                    -- text|thinking|tool_use|tool_result|status|error
    tool TEXT,
    call_id TEXT,
    content TEXT,
    input JSONB,
    output TEXT,
    output_truncated BOOLEAN,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (task_id, seq)
);
CREATE INDEX idx_task_message_task ON task_message (task_id, seq);

CREATE TABLE task_supplement (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    task_id UUID NOT NULL,
    message TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','delivered','rejected')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    delivered_at TIMESTAMPTZ
);
