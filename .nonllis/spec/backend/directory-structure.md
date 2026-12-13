# Directory Structure (backend, Go)

> How the Go code is organised, where new code goes, and the dependency rules that keep packages testable. Mirrors the layout table in `quality-guidelines.md` §Project layout; that section is the summary, this one is the map.

## Directory Layout

```
cmd/
  server/            HTTP + WS server entry (main.go: routing, middleware wiring) + runtime_sweeper.go
  nontica/           CLI (cobra). One file per command group:
                     main.go (root, --server/--token), client.go (apiClient for the human API),
                     daemon.go (daemon start), daemon_autostart*.go (login-service registration),
                     task.go / agent.go / runtime.go
  migrate/           embedded SQL migrations runner
internal/
  protocol/          wire types shared by server and daemon (JSON tags are the contract)
  config/            server env config (Load, IsLoopbackBind, sweeper knobs)
  middleware/        HumanAuth / HumanAuthWS / DaemonAuth
  handler/           HTTP handlers (human API + daemon API); no business transactions here
  service/           transactional task state machine (claim, retry, fail, cancel)
  daemonws/          daemon WebSocket hub (zero DB access; heartbeat logic injected)
  uiws/              human-side WebSocket hub (GET /api/ws; snapshot/subscribe injected)
  daemon/            the machine agent: poll loop, pi execution, outbox, cancel watcher, config
  agent/             Backend interface + pi RPC implementation (stdlib only; multica-derived, attribution headers)
pkg/db/
  queries/           sqlc sources          generated/  sqlc output (committed)
  migrations/        NNNSQL up/down pairs + runner
```

## Module Organization

- **`cmd/*` is thin.** A `cmd` file parses flags, builds the collaborators, and calls into `internal/*`. No business logic, no SQL. `cmd/nontica/daemon_autostart*.go` is the one place that talks to the OS service manager (systemd / launchd / XDG) — `internal/daemon` never knows how it was launched.
- **Dependency direction:** `handler → service → db`; `daemonws` / `uiws` must not import `handler` (inject `HeartbeatHandler` / `SnapshotFunc` instead); `internal/agent` imports nothing else from the repo.
  - **That includes `internal/protocol`.** When the agent package must hand a pi answer to the daemon, it declares the type in its **own** vocabulary and the daemon's adapter produces the `protocol.*` wire shape — never loosen the import rule for a signature's sake (12-13-composer-slash-commands: the first dispatch brief asked for `agent.ListCommands` to return `[]protocol.CommandInfo`, which silently broke this rule; caught in review and rewritten). Two instances to copy from: `pi_models.go` `piRPCModel.toRuntimeModel() → protocol.RuntimeModel` and `daemon/commands.go` `piCommandLister.ListCommands` mapping `agent.CommandInfo → protocol.CommandInfo`. The pi-side camelCase decoding struct (`piRPCModel` / `piRPCCommand`) always lives in the **same** package as the mapping so a golden fixture can pin both ends.

```go
// WRONG: internal/agent imports the wire package to save an adapter.
func ListCommands(ctx context.Context, exe string, opts ExecOptions) ([]protocol.CommandInfo, error)

// CORRECT: agent owns its type; the daemon adapter owns the wire shape.
//   internal/agent:   type CommandInfo struct { Name, Description, Source, Path, Scope, Origin string }
//   internal/daemon:  func (piCommandLister) ListCommands(...) ([]protocol.CommandInfo, error) { … c → protocol.CommandInfo{…} }
```
- **Per-GOOS code goes in `_<os>.go` files with a `//go:build` line as the first line**, and an `_<other>.go` for everything else (`internal/agent/pi_cleanup_{linux,other}.go`, `cmd/nontica/daemon_autostart_{linux,darwin,other}.go`). Pure helpers that only *format* platform artifacts (e.g. `daemon_autostart_plist.go`) live in a **tag-free** file so their tests run on Linux.

## Platform seams (the pattern for OS-integrating code)

`cmd/nontica/daemon_autostart.go` is the reference:

```go
var (
	autostartSupported = platformAutostartSupported   // func() bool
	writeAutostart     = platformWriteAutostart        // func(autostartSpec) (autostartState, bool, error)
	removeAutostart    = platformRemoveAutostart       // func() (autostartState, bool, error)
	readAutostart      = platformReadAutostart         // func() (autostartState, error)
	startAutostart     = platformStartAutostart        // func(io.Writer) error
)
type commandRunner func(name string, args ...string) (string, error)
var runCommand commandRunner = defaultRunCommand      // systemctl / loginctl / launchctl go through here
var systemdAvailable = func() bool { … exec.LookPath("systemctl") … }   // linux only
```

Rules learned here:
- Every external process goes through `runCommand`; `exec.LookPath` does **not** honour an `execCommand` seam, so a presence check needs its own seam variable (`systemdAvailable`).
- Seams are package-level vars: tests must not use `t.Parallel`, and must restore every seam in `t.Cleanup`. Isolate the filesystem with `t.Setenv("HOME", t.TempDir())` + `t.Setenv("XDG_CONFIG_HOME", …)`; never touch the developer's real `~/.config/systemd/user`.
- A seam function that returns `(state, changed, err)` lets the CLI print "written" vs "already up to date" without a second read.

## Ownership marker (service files)

Any file nontica writes into a system location carries a first-line marker — `# managed by nontica daemon autostart` for unit / `.desktop` files, the plist key `ManagedBy = nontica-daemon-autostart` for LaunchAgents. A file at our path **without** the marker is the user's: `enable` and `disable` return `errAutostartUnmanaged` and leave it untouched; `status` reports `managed=false` plus a note. Check the marker *before* writing or removing, and never widen the marker match beyond "a line starts with the exact marker".

## Naming Conventions

- Command group files: `cmd/nontica/<group>.go`; constructor `new<Group>Cmd() *cobra.Command`, subcommands `new<Group><Sub>Cmd()`. `Short` strings are English (matching the rest of the CLI); runtime messages printed to the user are Simplified Chinese.
- Tests co-located: `<file>_test.go`; a test that only builds under one GOOS gets the same `//go:build` line.
- Error values that callers test with `errors.Is` are package-level `errXxx` vars; user-facing wrap text is Chinese only at the CLI layer (cobra `RunE`), errors from platform code stay English so `errors.Is` matching stays trivial.

## Examples

- OS-integrating CLI with seams and idempotent writes: `cmd/nontica/daemon_autostart.go` + `daemon_autostart_linux.go` + `daemon_autostart_linux_test.go` (fake systemctl maintains the wants link the way systemd does).
- Platform artifact formatting kept pure and host-testable: `cmd/nontica/daemon_autostart_plist.go` + `daemon_autostart_plist_test.go`.
- Per-GOOS process helpers: `internal/agent/proc_{unix,windows}.go`, `pi_cleanup_{linux,other}.go`.
