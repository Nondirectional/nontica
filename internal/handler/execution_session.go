package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// The enqueue trigger makes this check while it owns the session lock.
func sessionLost(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "NT409"
}

type executionSessionResponse struct {
	Provider       string  `json:"provider"`
	AgentID        string  `json:"agent_id"`
	Generation     int64   `json:"generation"`
	RuntimeID      *string `json:"runtime_id,omitempty"`
	BoundRuntimeID *string `json:"bound_runtime_id,omitempty"`
	Model          *string `json:"model,omitempty"`
	ThinkingLevel  *string `json:"thinking_level,omitempty"`
	State          string  `json:"state"`
	BlockedReason  string  `json:"blocked_reason,omitempty"`
	ContextResetAt string  `json:"context_reset_at,omitempty"`
}

// The public status never includes a local path or a Codex thread identifier.
func (h *Handler) writeExecutionSession(w http.ResponseWriter, r *http.Request, s db.ExecutionSession, resetAt string) {
	out := executionSessionResponse{Provider: s.Provider, AgentID: uuidString(s.AgentID), Generation: s.Generation, ContextResetAt: resetAt,
		RuntimeID: uuidPtr(s.RuntimeID), BoundRuntimeID: uuidPtr(s.BoundRuntimeID), Model: textPtr(s.Model),
		ThinkingLevel: textPtr(s.ThinkingLevel), State: s.ThreadState}
	reason, err := h.sessionBlockedReason(r.Context(), s)
	if err != nil {
		writeError(w, 500, "failed to load session runtime")
		return
	}
	out.BlockedReason = reason
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) sessionBlockedReason(ctx context.Context, s db.ExecutionSession) (string, error) {
	if s.ThreadState == "lost" {
		return "session_unrecoverable", nil
	}
	target := s.RuntimeID
	if !target.Valid {
		target = s.BoundRuntimeID
	}
	var runtimes []db.AgentRuntime
	if target.Valid {
		rt, err := h.DB.GetAgentRuntime(ctx, target)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err != nil || !h.runtimeOnline(rt) {
			if s.RuntimeID.Valid {
				return "original_runtime_offline", nil
			}
			return "bound_runtime_offline", nil
		}
		if rt.Provider != s.Provider {
			return "runtime_provider_mismatch", nil
		}
		runtimes = []db.AgentRuntime{rt}
	} else {
		var err error
		runtimes, err = h.onlineRuntimes(ctx, h.DB, s.Provider)
		if err != nil {
			return "", err
		}
	}
	if s.Provider != protocol.ProviderCodex {
		if len(runtimes) == 0 {
			return "runtime_offline", nil
		}
		return "", nil
	}
	if !h.Cfg.HasSeparateCredentials() {
		return "credentials_required", nil
	}
	next, err := h.DB.GetNextSessionModel(ctx, db.GetNextSessionModelParams{ExecutionSessionID: s.ID, SessionGeneration: s.Generation})
	if errors.Is(err, pgx.ErrNoRows) {
		next.Model, next.ThinkingLevel = s.Model, s.ThinkingLevel
	} else if err != nil {
		return "", err
	}
	return codexBlock(runtimes, next.Model.String, next.ThinkingLevel.String), nil
}

func (h *Handler) loadExecutionSession(w http.ResponseWriter, r *http.Request) (db.ExecutionSession, bool) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return db.ExecutionSession{}, false
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return db.ExecutionSession{}, false
	}
	var s db.ExecutionSession
	var err error
	if chi.URLParam(r, "agent_id") != "" {
		agentID, valid := pathUUID(w, r, "agent_id")
		if !valid {
			return s, false
		}
		s, err = h.DB.GetIssueAgentSession(r.Context(), db.GetIssueAgentSessionParams{IssueID: id, WorkspaceID: ws.ID, AgentID: agentID})
	} else {
		s, err = h.DB.GetConversationSession(r.Context(), db.GetConversationSessionParams{ConversationID: id, WorkspaceID: ws.ID})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "session not found")
		return s, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load session")
		return s, false
	}
	return s, true
}

func (h *Handler) GetExecutionSession(w http.ResponseWriter, r *http.Request) {
	if s, ok := h.loadExecutionSession(w, r); ok {
		h.writeExecutionSession(w, r, s, "")
	}
}

func (h *Handler) RestartExecutionSession(w http.ResponseWriter, r *http.Request) {
	s, ok := h.loadExecutionSession(w, r)
	if !ok {
		return
	}
	var req struct {
		Generation int64 `json:"generation"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Generation <= 0 {
		writeError(w, http.StatusBadRequest, "generation is required")
		return
	}
	updated, err := h.Svc.RestartCodexSession(r.Context(), s.ID, req.Generation)
	switch {
	case errors.Is(err, service.ErrSessionBusy), errors.Is(err, service.ErrStaleSession), errors.Is(err, service.ErrSessionProvider):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "session not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to restart session")
	default:
		// Restart clears the previous context sample even when no new task
		// follows. Invalidate the same entity other clients already watch.
		if updated.ConversationID.Valid {
			conv, loadErr := h.DB.GetConversation(r.Context(), updated.ConversationID)
			if loadErr == nil {
				h.notifyConversationUpserted(newConversationResponse(conv, updated.Provider))
			} else {
				slog.Warn("reload restarted conversation", "err", loadErr)
			}
		} else {
			h.notifyIssueChanged(r.Context(), updated.IssueID)
		}
		reset := protocol.UIContextUsagePayload{
			WorkspaceID: uuidString(updated.WorkspaceID), AgentID: uuidString(updated.AgentID), SampledAt: timestamp(updated.ContextResetAt),
		}
		if updated.ConversationID.Valid {
			reset.ConversationID = uuidString(updated.ConversationID)
		} else {
			reset.IssueID = uuidString(updated.IssueID)
		}
		h.Notifier.NotifyContextUsage(reset.WorkspaceID, reset)
		h.writeExecutionSession(w, r, updated.ExecutionSession, reset.SampledAt)
	}
}

func (h *Handler) CheckpointCodexThread(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req protocol.CodexThreadRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if h.applyThreadCheckpoint(w, r, taskID, &req, false) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// Apply an undelivered final checkpoint before the terminal CAS. If the
// response or the subsequent CAS fails, both can be replayed idempotently.
func (h *Handler) applyThreadCheckpoint(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, req *protocol.CodexThreadRequest, terminal bool) bool {
	if req == nil {
		return true
	}
	if terminal && req.State != "confirmed" && req.State != "lost" {
		writeError(w, http.StatusBadRequest, "invalid terminal thread state")
		return false
	}
	runtimeID, err := parseUUID(req.RuntimeID)
	if err != nil || req.SessionGeneration <= 0 {
		writeError(w, http.StatusBadRequest, "invalid runtime or generation")
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, req.DispatchedAt)
	if err != nil || at.Nanosecond()%1000 != 0 {
		writeError(w, http.StatusBadRequest, "invalid dispatched_at")
		return false
	}
	if !validThreadID(req.ThreadID) {
		writeError(w, http.StatusBadRequest, "invalid thread_id")
		return false
	}
	switch req.State {
	case "candidate", "submitted", "confirmed", "lost":
	default:
		writeError(w, http.StatusBadRequest, "invalid thread state")
		return false
	}
	err = h.Svc.CheckpointCodexThread(r.Context(), service.CodexCheckpoint{TaskID: taskID, RuntimeID: runtimeID, DispatchedAt: at, Generation: req.SessionGeneration, ThreadID: req.ThreadID, State: req.State, TerminalReplay: terminal})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "task or session not found")
	case errors.Is(err, service.ErrStaleSession):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to checkpoint session")
	default:
		return true
	}
	return false
}

func validThreadID(value string) bool {
	if len(value) == 0 || len(value) > 256 {
		return false
	}
	for _, c := range value {
		valid := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !valid {
			return false
		}
	}
	return true
}
