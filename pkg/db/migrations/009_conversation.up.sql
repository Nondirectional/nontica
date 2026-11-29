-- 009_conversation.up.sql
-- Agent chat (11-29-agent-chat). A conversation is a remembered sequence of
-- tasks inside one project: every user message becomes one ordinary task whose
-- pi process resumes the conversation-level session file, so the execution
-- semantics (claim, concurrency caps, cancel, retry) are unchanged. This
-- migration only adds the entity, the task → conversation link, and the two
-- consistency triggers the 008 convention calls for.
--
-- agent_id stays FK-free on purpose, like task.agent_id and
-- project.default_agent_id: DeleteAgent refuses while unarchived conversations
-- reference the agent (CountActiveConversationsByAgent), and the archived
-- transcripts must survive the agent.

CREATE TABLE conversation (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    agent_id     UUID NOT NULL,
    title        TEXT NOT NULL DEFAULT '',
    archived_at  TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_conversation_workspace ON conversation (workspace_id, updated_at DESC);
CREATE INDEX idx_conversation_project   ON conversation (project_id, updated_at DESC);

-- SET NULL never fires in practice (conversations are archived, not deleted),
-- but the project / workspace cascade does delete conversation rows; keeping
-- the task rows (and their transcripts) is the point.
ALTER TABLE task
    ADD COLUMN conversation_id UUID REFERENCES conversation(id) ON DELETE SET NULL;
CREATE INDEX idx_task_conversation ON task (conversation_id, created_at);

-- Consistency trigger, same convention as task_project_workspace_check: the
-- conversation's project must belong to the conversation's workspace.
CREATE OR REPLACE FUNCTION assert_conversation_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM project p
        WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'conversation workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER conversation_project_workspace_check
    BEFORE INSERT OR UPDATE OF project_id, workspace_id ON conversation
    FOR EACH ROW EXECUTE FUNCTION assert_conversation_project_workspace();

-- A task may only join a conversation of its own project: the daemon derives
-- the cwd from the task row and the session file from the conversation id, so
-- a mismatch would silently run one project's chat in another directory.
CREATE OR REPLACE FUNCTION assert_task_conversation_project() RETURNS trigger AS $$
BEGIN
    IF NEW.conversation_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM conversation c
        WHERE c.id = NEW.conversation_id AND c.project_id = NEW.project_id
    ) THEN
        RAISE EXCEPTION 'task conversation_id does not belong to task project_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER task_conversation_project_check
    BEFORE INSERT OR UPDATE OF conversation_id, project_id ON task
    FOR EACH ROW EXECUTE FUNCTION assert_task_conversation_project();
