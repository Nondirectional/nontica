package handler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Notifier decouples HTTP handlers from the WebSocket hub. Step 4 swaps the
// no-op implementation for the real hub.
type Notifier interface {
	NotifyTaskAvailable(runtimeID, taskID string)
	NotifyTaskCancelled(taskID, runtimeID string)
	NotifyTaskSupplement(taskID, runtimeID string)
}

type noopNotifier struct{}

func (noopNotifier) NotifyTaskAvailable(string, string)  {}
func (noopNotifier) NotifyTaskCancelled(string, string)  {}
func (noopNotifier) NotifyTaskSupplement(string, string) {}

func orNoop(n Notifier) Notifier {
	if n == nil {
		return noopNotifier{}
	}
	return n
}

// notifyRuntime wakes one runtime that work may be waiting. An empty runtime ID
// means the task is not bound to a runtime yet: every online runtime is woken
// so any of them can claim it.
func (h *Handler) notifyRuntime(runtimeID, taskID string) {
	if runtimeID == "" {
		return
	}
	slog.Debug("wake runtime", "runtime_id", runtimeID, "task_id", taskID)
	h.Notifier.NotifyTaskAvailable(runtimeID, taskID)
}

// NotifyRetryQueued wakes the runtime that can serve a retry enqueued outside
// an HTTP request (the runtime sweeper). agentID is the retried task's agent;
// an unbound agent falls back to every online runtime.
func (h *Handler) NotifyRetryQueued(ctx context.Context, agentID pgtype.UUID, taskID string) {
	agentRuntimeID := ""
	if agentID.Valid {
		agent, err := h.DB.GetAgent(ctx, agentID)
		switch {
		case err == nil:
			agentRuntimeID = uuidString(agent.RuntimeID)
		case !errors.Is(err, pgx.ErrNoRows):
			slog.Warn("load agent for retry wake-up", "err", err, "agent_id", uuidString(agentID))
		}
	}
	h.notifyTaskQueued(ctx, agentRuntimeID, taskID)
}

// notifyTaskQueued wakes the runtime that can serve a freshly queued task,
// falling back to every online runtime for unbound agents.
func (h *Handler) notifyTaskQueued(ctx context.Context, agentRuntimeID, taskID string) {
	if agentRuntimeID != "" {
		h.notifyRuntime(agentRuntimeID, taskID)
		return
	}
	runtimes, err := h.DB.ListAgentRuntimes(ctx)
	if err != nil {
		slog.Warn("list runtimes for wake-up", "err", err)
		return
	}
	for _, rt := range runtimes {
		if rt.Status == "online" {
			h.notifyRuntime(uuidString(rt.ID), taskID)
		}
	}
}
