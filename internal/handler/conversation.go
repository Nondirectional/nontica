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
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	// ProjectID is nil for a project-less (workspace) conversation (since
	// 11-30-projectless-conversation); its turns run in the workspace directory.
	ProjectID *string `json:"project_id"`
	AgentID   string  `json:"agent_id"`
	Title     string  `json:"title"`
	// Archived is false in every list row (archived conversations are not
	// listed) and true only when an archived conversation is read by id.
	Archived  bool   `json:"archived"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func newConversationResponse(c db.Conversation) conversationResponse {
	return conversationResponse{
		ID:          uuidString(c.ID),
		WorkspaceID: uuidString(c.WorkspaceID),
		ProjectID:   uuidPtr(c.ProjectID),
		AgentID:     uuidString(c.AgentID),
		Title:       c.Title,
		Archived:    c.ArchivedAt.Valid,
		CreatedAt:   timestamp(c.CreatedAt),
		UpdatedAt:   timestamp(c.UpdatedAt),
	}
}

type createConversationRequest struct {
	// ProjectID empty (absent, null or "") creates a project-less
	// conversation: the agent resolution skips the project default level and
	// every turn runs in the workspace directory.
	ProjectID string `json:"project_id"`
	AgentID   string `json:"agent_id"`
	Title     string `json:"title"`
}

type updateConversationRequest struct {
	Title string `json:"title"`
}

type sendMessageRequest struct {
	Prompt        string `json:"prompt"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinking_level"`
}

// conversationTaskMessages is one task's slice of the replay.
type conversationTaskMessages struct {
	TaskID   string            `json:"task_id"`
	Status   string            `json:"status"`
	Messages []messageResponse `json:"messages"`
}

// conversationMessagesResponse concatenates the conversation's task
// transcripts in task creation order. Truncated + NextAfter are set when the
// row cap was hit; the client re-requests with after=NextAfter.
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

// notifyConversationUpserted pushes one conversation row to its workspace.
func (h *Handler) notifyConversationUpserted(c db.Conversation) {
	h.Notifier.NotifyConversationUpserted(uuidString(c.WorkspaceID), newConversationResponse(c))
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
	h.notifyConversationUpserted(conv)
	writeJSON(w, http.StatusCreated, newConversationResponse(conv))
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
	convs, err := h.DB.ListConversations(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversations")
		return
	}
	out := make([]conversationResponse, 0, len(convs))
	for _, c := range convs {
		out = append(out, newConversationResponse(c))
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
	writeJSON(w, http.StatusOK, newConversationResponse(conv))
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
	h.notifyConversationUpserted(conv)
	writeJSON(w, http.StatusOK, newConversationResponse(conv))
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
	h.notifyConversationUpserted(archived)
	w.WriteHeader(http.StatusNoContent)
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
	if !decodeJSON(w, r, &req) {
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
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
	// The agent was fixed when the conversation was created (PRD D2); read
	// it here so the wake-up below reaches its bound runtime.
	agent, err := q.GetAgent(ctx, conv.AgentID)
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
		ProjectID:      conv.ProjectID,
		WorkspaceID:    conv.WorkspaceID,
		ConversationID: conv.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	// The first message names the conversation unless the user did.
	var updated db.Conversation
	if conv.Title == "" {
		updated, err = q.UpdateConversationTitle(ctx, db.UpdateConversationTitleParams{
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
	h.notifyTaskQueued(ctx, uuidString(agent.RuntimeID), uuidString(task.ID))
	h.notifyTaskUpserted(newTaskResponse(task))
	h.notifyConversationUpserted(updated)
	writeJSON(w, http.StatusCreated, newTaskResponse(task))
}

// ConversationMessages replays the conversation transcript: every task's
// messages in task creation order, optionally after a cursor. The cursor is
// "<task_id>:<seq>" — the client sends the id+seq of the last row it already
// has, so a conversation that gained a new task since is continued cleanly.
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

	tasks, err := h.DB.ListConversationTasks(r.Context(), conv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversation tasks")
		return
	}
	out := conversationMessagesResponse{
		ConversationID: uuidString(conv.ID),
		Tasks:          make([]conversationTaskMessages, 0, len(tasks)),
	}
	remaining := int(conversationReplayLimit)
	cursor := afterTaskIndex(tasks, afterTask)
	for i := range tasks {
		t := tasks[i]
		// A cursor names the task the client is up to date with; every task
		// before it in the list was delivered by the previous page. Compare
		// by position, not created_at: two turns created in the same
		// millisecond compare equal and would be replayed twice.
		if cursor >= 0 && i < cursor {
			continue
		}
		taskAfter := int32(0)
		if afterTask != "" && uuidString(t.ID) == afterTask {
			taskAfter = afterSeq
		}
		msgs, err := h.DB.ListTaskMessages(r.Context(), db.ListTaskMessagesParams{
			TaskID:   t.ID,
			AfterSeq: taskAfter,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list task messages")
			return
		}
		if len(msgs) > remaining {
			msgs = msgs[:remaining]
			out.Truncated = true
		}
		if len(msgs) == 0 {
			continue
		}
		remaining -= len(msgs)
		out.Tasks = append(out.Tasks, conversationTaskMessages{
			TaskID:   uuidString(t.ID),
			Status:   t.Status,
			Messages: messageResponses(msgs),
		})
		if out.Truncated {
			last := msgs[len(msgs)-1]
			out.NextAfter = fmt.Sprintf("%s:%d", uuidString(t.ID), last.Seq)
			break
		}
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

// afterTaskCreatedAt resolves the cursor task's created_at among the listed
// tasks; unknown cursor tasks fall back to the zero time (= deliver all).
// afterTaskIndex returns the position of the cursor task in the list (-1 when
// there is no cursor, or the cursor names a task that no longer exists: then
// everything is replayed — the safe direction).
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
	h.notifyConversationUpserted(conv)
}
