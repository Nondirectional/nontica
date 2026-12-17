package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Conversation endpoints (11-29-agent-chat). A conversation is a remembered
// sequence of tasks inside one project: every user message becomes one
// ordinary task (POST …/messages → CreateTask) whose pi process resumes the
// conversation-level session file on the daemon. Nothing here is a new
// runtime — claim, cancel, retry and the transcript stream are the task
// machinery; this file only owns the entity, the one-active-task guard and
// the transcript replay.

// conversationTitleMax bounds a human-set title; auto titles use
// conversationAutoTitleRunes.
const (
	conversationTitleMax       = 200
	conversationAutoTitleRunes = 40
	conversationListDefault    = 100
	conversationListMax        = 500
)

type conversationResponse struct {
	Provider    string `json:"provider,omitempty"`
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	// ProjectID is nil for a project-less (workspace) conversation (since
	// 11-30-projectless-conversation); its turns run in the workspace directory.
	ProjectID *string `json:"project_id"`
	AgentID   string  `json:"agent_id"`
	Title     string  `json:"title"`
	// Archived is false for active rows; ?archived=1 lists archived rows
	// with archived=true.
	Archived  bool   `json:"archived"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// ContextUsage is the last context-window sample pi reported for this
	// conversation's session (12-13-context-usage-ring); omitted until the
	// first sample. A conversation is idle between turns and its context does
	// not change then, so the stored value is the current one, not a stale one.
	ContextUsage *contextUsageSample `json:"context_usage,omitempty"`
}

func newConversationResponse(c db.Conversation, provider string) conversationResponse {
	return conversationResponse{
		Provider:     provider,
		ID:           uuidString(c.ID),
		WorkspaceID:  uuidString(c.WorkspaceID),
		ProjectID:    uuidPtr(c.ProjectID),
		AgentID:      uuidString(c.AgentID),
		Title:        c.Title,
		Archived:     c.ArchivedAt.Valid,
		CreatedAt:    timestamp(c.CreatedAt),
		UpdatedAt:    timestamp(c.UpdatedAt),
		ContextUsage: newContextUsageSample(c),
	}
}

type createConversationRequest struct {
	// ProjectID empty (absent, null or "") creates a project-less
	// conversation: the agent resolution skips the project default level and
	// every turn runs in the workspace directory. Since 12-08 the empty
	// spelling also means "derive from the agent": an agent bound to a
	// project brings its project into the conversation (R3.2).
	ProjectID string `json:"project_id"`
	AgentID   string `json:"agent_id"`
	Title     string `json:"title"`
}

type updateConversationRequest struct {
	Title string `json:"title"`
}

type sendMessageRequest struct {
	CodexSkill    *protocol.CodexSkill `json:"codex_skill"`
	Prompt        string               `json:"prompt"`
	Model         string               `json:"model"`
	ThinkingLevel string               `json:"thinking_level"`
	// ContextFiles are attachments for this turn (12-13-conversation-attachments):
	// images travel as `kind: "image"` and reach the model as multimodal
	// blocks, plain files are only written to disk for the agent to read. Same
	// shape and caps as task creation; omitted entirely by clients that do not
	// support attachments, which keeps the request byte-identical to before.
	ContextFiles []protocol.TaskContextFile `json:"context_files"`
}

// conversationTaskMessages is one task's slice of the replay.
type conversationTaskMessages struct {
	Provider string            `json:"provider"`
	TaskID   string            `json:"task_id"`
	Status   string            `json:"status"`
	Messages []messageResponse `json:"messages"`
	// Prompt and Error let the view render a turn that ended before its first
	// transcript row (a missing project root_path fails the task before pi
	// starts, so there is no user row either). Without them such a turn was
	// invisible in the conversation and a failed send looked like「发一条消息」
	// again (12-01).
	Prompt        string `json:"prompt"`
	FailureReason string `json:"failure_reason,omitempty"`
	Error         string `json:"error,omitempty"`
	// ContextFiles (since 12-13-conversation-attachments): the turn's attachments
	// as {path, size, kind} — the same content-free view as taskResponse, so the
	// user bubble can draw thumbnails / file chips. Conversation tasks are not
	// part of the WS snapshot (PRD D10), so this DTO is the only place the view
	// can learn them for a historical turn. Omitted when the task has none.
	ContextFiles []taskContextFileView `json:"context_files,omitempty"`
	// Cwd is the task's working directory; the desktop reads historical image
	// thumbnails from <cwd>/.nontica/context/<task_id>/<path> (D10). It is
	// already public on taskResponse and the conversation DTO.
	Cwd string `json:"cwd"`
	// FollowupSuggestions is the list stored for a completed turn (NULL = never
	// generated, omitted; [] = generated-empty, also omitted by omitempty).
	FollowupSuggestions []protocol.FollowupSuggestion `json:"followup_suggestions,omitempty"`
}

// conversationMessagesResponse concatenates the conversation's task
// transcripts in task creation order. The fill is tail-first: the default
// request returns the LATEST rows up to the cap (so the newest turns a user
// is looking at are never the part that gets cut), and when older rows were
// left out Truncated=true + NextAfter name the earliest row that WAS returned
// — the client pages further back with after=NextAfter until Truncated=false.
type conversationMessagesResponse struct {
	ConversationID string                     `json:"conversation_id"`
	Tasks          []conversationTaskMessages `json:"tasks"`
	Truncated      bool                       `json:"truncated"`
	NextAfter      string                     `json:"next_after,omitempty"`
}

// truthyParam reads a boolean query flag: present and not one of the false
// spellings (0/false/no/off, case-insensitive).
func truthyParam(r *http.Request, name string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(name))) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// conversationReplayLimit caps the rows of one transcript replay; a longer
// conversation continues with the returned cursor. A variable so tests can
// exercise the truncation path.
var conversationReplayLimit = 5000

// The Agent may have changed engines since creation. The session trigger
// fixes the owner even before the first message. Never guess from the Agent.
func (h *Handler) conversationView(ctx context.Context, c db.Conversation) conversationResponse {
	s, err := h.DB.GetConversationSession(ctx, db.GetConversationSessionParams{WorkspaceID: c.WorkspaceID, ConversationID: c.ID})
	if err != nil {
		slog.Warn("load conversation provider", "err", err, "conversation_id", uuidString(c.ID))
	}
	return newConversationResponse(c, s.Provider)
}

func (h *Handler) notifyConversationUpserted(view conversationResponse) {
	h.Notifier.NotifyConversationUpserted(view.WorkspaceID, view)
}

// loadConversationInWorkspace is the plain (lock-free) read for GET / PATCH.
func (h *Handler) loadConversationInWorkspace(w http.ResponseWriter, r *http.Request, workspaceID, id pgtype.UUID) (db.Conversation, bool) {
	c, err := h.DB.GetConversationInWorkspace(r.Context(), db.GetConversationInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conversation not found")
		return db.Conversation{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load conversation")
		return db.Conversation{}, false
	}
	return c, true
}

// CreateConversation fixes the agent at creation (PRD D2): explicit agent_id,
// else the project's default, else the workspace agent — the same priority
// ladder as POST /tasks.
func (h *Handler) CreateConversation(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req createConversationRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var projectID pgtype.UUID
	if req.ProjectID != "" {
		id, err := parseUUID(req.ProjectID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "project_id must be a UUID")
			return
		}
		projectID = id
	}
	req.Title = strings.TrimSpace(req.Title)
	if utf8.RuneCountInString(req.Title) > conversationTitleMax {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("title must be at most %d characters", conversationTitleMax))
		return
	}

	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create conversation")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	// FOR SHARE keeps the project row alive until the insert commits (same
	// reason as the task create path); a cross-workspace id is a 404. A
	// project-less conversation skips the lookup: there is no row to lock.
	var project *db.Project
	if projectID.Valid {
		row, shareErr := q.GetProjectForShare(ctx, projectID)
		if errors.Is(shareErr, pgx.ErrNoRows) || (shareErr == nil && row.WorkspaceID != ws.ID) {
			// A foreign project is indistinguishable from a missing one (404).
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if shareErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load project")
			return
		}
		project = &row
	}

	agent, ok := h.resolveAgentForTask(ctx, w, ws.ID, req.AgentID, project)
	if !ok {
		return
	}
	// The agent is fixed; the project can now follow from it (R3.2): a bound
	// agent brings its project into the conversation when the request did not
	// name one, and an explicit project that differs from the binding is
	// rejected (R3.3 / D4) — a conversation whose agent and cwd disagree
	// would surprise both sides. Placement matters: after resolveAgentForTask
	// (it decides whether there is a binding to derive from; Nino is never
	// bound, so derivation only follows an explicit bound agent), before
	// CreateConversation (the 400 paths below leave no row behind).
	if agent.ProjectID.Valid {
		switch {
		case !projectID.Valid:
			// Auto-derive: the same FOR SHARE lock and the same 404 as the
			// explicit path above, including the workspace check (the bind
			// was validated, but direct DB edits could bypass that). Only
			// the lock matters here — it keeps the row alive until the
			// insert commits; projectID carries the derived project into
			// the create, and the agent resolution is already done, so the
			// row itself has no further reader.
			row, shareErr := q.GetProjectForShare(ctx, agent.ProjectID)
			if errors.Is(shareErr, pgx.ErrNoRows) || (shareErr == nil && row.WorkspaceID != ws.ID) {
				writeError(w, http.StatusNotFound, "project not found")
				return
			}
			if shareErr != nil {
				writeError(w, http.StatusInternalServerError, "failed to load project")
				return
			}
			projectID = agent.ProjectID
		case projectID.Bytes != agent.ProjectID.Bytes:
			writeError(w, http.StatusBadRequest, "agent belongs to another project")
			return
		}
	}
	conv, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: ws.ID,
		ProjectID:   projectID,
		AgentID:     agent.ID,
		Title:       req.Title,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create conversation")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create conversation")
		return
	}
	view := h.conversationView(r.Context(), conv)
	h.notifyConversationUpserted(view)
	writeJSON(w, http.StatusCreated, view)
}

// ListConversations returns the unarchived conversations of the workspace,
// most recently active first, optionally filtered by project.
func (h *Handler) ListConversations(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	params := db.ListConversationsParams{WorkspaceID: ws.ID, Lim: conversationListDefault, Off: 0}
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
		if limit > conversationListMax {
			limit = conversationListMax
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
	if archived, err := parseTriStateBool(r, "archived"); err != nil {
		writeError(w, http.StatusBadRequest, "archived must be 1 or 0")
		return
	} else if archived != nil {
		params.Archived = pgtype.Bool{Bool: *archived, Valid: true}
	}
	convs, err := h.DB.ListConversations(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversations")
		return
	}
	out := make([]conversationResponse, 0, len(convs))
	for _, c := range convs {
		out = append(out, newConversationResponse(c.Conversation, c.Provider))
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": out})
}

// GetConversation reads one conversation (archived or not) by id.
func (h *Handler) GetConversation(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	conv, ok := h.loadConversationInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.conversationView(r.Context(), conv))
}

// UpdateConversation renames a conversation. Title is the only mutable field:
// agent and project are fixed for the conversation's life.
func (h *Handler) UpdateConversation(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req updateConversationRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" || utf8.RuneCountInString(req.Title) > conversationTitleMax {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("title must be a non-empty string of at most %d characters", conversationTitleMax))
		return
	}
	if _, ok := h.loadConversationInWorkspace(w, r, ws.ID, id); !ok {
		return
	}
	conv, err := h.DB.UpdateConversationTitle(r.Context(), db.UpdateConversationTitleParams{
		Title: req.Title,
		ID:    id,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update conversation")
		return
	}
	view := h.conversationView(r.Context(), conv)
	h.notifyConversationUpserted(view)
	writeJSON(w, http.StatusOK, view)
}

// ArchiveConversation soft-deletes a conversation (PRD D11). Refused while a
// task of the conversation is still active: archiving must never orphan a
// turn the user is watching.
func (h *Handler) ArchiveConversation(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive conversation")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	conv, err := q.GetConversationForUpdate(ctx, db.GetConversationForUpdateParams{
		ID:          id,
		WorkspaceID: ws.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load conversation")
		return
	}
	if conv.ArchivedAt.Valid {
		// Idempotent: archiving twice is not an error, and the status is the
		// same 204 as the first call so clients need no special case.
		_ = tx.Rollback(ctx)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	hasActive, err := q.ConversationHasActiveTask(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check conversation tasks")
		return
	}
	if hasActive {
		writeError(w, http.StatusConflict, "conversation has active tasks; cancel or wait for them first")
		return
	}
	archived, err := q.ArchiveConversation(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive conversation")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive conversation")
		return
	}
	h.notifyConversationUpserted(h.conversationView(ctx, archived))
	w.WriteHeader(http.StatusNoContent)
}

// RestoreConversation un-archives an archived conversation. Unlike archive it
// needs neither the FOR UPDATE lock nor the active-task guard: nothing runs in
// a restored conversation and the single UPDATE is atomic. A never-archived
// row matches zero rows in the query and answers 404 like a missing one.
func (h *Handler) RestoreConversation(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	if _, ok := h.loadConversationInWorkspace(w, r, ws.ID, id); !ok {
		return
	}
	restored, err := h.DB.RestoreConversation(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore conversation")
		return
	}
	view := h.conversationView(r.Context(), restored)
	h.notifyConversationUpserted(view)
	writeJSON(w, http.StatusOK, view)
}

// SendMessage appends one user message to a conversation: it creates the task
// that runs this turn (agent = conversation.agent_id, cwd = project.root_path)
// and returns it. One active task per conversation (PRD D7): the FOR UPDATE
// lock on the conversation row serialises concurrent senders, so the
// "busy" guard cannot be raced.
func (h *Handler) SendMessage(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req sendMessageRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}
	req.ThinkingLevel = normalizeLevel(req.ThinkingLevel)
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	// Attachments are validated before the transaction opens: a bad upload must
	// not lock the conversation row or leave a half-created turn behind.
	contextFiles, _, err := validateContextFiles(req.ContextFiles)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to send message")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	conv, err := q.GetConversationForUpdate(ctx, db.GetConversationForUpdateParams{
		ID:          id,
		WorkspaceID: ws.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load conversation")
		return
	}
	if conv.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "conversation is archived")
		return
	}
	hasActive, err := q.ConversationHasActiveTask(ctx, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check conversation tasks")
		return
	}
	if hasActive {
		writeError(w, http.StatusConflict, "conversation is busy")
		return
	}
	// An archived conversation can outlive its agent.
	_, err = q.GetAgent(ctx, conv.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "conversation agent no longer exists")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load conversation agent")
		return
	}
	// A project-bound turn runs in the project's root (FOR SHARE keeps the row
	// alive until the insert commits); a project-less turn runs in the
	// workspace directory the server derives itself.
	cwd, cwdErr := workspaceCwd(ws.ID)
	if cwdErr != nil {
		// No HOME and no override: the daemon's own config load fails the same
		// way, so a turn sent now would run in a cwd that exists nowhere.
		writeError(w, http.StatusServiceUnavailable, "workspaces root is not configured on this server")
		return
	}
	if conv.ProjectID.Valid {
		project, shareErr := q.GetProjectForShare(ctx, conv.ProjectID)
		if errors.Is(shareErr, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if shareErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load project")
			return
		}
		cwd = project.RootPath
	}

	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:        conv.AgentID,
		Source:         "api",
		Prompt:         prompt,
		Cwd:            cwd,
		Model:          pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel:  pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		ContextFiles:   encodeContextFiles(contextFiles),
		ProjectID:      conv.ProjectID,
		WorkspaceID:    conv.WorkspaceID,
		ConversationID: conv.ID,
	})
	if err != nil {
		if sessionLost(err) {
			writeError(w, http.StatusConflict, "session_unrecoverable")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	if !h.allowTaskInput(w, task) {
		return
	}
	if !h.attachCodexSkill(w, ctx, q, &task, req.CodexSkill) {
		return
	}
	if (req.Model != "" || req.ThinkingLevel != "") && !h.allowOverride(w, ctx, q, task) {
		return
	}
	// The first message names the conversation unless the user did: store the
	// first-line fallback right away (the list never shows an empty title) and
	// mark the row pending so the workspace's tool model may replace it once
	// this turn completed (12-11 D2). A title the user set on create keeps
	// title_state='user' and is therefore never touched by the model path.
	var updated db.Conversation
	if conv.Title == "" {
		updated, err = q.SetConversationPendingTitle(ctx, db.SetConversationPendingTitleParams{
			Title: autoTitle(prompt),
			ID:    conv.ID,
		})
	} else {
		_, err = q.TouchConversation(ctx, conv.ID)
		updated = conv
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update conversation")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to send message")
		return
	}
	h.notifyTaskQueued(ctx, uuidString(task.TargetRuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	h.notifyConversationUpserted(newConversationResponse(updated, task.Provider))
	writeJSON(w, http.StatusCreated, newTaskResponse(task))
}

// ConversationMessages replays the conversation transcript tail-first
// (11-30-fix-conversation-replay-truncation): the row cap is filled from the
// LATEST turn backwards, so a long conversation always answers with its most
// recent rows. When older rows exist beyond the cap the response is
// Truncated=true and NextAfter="<task_id>:<seq>" points at the earliest row
// that was returned; requesting with after=NextAfter resumes strictly
// older-wards (ListTaskMessagesDesc: seq < cursor). The cursor task is
// located by position, not created_at: two turns created in the same
// millisecond compare equal and would be replayed twice. The wire shape and
// display order are unchanged: tasks old→new, each task's messages seq
// ascending — only the fill direction flipped, the buffer is reversed before
// responding.
func (h *Handler) ConversationMessages(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	conv, ok := h.loadConversationInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}

	afterTask, afterSeq, err := parseConversationCursor(r.URL.Query().Get("after"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "after must be <task_id>:<seq>")
		return
	}

	tasks, err := h.DB.ListConversationTasksDesc(r.Context(), conv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversation tasks")
		return
	}
	type filledTask struct {
		task db.Task
		msgs []db.TaskMessage // newest-first as fetched; reversed below
	}
	buf := make([]filledTask, 0, len(tasks))
	remaining := conversationReplayLimit
	truncated := false
	nextAfter := ""
	start := 0
	cursorKnown := false
	if afterTask != "" {
		// A cursor names a row the client already has: every task NEWER than
		// the cursor task was delivered by an earlier page, so the walk starts
		// at the cursor task and continues older-wards. An unknown cursor task
		// falls back to the newest with NO seq filter — the whole default
		// window, the safe direction (applying the stale seq to the newest
		// task would silently drop its rows instead).
		if idx := afterTaskIndex(tasks, afterTask); idx >= 0 {
			start = idx
			cursorKnown = true
		}
	}
	for i := start; i < len(tasks); i++ {
		t := tasks[i]
		var after pgtype.Int4
		if i == start && cursorKnown {
			after = pgtype.Int4{Int32: afterSeq, Valid: true}
		}
		// Overfetch by one: the (limit+1)-th row only proves more older
		// content exists and never reaches the client — it keeps the exact-fit
		// boundary off-by-one-free without an extra exists probe.
		fetch := remaining + 1
		if fetch < 1 {
			fetch = 1
		}
		msgs, err := h.DB.ListTaskMessagesDesc(r.Context(), db.ListTaskMessagesDescParams{
			TaskID:   t.ID,
			AfterSeq: after,
			MaxRows:  int32(fetch),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list task messages")
			return
		}
		if len(msgs) > remaining {
			msgs = msgs[:remaining]
			truncated = true
		}
		if len(msgs) == 0 {
			if truncated {
				// The window was already full: the cursor still names the
				// earliest row delivered so far — stop walking.
				break
			}
			// A turn with no transcript rows still takes part in the replay
			// (since 12-01): it is how a failed-before-start turn stays visible
			// in the conversation. It costs nothing against the row cap — there
			// are no rows. Not when the cursor sits inside this very task: that
			// page already carries every row it has, and re-emitting it empty
			// would duplicate the turn on the client.
			if !cursorKnown || i != start || !after.Valid {
				buf = append(buf, filledTask{task: t, msgs: nil})
			}
			continue
		}
		remaining -= len(msgs)
		// DESC fetch: the last row of this batch is the oldest one delivered
		// so far — exactly where a further-back page must resume.
		oldest := msgs[len(msgs)-1]
		nextAfter = fmt.Sprintf("%s:%d", uuidString(t.ID), oldest.Seq)
		buf = append(buf, filledTask{task: t, msgs: msgs})
		if truncated {
			break
		}
	}
	out := conversationMessagesResponse{
		ConversationID: uuidString(conv.ID),
		Tasks:          make([]conversationTaskMessages, 0, len(buf)),
		Truncated:      truncated,
	}
	if truncated {
		out.NextAfter = nextAfter
	}
	for i := len(buf) - 1; i >= 0; i-- {
		msgs := buf[i].msgs
		for l, r := 0, len(msgs)-1; l < r; l, r = l+1, r-1 {
			msgs[l], msgs[r] = msgs[r], msgs[l]
		}
		out.Tasks = append(out.Tasks, conversationTaskMessages{
			Provider:            buf[i].task.Provider,
			TaskID:              uuidString(buf[i].task.ID),
			Status:              buf[i].task.Status,
			Messages:            messageResponses(msgs),
			Prompt:              buf[i].task.Prompt,
			FailureReason:       buf[i].task.FailureReason.String,
			Error:               buf[i].task.Error.String,
			ContextFiles:        contextFileViews(decodeContextFiles(buf[i].task.ContextFiles)),
			Cwd:                 buf[i].task.Cwd,
			FollowupSuggestions: decodeFollowupSuggestions(buf[i].task),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// parseConversationCursor parses "<task_id>:<seq>". Empty → no cursor.
func parseConversationCursor(raw string) (taskID string, seq int32, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, nil
	}
	i := strings.LastIndex(raw, ":")
	if i <= 0 || i == len(raw)-1 {
		return "", 0, errors.New("malformed cursor")
	}
	id, err := parseUUID(raw[:i])
	if err != nil || !id.Valid {
		return "", 0, errors.New("malformed cursor")
	}
	seq64, err := strconv.ParseInt(raw[i+1:], 10, 32)
	if err != nil || seq64 < 0 {
		return "", 0, errors.New("malformed cursor")
	}
	return raw[:i], int32(seq64), nil
}

// afterTaskIndex returns the position of the cursor task in the list (-1
// when there is no cursor, or the cursor names a task that no longer exists:
// then everything is replayed — the safe direction). Order-agnostic: callers
// use it against the ASC (head-first) or DESC (tail-first) task listing.
func afterTaskIndex(tasks []db.Task, afterTask string) int {
	if afterTask == "" {
		return -1
	}
	for i := range tasks {
		if uuidString(tasks[i].ID) == afterTask {
			return i
		}
	}
	return -1
}

// autoTitle derives the conversation title from the first message: the first
// line, at most conversationAutoTitleRunes runes, whitespace collapsed.
func autoTitle(prompt string) string {
	line := prompt
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) > conversationAutoTitleRunes {
		line = string([]rune(line)[:conversationAutoTitleRunes]) + "…"
	}
	if line == "" {
		line = "新对话"
	}
	return line
}

// messageResponses converts transcript rows to the API shape.
func messageResponses(msgs []db.TaskMessage) []messageResponse {
	out := make([]messageResponse, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, newMessageResponse(m))
	}
	return out
}

// ReportConversationTitle stores the model-generated title of the conversation
// whose first turn is the given task (12-11 §3.3). The daemon generates it
// after that turn completed; the server validates, stores and pushes it. The
// conditional UPDATE is the whole "never overwrite a human" contract: a rename
// (title_state='user') or an earlier generation ('auto') matches zero rows and
// the daemon is told 409. Like the follow-up report there is no retry path.
func (h *Handler) ReportConversationTitle(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req protocol.ReportConversationTitleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// Same shape as autoTitle's fallback: NUL stripped, first line only,
	// whitespace collapsed (this also drops stray \r / \t). The daemon already
	// normalises, but the server must not persist a looser shape than the
	// fallback it replaces.
	title := strings.TrimSpace(sanitizeText(req.Title))
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	title = strings.Join(strings.Fields(title), " ")
	if n := utf8.RuneCountInString(title); n < 1 || n > conversationAutoTitleRunes {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("title must be 1-%d characters", conversationAutoTitleRunes))
		return
	}
	task, err := h.DB.GetTask(r.Context(), taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if !task.ConversationID.Valid {
		writeError(w, http.StatusConflict, "task is not a conversation turn")
		return
	}
	// Defence in depth (12-11 §3.3): only the conversation's FIRST task may
	// report a title. The claim is the primary gate, but a retry child or a
	// hand-rolled request must not be able to land here either.
	firstID, err := h.DB.GetFirstTaskID(r.Context(), task.ConversationID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load conversation")
		return
	}
	if uuidString(firstID) != uuidString(task.ID) {
		writeError(w, http.StatusConflict, "task is not the conversation's first turn")
		return
	}
	conv, err := h.DB.SetConversationGeneratedTitle(r.Context(), db.SetConversationGeneratedTitleParams{
		Title: title,
		ID:    task.ConversationID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "conversation title is not pending")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store conversation title")
		return
	}
	h.notifyConversationUpserted(newConversationResponse(conv, task.Provider))
	writeJSON(w, http.StatusOK, protocol.ReportConversationTitleResponse{
		ConversationID: uuidString(conv.ID),
		Title:          conv.Title,
	})
}

// touchConversationByTask bumps the conversation's updated_at after one of its
// tasks reached a terminal state, and pushes the row. Best-effort: a failure
// is logged and never affects the terminal transition that called it.
func (h *Handler) touchConversationByTask(ctx context.Context, task db.Task) {
	if !task.ConversationID.Valid {
		return
	}
	if _, err := h.DB.TouchConversation(ctx, task.ConversationID); err != nil {
		slog.Warn("touch conversation", "err", err, "conversation_id", uuidString(task.ConversationID))
		return
	}
	conv, err := h.DB.GetConversation(ctx, task.ConversationID)
	if err != nil {
		slog.Warn("reload conversation", "err", err, "conversation_id", uuidString(task.ConversationID))
		return
	}
	// A FIRST turn that ended without completing takes the model-title
	// opportunity with it (12-11 D2): no generation will ever run for this
	// conversation, so 'pending' would advertise one forever. Converge it to
	// 'user'; the first-line fallback is already stored, so nothing visible
	// changes. Best-effort like the rest of this function.
	if task.Status != "completed" && conv.TitleState == "pending" {
		firstID, firstErr := h.DB.GetFirstTaskID(ctx, task.ConversationID)
		if firstErr != nil {
			slog.Warn("load conversation first task", "err", firstErr, "conversation_id", uuidString(task.ConversationID))
			return
		}
		if uuidString(firstID) == uuidString(task.ID) {
			converged, convErr := h.DB.SetConversationTitleStateUser(ctx, task.ConversationID)
			switch {
			case convErr == nil:
				conv = converged
			case errors.Is(convErr, pgx.ErrNoRows):
				// A concurrent rename / generation already settled the row;
				// the reload below serves whatever won.
			default:
				slog.Warn("converge pending conversation title", "err", convErr, "conversation_id", uuidString(task.ConversationID))
				return
			}
		}
	}
	h.notifyConversationUpserted(newConversationResponse(conv, task.Provider))
}
