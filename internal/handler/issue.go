package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// Issue endpoints (11-28-issue-layer). An issue is the human-facing unit of
// work; each run under it is an ordinary task whose issue_id points back here.
// Issue status is advanced by the system (service/issue.go) as runs start and
// finish; the human API may only make the transitions in that file's whitelist.

// validIssueStatuses mirrors the issue.status CHECK constraint.
var validIssueStatuses = map[string]bool{
	service.IssueStatusOpen:       true,
	service.IssueStatusInProgress: true,
	service.IssueStatusInReview:   true,
	service.IssueStatusDone:       true,
}

type issueResponse struct {
	ID             string                `json:"id"`
	Title          string                `json:"title"`
	Description    string                `json:"description"`
	Status         string                `json:"status"`
	DefaultAgentID *string               `json:"default_agent_id,omitempty"`
	Cwd            string                `json:"cwd"`
	ContextFiles   []taskContextFileView `json:"context_files,omitempty"`
	CreatedAt      string                `json:"created_at"`
	UpdatedAt      string                `json:"updated_at"`
}

func newIssueResponse(i db.Issue) issueResponse {
	return issueResponse{
		ID:             uuidString(i.ID),
		Title:          i.Title,
		Description:    i.Description,
		Status:         i.Status,
		DefaultAgentID: uuidPtr(i.DefaultAgentID),
		Cwd:            i.Cwd,
		// decodeContextFiles returns nil for an empty column, so an issue
		// without files omits the key entirely.
		ContextFiles: contextFileViews(decodeContextFiles(i.ContextFiles)),
		CreatedAt:    timestamp(i.CreatedAt),
		UpdatedAt:    timestamp(i.UpdatedAt),
	}
}

type createIssueRequest struct {
	Title          string                     `json:"title"`
	Description    string                     `json:"description"`
	DefaultAgentID string                     `json:"default_agent_id"`
	Cwd            string                     `json:"cwd"`
	ContextFiles   []protocol.TaskContextFile `json:"context_files"`
}

type updateIssueRequest struct {
	Title          *string `json:"title"`
	Description    *string `json:"description"`
	DefaultAgentID *string `json:"default_agent_id"`
	Cwd            *string `json:"cwd"`
	Status         *string `json:"status"`
}

// validateIssueCwd is the issue counterpart of CreateTask's cwd check.
func validateIssueCwd(cwd string) (string, error) {
	if cwd == "" {
		return "", errors.New("cwd is required")
	}
	if !filepath.IsAbs(cwd) {
		return "", errors.New("cwd must be an absolute path")
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return "", errors.New("cwd must be an existing directory")
	}
	return cwd, nil
}

// CreateIssue handles POST /api/issues. The issue starts as open; it moves to
// in_progress on its first run and to in_review when the latest run completes.
func (h *Handler) CreateIssue(w http.ResponseWriter, r *http.Request) {
	var req createIssueRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	cwd, err := validateIssueCwd(req.Cwd)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	files, _, err := validateContextFiles(req.ContextFiles)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	agentID := pgtype.UUID{}
	if req.DefaultAgentID != "" {
		id, ok := h.lookupAgentID(w, r, req.DefaultAgentID)
		if !ok {
			return
		}
		agentID = id
	}

	issue, err := h.DB.CreateIssue(r.Context(), db.CreateIssueParams{
		Title:          title,
		Description:    strings.TrimSpace(req.Description),
		Status:         service.IssueStatusOpen,
		DefaultAgentID: agentID,
		Cwd:            cwd,
		ContextFiles:   nonNilJSONB(encodeContextFiles(files)),
	})
	if err != nil {
		slog.Error("create issue", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to create issue")
		return
	}
	h.Notifier.NotifyIssueUpserted(newIssueResponse(issue))
	writeJSON(w, http.StatusCreated, newIssueResponse(issue))
}

// lookupAgentID validates an agent reference that is allowed to be absent.
func (h *Handler) lookupAgentID(w http.ResponseWriter, r *http.Request, rawID string) (pgtype.UUID, bool) {
	id, err := parseUUID(rawID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
		return pgtype.UUID{}, false
	}
	if _, err := h.DB.GetAgent(r.Context(), id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "agent not found")
			return pgtype.UUID{}, false
		}
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return pgtype.UUID{}, false
	}
	return id, true
}

// ListIssues handles GET /api/issues, optionally filtered by status.
func (h *Handler) ListIssues(w http.ResponseWriter, r *http.Request) {
	params := db.ListIssuesParams{Lim: 100, Off: 0}
	if raw := r.URL.Query().Get("status"); raw != "" {
		if !validIssueStatuses[raw] {
			writeError(w, http.StatusBadRequest, "unknown status")
			return
		}
		params.Status = pgtype.Text{String: raw, Valid: true}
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

	issues, err := h.DB.ListIssues(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list issues")
		return
	}
	out := make([]issueResponse, 0, len(issues))
	for _, i := range issues {
		out = append(out, newIssueResponse(i))
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": out})
}

// GetIssue handles GET /api/issues/{id}; the response embeds the issue's runs
// oldest first.
func (h *Handler) GetIssue(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	issue, err := h.DB.GetIssue(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return
	}
	runs, err := h.DB.ListTasksByIssue(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load runs")
		return
	}
	runViews := make([]taskResponse, 0, len(runs))
	for _, t := range runs {
		runViews = append(runViews, newTaskResponse(t))
	}
	writeJSON(w, http.StatusOK, struct {
		issueResponse
		Runs []taskResponse `json:"runs"`
	}{newIssueResponse(issue), runViews})
}

// UpdateIssue handles PATCH /api/issues/{id}. Status changes are restricted to
// the human transitions: in_review → done|open and done → open.
func (h *Handler) UpdateIssue(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req updateIssueRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	params := db.UpdateIssueParams{ID: id}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeError(w, http.StatusBadRequest, "title must not be empty")
			return
		}
		params.Title = pgtype.Text{String: title, Valid: true}
	}
	if req.Description != nil {
		params.ClearDescription = *req.Description == ""
		if !params.ClearDescription {
			params.Description = pgtype.Text{String: *req.Description, Valid: true}
		}
	}
	if req.DefaultAgentID != nil {
		raw := strings.TrimSpace(*req.DefaultAgentID)
		if raw == "" {
			params.UnsetDefaultAgent = true
		} else {
			agentID, ok := h.lookupAgentID(w, r, raw)
			if !ok {
				return
			}
			params.DefaultAgentID = agentID
		}
	}
	if req.Status != nil {
		to := strings.TrimSpace(*req.Status)
		current, err := h.DB.GetIssue(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load issue")
			return
		}
		if !service.CanTransitionIssue(current.Status, to) {
			writeError(w, http.StatusConflict, fmt.Sprintf("cannot move issue from %s to %s", current.Status, to))
			return
		}
		params.Status = pgtype.Text{String: to, Valid: true}
	}
	if req.Cwd != nil {
		cwd, err := validateIssueCwd(*req.Cwd)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.Cwd = pgtype.Text{String: cwd, Valid: true}
	}

	params.ID = id
	issue, err := h.DB.UpdateIssue(r.Context(), params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "issue not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update issue")
		return
	}
	h.Notifier.NotifyIssueUpserted(newIssueResponse(issue))
	writeJSON(w, http.StatusOK, newIssueResponse(issue))
}

// DeleteIssue handles DELETE /api/issues/{id}. Runs are never deleted: their
// issue_id is nulled so they stay browsable as ordinary tasks. An issue with
// active runs is refused (409) like an agent with active tasks.
func (h *Handler) DeleteIssue(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.DB.GetIssue(r.Context(), id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "issue not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return
	}
	active, err := h.DB.CountActiveRuns(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count active runs")
		return
	}
	if active > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("issue has %d active run(s); cancel or wait for them first", active))
		return
	}
	tx, err := h.Svc.Pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete issue")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	q := db.New(tx)
	// Snapshot the runs before detaching so their rows can be re-broadcast
	// with issue_id = null; otherwise clients keep showing the Issue link
	// until the next full snapshot.
	detached, err := q.ListTasksByIssue(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete issue")
		return
	}
	if err := q.DetachTasksFromIssue(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete issue")
		return
	}
	if err := q.DeleteIssue(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete issue")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete issue")
		return
	}
	h.Notifier.NotifyIssueDeleted(uuidString(id))
	// Push the detached rows ourselves (NotifyTasksChanged is gated on
	// UIHub, which is only bound on the live server) — same path as every
	// other task transition in the handlers.
	for i := range detached {
		detached[i].IssueID = pgtype.UUID{}
		h.notifyTaskUpserted(newTaskResponse(detached[i]))
	}
	w.WriteHeader(http.StatusNoContent)
}

// CreateIssueRun handles POST /api/issues/{id}/runs. It creates a task under
// the issue, inheriting default_agent_id / cwd / context_files from the issue
// unless the request overrides them.
func (h *Handler) CreateIssueRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	issue, err := h.DB.GetIssue(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return
	}
	var req createTaskRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}

	// Inheritance: the issue's defaults fill in whatever the request omits.
	cwd := req.Cwd
	if cwd == "" {
		cwd = issue.Cwd
	}
	agentRaw := req.AgentID
	if agentRaw == "" && issue.DefaultAgentID.Valid {
		agentRaw = uuidString(issue.DefaultAgentID)
	}
	files := req.ContextFiles
	if len(files) == 0 {
		files = decodeContextFiles(issue.ContextFiles)
	}
	source := req.Source
	if source == "" {
		source = "api"
	}

	cwd, err = validateIssueCwd(cwd)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	agent, ok := h.resolveAgent(w, r, agentRaw)
	if !ok {
		return
	}
	// The issue's context files were validated when the issue was created; the
	// request's own files have not been checked yet, and the merged list could
	// collide on a path, so the whole list is validated together.
	normalised, _, err := validateContextFiles(files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.insertIssueRun(w, r, issue, prompt, cwd, agent, source, req, normalised)
}

func (h *Handler) insertIssueRun(
	w http.ResponseWriter,
	r *http.Request,
	issue db.Issue,
	prompt, cwd string,
	agent db.Agent,
	source string,
	req createTaskRequest,
	files []protocol.TaskContextFile,
) {
	task, err := h.DB.CreateTask(r.Context(), db.CreateTaskParams{
		AgentID:       agent.ID,
		Source:        source,
		Priority:      req.Priority,
		Prompt:        prompt,
		Cwd:           cwd,
		Model:         pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel: pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ContextFiles:  encodeContextFiles(files),
		IssueID:       issue.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create run")
		return
	}
	h.notifyTaskQueued(r.Context(), uuidString(agent.RuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusCreated, newTaskResponse(task))
}

// advanceIssueAndNotify applies the terminal rule to the issue a finished
// task belongs to, then pushes the fresh issue row. Issue advancement is
// best-effort from the daemon endpoint's point of view: a failure is logged,
// the task response is unaffected.
func (h *Handler) advanceIssueAndNotify(ctx context.Context, task db.Task) {
	if !task.IssueID.Valid {
		return
	}
	if err := h.Svc.AdvanceIssueForTask(ctx, task); err != nil {
		slog.Warn("advance issue for task", "err", err, "task_id", uuidString(task.ID), "issue_id", uuidString(task.IssueID))
	}
	h.notifyIssueChangedByTask(ctx, task)
}

// notifyIssueChanged reloads one issue and broadcasts it.
func (h *Handler) notifyIssueChanged(ctx context.Context, id pgtype.UUID) {
	issue, err := h.DB.GetIssue(ctx, id)
	if err != nil {
		return
	}
	h.Notifier.NotifyIssueUpserted(newIssueResponse(issue))
}

// notifyIssueChangedByTask reloads the issue a task belongs to, if any, and
// broadcasts it.
func (h *Handler) notifyIssueChangedByTask(ctx context.Context, task db.Task) {
	if !task.IssueID.Valid {
		return
	}
	h.notifyIssueChanged(ctx, task.IssueID)
}
