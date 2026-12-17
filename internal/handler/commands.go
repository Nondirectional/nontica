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

// pi command catalog (12-13-composer-slash-commands).
//
// The composer's slash-command menu lists what pi can actually run on the
// daemon machine (prompt templates, skills, extension commands). Only the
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
// A never-probed (agent, project) pair answers `null` instead, so the client
// can tell "no catalog yet" from "a catalog with zero commands".
type commandCatalogResponse struct {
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
	AgentID   string `json:"agent_id"`
	ProjectID string `json:"project_id"`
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
	if runtime.Provider != protocol.ProviderPi || agent.Provider != protocol.ProviderPi {
		writeError(w, http.StatusBadRequest, "command catalogs require a Pi runtime and agent")
		return
	}
	if projectID.Valid {
		// Validation happens here and only here: a foreign project id would
		// otherwise store a row no GET can ever find (a silent leak of another
		// workspace's project into this agent's key space).
		if _, projectErr := h.DB.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          projectID,
			WorkspaceID: agent.WorkspaceID,
		}); projectErr != nil {
			if errors.Is(projectErr, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "project not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to load project")
			return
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

	row, err := h.DB.UpsertRuntimeCommands(ctx, db.UpsertRuntimeCommandsParams{
		RuntimeID: runtimeID,
		AgentID:   agentID,
		ProjectID: projectID,
		Cwd:       cwd,
		Commands:  raw,
		PiVersion: sanitizeText(req.PiVersion),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store runtime commands")
		return
	}

	// After commit (hook rule): the frame carries the DB stamp, not the
	// daemon's clock, so two frames from different machines order correctly.
	h.Notifier.NotifyCommands(uuidString(agent.WorkspaceID), protocol.UICommandsPayload{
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

// ListCommands returns the cached catalog for one (agent, project) pair.
func (h *Handler) ListCommands(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	rawAgentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if rawAgentID == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	agentID, err := parseUUID(rawAgentID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
		return
	}
	var projectID pgtype.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("project_id")); raw != "" {
		projectID, err = parseUUID(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "project_id must be a UUID")
			return
		}
	}

	ctx := r.Context()
	// Workspace-scoped agent lookup: a UUID from another workspace is a 404,
	// never a leak of whether it exists.
	if _, agentErr := h.DB.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          agentID,
		WorkspaceID: ws.ID,
	}); agentErr != nil {
		if errors.Is(agentErr, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "agent not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return
	}

	row, err := h.DB.ListLatestRuntimeCommands(ctx, db.ListLatestRuntimeCommandsParams{
		AgentID:   agentID,
		ProjectID: projectID,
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
		Commands:  decodeRuntimeCommands(row.Commands),
		FetchedAt: timestamp(row.FetchedAt),
		RuntimeID: uuidString(row.RuntimeID),
		PiVersion: row.PiVersion,
		Cwd:       row.Cwd,
	})
}

// RefreshCommands asks a daemon to probe its catalog and answers immediately.
//
// Target selection: an agent whose bound runtime is online gets a directed
// request; otherwise the request is broadcast (an empty runtime id) to every
// online runtime, because the agent may be unbound or its usual runtime may be
// down while another one on the same machine can still answer. Any daemon's
// answer lands in the cache and is broadcast, so "first answer wins" is the
// intended behaviour of a broadcast.
func (h *Handler) RefreshCommands(w http.ResponseWriter, r *http.Request) {
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}
	var req refreshCommandsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	rawAgentID := strings.TrimSpace(req.AgentID)
	if rawAgentID == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	agentID, err := parseUUID(rawAgentID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "agent_id must be a UUID")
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
	agent, err := h.DB.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          agentID,
		WorkspaceID: ws.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agent")
		return
	}

	// The probe must run in the same directory a task for this agent would run
	// in: the project root, or the workspace directory for a project-less
	// conversation. The daemon never derives cwd itself.
	cwd := ""
	if projectID.Valid {
		project, projectErr := h.DB.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID:          projectID,
			WorkspaceID: ws.ID,
		})
		if errors.Is(projectErr, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if projectErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load project")
			return
		}
		cwd = project.RootPath
	} else {
		workspaceDir, cwdErr := workspaceCwd(ws.ID)
		if cwdErr != nil {
			// Same reason SendMessage answers 503: no HOME and no override means
			// there is no directory to probe in.
			writeError(w, http.StatusServiceUnavailable, "workspaces root is not configured on this server")
			return
		}
		cwd = workspaceDir
	}

	if agent.Provider != protocol.ProviderPi {
		writeJSON(w, http.StatusAccepted, refreshCommandsResponse{RequestID: uuid.NewString()})
		return
	}
	runtimeID := ""
	dispatched := 0
	if agent.RuntimeID.Valid {
		rt, rtErr := h.DB.GetAgentRuntime(ctx, agent.RuntimeID)
		switch {
		case rtErr == nil && rt.Provider == protocol.ProviderPi && rt.Status == "online":
			runtimeID = uuidString(rt.ID)
			dispatched = 1
		case rtErr != nil && !errors.Is(rtErr, pgx.ErrNoRows):
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
	}
	if runtimeID == "" {
		runtimes, listErr := h.DB.ListAgentRuntimes(ctx)
		if listErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load runtimes")
			return
		}
		for _, rt := range runtimes {
			if rt.Provider == protocol.ProviderPi && rt.Status == "online" {
				dispatched++
			}
		}
	}

	requestID := uuid.NewString()
	// The agent configuration travels with the request (snapshot): the daemon
	// must not open a second read path, and the catalog has to reflect the
	// flags the next task run would use.
	h.Notifier.RequestCommands(runtimeID, protocol.DaemonRequestCommandsPayload{
		RequestID: requestID,
		RuntimeID: runtimeID,
		AgentID:   uuidString(agent.ID),
		ProjectID: uuidString(projectID),
		Cwd:       cwd,
		Agent:     agentMCPSnapshot(agent.Skills),
	})

	// 202: the probe is asynchronous and its result arrives as ui:commands.
	// dispatched == 0 is a valid answer (no online runtime): the desktop shows
	// its cached list and stops loading after its 15 s fallback.
	writeJSON(w, http.StatusAccepted, refreshCommandsResponse{RequestID: requestID, Dispatched: dispatched})
}

// decodeRuntimeCommands reads the commands JSONB column. An empty or invalid
// value is an empty list, so the wire never carries `null` where the desktop
// expects an array.
func decodeRuntimeCommands(raw []byte) []protocol.CommandInfo {
	commands := []protocol.CommandInfo{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &commands); err != nil || commands == nil {
			return []protocol.CommandInfo{}
		}
	}
	return commands
}
