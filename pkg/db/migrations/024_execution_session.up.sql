-- Keep the settings of each inactive Nino engine. Ordinary agents cannot
-- switch providers. The current settings always live on the agent row.
CREATE TABLE agent_engine_config (
    agent_id UUID NOT NULL REFERENCES agent(id) ON DELETE CASCADE,
    provider TEXT NOT NULL CHECK (provider IN ('pi','codex')),
    model TEXT,
    thinking_level TEXT,
    runtime_id UUID,
    PRIMARY KEY (agent_id, provider)
);

CREATE FUNCTION remember_nino_engine() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.system_key IS DISTINCT FROM 'nino' THEN
        RAISE EXCEPTION 'only Nino can switch providers';
    END IF;
    INSERT INTO agent_engine_config (agent_id, provider, model, thinking_level, runtime_id)
    VALUES (OLD.id, OLD.provider, OLD.model, OLD.thinking_level, OLD.runtime_id)
    ON CONFLICT (agent_id,provider) DO UPDATE
    SET model = EXCLUDED.model, thinking_level = EXCLUDED.thinking_level, runtime_id = EXCLUDED.runtime_id;
    RETURN NEW;
END;
$$;
CREATE TRIGGER nino_engine_change BEFORE UPDATE OF provider ON agent
FOR EACH ROW WHEN (OLD.provider IS DISTINCT FROM NEW.provider) EXECUTE FUNCTION remember_nino_engine();

-- A configured binding constrains the first claim. Only a real dispatch
-- establishes runtime_id. Re-registering the same daemon preserves that ID.
CREATE TABLE execution_session (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspace(id) ON DELETE CASCADE,
    conversation_id UUID REFERENCES conversation(id) ON DELETE CASCADE,
    issue_id UUID REFERENCES issue(id) ON DELETE CASCADE,
    agent_id UUID NOT NULL,
    provider TEXT NOT NULL CHECK (provider IN ('pi','codex')),
    model TEXT,
    thinking_level TEXT,
    bound_runtime_id UUID,
    runtime_id UUID,
    generation BIGINT NOT NULL DEFAULT 1 CHECK (generation > 0),
    last_task_id UUID,
    thread_id TEXT,
    thread_state TEXT NOT NULL DEFAULT 'fresh' CHECK (thread_state IN ('fresh','candidate','submitted','confirmed','lost')),
    CHECK ((conversation_id IS NULL) <> (issue_id IS NULL)),
    CHECK ((thread_state = 'fresh') = (thread_id IS NULL)),
    CHECK (provider = 'codex' OR thread_id IS NULL),
    UNIQUE (conversation_id),
    UNIQUE (issue_id, agent_id)
);

ALTER TABLE task ADD COLUMN execution_session_id UUID,
    ADD COLUMN session_generation BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN target_runtime_id UUID,
    ADD COLUMN codex_submitted BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX task_session_active ON task(execution_session_id,session_generation)
WHERE status IN ('queued','dispatched','running');

-- Before 024 only Pi could execute persistent tasks. A queued Codex task
-- on 023 already has a provider even if its agent is later removed.
INSERT INTO execution_session (workspace_id,conversation_id,agent_id,provider,model,thinking_level,bound_runtime_id)
SELECT c.workspace_id,c.id,c.agent_id,COALESCE(a.provider,'pi'),a.model,a.thinking_level,a.runtime_id
FROM conversation c LEFT JOIN agent a ON a.id=c.agent_id;

INSERT INTO execution_session (workspace_id,issue_id,agent_id,provider,model,thinking_level,bound_runtime_id)
SELECT DISTINCT ON (t.issue_id,t.agent_id) t.workspace_id,t.issue_id,t.agent_id,t.provider,
       a.model,a.thinking_level,a.runtime_id
FROM task t JOIN issue i ON i.id=t.issue_id
LEFT JOIN agent a ON a.id=t.agent_id AND a.provider=t.provider
WHERE t.conversation_id IS NULL
ORDER BY t.issue_id,t.agent_id,t.created_at DESC,t.id;

-- Older Pi installations may retain a validated file name but no task.
-- Never infer a machine from the agent binding or the last online runtime.
INSERT INTO execution_session (workspace_id,issue_id,agent_id,provider,model,thinking_level,bound_runtime_id)
SELECT i.workspace_id,i.id,a.id,'pi',a.model,a.thinking_level,a.runtime_id
FROM issue i JOIN agent a ON a.workspace_id=i.workspace_id AND a.provider='pi'
WHERE i.session_ref ? a.id::text
ON CONFLICT DO NOTHING;

UPDATE task t SET execution_session_id=s.id,session_generation=s.generation
FROM execution_session s WHERE t.agent_id=s.agent_id AND t.workspace_id=s.workspace_id
AND (t.conversation_id=s.conversation_id OR (t.conversation_id IS NULL AND t.issue_id=s.issue_id));

UPDATE execution_session s SET runtime_id=e.runtime_id FROM (
    SELECT DISTINCT ON (t.execution_session_id) t.execution_session_id,t.runtime_id
    FROM task t JOIN agent_runtime r ON r.id=t.runtime_id AND t.provider=r.provider
    WHERE t.execution_session_id IS NOT NULL AND t.started_at IS NOT NULL
    ORDER BY t.execution_session_id,t.started_at DESC,t.id
) e WHERE s.id=e.execution_session_id;

UPDATE task t SET target_runtime_id=a.runtime_id,
    model=CASE WHEN t.provider='pi' THEN COALESCE(t.model,a.model) ELSE t.model END,
    thinking_level=COALESCE(t.thinking_level,a.thinking_level)
FROM agent a WHERE a.id=t.agent_id AND a.provider=t.provider AND t.status IN ('queued','dispatched','running');

-- A changed default binding must not make an older queued task impossible
-- to claim on the machine that actually has its history.
UPDATE task t SET target_runtime_id=s.runtime_id FROM execution_session s
WHERE t.execution_session_id=s.id AND s.runtime_id IS NOT NULL
  AND t.status IN ('queued','dispatched','running');

CREATE FUNCTION create_conversation_session() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO execution_session (workspace_id,conversation_id,agent_id,provider,model,thinking_level,bound_runtime_id)
    SELECT NEW.workspace_id,NEW.id,a.id,a.provider,a.model,a.thinking_level,a.runtime_id
    FROM agent a WHERE a.id=NEW.agent_id AND a.workspace_id=NEW.workspace_id FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'conversation agent missing'; END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER conversation_session AFTER INSERT ON conversation
FOR EACH ROW EXECUTE FUNCTION create_conversation_session();

-- All producers, including comments and scheduled runs, share the same
-- atomic resolution. Retrying an existing row copies its original snapshot.
CREATE FUNCTION snapshot_task_session() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    a agent%ROWTYPE;
    s execution_session%ROWTYPE;
BEGIN
    -- Take the eventual FK lock before the session lock, even for retries
    -- and background producers that do not hold the comment dispatch lock.
    IF NEW.issue_id IS NOT NULL THEN
        PERFORM 1 FROM issue WHERE id=NEW.issue_id FOR KEY SHARE;
    END IF;
    IF NEW.parent_task_id IS NOT NULL THEN
        IF NEW.execution_session_id IS NOT NULL THEN
            PERFORM 1 FROM execution_session WHERE id=NEW.execution_session_id
                AND generation=NEW.session_generation FOR UPDATE;
            IF NOT FOUND THEN RAISE EXCEPTION 'stale session generation'; END IF;
        END IF;
        RETURN NEW;
    END IF;
    SELECT * INTO a FROM agent WHERE id=NEW.agent_id AND workspace_id=NEW.workspace_id FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'task agent missing'; END IF;
    IF NEW.conversation_id IS NOT NULL THEN
        SELECT * INTO STRICT s FROM execution_session
        WHERE conversation_id=NEW.conversation_id AND agent_id=NEW.agent_id AND workspace_id=NEW.workspace_id FOR UPDATE;
    ELSIF NEW.issue_id IS NOT NULL THEN
        INSERT INTO execution_session (workspace_id,issue_id,agent_id,provider,model,thinking_level,bound_runtime_id)
        SELECT NEW.workspace_id,i.id,a.id,a.provider,a.model,a.thinking_level,a.runtime_id
        FROM issue i WHERE i.id=NEW.issue_id AND i.workspace_id=NEW.workspace_id
        ON CONFLICT (issue_id,agent_id) DO UPDATE SET agent_id=EXCLUDED.agent_id
        RETURNING * INTO STRICT s;
    END IF;
    IF s.id IS NOT NULL THEN
        IF s.thread_state = 'lost' THEN
            RAISE EXCEPTION 'session_unrecoverable' USING ERRCODE = 'NT409';
        END IF;
        NEW.execution_session_id := s.id;
        NEW.session_generation := s.generation;
        NEW.provider := s.provider;
        NEW.target_runtime_id := COALESCE(s.runtime_id,s.bound_runtime_id);
        NEW.model := COALESCE(NEW.model,s.model);
        NEW.thinking_level := COALESCE(NEW.thinking_level,s.thinking_level);
    ELSE
        NEW.provider := a.provider;
        NEW.target_runtime_id := a.runtime_id;
        NEW.model := COALESCE(NEW.model,a.model);
        NEW.thinking_level := COALESCE(NEW.thinking_level,a.thinking_level);
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER task_session_snapshot BEFORE INSERT ON task
FOR EACH ROW EXECUTE FUNCTION snapshot_task_session();
