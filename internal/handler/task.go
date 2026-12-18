package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"nontica/internal/protocol"

	db "nontica/pkg/db/generated"
)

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
	Prompt string `json:"prompt"`
	// Cwd is rejected when present (design §2.2): cwd is derived from the
	// project's root_path since 008, and silently ignoring the key would make
	// callers believe an override took effect. The field exists only so the
	// handler can tell "key sent" from "key absent".
	Cwd           *string                    `json:"cwd"`
	ProjectID     string                     `json:"project_id"`
	AgentID       string                     `json:"agent_id"`
	Model         string                     `json:"model"`
	ThinkingLevel string                     `json:"thinking_level"`
	Priority      int32                      `json:"priority"`
	Source        string                     `json:"source"`
	ContextFiles  []protocol.TaskContextFile `json:"context_files"`
}

// cwdIsDerived is the error answer for any create body that still carries a
// cwd key (design §2.4).
const cwdIsDerived = "cwd is derived from project; send project_id instead"

// CreateTask enqueues a task under a project. The project is required: the
// task's cwd is a snapshot of project.root_path and its workspace the
// project's own — both are filled by the server in the insert transaction,
// never taken from the request.
//
// Agent resolution (design §2.3): an explicit agent_id must exist in the
// workspace; otherwise the project's default agent; otherwise the workspace
// agent (system_key 'nino'), created on first use. Model / thinking_level
// are optional overrides; when empty the agent's values are captured at enqueue time.
func (h *Handler) CreateTask(w http.ResponseWriter, r *http.Request) {
	var req createTaskRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}
	if req.Cwd != nil {
		writeError(w, http.StatusBadRequest, cwdIsDerived)
		return
	}

	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}

	req.ThinkingLevel = normalizeLevel(req.ThinkingLevel)
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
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

	if req.ProjectID == "" {
		writeError(w, http.StatusBadRequest, "project_id is required")
		return
	}
	projectID, err := parseUUID(req.ProjectID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "project_id must be a UUID")
		return
	}

	// One transaction: read the project FOR SHARE (a concurrent delete
	// serialises instead of cascading the row out from under the insert),
	// resolve the agent (may lazy-create the workspace agent), insert.
	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	project, err := q.GetProjectForShare(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && project.WorkspaceID != ws.ID) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}

	agent, ok := h.resolveAgentForTask(ctx, w, ws.ID, req.AgentID, &project)
	if !ok {
		return
	}

	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:  agent.ID,
		Source:   source,
		Priority: req.Priority,
		Prompt:   prompt,
		// cwd is a derived snapshot of project.root_path (PRD W5); the
		// redundant workspace_id is the project's own — the DB trigger
		// task_project_workspace_check rejects a mismatched pair.
		Cwd:           project.RootPath,
		ProjectID:     project.ID,
		WorkspaceID:   project.WorkspaceID,
		Model:         pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel: pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ContextFiles:  encodeContextFiles(contextFiles),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	if !h.allowTaskInput(w, task) {
		return
	}
	if (req.Model != "" || req.ThinkingLevel != "") && !h.allowOverride(w, ctx, q, task) {
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}

	h.notifyTaskQueued(ctx, uuidString(task.TargetRuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusCreated, newTaskResponse(task))
}

// resolveAgentForTask implements the agent priority (design §2.3) inside the
// caller's transaction: an explicit agent_id must exist in the workspace
// (400 when it belongs to another one); otherwise the project's default
// agent; otherwise the workspace agent (system_key 'nino'), created on first
// use. The response is written when ok is false. project is nil for a
// project-less conversation: the default-agent level is then skipped because
// there is no project to carry one.
// explicit id → the project's default agent → the workspace agent (Nino).
func (h *Handler) resolveAgentForTask(ctx context.Context, w http.ResponseWriter, workspaceID pgtype.UUID, rawID string, project *db.Project) (db.Agent, bool) {
	agent, err := h.resolveAgentForTaskCtx(ctx, workspaceID, rawID, project)
	if err == nil {
		return agent, true
	}
	var httpErr *httpError
	if errors.As(err, &httpErr) {
		writeError(w, httpErr.status, httpErr.message)
		return db.Agent{}, false
	}
	writeError(w, http.StatusInternalServerError, "failed to resolve agent")
	return db.Agent{}, false
}

// httpError carries a status and client-facing message through the ctx-based
// agent resolution so both HTTP and non-HTTP callers (auto-run scheduler)
// share one code path.
type httpError struct {
	status  int
	message string
}

func (e *httpError) Error() string { return e.message }

// resolveAgentForTaskCtx is resolveAgentForTask without the response writer;
// errors come back as *httpError (client faults) or plain errors (500).
func (h *Handler) resolveAgentForTaskCtx(ctx context.Context, workspaceID pgtype.UUID, rawID string, project *db.Project) (db.Agent, error) {
	if rawID != "" {
		id, err := parseUUID(rawID)
		if err != nil {
			return db.Agent{}, &httpError{http.StatusBadRequest, "agent_id must be a UUID"}
		}
		agent, err := h.DB.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return db.Agent{}, &httpError{http.StatusBadRequest, "agent belongs to another workspace"}
		}
		if err != nil {
			return db.Agent{}, err
		}
		return agent, nil
	}
	if project != nil && project.DefaultAgentID.Valid {
		agent, err := h.DB.GetAgent(ctx, project.DefaultAgentID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The default agent was deleted after the project was written;
			// ClearDefaultAgent keeps this rare. Fall through to Nino rather
			// than 500: the task is still perfectly runnable.
			slog.Warn("project default agent missing; falling back to workspace agent",
				"project_id", uuidString(project.ID), "agent_id", uuidString(project.DefaultAgentID))
		} else if err != nil {
			return db.Agent{}, err
		} else {
			return agent, nil
		}
	}
	agent, _, err := h.ensureNino(ctx, workspaceID)
	if err != nil {
		return db.Agent{}, err
	}
	return agent, nil
}

// ListTasks lists the workspace's tasks newest first, optionally filtered by
// status, agent, issue or project. Conversation turns are hidden unless
// include_conversations=1 (PRD D10): they live in the conversation view, not
// in the task list.
func (h *Handler) ListTasks(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	params := db.ListTasksParams{WorkspaceID: ws.ID, Lim: 100, Off: 0}
	if !truthyParam(r, "include_conversations") {
		params.HideConversations = pgtype.Bool{Bool: true, Valid: true}
	}
	if archived, err := parseTriStateBool(r, "archived"); err != nil {
		writeError(w, http.StatusBadRequest, "archived must be 1 or 0")
		return
	} else if archived != nil {
		params.Archived = pgtype.Bool{Bool: *archived, Valid: true}
	}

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
	if raw := r.URL.Query().Get("project_id"); raw != "" {
		id, err := parseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "project_id must be a UUID")
			return
		}
		params.ProjectID = id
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

// loadTaskInWorkspace loads one task scoped to the workspace: a UUID that
// exists under another workspace is 404 (no existence leak). The handler
// writes the response itself when ok is false.
func (h *Handler) loadTaskInWorkspace(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, id pgtype.UUID) (db.Task, bool) {
	task, err := h.DB.GetTaskInWorkspace(r.Context(), db.GetTaskInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return db.Task{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return db.Task{}, false
	}
	return task, true
}

// GetTask returns one task.
func (h *Handler) GetTask(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.loadTaskInWorkspace(w, r, ws.ID, id); !ok {
		return
	}
	task, err := h.DB.GetTask(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// ListTaskMessages returns the transcript entries after after_seq, in order.
func (h *Handler) ListTaskMessages(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.loadTaskInWorkspace(w, r, ws.ID, id); !ok {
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
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	ctx := r.Context()
	task, ok := h.loadTaskInWorkspace(w, r, ws.ID, id)
	if !ok {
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
		h.touchConversationByTask(ctx, updated)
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

// ArchiveTask is the DELETE of the human API: soft delete (archived_at) for
// terminal tasks only. The status guard lives here because the row must keep
// its terminal status even while archived; the WHERE clause of the query makes
// a repeated call a no-op that still answers 204.
func (h *Handler) ArchiveTask(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	task, ok := h.loadTaskInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}
	if task.ArchivedAt.Valid {
		// Idempotent: archiving twice is not an error, and the status is the
		// same 204 as the first call so clients need no special case. No
		// notification — the snapshot the clients hold is already correct.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !isTerminalStatus(task.Status) {
		writeError(w, http.StatusConflict, "task is not terminal; cancel it first")
		return
	}
	updated, err := h.DB.ArchiveTask(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		// The UPDATE's status predicate (the atomic backstop for the
		// pre-check above) matched zero rows: either the row was archived
		// between the load and the UPDATE (idempotent 204, no push) or its
		// status left the terminal set in the same window (a cancelled
		// task racing the archive, same 409 as the pre-check).
		if task.ArchivedAt.Valid {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeError(w, http.StatusConflict, "task is not terminal; cancel it first")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive task")
		return
	}
	h.notifyTaskUpserted(newTaskResponse(updated))
	w.WriteHeader(http.StatusNoContent)
}

// RestoreTask un-archives an archived task; a never-archived row matches zero
// rows in the query and answers 404 like a missing task.
func (h *Handler) RestoreTask(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	if _, ok := h.loadTaskInWorkspace(w, r, ws.ID, id); !ok {
		return
	}
	updated, err := h.DB.RestoreTask(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore task")
		return
	}
	h.notifyTaskUpserted(newTaskResponse(updated))
	writeJSON(w, http.StatusOK, newTaskResponse(updated))
}

// SteerTask appends a steering message to a running task. The daemon picks it
// up and forwards it to pi as a steer command.
func (h *Handler) SteerTask(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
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
	task, ok := h.loadTaskInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}
	if task.Source == taskSourceAuto {
		writeError(w, http.StatusConflict, "unattended runs do not accept steering")
		return
	}
	if task.Status != "running" {
		writeError(w, http.StatusConflict, "task is not running")
		return
	}

	if !h.allowTaskInput(w, task) {
		return
	}
	var supplement db.TaskSupplement
	var err error
	if task.Provider == "codex" {
		supplement, err = h.DB.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{
			TaskID:  id,
			Message: message,
		})
	} else {
		supplement, err = h.DB.CreateSupplement(ctx, db.CreateSupplementParams{
			TaskID:  id,
			Message: message,
		})
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "task is not running")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create supplement")
		return
	}
	h.Notifier.NotifyTaskSupplement(uuidString(id), uuidString(task.RuntimeID))
	writeJSON(w, http.StatusAccepted, newSupplementResponse(supplement))
}
