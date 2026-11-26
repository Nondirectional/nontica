# Backend Development Guidelines

> Conventions for the nontica backend (Go 1.26, chi, sqlc + pgx/v5, PostgreSQL 17). Derived from Multica's server design; see `quality-guidelines.md` §Attribution for the license obligations that follow from that.

## Pre-Development Checklist

- [ ] Read [Quality Guidelines](./quality-guidelines.md) §Toolchain (PATH, GOPROXY, lint/test gate) before running anything
- [ ] Touching SQL or the task state machine? Read [Database Guidelines](./database-guidelines.md) §Query conventions (lock order, CAS, retry whitelist, orphan recovery)
- [ ] Porting code from Multica? Add the attribution header (see Quality §Attribution)
- [ ] Run `sqlc generate` after editing `pkg/db/queries/*.sql`; commit `pkg/db/generated`

## Quality Check

- [ ] `go build ./... && go vet ./... && golangci-lint run ./...` → 0 issues
- [ ] `DATABASE_URL=… go test -race -count=1 ./...` → all green (DB tests skip without the env)
- [ ] Daemon API changes keep terminal reports idempotent (200 on already-terminal rows)
- [ ] Any new retry path checks `cancel_requested_at IS NULL`
- [ ] New task/runtime/agent mutation broadcasts the matching `ui:*` frame **after** commit; sweeper paths go through `NotifyTasksChanged` / `NotifyRuntimesChanged`

## Guidelines Index

| Guide | Description | Status |
|-------|-------------|--------|
| [Directory Structure](./directory-structure.md) | Module organization — see the layout table in Quality Guidelines for now | Partial |
| [Database Guidelines](./database-guidelines.md) | sqlc conventions, migrations, task CAS pattern, orphan recovery, sqlc gotchas | Filled |
| [Error Handling](./error-handling.md) | Daemon API status-code matrix lives in Quality §Errors | Partial |
| [Quality Guidelines](./quality-guidelines.md) | Toolchain, layout, attribution, cancellation/process/goroutine/logging rules, review-derived rules | Filled |
| [Logging Guidelines](./logging-guidelines.md) | Keys and levels live in Quality §Logging | Partial |
| [Human-side WebSocket](./quality-guidelines.md#human-side-websocket-get-apiws-internaluiws) | `internal/uiws` hub, `ui:*` frames, hook rule (commit → notify), snapshot ordering, auth + origin | Filled |
