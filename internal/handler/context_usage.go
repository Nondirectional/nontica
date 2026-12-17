package handler

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Context-window usage samples (12-13-context-usage-ring). The daemon asks pi
// for get_session_stats while a run is alive and reports
// data.contextUsage here; the composer ring reads the stored sample over REST
// (first paint) and over the ui:context_usage frame (live).
//
// A conversation has exactly one pi session (conversation-<id>.jsonl), so its
// sample is a column set on the conversation row. An issue's sessions are per
// agent (issue.session_ref), so its samples live in issue_context_usage keyed
// by (issue_id, agent_id): the issue page shows the agent the composer targets.
//
// Tokens / ContextWindow are nullable everywhere by design: pi reports them
// null right after compaction until a fresh assistant response lands, and that
// null must be stored — keeping the pre-compaction number would show a context
// size that no longer exists.

// contextUsageSample is the conversation-level sample in the conversation DTO.
type contextUsageSample struct {
	Tokens        *int64 `json:"tokens"`
	ContextWindow *int64 `json:"context_window"`
	SampledAt     string `json:"sampled_at"`
}

// issueContextUsageSample is one agent's sample inside the issue detail DTO.
type issueContextUsageSample struct {
	AgentID       string `json:"agent_id"`
	Tokens        *int64 `json:"tokens"`
	ContextWindow *int64 `json:"context_window"`
	SampledAt     string `json:"sampled_at"`
}

// newContextUsageSample converts a conversation row's sample columns. nil means
// the row was never sampled, so the caller can omit the field entirely instead
// of shipping three nulls.
func newContextUsageSample(conv db.Conversation) *contextUsageSample {
	if !conv.ContextSampledAt.Valid {
		return nil
	}
	return &contextUsageSample{
		Tokens:        int8Ptr(conv.ContextTokens),
		ContextWindow: int8Ptr(conv.ContextWindow),
		SampledAt:     timestamp(conv.ContextSampledAt),
	}
}

// ReportTaskContextUsage stores one context-window sample for the task's
// session. Called by the daemon during a run; best-effort by contract, so this
// handler never touches task state and never fails the run — the daemon drops
// any error.
func (h *Handler) ReportTaskContextUsage(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req protocol.ReportTaskContextUsageRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Tokens != nil && *req.Tokens < 0 {
		writeError(w, http.StatusBadRequest, "tokens must not be negative")
		return
	}
	if req.ContextWindow != nil && *req.ContextWindow < 0 {
		writeError(w, http.StatusBadRequest, "context_window must not be negative")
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

	// Serialize late samples against a manual generation change. Commit the
	// sample before publishing it, and ignore reports for an old generation.
	q := h.DB
	commit := func() bool { return true }
	if task.Provider == protocol.ProviderCodex && task.ExecutionSessionID.Valid {
		ctx := r.Context()
		tx, beginErr := h.Svc.Pool.Begin(ctx)
		if beginErr != nil {
			writeError(w, 500, "failed to store context usage")
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		q = db.New(tx)
		var parentErr error
		if task.IssueID.Valid {
			parentErr = q.LockTaskIssue(ctx, taskID)
		} else {
			parentErr = q.LockSessionConversation(ctx, task.ExecutionSessionID)
		}
		if parentErr != nil {
			writeError(w, 500, "failed to load session")
			return
		}
		owner, lockErr := q.LockExecutionSession(ctx, task.ExecutionSessionID)
		if errors.Is(lockErr, pgx.ErrNoRows) || (lockErr == nil && task.SessionGeneration != owner.Generation) {
			writeJSON(w, http.StatusOK, protocol.ReportContextUsageResponse{Stored: false})
			return
		}
		if lockErr != nil {
			writeError(w, 500, "failed to load session")
			return
		}
		commit = func() bool {
			if tx.Commit(ctx) != nil {
				writeError(w, 500, "failed to store context usage")
				return false
			}
			return true
		}
	}

	tokens := int8Value(req.Tokens)
	window := int8Value(req.ContextWindow)

	switch {
	case task.ConversationID.Valid:
		conv, err := q.UpdateConversationContextUsage(r.Context(), db.UpdateConversationContextUsageParams{
			ID:            task.ConversationID,
			ContextTokens: tokens,
			ContextWindow: window,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// The conversation was deleted under a live run; nothing to show.
			writeError(w, http.StatusNotFound, "conversation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store context usage")
			return
		}
		if !commit() {
			return
		}
		h.Notifier.NotifyContextUsage(uuidString(conv.WorkspaceID), protocol.UIContextUsagePayload{
			WorkspaceID:    uuidString(conv.WorkspaceID),
			ConversationID: uuidString(conv.ID),
			AgentID:        uuidString(conv.AgentID),
			TaskID:         uuidString(task.ID),
			Tokens:         int8Ptr(conv.ContextTokens),
			ContextWindow:  int8Ptr(conv.ContextWindow),
			SampledAt:      timestamp(conv.ContextSampledAt),
		})

	case task.IssueID.Valid:
		row, err := q.UpsertIssueContextUsage(r.Context(), db.UpsertIssueContextUsageParams{
			IssueID:       task.IssueID,
			AgentID:       task.AgentID,
			ContextTokens: tokens,
			ContextWindow: window,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store context usage")
			return
		}
		// task.WorkspaceID is the routing workspace; no extra read, and an issue
		// deleted mid-run cannot turn a dropped sample into a 500.
		if !commit() {
			return
		}
		h.Notifier.NotifyContextUsage(uuidString(task.WorkspaceID), protocol.UIContextUsagePayload{
			WorkspaceID:   uuidString(task.WorkspaceID),
			IssueID:       uuidString(row.IssueID),
			AgentID:       uuidString(row.AgentID),
			TaskID:        uuidString(task.ID),
			Tokens:        int8Ptr(row.ContextTokens),
			ContextWindow: int8Ptr(row.ContextWindow),
			SampledAt:     timestamp(row.ContextSampledAt),
		})

	default:
		// A plain task has no composer surface to paint: accept and drop so a
		// future caller does not have to special-case this.
	}

	writeJSON(w, http.StatusOK, protocol.ReportContextUsageResponse{Stored: task.ConversationID.Valid || task.IssueID.Valid})
}
