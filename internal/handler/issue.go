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

// errAutoRunCodexDisabled is returned inside the enqueue transaction after
// the single agent resolution and before any scheduler-owned write.
// Unattended Codex runs open in P7.
var errAutoRunCodexDisabled = errors.New("auto-run is disabled for Codex before P7")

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
	service.IssueStatusCancelled:  true,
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

	description := strings.TrimSpace(req.Description)
	issue, err := q.CreateIssue(ctx, db.CreateIssueParams{
		Title:          title,
		Description:    description,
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
	// R1.5: the description is the timeline's first member comment. It never
	// dispatches a run — creating an issue opens a topic, speaking on it
	// (or auto_run) does the work.
	if description != "" {
		if _, err := q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
			IssueID:      issue.ID,
			SourceTaskID: toolOrigin(ctx),
			AuthorType:   service.CommentAuthorMember,
			Type:         service.CommentTypeComment,
			Body:         description,
			Dispatch:     service.CommentDispatchNone,
		}); err != nil {
			slog.Error("create issue first comment", "error", err, "issue_id", uuidString(issue.ID))
			writeError(w, http.StatusInternalServerError, "failed to create issue")
			return
		}
	}
	if err := commitWorkspaceWrite(ctx, tx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create issue")
		return
	}
	h.Notifier.NotifyIssueUpserted(uuidString(ws.ID), newIssueResponse(issue))
	writeJSON(w, http.StatusCreated, newIssueResponse(issue))
}

// ListIssues handles GET /api/workspaces/{workspace_id}/issues, optionally
// filtered by status or project_id.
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
	comments, err := h.DB.ListIssueComments(r.Context(), db.ListIssueCommentsParams{IssueID: id, Lim: maxCommentLimit})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load comments")
		return
	}
	commentViews := make([]commentResponse, 0, len(comments))
	for _, c := range comments {
		commentViews = append(commentViews, newCommentResponse(c))
	}
	// Context-window samples per agent (12-13-context-usage-ring): an issue's pi
	// session is per (issue, agent), so the composer ring shows the sample of the
	// agent it currently targets. Rows are omitted until an agent's first run.
	usageRows, err := h.DB.ListIssueContextUsage(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load context usage")
		return
	}
	usageViews := make([]issueContextUsageSample, 0, len(usageRows))
	for _, u := range usageRows {
		usageViews = append(usageViews, issueContextUsageSample{
			AgentID:       uuidString(u.AgentID),
			Tokens:        int8Ptr(u.ContextTokens),
			ContextWindow: int8Ptr(u.ContextWindow),
			SampledAt:     timestamp(u.ContextSampledAt),
		})
	}
	writeJSON(w, http.StatusOK, struct {
		issueResponse
		Runs         []taskResponse            `json:"runs"`
		Comments     []commentResponse         `json:"comments"`
		ContextUsage []issueContextUsageSample `json:"context_usage,omitempty"`
	}{newIssueResponse(issue), runViews, commentViews, usageViews})
}

// UpdateIssue handles PATCH /api/workspaces/{workspace_id}/issues/{id}.
// Status changes are restricted to the human transitions: in_review →
// done|open|cancelled, done → open, in_progress → open|cancelled, open →
// cancelled and cancelled → open (12-04); cancelling refuses (409) while the
// issue has an active run. A body carrying cwd is rejected (derived field).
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
	// R5.4: the description column is a read-only projection of the first
	// member comment. PATCH description edits that comment (inserting a
	// dispatch=none one when the issue has none yet) and updates the column
	// in the same statement, so there is one truth.
	var firstComment *db.IssueComment
	if req.Description != nil {
		params.ClearDescription = *req.Description == ""
		if !params.ClearDescription {
			params.Description = pgtype.Text{String: *req.Description, Valid: true}
		}
		if first, err := h.DB.GetFirstMemberComment(r.Context(), id); err == nil {
			firstComment = &first
		} else if !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to update issue")
			return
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
		// cancelled refuses while any run is still active, whatever the
		// issue's current status (12-04): the human cancels the runs first.
		// Unconditional on purpose — one count query covers every
		// "cancelled with an active run" combination.
		if to == service.IssueStatusCancelled {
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

	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update issue")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)
	issue, err := q.UpdateIssue(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		// The workspace check above passed; this is a concurrent delete.
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update issue")
		return
	}
	comment, err := syncFirstComment(ctx, q, issue, firstComment, req.Description)
	if err != nil || commitWorkspaceWrite(ctx, tx) != nil {
		writeError(w, http.StatusInternalServerError, "failed to update issue")
		return
	}
	if comment != nil {
		h.Notifier.NotifyIssueComment(issue.WorkspaceID.String(), uuidString(issue.ID), newCommentResponse(*comment))
	}
	h.Notifier.NotifyIssueUpserted(issue.WorkspaceID.String(), newIssueResponse(issue))
	writeJSON(w, http.StatusOK, newIssueResponse(issue))
}

// syncFirstComment keeps the first member comment in step with the issue's
// description column after a PATCH (R5.4). A cleared description clears the
// comment body (the row stays so the timeline order is stable); an empty
// issue with no first comment gets one with dispatch=none.
func syncFirstComment(ctx context.Context, q *db.Queries, issue db.Issue, first *db.IssueComment, description *string) (*db.IssueComment, error) {
	if description == nil {
		return nil, nil
	}
	body := strings.TrimSpace(*description)
	if first == nil {
		if body == "" {
			return nil, nil
		}
		comment, err := q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
			IssueID: issue.ID, SourceTaskID: toolOrigin(ctx), AuthorType: service.CommentAuthorMember,
			Type: service.CommentTypeComment, Body: body, Dispatch: service.CommentDispatchNone,
		})
		return &comment, err
	}
	if strings.TrimSpace(first.Body) == body {
		return nil, nil
	}
	updated, err := q.UpdateIssueCommentBody(ctx, db.UpdateIssueCommentBodyParams{ID: first.ID, Body: body})
	return &updated, err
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
	// TriggerCommentID links the run to the member comment it answers
	// (12-03); zero for a run nobody commented into.
	TriggerCommentID pgtype.UUID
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
	if params.Source == taskSourceAuto {
		// An existing Issue session can use a different engine from Nino's
		// current default. Recheck the inserted snapshot before commit too.
		provider := agent.Provider
		session, sessionErr := q.GetIssueAgentSession(ctx, db.GetIssueAgentSessionParams{WorkspaceID: ws.ID, IssueID: issue.ID, AgentID: agent.ID})
		if sessionErr == nil {
			provider = session.Provider
		} else if !errors.Is(sessionErr, pgx.ErrNoRows) {
			return db.Task{}, sessionErr
		}
		if provider == protocol.ProviderCodex {
			return db.Task{}, errAutoRunCodexDisabled
		}
	}
	// Scheduler runs need a first member comment as their prompt and trigger.
	// Fetch it in the same transaction as the task: a Codex issue has already
	// returned above, so this write is only reached for an eligible run and
	// races with manual comments resolve against the same transaction.
	triggerCommentID := params.TriggerCommentID
	prompt := params.Prompt
	if params.Source == taskSourceAuto && !triggerCommentID.Valid {
		first, firstErr := q.GetFirstMemberComment(ctx, issue.ID)
		if firstErr != nil && !errors.Is(firstErr, pgx.ErrNoRows) {
			return db.Task{}, fmt.Errorf("issue first comment: %w", firstErr)
		}
		prompt = strings.TrimSpace(first.Body)
		if firstErr != nil || prompt == "" {
			prompt = issue.Title
			if desc := strings.TrimSpace(issue.Description); desc != "" {
				prompt += "\n\n" + desc
			}
			first, firstErr = q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
				IssueID:    issue.ID,
				AuthorType: service.CommentAuthorMember,
				Type:       service.CommentTypeComment,
				Body:       prompt,
				Dispatch:   service.CommentDispatchNone,
			})
			if firstErr != nil {
				return db.Task{}, fmt.Errorf("issue first comment insert: %w", firstErr)
			}
		}
		triggerCommentID = first.ID
	}
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:       agent.ID,
		Source:        params.Source,
		Priority:      params.Priority,
		Prompt:        prompt,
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
	if params.Source == taskSourceAuto && task.Provider == protocol.ProviderCodex {
		return db.Task{}, errAutoRunCodexDisabled
	}
	if triggerCommentID.Valid {
		if err = q.SetTaskTriggerComment(ctx, db.SetTaskTriggerCommentParams{ID: task.ID, CommentID: triggerCommentID}); err != nil {
			return db.Task{}, fmt.Errorf("link trigger comment: %w", err)
		}
		task.TriggerCommentID = triggerCommentID
	}
	advanced := false
	if params.AdvanceIssue {
		// The open → in_progress CAS doubles as the scheduler's dedup: the
		// candidate query only selects status='open', so an issue that is
		// already queued cannot be picked again on the next tick. (A manual
		// run keeps the claim-time transition in service.advanceIssueOnStart.)
		advanced, err = service.TransitionIssueStatus(q, ctx, issue.ID, service.IssueStatusOpen, service.IssueStatusInProgress)
		if err != nil {
			return db.Task{}, fmt.Errorf("advance issue on auto enqueue: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return db.Task{}, fmt.Errorf("commit: %w", err)
	}
	h.notifyTaskQueued(ctx, uuidString(task.TargetRuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	if advanced {
		// The issue row changed inside the same tx; push it after commit like
		// every other issue transition, or the desktop shows「待处理」until the
		// run reaches a terminal state.
		h.notifyIssueChanged(ctx, issue.ID)
	}
	return task, nil
}

// CreateIssueRun is the tombstone of the pre-12-03 explicit run endpoint
// (R1.4): users no longer create runs, they comment and the server derives
// the run. The route stays registered so an old client gets a plain 404 with
// a hint instead of chi's 405 from the CORS catch-all.
func (h *Handler) CreateIssueRun(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "not found; runs are created by commenting on the issue: POST …/issues/{id}/comments", http.StatusNotFound)
}

// advanceIssueAndNotify applies the terminal rule to the issue a finished
// task belongs to, then pushes the fresh issue row. Issue advancement is
// best-effort from the daemon endpoint's point of view: a failure is logged,
// the task response is unaffected.
func (h *Handler) advanceIssueAndNotify(ctx context.Context, task db.Task) {
	if !task.IssueID.Valid {
		return
	}
	// Every terminal run leaves exactly one timeline comment; the complete
	// and fail paths write it inside their transaction, the single-statement
	// terminal paths (cancel-ack, queued cancel, sweeper, orphan recovery)
	// land here. Idempotent on the unique index, so the fallback runs for
	// every path (12-03 §3.2).
	h.AppendRunCommentForTask(ctx, task)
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
