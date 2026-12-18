-- Queries for the task table and its state machine.
-- Derived from Multica (https://github.com/multica-ai/multica),
-- pkg/db/queries/agent.sql ClaimAgentTask.

-- name: CreateTask :one
-- project_id is NULL only for the turn tasks of a project-less
-- conversation (11-30-projectless-conversation); cwd is a derived snapshot of
-- project.root_path — or the workspace directory in that case — and workspace_id the
-- project's own: the handler reads the project in the same transaction and
-- fills both. The consistency trigger task_project_workspace_check rejects a
-- mismatched pair at the DB level. conversation_id is set only for chat turns
-- (since 009); task_conversation_project_check rejects a cross-project link.
-- The task_session_snapshot trigger resolves the effective provider and
-- compatible defaults under a lock shared by every producer.
INSERT INTO task (agent_id, source, priority, prompt, cwd, model, thinking_level, context_files, issue_id, project_id, workspace_id, conversation_id)
VALUES (@agent_id,
       @source::text,
       @priority::int4,
       @prompt::text,
       @cwd::text,
       sqlc.narg('model')::text,
       sqlc.narg('thinking_level')::text,
       sqlc.narg('context_files')::jsonb,
       sqlc.narg('issue_id')::uuid,
       sqlc.narg('project_id')::uuid,
       @workspace_id::uuid,
       sqlc.narg('conversation_id')::uuid
)
RETURNING *;

-- name: GetTask :one
SELECT * FROM task WHERE id = @id;

-- name: GetTaskInWorkspace :one
-- Workspace-scoped fetch for the human API: a UUID that exists but belongs to
-- another workspace is indistinguishable from a missing one (404, no leak).
SELECT * FROM task WHERE id = @id AND workspace_id = @workspace_id;

-- name: ListTasks :many
-- Workspace-scoped since 008: callers must pass workspace_id; the other
-- filters stay optional (project_id added for the projects UI).
-- hide_conversations (since 009) drops the tasks that belong to a chat
-- conversation, so the task list is not flooded by chat turns.
-- archived is a tri-state since 013: NULL lists every task (the CLI's
-- "everything" default), false only active rows (the desktop snapshot and
-- active tab), true only archived rows newest-archived-first (the archived
-- tab and CLI --archived).
SELECT * FROM task
WHERE workspace_id = @workspace_id
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
  AND (sqlc.narg('agent_id')::uuid IS NULL OR agent_id = sqlc.narg('agent_id')::uuid)
  AND (sqlc.narg('issue_id')::uuid IS NULL OR issue_id = sqlc.narg('issue_id')::uuid)
  AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)
  AND (sqlc.narg('hide_conversations')::boolean IS NOT TRUE OR conversation_id IS NULL)
  AND (sqlc.narg('archived')::boolean IS NULL OR (archived_at IS NOT NULL) = sqlc.narg('archived')::boolean)
ORDER BY CASE WHEN sqlc.narg('archived')::boolean IS TRUE THEN archived_at END DESC NULLS LAST, created_at DESC
LIMIT @lim OFFSET @off;

-- name: ArchiveTask :one
-- Soft delete for terminal tasks only. The status predicate is the atomic
-- backstop for the handler's pre-check: a task whose status changes between
-- the load and this UPDATE matches zero rows instead of archiving a
-- non-terminal row. archived_at doubles as the idempotency key — a row that
-- is already archived matches zero rows so a repeated DELETE stays a no-op
-- for the caller.
UPDATE task SET archived_at = now()
WHERE id = @id AND archived_at IS NULL AND status IN ('completed', 'failed', 'cancelled')
RETURNING *;

-- name: RestoreTask :one
-- Un-archives only an archived row; a never-archived task matches zero rows so
-- the handler can answer 404 instead of silently "restoring" nothing.
UPDATE task SET archived_at = NULL
WHERE id = @id AND archived_at IS NOT NULL
RETURNING *;

-- name: ClaimNextTask :one
-- Claims the next queued task for one healthy runtime, enforcing agent-level and
-- runtime-level concurrency caps. Callers must hold LockRuntimeClaimCapacity in
-- the same transaction; that advisory lock is what makes the capacity reads and
-- the claim atomic with respect to other claims on the same runtime.
--
-- dispatched_at is the claim generation: StartTaskForClaim / CompleteTask /
-- FailTask all compare it before transitioning so a stale handler cannot
-- overwrite a newer claim.
--
-- The task's provider is frozen at enqueue time and must match the runtime's.
-- Persistent Codex work requires a session-aware daemon. The configured
-- binding is frozen at enqueue, while the first claim can pin a runtime
-- after sibling tasks were queued.
UPDATE task
SET status = 'dispatched',
    runtime_id = @runtime_id,
    dispatched_at = now()
WHERE id = (
    SELECT t.id
    FROM task t
    WHERE t.status = 'queued'
      AND (t.codex_skill IS NULL OR @allow_codex_skills::boolean)
      AND EXISTS (
          SELECT 1
          FROM agent a
          JOIN agent_runtime r ON r.id = @runtime_id::uuid
          WHERE a.id = t.agent_id
            -- An unbound agent may run on any online runtime.
            AND (t.target_runtime_id IS NULL OR t.target_runtime_id = @runtime_id::uuid)
            AND (t.execution_session_id IS NULL OR EXISTS (
                SELECT 1 FROM execution_session s WHERE s.id=t.execution_session_id
                  AND s.generation=t.session_generation AND s.provider=t.provider
                  AND (s.runtime_id IS NULL OR s.runtime_id = @runtime_id::uuid)
                  -- While unbound, a later manual comment must not give a
                  -- manual-only machine ownership of a queued automatic run.
                  -- A retry already has an owner and can follow a queued skill.
                  AND (s.runtime_id IS NOT NULL OR t.provider <> 'codex'
                       OR t.source = 'auto' OR t.codex_skill IS NOT NULL OR NOT EXISTS (
                          SELECT 1 FROM task unattended
                          WHERE unattended.execution_session_id = s.id
                            AND unattended.session_generation = s.generation
                            AND unattended.status = 'queued' AND unattended.source = 'auto'
                       ))
            ))
            AND t.provider = r.provider
            AND (t.provider <> 'codex' OR (
                (t.source IN ('api', 'cli') OR (
                    t.source = 'auto' AND t.issue_id IS NOT NULL AND t.conversation_id IS NULL
                    AND t.codex_skill IS NULL AND r.codex_auto AND @allow_codex_auto::boolean
                ))
                AND ((t.conversation_id IS NULL AND t.issue_id IS NULL)
                     OR (@allow_codex_sessions::boolean AND t.execution_session_id IS NOT NULL))
                AND EXISTS (
                    SELECT 1
                    FROM jsonb_array_elements(r.models) AS model(value)
                    -- Go strings.TrimSpace uses Unicode White_Space. Old
                    -- snapshots may still contain unnormalized selectors.
                    CROSS JOIN LATERAL (SELECT NULLIF(lower(btrim(t.thinking_level,
                        E' \t\n\r\f\013\u0085\u00A0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200A\u2028\u2029\u202F\u205F\u3000')), '') AS level) effort
                    WHERE value->>'id' IS NOT NULL
                      AND btrim(value->>'id') <> ''
                      AND (t.model IS NULL OR value->>'id' = t.model)
                      -- A legacy catalog omits effort metadata. A new catalog
                      -- can explicitly declare no supported overrides ([]).
                      AND (effort.level IS NULL OR (
                          (t.model IS NOT NULL OR value->>'default' = 'true'
                           OR NOT r.models @> '[{"default":true}]'::jsonb)
                          AND (value->'thinking_levels' IS NULL
                               OR value->'thinking_levels' @> to_jsonb(effort.level))
                      ))
                )
            ))
            AND r.status = 'online'
            AND r.last_seen_at >= now() - make_interval(secs => @stale_secs::double precision)
            AND (
                SELECT count(*) FROM task active
                WHERE active.agent_id = t.agent_id
                  AND active.status IN ('dispatched', 'running')
            ) < a.max_concurrent_tasks
            AND (
                SELECT count(*) FROM task active2
                WHERE active2.runtime_id = @runtime_id::uuid
                  AND active2.status IN ('dispatched', 'running')
            ) < r.max_concurrent_tasks
      )
      -- A skill pins its first turn to the catalog machine. Do not let a
      -- later ordinary sibling establish a different owner before that turn.
      AND NOT EXISTS (
          SELECT 1 FROM task pinned
          WHERE t.codex_skill IS NULL
            AND pinned.execution_session_id = t.execution_session_id
            AND pinned.session_generation = t.session_generation
            AND pinned.status = 'queued' AND pinned.codex_skill IS NOT NULL
      )
      -- One in-flight run per (issue, agent): a follow-up run resumes the
      -- agent's issue session, so two concurrent runs would write the same
      -- session file. A queued run whose sibling is dispatched or running
      -- waits here until the sibling reaches a terminal state.
      AND NOT EXISTS (
          SELECT 1 FROM task sibling
          WHERE (sibling.issue_id = t.issue_id OR sibling.execution_session_id = t.execution_session_id)
            AND sibling.agent_id = t.agent_id
            AND sibling.status IN ('dispatched', 'running')
      )
    ORDER BY t.priority DESC, t.created_at ASC, t.id ASC
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: StartTaskForClaim :one
-- Claim-generation CAS: only the exact (runtime_id, dispatched_at) pair the
-- daemon received at claim time may transition the task to running.
UPDATE task
SET status = 'running',
    started_at = now()
WHERE id = @id
  AND status = 'dispatched'
  AND runtime_id = @runtime_id
  AND dispatched_at = @dispatched_at
  AND cancel_requested_at IS NULL
RETURNING *;

-- name: CompleteTask :one
UPDATE task
SET status = 'completed',
    completed_at = now(),
    result = @result,
    session_id = COALESCE(NULLIF(@session_id::text, ''), session_id),
    work_dir = COALESCE(NULLIF(@work_dir::text, ''), work_dir),
    error = NULL
WHERE id = @id AND status = 'running'
RETURNING *;

-- name: FailTask :one
-- result carries the failed attempt's usage (and session / work_dir), so the
-- tokens a 20-minute run burned before a 429 are not lost. A NULL @result
-- keeps whatever an earlier attempt wrote.
UPDATE task
SET status = 'failed',
    completed_at = now(),
    error = @error,
    failure_reason = NULLIF(@failure_reason::text, ''),
    session_id = COALESCE(NULLIF(@session_id::text, ''), session_id),
    work_dir = COALESCE(NULLIF(@work_dir::text, ''), work_dir),
    result = COALESCE(sqlc.narg('result'), result)
WHERE id = @id AND status IN ('dispatched', 'running')
RETURNING *;

-- name: RequestTaskCancel :one
UPDATE task
SET cancel_requested_at = now()
WHERE id = @id AND status IN ('dispatched', 'running')
RETURNING *;

-- name: CancelQueuedTask :one
UPDATE task
SET status = 'cancelled', completed_at = now()
WHERE id = @id AND status = 'queued'
RETURNING *;

-- name: ListCancelRequestedTaskIDsByRuntime :many
-- Heartbeat fast path: the daemon asks "what should I interrupt?" every beat
-- instead of polling each running task.
SELECT id FROM task
WHERE runtime_id = @runtime_id
  AND status IN ('dispatched', 'running')
  AND cancel_requested_at IS NOT NULL;

-- name: MarkTaskCancelled :one
-- result is the partial output the daemon managed to produce before the
-- cancel ack; NULL keeps whatever an earlier attempt wrote.
UPDATE task
SET status = 'cancelled', completed_at = now(),
    result = COALESCE(sqlc.narg('result'), result)
WHERE id = @id
  AND status IN ('dispatched', 'running')
  AND cancel_requested_at IS NOT NULL
RETURNING *;

-- name: CreateRetryTask :one
-- Copies the parent row including project_id / workspace_id / cwd / conversation_id
-- plus the comment linkage (trigger_comment_id / coalesced_comment_ids), so a
-- retry still shows which comment it answers and its terminal comment still
-- rolls up to the right place.
INSERT INTO task (
    agent_id, provider, runtime_id, source, status, priority, prompt, cwd,
    model, thinking_level, attempt, max_attempts, parent_task_id, context_files, issue_id,
    project_id, workspace_id, conversation_id, trigger_comment_id, coalesced_comment_ids,
    execution_session_id, session_generation, target_runtime_id, codex_skill
)
SELECT
    parent.agent_id, parent.provider, NULL, parent.source, 'queued', parent.priority, parent.prompt, parent.cwd,
    parent.model, parent.thinking_level, parent.attempt + 1, parent.max_attempts, parent.id,
    parent.context_files, parent.issue_id, parent.project_id, parent.workspace_id, parent.conversation_id,
    parent.trigger_comment_id, parent.coalesced_comment_ids,
    parent.execution_session_id, parent.session_generation, parent.target_runtime_id, parent.codex_skill
FROM task AS parent
WHERE parent.id = @parent_task_id
  AND (parent.source <> 'auto' OR parent.status = 'failed')
  AND NOT EXISTS (SELECT 1 FROM task prior WHERE prior.parent_task_id = parent.id)
  AND parent.cancel_requested_at IS NULL
  -- History can be confirmed before the daemon reports a terminal result.
  -- Never replay a potentially executed prompt after losing that result.
  AND NOT parent.codex_submitted
  AND (parent.execution_session_id IS NULL OR EXISTS (
      SELECT 1 FROM execution_session s
      WHERE s.id=parent.execution_session_id AND s.generation=parent.session_generation
        AND s.thread_state NOT IN ('submitted','lost')
  ))
RETURNING *;

-- name: FailTasksForOfflineRuntimes :many
-- Fails in-flight tasks whose runtime has stayed offline past the reconnect
-- grace. Bounded per tick so a large backlog cannot monopolise the sweeper.
-- Retry scheduling happens in Go (service layer), not in this statement.
WITH victims AS (
    SELECT task.id
    FROM task
    JOIN agent_runtime runtime ON runtime.id = task.runtime_id
    WHERE task.status IN ('dispatched', 'running')
      AND runtime.status = 'offline'
      AND COALESCE(runtime.last_seen_at, runtime.created_at) <
          now() - make_interval(secs => @reconnect_grace_secs::double precision)
    ORDER BY COALESCE(runtime.last_seen_at, runtime.created_at), task.created_at
    LIMIT @max_per_tick::int
    FOR UPDATE OF task SKIP LOCKED
)
UPDATE task AS t
SET status = 'failed',
    completed_at = now(),
    error = 'runtime went offline',
    failure_reason = 'runtime_offline'
FROM victims
WHERE t.id = victims.id AND t.status IN ('dispatched', 'running')
RETURNING t.*;

-- name: FailActiveTasksForRuntime :many
-- Daemon recovery: fail every in-flight task still bound to a runtime that a
-- freshly started daemon owns. Those tasks were claimed by a previous daemon
-- process that died before reporting a terminal state, so no other process can
-- still be running them. Retry scheduling happens in Go (service layer).
UPDATE task
SET status = 'failed',
    completed_at = now(),
    error = 'daemon restarted before task finished',
    failure_reason = 'runtime_recovery'
WHERE id IN (
    SELECT t.id FROM task t
    WHERE t.runtime_id = @runtime_id
      AND t.status IN ('dispatched', 'running')
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ReclaimStaleActiveTasks :many
-- Sweeper safety net for tasks no daemon will ever report on: the claim
-- response was lost, the daemon was kill -9'd between claims, or a task stayed
-- "running" after its runtime's last heartbeat. A task is only reclaimed once
-- its runtime is offline or its heartbeat is stale, so a healthy long-running
-- task is never touched.
UPDATE task
SET status = 'failed',
    completed_at = now(),
    error = 'runtime went offline or task was orphaned',
    failure_reason = 'runtime_offline'
-- The runtime check is an anti-join on purpose: a nullable side of an outer
-- join cannot be locked, and FOR UPDATE SKIP LOCKED is what makes concurrent
-- sweepers safe.
WHERE id IN (
    SELECT t.id
    FROM task t
    WHERE (
            t.status = 'dispatched'
            AND t.dispatched_at < now() - make_interval(secs => @dispatched_stale_secs::double precision)
            OR t.status = 'running'
            AND COALESCE(t.started_at, t.dispatched_at) <
                now() - make_interval(secs => @running_stale_secs::double precision)
          )
      AND NOT EXISTS (
            SELECT 1 FROM agent_runtime r
            WHERE r.id = t.runtime_id
              AND r.status = 'online'
              AND r.last_seen_at >= now() - make_interval(secs => @stale_secs::double precision)
          )
    ORDER BY t.created_at
    LIMIT @max_per_tick::int
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: SetTaskFollowupSuggestions :one
-- Stores one generation on a conversation turn. The WHERE clause is the 409
-- rule: a task that is not a conversation turn or not completed matches zero
-- rows, so the handler answers 409 instead of writing suggestions on a failed
-- or standalone task. One generation per turn, latest wins — the UPDATE
-- overwrites whatever an earlier report stored.
UPDATE task
SET followup_suggestions = @followup_suggestions::jsonb, followup_suggestions_at = now()
WHERE id = @id AND conversation_id IS NOT NULL AND status = 'completed'
RETURNING *;

-- name: ListConversationTasksTail :many
-- A delayed helper must never see subsequent turns, even if they have
-- finished since this task. Cap before LIMIT so the target is always included.
-- The latest @lim turns through the target, newest first. This is the input of
-- the server-rendered excerpt for the follow-up generation (design §3), which
-- fills from the newest turn backwards under its row / char caps and then
-- reverses to chronological order.
SELECT * FROM task
WHERE conversation_id = @conversation_id
  AND (created_at, id) <= (@through_time::timestamptz, @through_id::uuid)
ORDER BY created_at DESC, id DESC
LIMIT @lim;

-- name: ListActiveRunsByIssueAgent :many
-- In-flight runs (queued / dispatched / running) of one agent on one issue,
-- oldest first. Read inside the GetIssueForUpdate transaction to decide where
-- a new member comment goes: steer the running run, fold into the oldest
-- queued one, or start a new run.
SELECT * FROM task
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND status IN ('queued', 'dispatched', 'running')
ORDER BY created_at ASC, id ASC FOR UPDATE;

-- name: SetTaskTriggerComment :exec
-- Links a freshly inserted run to the member comment it answers (12-03).
UPDATE task SET trigger_comment_id = @comment_id WHERE id = @id;

-- name: AttachCodexSkill :one
-- Called only in the transaction that created the new turn. The insert
-- trigger has resolved its session, including any prior runtime binding.
UPDATE task SET codex_skill = @codex_skill, target_runtime_id = @runtime_id
WHERE id = @id AND provider='codex' AND status='queued'
    AND (target_runtime_id IS NULL OR target_runtime_id = @runtime_id)
RETURNING *;
