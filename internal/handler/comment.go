package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// Comments (12-03-issue-as-thread). A comment is the only way a human speaks
// on an issue; the server derives what happens next (design §2.2):
//
//	/note prefix or notify=false   → comment only (dispatch=none)
//	queued run, same agent         → fold into it (dispatch=coalesced)
//	running run, same agent        → steering supplement (dispatch=steered)
//	dispatched run / nothing       → new queued run (dispatch=queued)
//
// A dispatched run (claimed, pi not started yet) counts as "nothing": the
// daemon only polls supplements after pi is up, so a steer written now would
// be rejected on its first poll, and the claimed prompt is a snapshot a
// prompt append cannot reach. The claim path's (issue, agent) serialisation
// makes the new run wait its turn.

// commentResponse is the timeline row the human API and the ui:comment frame
// carry. author_type / type / dispatch mirror the migration 015 CHECKs.
type commentResponse struct {
	ID            string  `json:"id"`
	IssueID       string  `json:"issue_id"`
	AuthorType    string  `json:"author_type"`
	Type          string  `json:"type"`
	Body          string  `json:"body"`
	AgentID       *string `json:"agent_id,omitempty"`
	SourceTaskID  *string `json:"source_task_id,omitempty"`
	TriggerTaskID *string `json:"trigger_task_id,omitempty"`
	Dispatch      string  `json:"dispatch"`
	ParentID      *string `json:"parent_id,omitempty"`
	CreatedAt     string  `json:"created_at"`
	// Run is the task row the comment produced or joined (queued / coalesced
	// / steered); nil for dispatch=none. A run is a task row, so the shape
	// is taskResponse.
	Run *taskResponse `json:"run,omitempty"`
}

func newCommentResponse(c db.IssueComment) commentResponse {
	return commentResponse{
		ID:            uuidString(c.ID),
		IssueID:       uuidString(c.IssueID),
		AuthorType:    c.AuthorType,
		Type:          c.Type,
		Body:          c.Body,
		AgentID:       uuidPtr(c.AgentID),
		SourceTaskID:  uuidPtr(c.SourceTaskID),
		TriggerTaskID: uuidPtr(c.TriggerTaskID),
		Dispatch:      c.Dispatch,
		ParentID:      uuidPtr(c.ParentID),
		CreatedAt:     timestamp(c.CreatedAt),
	}
}

type createCommentRequest struct {
	CodexSkill *protocol.CodexSkill `json:"codex_skill"`
	Body       string               `json:"body"`
	// AgentID picks the agent the comment is addressed to; empty falls back
	// to the issue default → project default → workspace agent chain.
	AgentID string `json:"agent_id"`
	// Notify=false (or a "/note " prefix) keeps the comment on the timeline
	// without waking any agent. Absent means notify.
	Notify        *bool   `json:"notify"`
	Model         string  `json:"model"`
	ThinkingLevel string  `json:"thinking_level"`
	ParentID      *string `json:"parent_id"`
}

// defaultCommentLimit / maxCommentLimit bound GET …/comments.
const (
	defaultCommentLimit = 200
	maxCommentLimit     = 1000
)

// CreateComment handles POST /api/workspaces/{workspace_id}/issues/{id}/comments.
// The comment row, the dispatch decision and the run / supplement it produces
// commit together, so a client that sees dispatch=queued is guaranteed a
// queued run exists. notify=false (or a "/note " prefix) skips the dispatch.
func (h *Handler) CreateComment(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req createCommentRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}
	req.ThinkingLevel = normalizeLevel(req.ThinkingLevel)
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeError(w, http.StatusBadRequest, "body is required")
		return
	}
	notify := req.Notify == nil || *req.Notify
	if strings.HasPrefix(body, "/note") && (len(body) == len("/note") || body[len("/note")] == ' ') {
		notify = false
		body = strings.TrimSpace(body[len("/note"):])
		if body == "" {
			writeError(w, http.StatusBadRequest, "body is required")
			return
		}
	}

	if !notify && req.CodexSkill != nil {
		writeError(w, 400, "a record-only comment cannot invoke a skill")
		return
	}
	ctx := r.Context()
	issue, ok := h.loadIssueInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}

	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	// Take the two Issue locks in a stable order before the source-task
	// FK can conflict with a reciprocal dispatch locking its target task.
	if grant, fromTool := ctx.Value(toolOriginKey{}).(toolGrant); fromTool && grant.owner.IssueID.Valid {
		pair, pairErr := q.LockRunMCPIssuePair(ctx, db.LockRunMCPIssuePairParams{WorkspaceID: ws.ID, SourceIssue: grant.owner.IssueID, TargetIssue: issue.ID})
		if pairErr != nil || len(pair) != 2 {
			writeError(w, http.StatusConflict, "issue dispatch unavailable")
			return
		}
	}
	// The issue row lock serialises dispatch decisions on one issue: two
	// comments arriving together cannot both read "no active run" and each
	// spawn a run for the same agent.
	locked, err := q.GetIssueForUpdate(ctx, db.GetIssueForUpdateParams{ID: issue.ID, WorkspaceID: ws.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		slog.Error("lock issue for comment", "error", err, "issue_id", uuidString(issue.ID))
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}

	// An automatic tool may only create a new, opted-in run. Never let
	// its input reach manual dispatch (including /note, coalesce or steer).
	delegated := autoOrigin(ctx)
	if delegated {
		grant := ctx.Value(toolOriginKey{}).(toolGrant)
		if !canAutoDelegate(grant.owner) || !notify || req.ParentID != nil || req.CodexSkill != nil || req.Model != "" || req.ThinkingLevel != "" ||
			locked.ProjectID != grant.owner.ProjectID || req.AgentID != uuidString(grant.owner.AgentID) {
			writeError(w, 403, "unattended delegation requires the same project and agent")
			return
		}
		if !locked.AutoRun || locked.Status != service.IssueStatusOpen {
			writeError(w, 409, "unattended target must be open and opted into auto-run")
			return
		}
		target, resolveErr := autoTargetAgent(ctx, q, locked)
		if resolveErr != nil || target != grant.owner.AgentID {
			writeError(w, 409, "unattended target must use the same default agent")
			return
		}
		active, countErr := q.CountActiveRuns(ctx, locked.ID)
		if countErr != nil || active != 0 {
			writeError(w, 409, "unattended delegation cannot join an active run")
			return
		}
		if err = service.AdmitAutoRun(ctx, q, ws.ID, time.Now); err != nil {
			if errors.Is(err, service.ErrAutoWindow) || errors.Is(err, service.ErrAutoBudget) {
				writeError(w, 409, err.Error())
			} else {
				writeError(w, 500, "auto-run budget unavailable")
			}
			return
		}
	}

	parentID, ok := parseOptionalUUID(w, req.ParentID)
	if !ok {
		return
	}
	// Delegated prompts must never become the member description used
	// by a later scheduler tick, even if the source task is deleted.
	author := service.CommentAuthorMember
	var authorAgent pgtype.UUID
	if delegated {
		author = service.CommentAuthorAgent
		authorAgent = ctx.Value(toolOriginKey{}).(toolGrant).owner.AgentID
	}
	comment, err := q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
		IssueID:      issue.ID,
		SourceTaskID: toolOrigin(ctx),
		AuthorType:   author, AgentID: authorAgent,
		Type:     service.CommentTypeComment,
		Body:     body,
		ParentID: parentID,
		Dispatch: service.CommentDispatchNone,
	})
	if err != nil {
		slog.Error("insert comment", "error", err, "issue_id", uuidString(issue.ID))
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}

	var task *db.Task
	if notify {
		comment, task, err = h.dispatchComment(ctx, q, ws, locked, comment, req)
		if err != nil {
			if sessionLost(err) {
				writeError(w, http.StatusConflict, "session_unrecoverable")
				return
			}
			var httpErr *httpError
			if errors.As(err, &httpErr) {
				writeError(w, httpErr.status, httpErr.message)
				return
			}
			slog.Error("dispatch comment", "error", err, "issue_id", uuidString(issue.ID))
			writeError(w, http.StatusInternalServerError, "failed to dispatch comment")
			return
		}
	}

	if delegated {
		if task == nil || task.Source != taskSourceAuto || comment.Dispatch != service.CommentDispatchQueued {
			writeError(w, 409, "unattended delegation requires a new automatic run")
			return
		}
		if err = h.checkAutoCodex(ctx, q, *task); err != nil {
			var denied *httpError
			if errors.As(err, &denied) {
				writeError(w, denied.status, denied.message)
			} else {
				writeError(w, 500, "failed to check unattended target")
			}
			return
		}
		advanced, advanceErr := service.TransitionIssueStatus(q, ctx, locked.ID, service.IssueStatusOpen, service.IssueStatusInProgress)
		if advanceErr != nil || !advanced {
			writeError(w, 409, "unattended target is no longer open")
			return
		}
	}

	if task != nil && !h.allowTaskInput(w, *task) {
		return
	}
	if !h.attachCodexSkill(w, ctx, q, task, req.CodexSkill) {
		return
	}
	if task != nil && task.Status == "queued" && (req.Model != "" || req.ThinkingLevel != "") && !h.allowOverride(w, ctx, q, *task) {
		return
	}
	if err := commitWorkspaceWrite(ctx, tx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}

	resp := newCommentResponse(comment)
	if task != nil {
		resp.Run = ptr(newTaskResponse(*task))
	}
	// Every push happens after commit (spec: hook rule commit → notify).
	h.Notifier.NotifyIssueComment(uuidString(ws.ID), uuidString(issue.ID), resp)
	if task != nil {
		h.notifyTaskQueued(ctx, uuidString(task.TargetRuntimeID), uuidString(task.ID))
		h.notifyTaskUpserted(newTaskResponse(*task))
		if task.Status == "running" || task.Status == "dispatched" {
			h.Notifier.NotifyTaskSupplement(uuidString(task.ID), uuidString(task.RuntimeID))
		}
	}
	if delegated {
		h.notifyIssueChanged(ctx, locked.ID)
	}
	writeJSON(w, http.StatusCreated, resp)
}

// parseOptionalUUID accepts an optional UUID body field ("" / null / absent →
// invalid = NULL) and answers 400 on a malformed value.
func parseOptionalUUID(w http.ResponseWriter, raw *string) (pgtype.UUID, bool) {
	if raw == nil {
		return pgtype.UUID{}, true
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return pgtype.UUID{}, true
	}
	id, err := parseUUID(s)
	if err != nil {
		writeError(w, http.StatusBadRequest, "parent_id must be a UUID")
		return pgtype.UUID{}, false
	}
	return id, true
}

// dispatchComment applies the three-way rule inside the comment transaction
// and returns the comment row with its dispatch / trigger_task_id set, plus
// the task it produced or joined (nil when dispatch=none).
func (h *Handler) dispatchComment(ctx context.Context, q *db.Queries, ws db.Workspace, issue db.Issue, comment db.IssueComment, req createCommentRequest) (db.IssueComment, *db.Task, error) {
	agent, resolved, err := h.resolveCommentAgent(ctx, q, ws, issue, req.AgentID)
	if err != nil {
		return db.IssueComment{}, nil, err
	}
	if !resolved {
		// R2.2: no agent named and no default resolvable — the comment stays
		// on the timeline, dispatch=none, 201.
		return comment, nil, nil
	}

	active, err := q.ListActiveRunsByIssueAgent(ctx, db.ListActiveRunsByIssueAgentParams{
		IssueID: issue.ID,
		AgentID: agent.ID,
	})
	if err != nil {
		return db.IssueComment{}, nil, fmt.Errorf("list active runs: %w", err)
	}

	// An unattended auto run is skipped in every state (design §2.2: a comment
	// never coalesces into, steers or otherwise joins an unattended run — the
	// agent was told nobody can answer). The NOT EXISTS claim guard keeps the
	// new run behind the auto run on the same (issue, agent).
	var owner db.ExecutionSession
	if len(active) > 0 {
		owner, err = q.GetIssueAgentSession(ctx, db.GetIssueAgentSessionParams{WorkspaceID: ws.ID, IssueID: issue.ID, AgentID: agent.ID})
		if err != nil {
			return db.IssueComment{}, nil, fmt.Errorf("load issue session: %w", err)
		}
		// Active tasks are locked before this read. A lost checkpoint can
		// neither race a steer nor be bypassed by joining a queued sibling.
		if owner.ThreadState == "lost" {
			return db.IssueComment{}, nil, &httpError{http.StatusConflict, "session_unrecoverable"}
		}
	}
	// A native skill belongs to the initial turn input, never to a
	// supplement or an existing queued prompt.
	if req.CodexSkill != nil && len(active) > 0 {
		return db.IssueComment{}, nil, &httpError{http.StatusConflict, "skill requires an idle session"}
	}
	var queued, dispatched, running *db.Task
	for i := range active {
		t := &active[i]
		// ClaimNextTask must dispatch this queued skill before ordinary
		// siblings. Use its machine for override validation and wakeups
		// without persisting a session binding before the first claim.
		if !owner.RuntimeID.Valid && t.Status == "queued" && len(t.CodexSkill) > 0 &&
			t.ExecutionSessionID == owner.ID && t.SessionGeneration == owner.Generation {
			owner.RuntimeID = t.TargetRuntimeID
		}
		if autoOrigin(ctx) || t.Source == taskSourceAuto || t.ExecutionSessionID != owner.ID || t.Provider != owner.Provider ||
			t.SessionGeneration != owner.Generation || (req.Model != "" && req.Model != t.Model.String) ||
			(req.ThinkingLevel != "" && req.ThinkingLevel != normalizeLevel(t.ThinkingLevel.String)) {
			continue
		}
		switch t.Status {
		case "queued":
			if queued == nil {
				queued = t
			}
		case "dispatched":
			if dispatched == nil {
				dispatched = t
			}
		case "running":
			if running == nil {
				running = t
			}
		}
	}

	switch {
	case running != nil:
		if running.Provider == "codex" {
			_, err = q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: running.ID, Message: comment.Body})
		} else {
			_, err = q.CreateSupplement(ctx, db.CreateSupplementParams{TaskID: running.ID, Message: comment.Body})
		}
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return db.IssueComment{}, nil, fmt.Errorf("create supplement: %w", err)
		}
		comment, err = q.SetIssueCommentDispatch(ctx, db.SetIssueCommentDispatchParams{
			ID:            comment.ID,
			TriggerTaskID: running.ID,
			Dispatch:      service.CommentDispatchSteered,
		})
		if err != nil {
			return db.IssueComment{}, nil, fmt.Errorf("mark comment steered: %w", err)
		}
		return comment, running, nil

	case queued != nil:
		// Coalesce with a CAS: a run claimed between the read and this update
		// returns no row and the comment falls through to a new run.
		var updated db.Task
		updated, err = q.AppendCoalescedComment(ctx, db.AppendCoalescedCommentParams{
			TaskID:    queued.ID,
			CommentID: comment.ID,
			Addition:  fmt.Sprintf("\n\n---\n[追加评论 %s]\n%s", comment.CreatedAt.Time.Format(time.RFC3339), comment.Body),
		})
		if err == nil {
			comment, err = q.SetIssueCommentDispatch(ctx, db.SetIssueCommentDispatchParams{
				ID:            comment.ID,
				TriggerTaskID: updated.ID,
				Dispatch:      service.CommentDispatchCoalesced,
			})
			if err != nil {
				return db.IssueComment{}, nil, fmt.Errorf("mark comment coalesced: %w", err)
			}
			// A sibling may have bound the session since this run was
			// queued. Use the locked owner for validation and notification,
			// without changing the persisted task snapshot.
			if owner.RuntimeID.Valid {
				updated.TargetRuntimeID = owner.RuntimeID
			}
			return comment, &updated, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.IssueComment{}, nil, fmt.Errorf("coalesce comment: %w", err)
		}
		// Claimed under us: new run.

	case dispatched != nil:
		// The daemon holds the claim but pi is not up yet — new run (see
		// the package comment).
	}

	created, err := h.createRunFromComment(ctx, q, ws, issue, agent, comment, req)
	if err != nil {
		return db.IssueComment{}, nil, err
	}
	task := created
	if !task.TargetRuntimeID.Valid && task.ExecutionSessionID == owner.ID && task.SessionGeneration == owner.Generation {
		task.TargetRuntimeID = owner.RuntimeID
	}
	comment, err = q.SetIssueCommentDispatch(ctx, db.SetIssueCommentDispatchParams{
		ID:            comment.ID,
		TriggerTaskID: task.ID,
		Dispatch:      service.CommentDispatchQueued,
	})
	if err != nil {
		return db.IssueComment{}, nil, fmt.Errorf("mark comment queued: %w", err)
	}
	return comment, &task, nil
}

// resolveCommentAgent picks the agent a comment is addressed to. resolved is
// false when no agent was named and no default resolves (dispatch=none); an
// explicitly named agent that is missing / foreign is a 400.
func (h *Handler) resolveCommentAgent(ctx context.Context, q *db.Queries, ws db.Workspace, issue db.Issue, rawID string) (db.Agent, bool, error) {
	if raw := strings.TrimSpace(rawID); raw != "" {
		id, err := parseUUID(raw)
		if err != nil {
			return db.Agent{}, false, &httpError{http.StatusBadRequest, "agent_id must be a UUID"}
		}
		agent, err := q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: ws.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return db.Agent{}, false, &httpError{http.StatusBadRequest, "agent belongs to another workspace"}
		}
		if err != nil {
			return db.Agent{}, false, fmt.Errorf("load agent: %w", err)
		}
		return agent, true, nil
	}
	if issue.DefaultAgentID.Valid {
		agent, err := q.GetAgent(ctx, issue.DefaultAgentID)
		if err == nil {
			return agent, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return db.Agent{}, false, fmt.Errorf("load issue default agent: %w", err)
		}
		slog.Warn("issue default agent missing", "issue_id", uuidString(issue.ID), "agent_id", uuidString(issue.DefaultAgentID))
	}
	project, err := q.GetProjectForShare(ctx, issue.ProjectID)
	if err != nil {
		return db.Agent{}, false, fmt.Errorf("load project: %w", err)
	}
	if project.DefaultAgentID.Valid {
		fallback, fallbackErr := q.GetAgent(ctx, project.DefaultAgentID)
		if fallbackErr == nil {
			return fallback, true, nil
		}
		if !errors.Is(fallbackErr, pgx.ErrNoRows) {
			return db.Agent{}, false, fmt.Errorf("load project default agent: %w", fallbackErr)
		}
		slog.Warn("project default agent missing", "project_id", uuidString(project.ID), "agent_id", uuidString(project.DefaultAgentID))
	}
	// The workspace agent (Nino) is lazily created; it is the final fallback
	// exactly like resolveAgentForTaskCtx.
	agent, _, err := h.ensureNino(ctx, ws.ID)
	if err != nil {
		return db.Agent{}, false, err
	}
	return agent, true, nil
}

// createRunFromComment inserts the queued run a comment produces, inside the
// caller's transaction. The prompt is the comment body (the issue title is
// context the brief already carries); context files come from the issue.
func (h *Handler) createRunFromComment(ctx context.Context, q *db.Queries, ws db.Workspace, issue db.Issue, agent db.Agent, comment db.IssueComment, req createCommentRequest) (db.Task, error) {
	files := decodeContextFiles(issue.ContextFiles)
	normalised, _, err := validateContextFiles(files)
	if err != nil {
		return db.Task{}, fmt.Errorf("issue context files: %w", err)
	}
	source := taskSourceComment
	if autoOrigin(ctx) {
		source = taskSourceAuto
	}
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:       agent.ID,
		Source:        source,
		Priority:      0,
		Prompt:        comment.Body,
		Cwd:           issue.Cwd,
		ProjectID:     issue.ProjectID,
		WorkspaceID:   issue.WorkspaceID,
		IssueID:       issue.ID,
		Model:         pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel: pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ContextFiles:  encodeContextFiles(normalised),
	})
	if err != nil {
		return db.Task{}, fmt.Errorf("create task: %w", err)
	}
	if err := q.SetTaskTriggerComment(ctx, db.SetTaskTriggerCommentParams{ID: task.ID, CommentID: comment.ID}); err != nil {
		return db.Task{}, fmt.Errorf("link trigger comment: %w", err)
	}
	task.TriggerCommentID = comment.ID
	return task, nil
}

// taskSourceComment is the task.source of a run a member comment produced:
// a human-issued run over the human API, so "api" (the desktop is an API
// client; the CLI sends "cli" explicitly), never "auto".
const taskSourceComment = "api"

// ListIssueComments handles GET /api/workspaces/{workspace_id}/issues/{id}/comments.
// The timeline is oldest first; `limit` bounds the page (default 200, max
// 1000). There is no cursor yet: the first page is what the desktop and the
// CLI consume, and `GET /issues/{id}` embeds the same list.
func (h *Handler) ListIssueComments(w http.ResponseWriter, r *http.Request) {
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
	limit := defaultCommentLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if n > maxCommentLimit {
			n = maxCommentLimit
		}
		limit = n
	}
	rows, err := h.DB.ListIssueComments(r.Context(), db.ListIssueCommentsParams{IssueID: id, Lim: int32(limit)})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list comments")
		return
	}
	out := make([]commentResponse, 0, len(rows))
	for _, c := range rows {
		out = append(out, newCommentResponse(c))
	}
	writeJSON(w, http.StatusOK, commentsResponse{Comments: out})
}

type commentsResponse struct {
	Comments []commentResponse `json:"comments"`
}

// AppendRunCommentForTask is the out-of-transaction fallback that makes sure
// every terminal run under an issue has exactly one timeline comment. The
// complete and fail paths insert inside their transactions; the single-
// statement terminal paths (cancel-ack, queued cancel, sweeper, orphan
// recovery) rely on this. The unique index makes it idempotent.
func (h *Handler) AppendRunCommentForTask(ctx context.Context, task db.Task) {
	if !task.IssueID.Valid || !isTerminalStatus(task.Status) {
		return
	}
	comment, inserted, err := service.AppendRunComment(ctx, h.DB, task, "")
	if err != nil {
		slog.Warn("append run comment", "err", err, "task_id", uuidString(task.ID))
		return
	}
	if inserted {
		h.Notifier.NotifyIssueComment(uuidString(task.WorkspaceID), uuidString(task.IssueID), newCommentResponse(comment))
	}
}

// recordIssueSessionFile stores the session file a terminal report names in
// the issue's session_ref, keyed by the run's agent. Base name only: the
// daemon owns the directory.
func (h *Handler) recordIssueSessionFile(ctx context.Context, task db.Task, sessionFile string) {
	name, ok := service.SessionFileName(sessionFile)
	if task.Provider != "pi" || !ok || !task.IssueID.Valid || !task.AgentID.Valid {
		return
	}
	if err := service.SetIssueSessionRefFor(ctx, h.DB, task.IssueID, task.AgentID, name); err != nil {
		slog.Warn("record issue session file", "err", err, "task_id", uuidString(task.ID))
	}
}

// ptr is a tiny generic helper (Go 1.26 has no built-in).
func ptr[T any](v T) *T { return &v }
