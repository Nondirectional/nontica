package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"nontica/internal/protocol"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// Workspace endpoints (11-29-workspace-project). A workspace is a human's
// isolation scope: agents, projects and every task / issue live under exactly
// one. It is a namespace, not an auth boundary — the human token stays a
// server-level static value (PRD W2). requireWorkspace is exported so
// cmd/server can mount the {workspace_id} sub-router.

// workspaceCtxKey carries the *db.Workspace resolved by requireWorkspace.
type workspaceCtxKey struct{}

// RequireWorkspace resolves the {workspace_id} path parameter to a workspace
// row and stores it in the request context. A malformed UUID is 400, an
// unknown workspace 404 — the same contract as the other path parameters,
// with no existence leak either way.
func (h *Handler) RequireWorkspace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := chi.URLParam(r, "workspace_id")
		id, err := parseUUID(raw)
		if err != nil {
			// design §2.4: the workspace-scoped router's own 400 wording
			// (pathUUID would name the parameter instead).
			writeError(w, http.StatusBadRequest, "invalid workspace id")
			return
		}
		ws, err := h.DB.GetWorkspace(r.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load workspace")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), workspaceCtxKey{}, ws)))
	})
}

// workspaceFrom returns the workspace requireWorkspace stored in ctx.
func (h *Handler) workspaceFrom(ctx context.Context) (db.Workspace, bool) {
	ws, ok := ctx.Value(workspaceCtxKey{}).(db.Workspace)
	return ws, ok
}

// requireWorkspaceValue is requireWorkspace for handlers that need the row
// before doing any work: a missing value means the route was mounted without
// the middleware, which is a programming error answered as 500.
func (h *Handler) requireWorkspaceValue(w http.ResponseWriter, r *http.Request) (db.Workspace, bool) {
	ws, ok := h.workspaceFrom(r.Context())
	if !ok {
		writeError(w, http.StatusInternalServerError, "workspace context missing")
		return db.Workspace{}, false
	}
	return ws, true
}

type workspaceResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// AutoRunConfig is the raw stored JSON (already server-validated on
	// write); sent as json.RawMessage so it round-trips byte-for-byte.
	AutoRunConfig json.RawMessage `json:"auto_run_config"`
	// ToolModel is the workspace's utility model selector (`provider/id`) for
	// automatic conversation titles (12-11 D1). Omitted when unconfigured, so
	// an older desktop reads exactly what it read before.
	ToolModel      string `json:"tool_model,omitempty"`
	CodexToolModel string `json:"codex_tool_model,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// toolModelMax bounds a stored pi model selector; long enough for real
// `provider/id` pairs, short enough to stay a column value.
const toolModelMax = 200

// validateToolModel normalises and checks a `provider/id` selector (12-11
// §3.1). "" means "clear the column" and is always allowed. The id may
// itself contain '/', so only the FIRST separator is structural.
func validateToolModel(raw string) (string, error) {
	model := strings.TrimSpace(raw)
	if model == "" {
		return "", nil
	}
	if utf8.RuneCountInString(model) > toolModelMax {
		return "", fmt.Errorf("tool_model must be at most %d characters", toolModelMax)
	}
	if strings.ContainsAny(model, " \t\r\n") {
		return "", errors.New("tool_model must not contain whitespace")
	}
	for _, r := range model {
		// The value reaches `pi --model` as an argv element: control characters
		// have no business in a model selector.
		if r < 0x20 || r == 0x7f {
			return "", errors.New("tool_model must not contain control characters")
		}
	}
	provider, id, ok := strings.Cut(model, "/")
	if !ok || provider == "" || id == "" {
		return "", errors.New("tool_model must be provider/id")
	}
	return model, nil
}

func newWorkspaceResponse(ws db.Workspace) workspaceResponse {
	cfg := json.RawMessage(ws.AutoRunConfig)
	if len(cfg) == 0 {
		cfg = json.RawMessage("{}")
	}
	toolModel := ""
	if ws.ToolModel.Valid {
		toolModel = ws.ToolModel.String
	}
	return workspaceResponse{
		ID:             uuidString(ws.ID),
		Name:           ws.Name,
		AutoRunConfig:  cfg,
		ToolModel:      toolModel,
		CodexToolModel: ws.CodexToolModel.String,
		CreatedAt:      timestamp(ws.CreatedAt),
		UpdatedAt:      timestamp(ws.UpdatedAt),
	}
}

// ListWorkspaces handles GET /api/workspaces. No pagination (MVP): the
// workspace count stays small and the desktop switcher wants every row.
func (h *Handler) ListWorkspaces(w http.ResponseWriter, r *http.Request) {
	workspaces, err := h.DB.ListWorkspaces(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list workspaces")
		return
	}
	out := make([]workspaceResponse, 0, len(workspaces))
	for _, ws := range workspaces {
		out = append(out, newWorkspaceResponse(ws))
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": out})
}

type createWorkspaceRequest struct {
	Name string `json:"name"`
}

// CreateWorkspace handles POST /api/workspaces. Name is trimmed and must not
// be empty; a duplicate name is 409 (the UNIQUE (name) constraint is part of
// the API contract, design §2.4).
func (h *Handler) CreateWorkspace(w http.ResponseWriter, r *http.Request) {
	var req createWorkspaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	ws, err := h.DB.CreateWorkspace(r.Context(), name)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "workspace name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create workspace")
		return
	}
	h.Notifier.NotifyWorkspaceUpserted(newWorkspaceResponse(ws))
	writeJSON(w, http.StatusCreated, newWorkspaceResponse(ws))
}

// GetWorkspaceHandler handles GET /api/workspaces/{workspace_id}.
func (h *Handler) GetWorkspaceHandler(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, newWorkspaceResponse(ws))
}

type updateWorkspaceRequest struct {
	// Name is a pointer: nil leaves the column alone, a value (trimmed,
	// non-empty) renames the workspace.
	Name *string `json:"name"`
	// AutoRunConfig is present-or-absent: when the key appears the whole
	// stored JSON is replaced by the (validated) value; when absent the
	// column is left alone. Design §2 — whole replace, no merge.
	AutoRunConfig *json.RawMessage `json:"auto_run_config"`
	// ToolModel is present-or-absent too: an absent key AND an explicit null
	// (both decode to nil) keep the column, "" clears it (NULL), anything else
	// must be a `provider/id` selector (12-11 §3.1). Same three-state rule as
	// agent runtime_id; document it rather than "fixing" null to clear.
	ToolModel      *string `json:"tool_model"`
	CodexToolModel *string `json:"codex_tool_model"`
}

// UpdateWorkspace handles PATCH /api/workspaces/{workspace_id}.
func (h *Handler) UpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req updateWorkspaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	params := db.UpdateWorkspaceParams{ID: ws.ID}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name must not be empty")
			return
		}
		params.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.AutoRunConfig != nil {
		cfg, err := validateAutoRunConfig([]byte(*req.AutoRunConfig))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		stored, err := json.Marshal(cfg)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to update workspace")
			return
		}
		params.SetAutoRunConfig = true
		params.AutoRunConfig = stored
	}
	if req.ToolModel != nil {
		model, err := validateToolModel(*req.ToolModel)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// nullableText: "" raises ClearToolModel, a value fills ToolModel, and
		// an absent key never reaches this branch. Both flags may be set in one
		// body — this branch must keep walking, never return (database-
		// guidelines §Partial update, second shape of the bug).
		params.ToolModel = nullableText(model, &params.ClearToolModel)
	}

	if req.CodexToolModel != nil {
		model := strings.TrimSpace(*req.CodexToolModel)
		if utf8.RuneCountInString(model) > toolModelMax || strings.IndexFunc(model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			writeError(w, http.StatusBadRequest, "invalid codex_tool_model")
			return
		}
		if !h.allowSelection(w, r.Context(), h.DB, protocol.ProviderCodex, pgtype.UUID{}, model, "") {
			return
		}
		params.CodexToolModel = nullableText(model, &params.ClearCodexToolModel)
	}
	updated, err := h.DB.UpdateWorkspace(r.Context(), params)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "workspace name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update workspace")
		return
	}
	h.Notifier.NotifyWorkspaceUpserted(newWorkspaceResponse(updated))
	writeJSON(w, http.StatusOK, newWorkspaceResponse(updated))
}

// DeleteWorkspace handles DELETE /api/workspaces/{workspace_id}. Active
// (queued / dispatched / running) tasks refuse the delete with 409 — the
// cascade would kill them mid-flight. Otherwise one transaction locks the row
// (so a concurrent task insert blocks until the delete commits), re-checks
// the active count, and deletes; the FK ON DELETE CASCADE removes every
// project / agent / task / issue / message / supplement underneath.
func (h *Handler) DeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}

	tx, err := h.Svc.Pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete workspace")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	q := db.New(tx)

	if _, err := q.GetWorkspaceForUpdate(r.Context(), ws.ID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Deleted between the middleware read and the transaction.
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete workspace")
		return
	}
	active, err2 := q.CountActiveTasksByWorkspace(r.Context(), ws.ID)
	if err2 != nil {
		writeError(w, http.StatusInternalServerError, "failed to count active tasks")
		return
	}
	if active > 0 {
		writeError(w, http.StatusConflict, "workspace has active tasks")
		return
	}
	if err := q.DeleteWorkspace(r.Context(), ws.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete workspace")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete workspace")
		return
	}
	h.Notifier.NotifyWorkspaceDeleted(uuidString(ws.ID))
	w.WriteHeader(http.StatusNoContent)
}
