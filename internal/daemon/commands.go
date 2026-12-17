package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// engine command catalog probing (12-13-composer-slash-commands).
//
// The server asks a daemon to probe its provider with
// `daemon:request_commands` and the daemon answers over HTTP
// (`POST /api/daemon/runtime-commands`). Pi uses its slash-command catalog;
// Codex uses skills/list. Everything here is best-effort decoration: the
// catalog only fills the composer, so a failure is a Debug line and nothing
// else — no retry, no terminal-report outbox, no task state change.
//
// Concurrency: probes are serialized through one goroutine because a probe is a
// real backend process competing with task runs for the same machine. The WS reader
// goroutine must never block (a blocked reader also stops heartbeats), so it
// only enqueues; duplicates for the configuration already being probed are
// dropped (the answer is broadcast to every requester anyway).

const (
	// commandRequestBuffer bounds the queue of pending probe requests. The WS
	// reader drops the oldest entry when it is full: a user reopening a
	// composer must never be able to grow daemon memory.
	commandRequestBuffer = 8
	// commandReportTimeout bounds the HTTP report so a wedged server cannot pin
	// the probe goroutine forever.
	commandReportTimeout = 10 * time.Second
)

// commandCatalogLister runs one command probe. Kept behind an interface so the
// tests never spawn a real pi (same shape as modelLister).
type commandCatalogLister interface {
	ListCommands(ctx context.Context, executable string, opts agent.ExecOptions) ([]protocol.CommandInfo, error)
}

type codexSkillCatalogLister interface {
	ListCodexSkills(ctx context.Context, executable string, opts agent.ExecOptions) ([]protocol.CommandInfo, error)
}

// piCommandLister adapts internal/agent.ListCommands, which owns the argv
// assembly (buildPiArgs) and the RPC round trip. The agent package returns its
// own CommandInfo (it imports nothing else from the repo), so the snake_case
// wire shape is produced here — the same place pi_models.go turns pi's model
// rows into protocol.RuntimeModel.
type piCommandLister struct{}

func (piCommandLister) ListCommands(ctx context.Context, executable string, opts agent.ExecOptions) ([]protocol.CommandInfo, error) {
	commands, err := agent.ListCommands(ctx, executable, opts)
	return adaptAgentCommands(commands, err)
}

func (piCommandLister) ListCodexSkills(ctx context.Context, executable string, opts agent.ExecOptions) ([]protocol.CommandInfo, error) {
	commands, err := agent.ListCodexSkills(ctx, executable, opts)
	return adaptAgentCommands(commands, err)
}

func adaptAgentCommands(commands []agent.CommandInfo, err error) ([]protocol.CommandInfo, error) {
	if err != nil {
		return nil, err
	}
	out := make([]protocol.CommandInfo, 0, len(commands))
	for _, c := range commands {
		out = append(out, protocol.CommandInfo{
			Name:        c.Name,
			Description: c.Description,
			Source:      c.Source,
			Path:        c.Path,
			Scope:       c.Scope,
			Origin:      c.Origin,
		})
	}
	return out, nil
}

// enqueueCommandRequest hands one request to the probe goroutine without
// blocking the caller. A full buffer drops its OLDEST entry: the newest request
// is the one the user is waiting for.
func (d *Daemon) enqueueCommandRequest(payload protocol.DaemonRequestCommandsPayload) {
	select {
	case d.commandRequests <- payload:
		return
	default:
	}
	select {
	case dropped := <-d.commandRequests:
		d.logger.Debug("dropping oldest command request",
			"provider", dropped.Provider, "workspace_id", dropped.WorkspaceID,
			"agent_id", dropped.AgentID, "project_id", dropped.ProjectID)
	default:
	}
	select {
	case d.commandRequests <- payload:
	default:
		// Another producer refilled the slot between the two selects; losing
		// this request only costs one menu refresh, so it is not retried.
	}
}

// commandProbeLoop consumes queued requests serially until the daemon shuts
// down. One panic must not kill the loop (or the daemon): it is recovered and
// logged, and the next request still runs.
func (d *Daemon) commandProbeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case payload := <-d.commandRequests:
			func() {
				defer func() {
					if r := recover(); r != nil {
						d.logger.Error("command probe panicked", "panic", r, "stack", string(debug.Stack()))
					}
				}()
				d.handleCommandsRequest(ctx, payload)
			}()
		}
	}
}

// handleCommandsRequest runs one provider probe and reports its answer. An
// omitted provider keeps the legacy Pi meaning. The selected runtime must
// belong to the requested provider; a request for another machine is ignored.
//
// A request naming a runtime this daemon does not own is ignored: reporting the
// answer under a different runtime would attribute a catalog to a machine the
// server did not ask. An empty RuntimeID is the broadcast case (the agent is
// unbound or its runtime went offline) and is answered under this daemon's
// sorted first registered runtime of the requested provider, if one exists.
func (d *Daemon) handleCommandsRequest(ctx context.Context, payload protocol.DaemonRequestCommandsPayload) {
	provider := strings.TrimSpace(payload.Provider)
	if provider == "" {
		provider = protocol.ProviderPi
	}
	if !protocol.ValidProvider(provider) {
		d.logger.Debug("command request has unsupported provider",
			"provider", payload.Provider, "runtime_id", payload.RuntimeID, "agent_id", payload.AgentID)
		return
	}

	var selected Runtime
	for _, rt := range d.runtimeSnapshot() {
		if rt.Provider == provider && (payload.RuntimeID == "" || payload.RuntimeID == rt.ID) {
			selected = rt
			break
		}
	}
	if selected.ID == "" {
		d.logger.Debug("command request has no matching runtime",
			"provider", provider, "runtime_id", payload.RuntimeID, "agent_id", payload.AgentID)
		return
	}
	runtimeID := selected.ID

	// Merge only an identical probe configuration. Provider, runtime, workspace
	// and cwd all partition the answer, so a concurrent probe for another scope
	// is never mistaken for a duplicate.
	key := commandRequestKey(payload, provider, runtimeID)
	d.commandMu.Lock()
	if d.commandInflight == key {
		d.commandMu.Unlock()
		d.logger.Debug("command probe already running; ignoring duplicate request",
			"provider", provider, "workspace_id", payload.WorkspaceID,
			"agent_id", payload.AgentID, "project_id", payload.ProjectID)
		return
	}
	d.commandInflight = key
	d.commandMu.Unlock()
	defer func() {
		d.commandMu.Lock()
		d.commandInflight = ""
		d.commandMu.Unlock()
	}()

	opts, ok := d.commandProbeOptions(payload)
	if !ok {
		return
	}
	if err := prepareCommandProbeDir(payload); err != nil {
		d.logger.Debug("prepare command probe directory failed",
			"provider", provider, "runtime_id", runtimeID,
			"workspace_id", payload.WorkspaceID,
			"agent_id", payload.AgentID, "project_id", payload.ProjectID, "error", err)
		return
	}

	// Both listers apply their own 20s deadline; ctx only bounds a shutdown.
	commands, err := d.probeCommands(ctx, provider, d.commandExecutable(provider), opts)
	if err != nil {
		d.logger.Debug("probe commands failed",
			"provider", provider, "runtime_id", runtimeID,
			"workspace_id", payload.WorkspaceID,
			"agent_id", payload.AgentID, "project_id", payload.ProjectID, "error", err)
		return
	}
	if commands == nil {
		commands = []protocol.CommandInfo{}
	}

	reportCtx, cancel := context.WithTimeout(ctx, commandReportTimeout)
	defer cancel()
	piVersion := ""
	if provider == protocol.ProviderPi {
		piVersion = selected.CLIVersion
	}
	err = d.client.ReportRuntimeCommands(reportCtx, protocol.ReportRuntimeCommandsRequest{
		// The daemon id is what lets the server verify the runtime belongs to
		// this daemon (the bearer token is server-wide).
		Provider:    payload.Provider,
		WorkspaceID: payload.WorkspaceID,
		DaemonID:    d.daemonID,
		RequestID:   payload.RequestID,
		RuntimeID:   runtimeID,
		AgentID:     payload.AgentID,
		ProjectID:   payload.ProjectID,
		Cwd:         payload.Cwd,
		Commands:    commands,
		PiVersion:   piVersion,
	})
	if err != nil {
		// 404 is "this server does not have the feature yet" (old server), not
		// an error: the daemon only reports when asked, so this can only happen
		// against a server that asked but does not store — still a Debug line.
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusNotFound {
			d.logger.Debug("server does not accept runtime commands; dropping the catalog",
				"provider", provider, "runtime_id", runtimeID, "agent_id", payload.AgentID)
			return
		}
		d.logger.Debug("report runtime commands failed",
			"provider", provider, "runtime_id", runtimeID,
			"workspace_id", payload.WorkspaceID,
			"agent_id", payload.AgentID, "error", err)
	}
}

func (d *Daemon) commandExecutable(provider string) string {
	if e, ok := d.engines[provider]; ok && strings.TrimSpace(e.executable) != "" {
		return e.executable
	}
	if provider == protocol.ProviderCodex {
		return d.cfg.CodexExecutable
	}
	return d.cfg.PiExecutable
}

func (d *Daemon) probeCommands(
	ctx context.Context,
	provider, executable string,
	opts agent.ExecOptions,
) ([]protocol.CommandInfo, error) {
	if provider == protocol.ProviderCodex {
		if lister, ok := d.commands.(codexSkillCatalogLister); ok {
			return lister.ListCodexSkills(ctx, executable, opts)
		}
		if d.commands == nil {
			return (piCommandLister{}).ListCodexSkills(ctx, executable, opts)
		}
		return nil, errors.New("command lister does not support codex skills")
	}
	lister := d.commands
	if lister == nil {
		lister = piCommandLister{}
	}
	return lister.ListCommands(ctx, executable, opts)
}

// commandProbeOptions turns the agent snapshot of the request into the argv /
// env a real run would use, so the reported list matches what the agent can
// actually invoke. ok is false when the MCP extension cannot be prepared, which
// makes the probe useless (the agent's MCP-provided commands would be missing).
func (d *Daemon) commandProbeOptions(payload protocol.DaemonRequestCommandsPayload) (agent.ExecOptions, bool) {
	provider := strings.TrimSpace(payload.Provider)
	if provider == "" {
		provider = protocol.ProviderPi
	}
	if !protocol.ValidProvider(provider) {
		return agent.ExecOptions{}, false
	}
	if provider == protocol.ProviderCodex {
		// Codex discovers skills from its own user/repo/system locations. Pi
		// skills, MCP inheritance and extension switches are unrelated, and
		// the probe receives no per-run environment credentials.
		return agent.ExecOptions{
			Cwd:    payload.Cwd,
			Logger: d.logger,
		}, true
	}

	opts := agent.ExecOptions{
		Cwd:                 payload.Cwd,
		Skills:              payload.Agent.Skills,
		InheritPiMCP:        payload.Agent.MCPInheritPi,
		InheritPiExtensions: payload.Agent.ExtensionsInheritPi,
		Logger:              d.logger,
	}
	// Same gate as handleTask: an agent only reaches its MCP servers when they
	// are explicitly enabled AND non-empty; the shared static extension then
	// registers exactly this list from NONTICA_MCP_SERVERS.
	if !payload.Agent.MCPEnabled || len(payload.Agent.MCPServers) == 0 {
		return opts, true
	}
	extPath, err := ensureMCPExtensionPath(d.logger)
	if err != nil {
		d.logger.Debug("unpack mcp extension for command probe failed", "agent_id", payload.AgentID, "error", err)
		return agent.ExecOptions{}, false
	}
	serversJSON, err := mcpServersEnvJSON(payload.Agent.MCPServers)
	if err != nil {
		d.logger.Debug("render mcp servers for command probe failed", "agent_id", payload.AgentID, "error", err)
		return agent.ExecOptions{}, false
	}
	opts.MCPExtensionPath = extPath
	opts.Env = append(opts.Env, "NONTICA_MCP_SERVERS="+serversJSON)
	return opts, true
}

// A project-less conversation runs in the workspace directory and nobody
// creates it ahead of time (handleTask applies the same rule). Only create
// that workspace-level directory; a missing project root must fail on its own
// rather than acquiring an empty directory as a probe side effect.
func prepareCommandProbeDir(payload protocol.DaemonRequestCommandsPayload) error {
	if payload.ProjectID != "" || strings.TrimSpace(payload.WorkspaceID) == "" {
		return nil
	}
	cwd := strings.TrimSpace(payload.Cwd)
	if cwd == "" || !filepath.IsAbs(cwd) {
		return errors.New("workspace command probe requires an absolute cwd")
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return fmt.Errorf("create workspace directory for command probe: %w", err)
	}
	return nil
}

// commandRequestKey keeps legacy Pi (empty provider and workspace) on its old
// (agent, project) merge key while isolating every scoped provider probe.
func commandRequestKey(
	payload protocol.DaemonRequestCommandsPayload,
	provider, runtimeID string,
) string {
	if payload.Provider == "" && payload.WorkspaceID == "" {
		return commandProbeKey(payload.AgentID, payload.ProjectID)
	}
	return commandProbeKey(provider, runtimeID, payload.WorkspaceID,
		payload.AgentID, payload.ProjectID, payload.Cwd)
}

// commandProbeKey joins the components that define one probe configuration.
func commandProbeKey(parts ...string) string {
	return strings.Join(parts, "|")
}
