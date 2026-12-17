package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// The path is an opaque identifier in the daemon's filesystem. Never open or
// resolve it on the server. The executing process verifies it against skills/list.
func validSkillEntry(c protocol.CommandInfo) bool {
	return c.Source == "skill" && c.Origin == "codex" && strings.TrimSpace(c.Name) != "" &&
		strings.TrimSpace(c.Path) != "" && !strings.ContainsAny(c.Name+c.Path, "\x00\r\n")
}

// attachCodexSkill runs inside the input transaction, after the session trigger
// resolved the owner. A failure rolls back the message/comment and the task.
func (h *Handler) attachCodexSkill(w http.ResponseWriter, ctx context.Context, q *db.Queries, task *db.Task, skill *protocol.CodexSkill) bool {
	if skill == nil {
		return true
	}
	if task == nil || task.Provider != protocol.ProviderCodex || task.Source == taskSourceAuto {
		writeError(w, 400, "skill requires a manual Codex run")
		return false
	}
	id, err := parseUUID(skill.RuntimeID)
	if err != nil || skill.RuntimeID != uuidString(id) || (task.TargetRuntimeID.Valid && id != task.TargetRuntimeID) {
		writeError(w, 400, "skill runtime does not match session")
		return false
	}
	row, err := q.ListLatestRuntimeCommands(ctx, db.ListLatestRuntimeCommandsParams{
		AgentID: task.AgentID, RuntimeID: id, ProjectID: task.ProjectID, Provider: task.Provider,
		Cwd: pgtype.Text{String: task.Cwd, Valid: true},
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "failed to validate skill")
		return false
	}
	if err != nil || !slices.ContainsFunc(decodeRuntimeCommands(row.Commands), func(c protocol.CommandInfo) bool {
		return validSkillEntry(c) && c.Name == skill.Name && c.Path == skill.Path
	}) {
		writeError(w, 409, "skill unavailable; refresh the catalog")
		return false
	}
	if !h.allowSelection(w, ctx, q, task.Provider, id, task.Model.String, task.ThinkingLevel.String) {
		return false
	}
	data, err := json.Marshal(skill)
	if err == nil {
		*task, err = q.AttachCodexSkill(ctx, db.AttachCodexSkillParams{ID: task.ID, RuntimeID: id, CodexSkill: data})
	}
	if err != nil {
		writeError(w, 500, "failed to attach skill")
		return false
	}
	return true
}
