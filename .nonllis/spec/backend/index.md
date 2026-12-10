# Backend Development Guidelines

> Conventions for the nontica backend (Go 1.26, chi, sqlc + pgx/v5, PostgreSQL 17). Derived from Multica's server design; see `quality-guidelines.md` §Attribution for the license obligations that follow from that.

## Pre-Development Checklist

- [ ] Read [Quality Guidelines](./quality-guidelines.md) §Toolchain (PATH, GOPROXY, lint/test gate) before running anything
- [ ] Touching SQL or the task state machine? Read [Database Guidelines](./database-guidelines.md) §Query conventions (lock order, CAS, retry whitelist, orphan recovery)
- [ ] Writing a PATCH endpoint that can clear a nullable column? Read [Database Guidelines](./database-guidelines.md#partial-update-with-clear-semantics-patch-endpoints) — `COALESCE` alone cannot set NULL; use the `clear_*` flag pattern
- [ ] Adding or changing a list endpoint's `archived` filter, a `DELETE` that hides instead of deletes, or an undo route? Read [Database Guidelines](./database-guidelines.md) §Archive layer (tri-state `archived` narg with per-table unset default, status-guarded `ArchiveTask`, restore-on-unarchived = 404) and [Quality Guidelines](./quality-guidelines.md) §Archive = soft delete — `DELETE` = archive + `POST …/restore` pair, no batch endpoint
- [ ] Changing how pi is launched or what reaches its system prompt? Read [Quality Guidelines](./quality-guidelines.md#agent-instruction--task-brief-delivery-since-11-27-pi-capabilities) §Agent instruction & task brief delivery — files via `--append-system-prompt`, never `--system-prompt`, never the worktree `AGENTS.md`; and if the change touches the nontica in-tool extensions, per-run credentials, or the agent's MCP servers, also [§Static extension assets & task-run env credentials](./quality-guidelines.md#static-extension-assets--task-run-env-credentials-since-12-04-optimize-issue-tool-extension) — static go:embed assets unpacked to `~/.nontica/extensions/`, per-run values via `ExecOptions.Env` only, `filteredEnv` strips daemon-owned `NONTICA_*`; and if the change adds or edits a `nontica_api` action, also the same section's **Model-face field whitelist (agents)**, PATCH semantics, list_issues scope copy, run_issue run-id wording and get_task truncation contracts — forbidden agent keys error out before any request, never silently dropped
- [ ] Adding per-task inputs that must reach the agent's working directory? Read [Quality Guidelines](./quality-guidelines.md#context-files-since-11-28-task-context-files) §Context files — `task.context_files` JSONB, daemon writes `<cwd>/.nontica/context/` after `StartTask`, wipe-then-write, never trust the wire path
- [ ] Porting code from Multica? Add the attribution header (see Quality §Attribution)
- [ ] Run `sqlc generate` after editing `pkg/db/queries/*.sql`; commit `pkg/db/generated`
- [ ] Adding a CLI command or OS-integrating code (service managers, files under `~/.config`, `~/Library`)? Read [Directory Structure](./directory-structure.md) §Platform seams + §Ownership marker — external commands go through `runCommand`, files carry the ownership marker, tests isolate `HOME`
- [ ] Adding a human-API route or handler? Read [Quality Guidelines](./quality-guidelines.md#workspace-scoping-since-11-29-workspace-project) §Workspace scoping — everything except `GET|POST /api/workspaces` lives under `/api/workspaces/{workspace_id}` behind `RequireWorkspace`; load rows with the `…InWorkspace` queries (cross-workspace → 404), notify with the row's `workspace_id`, and never accept `cwd` in a body
- [ ] Touching the human API's HTTP surface (routes, methods, headers)? Read [Quality Guidelines](./quality-guidelines.md#human-side-websocket-get-apiws-internaluiws) §Human-side WebSocket → CORS — a route without an OPTIONS answer breaks every dev-mode write
- [ ] Touching listener / env config (`BIND_ADDR`, `HUMAN_TOKEN`, sweeper knobs)? Read [Quality Guidelines](./quality-guidelines.md#listener-exposure-internalconfigconfiggo-since-11-26-server-expose) §Listener exposure — non-loopback without a token must fail in `Load()`
- [ ] Adding a `go build` line, touching daemon wire types / `/api/daemon` routes / the heartbeat ack, or changing `/api/health`? Read [Quality Guidelines](./quality-guidelines.md#版本与兼容闸门-internalversion-since-12-09-release-version-foundation) §版本与兼容闸门 — ldflags on every build (`GOBUILD` / `compute_ldflags`), `dev` always passes, Auth → Gate order, ack fields `omitempty`, 426 never exits the daemon, `service` identity key on health
- [ ] Touching `deploy/`, `scripts/deploy.sh`, `Makefile` deploy targets, or adding a server env var / compose service? Read [Deployment Guidelines](./deployment-guidelines.md) — prod env is declared only in `docker-compose.prod.yml` + `.env.example`; reverse proxy joins the ERP network by name (never the loopback publish); `deploy.sh` has the UTF-8 `$var（` rule and server-side health/DNS checks

## Quality Check

- [ ] `go build ./... && go vet ./... && golangci-lint run ./...` → 0 issues
- [ ] `DATABASE_URL=… go test -race -count=1 ./...` → all green (DB tests skip without the env)
- [ ] **Green must mean the DB tests RAN.** `newTestPool` `t.Skip`s when `TEST_DATABASE_URL` / `DATABASE_URL` cannot connect and the package still reports `ok` — a wrong port or another project's Postgres on 5433 produces a fully green run with zero handler tests executed (12-08: the pre-task "baseline" was exactly that). Before trusting a green `./internal/handler/`, run one DB test with `-v` and confirm it is `--- PASS`, not `--- SKIP`, or `rg -c '^--- SKIP'` is 0. With `-p 1` the cross-package `TestClaimTasksForRuntimes_Concurrent` advisory-lock race does not fire; a single failure of that test under default parallelism is not a regression signal on its own
- [ ] Daemon API changes keep terminal reports idempotent (200 on already-terminal rows)
- [ ] Any new retry path checks `cancel_requested_at IS NULL`
- [ ] New task/runtime/agent mutation broadcasts the matching `ui:*` frame **after** commit; sweeper paths go through `NotifyTasksChanged` / `NotifyRuntimesChanged`
- [ ] `cmd/nontica` changes: `go test ./cmd/nontica/` green **and** `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` + `CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/` (the `_<os>.go` files are invisible to the host build)
- [ ] A new `BIND_ADDR` spelling? Add a row to `TestIsLoopbackBind` / `TestLoad_BindAddrRequiresToken` (`internal/config/config_test.go`) — hostnames and brackets are non-loopback by design

## Guidelines Index

| Guide | Description | Status |
|-------|-------------|--------|
| [Directory Structure](./directory-structure.md) | Go layout map, dependency direction, `_<os>.go` convention, platform seams (`runCommand` / `systemdAvailable`), ownership marker for service files, naming | Filled |
| [Database Guidelines](./database-guidelines.md) | sqlc conventions, migrations, task CAS pattern, orphan recovery, sqlc gotchas | Filled |
| [Error Handling](./error-handling.md) | Daemon API status-code matrix lives in Quality §Errors | Partial |
| [Quality Guidelines](./quality-guidelines.md) | Toolchain, layout, attribution, cancellation/process/goroutine/logging rules, review-derived rules, §Listener exposure (`IsLoopbackBind` + sweeper knobs), §Daemon autostart contract (mechanism selection, `Restart=on-failure` rationale, escaping), §版本与兼容闸门 (git-tag version injection, strict `x.y.z`, `dev` passes, 426 + `Retry-After`, daemon waits instead of exiting, health `service` identity key) | Filled |
| [Logging Guidelines](./logging-guidelines.md) | Keys and levels live in Quality §Logging | Partial |
| [Deployment Guidelines](./deployment-guidelines.md) | Prod compose stack (`deploy/prod/`), one-command `make deploy` flow, Caddy append protocol, external-network reverse proxy (why loopback publish is unreachable from a sibling compose), `deploy.sh` rules (UTF-8 `$var（`, server-side health/DNS), `deploy-daemon` rules (`DAEMON_HOST`, never `autostart enable`, health = `daemon registered`, keep-5 backups, `ROLLBACK=previous`), host ops facts (registry transfer, Apple Silicon manifest gotcha), client hookup | Filled |
| [Human-side WebSocket](./quality-guidelines.md#human-side-websocket-get-apiws-internaluiws) | `internal/uiws` hub, `ui:*` frames, hook rule (commit → notify), snapshot ordering, auth + origin | Filled |
