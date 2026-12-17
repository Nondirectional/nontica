package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

type createAgentRequest struct {
	Name string `json:"name"`
	// Provider selects the execution engine. Old requests omit it and keep
	// the historical Pi meaning; an ordinary agent cannot change it later.
	Provider           string `json:"provider"`
	Model              string `json:"model"`
	ThinkingLevel      string `json:"thinking_level"`
	RuntimeID          string `json:"runtime_id"`
	MaxConcurrentTasks int    `json:"max_concurrent_tasks"`
	Instruction        string `json:"instruction"`
	// Skills lists skill directories or SKILL.md files (absolute paths on the
	// runtime). Empty means none; the agent still gets pi's auto-discovered
	// user and repo skills.
	Skills []string `json:"skills"`
	// FollowupSuggestions is the per-agent opt-in switch for follow-up question
	// suggestions after each completed chat turn. Off by default: every
	// completed conversation turn then costs one extra model call.
	FollowupSuggestions bool `json:"followup_suggestions"`
	// ProjectID is the agent's optional project binding (12-08): empty
	// (absent, null or "") creates a workspace-level agent; a non-empty
	// value must be a project of this workspace (400 otherwise, no leak).
	ProjectID string `json:"project_id"`
}

// CreateAgent creates a reusable agent configuration. The agent joins the
// workspace named by the route (PRD W3: agent.workspace_id NOT NULL).
func (h *Handler) CreateAgent(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req createAgentRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.MaxConcurrentTasks < 0 {
		writeError(w, http.StatusBadRequest, "max_concurrent_tasks must not be negative")
		return
	}
	provider := req.Provider
	if provider == "" {
		provider = protocol.ProviderPi
	}
	if !protocol.ValidProvider(provider) {
		writeError(w, http.StatusBadRequest, "unknown provider: "+provider)
		return
	}
	if skillsErr := validateAgentSkills(req.Skills); skillsErr != nil {
		writeError(w, http.StatusBadRequest, skillsErr.Error())
		return
	}
	maxConcurrent := int32(req.MaxConcurrentTasks)
	if maxConcurrent == 0 {
		maxConcurrent = 1
	}

	params := db.CreateAgentParams{
		WorkspaceID:         ws.ID,
		FollowupSuggestions: req.FollowupSuggestions,
		Name:                name,
		Provider:            provider,
		Model:               pgtype.Text{String: req.Model, Valid: req.Model != ""},
		ThinkingLevel:       pgtype.Text{String: req.ThinkingLevel, Valid: req.ThinkingLevel != ""},
		MaxConcurrentTasks:  maxConcurrent,
		Instruction:         pgtype.Text{String: req.Instruction, Valid: req.Instruction != ""},
		Skills:              encodeAgentSkills(req.Skills),
	}
	setFixedAgentMCP(&params)
	if req.RuntimeID != "" {
		runtimeID, uuidErr := parseUUID(req.RuntimeID)
		if uuidErr != nil {
			writeError(w, http.StatusBadRequest, "runtime_id must be a UUID")
			return
		}
		runtime, loadErr := h.DB.GetAgentRuntime(r.Context(), runtimeID)
		if loadErr != nil {
			if errors.Is(loadErr, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "runtime not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
		if runtime.Provider != provider {
			writeError(w, http.StatusBadRequest, "runtime belongs to another provider")
			return
		}
		if modelErr := validateAgentModel(runtime, req.Model); modelErr != nil {
			writeError(w, http.StatusBadRequest, modelErr.Error())
			return
		}
		params.RuntimeID = runtimeID
	}
	if req.ProjectID != "" {
		params.ProjectID, ok = h.projectIDInWorkspace(w, r, h.DB, ws.ID, req.ProjectID)
		if !ok {
			return
		}
	}

	agent, err := workspaceWrite(h, r.Context(), func(q *db.Queries) (db.Agent, error) { return q.CreateAgent(r.Context(), params) })
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create agent")
		return
	}
	h.Notifier.NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(agent))
	writeJSON(w, http.StatusCreated, newAgentResponse(agent))
}

type updateAgentRequest struct {
	// All fields are pointers: nil means "leave unchanged"; a non-nil value
	// updates the column, with the empty string clearing it.
	Name *string `json:"name"`
	// Provider is read only to reject changes. An ordinary agent's execution
	// engine is fixed at creation; Nino switching is a later stage.
	Provider           *string `json:"provider"`
	Model              *string `json:"model"`
	ThinkingLevel      *string `json:"thinking_level"`
	RuntimeID          *string `json:"runtime_id"`
	MaxConcurrentTasks *int32  `json:"max_concurrent_tasks"`
	Instruction        *string `json:"instruction"`
	// Skills replaces the whole list when present. nil = unchanged.
	Skills *[]string `json:"skills"`
	// FollowupSuggestions flips the switch when present.
	FollowupSuggestions *bool `json:"followup_suggestions"`
	// ProjectID follows the three-state rule: nil (key absent) leaves the
	// binding alone, "" unbinds (UnsetProject), a non-empty value rebinds
	// and is existence-checked by the caller.
	ProjectID *string `json:"project_id"`
}

// updateAgentParams turns a PATCH body into sqlc params. A nil request field
// leaves the column alone. A non-nil field is either a value to set or, when
// it is the empty string, one of the clear_* / unset_runtime flags: the
// query's COALESCE chain cannot tell "absent" from "explicitly NULL", so the
// flags exist for exactly that distinction. The runtime existence check is the
// caller's job.
func updateAgentParams(req updateAgentRequest) (db.UpdateAgentParams, error) {
	params := db.UpdateAgentParams{} // zero values = leave everything unchanged
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return db.UpdateAgentParams{}, errors.New("name must not be empty")
		}
		params.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.Model != nil {
		params.Model = nullableText(*req.Model, &params.ClearModel)
	}
	if req.ThinkingLevel != nil {
		params.ThinkingLevel = nullableText(*req.ThinkingLevel, &params.ClearThinkingLevel)
	}
	if req.Instruction != nil {
		params.Instruction = nullableText(*req.Instruction, &params.ClearInstruction)
	}
	if req.MaxConcurrentTasks != nil {
		if *req.MaxConcurrentTasks < 1 {
			return db.UpdateAgentParams{}, errors.New("max_concurrent_tasks must be at least 1")
		}
		params.MaxConcurrentTasks = pgtype.Int4{Int32: *req.MaxConcurrentTasks, Valid: true}
	}
	// Skills is a JSONB column: presence of the key replaces the whole value,
	// so the update query can set it directly (no clear flag needed).
	if req.Skills != nil {
		if err := validateAgentSkills(*req.Skills); err != nil {
			return db.UpdateAgentParams{}, err
		}
		params.Skills = encodeAgentSkills(*req.Skills)
		params.SetSkills = true
	}
	if req.FollowupSuggestions != nil {
		params.FollowupSuggestions = pgtype.Bool{Bool: *req.FollowupSuggestions, Valid: true}
	}
	// runtime_id is resolved by the caller: the empty string unbinds, a real
	// id must be checked against the DB first. Neither branch returns early:
	// the flags below it must still be collected from the same body.
	if req.RuntimeID != nil {
		if *req.RuntimeID == "" {
			params.UnsetRuntime = true
		} else {
			runtimeID, err := parseUUID(*req.RuntimeID)
			if err != nil {
				return db.UpdateAgentParams{}, errors.New("runtime_id must be a UUID")
			}
			params.RuntimeID = runtimeID
		}
	}
	// project_id mirrors runtime_id: "" unbinds (the COALESCE chain in the
	// query cannot express NULL without the flag), a real id is existence-
	// checked by the caller before the update. JSON null decodes to a nil
	// pointer and therefore means "key absent" (unchanged), not "unbind".
	if req.ProjectID != nil {
		if *req.ProjectID == "" {
			params.UnsetProject = true
		} else {
			projectID, err := parseUUID(*req.ProjectID)
			if err != nil {
				return db.UpdateAgentParams{}, errors.New("project_id must be a UUID")
			}
			params.ProjectID = projectID
		}
	}
	return params, nil
}

// validateAgentModel checks one model with the selector accepted by the
// runtime's engine. An absent model list (old daemon / failed probe) stays
// permissive.
func validateAgentModel(runtime db.AgentRuntime, model string) error {
	models := decodeRuntimeModels(runtime.Models)
	if model == "" || len(models) == 0 {
		return nil
	}
	for _, m := range models {
		if m.SelectorFor(runtime.Provider) == model {
			return nil
		}
	}
	return errors.New("model must be one of the runtime's available models")
}

// nullableText maps a PATCH string to a nullable column: the empty string
// raises the clear flag instead of writing an empty value, so the column ends
// up NULL rather than ”.
func nullableText(s string, clear *bool) pgtype.Text {
	if s == "" {
		*clear = true
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

// loadAgentInWorkspace loads one agent scoped to the workspace: a UUID that
// exists under another workspace is 404 (no existence leak). The handler
// writes the response itself when ok is false.
func (h *Handler) loadAgentInWorkspace(w http.ResponseWriter, r *http.Request, workspaceID, id pgtype.UUID) (db.Agent, bool) {
	agent, err := h.DB.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "agent not found")
		return db.Agent{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return db.Agent{}, false
	}
	return agent, true
}

// projectIDInWorkspace validates a project_id offered for an agent binding
// (12-08): "" means "no binding" (invalid UUID, valid = true); a malformed
// UUID is 400; a UUID that is missing or lives in another workspace is 400
// "project not found" — like runtime_id, no existence leak (design §3.1).
// The handler writes the response itself when ok is false.
func (h *Handler) projectIDInWorkspace(w http.ResponseWriter, r *http.Request, q *db.Queries, workspaceID pgtype.UUID, raw string) (pgtype.UUID, bool) {
	if raw == "" {
		return pgtype.UUID{}, true
	}
	id, err := parseUUID(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "project_id must be a UUID")
		return pgtype.UUID{}, false
	}
	_, err = q.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID:          id,
		WorkspaceID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusBadRequest, "project not found")
		return pgtype.UUID{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return pgtype.UUID{}, false
	}
	return id, true
}

// UpdateAgent partially updates an agent configuration. Only fields present
// in the JSON body change; an absent field keeps its current value.
func (h *Handler) UpdateAgent(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req updateAgentRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	params, err := updateAgentParams(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update agent")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	// Lock the agent row for the whole validation + update. GetAgentForUpdate
	// is by id only, so the workspace check is explicit: a UUID belonging to
	// another workspace is 404, indistinguishable from a missing one (no leak).
	current, err := q.GetAgentForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && current.WorkspaceID != ws.ID) {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return
	}
	isNino := current.SystemKey.Valid && current.SystemKey.String == NinoSystemKey
	effectiveProvider := current.Provider

	// An engine switch is reserved for Nino. Ordinary agents keep the engine
	// they were created with (the DB trigger also rejects any non-Nino change).
	// The database remembers the outgoing engine's settings before the update;
	// fields the caller did not send come from the target engine's saved config
	// and are cleared when that engine was never configured. That is what keeps
	// a model or runtime binding from leaking across engines.
	if req.Provider != nil && *req.Provider != "" && *req.Provider != current.Provider {
		if !isNino {
			writeError(w, http.StatusBadRequest, "provider cannot be changed after creation")
			return
		}
		if !protocol.ValidProvider(*req.Provider) {
			writeError(w, http.StatusBadRequest, "unknown provider: "+*req.Provider)
			return
		}
		effectiveProvider = *req.Provider
		params.Provider = pgtype.Text{String: effectiveProvider, Valid: true}

		saved, cfgErr := q.GetEngineConfig(ctx, db.GetEngineConfigParams{
			AgentID:  id,
			Provider: effectiveProvider,
		})
		found := cfgErr == nil
		if cfgErr != nil && !errors.Is(cfgErr, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to load engine config")
			return
		}
		if req.Model == nil {
			params.ClearModel = !found || !saved.Model.Valid
			params.Model = saved.Model
		}
		if req.ThinkingLevel == nil {
			params.ClearThinkingLevel = !found || !saved.ThinkingLevel.Valid
			params.ThinkingLevel = saved.ThinkingLevel
		}
		if req.RuntimeID == nil {
			params.UnsetRuntime = !found || !saved.RuntimeID.Valid
			params.RuntimeID = saved.RuntimeID
		}
	}
	// The workspace agent's identity is its system_key; the display name may
	// not drift away from it (migration 007 keeps a legacy name, so compare
	// against the current row instead of hardcoding NinoName).
	if params.Name.Valid && current.SystemKey.Valid && params.Name.String != current.Name {
		writeError(w, http.StatusBadRequest, "the workspace agent cannot be renamed")
		return
	}
	// The workspace agent never carries a project binding (PRD R1.3): its
	// identity is the workspace, not a project directory. Unbinding it ("")
	// is allowed and idempotent — it is already unbound — so a CLI
	// `--project ""` does not fail on Nino.
	if current.SystemKey.Valid && params.ProjectID.Valid {
		writeError(w, http.StatusBadRequest, "the workspace agent cannot be bound to a project")
		return
	}
	// A rebind must point at a project of this workspace (existence checked,
	// no leak); "" / absent never reach the DB lookup.
	if params.ProjectID.Valid {
		if _, ok := h.projectIDInWorkspace(w, r, q, ws.ID, uuidString(params.ProjectID)); !ok {
			return
		}
	}

	// The runtime the agent will end up on after this patch: the explicitly
	// bound one (restored from the target engine on a switch, or supplied in
	// the request), else the current one when only the model changes. Zero
	// value when the binding is removed.
	var targetRuntime db.AgentRuntime
	if !params.UnsetRuntime && params.RuntimeID.Valid {
		loaded, loadErr := q.GetAgentRuntime(ctx, params.RuntimeID)
		if loadErr != nil {
			if errors.Is(loadErr, pgx.ErrNoRows) {
				writeError(w, http.StatusBadRequest, "runtime not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
		targetRuntime = loaded
	}

	// Model validation only matters when the model or the runtime changes:
	// an untouched (model, runtime) pair was already valid when it was saved,
	// and the stored model list may legitimately have shrunk since.
	runtimeChanged := params.UnsetRuntime || params.RuntimeID.Valid
	modelChanged := params.ClearModel || params.Model.Valid
	if runtimeChanged || modelChanged {
		// The patch may leave the model or the runtime alone: the effective
		// pair comes from the current row for those pieces.
		effectiveModel := ""
		switch {
		case params.ClearModel:
		case params.Model.Valid:
			effectiveModel = params.Model.String
		default:
			effectiveModel = current.Model.String
		}
		if !params.UnsetRuntime && !params.RuntimeID.Valid && current.RuntimeID.Valid {
			loaded, loadErr := q.GetAgentRuntime(ctx, current.RuntimeID)
			if loadErr != nil && !errors.Is(loadErr, pgx.ErrNoRows) {
				writeError(w, http.StatusInternalServerError, "failed to load runtime")
				return
			}
			targetRuntime = loaded
		}
		if targetRuntime.ID.Valid && targetRuntime.Provider != effectiveProvider {
			writeError(w, http.StatusBadRequest, "runtime belongs to another provider")
			return
		}
		if modelErr := validateAgentModel(targetRuntime, effectiveModel); modelErr != nil {
			writeError(w, http.StatusBadRequest, modelErr.Error())
			return
		}
	}

	params.ID = id
	agent, err := q.UpdateAgent(ctx, params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update agent")
		return
	}
	if err := commitWorkspaceWrite(ctx, tx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update agent")
		return
	}
	h.Notifier.NotifyAgentUpserted(uuidString(ws.ID), newAgentResponse(agent))
	writeJSON(w, http.StatusOK, newAgentResponse(agent))
}

// ListAgents lists the workspace's agent configurations: the workspace agent
// (system_key 'nino') first, user agents after it by created_at descending.
func (h *Handler) ListAgents(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	agents, err := h.DB.ListAgents(r.Context(), ws.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agents")
		return
	}
	out := make([]agentResponse, 0, len(agents))
	for _, a := range agents {
		out = append(out, newAgentResponse(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": out})
}

// validateAgentSkills checks skill paths before they are stored. Paths are
// interpreted on the runtime that executes the agent, so the server can only
// validate the shape, not existence.
func validateAgentSkills(skills []string) error {
	if len(skills) > maxAgentSkills {
		return fmt.Errorf("skills must not exceed %d entries", maxAgentSkills)
	}
	for i, s := range skills {
		s = strings.TrimSpace(s)
		if s == "" {
			return fmt.Errorf("skills[%d] must not be empty", i)
		}
		if !filepath.IsAbs(s) {
			return fmt.Errorf("skills[%d] must be an absolute path on the runtime: %q", i, s)
		}
	}
	return nil
}

// maxAgentSkills caps the --skill arguments handed to pi.
const maxAgentSkills = 20

// encodeAgentSkills renders the list as the JSONB document stored in
// agent.skills. An empty list is stored as the JSON "[]" so the column is
// never a NULL/[] mix.
func encodeAgentSkills(skills []string) []byte {
	out, _ := json.Marshal(normalizeAgentSkills(skills))
	return out
}

// normalizeAgentSkills trims every entry; the stored form is the trimmed
// one so the daemon can pass paths through verbatim.
func normalizeAgentSkills(skills []string) []string {
	out := make([]string, 0, len(skills))
	for _, s := range skills {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ListRuntimes lists registered daemon runtimes.
func (h *Handler) ListRuntimes(w http.ResponseWriter, r *http.Request) {
	runtimes, err := h.DB.ListAgentRuntimes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtimes")
		return
	}
	out := make([]runtimeResponse, 0, len(runtimes))
	for _, rt := range runtimes {
		out = append(out, newRuntimeResponse(rt))
	}
	writeJSON(w, http.StatusOK, map[string]any{"runtimes": out})
}
