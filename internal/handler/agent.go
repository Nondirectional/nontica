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
	Instruction        string `json:"instruction"`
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
		Instruction:        pgtype.Text{String: req.Instruction, Valid: req.Instruction != ""},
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

type updateAgentRequest struct {
	// All fields are pointers: nil means "leave unchanged"; a non-nil value
	// updates the column, with the empty string clearing it.
	Name               *string `json:"name"`
	Model              *string `json:"model"`
	ThinkingLevel      *string `json:"thinking_level"`
	RuntimeID          *string `json:"runtime_id"`
	MaxConcurrentTasks *int32  `json:"max_concurrent_tasks"`
	Instruction        *string `json:"instruction"`
}

// updateAgentParams turns a PATCH body into sqlc params. A nil request field
// leaves the column alone. A non-nil field is either a value to set or, when
// it is the empty string, one of the clear_* / unset_runtime flags: the
// query's COALESCE chain cannot tell "absent" from "explicitly NULL", so the
// flags exist for exactly that distinction. The runtime existence check is the
// caller's job.
func updateAgentParams(req updateAgentRequest) (db.UpdateAgentParams, error) {
	params := db.UpdateAgentParams{} // zero values = leave everything unchanged
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return db.UpdateAgentParams{}, errors.New("name must not be empty")
		}
		params.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.Model != nil {
		params.Model = nullableText(*req.Model, &params.ClearModel)
	}
	if req.ThinkingLevel != nil {
		params.ThinkingLevel = nullableText(*req.ThinkingLevel, &params.ClearThinkingLevel)
	}
	if req.Instruction != nil {
		params.Instruction = nullableText(*req.Instruction, &params.ClearInstruction)
	}
	if req.MaxConcurrentTasks != nil {
		if *req.MaxConcurrentTasks < 1 {
			return db.UpdateAgentParams{}, errors.New("max_concurrent_tasks must be at least 1")
		}
		params.MaxConcurrentTasks = pgtype.Int4{Int32: *req.MaxConcurrentTasks, Valid: true}
	}
	// runtime_id is resolved by the caller: the empty string unbinds, a real
	// id must be checked against the DB first.
	if req.RuntimeID != nil {
		if *req.RuntimeID == "" {
			params.UnsetRuntime = true
			return params, nil
		}
		runtimeID, err := parseUUID(*req.RuntimeID)
		if err != nil {
			return db.UpdateAgentParams{}, errors.New("runtime_id must be a UUID")
		}
		params.RuntimeID = runtimeID
	}
	return params, nil
}

// nullableText maps a PATCH string to a nullable column: the empty string
// raises the clear flag instead of writing an empty value, so the column ends
// up NULL rather than ”.
func nullableText(s string, clear *bool) pgtype.Text {
	if s == "" {
		*clear = true
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

// UpdateAgent partially updates an agent configuration. Only fields present
// in the JSON body change; an absent field keeps its current value.
func (h *Handler) UpdateAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req updateAgentRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	params, err := updateAgentParams(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !params.UnsetRuntime && params.RuntimeID.Valid {
		if _, loadErr := h.DB.GetAgentRuntime(r.Context(), params.RuntimeID); loadErr != nil {
			if errors.Is(loadErr, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "runtime not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
	}

	params.ID = id
	agent, err := h.DB.UpdateAgent(r.Context(), params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update agent")
		return
	}
	h.Notifier.NotifyAgentUpserted(newAgentResponse(agent))
	writeJSON(w, http.StatusOK, newAgentResponse(agent))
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
