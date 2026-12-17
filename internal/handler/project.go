package handler

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Project endpoints (11-29-workspace-project). A project is a workspace-scoped
// code directory; task / issue rows derive their cwd from project.root_path.
// root_path existence is deliberately NOT checked here (PRD W6): the server
// may be far from the directory, the daemon fails the task with a precise
// error when the path is missing on the runtime.

type projectResponse struct {
	ID             string                `json:"id"`
	WorkspaceID    string                `json:"workspace_id"`
	Name           string                `json:"name"`
	RootPath       string                `json:"root_path"`
	DefaultAgentID *string               `json:"default_agent_id,omitempty"`
	Instruction    string                `json:"instruction"`
	ContextFiles   []taskContextFileView `json:"context_files,omitempty"`
	CreatedAt      string                `json:"created_at"`
	UpdatedAt      string                `json:"updated_at"`
}

func newProjectResponse(p db.Project) projectResponse {
	return projectResponse{
		ID:             uuidString(p.ID),
		WorkspaceID:    uuidString(p.WorkspaceID),
		Name:           p.Name,
		RootPath:       p.RootPath,
		DefaultAgentID: uuidPtr(p.DefaultAgentID),
		Instruction:    p.Instruction,
		// decodeContextFiles returns nil for an empty column, so a project
		// without files omits the key entirely — same as task / issue rows.
		ContextFiles: contextFileViews(decodeContextFiles(p.ContextFiles)),
		CreatedAt:    timestamp(p.CreatedAt),
		UpdatedAt:    timestamp(p.UpdatedAt),
	}
}

// validateRootPath normalises a project root path without touching the
// filesystem: non-empty, absolute, cleaned, no trailing slash ("/" is kept —
// it is already the root).
func validateRootPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("root_path is required")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("root_path must be an absolute path")
	}
	p = filepath.Clean(p)
	if len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimRight(p, "/")
	}
	return p, nil
}

// projectConstraintRootPath is the unique constraint (workspace_id, root_path)
// created by migration 008; 23505 with this name maps to 409, design §2.4.
const projectConstraintRootPath = "project_workspace_id_root_path_key"

func isDuplicateRootPath(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == projectConstraintRootPath
}

type createProjectRequest struct {
	Name string `json:"name"`
	// RootPath is validated (absolute, normalised) but never stat'ed: the
	// directory may legitimately not exist yet (PRD W6).
	RootPath       string                     `json:"root_path"`
	DefaultAgentID string                     `json:"default_agent_id"`
	Instruction    string                     `json:"instruction"`
	ContextFiles   []protocol.TaskContextFile `json:"context_files"`
}

// ListProjects handles GET /api/workspaces/{workspace_id}/projects.
func (h *Handler) ListProjects(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	projects, err := h.DB.ListProjects(r.Context(), ws.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}
	out := make([]projectResponse, 0, len(projects))
	for _, p := range projects {
		out = append(out, newProjectResponse(p))
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": out})
}

// CreateProject handles POST /api/workspaces/{workspace_id}/projects.
func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req createProjectRequest
	if !decodeJSONLimit(w, r, &req, maxCreateTaskBodyBytes) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	rootPath, err := validateRootPath(req.RootPath)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	files, _, err := validateContextFiles(req.ContextFiles)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	params := db.CreateProjectParams{
		WorkspaceID:  ws.ID,
		Name:         name,
		RootPath:     rootPath,
		Instruction:  req.Instruction,
		ContextFiles: nonNilJSONB(encodeContextFiles(files)),
	}
	if req.DefaultAgentID != "" {
		agentID, ok := h.workspaceAgentID(w, r, ws.ID, req.DefaultAgentID)
		if !ok {
			return
		}
		params.DefaultAgentID = agentID
	}

	project, err := workspaceWrite(h, r.Context(), func(q *db.Queries) (db.Project, error) { return q.CreateProject(r.Context(), params) })
	if err != nil {
		if isDuplicateRootPath(err) {
			writeError(w, http.StatusConflict, "project root_path already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create project")
		return
	}
	h.Notifier.NotifyProjectUpserted(newProjectResponse(project))
	writeJSON(w, http.StatusCreated, newProjectResponse(project))
}

// GetProjectHandler handles GET /api/workspaces/{workspace_id}/projects/{id}.
// A project from another workspace is 404, indistinguishable from a missing
// one (no existence leak).
func (h *Handler) GetProjectHandler(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	project, ok := h.loadProjectInWorkspace(w, r, ws, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, newProjectResponse(project))
}

// loadProjectInWorkspace loads a project row scoped to the workspace: a UUID
// that exists under another workspace is 404 project not found (design §2.4,
// no leak). The handler writes the response itself when ok is false.
func (h *Handler) loadProjectInWorkspace(w http.ResponseWriter, r *http.Request, ws db.Workspace, id pgtype.UUID) (db.Project, bool) {
	project, err := h.DB.GetProject(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return db.Project{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return db.Project{}, false
	}
	if project.WorkspaceID != ws.ID {
		writeError(w, http.StatusNotFound, "project not found")
		return db.Project{}, false
	}
	return project, true
}

type updateProjectRequest struct {
	// All pointers: nil leaves the column alone. RootPath keeps the same
	// validation as create. DefaultAgentID "" clears (UnsetDefaultAgent).
	Name           *string `json:"name"`
	RootPath       *string `json:"root_path"`
	DefaultAgentID *string `json:"default_agent_id"`
	// Instruction: nil unchanged, a value (even "") replaces — '' is the
	// normalised "no instruction", so COALESCE alone is enough.
	Instruction *string `json:"instruction"`
	// ContextFiles replaces the whole list when the key is present ([] clears),
	// following the agent skills pattern.
	ContextFiles *[]protocol.TaskContextFile `json:"context_files"`
}

// UpdateProject handles PATCH /api/workspaces/{workspace_id}/projects/{id}.
func (h *Handler) UpdateProject(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.loadProjectInWorkspace(w, r, ws, id); !ok {
		return
	}
	var req updateProjectRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	params := db.UpdateProjectParams{ID: id}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name must not be empty")
			return
		}
		params.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.RootPath != nil {
		rootPath, err := validateRootPath(*req.RootPath)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.RootPath = pgtype.Text{String: rootPath, Valid: true}
	}
	if req.DefaultAgentID != nil {
		raw := strings.TrimSpace(*req.DefaultAgentID)
		if raw == "" {
			params.ClearDefaultAgent = true
		} else {
			agentID, ok := h.workspaceAgentID(w, r, ws.ID, raw)
			if !ok {
				return
			}
			params.DefaultAgentID = agentID
		}
	}
	if req.Instruction != nil {
		params.Instruction = pgtype.Text{String: *req.Instruction, Valid: true}
	}
	if req.ContextFiles != nil {
		files, _, err := validateContextFiles(*req.ContextFiles)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.SetContextFiles = true
		params.ContextFiles = nonNilJSONB(encodeContextFiles(files))
	}

	project, err := workspaceWrite(h, r.Context(), func(q *db.Queries) (db.Project, error) { return q.UpdateProject(r.Context(), params) })
	if err != nil {
		if isDuplicateRootPath(err) {
			writeError(w, http.StatusConflict, "project root_path already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update project")
		return
	}
	h.Notifier.NotifyProjectUpserted(newProjectResponse(project))
	writeJSON(w, http.StatusOK, newProjectResponse(project))
}

// DeleteProject handles DELETE /api/workspaces/{workspace_id}/projects/{id}.
// Same guarded-cascade shape as DeleteWorkspace: 409 while non-terminal tasks
// exist, then one transaction (lock row, re-check, delete; FK cascade removes
// the project's tasks / issues and their messages / supplements).
func (h *Handler) DeleteProject(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := h.loadProjectInWorkspace(w, r, ws, id); !ok {
		return
	}

	tx, err := h.Svc.Pool.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	q := db.New(tx)

	if _, err2 := q.GetProjectForUpdate(r.Context(), id); err2 != nil {
		if errors.Is(err2, pgx.ErrNoRows) {
			// Deleted between the middleware read and the transaction.
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	// Read the bound agents BEFORE the delete: the FK ON DELETE SET NULL
	// empties project_id during the DELETE, so afterwards they are
	// unfindable. The re-broadcast after commit is what makes the DB-side
	// silent NULL visible to UI stores (12-08, design §3.5).
	bound, err := q.ListAgentsByProject(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	active, err := q.CountActiveTasksByProject(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count active tasks")
		return
	}
	if active > 0 {
		writeError(w, http.StatusConflict, "project has active tasks")
		return
	}
	if err := q.DeleteProject(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	if err := commitWorkspaceWrite(r.Context(), tx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	// Re-broadcast the freshly unbound agents (ProjectID zeroed in the
	// frame — pushing the pre-delete view would write the stale binding
	// back into UI stores) BEFORE ui:project_deleted: the store updates the
	// agent rows while the project name still resolves, then the project
	// disappears — the final state is correct in one order only.
	for _, a := range bound {
		a.ProjectID = pgtype.UUID{}
		h.Notifier.NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(a))
	}
	h.Notifier.NotifyProjectDeleted(uuidString(id), uuidString(ws.ID))
	w.WriteHeader(http.StatusNoContent)
}

// workspaceAgentID validates an agent reference that must live in the given
// workspace (400 otherwise — the caller offered a cross-workspace agent, not
// a missing one, design §2.4).
func (h *Handler) workspaceAgentID(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, rawID string) (pgtype.UUID, bool) {
	id, err := parseUUID(rawID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
		return pgtype.UUID{}, false
	}
	_, err = h.DB.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusBadRequest, "default agent belongs to another workspace")
		return pgtype.UUID{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return pgtype.UUID{}, false
	}
	return id, true
}
