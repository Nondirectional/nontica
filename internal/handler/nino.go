package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// Nino is the workspace agent: every task without an explicit agent_id and
// without a project default resolves to it. Identity is the system_key
// column scoped to the workspace ((workspace_id, system_key) is unique since
// migration 008 — one Nino per workspace, PRD R16), never the display name.
const (
	NinoSystemKey = "nino"
	NinoName      = "Nino"
	// NinoInstruction is the default instruction; the user may edit it later
	// (PATCH instruction is allowed on Nino).
	NinoInstruction = "你是 Nino，这个工作区的默认智能体。用户没有指定 agent 的任务都会交给你。\n" +
		"- 用简体中文回复。\n" +
		"- 优先遵守任务目录里的 AGENTS.md / 项目约定。\n" +
		"- 遇到需求不明确时先提问，不要猜。"
)

// ensureNino returns the workspace's Nino, creating it from the server
// constants when missing. created reports whether this call inserted the row.
// The lazy path never broadcasts (design: only the bootstrap endpoint does).
func (h *Handler) ensureNino(ctx context.Context, workspaceID pgtype.UUID) (db.Agent, bool, error) {
	existing, err := h.DB.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{
		WorkspaceID: workspaceID,
		SystemKey:   pgtype.Text{String: NinoSystemKey, Valid: true},
	})
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.Agent{}, false, err
	}
	params := db.CreateAgentParams{
		WorkspaceID:        workspaceID,
		SystemKey:          pgtype.Text{String: NinoSystemKey, Valid: true},
		Name:               NinoName,
		Provider:           "pi",
		MaxConcurrentTasks: 1,
		Instruction:        pgtype.Text{String: NinoInstruction, Valid: true},
		// ProjectID stays the zero pgtype.UUID (NULL): the workspace agent
		// is never bound to a project (12-08, PRD R1.3).
	}
	setFixedAgentMCP(&params)
	agent, err := h.DB.CreateAgent(ctx, params)
	if err != nil {
		// Two clients bootstrapping at once: the partial unique index made
		// the loser's INSERT fail; return the winner's row.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			winner, readErr := h.DB.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{
				WorkspaceID: workspaceID,
				SystemKey:   pgtype.Text{String: NinoSystemKey, Valid: true},
			})
			if readErr != nil {
				return db.Agent{}, false, readErr
			}
			return winner, false, nil
		}
		return db.Agent{}, false, err
	}
	return agent, true, nil
}

// BootstrapNino is the workspace-scoped idempotent bootstrap
// (POST /api/workspaces/{workspace_id}/agents/nino): 200 with the existing
// row, or 201 after creating it. ui:agent is broadcast only when a row was
// created.
func (h *Handler) BootstrapNino(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	agent, created, err := h.ensureNino(r.Context(), ws.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create workspace agent")
		return
	}
	if created {
		h.Notifier.NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(agent))
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, newAgentResponse(agent))
}
