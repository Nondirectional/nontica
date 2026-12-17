package handler

import (
	"errors"
	"net/http"
	"strings"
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
}

// The public status never includes a local path or a Codex thread identifier.
func (h *Handler) writeExecutionSession(w http.ResponseWriter, r *http.Request, s db.ExecutionSession) {
	out := executionSessionResponse{Provider: s.Provider, AgentID: uuidString(s.AgentID), Generation: s.Generation,
		RuntimeID: uuidPtr(s.RuntimeID), BoundRuntimeID: uuidPtr(s.BoundRuntimeID), Model: textPtr(s.Model),
		ThinkingLevel: textPtr(s.ThinkingLevel), State: s.ThreadState}
	target := s.RuntimeID
	if !target.Valid {
		target = s.BoundRuntimeID
	}
	if s.ThreadState == "lost" {
		out.BlockedReason = "session_unrecoverable"
	} else if target.Valid {
		rt, err := h.DB.GetAgentRuntime(r.Context(), target)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 500, "failed to load session runtime")
			return
		}
		if err != nil || rt.Status != "online" || !rt.LastSeenAt.Valid || time.Since(rt.LastSeenAt.Time).Seconds() > h.Cfg.RuntimeStaleSeconds {
			out.BlockedReason = "bound_runtime_offline"
			if s.RuntimeID.Valid {
				out.BlockedReason = "original_runtime_offline"
			}
		} else if rt.Provider != s.Provider {
			out.BlockedReason = "runtime_provider_mismatch"
		} else if s.Provider == protocol.ProviderCodex {
			effective, modelErr := h.DB.GetNextSessionModel(r.Context(), db.GetNextSessionModelParams{ExecutionSessionID: s.ID, SessionGeneration: s.Generation})
			if errors.Is(modelErr, pgx.ErrNoRows) {
				effective = s.Model
			} else if modelErr != nil {
				writeError(w, 500, "failed to load queued model")
				return
			}
			out.BlockedReason = "model_unavailable"
			for _, model := range decodeRuntimeModels(rt.Models) {
				if strings.TrimSpace(model.ID) != "" && (!effective.Valid || model.ID == effective.String) {
					out.BlockedReason = ""
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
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
		h.writeExecutionSession(w, r, s)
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
		h.writeExecutionSession(w, r, updated)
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
