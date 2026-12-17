package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// executeCodexHelper is replaceable in package tests so the daemon-side
// routing, isolation options and failure handling can be exercised without a
// real Codex account or app-server process.
var executeCodexHelper = agent.ExecuteCodexHelper

// resolveCodexHelperModel ties a post-turn helper to the runtime that ran the
// completed task. The runtime must still be a Codex registration on this
// machine and its latest model catalog must have been acknowledged by the
// server. Re-reading a default here could select a different model.
func (d *Daemon) resolveCodexHelperModel(task protocol.ClaimedTask, model string) (string, error) {
	if task.ExecutionProvider() != protocol.ProviderCodex {
		return "", fmt.Errorf("helper provider = %q, want codex", task.ExecutionProvider())
	}
	runtimeID := strings.TrimSpace(task.RuntimeID)
	if runtimeID == "" {
		return "", errors.New("codex helper has no runtime id")
	}
	if strings.TrimSpace(model) == "" {
		return "", errors.New("codex helper model is unknown")
	}

	d.mu.RLock()
	rt, ok := d.runtimes[runtimeID]
	d.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("codex runtime %q is no longer registered on this machine", runtimeID)
	}
	if rt.Provider != protocol.ProviderCodex {
		return "", fmt.Errorf("runtime %q belongs to %q, not codex", runtimeID, rt.Provider)
	}
	if rt.models == nil {
		return "", fmt.Errorf("codex runtime %q has no acknowledged model catalog", runtimeID)
	}
	if !rt.models.codexReady(model) {
		return "", fmt.Errorf("codex model %q is not in the acknowledged catalog of runtime %q", model, runtimeID)
	}
	return model, nil
}

// runCodexHelper is the shared lifecycle for Codex conversation-title and
// follow-up runs. It resolves the model against the original runtime's
// acknowledged catalog, supplies only the isolated helper fields to
// ExecuteCodexHelper, and keeps process tracking, cancellation and result
// consumption identical to the existing Pi helpers. A false result means the
// helper did not complete successfully and the caller must keep its fallback.
func (d *Daemon) runCodexHelper(
	ctx context.Context,
	task protocol.ClaimedTask,
	kind string,
	model string,
	instructionName string,
	instruction string,
	prompt string,
	timeout time.Duration,
	taskLog *slog.Logger,
) (agent.Result, bool) {
	resolvedModel, err := d.resolveCodexHelperModel(task, model)
	if err != nil {
		taskLog.Warn("codex helper target unavailable; skipping",
			"helper", kind,
			"runtime_id", task.RuntimeID,
			"model", model,
			"error", err,
		)
		return agent.Result{}, false
	}

	instructionPath, err := writeInstructionFile(taskLog, instructionName, instruction)
	if err != nil {
		taskLog.Warn("write codex helper instruction file failed", "helper", kind, "error", err)
		return agent.Result{}, false
	}
	defer cleanupTempPromptDir(taskLog, filepath.Dir(instructionPath))

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	session, err := executeCodexHelper(runCtx, prompt, agent.ExecOptions{
		Model:               resolvedModel,
		AppendSystemPrompts: []string{instructionPath},
		ExecutablePath:      d.cfg.CodexExecutable,
		Timeout:             timeout,
		Logger:              taskLog,
	})
	if err != nil {
		taskLog.Warn("codex helper run failed to start", "helper", kind, "error", err)
		return agent.Result{}, false
	}
	if session == nil {
		taskLog.Warn("codex helper returned no session", "helper", kind)
		return agent.Result{}, false
	}

	processKey := task.ID + ":" + kind
	d.trackTaskProcess(processKey, session.Pid)
	defer d.untrackTaskProcess(processKey)

	result := consumeHelperSession(runCtx, session)
	// The grace period drains the process, it does not extend authorization
	// to publish a result after cancellation or the generation deadline.
	if runCtx.Err() != nil {
		taskLog.Warn("discarding late codex helper result", "helper", kind, "error", runCtx.Err())
		return agent.Result{}, false
	}
	if result.Status != agent.StatusCompleted {
		taskLog.Warn("codex helper run did not complete",
			"helper", kind,
			"status", result.Status,
			"failure_reason", result.FailureReason,
			"error", result.Error,
		)
		return agent.Result{}, false
	}
	return result, true
}
