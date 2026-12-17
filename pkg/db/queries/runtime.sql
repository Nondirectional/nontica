-- Queries for the agent_runtime table.
-- Derived from Multica (https://github.com/multica-ai/multica).

-- name: UpsertAgentRuntime :one
-- daemon_version 是 nontica daemon 构建版本（12-09-release-version-foundation）；
-- 旧 daemon 不发该字段 → NULL，降级后同样回到 NULL（覆盖写入是有意行为）。
-- codex 重新注册表示执行机正在重新初始化，先清空上一次的模型列表，避免本轮
-- 探测未完成时按旧目录错误领取；pi 保持只在模型变化时更新。
INSERT INTO agent_runtime (daemon_id, provider, device_name, cli_version, daemon_version, status, last_seen_at, max_concurrent_tasks)
VALUES (@daemon_id, @provider, @device_name, @cli_version, @daemon_version, 'online', now(), @max_concurrent_tasks)
ON CONFLICT (daemon_id, provider) DO UPDATE
SET device_name = EXCLUDED.device_name,
    cli_version = EXCLUDED.cli_version,
    daemon_version = EXCLUDED.daemon_version,
    max_concurrent_tasks = EXCLUDED.max_concurrent_tasks,
    status = 'online',
    last_seen_at = now(),
    models = CASE WHEN EXCLUDED.provider = 'codex' THEN '[]'::jsonb ELSE agent_runtime.models END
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

-- name: UpsertRuntimeCommands :one
-- One probe answer for a (runtime, agent, project, cwd) key
-- (12-13-composer-slash-commands). runtime_commands_key is UNIQUE NULLS NOT
-- DISTINCT, so a NULL project_id (workspace-level conversation) collides with
-- itself and repeated probes rewrite one row instead of piling up. fetched_at
-- is now() on purpose: the server owns frame ordering, the daemon's clock must
-- never decide which catalog is newer.
INSERT INTO runtime_commands (runtime_id, agent_id, project_id, cwd, commands, pi_version)
VALUES (@runtime_id, @agent_id, sqlc.narg('project_id')::uuid, @cwd, @commands::jsonb, @pi_version)
ON CONFLICT (runtime_id, agent_id, project_id, cwd) DO UPDATE
SET commands = EXCLUDED.commands,
    pi_version = EXCLUDED.pi_version,
    fetched_at = now()
RETURNING *;

-- name: ListLatestRuntimeCommands :one
-- The newest cached catalog for one agent in one project scope; a NULL
-- project_id means the workspace-level conversation. cwd is not filtered here:
-- when a project's root_path changed, the newest probe (new cwd) wins and the
-- old row stays behind as a harmless cache entry that the runtime FK clears.
SELECT * FROM runtime_commands
WHERE agent_id = @agent_id
  AND project_id IS NOT DISTINCT FROM sqlc.narg('project_id')::uuid
ORDER BY fetched_at DESC, runtime_id
LIMIT 1;
