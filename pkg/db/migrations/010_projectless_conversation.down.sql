-- 010_projectless_conversation.down.sql
-- Structural rollback. A project-less conversation has no project to backfill,
-- so the downgrade refuses while any exist (archive / delete them first); the
-- turn tasks of such a conversation are project-less too and are deleted with
-- their conversation only when the conversation rows are actually deleted —
-- archiving keeps them, so the check is on tasks as well.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM conversation WHERE project_id IS NULL) THEN
        RAISE EXCEPTION 'cannot roll back 010: project-less conversations exist; delete them first';
    END IF;
    IF EXISTS (SELECT 1 FROM task WHERE project_id IS NULL) THEN
        RAISE EXCEPTION 'cannot roll back 010: project-less tasks exist; delete them first';
    END IF;
END;
$$;

ALTER TABLE task        ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE conversation ALTER COLUMN project_id SET NOT NULL;

-- Restore the 008 / 009 function bodies (the NOT NULL constraints make the
-- NULL branches unreachable, so the strict versions are equivalent again).
CREATE OR REPLACE FUNCTION assert_task_project_workspace() RETURNS trigger AS $$
BEGIN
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
    IF NOT EXISTS (
        SELECT 1 FROM project p
        WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'conversation workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION assert_task_conversation_project() RETURNS trigger AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM conversation c
        WHERE c.id = NEW.conversation_id AND c.project_id = NEW.project_id
    ) THEN
        RAISE EXCEPTION 'task conversation_id does not belong to task project_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
