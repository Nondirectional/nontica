-- Queries for the agent_runtime table.
-- Derived from Multica (https://github.com/multica-ai/multica).

-- name: UpsertAgentRuntime :one
-- daemon_version 是 nontica daemon 构建版本（12-09-release-version-foundation）；
-- 旧 daemon 不发该字段 → NULL，降级后同样回到 NULL（覆盖写入是有意行为）。
INSERT INTO agent_runtime (daemon_id, provider, device_name, cli_version, daemon_version, status, last_seen_at, max_concurrent_tasks)
VALUES (@daemon_id, @provider, @device_name, @cli_version, @daemon_version, 'online', now(), @max_concurrent_tasks)
ON CONFLICT (daemon_id, provider) DO UPDATE
SET device_name = EXCLUDED.device_name,
    cli_version = EXCLUDED.cli_version,
    daemon_version = EXCLUDED.daemon_version,
    max_concurrent_tasks = EXCLUDED.max_concurrent_tasks,
    status = 'online',
    last_seen_at = now()
RETURNING *;

-- name: GetAgentRuntime :one
SELECT * FROM agent_runtime WHERE id = @id;

-- name: ListAgentRuntimes :many
SELECT * FROM agent_runtime ORDER BY created_at DESC;

-- name: ListRuntimesByDaemon :many
SELECT * FROM agent_runtime WHERE daemon_id = @daemon_id ORDER BY created_at ASC;

-- name: TouchRuntimeHeartbeat :one
UPDATE agent_runtime
SET last_seen_at = now(), status = 'online'
WHERE id = @id
RETURNING *;

-- name: MarkStaleRuntimesOffline :many
UPDATE agent_runtime
SET status = 'offline'
WHERE status = 'online'
  AND last_seen_at < now() - make_interval(secs => @stale_seconds::double precision)
RETURNING *;

-- name: UpdateRuntimeModels :exec
-- Written from the daemon heartbeat when the reported list changed. The
-- caller only sends models on change, so this runs at most once per refresh.
UPDATE agent_runtime SET models = @models::jsonb WHERE id = @id;

-- name: CountActiveTasksByRuntime :one
SELECT count(*)::bigint FROM task
WHERE runtime_id = @runtime_id AND status IN ('dispatched', 'running');

-- name: LockRuntimeClaimCapacity :exec
-- Transaction-scoped advisory lock that serializes claims on one runtime with
-- each other (and with future cap updates). Claims take this lock instead of
-- locking the runtime row, so a runtime teardown that locks the runtime row
-- first cannot deadlock against a claim.
SELECT pg_advisory_xact_lock(
    hashtextextended(sqlc.arg('runtime_id')::uuid::text || ':runtime_claim_capacity', 0)
);

-- name: DeleteAgentRuntime :exec
-- Test teardown only (agent_runtime has no FK to workspace); keyed by daemon_id
-- so a seeded runtime never outlives the test that created it.
DELETE FROM agent_runtime WHERE daemon_id = $1;
