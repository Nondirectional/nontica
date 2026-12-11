package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"nontica/internal/protocol"
)

// modelProbeTimeout bounds one get_available_models round trip. The probe
// must never block task execution, and a pi that hangs here is also a pi
// that cannot run tasks; the old list is kept meanwhile.
const modelProbeTimeout = 30 * time.Second

// piModelLister runs one pi RPC process and returns the models it reports.
// Kept behind an interface so tests never spawn a real pi.
type piModelLister interface {
	ListModels(ctx context.Context, executable string) ([]protocol.RuntimeModel, error)
}

// rpcModelProbe asks pi for its available models over the RPC protocol.
type rpcModelProbe struct {
	logger *slog.Logger
}

// piRPCModel mirrors the camelCase keys pi emits in the get_available_models
// response (verified against pi 1.6.1). It is kept separate from
// protocol.RuntimeModel so the server/desktop wire shape (snake_case) can
// evolve independently of pi's serialisation.
type piRPCModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	API           string   `json:"api"`
	Reasoning     bool     `json:"reasoning"`
	ContextWindow int64    `json:"contextWindow"`
	MaxTokens     int64    `json:"maxTokens"`
	Input         []string `json:"input"`
}

func (m piRPCModel) toRuntimeModel() protocol.RuntimeModel {
	return protocol.RuntimeModel{
		ID:            m.ID,
		Name:          m.Name,
		Provider:      m.Provider,
		API:           m.API,
		Reasoning:     m.Reasoning,
		ContextWindow: m.ContextWindow,
		MaxTokens:     m.MaxTokens,
		Input:         m.Input,
	}
}

// rpcModelFrame is the shape of one stdout line of `pi --mode rpc`. Only the
// get_available_models response matters; other frames (extension UI requests,
// session events) are ignored.
type rpcModelFrame struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Data    struct {
		Models []piRPCModel `json:"models"`
	} `json:"data"`
}

// modelStderrWriter forwards pi's stderr to the logger with a fixed prefix,
// one entry per line.
type modelStderrWriter struct {
	logger *slog.Logger
	prefix string
}

func (w *modelStderrWriter) Write(p []byte) (int, error) {
	if text := strings.TrimSpace(string(p)); text != "" {
		w.logger.Debug(w.prefix + text)
	}
	return len(p), nil
}

// ListModels starts pi in RPC mode, sends get_available_models and returns
// the reported list sorted by (Provider, ID) so the same input always yields
// the same JSON bytes (the heartbeat change detection relies on that).
func (p *rpcModelProbe) ListModels(ctx context.Context, executable string) ([]protocol.RuntimeModel, error) {
	logger := p.logger
	if logger == nil {
		logger = slog.Default()
	}
	path, err := exec.LookPath(executable)
	if err != nil {
		return nil, fmt.Errorf("pi executable not found: %w", err)
	}

	cmd := exec.CommandContext(ctx, path, "--mode", "rpc", "--no-session", "--offline", "--no-extensions")
	// Run from a neutral directory: pi discovers project-level config
	// (AGENTS.md, .pi/) from the cwd, and the model list must not depend on
	// whatever directory the daemon happened to start in.
	cmd.Dir = os.TempDir()
	cmd.Env = os.Environ()
	// A ctx timeout must kill the whole tree, not only the direct child: pi
	// spawns extension/helper processes that would otherwise outlive the probe.
	// SIGKILL on the group (negative pid) is the kill switch; exec's default
	// Cancel would only signal the leader. exec still enforces WaitDelay as a
	// backstop for the pipe copy to unblock.
	cmd.Cancel = func() error {
		return killProbeProcessGroup(cmd)
	}
	cmd.WaitDelay = 10 * time.Second
	configureProbeProcessGroup(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("pi stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, fmt.Errorf("pi stderr pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("pi stdin pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		_ = stdin.Close()
		return nil, fmt.Errorf("start pi: %w", err)
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(&modelStderrWriter{logger: logger, prefix: "[pi:models] "}, stderr)
	}()
	// If ctx expires while the read loop below is blocked in scanner.Scan,
	// nothing would unblock it: cmd.Cancel kills the process group, but a
	// descendant that escaped the group and inherited stdout keeps the pipe
	// open. Close the pipes ourselves once the kill has had time to land.
	ctxDone := ctx.Done()
	if ctxDone != nil {
		go func() {
			<-ctxDone
			time.Sleep(cmd.WaitDelay)
			_ = stdout.Close()
			_ = stderr.Close()
		}()
	}

	// pi exits on stdin EOF. Without the close it stays alive until the ctx
	// timeout, so the close is part of the protocol, not a cleanup step.
	_, writeErr := io.WriteString(stdin, "{\"type\":\"get_available_models\"}\n")
	_ = stdin.Close()
	if writeErr != nil {
		// pi died before reading the command. Reap it and drain the pipes so
		// the daemon (long-lived) does not accumulate zombies or leak fds.
		_, _ = io.Copy(io.Discard, stdout)
		<-stderrDone
		_ = cmd.Wait()
		return nil, fmt.Errorf("write get_available_models: %w", writeErr)
	}

	var models []protocol.RuntimeModel
	var probeErr error
	found := false
	scanner := bufio.NewScanner(stdout)
	// One models frame can be large (hundreds of models with long metadata);
	// the default 64 KiB scanner limit would turn it into a spurious parse error.
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var frame rpcModelFrame
		if err := json.Unmarshal([]byte(line), &frame); err != nil {
			continue
		}
		if frame.Type != "response" || frame.Command != "get_available_models" {
			continue
		}
		if !frame.Success {
			// Keep draining so pi reaches EOF and exits on its own.
			found = true
			models = nil
			probeErr = fmt.Errorf("pi get_available_models failed: %s", frame.Error)
			break
		}
		found = true
		models = make([]protocol.RuntimeModel, 0, len(frame.Data.Models))
		for _, m := range frame.Data.Models {
			models = append(models, m.toRuntimeModel())
		}
	}

	// The stdout pipe must be read to EOF before Wait (exec forbids Wait
	// while a pipe copy is outstanding) and pi dies with EPIPE if we stop
	// reading early, so on a parse failure we still drain.
	if scanner.Err() != nil && !found {
		_, _ = io.Copy(io.Discard, stdout)
	}
	<-stderrDone
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// pi's own error text beats its exit status: the frame tells the user
	// what went wrong (bad provider, auth), the status only says it died.
	if probeErr != nil {
		return nil, probeErr
	}
	if waitErr != nil {
		if found && len(models) > 0 {
			return sortModels(models), nil
		}
		return nil, fmt.Errorf("pi --mode rpc exited: %w", waitErr)
	}
	if !found || len(models) == 0 {
		return nil, errors.New("pi did not report models")
	}
	return sortModels(models), nil
}

// sortModels orders by Provider then ID so identical input serialises to
// identical JSON (D3 byte comparison).
func sortModels(models []protocol.RuntimeModel) []protocol.RuntimeModel {
	sort.Slice(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider {
			return models[i].Provider < models[j].Provider
		}
		return models[i].ID < models[j].ID
	})
	return models
}

// probeModels runs one probe with the model probe timeout.
func (d *Daemon) probeModels(ctx context.Context) ([]protocol.RuntimeModel, error) {
	lister := d.models
	if lister == nil {
		lister = &rpcModelProbe{logger: d.logger}
	}
	probeCtx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
	defer cancel()
	return lister.ListModels(probeCtx, d.cfg.PiExecutable)
}

// setModels stores a freshly probed list. It reports whether the list changed
// relative to the stored one: an unchanged list keeps modelsSent as it is so
// the heartbeat does not resend what the server already has.
func (d *Daemon) setModels(models []protocol.RuntimeModel) bool {
	raw, err := json.Marshal(sortModels(models))
	if err != nil {
		return false
	}
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if string(raw) == string(d.modelsJSON) {
		return false
	}
	d.modelsJSON = raw
	d.modelsSent = false
	return true
}

// pendingModels returns the list the server has not accepted yet as the exact
// bytes to send, or nil when there is nothing new. The caller hands the same
// bytes back to markModelsReported so a list that changed in between is not
// mistaken for delivered.
func (d *Daemon) pendingModels() []byte {
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if d.modelsJSON == nil || d.modelsSent {
		return nil
	}
	return d.modelsJSON
}

// markModelsReported records that the server accepted raw. It is a
// compare-and-set: only the list that was actually sent clears the pending
// flag, so a newer list stored by the probe loop meanwhile stays pending.
func (d *Daemon) markModelsReported(raw []byte) {
	d.modelsMu.Lock()
	defer d.modelsMu.Unlock()
	if len(raw) == 0 || string(raw) != string(d.modelsJSON) {
		return
	}
	d.modelsSent = true
}

// notifyModelsProbe wakes the probe loop without blocking; a pending wake is
// coalesced.
func (d *Daemon) notifyModelsProbe() {
	select {
	case d.modelsCond <- struct{}{}:
	default:
	}
}

// modelProbeLoop keeps the cached model list fresh: one probe right away,
// then every ModelsRefreshInterval, or earlier when a re-registration asks
// for it. A failed probe keeps the previous list (the UI must not lose its
// options because pi is briefly unavailable).
func (d *Daemon) modelProbeLoop(ctx context.Context) {
	refresh := func() {
		models, err := d.probeModels(ctx)
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Warn("probe models failed", "error", err)
			}
			return
		}
		if d.setModels(models) {
			d.logger.Info("runtime models updated", "models", len(models))
		}
	}
	refresh()

	interval := d.cfg.ModelsRefreshInterval
	if interval <= 0 {
		interval = DefaultModelsRefreshInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		case <-d.modelsCond:
			refresh()
		}
	}
}

// hasModel reports whether the last probed pi model list offers selector
// (`provider/id`), and whether a probe result exists at all. Title generation
// uses both halves for D3 (12-11): unavailable → skip, never replace with the
// turn's model; not probed yet → a different warning, because "no list yet"
// is a timing fact, not a missing model (the conversation is not retried).
func (d *Daemon) hasModel(selector string) (available, probed bool) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return false, false
	}
	d.modelsMu.Lock()
	raw := d.modelsJSON
	d.modelsMu.Unlock()
	if len(raw) == 0 {
		return false, false
	}
	var models []protocol.RuntimeModel
	if err := json.Unmarshal(raw, &models); err != nil {
		return false, false
	}
	for _, m := range models {
		if m.Provider+"/"+m.ID == selector {
			return true, true
		}
	}
	return false, true
}
