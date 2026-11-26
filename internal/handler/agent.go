package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

type createAgentRequest struct {
	Name               string `json:"name"`
	Model              string `json:"model"`
	ThinkingLevel      string `json:"thinking_level"`
	RuntimeID          string `json:"runtime_id"`
	MaxConcurrentTasks int    `json:"max_concurrent_tasks"`
}

// CreateAgent creates a reusable agent configuration.
func (h *Handler) CreateAgent(w http.ResponseWriter, r *http.Request) {
	var req createAgentRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.MaxConcurrentTasks < 0 {
		writeError(w, http.StatusBadRequest, "max_concurrent_tasks must not be negative")
		return
	}
	maxConcurrent := int32(req.MaxConcurrentTasks)
	if maxConcurrent == 0 {
		maxConcurrent = 1
	}

	params := db.CreateAgentParams{
		Name:               name,
		Provider:           "pi",
		Model:              pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel:      pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		MaxConcurrentTasks: maxConcurrent,
	}
	if req.RuntimeID != "" {
		runtimeID, err := parseUUID(req.RuntimeID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "runtime_id must be a UUID")
			return
		}
		if _, err := h.DB.GetAgentRuntime(r.Context(), runtimeID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "runtime not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
		params.RuntimeID = runtimeID
	}

	agent, err := h.DB.CreateAgent(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create agent")
		return
	}
	h.Notifier.NotifyAgentUpserted(newAgentResponse(agent))
	writeJSON(w, http.StatusCreated, newAgentResponse(agent))
}

// ListAgents lists agent configurations, newest first.
func (h *Handler) ListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := h.DB.ListAgents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agents")
		return
	}
	out := make([]agentResponse, 0, len(agents))
	for _, a := range agents {
		out = append(out, newAgentResponse(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

// ListRuntimes lists registered daemon runtimes.
func (h *Handler) ListRuntimes(w http.ResponseWriter, r *http.Request) {
	runtimes, err := h.DB.ListAgentRuntimes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtimes")
		return
	}
	out := make([]runtimeResponse, 0, len(runtimes))
	for _, rt := range runtimes {
		out = append(out, newRuntimeResponse(rt))
	}
	writeJSON(w, http.StatusOK, map[string]any{"runtimes": out})
}
