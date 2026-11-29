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

// Nino is the workspace agent: every task without an explicit agent_id
// resolves to it. Identity is the system_key column (mirrors multica's
// mika), never the display name.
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

// ensureNino returns the workspace agent, creating it from the server
// constants when missing. created reports whether this call inserted the row.
func (h *Handler) ensureNino(ctx context.Context) (db.Agent, bool, error) {
	ninoKey := pgtype.Text{String: NinoSystemKey, Valid: true}
	existing, err := h.DB.GetAgentBySystemKey(ctx, ninoKey)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.Agent{}, false, err
	}
	agent, err := h.DB.CreateAgent(ctx, db.CreateAgentParams{
		SystemKey:          ninoKey,
		Name:               NinoName,
		Provider:           "pi",
		MaxConcurrentTasks: 1,
		Instruction:        pgtype.Text{String: NinoInstruction, Valid: true},
	})
	if err != nil {
		// Two clients bootstrapping at once: the partial unique index made
		// the loser's INSERT fail; return the winner's row.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			winner, readErr := h.DB.GetAgentBySystemKey(ctx, ninoKey)
			if readErr != nil {
				return db.Agent{}, false, readErr
			}
			return winner, false, nil
		}
		return db.Agent{}, false, err
	}
	return agent, true, nil
}

// BootstrapNino is idempotent: 200 with the existing row, or 201 after
// creating it. ui:agent is broadcast only when a row was created.
func (h *Handler) BootstrapNino(w http.ResponseWriter, r *http.Request) {
	agent, created, err := h.ensureNino(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create workspace agent")
		return
	}
	if created {
		h.Notifier.NotifyAgentUpserted(newAgentResponse(agent))
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, newAgentResponse(agent))
}
