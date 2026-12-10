-- 008_workspace_project.up.sql
-- Workspace / project two-level entities (11-29-workspace-project).
--
-- PRD W5: existing rows are test data and are deliberately NOT migrated. The
-- new NOT NULL columns (agent.workspace_id, task/issue.project_id +
-- workspace_id) cannot be back-filled meaningfully, so this migration first
-- truncates every domain table. agent_runtime is truncated too: daemons
-- re-upsert (daemon_id, provider) on their next heartbeat.
--
-- This migration intentionally introduces real foreign keys with
-- ON DELETE CASCADE along the ownership tree (workspace → project →
-- task / issue; workspace → agent), replacing the no-FK convention for these
-- relationships — see .nonllis/spec/backend/database-guidelines.md, the
-- "since 11-29-workspace-project" note. task.agent_id and
-- project.default_agent_id stay FK-free (original convention preserved).
--
-- The TRUNCATE must run while the tables have no foreign keys between them
-- (TRUNCATE of a table referenced by another table's FK would fail without
-- CASCADE), which is another reason it comes first.

TRUNCATE task_message, task_supplement, task, issue, agent, agent_runtime;

CREATE TABLE workspace (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (name)
);

CREATE TABLE project (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    root_path TEXT NOT NULL,             -- task / issue cwd is derived from this (snapshot at creation)
    default_agent_id UUID,               -- no FK: agent rows may be deleted first (DeleteAgent semantics preserved)
    instruction TEXT NOT NULL DEFAULT '',
    context_files JSONB NOT NULL DEFAULT '[]',  -- same {path, content_base64} shape as task.context_files
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, root_path)
);
CREATE INDEX idx_project_workspace ON project (workspace_id, created_at DESC);

-- agent joins the workspace tree: Nino becomes per-workspace, so the global
-- system_key identity index is replaced by a (workspace_id, system_key) one.
ALTER TABLE agent
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE;
DROP INDEX IF EXISTS agent_system_key_key;
CREATE UNIQUE INDEX agent_workspace_system_key
    ON agent (workspace_id, system_key) WHERE system_key IS NOT NULL;
CREATE INDEX idx_agent_workspace ON agent (workspace_id, created_at DESC);

-- task / issue carry project_id (ownership + cascade) and a redundant
-- workspace_id so list filtering and WS broadcast filtering read one row
-- instead of joining project. The server writes both in the insert transaction;
-- the consistency triggers below are the safety net.
ALTER TABLE task
    ADD COLUMN project_id UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE;
CREATE INDEX idx_task_workspace ON task (workspace_id, created_at DESC);
CREATE INDEX idx_task_project ON task (project_id, created_at DESC);

-- The transcript / supplement tables join the cascade tree: a task row can
-- now disappear through the workspace / project cascade, so their child rows
-- need the FK that 001's no-FK convention denied them. Fresh installs get
-- them from this migration; databases migrated before 008 gained the same
-- two constraints by hand (orphan rows deleted first — there were 4).
ALTER TABLE task_message
    ADD CONSTRAINT task_message_task_fkey
    FOREIGN KEY (task_id) REFERENCES task(id) ON DELETE CASCADE;
ALTER TABLE task_supplement
    ADD CONSTRAINT task_supplement_task_fkey
    FOREIGN KEY (task_id) REFERENCES task(id) ON DELETE CASCADE;

ALTER TABLE issue
    ADD COLUMN project_id UUID NOT NULL REFERENCES project(id) ON DELETE CASCADE,
    ADD COLUMN workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE;
CREATE INDEX idx_issue_workspace ON issue (workspace_id, updated_at DESC);
CREATE INDEX idx_issue_project ON issue (project_id, created_at DESC);

-- Consistency triggers: cross-table invariants a CHECK cannot express. Only
-- the server writes these rows, so the per-row cost is negligible.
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

CREATE TRIGGER task_project_workspace_check
    BEFORE INSERT OR UPDATE OF project_id, workspace_id ON task
    FOR EACH ROW EXECUTE FUNCTION assert_task_project_workspace();

CREATE OR REPLACE FUNCTION assert_issue_project_workspace() RETURNS trigger AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM project p
        WHERE p.id = NEW.project_id AND p.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'issue workspace_id does not match project.workspace_id';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER issue_project_workspace_check
    BEFORE INSERT OR UPDATE OF project_id, workspace_id ON issue
    FOR EACH ROW EXECUTE FUNCTION assert_issue_project_workspace();

CREATE OR REPLACE FUNCTION assert_project_default_agent_workspace() RETURNS trigger AS $$
BEGIN
    IF NEW.default_agent_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM agent a
        WHERE a.id = NEW.default_agent_id AND a.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'project default_agent_id belongs to another workspace';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER project_default_agent_check
    BEFORE INSERT OR UPDATE OF default_agent_id ON project
    FOR EACH ROW EXECUTE FUNCTION assert_project_default_agent_workspace();
