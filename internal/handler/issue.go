package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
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
	WorkspaceID    string                `json:"workspace_id"`
	ProjectID      string                `json:"project_id"`
	Title          string                `json:"title"`
	Description    string                `json:"description"`
	Status         string                `json:"status"`
	DefaultAgentID *string               `json:"default_agent_id,omitempty"`
	Cwd            string                `json:"cwd"`
	ContextFiles   []taskContextFileView `json:"context_files,omitempty"`
	// AutoRun flags the issue for the idle auto-run scheduler (014).
	AutoRun   bool   `json:"auto_run"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func newIssueResponse(i db.Issue) issueResponse {
	return issueResponse{
		ID:             uuidString(i.ID),
		WorkspaceID:    uuidString(i.WorkspaceID),
		ProjectID:      uuidString(i.ProjectID),
		Title:          i.Title,
		Description:    i.Description,
		Status:         i.Status,
		DefaultAgentID: uuidPtr(i.DefaultAgentID),
		Cwd:            i.Cwd,
		// decodeContextFiles returns nil for an empty column, so an issue
		// without files omits the key entirely.
		ContextFiles: contextFileViews(decodeContextFiles(i.ContextFiles)),
		AutoRun:      i.AutoRun,
		CreatedAt:    timestamp(i.CreatedAt),
		UpdatedAt:    timestamp(i.UpdatedAt),
	}
}

type createIssueRequest struct {
	Title string `json:"title"`
	// Cwd is rejected when present: cwd is derived from the project's
	// root_path since 008, same as tasks (design §2.2).
	Cwd            *string                    `json:"cwd"`
	ProjectID      string                     `json:"project_id"`
	Description    string                     `json:"description"`
	DefaultAgentID string                     `json:"default_agent_id"`
	ContextFiles   []protocol.TaskContextFile `json:"context_files"`
	// AutoRun opts the new issue into idle auto-run (014).
	AutoRun bool `json:"auto_run"`
}

type updateIssueRequest struct {
	Title          *string `json:"title"`
	Description    *string `json:"description"`
	DefaultAgentID *string `json:"default_agent_id"`
	// Cwd is rejected when present (derived field, see createIssueRequest).
	Cwd    *string `json:"cwd"`
	Status *string `json:"status"`
	// AutoRun is a pointer: absent keeps the flag, true/false sets it
	// (design §2: pointer semantics, like the other PATCH fields).
	AutoRun *bool `json:"auto_run"`
}

// CreateIssue handles POST /api/workspaces/{workspace_id}/issues. The issue
// starts as open; it moves to in_progress on its first run and to in_review
// when the latest run completes. cwd is a derived snapshot of the project's
// root_path, the workspace the project's own — both filled in the insert
// transaction, never taken from the request.
func (h *Handler) CreateIssue(w http.ResponseWriter, r *http.Request) {
	var req createIssueRequest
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
	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "title is required")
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
	files, _, err := validateContextFiles(req.ContextFiles)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Same single-transaction shape as CreateTask: the FOR SHARE read keeps
	// the project alive until the issue insert commits.
	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create issue")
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

	agentID := pgtype.UUID{}
	if req.DefaultAgentID != "" {
		id, ok := h.workspaceAgentID(w, r, ws.ID, req.DefaultAgentID)
		if !ok {
			return
		}
		agentID = id
	}

	issue, err := q.CreateIssue(ctx, db.CreateIssueParams{
		Title:          title,
		Description:    strings.TrimSpace(req.Description),
		Status:         service.IssueStatusOpen,
		DefaultAgentID: agentID,
		Cwd:            project.RootPath,
		ContextFiles:   nonNilJSONB(encodeContextFiles(files)),
		ProjectID:      project.ID,
		WorkspaceID:    project.WorkspaceID,
		AutoRun:        req.AutoRun,
	})
	if err != nil {
		slog.Error("create issue", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to create issue")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create issue")
		return
	}
	h.Notifier.NotifyIssueUpserted(uuidString(ws.ID), newIssueResponse(issue))
	writeJSON(w, http.StatusCreated, newIssueResponse(issue))
}

// ListIssues handles GET /api/workspaces/{workspace_id}/issues, optionally
// filtered by status.
func (h *Handler) ListIssues(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	params := db.ListIssuesParams{WorkspaceID: ws.ID, Lim: 100, Off: 0}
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

// loadIssueInWorkspace loads one issue scoped to the workspace: a UUID that
// exists under another workspace is 404 (no existence leak). The handler
// writes the response itself when ok is false.
func (h *Handler) loadIssueInWorkspace(w http.ResponseWriter, r *http.Request, workspaceID, id pgtype.UUID) (db.Issue, bool) {
	issue, err := h.DB.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return db.Issue{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return db.Issue{}, false
	}
	return issue, true
}

// GetIssue handles GET /api/workspaces/{workspace_id}/issues/{id}; the
// response embeds the issue's runs oldest first.
func (h *Handler) GetIssue(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	issue, ok := h.loadIssueInWorkspace(w, r, ws.ID, id)
	if !ok {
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

// UpdateIssue handles PATCH /api/workspaces/{workspace_id}/issues/{id}.
// Status changes are restricted to the human transitions: in_review →
// done|open and done → open. A body carrying cwd is rejected (derived field).
func (h *Handler) UpdateIssue(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req updateIssueRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Cwd != nil {
		writeError(w, http.StatusBadRequest, cwdIsDerived)
		return
	}
	current, ok := h.loadIssueInWorkspace(w, r, ws.ID, id)
	if !ok {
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
			agentID, ok := h.workspaceAgentID(w, r, ws.ID, raw)
			if !ok {
				return
			}
			params.DefaultAgentID = agentID
		}
	}
	if req.Status != nil {
		to := strings.TrimSpace(*req.Status)
		if !service.CanTransitionIssue(current.Status, to) {
			writeError(w, http.StatusConflict, fmt.Sprintf("cannot move issue from %s to %s", current.Status, to))
			return
		}
		// in_progress → open re-queues the issue for human / auto-run work (a
		// queued auto run that was cancelled leaves the issue in_progress;
		// this is the way back);
		// in-flight runs would desync the status machine, so refuse them.
		if to == service.IssueStatusOpen && current.Status == service.IssueStatusInProgress {
			active, err := h.DB.CountActiveRuns(r.Context(), id)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to count active runs")
				return
			}
			if active > 0 {
				writeError(w, http.StatusConflict, "issue has active runs")
				return
			}
		}
		params.Status = pgtype.Text{String: to, Valid: true}
	}
	if req.AutoRun != nil {
		params.AutoRun = pgtype.Bool{Bool: *req.AutoRun, Valid: true}
	}

	issue, err := h.DB.UpdateIssue(r.Context(), params)
	if errors.Is(err, pgx.ErrNoRows) {
		// The workspace check above passed; this is a concurrent delete.
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update issue")
		return
	}
	h.Notifier.NotifyIssueUpserted(issue.WorkspaceID.String(), newIssueResponse(issue))
	writeJSON(w, http.StatusOK, newIssueResponse(issue))
}

// DeleteIssue handles DELETE /api/workspaces/{workspace_id}/issues/{id}.
// Runs are never deleted: their issue_id is nulled so they stay browsable as
// ordinary tasks. An issue with active runs is refused (409) like an agent
// with active tasks.
func (h *Handler) DeleteIssue(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.loadIssueInWorkspace(w, r, ws.ID, id); !ok {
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
	h.Notifier.NotifyIssueDeleted(uuidString(ws.ID), uuidString(id))
	// Push the detached rows ourselves (NotifyTasksChanged is gated on
	// UIHub, which is only bound on the live server) — same path as every
	// other task transition in the handlers.
	for i := range detached {
		detached[i].IssueID = pgtype.UUID{}
		h.notifyTaskUpserted(newTaskResponse(detached[i]))
	}
	w.WriteHeader(http.StatusNoContent)
}

// issueRunParams carries what varies between the HTTP run endpoint and the
// auto-run scheduler; everything else (cwd, project, workspace, issue link,
// agent fallback chain) is inherited from the issue.
type issueRunParams struct {
	AgentRawID    string
	Source        string
	Priority      int32
	Prompt        string
	Model         string
	ThinkingLevel string
	ContextFiles  []protocol.TaskContextFile
	// AdvanceIssue moves the issue open → in_progress inside the enqueue
	// transaction. Only the auto-run scheduler sets it: a scheduler-created
	// run must take the issue out of the candidate pool immediately (AC5),
	// while a human-issued run leaves the transition to the claim path
	// (advanceIssueOnStart).
	AdvanceIssue bool
}

// enqueueIssueRun creates a run (task) under issue inside one transaction
// (FOR SHARE the project → resolve the agent → insert the task → commit) and
// notifies daemon + UI. Shared by the HTTP endpoint and the idle auto-run
// scheduler (design §2); the caller has validated prompt / context files.
func (h *Handler) enqueueIssueRun(ctx context.Context, ws db.Workspace, issue db.Issue, params issueRunParams) (db.Task, error) {
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		return db.Task{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	// Same single-transaction shape as CreateTask: the FOR SHARE read keeps
	// the project alive until the task insert commits.
	project, err := q.GetProjectForShare(ctx, issue.ProjectID)
	if err != nil {
		return db.Task{}, fmt.Errorf("load project: %w", err)
	}
	agent, err := h.resolveAgentForTaskCtx(ctx, ws.ID, params.AgentRawID, &project)
	if err != nil {
		return db.Task{}, err
	}

	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:       agent.ID,
		Source:        params.Source,
		Priority:      params.Priority,
		Prompt:        params.Prompt,
		Cwd:           issue.Cwd,
		ProjectID:     issue.ProjectID,
		WorkspaceID:   issue.WorkspaceID,
		IssueID:       issue.ID,
		Model:         pgtype.Text{String: params.Model, Valid: params.Model != ""},
		ThinkingLevel: pgtype.Text{String: params.ThinkingLevel, Valid: params.ThinkingLevel != ""},
		ContextFiles:  encodeContextFiles(params.ContextFiles),
	})
	if err != nil {
		return db.Task{}, fmt.Errorf("create task: %w", err)
	}
	advanced := false
	if params.AdvanceIssue {
		// The open → in_progress CAS doubles as the scheduler's dedup: the
		// candidate query only selects status='open', so an issue that is
		// already queued cannot be picked again on the next tick. (A manual
		// run keeps the claim-time transition in service.advanceIssueOnStart.)
		rows, err := q.UpdateIssueStatusIfCurrent(ctx, db.UpdateIssueStatusIfCurrentParams{
			NewStatus:     service.IssueStatusInProgress,
			ID:            issue.ID,
			CurrentStatus: service.IssueStatusOpen,
		})
		if err != nil {
			return db.Task{}, fmt.Errorf("advance issue on auto enqueue: %w", err)
		}
		advanced = rows > 0
	}
	if err := tx.Commit(ctx); err != nil {
		return db.Task{}, fmt.Errorf("commit: %w", err)
	}
	h.notifyTaskQueued(ctx, uuidString(agent.RuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	if advanced {
		// The issue row changed inside the same tx; push it after commit like
		// every other issue transition, or the desktop shows「待处理」until the
		// run reaches a terminal state.
		h.notifyIssueChanged(ctx, issue.ID)
	}
	return task, nil
}

// CreateIssueRun handles POST /api/workspaces/{workspace_id}/issues/{id}/runs.
// It creates a task under the issue: cwd and workspace always come from the
// issue's project (the request cannot override them, PRD R12); agent and
// context files inherit the issue's values when the request omits them.
func (h *Handler) CreateIssueRun(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	issue, ok := h.loadIssueInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}
	var req createTaskRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}
	if req.Cwd != nil {
		writeError(w, http.StatusBadRequest, cwdIsDerived)
		return
	}
	if req.ProjectID != "" && req.ProjectID != uuidString(issue.ProjectID) {
		// A run's project is the issue's project; naming a different one is a
		// caller bug, not an override.
		writeError(w, http.StatusBadRequest, "project_id is inherited from the issue")
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}

	files := req.ContextFiles
	if len(files) == 0 {
		files = decodeContextFiles(issue.ContextFiles)
	}
	source := req.Source
	if source == "" {
		source = "api"
	}

	// The issue's context files were validated when the issue was created;
	// the request's own files have not been checked yet, and the merged list
	// could collide on a path, so the whole list is validated together.
	normalised, _, err := validateContextFiles(files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Agent priority for a run: explicit agent_id, then the issue's default,
	// then the project's default, then the workspace agent (design §2.3
	// extended with the issue level, which sits between the request and the
	// project).
	agentRaw := req.AgentID
	if agentRaw == "" && issue.DefaultAgentID.Valid {
		agentRaw = uuidString(issue.DefaultAgentID)
	}
	task, err := h.enqueueIssueRun(r.Context(), ws, issue, issueRunParams{
		AgentRawID:    agentRaw,
		Source:        source,
		Priority:      req.Priority,
		Prompt:        prompt,
		Model:         req.Model,
		ThinkingLevel: req.ThinkingLevel,
		ContextFiles:  normalised,
	})
	if err != nil {
		var httpErr *httpError
		if errors.As(err, &httpErr) {
			writeError(w, httpErr.status, httpErr.message)
			return
		}
		slog.Error("create issue run", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to create run")
		return
	}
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

// notifyIssueChanged reloads one issue and broadcasts it to the issue's
// workspace (the row carries its own workspace_id).
func (h *Handler) notifyIssueChanged(ctx context.Context, id pgtype.UUID) {
	issue, err := h.DB.GetIssue(ctx, id)
	if err != nil {
		return
	}
	h.Notifier.NotifyIssueUpserted(uuidString(issue.WorkspaceID), newIssueResponse(issue))
}

// notifyIssueChangedByTask reloads the issue a task belongs to, if any, and
// broadcasts it.
func (h *Handler) notifyIssueChangedByTask(ctx context.Context, task db.Task) {
	if !task.IssueID.Valid {
		return
	}
	h.notifyIssueChanged(ctx, task.IssueID)
}
