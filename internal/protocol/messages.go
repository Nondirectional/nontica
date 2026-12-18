// Package protocol defines the wire format shared by the server and the daemon.
//
// Derived from Multica (https://github.com/multica-ai/multica), pkg/protocol.
package protocol

import "encoding/json"

// Message is the WebSocket envelope: {"type": "...", "payload": {...}}.
type Message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Daemon-facing event types (server → daemon).
const (
	EventTaskAvailable           = "daemon:task_available"
	EventTaskCancelled           = "daemon:task_cancelled"
	EventTaskSupplementAvailable = "daemon:task_supplement_available"
	EventHeartbeat               = "daemon:heartbeat"
	EventHeartbeatAck            = "daemon:heartbeat_ack"
	// EventDaemonRequestCommands asks a daemon to probe pi for the command
	// catalog that is visible under one (agent, project) configuration
	// (12-13-composer-slash-commands). The catalog lives on the daemon machine
	// only, so the server can never enumerate it itself; the answer arrives
	// over HTTP at POST /api/daemon/runtime-commands.
	EventDaemonRequestCommands = "daemon:request_commands"
)

// Human-facing event types (server → UI). The "ui:" prefix keeps the
// namespace separate from "daemon:" frames: the two channels never share a
// connection, but the envelope type is one string field.
const (
	EventUISnapshot     = "ui:snapshot"
	EventUITask         = "ui:task"
	EventUIMessages     = "ui:messages"
	EventUIRuntime      = "ui:runtime"
	EventUIAgent        = "ui:agent"
	EventUIAgentDel     = "ui:agent_deleted"
	EventUIIssue        = "ui:issue"
	EventUIIssueDel     = "ui:issue_deleted"
	EventUIWorkspace    = "ui:workspace"
	EventUIWorkspaceDel = "ui:workspace_deleted"
	EventUIProject      = "ui:project"
	EventUIProjectDel   = "ui:project_deleted"
	EventUIConversation = "ui:conversation"
	EventUIPing         = "ui:ping"
	EventUIPong         = "ui:pong"
	EventUISubscribe    = "ui:subscribe"
	// EventUIFollowupSuggestions pushes the list generated for one completed
	// conversation turn (12-01-chat-followup-suggestions).
	EventUIFollowupSuggestions = "ui:followup_suggestions"
	// EventUIContextUsage pushes one stored context-window sample
	// (12-13-context-usage-ring): the composer ring in a conversation or on an
	// issue reads it. Not part of ui:snapshot; REST replay carries the last
	// stored value for the first paint.
	EventUIContextUsage = "ui:context_usage"
	// EventUIComment pushes one issue timeline comment (12-03-issue-as-thread):
	// a member comment (with its dispatch result), an agent run result, a
	// system run_error / run_cancelled, or a status_change row. Comments are
	// not in ui:snapshot; the desktop loads them per issue over REST and
	// merges these frames in.
	EventUIComment = "ui:comment"
	// EventUICommands pushes the pi command catalog the daemon just probed for
	// one (agent, project) pair (12-13-composer-slash-commands): the composer's
	// slash-command menu reads it live and GET …/commands replays the stored
	// copy for the first paint. Not part of ui:snapshot.
	EventUICommands = "ui:commands"
)

// ServerCapabilityRPCV1 marks a server that understands the RPC-style daemon
// heartbeat ack (cancel_task_ids piggy-backing on the heartbeat response).
const ServerCapabilityRPCV1 = "rpc-v1"

// UISnapshotPayload is the first frame every UI connection receives. Each
// slice is the server's full current view; the client replaces its local state
// with it and then applies incremental ui:* frames.
//
// Payloads reuse the human-API DTO shapes: task rows arrive as the same JSON
// the /api/tasks endpoint returns, so the client needs one parser per shape,
// not per channel.
type UISnapshotPayload struct {
	// WorkspaceID scopes the four entity lists: the snapshot of one
	// workspace must never be applied to another (the desktop drops frames
	// whose workspace does not match its current selection).
	WorkspaceID string            `json:"workspace_id"`
	Tasks       []json.RawMessage `json:"tasks"`
	Runtimes    []json.RawMessage `json:"runtimes"`
	Agents      []json.RawMessage `json:"agents"`
	Issues      []json.RawMessage `json:"issues"`
	Projects    []json.RawMessage `json:"projects,omitempty"`
	ActiveTurns []json.RawMessage `json:"active_turns,omitempty"`
}

// UIWorkspacePayload carries one workspace row (the human-API DTO shape).
// Workspace frames are broadcast globally: the workspace list is cross-
// workspace metadata every switcher needs.
type UIWorkspacePayload struct {
	Workspace json.RawMessage `json:"workspace"`
}

// UIWorkspaceDeletedPayload announces a workspace cascade. Global.
type UIWorkspaceDeletedPayload struct {
	ID string `json:"id"`
}

// UIProjectPayload carries one project row (the human-API DTO shape).
// Global like the workspace frames: projects of all workspaces are switcher
// metadata, filtered per workspace by the client.
type UIProjectPayload struct {
	Project json.RawMessage `json:"project"`
}

// UIProjectDeletedPayload announces a project cascade. Global.
type UIProjectDeletedPayload struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
}

// UIConversationPayload carries one conversation row (the human-API DTO shape,
// including the archived flag). Scoped to the conversation's workspace like the
// task / issue frames: a conversation belongs to exactly one workspace.
type UIConversationPayload struct {
	Conversation json.RawMessage `json:"conversation"`
}

// UIMessagesPayload carries newly persisted transcript rows for one task, in
// ascending seq order. The subscribe backfill reuses the same frame type.
type UIMessagesPayload struct {
	TaskID   string            `json:"task_id"`
	Messages []json.RawMessage `json:"messages"`
}

// UISubscribePayload asks the server to replay transcript rows with
// seq > AfterSeq for one task before continuing live delivery.
type UISubscribePayload struct {
	TaskID   string `json:"task_id"`
	AfterSeq int32  `json:"after_seq"`
}

// UIFollowupSuggestionsPayload pushes the suggestions generated for one
// completed conversation turn (12-01-chat-followup-suggestions). Scoped to the
// task's workspace like the task / messages frames; broadcast after the
// storing UPDATE committed.
type UIFollowupSuggestionsPayload struct {
	TaskID              string               `json:"task_id"`
	FollowupSuggestions []FollowupSuggestion `json:"followup_suggestions"`
}

// TaskAvailablePayload wakes a daemon so it claims work. It is content-free:
// the task body is never pushed, only the claim hint.
type TaskAvailablePayload struct {
	RuntimeID string `json:"runtime_id"`
	TaskID    string `json:"task_id,omitempty"`
}

// TaskCancelledPayload tells a daemon to interrupt a running task. The daemon
// confirms with POST /api/daemon/tasks/{id}/cancel-ack.
type TaskCancelledPayload struct {
	TaskID string `json:"task_id"`
}

// TaskSupplementAvailablePayload tells a daemon that a steering message is
// waiting to be claimed for the task.
type TaskSupplementAvailablePayload struct {
	TaskID string `json:"task_id"`
}

// Execution providers are distinct from model vendors (RuntimeModel.Provider).
const (
	ProviderPi              = "pi"
	ProviderCodex           = "codex"
	CapabilityCodex         = "codex-app-server-v1"
	CapabilityCodexSessions = "codex-sessions-v1"
	CapabilityCodexSkills   = "codex-skills-v1"
	CapabilityCodexAuto     = "codex-auto-v1"
)

func ValidProvider(provider string) bool {
	return provider == ProviderPi || provider == ProviderCodex
}

// RuntimeModel is a model reported by one execution runtime.
type RuntimeModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Provider      string   `json:"provider"`
	API           string   `json:"api"`
	Reasoning     bool     `json:"reasoning"`
	ContextWindow int64    `json:"context_window"`
	MaxTokens     int64    `json:"max_tokens"`
	Input         []string `json:"input,omitempty"`
	Default       bool     `json:"default,omitempty"`
	// ThinkingLevels is nil when an older runtime did not report the
	// capability. A non-nil pointer may point to an empty slice, which
	// explicitly reports that the model supports no thinking level.
	ThinkingLevels *[]string `json:"thinking_levels,omitempty"`
}

// Selector is the pi --model value for this model.
func (m RuntimeModel) Selector() string { return m.Provider + "/" + m.ID }

// SelectorFor returns the identifier accepted by the execution engine.
func (m RuntimeModel) SelectorFor(provider string) string {
	if provider == ProviderCodex {
		return m.ID
	}
	return m.Selector()
}

// DaemonHeartbeatRequestPayload is sent over the WS heartbeat frame and the
// HTTP heartbeat. Only the HTTP path fills Models.
type DaemonHeartbeatRequestPayload struct {
	RuntimeID string `json:"runtime_id"`
	// ModelsChanged distinguishes an explicit clear from an omitted list.
	// Older senders report only non-empty changes without this flag.
	ModelsChanged bool           `json:"models_changed,omitempty"`
	Models        []RuntimeModel `json:"models,omitempty"`
}

// DaemonHeartbeatAckPayload is the reply to a daemon heartbeat. CancelTaskIDs
// carries cancellation requests so the daemon does not need a second poll,
// and RuntimeGone tells it to re-register.
type DaemonHeartbeatAckPayload struct {
	RuntimeID          string   `json:"runtime_id"`
	Status             string   `json:"status"`
	ServerCapabilities []string `json:"server_capabilities,omitempty"`
	CancelTaskIDs      []string `json:"cancel_task_ids,omitempty"`
	RuntimeGone        bool     `json:"runtime_gone,omitempty"`
	// LatestDaemonVersion is the newest daemon release the server knows about
	// (NONTICA_LATEST_DAEMON_VERSION, 12-09-release-version-foundation). The
	// daemon uses it to log an upgrade hint; omitted when unset so old daemons
	// never see a new key.
	LatestDaemonVersion string `json:"latest_daemon_version,omitempty"`
}

// DaemonRegisterRequest registers one daemon (a machine) and its provider
// runtimes. One runtime row exists per (daemon_id, provider).
type DaemonRegisterRequest struct {
	DaemonID   string `json:"daemon_id"`
	DeviceName string `json:"device_name"`
	// CLIVersion is the runtime executable version, stored in
	// agent_runtime.cli_version. It is NOT the nontica daemon version.
	CLIVersion string `json:"cli_version"`
	// DaemonVersion is the nontica daemon build version (internal/version),
	// stored in agent_runtime.daemon_version for display. Old daemons omit it
	// (omitempty) and the column stays NULL = unknown.
	DaemonVersion string                  `json:"daemon_version,omitempty"`
	Runtimes      []DaemonRegisterRuntime `json:"runtimes"`
}

// DaemonRegisterRuntime describes one provider runtime owned by a daemon.
type DaemonRegisterRuntime struct {
	Capabilities       []string `json:"capabilities,omitempty"`
	Provider           string   `json:"provider"`
	CLIVersion         string   `json:"cli_version,omitempty"`
	MaxConcurrentTasks int      `json:"max_concurrent_tasks,omitempty"`
}

// DaemonRegisterResponse echoes the runtime rows the server now considers
// registered, so the daemon can heartbeat and claim by runtime_id.
type DaemonRegisterResponse struct {
	Runtimes []RegisteredRuntime `json:"runtimes"`
}

// RegisteredRuntime is the server-side view of a runtime after registration.
type RegisteredRuntime struct {
	ID                 string `json:"id"`
	Provider           string `json:"provider"`
	Status             string `json:"status"`
	DeviceName         string `json:"device_name,omitempty"`
	MaxConcurrentTasks int32  `json:"max_concurrent_tasks"`
}

// ClaimTasksRequest asks for up to MaxTasks queued tasks across RuntimeIDs.
// Claiming only ever happens over HTTP: the WS channel carries wake-ups, never
// task bodies.
type ClaimTasksRequest struct {
	Capabilities []string `json:"capabilities,omitempty"`
	DaemonID     string   `json:"daemon_id"`
	RuntimeIDs   []string `json:"runtime_ids"`
	MaxTasks     int      `json:"max_tasks"`
}

// ClaimTasksResponse is the claim result.
type ClaimTasksResponse struct {
	Tasks []ClaimedTask `json:"tasks"`
}

// TaskContextFile is one reference file attached to a task. Path is relative
// to the task's context directory (<cwd>/.nontica/context/<task-id>/); the
// daemon materialises Content there before starting the agent.
type TaskContextFile struct {
	Path          string `json:"path"`
	ContentBase64 string `json:"content_base64"`
	// Kind selects how the file reaches the model. "image" means the daemon
	// also hands the bytes to the model as a multimodal image block (vision);
	// empty or "file" means it is only a file on disk the agent may read.
	// Stored rows without the key decode to the zero value, i.e. a plain file,
	// so no migration is needed. The MIME type is deliberately NOT stored: it
	// is derived from the magic bytes by the server (validation) and again by
	// the daemon (it does not trust the wire shape).
	Kind string `json:"kind,omitempty"`
}

// MCPServerConfig decodes legacy server payloads. Current servers leave
// these lists empty and let Pi load its own user and project configuration.
type MCPServerConfig struct {
	Name string `json:"name"`
	// Transport is "stdio" or "http"; empty means infer from Command / URL.
	Transport string            `json:"transport,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	// Exposure mirrors pi's setting: "codemode" (default), "direct",
	// "deferred" or "hidden". Tools are only declared to the model directly
	// with "direct".
	Exposure string `json:"exposure,omitempty"`
	// Timeout is the per-server connect timeout in seconds; 0 keeps pi's
	// default (60).
	Timeout int `json:"timeout,omitempty"`
}

// ClaimedTask is one task handed to a daemon. DispatchedAt is the claim
// generation and must be echoed back on start.
type ClaimedTask struct {
	// RunMCP is an offer from a server that supports scoped tool requests.
	// Older servers omit it. There is no fallback to human credentials.
	RunMCP            bool   `json:"run_mcp,omitempty"`
	SessionGeneration int64  `json:"session_generation,omitempty"`
	CodexThreadID     string `json:"codex_thread_id,omitempty"`
	CodexThreadState  string `json:"codex_thread_state,omitempty"`
	Provider          string `json:"provider,omitempty"`
	ID                string `json:"id"`
	AgentID           string `json:"agent_id"`
	RuntimeID         string `json:"runtime_id"`
	Status            string `json:"status"`
	Priority          int32  `json:"priority"`
	Prompt            string `json:"prompt"`
	Cwd               string `json:"cwd"`
	Model             string `json:"model,omitempty"`
	ThinkingLevel     string `json:"thinking_level,omitempty"`
	// AgentInstruction is the agent's instruction (system prompt appendage).
	// Empty when the agent has none.
	AgentInstruction string `json:"agent_instruction,omitempty"`
	// ProjectInstruction is the project's instruction, appended after
	// AgentInstruction. Empty when the project has none.
	ProjectInstruction string `json:"project_instruction,omitempty"`
	// ContextFiles are materialised under <cwd>/.nontica/context/<task-id>/
	// before the agent starts. Empty when the task carries none. Entries with
	// Kind == "image" are additionally handed to the model as images.
	ContextFiles []TaskContextFile `json:"context_files,omitempty"`
	// ProjectContextFiles are written under <cwd>/.nontica/context/ (the root,
	// not a task subdirectory) next to the task-level ones; a task-level file
	// with the same path no longer replaces them, each level has its own
	// directory. They are never sent to the model as images.
	ProjectContextFiles []TaskContextFile `json:"project_context_files,omitempty"`
	// AgentSkills are extra skill paths handed to pi as --skill <path>. They
	// add to the auto-discovered user and repo skills; empty when the agent
	// has none.
	AgentSkills []string    `json:"agent_skills,omitempty"`
	CodexSkill  *CodexSkill `json:"codex_skill,omitempty"`
	// Only legacy servers send a custom list. Current servers enable MCP
	// and both Pi inheritance flags for every agent.
	AgentMCPServers []MCPServerConfig `json:"agent_mcp_servers,omitempty"`
	AgentMCPEnabled bool              `json:"agent_mcp_enabled,omitempty"`
	// AgentMCPInheritPi drops --no-mcp from the pi argv so pi loads the runtime
	// user's ~/.pi/agent/mcp.json and the trusted task directory's .pi/mcp.json
	// itself.
	AgentMCPInheritPi bool `json:"agent_mcp_inherit_pi,omitempty"`
	// AgentExtensionsInheritPi drops --no-extensions from the pi argv so pi
	// loads the runtime user's and the trusted task directory's extensions
	// (hooks included — they are extension callbacks), settings packages, and
	// its builtin extensions. Extension code runs JS inside the pi process.
	AgentExtensionsInheritPi bool `json:"agent_extensions_inherit_pi,omitempty"`
	// ConversationID is set for a chat turn (11-29-agent-chat): the daemon
	// derives the pi session file from it so every turn of the conversation
	// resumes the same context, and injects the issue tools extension.
	ConversationID string `json:"conversation_id,omitempty"`
	// AgentFollowupSuggestions is the agent's switch read at claim time: when
	// true the daemon runs one session-free follow-up generation after this
	// turn completes (12-01-chat-followup-suggestions). A toggle that lands
	// mid-conversation therefore takes effect from the next claimed turn.
	AgentFollowupSuggestions bool `json:"agent_followup_suggestions,omitempty"`
	// ToolModel is the workspace utility model (Pi provider/id or Codex ID) for
	// the one-off session-title generation (12-11 D1). Empty when the
	// workspace has none configured or the claim is not a title candidate.
	ToolModel string `json:"tool_model,omitempty"`
	// ConversationNeedsTitle is true only on the FIRST turn of a conversation
	// whose title is still pending and whose workspace has a tool model
	// (12-11 D2). The daemon then runs one session-free title generation after
	// this turn completes; a later turn never carries it.
	ConversationNeedsTitle bool `json:"conversation_needs_title,omitempty"`
	// WorkspaceID / ProjectID scope the issue tools a conversation turn gets
	// (they call the human API, which routes by workspace id).
	WorkspaceID string `json:"workspace_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	// Source is who created the task — api, cli or auto (idle auto-run
	// scheduler, 014). The daemon uses it to mark the brief unattended.
	Source       string `json:"source,omitempty"`
	DispatchedAt string `json:"dispatched_at"`
	// IssueID is set for an issue run (12-03-issue-as-thread). The daemon
	// gives it the conversation brief and the issue tools, and — with
	// IssueSessionPath — resumes the agent's own session on that issue.
	IssueID string `json:"issue_id,omitempty"`
	// IssueSessionPath is the pi session file name recorded for (agent, issue)
	// by an earlier run, relative to ~/.nontica/pi-sessions/. Empty for the
	// first run; the daemon then starts a fresh file and reports it back.
	IssueSessionPath string `json:"issue_session_path,omitempty"`
}

// RunMCPRequest is constructed by the daemon, never by the model. The
// server resolves the workspace and all authority from the live claim.
type RunMCPRequest struct {
	DaemonID          string          `json:"daemon_id"`
	RuntimeID         string          `json:"runtime_id"`
	DispatchedAt      string          `json:"dispatched_at"`
	SessionGeneration int64           `json:"session_generation"`
	Method            string          `json:"method"`
	Params            json.RawMessage `json:"params"`
}

// TaskStatusResponse is the daemon's authoritative cancellation view.
type TaskStatusResponse struct {
	TaskID             string `json:"task_id"`
	Status             string `json:"status"`
	CancelRequested    bool   `json:"cancel_requested"`
	SupplementsPending int64  `json:"supplements_pending"`
}

// ExecutionProvider preserves the pre-routing claim wire format.
func (t ClaimedTask) ExecutionProvider() string {
	if t.Provider == "" {
		return ProviderPi
	}
	return t.Provider
}

// CodexThreadRequest checkpoints one persisted thread under a live claim.
// No local rollout path or credential crosses the daemon boundary.
type CodexThreadRequest struct {
	RuntimeID         string `json:"runtime_id"`
	DispatchedAt      string `json:"dispatched_at"`
	SessionGeneration int64  `json:"session_generation"`
	ThreadID          string `json:"thread_id"`
	State             string `json:"state"`
}

// StartTaskRequest acknowledges a claim. RuntimeID + DispatchedAt form the
// generation CAS; a stale pair is rejected with 409.
type StartTaskRequest struct {
	RuntimeID    string `json:"runtime_id"`
	DispatchedAt string `json:"dispatched_at"`
}

// TaskMessage is one transcript entry reported by the daemon. Seq is assigned
// by the daemon and must increase within a task. IdempotencyKey, when set,
// derives a stable row id so a retried batch does not duplicate entries.
type TaskMessage struct {
	IdempotencyKey  string          `json:"idempotency_key,omitempty"`
	Seq             int32           `json:"seq"`
	Type            string          `json:"type"`
	Tool            string          `json:"tool,omitempty"`
	CallID          string          `json:"call_id,omitempty"`
	Content         string          `json:"content,omitempty"`
	Input           json.RawMessage `json:"input,omitempty"`
	Output          string          `json:"output,omitempty"`
	OutputTruncated *bool           `json:"output_truncated,omitempty"`
}

// ReportTaskMessagesRequest batches transcript entries in one request.
type ReportTaskMessagesRequest struct {
	Messages []TaskMessage `json:"messages"`
}

// ReportTaskMessagesResponse reports how many rows were actually inserted
// (replayed idempotency keys are silently ignored).
type ReportTaskMessagesResponse struct {
	Created int64 `json:"created"`
}

// TaskUsageEntry is one model usage counter reported at terminal time.
type TaskUsageEntry struct {
	Model      string `json:"model,omitempty"`
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	CacheRead  int64  `json:"cache_read"`
	CacheWrite int64  `json:"cache_write"`
}

// TaskResult is the JSONB payload persisted on successful completion.
type TaskResult struct {
	Output    string           `json:"output,omitempty"`
	SessionID string           `json:"session_id,omitempty"`
	WorkDir   string           `json:"work_dir,omitempty"`
	Usage     []TaskUsageEntry `json:"usage,omitempty"`
}

// TaskCompleteRequest reports a successful run. SessionFile is the base name
// of the pi session file the run actually wrote (daemon-side, informational;
// the server records it per (agent, issue) so the next run can resume it).
type TaskCompleteRequest struct {
	CodexThread *CodexThreadRequest `json:"codex_thread,omitempty"`
	Output      string              `json:"output"`
	SessionID   string              `json:"session_id"`
	WorkDir     string              `json:"work_dir"`
	SessionFile string              `json:"session_file,omitempty"`
	Usage       []TaskUsageEntry    `json:"usage,omitempty"`
}

// TaskFailRequest reports a failed run. FailureReason is a controlled
// vocabulary word (runtime_offline / runtime_recovery / timeout /
// provider_network / agent_error).
type TaskFailRequest struct {
	CodexThread   *CodexThreadRequest `json:"codex_thread,omitempty"`
	Error         string              `json:"error"`
	FailureReason string              `json:"failure_reason"`
	SessionID     string              `json:"session_id"`
	WorkDir       string              `json:"work_dir"`
	SessionFile   string              `json:"session_file,omitempty"`
	Usage         []TaskUsageEntry    `json:"usage,omitempty"`
}

// TaskCancelAckRequest confirms that a cancelled task's process is gone.
// Output is whatever the run produced before the kill; the server stores it
// as the task result and shows it in the run_cancelled comment.
type TaskCancelAckRequest struct {
	CodexThread *CodexThreadRequest `json:"codex_thread,omitempty"`
	Output      string              `json:"output,omitempty"`
	SessionID   string              `json:"session_id,omitempty"`
	WorkDir     string              `json:"work_dir,omitempty"`
	SessionFile string              `json:"session_file,omitempty"`
}

// UICommentPayload is the ui:comment frame: one comment row on an issue
// timeline. WorkspaceID lets the hub route per workspace; IssueID lets the
// desktop append it to the right timeline.
type UICommentPayload struct {
	WorkspaceID string          `json:"workspace_id"`
	IssueID     string          `json:"issue_id"`
	Comment     json.RawMessage `json:"comment"`
}

// RecoverOrphansRequest asks the server to fail tasks still bound to one of
// this daemon's runtimes. DaemonID is checked against the runtime owner so one
// daemon cannot reclaim another's work.
type RecoverOrphansRequest struct {
	DaemonID string `json:"daemon_id"`
}

// RecoverOrphansResponse reports how many orphaned tasks were failed and how
// many retries were queued for them.
type RecoverOrphansResponse struct {
	Recovered int `json:"recovered"`
	Retried   int `json:"retried"`
}

// SupplementsResponse returns the steering messages claimed for a task.
type SupplementsResponse struct {
	Supplements []Supplement `json:"supplements"`
}

// Supplement is a pending steering message.
type Supplement struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// AckSupplementRequest acknowledges delivery of a steering message.
type AckSupplementRequest struct {
	Status string `json:"status"`
}

// FollowupSuggestion is one clickable follow-up under an assistant reply: a
// short label for the pill and the prompt sent as the next user message.
type FollowupSuggestion struct {
	Label  string `json:"label"`
	Prompt string `json:"prompt"`
}

// FollowupContextResponse is the input of the daemon-side follow-up run: the
// conversation the turn belongs to and the server-rendered excerpt used
// verbatim as that one-off run's user message.
type FollowupContextResponse struct {
	TaskID         string `json:"task_id"`
	ConversationID string `json:"conversation_id"`
	Prompt         string `json:"prompt"`
}

// ReportFollowupSuggestionsRequest stores the suggestions generated for one
// completed conversation turn. Always an array (empty = generated, nothing
// suggested); never null.
type ReportFollowupSuggestionsRequest struct {
	Suggestions []FollowupSuggestion `json:"suggestions"`
}

// ReportFollowupSuggestionsResponse echoes the stored list.
type ReportFollowupSuggestionsResponse struct {
	Suggestions []FollowupSuggestion `json:"followup_suggestions"`
}

// ReportConversationTitleRequest carries the model-generated title of a
// conversation's first turn (12-11 §3.3). The server validates and stores it;
// a conversation whose title is no longer pending answers 409 and the daemon
// drops the result without retrying.
type ReportConversationTitleRequest struct {
	Title string `json:"title"`
}

// ReportConversationTitleResponse echoes the stored title.
type ReportConversationTitleResponse struct {
	ConversationID string `json:"conversation_id"`
	Title          string `json:"title"`
}

// AgentDeletedPayload tells UI clients to drop an agent from their map. It is
// a separate event rather than a flag on EventUIAgent: upsert means "replace
// this id", deletion means "remove this id".
type AgentDeletedPayload struct {
	ID string `json:"id"`
}

// IssueDeletedPayload tells the UI to drop an issue from its store.
type IssueDeletedPayload struct {
	ID string `json:"id"`
}

// ReportTaskContextUsageRequest is one context-window sample for the task's
// session (12-13-context-usage-ring): pi's own
// get_session_stats.data.contextUsage, forwarded while the run is alive.
//
// Tokens and ContextWindow are pointers on purpose. pi reports both as null
// immediately after compaction until a fresh assistant response lands, and that
// null must overwrite the previous sample — otherwise the UI keeps showing a
// context size that no longer exists. An absent field and a null field mean the
// same thing here.
type ReportTaskContextUsageRequest struct {
	Tokens        *int64 `json:"tokens"`
	ContextWindow *int64 `json:"context_window"`
}

// UIContextUsagePayload is the ui:context_usage frame: the stored sample for
// either a conversation (one pi session per conversation) or an (issue, agent)
// pair (an issue's sessions are per agent). Percent is deliberately absent —
// the renderer derives it from the two numbers so every surface rounds alike.
type UIContextUsagePayload struct {
	// WorkspaceID lets the hub route the frame and the renderer drop one that
	// arrives around a workspace switch, the same guard ui:comment uses.
	WorkspaceID    string `json:"workspace_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	IssueID        string `json:"issue_id,omitempty"`
	AgentID        string `json:"agent_id,omitempty"`
	TaskID         string `json:"task_id"`
	Tokens         *int64 `json:"tokens"`
	ContextWindow  *int64 `json:"context_window"`
	// SampledAt is the server-side stamp taken when the sample was stored, not
	// the daemon's clock: the renderer compares it to drop out-of-order frames.
	SampledAt string `json:"sampled_at"`
}

// ReportContextUsageResponse answers a context-window sample. Stored is false
// for a task that has no composer surface (a plain task), which is accepted and
// dropped rather than rejected.
type ReportContextUsageResponse struct {
	Stored bool `json:"stored"`
}

// Command catalog (12-13-composer-slash-commands).
//
// A pi command is what the composer may complete with a leading `/`: a prompt
// template, a skill (`skill:<name>`) or an extension command. The list depends
// on the runtime user's pi config, the trusted project directory and the
// agent's skills / extension switches, i.e. only the daemon can produce it.
// The server stores the last probe result per (runtime, agent, project, cwd)
// and broadcasts it; the desktop never reads local files.

// CodexSkill names a single native skill from a specific machine's catalog.
// The path is an identifier only. The daemon must rediscover it before use.
type CodexSkill struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	RuntimeID string `json:"runtime_id"`
}

// CommandInfo is one entry of the catalog. Source and Scope carry pi's own
// values verbatim (extension / prompt / skill, user / project / temporary):
// they are an external enum nontica does not own, so a value pi adds later
// must reach the client unchanged instead of failing a decoder.
type CommandInfo struct {
	// Name has no leading slash; a skill is "skill:<name>" and a duplicated
	// extension command arrives as pi names it ("review:1").
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	// Path is where the command came from (a .md template, a skill dir, an
	// extension module).
	Path  string `json:"path"`
	Scope string `json:"scope"`
	// Origin distinguishes a top-level command from one shipped inside a
	// package (pi's sourceInfo.origin).
	Origin string `json:"origin"`
}

// CommandAgentSnapshot is the agent configuration the server hands the daemon
// with a command request. It travels in the frame instead of being re-read by
// the daemon (the probe must not depend on a second read endpoint), the same
// way ClaimedTask carries skills and the fixed Pi inheritance settings.
type CommandAgentSnapshot struct {
	Skills              []string          `json:"skills"`
	ExtensionsInheritPi bool              `json:"extensions_inherit_pi"`
	MCPEnabled          bool              `json:"mcp_enabled"`
	MCPServers          []MCPServerConfig `json:"mcp_servers,omitempty"`
	MCPInheritPi        bool              `json:"mcp_inherit_pi"`
}

// DaemonRequestCommandsPayload is the daemon:request_commands frame: "probe pi
// under this configuration and report the catalog". An empty RuntimeID means
// any online runtime of the receiving daemon may answer (the agent is unbound
// or its runtime is offline); the payload is otherwise identical.
type DaemonRequestCommandsPayload struct {
	Provider    string `json:"provider,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	RequestID   string `json:"request_id"`
	// RuntimeID is the runtime the caller targeted; empty = any.
	RuntimeID string               `json:"runtime_id"`
	AgentID   string               `json:"agent_id"`
	ProjectID string               `json:"project_id,omitempty"`
	Cwd       string               `json:"cwd"`
	Agent     CommandAgentSnapshot `json:"agent"`
}

// ReportRuntimeCommandsRequest is the daemon's answer: the engine's catalog
// for one probe. Decorative by contract — a failed POST is logged and dropped,
// never retried, never queued in the terminal-report outbox. FetchedAt is
// deliberately absent: the server stamps the row, the daemon's clock must not
// order frames.
//
// DaemonID identifies the reporter and is required: the static daemon token is
// server-wide, so the runtime ownership check needs the daemon that claims it
// (same convention as RecoverOrphansRequest / ClaimTasksRequest).
type ReportRuntimeCommandsRequest struct {
	Provider    string `json:"provider,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	DaemonID    string `json:"daemon_id"`
	RequestID   string `json:"request_id"`
	RuntimeID   string `json:"runtime_id"`
	AgentID     string `json:"agent_id"`
	ProjectID   string `json:"project_id,omitempty"`
	Cwd         string `json:"cwd"`
	// Commands is the full catalog; an empty list is a real answer ("this
	// machine has no commands"), not the absence of one.
	Commands []CommandInfo `json:"commands"`
	// PiVersion is the version of the pi that produced the list, so the UI can
	// tell a stale catalog from a fresh one after an upgrade.
	PiVersion string `json:"pi_version,omitempty"`
}

// UICommandsPayload is the ui:commands frame: the stored catalog for one
// (agent, project) pair. WorkspaceID routes the frame and lets the renderer
// drop one that arrives around a workspace switch.
type UICommandsPayload struct {
	Provider    string        `json:"provider,omitempty"`
	WorkspaceID string        `json:"workspace_id"`
	AgentID     string        `json:"agent_id"`
	ProjectID   string        `json:"project_id,omitempty"`
	RuntimeID   string        `json:"runtime_id"`
	Cwd         string        `json:"cwd"`
	Commands    []CommandInfo `json:"commands"`
	PiVersion   string        `json:"pi_version,omitempty"`
	// FetchedAt is the server-side stored stamp (RFC3339): the renderer keeps
	// the newer catalog when two frames race.
	FetchedAt string `json:"fetched_at"`
}
