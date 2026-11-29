-- 010_projectless_conversation.up.sql
-- Project-less conversations (11-30-projectless-conversation). A conversation
-- no longer has to belong to a project: a workspace with no project yet can
-- still chat with its agent (and let it create the first project). The turn
-- tasks of such a conversation have no project either; their cwd is the
-- workspace directory the server derives (~/.nontica/workspaces/<id>/).
--
-- Only constraints are relaxed and the three cross-table triggers learn to
-- pass a NULL project through. No row is rewritten.

ALTER TABLE conversation ALTER COLUMN project_id DROP NOT NULL;
ALTER TABLE task        ALTER COLUMN project_id DROP NOT NULL;

-- 008 function, NULL-aware: a task without a project only has to carry a
-- workspace (the INSERT path always sets it).
CREATE OR REPLACE FUNCTION assert_task_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NEW.project_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM project p
        WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'task workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION assert_conversation_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NEW.project_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM project p
        WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'conversation workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- A task may only join a conversation of its own project, or — the new case —
-- a project-less conversation while itself carrying no project. The daemon
-- trusts task.cwd and conversation_id, so "one NULL, one set" must never pass.
CREATE OR REPLACE FUNCTION assert_task_conversation_project() RETURNS trigger AS $$
BEGIN
    IF NEW.conversation_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM conversation c
        WHERE c.id = NEW.conversation_id
          AND (
              c.project_id = NEW.project_id
              OR (c.project_id IS NULL AND NEW.project_id IS NULL)
          )
    ) THEN
        RAISE EXCEPTION 'task conversation_id does not belong to task project_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
