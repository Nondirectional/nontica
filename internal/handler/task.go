package handler

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"nontica/internal/protocol"

	db "nontica/pkg/db/generated"
)

const defaultAgentName = "default"

// validTaskStatuses mirrors the task.status CHECK constraint.
var validTaskStatuses = map[string]bool{
	"queued":     true,
	"dispatched": true,
	"running":    true,
	"completed":  true,
	"failed":     true,
	"cancelled":  true,
}

type createTaskRequest struct {
	Prompt        string                     `json:"prompt"`
	Cwd           string                     `json:"cwd"`
	AgentID       string                     `json:"agent_id"`
	Model         string                     `json:"model"`
	ThinkingLevel string                     `json:"thinking_level"`
	Priority      int32                      `json:"priority"`
	Source        string                     `json:"source"`
	ContextFiles  []protocol.TaskContextFile `json:"context_files"`
}

// CreateTask enqueues a task. The cwd must be an absolute, existing directory:
// it is the working directory the daemon will run pi in.
//
// With no agent_id the task goes to the agent named "default", created on first
// use. Model / thinking_level are optional overrides; when empty the agent's
// values apply at claim time.
func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}

	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}

	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" {
		writeError(w, http.StatusBadRequest, "cwd is required")
		return
	}
	if !filepath.IsAbs(cwd) {
		writeError(w, http.StatusBadRequest, "cwd must be an absolute path")
		return
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		writeError(w, http.StatusBadRequest, "cwd must be an existing directory")
		return
	}

	source := req.Source
	if source == "" {
		source = "api"
	}
	if source != "api" && source != "cli" {
		writeError(w, http.StatusBadRequest, "source must be api or cli")
		return
	}

	contextFiles, _, err := validateContextFiles(req.ContextFiles)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	agent, ok := h.resolveAgent(w, r, req.AgentID)
	if !ok {
		return
	}

	task, err := h.DB.CreateTask(r.Context(), db.CreateTaskParams{
		AgentID:       agent.ID,
		Source:        source,
		Priority:      req.Priority,
		Prompt:        prompt,
		Cwd:           cwd,
		Model:         pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel: pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ContextFiles:  encodeContextFiles(contextFiles),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}

	h.notifyTaskQueued(r.Context(), uuidString(agent.RuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusCreated, newTaskResponse(task))
}

// resolveAgent returns the requested agent, or the shared "default" agent,
// creating it when the database has none yet.
func (h *Handler) resolveAgent(w http.ResponseWriter, r *http.Request, rawID string) (db.Agent, bool) {
	ctx := r.Context()
	if rawID != "" {
		id, err := parseUUID(rawID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
			return db.Agent{}, false
		}
		agent, err := h.DB.GetAgent(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "agent not found")
			return db.Agent{}, false
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load agent")
			return db.Agent{}, false
		}
		return agent, true
	}

	agent, err := h.DB.GetAgentByName(ctx, defaultAgentName)
	if err == nil {
		return agent, true
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to load default agent")
		return db.Agent{}, false
	}

	agent, err = h.DB.CreateAgent(ctx, db.CreateAgentParams{
		Name:               defaultAgentName,
		Provider:           "pi",
		MaxConcurrentTasks: 1,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create default agent")
		return db.Agent{}, false
	}
	return agent, true
}

// ListTasks lists tasks newest first, optionally filtered by status and agent.
func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	params := db.ListTasksParams{Lim: 100, Off: 0}

	if raw := r.URL.Query().Get("status"); raw != "" {
		if !validTaskStatuses[raw] {
			writeError(w, http.StatusBadRequest, "unknown status")
			return
		}
		params.Status = pgtype.Text{String: raw, Valid: true}
	}
	if raw := r.URL.Query().Get("agent_id"); raw != "" {
		id, err := parseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
			return
		}
		params.AgentID = id
	}
	if raw := r.URL.Query().Get("issue_id"); raw != "" {
		id, err := parseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "issue_id must be a UUID")
			return
		}
		params.IssueID = id
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if limit > 500 {
			limit = 500
		}
		params.Lim = int32(limit)
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return
		}
		params.Off = int32(offset)
	}

	tasks, err := h.DB.ListTasks(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list tasks")
		return
	}
	out := make([]taskResponse, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, newTaskResponse(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

// GetTask returns one task.
func (h *Handler) GetTask(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	task, err := h.DB.GetTask(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// ListTaskMessages returns the transcript entries after after_seq, in order.
func (h *Handler) ListTaskMessages(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	var afterSeq int32
	if raw := r.URL.Query().Get("after_seq"); raw != "" {
		seq, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || seq < 0 {
			writeError(w, http.StatusBadRequest, "after_seq must be a non-negative integer")
			return
		}
		afterSeq = int32(seq)
	}

	messages, err := h.DB.ListTaskMessages(r.Context(), db.ListTaskMessagesParams{
		TaskID:   id,
		AfterSeq: afterSeq,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list task messages")
		return
	}
	out := make([]messageResponse, 0, len(messages))
	for _, m := range messages {
		out = append(out, newMessageResponse(m))
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

// CancelTask cancels a queued task immediately, or requests cancellation of a
// dispatched/running task. The latter only sets cancel_requested_at: the task
// becomes cancelled when the daemon confirms the process is gone.
func (h *Handler) CancelTask(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	ctx := r.Context()
	task, err := h.DB.GetTask(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}

	switch task.Status {
	case "queued":
		updated, err := h.DB.CancelQueuedTask(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "task is no longer queued")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to cancel task")
			return
		}
		h.advanceIssueAndNotify(ctx, updated)
		h.notifyTaskUpserted(newTaskResponse(updated))
		writeJSON(w, http.StatusOK, newTaskResponse(updated))

	case "dispatched", "running":
		updated, err := h.DB.RequestTaskCancel(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "task already reached a terminal state")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to request cancellation")
			return
		}
		// Wake the daemon so it interrupts immediately instead of waiting for
		// its next status poll.
		h.Notifier.NotifyTaskCancelled(uuidString(updated.ID), uuidString(updated.RuntimeID))
		h.notifyTaskUpserted(newTaskResponse(updated))
		writeJSON(w, http.StatusOK, newTaskResponse(updated))

	default:
		writeError(w, http.StatusConflict, "task already finished")
	}
}

// SteerTask appends a steering message to a running task. The daemon picks it
// up and forwards it to pi as a steer command.
func (h *Handler) SteerTask(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	var req struct {
		Message string `json:"message"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		writeError(w, http.StatusBadRequest, "message is required")
		return
	}

	ctx := r.Context()
	task, err := h.DB.GetTask(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if task.Status != "running" {
		writeError(w, http.StatusConflict, "task is not running")
		return
	}

	supplement, err := h.DB.CreateSupplement(ctx, db.CreateSupplementParams{
		TaskID:  id,
		Message: message,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create supplement")
		return
	}
	h.Notifier.NotifyTaskSupplement(uuidString(id), uuidString(task.RuntimeID))
	writeJSON(w, http.StatusAccepted, newSupplementResponse(supplement))
}
