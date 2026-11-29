package handler

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// DeleteAgent removes an agent configuration. Two refusals keep the task
// table coherent, because task.agent_id carries no foreign key:
//
//   - the workspace agent (system_key set, currently 'nino') is what
//     resolveAgent auto-creates for tasks without an agent_id; deleting it
//     would just resurrect it on the next request, so it is refused outright;
//   - an agent with queued / dispatched / running tasks cannot be deleted:
//     ClaimNextTask's EXISTS requires the agent row, so those tasks would sit
//     queued forever, neither claimed nor failed. Cancel them first.
//
// Historical (terminal) tasks keep their agent_id; the UI no longer resolves
// agent names for old tasks, so nothing dangles visually either.
func (h *Handler) DeleteAgent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	agent, err := h.DB.GetAgent(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return
	}
	if agent.SystemKey.Valid {
		writeError(w, http.StatusConflict, "workspace agent cannot be deleted")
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
	if err := h.DB.DeleteAgent(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete agent")
		return
	}
	h.Notifier.NotifyAgentDeleted(uuidString(agent.ID))
	w.WriteHeader(http.StatusNoContent)
}
