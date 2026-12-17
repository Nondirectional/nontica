package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Engine-specific command catalog (12-13-composer-slash-commands).
//
// The composer lists Pi commands or enabled native Codex skills. Only the
// daemon can enumerate that, so the flow is: POST …/commands/refresh asks a
// daemon to probe (`daemon:request_commands`), the daemon answers over HTTP
// (POST /api/daemon/runtime-commands), the server caches the answer in
// runtime_commands and broadcasts it as `ui:commands`; GET …/commands replays
// the cached copy for the first paint.
//
// Refresh never waits for the probe (1–3 s, and the daemon may be offline):
// it answers 202 and the catalog arrives as a frame. That is the existing
// "HTTP writes, WS reads" split, and the desktop's loading state has a 15 s
// fallback for a daemon that never answers at all (old daemon).

// commandCatalogResponse is the GET …/commands body for a stored catalog.
// A never-probed target answers `null` instead, so the client
// can tell "no catalog yet" from "a catalog with zero commands".
type commandCatalogResponse struct {
	Provider string                 `json:"provider"`
	Commands []protocol.CommandInfo `json:"commands"`
	// FetchedAt is when the server stored the probe answer (RFC3339Nano).
	FetchedAt string `json:"fetched_at"`
	// RuntimeID is the daemon runtime that produced it: after a runtime switch
	// the client can tell the cached list came from another machine.
	RuntimeID string `json:"runtime_id"`
	// PiVersion is always present (empty when the daemon could not report it)
	// so the desktop has one shape to parse.
	PiVersion string `json:"pi_version"`
	Cwd       string `json:"cwd"`
}

// refreshCommandsRequest is the POST …/commands/refresh body. project_id is
// omitted for a workspace-level conversation, whose cwd is the workspace
// directory.
type refreshCommandsRequest struct {
	Provider       string `json:"provider"`
	RuntimeID      string `json:"runtime_id"`
	ConversationID string `json:"conversation_id"`
	IssueID        string `json:"issue_id"`
	AgentID        string `json:"agent_id"`
	ProjectID      string `json:"project_id"`
}

// refreshCommandsResponse echoes what was dispatched: request_id is the
// correlation id the daemon reports back, dispatched is how many daemons were
// asked (0 = no online runtime, the desktop falls back to its cached list).
type refreshCommandsResponse struct {
	RequestID  string `json:"request_id"`
	Dispatched int    `json:"dispatched"`
}

// ReportRuntimeCommands stores one probe answer from a daemon.
//
// Decorative by contract (Quality Guidelines §Mistake 1b): it never touches
// task state, and the daemon drops any error. The body carries daemon_id
// because the static bearer token is server-wide — the ownership check needs
// the daemon that claims the runtime.
func (h *Handler) ReportRuntimeCommands(w http.ResponseWriter, r *http.Request) {
	var req protocol.ReportRuntimeCommandsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	daemonID := strings.TrimSpace(req.DaemonID)
	if daemonID == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}
	runtimeID, err := parseUUID(strings.TrimSpace(req.RuntimeID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "runtime_id must be a UUID")
		return
	}
	agentID, err := parseUUID(strings.TrimSpace(req.AgentID))
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
		return
	}
	cwd := strings.TrimSpace(sanitizeText(req.Cwd))
	if cwd == "" {
		// cwd is part of the storage key; an empty one would collide across
		// projects and poison the cache.
		writeError(w, http.StatusBadRequest, "cwd is required")
		return
	}
	var projectID pgtype.UUID
	if raw := strings.TrimSpace(req.ProjectID); raw != "" {
		projectID, err = parseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "project_id must be a UUID")
			return
		}
	}

	ctx := r.Context()
	runtime, err := h.DB.GetAgentRuntime(ctx, runtimeID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "runtime not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load runtime")
		return
	}
	// 404 rather than 403, like every other "not yours" lookup on the human
	// side: a runtime that belongs to another daemon is indistinguishable from
	// a missing one.
	if runtime.DaemonID != daemonID {
		writeError(w, http.StatusNotFound, "runtime not found")
		return
	}
	agent, err := h.DB.GetAgent(ctx, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return
	}
	provider := req.Provider
	legacy := provider == "" && req.WorkspaceID == ""
	if provider == "" {
		provider = protocol.ProviderPi
	}
	if provider != runtime.Provider {
		writeError(w, http.StatusBadRequest, "command catalog provider mismatch")
		return
	}
	if !legacy && req.WorkspaceID != uuidString(agent.WorkspaceID) {
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if projectID.Valid {
		_, projectErr := h.DB.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: projectID, WorkspaceID: agent.WorkspaceID})
		if errors.Is(projectErr, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if projectErr != nil {
			writeError(w, 500, "failed to load project")
			return
		}
		// Historical issues retain the cwd captured at creation. A matching
		// probe ID and the exact stored cwd below authorize that directory even
		// if the project has since moved.
	} else if !legacy {
		dir, dirErr := workspaceCwd(agent.WorkspaceID)
		if dirErr != nil || dir != cwd {
			writeError(w, 409, "command directory changed")
			return
		}
	}
	if provider == protocol.ProviderCodex {
		for _, c := range req.Commands {
			if !validSkillEntry(c) {
				writeError(w, 400, "invalid codex skill")
				return
			}
		}
	}

	commands := req.Commands
	if commands == nil {
		// A nil list would store JSON null; the column and every consumer
		// expect an array. "No commands" is `[]`.
		commands = []protocol.CommandInfo{}
	}
	raw, marshalErr := json.Marshal(commands)
	if marshalErr != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode commands")
		return
	}

	// Only the last dispatched refresh may publish, including when Nino
	// has switched engines since this historical session was created.
	row, err := h.DB.FinishCommandProbe(ctx, db.FinishCommandProbeParams{
		RuntimeID: runtimeID, AgentID: agentID, ProjectID: projectID, Cwd: cwd,
		Commands: raw, PiVersion: sanitizeText(req.PiVersion), ProbeID: req.RequestID,
	})
	if errors.Is(err, pgx.ErrNoRows) && legacy {
		if agent.Provider != protocol.ProviderPi {
			writeError(w, http.StatusBadRequest, "uncorrelated legacy report for a non-Pi agent")
			return
		}
		row, err = h.DB.UpsertLegacyPiCommands(ctx, db.UpsertLegacyPiCommandsParams{
			RuntimeID: runtimeID, AgentID: agentID, ProjectID: projectID, Cwd: cwd,
			Commands: raw, PiVersion: sanitizeText(req.PiVersion),
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 409, "stale command probe")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store runtime commands")
		return
	}

	// After commit (hook rule): the frame carries the DB stamp, not the
	// daemon's clock, so two frames from different machines order correctly.
	h.Notifier.NotifyCommands(uuidString(agent.WorkspaceID), protocol.UICommandsPayload{
		Provider:    provider,
		WorkspaceID: uuidString(agent.WorkspaceID),
		AgentID:     uuidString(row.AgentID),
		ProjectID:   uuidString(row.ProjectID),
		RuntimeID:   uuidString(row.RuntimeID),
		Cwd:         row.Cwd,
		Commands:    decodeRuntimeCommands(row.Commands),
		PiVersion:   row.PiVersion,
		FetchedAt:   timestamp(row.FetchedAt),
	})
	w.WriteHeader(http.StatusNoContent)
}

// commandTarget is resolved from authoritative workspace and session rows.
// Caller-supplied provider/runtime values constrain that result, never override
// an existing engine, original machine or binding.
type commandTarget struct {
	agent                db.Agent
	provider             string
	runtimeID, projectID pgtype.UUID
	cwd                  string
}

func (h *Handler) resolveCommandTarget(w http.ResponseWriter, r *http.Request, ws db.Workspace, req refreshCommandsRequest) (commandTarget, bool) {
	var target commandTarget
	var agentID, conversationID, issueID, requestedRuntime pgtype.UUID
	for _, param := range []struct {
		name, raw string
		out       *pgtype.UUID
	}{
		{"agent_id", req.AgentID, &agentID}, {"project_id", req.ProjectID, &target.projectID},
		{"conversation_id", req.ConversationID, &conversationID}, {"issue_id", req.IssueID, &issueID},
		{"runtime_id", req.RuntimeID, &requestedRuntime},
	} {
		if strings.TrimSpace(param.raw) == "" {
			continue
		}
		id, err := parseUUID(strings.TrimSpace(param.raw))
		if err != nil {
			writeError(w, 400, param.name+" must be a UUID")
			return target, false
		}
		*param.out = id
	}
	if !agentID.Valid {
		writeError(w, 400, "agent_id is required")
		return target, false
	}
	if conversationID.Valid && issueID.Valid {
		writeError(w, 400, "choose only one session")
		return target, false
	}
	ctx := r.Context()
	agent, err := h.DB.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: agentID, WorkspaceID: ws.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 404, "agent not found")
		return target, false
	}
	if err != nil {
		writeError(w, 500, "failed to load agent")
		return target, false
	}
	target.agent = agent
	target.provider = agent.Provider
	target.runtimeID = agent.RuntimeID
	var session db.ExecutionSession
	switch {
	case conversationID.Valid:
		conv, ok := h.loadConversationInWorkspace(w, r, ws.ID, conversationID)
		if !ok {
			return target, false
		}
		if conv.AgentID != agentID || conv.ProjectID != target.projectID {
			writeError(w, 400, "conversation scope mismatch")
			return target, false
		}
		session, err = h.DB.GetConversationSession(ctx, db.GetConversationSessionParams{WorkspaceID: ws.ID, ConversationID: conversationID})
	case issueID.Valid:
		issue, ok := h.loadIssueInWorkspace(w, r, ws.ID, issueID)
		if !ok {
			return target, false
		}
		if issue.ProjectID != target.projectID {
			writeError(w, 400, "issue scope mismatch")
			return target, false
		}
		target.cwd = issue.Cwd
		session, err = h.DB.GetIssueAgentSession(ctx, db.GetIssueAgentSessionParams{WorkspaceID: ws.ID, IssueID: issueID, AgentID: agentID})
		if errors.Is(err, pgx.ErrNoRows) {
			err = nil
		} // first comment
	}
	if err != nil {
		writeError(w, 500, "failed to load command session")
		return target, false
	}
	if session.ID.Valid {
		target.provider = session.Provider
		target.runtimeID = session.RuntimeID
		if !target.runtimeID.Valid {
			target.runtimeID = session.BoundRuntimeID
		}
	}
	if req.Provider != "" && req.Provider != target.provider {
		writeError(w, 409, "command provider changed")
		return target, false
	}
	if requestedRuntime.Valid {
		if target.runtimeID.Valid && requestedRuntime != target.runtimeID {
			writeError(w, 409, "command runtime changed")
			return target, false
		}
		target.runtimeID = requestedRuntime
	}
	if issueID.Valid {
		return target, true
	}
	if target.projectID.Valid {
		project, ok := h.loadProjectInWorkspace(w, r, ws, target.projectID)
		if !ok {
			return target, false
		}
		target.cwd = project.RootPath
	} else {
		target.cwd, err = workspaceCwd(ws.ID)
		if err != nil {
			writeError(w, 503, "workspaces root is not configured on this server")
			return target, false
		}
	}
	return target, true
}

func (h *Handler) ListCommands(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	params := r.URL.Query()
	req := refreshCommandsRequest{AgentID: params.Get("agent_id"), ProjectID: params.Get("project_id"),
		Provider: params.Get("provider"), RuntimeID: params.Get("runtime_id"), ConversationID: params.Get("conversation_id"), IssueID: params.Get("issue_id")}
	target, ok := h.resolveCommandTarget(w, r, ws, req)
	if !ok {
		return
	}
	// Pre-P6 Pi clients did not provide a workspace-directory identity.
	exact := target.projectID.Valid || req.Provider != "" || target.provider != protocol.ProviderPi
	row, err := h.DB.ListLatestRuntimeCommands(r.Context(), db.ListLatestRuntimeCommandsParams{
		AgentID: target.agent.ID, ProjectID: target.projectID, Provider: target.provider, RuntimeID: target.runtimeID, Cwd: pgtype.Text{String: target.cwd, Valid: exact},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Never probed: an explicit JSON null, not an empty catalog (the
		// desktop compares them to decide between "read commands…" and the
		// list). writeJSON skips a nil value, so the literal is written here —
		// an empty body would make the client's JSON parse throw.
		writeJSON(w, http.StatusOK, json.RawMessage("null"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load runtime commands")
		return
	}
	writeJSON(w, http.StatusOK, commandCatalogResponse{
		Provider:  target.provider,
		Commands:  decodeRuntimeCommands(row.Commands),
		FetchedAt: timestamp(row.FetchedAt),
		RuntimeID: uuidString(row.RuntimeID),
		PiVersion: row.PiVersion,
		Cwd:       row.Cwd,
	})
}

// RefreshCommands reserves each cache key before asking the daemon. A
// Codex refresh always targets individual runtime IDs. Broadcasting it would
// also start Pi probes on pre-upgrade daemons that ignore the provider field.
func (h *Handler) RefreshCommands(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req refreshCommandsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	target, ok := h.resolveCommandTarget(w, r, ws, req)
	if !ok {
		return
	}
	ctx := r.Context()
	online, err := h.onlineRuntimes(ctx, h.DB, target.provider)
	if err != nil {
		writeError(w, 500, "failed to load runtimes")
		return
	}
	result := refreshCommandsResponse{RequestID: uuid.NewString()}
	payload := protocol.DaemonRequestCommandsPayload{
		RequestID: result.RequestID, WorkspaceID: uuidString(ws.ID), Provider: target.provider,
		AgentID: uuidString(target.agent.ID), ProjectID: uuidString(target.projectID), Cwd: target.cwd,
	}
	if target.provider == protocol.ProviderPi {
		payload.Agent = agentMCPSnapshot(target.agent.Skills)
	}
	broadcast := !target.runtimeID.Valid && target.provider == protocol.ProviderPi
	for _, rt := range online {
		if target.runtimeID.Valid && rt.ID != target.runtimeID {
			continue
		}
		err = h.DB.BeginCommandProbe(ctx, db.BeginCommandProbeParams{
			RuntimeID: rt.ID, AgentID: target.agent.ID, ProjectID: target.projectID, Cwd: target.cwd, ProbeID: result.RequestID,
		})
		if err != nil {
			writeError(w, 500, "failed to start command probe")
			return
		}
		result.Dispatched++
		if !broadcast {
			payload.RuntimeID = uuidString(rt.ID)
			h.Notifier.RequestCommands(payload.RuntimeID, payload)
		}
	}
	if broadcast && result.Dispatched > 0 {
		h.Notifier.RequestCommands("", payload)
	}
	writeJSON(w, http.StatusAccepted, result)
}

func decodeRuntimeCommands(raw []byte) []protocol.CommandInfo {
	commands := []protocol.CommandInfo{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &commands); err != nil || commands == nil {
			return []protocol.CommandInfo{}
		}
	}
	return commands
}
