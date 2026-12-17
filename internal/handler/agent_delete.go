package handler

import (
	"fmt"
	"net/http"

	db "nontica/pkg/db/generated"
)

// DeleteAgent removes an agent configuration. Three refusals keep the task
// table coherent, because task.agent_id carries no foreign key:
//
//   - the workspace agent (system_key set, currently 'nino') is what
//     resolveAgentForTask auto-creates for tasks without an agent_id; deleting
//     it would just resurrect it on the next request, so it is refused outright;
//   - an agent with queued / dispatched / running tasks cannot be deleted:
//     ClaimNextTask's EXISTS requires the agent row, so those tasks would sit
//     queued forever, neither claimed nor failed. Cancel them first.
//
// Historical (terminal) tasks keep their agent_id; the UI no longer resolves
// agent names for old tasks, so nothing dangles visually either.
//
// The delete runs in one transaction that first clears every project in the
// same workspace pointing at the agent as default_agent_id (design §3.3) —
// project.default_agent_id has no FK either, and a surviving reference would
// make new tasks fall back to Nino through the missing-agent path forever.
func (h *Handler) DeleteAgent(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	agent, ok := h.loadAgentInWorkspace(w, r, ws.ID, id)
	if !ok {
		return
	}
	if agent.SystemKey.Valid {
		writeError(w, http.StatusConflict, "workspace agent cannot be deleted")
		return
	}
	convs, err := h.DB.CountActiveConversationsByAgent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count conversations")
		return
	}
	if convs > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("agent has %d conversation(s); archive them first", convs))
		return
	}
	active, err := h.DB.CountActiveTasksByAgent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count active tasks")
		return
	}
	if active > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("agent has %d active task(s); cancel or wait for them first", active))
		return
	}

	tx, err := h.Svc.Pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete agent")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	q := db.New(tx)
	if _, err := q.ClearDefaultAgent(r.Context(), db.ClearDefaultAgentParams{
		AgentID:     id,
		WorkspaceID: ws.ID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete agent")
		return
	}
	if err := q.DeleteAgent(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete agent")
		return
	}
	if err := commitWorkspaceWrite(r.Context(), tx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete agent")
		return
	}
	h.Notifier.NotifyAgentDeleted(uuidString(ws.ID), uuidString(agent.ID))
	w.WriteHeader(http.StatusNoContent)
}
