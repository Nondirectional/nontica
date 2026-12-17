// Package handler exposes the HTTP API: human endpoints under /api and
// daemon endpoints under /api/daemon.
//
// Derived from Multica (https://github.com/multica-ai/multica),
// internal/handler.
package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/daemonws"
	"nontica/internal/protocol"
	"nontica/internal/service"
	"nontica/internal/uiws"
	"nontica/internal/version"
	db "nontica/pkg/db/generated"
)

// Handler carries the dependencies every endpoint needs.
type Handler struct {
	DB       *db.Queries
	Svc      *service.Service
	Cfg      config.Config
	Notifier Notifier
	// Hub is the daemon wake-up channel. It may be nil (not wired yet), in
	// which case the WebSocket endpoint is unavailable and notifications are
	// no-ops.
	Hub *daemonws.Hub
	// UIHub is the human-side push channel (GET /api/ws). Nil means the
	// endpoint is unavailable; notifications stay no-ops.
	UIHub *uiws.Hub

	// runtimePush throttles heartbeat-driven ui:runtime pushes (see
	// notifyRuntimeHeartbeat). Zero value is ready; lazily initialised.
	runtimePushMu sync.Mutex
	runtimePush   map[pgtype.UUID]runtimePushState
}

// runtimePushState remembers what the UI was last told about one runtime.
type runtimePushState struct {
	status string
	at     time.Time
}

// New wires a Handler. A nil notifier becomes a no-op until the WebSocket hub
// lands (Step 4).
func New(pool *pgxpool.Pool, cfg config.Config, notifier Notifier) *Handler {
	return &Handler{
		DB:       db.New(pool),
		Svc:      service.New(pool),
		Cfg:      cfg,
		Notifier: orNoop(notifier),
	}
}

// Health reports liveness, database reachability, and — since
// 12-09-release-version-foundation (R5.1) — the server identity and the
// client-compatibility versions the desktop reads for its upgrade banner.
//
// The identity key "service" lets the desktop's isNonticaHealth positively
// identify this server (its old rule excluded foreign servers by the absence
// of version/db keys, which breaks once health carries a version). The 503
// branch stays {"error":"database unavailable"}: the desktop's existing
// tests pin that shape, and design §10 keeps it minimal.
type healthResponse struct {
	Status              string `json:"status"`
	Service             string `json:"service"` // always "nontica"
	Version             string `json:"version"`
	MinClientVersion    string `json:"min_client_version,omitempty"`
	LatestClientVersion string `json:"latest_client_version,omitempty"`
}

// Health handles GET /api/health.
func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := h.Svc.Pool.Ping(ctx); err != nil {
		// 不变式（design §5.3 / desktop supervisor-logic.test.ts）：503 体的形状
		// 被 desktop 现有测试钉死，不许加键。
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, healthResponse{
		Status:              "ok",
		Service:             "nontica",
		Version:             version.String(),
		MinClientVersion:    h.Cfg.MinClientVersion,
		LatestClientVersion: h.Cfg.LatestClientVersion,
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if value == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("write json response", "err", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// maxRequestBodyBytes bounds every JSON request. Transcript batches and task
// creation are the exceptions and re-wrap the body with a larger limit inside
// their handler.
const maxRequestBodyBytes = 1 << 20

// maxCreateTaskBodyBytes bounds POST /api/tasks and the conversation send
// route: the prompt plus up to maxContextImagesTotal + maxContextFilesTotal of
// decoded attachments. base64 inflates by 4/3, doubling each budget leaves
// headroom for the prompt, the JSON envelope and a slightly larger image than
// the cap (the handler still answers 400 on the decoded sizes).
const maxCreateTaskBodyBytes = maxContextImagesTotal*2 + maxContextFilesTotal*2 + (1 << 20)

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONLimit(w, r, dst, maxRequestBodyBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

// pathUUID parses a chi path parameter as a UUID, writing a 400 on failure.
func pathUUID(w http.ResponseWriter, r *http.Request, name string) (pgtype.UUID, bool) {
	raw := chi.URLParam(r, name)
	id, err := uuid.Parse(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, name+" must be a UUID")
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: id, Valid: true}, true
}

func parseUUID(raw string) (pgtype.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}

// parseTriStateBool reads a boolean query parameter that may also be absent:
// "1"/"true" and "0"/"false" map to true/false, anything else (including the
// empty string) means the caller left it unset. The returned nil distinguishes
// "unset" from an explicit false, which list endpoints turn into a sqlc
// tri-state narg.
func parseTriStateBool(r *http.Request, name string) (*bool, error) {
	switch r.URL.Query().Get(name) {
	case "":
		return nil, nil
	case "1", "true":
		v := true
		return &v, nil
	case "0", "false":
		v := false
		return &v, nil
	default:
		return nil, fmt.Errorf("%s must be 1 or 0", name)
	}
}

func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

func uuidPtr(id pgtype.UUID) *string {
	if !id.Valid {
		return nil
	}
	s := uuidString(id)
	return &s
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

// instructionPtr omits blank instructions from responses: NULL and the empty
// string both mean "no instruction", so neither surfaces in JSON.
func instructionPtr(t pgtype.Text) *string {
	if !t.Valid || t.String == "" {
		return nil
	}
	return &t.String
}

// int8Ptr narrows a nullable BIGINT to the JSON shape (*int64 / null).
func int8Ptr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	out := v.Int64
	return &out
}

// int8Value widens an optional JSON number to the query parameter type.
func int8Value(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func timestamp(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339Nano)
}

func timestampPtr(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := timestamp(t)
	return &s
}

func boolPtr(b pgtype.Bool) *bool {
	if !b.Valid {
		return nil
	}
	return &b.Bool
}

// --- response DTOs -----------------------------------------------------------
//
// sqlc models carry no JSON tags (emit_json_tags: false), so every endpoint maps
// rows into these snake_case shapes explicitly.

type agentResponse struct {
	ID string `json:"id"`
	// WorkspaceID scopes the agent; agents are never listed across workspaces.
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	// SystemKey is the identity of a server-owned agent (currently only the
	// workspace agent 'nino'); omitted for ordinary user agents.
	SystemKey     string  `json:"system_key,omitempty"`
	Provider      string  `json:"provider"`
	Model         *string `json:"model,omitempty"`
	ThinkingLevel *string `json:"thinking_level,omitempty"`
	RuntimeID     *string `json:"runtime_id,omitempty"`
	// ProjectID is the agent's optional project binding (12-08); omitted
	// when unbound — same shape as runtime_id, so workspace-level agents
	// and old clients see no key.
	ProjectID          *string `json:"project_id,omitempty"`
	MaxConcurrentTasks int32   `json:"max_concurrent_tasks"`
	Instruction        *string `json:"instruction,omitempty"`
	// Skills are extra --skill paths for pi; [] when the agent has none.
	Skills []string `json:"skills"`
	// The MCP fields keep their wire names for old clients, but carry the
	// fixed effective values: no custom servers, all inheritance enabled.
	MCPServers []protocol.MCPServerConfig `json:"mcp"`
	// MCPEnabled gates whether the daemon connects MCPServers at all.
	MCPEnabled bool `json:"mcp_enabled"`
	// MCPInheritPi drops --no-mcp so pi loads the daemon user's own
	// ~/.pi/agent/mcp.json (and the trusted task directory's .pi/mcp.json).
	MCPInheritPi bool `json:"mcp_inherit_pi"`
	// ExtensionsInheritPi drops --no-extensions so pi loads the runtime user's
	// and the task directory's extensions (hooks included), settings packages,
	// and its builtin extensions.
	ExtensionsInheritPi bool `json:"extensions_inherit_pi"`
	// FollowupSuggestions generates follow-up question suggestions after each
	// completed chat turn (one extra model call per turn); off by default.
	FollowupSuggestions bool   `json:"followup_suggestions"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

// decodeAgentSkills reads the skills JSONB column ([] when NULL).
func decodeAgentSkills(raw []byte) []string {
	skills := []string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &skills)
	}
	return skills
}

// decodeRuntimeModels reads the agent_runtime.models JSONB column. An empty
// or invalid value (old daemon, probe failed) is an empty list so the API
// always exposes `models` as an array.
func decodeRuntimeModels(raw []byte) []protocol.RuntimeModel {
	models := []protocol.RuntimeModel{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &models); err != nil || models == nil {
			// Invalid JSON or a literal null: the column is unknown, which the
			// wire contract expresses as [] (never null).
			return []protocol.RuntimeModel{}
		}
	}
	return models
}

// agentMCPSnapshot is the single effective MCP view of an agent. Skills are
// read per agent; the other fields are fixed for every agent. Historical mcp
// JSONB is left untouched and is never decoded into a response or daemon
// payload again.
func agentMCPSnapshot(skills []byte) protocol.CommandAgentSnapshot {
	return protocol.CommandAgentSnapshot{
		Skills:              decodeAgentSkills(skills),
		MCPServers:          []protocol.MCPServerConfig{},
		MCPEnabled:          true,
		MCPInheritPi:        true,
		ExtensionsInheritPi: true,
	}
}

// setFixedAgentMCP writes the fixed values for newly created agents. The
// returned slice is fresh so callers cannot mutate a shared default.
func setFixedAgentMCP(params *db.CreateAgentParams) {
	params.Mcp = []byte("[]")
	params.McpEnabled = true
	params.McpInheritPi = true
	params.ExtensionsInheritPi = true
}

func newAgentResponse(a db.Agent) agentResponse {
	snapshot := agentMCPSnapshot(a.Skills)
	return agentResponse{
		ID:                  uuidString(a.ID),
		WorkspaceID:         uuidString(a.WorkspaceID),
		Name:                a.Name,
		SystemKey:           a.SystemKey.String,
		Provider:            a.Provider,
		Model:               textPtr(a.Model),
		ThinkingLevel:       textPtr(a.ThinkingLevel),
		RuntimeID:           uuidPtr(a.RuntimeID),
		ProjectID:           uuidPtr(a.ProjectID),
		MaxConcurrentTasks:  a.MaxConcurrentTasks,
		Instruction:         instructionPtr(a.Instruction),
		Skills:              snapshot.Skills,
		MCPServers:          snapshot.MCPServers,
		MCPEnabled:          snapshot.MCPEnabled,
		MCPInheritPi:        snapshot.MCPInheritPi,
		ExtensionsInheritPi: snapshot.ExtensionsInheritPi,
		FollowupSuggestions: a.FollowupSuggestions,
		CreatedAt:           timestamp(a.CreatedAt),
		UpdatedAt:           timestamp(a.UpdatedAt),
	}
}

type runtimeResponse struct {
	BlockedReason string  `json:"blocked_reason,omitempty"`
	ID            string  `json:"id"`
	DaemonID      string  `json:"daemon_id"`
	Provider      string  `json:"provider"`
	DeviceName    *string `json:"device_name,omitempty"`
	CliVersion    *string `json:"cli_version,omitempty"`
	// DaemonVersion 是 nontica daemon 自身构建版本（12-09）；cli_version 依然是
	// pi 版本。NULL（旧 daemon / 未上报）时省略键。
	DaemonVersion      *string `json:"daemon_version,omitempty"`
	Status             string  `json:"status"`
	LastSeenAt         *string `json:"last_seen_at,omitempty"`
	MaxConcurrentTasks int32   `json:"max_concurrent_tasks"`
	CreatedAt          string  `json:"created_at"`
	// Models is the engine-specific model list the daemon probed on this runtime; always
	// present, [] when unknown.
	Models []protocol.RuntimeModel `json:"models"`
}

func newRuntimeResponse(rt db.AgentRuntime) runtimeResponse {
	return runtimeResponse{
		ID:                 uuidString(rt.ID),
		DaemonID:           rt.DaemonID,
		Provider:           rt.Provider,
		DeviceName:         textPtr(rt.DeviceName),
		CliVersion:         textPtr(rt.CliVersion),
		DaemonVersion:      textPtr(rt.DaemonVersion),
		Status:             rt.Status,
		LastSeenAt:         timestampPtr(rt.LastSeenAt),
		MaxConcurrentTasks: rt.MaxConcurrentTasks,
		CreatedAt:          timestamp(rt.CreatedAt),
		Models:             decodeRuntimeModels(rt.Models),
	}
}

// taskContextFileView is the response shape of one attached context file:
// path, decoded size and kind only, never the content. Kind lets the client
// tell a thumbnail from a file chip without re-sniffing the bytes.
type taskContextFileView struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	// Kind is "image" for a multimodal attachment; empty for a plain file
	// (old rows never carried the key, so "" is the common value).
	Kind string `json:"kind,omitempty"`
}

type taskResponse struct {
	Provider          string  `json:"provider"`
	TargetRuntimeID   *string `json:"target_runtime_id,omitempty"`
	SessionGeneration int64   `json:"session_generation,omitempty"`
	ID                string  `json:"id"`
	AgentID           string  `json:"agent_id"`
	// WorkspaceID / ProjectID are the ownership columns: every task lives in
	// exactly one workspace, and — except for the turns of a project-less
	// conversation (since 11-30-projectless-conversation, project_id null) —
	// under exactly one project; clients filter by both instead of joining
	// project rows.
	WorkspaceID   string  `json:"workspace_id"`
	ProjectID     *string `json:"project_id"`
	RuntimeID     *string `json:"runtime_id,omitempty"`
	Source        string  `json:"source"`
	Status        string  `json:"status"`
	Priority      int32   `json:"priority"`
	Prompt        string  `json:"prompt"`
	Cwd           string  `json:"cwd"`
	Model         *string `json:"model,omitempty"`
	ThinkingLevel *string `json:"thinking_level,omitempty"`
	SessionID     *string `json:"session_id,omitempty"`
	WorkDir       *string `json:"work_dir,omitempty"`
	Attempt       int32   `json:"attempt"`
	MaxAttempts   int32   `json:"max_attempts"`
	ParentTaskID  *string `json:"parent_task_id,omitempty"`
	IssueID       *string `json:"issue_id,omitempty"`
	// ConversationID is set for a chat turn (11-29-agent-chat); such tasks are
	// hidden from the task list by default (ListTasks hide_conversations).
	ConversationID *string `json:"conversation_id,omitempty"`
	// TriggerCommentID is the member comment this run answers (12-03); the
	// agent's run_result is threaded under it. CoalescedCommentIDs lists the
	// comments folded into a queued run's prompt.
	TriggerCommentID    *string               `json:"trigger_comment_id,omitempty"`
	CoalescedCommentIDs []string              `json:"coalesced_comment_ids,omitempty"`
	FailureReason       *string               `json:"failure_reason,omitempty"`
	ContextFiles        []taskContextFileView `json:"context_files,omitempty"`
	Result              json.RawMessage       `json:"result,omitempty"`
	Error               *string               `json:"error,omitempty"`
	CreatedAt           string                `json:"created_at"`
	DispatchedAt        *string               `json:"dispatched_at,omitempty"`
	StartedAt           *string               `json:"started_at,omitempty"`
	CompletedAt         *string               `json:"completed_at,omitempty"`
	CancelRequestedAt   *string               `json:"cancel_requested_at,omitempty"`
	Archived            bool                  `json:"archived"`
	ArchivedAt          *string               `json:"archived_at,omitempty"`
}

func newTaskResponse(t db.Task) taskResponse {
	resp := taskResponse{
		Provider: t.Provider, TargetRuntimeID: uuidPtr(t.TargetRuntimeID), SessionGeneration: t.SessionGeneration,
		ID:                uuidString(t.ID),
		AgentID:           uuidString(t.AgentID),
		WorkspaceID:       uuidString(t.WorkspaceID),
		ProjectID:         uuidPtr(t.ProjectID),
		RuntimeID:         uuidPtr(t.RuntimeID),
		Source:            t.Source,
		Status:            t.Status,
		Priority:          t.Priority,
		Prompt:            t.Prompt,
		Cwd:               t.Cwd,
		Model:             textPtr(t.Model),
		ThinkingLevel:     textPtr(t.ThinkingLevel),
		SessionID:         textPtr(t.SessionID),
		WorkDir:           textPtr(t.WorkDir),
		Attempt:           t.Attempt,
		MaxAttempts:       t.MaxAttempts,
		ParentTaskID:      uuidPtr(t.ParentTaskID),
		IssueID:           uuidPtr(t.IssueID),
		ConversationID:    uuidPtr(t.ConversationID),
		TriggerCommentID:  uuidPtr(t.TriggerCommentID),
		FailureReason:     textPtr(t.FailureReason),
		Error:             textPtr(t.Error),
		CreatedAt:         timestamp(t.CreatedAt),
		DispatchedAt:      timestampPtr(t.DispatchedAt),
		StartedAt:         timestampPtr(t.StartedAt),
		CompletedAt:       timestampPtr(t.CompletedAt),
		CancelRequestedAt: timestampPtr(t.CancelRequestedAt),
		Archived:          t.ArchivedAt.Valid,
		ArchivedAt:        timestampPtr(t.ArchivedAt),
	}
	if ids := t.CoalescedCommentIds; len(ids) > 0 {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			out = append(out, uuidString(id))
		}
		resp.CoalescedCommentIDs = out
	}
	if len(t.Result) > 0 {
		resp.Result = json.RawMessage(t.Result)
	}
	if files := decodeContextFiles(t.ContextFiles); len(files) > 0 {
		resp.ContextFiles = contextFileViews(files)
	}
	return resp
}

// contextFileViews derives the path+size view of stored context files. A
// malformed base64 body is reported with size 0 rather than dropped so the
// list still shows the entry.
func contextFileViews(files []protocol.TaskContextFile) []taskContextFileView {
	out := make([]taskContextFileView, 0, len(files))
	for _, f := range files {
		size := 0
		if raw, err := base64.StdEncoding.DecodeString(f.ContentBase64); err == nil {
			size = len(raw)
		}
		out = append(out, taskContextFileView{Path: f.Path, Size: size, Kind: f.Kind})
	}
	return out
}

type messageResponse struct {
	ID              string          `json:"id"`
	TaskID          string          `json:"task_id"`
	Seq             int32           `json:"seq"`
	Type            string          `json:"type"`
	Tool            *string         `json:"tool,omitempty"`
	CallID          *string         `json:"call_id,omitempty"`
	Content         *string         `json:"content,omitempty"`
	Input           json.RawMessage `json:"input,omitempty"`
	Output          *string         `json:"output,omitempty"`
	OutputTruncated *bool           `json:"output_truncated,omitempty"`
	CreatedAt       string          `json:"created_at"`
}

func newMessageResponse(m db.TaskMessage) messageResponse {
	resp := messageResponse{
		ID:              uuidString(m.ID),
		TaskID:          uuidString(m.TaskID),
		Seq:             m.Seq,
		Type:            m.Type,
		Tool:            textPtr(m.Tool),
		CallID:          textPtr(m.CallID),
		Content:         textPtr(m.Content),
		Output:          textPtr(m.Output),
		OutputTruncated: boolPtr(m.OutputTruncated),
		CreatedAt:       timestamp(m.CreatedAt),
	}
	if len(m.Input) > 0 {
		resp.Input = json.RawMessage(m.Input)
	}
	return resp
}

type supplementResponse struct {
	ID          string  `json:"id"`
	TaskID      string  `json:"task_id"`
	Message     string  `json:"message"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"created_at"`
	DeliveredAt *string `json:"delivered_at,omitempty"`
}

func newSupplementResponse(s db.TaskSupplement) supplementResponse {
	return supplementResponse{
		ID:          uuidString(s.ID),
		TaskID:      uuidString(s.TaskID),
		Message:     s.Message,
		Status:      s.Status,
		CreatedAt:   timestamp(s.CreatedAt),
		DeliveredAt: timestampPtr(s.DeliveredAt),
	}
}

// isTerminalStatus reports whether a task can no longer transition on its own.
func isTerminalStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}
