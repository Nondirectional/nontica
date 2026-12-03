-- Issue as a thread: comments drive multi-round progress.
-- issue_comment is the timeline of an issue: member comments, agent run
-- results, status changes. Terminal task rows are the source of truth for
-- runs; comments are the human-facing projection.

CREATE TABLE issue_comment (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    issue_id UUID NOT NULL REFERENCES issue(id) ON DELETE CASCADE,
    author_type TEXT NOT NULL CHECK (author_type IN ('member', 'agent', 'system')),
    type TEXT NOT NULL CHECK (type IN ('comment', 'status_change', 'run_result', 'run_error', 'run_cancelled')),
    body TEXT NOT NULL,
    agent_id UUID,
    source_task_id UUID REFERENCES task(id) ON DELETE SET NULL,
    trigger_task_id UUID REFERENCES task(id) ON DELETE SET NULL,
    dispatch TEXT NOT NULL DEFAULT 'none' CHECK (dispatch IN ('none', 'queued', 'steered', 'coalesced')),
    parent_id UUID REFERENCES issue_comment(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX issue_comment_one_result_per_task
    ON issue_comment (source_task_id)
    WHERE type IN ('run_result', 'run_error', 'run_cancelled');

CREATE INDEX issue_comment_issue_idx
    ON issue_comment (issue_id, created_at);

CREATE INDEX issue_comment_source_task_idx
    ON issue_comment (source_task_id);

-- The run that a member comment triggered (or the queued run it was folded
-- into). Both are SET NULL so deleting a run never deletes the comment.
ALTER TABLE task ADD trigger_comment_id UUID REFERENCES issue_comment(id) ON DELETE SET NULL,
                   ADD coalesced_comment_ids UUID[] NOT NULL DEFAULT '{}';

-- Agent session files that touched the issue, keyed by agent id. Filled by
-- the daemon's terminal reports; read at claim time so a follow-up run
-- resumes the agent's own session.
ALTER TABLE issue ADD session_ref JSONB NOT NULL DEFAULT '{}';
