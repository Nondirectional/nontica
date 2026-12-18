-- name: GetRunMCPScope :one
-- Resolve authority in a single snapshot. A live daemon heartbeat renews
-- freshness, but does not revive a cancelled, terminal or superseded run.
SELECT t.workspace_id, t.project_id, t.agent_id, t.conversation_id, t.issue_id, t.source, t.provider, r.codex_auto
FROM task t
JOIN agent_runtime r ON r.id=t.runtime_id AND r.provider=t.provider
JOIN agent a ON a.id=t.agent_id AND a.workspace_id=t.workspace_id
JOIN execution_session s ON s.id=t.execution_session_id AND s.generation=t.session_generation
  AND s.last_task_id=t.id AND s.runtime_id=t.runtime_id AND s.provider=t.provider
  AND s.workspace_id=t.workspace_id AND s.agent_id=t.agent_id
  AND s.issue_id IS NOT DISTINCT FROM t.issue_id
  AND s.conversation_id IS NOT DISTINCT FROM t.conversation_id
WHERE t.id = @task_id AND t.runtime_id = @runtime_id AND t.dispatched_at = @dispatched_at
  AND t.session_generation = @session_generation AND r.daemon_id = @daemon_id
  AND r.status='online' AND r.last_seen_at >= clock_timestamp() - make_interval(secs => @stale_secs::double precision)
  AND t.status='running' AND t.started_at IS NOT NULL AND t.cancel_requested_at IS NULL
  AND t.source IN ('api','cli','auto')
  AND (t.project_id IS NULL OR EXISTS (
    SELECT 1 FROM project p WHERE p.id=t.project_id AND p.workspace_id=t.workspace_id
  ));

-- name: LockRunMCPAuthority :one
-- Acquire after the business write, immediately before rechecking the scope
-- and committing. A concurrent cancellation may win while the target is busy.
SELECT t.id FROM task t
JOIN agent_runtime r ON r.id=t.runtime_id
JOIN execution_session s ON s.id=t.execution_session_id
WHERE t.id = @task_id
FOR SHARE OF t, s, r;

-- name: LockRunMCPIssuePair :many
-- Serialize reciprocal Issue dispatch before the source_task_id FK and
-- target task locks. A global order also handles cycles longer than two.
SELECT id FROM issue
WHERE workspace_id = @workspace_id AND (id = @source_issue OR id = @target_issue)
ORDER BY id FOR UPDATE;
