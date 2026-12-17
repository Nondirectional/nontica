package handler

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

const (
	modelError = "model must be one of the runtime's available models"
	levelError = "thinking_level is not supported by the selected model"
)

func (h *Handler) runtimeOnline(rt db.AgentRuntime) bool {
	return rt.Status == "online" && rt.LastSeenAt.Valid &&
		time.Since(rt.LastSeenAt.Time).Seconds() <= h.Cfg.RuntimeStaleSeconds
}

// Keep HTTP, snapshot and heartbeat projections identical. A populated catalog
// establishes routing readiness, not successful authentication to a model.
func (h *Handler) runtimeView(rt db.AgentRuntime) runtimeResponse {
	view := newRuntimeResponse(rt)
	switch {
	case !h.runtimeOnline(rt):
		view.Status = "offline"
		view.BlockedReason = "runtime_offline"
	case rt.Provider == protocol.ProviderCodex && !h.Cfg.HasSeparateCredentials():
		view.BlockedReason = "credentials_required"
	case rt.Provider == protocol.ProviderCodex && !slices.ContainsFunc(view.Models, usableModel):
		view.BlockedReason = "models_unavailable"
	}
	return view
}

func usableModel(m protocol.RuntimeModel) bool { return strings.TrimSpace(m.ID) != "" }

// Catalogs are considered one machine at a time. An effort advertised for the
// same ID on a different machine is not sufficient for a bound session.
func codexBlock(runtimes []db.AgentRuntime, model, level string) string {
	// Match the App Server adapter and claim SQL for pre-validation rows.
	level = normalizeLevel(level)
	reason := "runtime_offline"
	for _, rt := range runtimes {
		if rt.Provider != protocol.ProviderCodex {
			continue
		}
		if reason == "runtime_offline" {
			reason = "models_unavailable"
		}
		models := decodeRuntimeModels(rt.Models)
		hasDefault := slices.ContainsFunc(models, func(m protocol.RuntimeModel) bool { return m.Default })
		for _, m := range models {
			if !usableModel(m) {
				continue
			}
			if reason == "models_unavailable" {
				reason = "model_unavailable"
			}
			if model != "" && m.ID != model {
				continue
			}
			if model == "" && level != "" && hasDefault && !m.Default {
				continue
			}
			if level == "" || m.ThinkingLevels == nil || slices.Contains(*m.ThinkingLevels, level) {
				return ""
			}
			reason = "thinking_level_unavailable"
		}
	}
	return reason
}

func (h *Handler) onlineRuntimes(ctx context.Context, q *db.Queries, provider string) ([]db.AgentRuntime, error) {
	rows, err := q.ListAgentRuntimes(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(rt db.AgentRuntime) bool { return rt.Provider != provider || !h.runtimeOnline(rt) }), nil
}

// Overrides are validated after the insert trigger freezes the session's
// effective provider and selectors, before commit. Keep Pi task globs intact.
func (h *Handler) allowOverride(w http.ResponseWriter, ctx context.Context, q *db.Queries, t db.Task) bool {
	if t.Provider == protocol.ProviderPi {
		return allowLevel(w, t.ThinkingLevel.String)
	}
	return h.allowSelection(w, ctx, q, t.Provider, t.TargetRuntimeID, t.Model.String, t.ThinkingLevel.String)
}

func normalizeLevel(level string) string { return strings.ToLower(strings.TrimSpace(level)) }

func allowLevel(w http.ResponseWriter, level string) bool {
	if level != "" && !protocol.ValidThinkingLevel(level) {
		writeError(w, http.StatusBadRequest, "thinking_level must be one of off, minimal, low, medium, high, xhigh")
		return false
	}
	return true
}

func (h *Handler) allowSelection(w http.ResponseWriter, ctx context.Context, q *db.Queries, provider string, target pgtype.UUID, model, level string) bool {
	if provider == protocol.ProviderCodex {
		level = normalizeLevel(level)
	}
	if !allowLevel(w, level) {
		return false
	}
	var runtimes []db.AgentRuntime
	if target.Valid {
		rt, err := q.GetAgentRuntime(ctx, target)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			writeError(w, http.StatusBadRequest, "runtime not found")
			return false
		case err != nil:
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return false
		case rt.Provider != provider:
			writeError(w, http.StatusBadRequest, "runtime belongs to another provider")
			return false
		}
		if provider == protocol.ProviderPi {
			if err := validateAgentModel(rt, model); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return false
			}
			return true
		}
		runtimes = []db.AgentRuntime{rt}
	} else if provider == protocol.ProviderCodex && (model != "" || level != "") {
		var err error
		runtimes, err = h.onlineRuntimes(ctx, q, provider)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load runtimes")
			return false
		}
	} else {
		return true
	}

	// No catalog means unknown, not incompatible. Offline work may queue.
	switch codexBlock(runtimes, model, level) {
	case "model_unavailable":
		writeError(w, http.StatusBadRequest, modelError)
		return false
	case "thinking_level_unavailable":
		writeError(w, http.StatusBadRequest, levelError)
		return false
	}
	return true
}
