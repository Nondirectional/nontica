-- Queries for the agent_runtime table.
-- Derived from Multica (https://github.com/multica-ai/multica).

-- name: UpsertAgentRuntime :one
-- daemon_version 是 nontica daemon 构建版本（12-09-release-version-foundation）；
-- 旧 daemon 不发该字段 → NULL，降级后同样回到 NULL（覆盖写入是有意行为）。
-- codex 重新注册表示执行机正在重新初始化，先清空上一次的模型列表，避免本轮
-- 探测未完成时按旧目录错误领取；pi 保持只在模型变化时更新。
INSERT INTO agent_runtime (daemon_id, provider, device_name, cli_version, daemon_version, status, last_seen_at, max_concurrent_tasks, codex_auto)
VALUES (@daemon_id, @provider, @device_name, @cli_version, @daemon_version, 'online', now(), @max_concurrent_tasks, @codex_auto)
ON CONFLICT (daemon_id, provider) DO UPDATE
SET codex_auto = EXCLUDED.codex_auto,
    device_name = EXCLUDED.device_name,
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

-- Agent and runtime UUIDs already identify workspace and engine respectively.
-- Register the latest request per exact machine, agent, project and directory.
-- name: BeginCommandProbe :exec
INSERT INTO runtime_commands(runtime_id, agent_id, project_id, cwd, probe_id, catalog_ready)
VALUES (@runtime_id, @agent_id, sqlc.narg('project_id')::uuid, @cwd, @probe_id, false)
ON CONFLICT (runtime_id, agent_id, project_id, cwd) DO UPDATE
SET probe_id = EXCLUDED.probe_id;

-- name: FinishCommandProbe :one
UPDATE runtime_commands SET commands = @commands, pi_version = @pi_version,
    catalog_ready=true, fetched_at=clock_timestamp(), probe_id='done'
WHERE runtime_id = @runtime_id AND agent_id = @agent_id AND cwd = @cwd
  AND project_id IS NOT DISTINCT FROM sqlc.narg('project_id')::uuid
  AND probe_id = @probe_id AND probe_id NOT IN ('','done')
RETURNING *;

-- name: UpsertLegacyPiCommands :one
-- Pre-upgrade Pi reports may have no matching server request. They must
-- never overwrite a catalog managed by the correlated refresh path.
INSERT INTO runtime_commands (runtime_id, agent_id, project_id, cwd, commands, pi_version)
VALUES (@runtime_id, @agent_id, sqlc.narg('project_id')::uuid, @cwd, @commands::jsonb, @pi_version)
ON CONFLICT (runtime_id, agent_id, project_id, cwd) DO UPDATE
SET commands = EXCLUDED.commands, pi_version = EXCLUDED.pi_version, fetched_at = clock_timestamp()
WHERE runtime_commands.probe_id=''
RETURNING *;

-- name: ListLatestRuntimeCommands :one
SELECT c.* FROM runtime_commands c
JOIN agent_runtime r ON r.id=c.runtime_id
WHERE c.agent_id = @agent_id AND r.provider = @provider
  AND c.project_id IS NOT DISTINCT FROM sqlc.narg('project_id')::uuid
  AND c.catalog_ready
  AND (sqlc.narg('runtime_id')::uuid IS NULL OR c.runtime_id=sqlc.narg('runtime_id')::uuid)
  AND (sqlc.narg('cwd')::text IS NULL OR c.cwd=sqlc.narg('cwd')::text)
ORDER BY c.fetched_at DESC, c.runtime_id LIMIT 1;
