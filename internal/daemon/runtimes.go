package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
	"nontica/internal/version"
)

// engine describes an installed adapter, not an online registration. The map
// of adapters is immutable once Run starts. Each task starts its own backend process.
type engine struct {
	backend    agent.Backend
	executable string
	probe      func(context.Context, string) (string, error)
	models     modelLister
}

type Runtime struct {
	ID            string
	Provider      string
	MaxConcurrent int32
	CLIVersion    string
	models        *runtimeModels
	gone          chan struct{}
}

func (d *Daemon) installRuntime(rt Runtime) {
	d.mu.Lock()
	d.runtimes[rt.ID] = rt
	d.mu.Unlock()
	d.runtimeChanged()
}

func (d *Daemon) runtimeChanged() {
	signalPollerWakeup(d.runtimeSetCh)
	signalPollerWakeup(d.wsRuntimeChanged)
}

func (d *Daemon) runtimeSnapshot() []Runtime {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]Runtime, 0, len(d.runtimes))
	for _, rt := range d.runtimes {
		out = append(out, rt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (d *Daemon) runtimeIDs() []string {
	runtimes := d.runtimeSnapshot()
	ids := make([]string, len(runtimes))
	for i, rt := range runtimes {
		ids[i] = rt.ID
	}
	return ids
}

// Title generation still uses the Pi model selector until the utility-model
// settings become provider-aware.
func (d *Daemon) hasModel(selector string) (bool, bool) {
	for _, rt := range d.runtimeSnapshot() {
		if rt.Provider == protocol.ProviderPi && rt.models != nil {
			return rt.models.hasModel(selector, rt.Provider)
		}
	}
	return false, false
}

func probePi(ctx context.Context, executable string) (string, error) {
	return probeCLI(ctx, executable, "pi")
}

func probeCodex(ctx context.Context, executable string) (string, error) {
	return probeCLI(ctx, executable, "codex")
}

func probeCLI(ctx context.Context, executable, name string) (string, error) {
	path, err := exec.LookPath(executable)
	if err != nil {
		return "", fmt.Errorf("%s executable not found: %w", name, err)
	}
	versionCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(versionCtx, path, "--version")
	configureProbeProcessGroup(cmd)
	cmd.Cancel = func() error { return killProbeProcessGroup(cmd) }
	cmd.WaitDelay = time.Second
	if name == protocol.ProviderCodex {
		cmd.Env = []string{}
		for _, v := range os.Environ() {
			if !strings.HasPrefix(v, "NONTICA_") {
				cmd.Env = append(cmd.Env, v)
			}
		}
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s --version failed: %w: %s", name, err, strings.TrimSpace(string(output)))
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	if first == "" {
		return "unknown", nil
	}
	return strings.TrimSpace(first), nil
}

// Register one provider per request: a legacy server rejecting Codex must
// never prevent Pi from registering or renewing its own runtime.
func (d *Daemon) registerRequest(provider, cliVersion string) protocol.DaemonRegisterRequest {
	rt := protocol.DaemonRegisterRuntime{Provider: provider, CLIVersion: cliVersion, MaxConcurrentTasks: d.cfg.MaxConcurrent}
	if provider == protocol.ProviderCodex {
		rt.Capabilities = []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions, protocol.CapabilityCodexSkills, protocol.CapabilityCodexAuto}
	}
	return protocol.DaemonRegisterRequest{
		DaemonID: d.daemonID, DeviceName: d.cfg.DeviceName, CLIVersion: cliVersion,
		DaemonVersion: version.Version, Runtimes: []protocol.DaemonRegisterRuntime{rt},
	}
}

func (d *Daemon) registerWithRetry(ctx context.Context, provider, cliVersion string) (Runtime, error) {
	req := d.registerRequest(provider, cliVersion)
	upgradeLogged := false
	for {
		resp, err := d.client.Register(ctx, req)
		if err == nil {
			if len(resp.Runtimes) == 1 {
				row := resp.Runtimes[0]
				if row.Provider == "" {
					row.Provider = protocol.ProviderPi
				}
				if row.Provider == provider && row.ID != "" {
					return Runtime{
						ID: row.ID, Provider: provider, CLIVersion: cliVersion,
						MaxConcurrent: row.MaxConcurrentTasks,
						models:        newRuntimeModels(), gone: make(chan struct{}, 1),
					}, nil
				}
			}
			err = fmt.Errorf("unexpected runtime registration for %s", provider)
		}
		delay := d.cfg.PollInterval
		var up *upgradeRequiredError
		var rejected *requestError
		switch {
		case errors.As(err, &up):
			if !upgradeLogged {
				d.logger.Error("daemon version rejected by server; waiting for upgrade", "daemon_version", version.String(), "minimum", up.Version, "retry_after", up.RetryAfter, "hint", "upgrade with make deploy-daemon")
				upgradeLogged = true
			}
			delay = up.RetryAfter
		case provider == protocol.ProviderCodex && errors.As(err, &rejected) && rejected.StatusCode == http.StatusBadRequest:
			d.logger.Error("server rejected codex runtime; check server support before enabling codex", "error", err)
			delay = time.Minute
		default:
			d.logger.Error("register daemon failed; retrying", "provider", provider, "error", err)
		}
		if waitErr := sleepWithContext(ctx, delay); waitErr != nil {
			return Runtime{}, waitErr
		}
	}
}

// Each provider owns discovery, registration, model probing and heartbeat.
// A gone row invalidates only that registration, including any pending ACKs.
func (d *Daemon) runProvider(ctx context.Context, provider string, e engine) {
	logger := d.logger.With("provider", provider)
	first := true
	var lastRenewal time.Time
	for ctx.Err() == nil {
		v, err := e.probe(ctx, e.executable)
		if err != nil {
			logger.Error("backend unavailable; retrying", "executable", e.executable, "error", err)
			if sleepWithContext(ctx, 30*time.Second) != nil {
				return
			}
			continue
		}
		rt, err := d.registerWithRetry(ctx, provider, v)
		if err != nil {
			return
		}
		// Recover only at startup, before publishing the ID to the poller.
		// Re-registering a live runtime must never fail its in-flight work.
		if first {
			d.recoverOrphans(ctx, rt.ID)
			first = false
		}
		d.installRuntime(rt)
		logger.Info("daemon registered", "daemon_id", d.daemonID, "runtime_id", rt.ID, "cli_version", v, "daemon_version", version.String())
		regCtx, stop := context.WithCancel(ctx)
		var loops sync.WaitGroup
		loops.Go(func() {
			rt.models.probeLoop(regCtx, logger, e.models, e.executable, d.cfg.ModelsRefreshInterval)
		})
		loops.Go(func() { d.runRuntimeHeartbeat(regCtx, rt) })
		select {
		case <-ctx.Done():
		case <-rt.gone:
			logger.Warn("runtime is gone server-side; re-registering", "runtime_id", rt.ID)
		}
		stop()
		d.mu.Lock()
		delete(d.runtimes, rt.ID)
		d.mu.Unlock()
		d.runtimeChanged()
		loops.Wait()
		// Renew immediately once. Bound repeated "gone" responses per provider.
		if wait := time.Until(lastRenewal.Add(time.Minute)); wait > 0 {
			if sleepWithContext(ctx, wait) != nil {
				return
			}
		}
		lastRenewal = time.Now()
	}
}

func (d *Daemon) recoverOrphans(ctx context.Context, runtimeID string) {
	recoverCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	recovered, err := d.client.RecoverOrphans(recoverCtx, runtimeID)
	if err != nil && ctx.Err() == nil {
		d.logger.Warn("recover orphaned tasks failed", "runtime_id", runtimeID, "error", err)
	} else if recovered > 0 {
		d.logger.Warn("recovered orphaned tasks left by a previous daemon run", "runtime_id", runtimeID, "tasks", recovered)
	}
}

func (d *Daemon) requestReregister(runtimeID string) {
	d.mu.RLock()
	rt, ok := d.runtimes[runtimeID]
	d.mu.RUnlock()
	if ok {
		signalPollerWakeup(rt.gone)
	}
}

func (d *Daemon) runRuntimeHeartbeat(ctx context.Context, rt Runtime) {
	interval := d.cfg.HeartbeatInterval
	if sleepWithContext(ctx, time.Duration(rand.Int63n(int64(interval)))) != nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		d.sendRuntimeHeartbeat(ctx, rt)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (d *Daemon) sendRuntimeHeartbeat(ctx context.Context, rt Runtime) {
	raw := rt.models.pendingModels()
	var models []protocol.RuntimeModel
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &models); err != nil {
			d.logger.Warn("invalid cached models", "runtime_id", rt.ID, "error", err)
			return
		}
	}
	ack, err := d.client.Heartbeat(ctx, rt.ID, models)
	if err != nil {
		if ctx.Err() == nil {
			d.logger.Warn("heartbeat failed", "runtime_id", rt.ID, "error", err)
		}
		return
	}
	if ack.RuntimeID != rt.ID || ctx.Err() != nil {
		return
	}
	if !ack.RuntimeGone {
		rt.models.markModelsReported(raw)
		if len(raw) > 0 && rt.Provider == protocol.ProviderCodex {
			signalPollerWakeup(d.runtimeSetCh)
		}
	}
	d.handleHeartbeatAck(*ack)
}

// claimTargets is separate from the WS subscription: an unready runtime
// still needs heartbeats and cancellation messages for in-flight tasks.
func (d *Daemon) claimTargets() (ids, capabilities []string) {
	for _, rt := range d.runtimeSnapshot() {
		if rt.Provider == protocol.ProviderCodex {
			if !rt.models.codexReady("") {
				continue
			}
			capabilities = []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions, protocol.CapabilityCodexSkills, protocol.CapabilityCodexAuto}
		}
		ids = append(ids, rt.ID)
	}
	return ids, capabilities
}

var errCatalogChanged = agent.ErrCodexCatalogChanged

// validateCodexSession checks the persisted session a conversation/issue
// Codex task carries. The server only hands out a generation greater than
// zero after binding the session to this runtime, so a missing generation or
// an unknown state fails closed rather than starting an untracked thread.
// fresh has no id; candidate/submitted/confirmed all carry one. lost is a
// dead end: the server requires an explicit restart before another run.
func validateCodexSession(task protocol.ClaimedTask) error {

	// A confirmed-lost session must be reopened explicitly. Keep the failure
	// reason distinct so the server stops retrying instead of treating it as
	// a generic agent_error.
	if task.CodexThreadState == "lost" {
		return fmt.Errorf("%w: codex session state lost; manual reopen required", agent.ErrSessionUnrecoverable)
	}
	if task.SessionGeneration <= 0 {
		return fmt.Errorf("codex persistent session requires a generation")
	}
	switch task.CodexThreadState {
	case "fresh":
		if task.CodexThreadID != "" {
			return fmt.Errorf("fresh codex session must not carry a thread id")
		}
	case "candidate", "submitted", "confirmed":
		if task.CodexThreadID == "" {
			return fmt.Errorf("codex session state %q requires a thread id", task.CodexThreadState)
		}
	default:
		return fmt.Errorf("unsupported codex session state %q", task.CodexThreadState)
	}
	return nil
}

func (d *Daemon) validateRoute(task protocol.ClaimedTask) error {
	if skill := task.CodexSkill; skill != nil && (task.ExecutionProvider() != protocol.ProviderCodex || skill.RuntimeID == "" || skill.RuntimeID != task.RuntimeID || skill.Name == "" || skill.Path == "") {
		return errors.New("invalid Codex skill routing")
	}
	d.mu.RLock()
	rt, ok := d.runtimes[task.RuntimeID]
	d.mu.RUnlock()
	provider := task.ExecutionProvider()
	if d.engines[provider].backend == nil {
		return fmt.Errorf("unsupported task provider %q", task.Provider)
	}
	if ok && rt.Provider != provider {
		return fmt.Errorf("runtime %q cannot execute %q tasks", task.RuntimeID, provider)
	}
	if provider == protocol.ProviderCodex {
		switch task.Source {
		case "api", "cli":
		case "auto":
			if task.IssueID == "" || task.ConversationID != "" || task.CodexSkill != nil || !task.RunMCP {
				return errors.New("unattended Codex requires an Issue and scoped run tools without a skill override")
			}
		default:
			return fmt.Errorf("unsupported codex source %q", task.Source)
		}
		// Conversations and issues keep a durable thread across processes;
		// standalone tasks stay on the temporary-thread path (P2).
		if task.IssueID != "" || task.ConversationID != "" {
			if err := validateCodexSession(task); err != nil {
				return err
			}
		}
	}
	if provider == protocol.ProviderCodex && (!ok || !rt.models.codexReady(task.Model)) {
		return fmt.Errorf("%w: model %q on runtime %q", errCatalogChanged, task.Model, task.RuntimeID)
	}
	if !ok {
		return fmt.Errorf("runtime %q is no longer registered", task.RuntimeID)
	}
	return nil
}

func sessionFileName(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}
