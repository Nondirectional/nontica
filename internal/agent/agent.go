// Package agent runs agent CLIs as child processes and streams their events.
//
// The daemon supports Pi RPC and Codex App Server. The interfaces mirror
// multica's server/pkg/agent package, narrowed to what the scheduler needs.
//
// Adapted from multica server/pkg/agent/agent.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.
package agent

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// MessageType identifies the kind of Message.
type MessageType string

// Message kinds. text/thinking/tool_use/tool_result are Pi's streamed
// transcript chunks; status/error are run-level events. user is the user
// message Pi actually started processing, taken from Pi's own message_start
// with role=user (the initial prompt or a consumed steer).
const (
	MessageText       MessageType = "text"
	MessageThinking   MessageType = "thinking"
	MessageToolUse    MessageType = "tool_use"
	MessageToolResult MessageType = "tool_result"
	MessageStatus     MessageType = "status"
	MessageError      MessageType = "error"
	MessageUser       MessageType = "user"
)

// Message is one event emitted while an agent runs.
type Message struct {
	Type    MessageType
	Content string         // text, error text, or status string
	Tool    string         // tool name (ToolUse)
	CallID  string         // tool call id (ToolUse, ToolResult)
	Input   map[string]any // tool input (ToolUse)
	Output  string         // tool output (ToolResult)
	IsError bool           // tool reported an error (ToolResult)
}

// Status is the terminal state of an execution.
type Status string

const (
	StatusCompleted          Status = "completed"
	StatusFailed             Status = "failed"
	StatusAborted            Status = "aborted"
	StatusTimeout            Status = "timeout"
	StatusCleanupUnconfirmed Status = "cleanup_unconfirmed"
)

// TokenUsage tracks token consumption for one model. The four counters are
// mutually exclusive: Input excludes cache reads/writes, and Output includes
// reasoning tokens.
type TokenUsage struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

// ContextUsage is pi's own estimate of how full the session's context window
// currently is — get_session_stats → data.contextUsage. Tokens / Window are nil
// when pi reported them null: right after compaction, until a fresh assistant
// response provides valid usage data.
type ContextUsage struct {
	Tokens *int64
	Window *int64
}

// Result is the final outcome of one execution.
type Result struct {
	// ActualModel is the model confirmed by Codex, including any reroute.
	// Only used locally to keep post-turn suggestions on that model.
	ActualModel string `json:"-"`
	Status      Status
	Output      string                // accumulated assistant text
	Error       string                // error message when not completed
	DurationMs  int64                 // wall-clock duration of the run
	SessionID   string                // session file path ("" for --no-session)
	Usage       map[string]TokenUsage // keyed by model name
	// FailureReason is the server-facing coarse bucket for a failed run:
	// timeout / cleanup_unconfirmed / provider_network / provider_auth /
	// provider_quota / context_overflow / process_failure / agent_error.
	// Empty means the run did not fail.
	FailureReason string
}

// ImageContent is one image handed to the model as a multimodal content
// block. The shape mirrors pi's own ImageContent (the RPC `prompt` command's
// images[] entry) so the daemon can pass it through unchanged: internal/agent
// deliberately imports nothing else from this repository, so the mapping from
// protocol.TaskContextFile (kind=image) happens in internal/daemon.
type ImageContent struct {
	Type     string `json:"type"`     // always "image"
	Data     string `json:"data"`     // base64 of the raw bytes, no data: URL prefix
	MimeType string `json:"mimeType"` // image/png, image/jpeg, image/webp or image/gif
}

// CodexModelCapabilities is the runtime's acknowledged catalog entry for the
// actual model selected by thread/start. ThinkingLevelsKnown is false only
// when a legacy runtime omitted thinking_levels.
type CodexModelCapabilities struct {
	SupportsImages      bool
	ThinkingLevels      []string
	ThinkingLevelsKnown bool
}

// ExecOptions configures a single execution.
type ExecOptions struct {
	// Source comes from the server-side task. Codex uses it to choose the
	// thread and turn permissions, rejecting missing or unknown origins.
	Source string
	// CodexSkill names one enabled skill from the Codex catalog. The path is
	// an identifier, not authority: Codex rechecks it on the run's own
	// app-server before turn/start. Nil keeps the plain text/image input.
	CodexSkill *CodexSkill
	// CodexThreadID selects an existing thread. Standalone runs leave it empty.
	CodexThreadID string
	// CodexPersistent opts into a durable thread that outlives the app-server
	// process. New threads are created with ephemeral=false, and the
	// candidate/submitted/confirmed/lost transitions plus history checks below
	// are enabled. False keeps the 2/7 temporary-thread behaviour unchanged.
	CodexPersistent bool
	// CodexThreadState is the persisted state of CodexThreadID from an earlier
	// run: fresh (no id), candidate, submitted, confirmed or lost.
	CodexThreadState string
	// OnCodexThread synchronously persists a thread reference/state transition.
	// It is called before a persistent turn is submitted and after its history
	// is checked. An error before turn/start fails closed without delivery.
	OnCodexThread func(ctx context.Context, threadID, state string) error
	// CodexModelCapabilities returns one snapshot of the actual thread model's
	// acknowledged runtime catalog entry. A non-nil error blocks turn/start;
	// the daemon uses its catalog sentinel so invalidation becomes retryable
	// runtime_recovery. This check runs for every turn, including plain text.
	CodexModelCapabilities func(model string) (CodexModelCapabilities, error)
	Cwd                    string
	Model                  string
	ThinkingLevel          string
	// SessionPath is the Pi session JSONL path. Empty selects --no-session.
	SessionPath string
	// Timeout bounds the whole run. Zero means no deadline.
	Timeout time.Duration
	// IdleWatchdogTimeout force-stops a run that emits no message for this
	// long. Zero keeps the two-hour default.
	IdleWatchdogTimeout time.Duration
	// EnableTaskSupplement is kept for interface parity. The MVP always runs
	// Pi in RPC mode, so supplements are always available.
	EnableTaskSupplement bool
	// Images are sent to the model as multimodal blocks alongside the prompt
	// (12-13-conversation-attachments). They ride only the initial `prompt`
	// frame: steering a running turn with an image is not supported by the
	// conversation UI (it refuses to send while a turn is active), so
	// supplement frames never carry images. Empty means no `images` key at
	// all in the frame, exactly like before this field existed.
	Images []ImageContent
	// AppendSystemPrompts lists text files appended to Pi's system prompt
	// via --append-system-prompt, in order. Files are owned by the caller
	// and must be removed by it after the run.
	AppendSystemPrompts []string
	// ExtensionPaths lists extension modules loaded with -e, in order, on
	// top of the daemon-owned flags. They are independent of MCPExtensionPath
	// (which additionally re-enables builtin:mcp) and are skipped when empty.
	ExtensionPaths []string
	// ExtraArgs is appended verbatim to the argv (after daemon-owned flags).
	ExtraArgs []string
	// Env lists extra environment variables ("KEY=VALUE") for the pi child
	// process. NONTICA_* entries may only arrive here: pi.go strips any
	// NONTICA_* variables the daemon process itself carries (they would
	// otherwise ride along via os.Environ()), so opts.Env is the single
	// sanctioned source for the run's NONTICA_* contract.
	Env []string
	// Skills are extra skill paths handed to pi as --skill <path>, after the
	// auto-discovered user and repo skills. Empty disables nothing.
	Skills []string
	// MCPExtensionPath, when set, drops --no-mcp and loads the extension at
	// that path plus the builtin MCP support it needs. The file registers
	// the agent's servers through pi.registerMcpServer. The daemon passes a
	// path unpacked from go:embed assets (see extension_assets.go); the
	// file is long-lived and credential-free — per-run server config
	// travels in Env as NONTICA_MCP_SERVERS instead.
	MCPExtensionPath string
	// InheritPiMCP, when true and MCPExtensionPath is empty, also drops
	// --no-mcp: pi then connects whatever its builtin MCP extension finds in the
	// daemon user's ~/.pi/agent/mcp.json and the trusted task directory's
	// .pi/mcp.json, with the exposure those entries declare. Nontica neither
	// reads nor filters that list.
	InheritPiMCP bool
	// InheritPiExtensions, when true, drops --no-extensions: pi then loads the
	// runtime user's (~/.pi/agent/extensions, settings packages) and the
	// trusted task directory's (.pi/extensions) extensions — hooks included,
	// they are extension callbacks — plus pi's builtin extensions
	// (builtin:mcp, builtin:codemode, ...). Extensions run JS inside the pi
	// process. The server enables inheritance for all agents independently
	// of --approve (project trust).
	InheritPiExtensions bool
	// ExecutablePath selects the CLI for the chosen backend.
	ExecutablePath string
	// RunMCPExecutable is the absolute path to the nontica binary that serves
	// this run's stdio MCP tools. Empty disables the run-scoped MCP server.
	// Its loopback address and short-lived credential arrive in Env as NONTICA_RUN_MCP_URL and
	// NONTICA_RUN_MCP_KEY; other Env entries are never forwarded to Codex.
	RunMCPExecutable string
	// RunMCPName isolates the injected server from native server names.
	RunMCPName string
	// RunMCPReady confirms this run actually discovered its authorized tools.
	RunMCPReady func() bool
	// OnContextUsage, when set, receives pi's context-window estimate for the
	// running session (get_session_stats). Called at most a few times per run:
	// once after the session is restored, then after every assistant turn, on
	// the stdout reader goroutine — implementations must not block it.
	// Nil means "do not sample".
	OnContextUsage func(ContextUsage)
	Logger         *slog.Logger
}

// Session represents a running agent execution.
type Session struct {
	// Pid is the process group leader of the agent process. Zero when the
	// backend does not expose one. The daemon uses it to force-kill a task the
	// shutdown grace could not stop.
	Pid int
	// Messages streams events and is closed when the agent finishes, before
	// Result is published.
	Messages <-chan Message
	// Result receives exactly one final outcome, then closes.
	Result <-chan Result
	// Supplement delivers a steering message to the active turn.
	Supplement func(ctx context.Context, text string) error
	// SupplementReady reports whether Supplement currently targets a live,
	// provider-confirmed turn.
	SupplementReady func() bool
	// TerminalObserved reports whether the backend has already decided the
	// final status. Liveness policies must not reclassify a decided run.
	TerminalObserved func() bool
}

// Backend runs a prompt and returns a Session for streaming results.
type Backend interface {
	Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error)
}

// NewPiBackend returns the Pi RPC backend.
func NewPiBackend() Backend {
	return &piBackend{}
}

// classifyFailure maps a free-form backend error string to the coarse reason
// persisted for retries and observability. It is a deliberately small version
// of multica's pkg/taskfailure classifier: substring matching in a fixed
// precedence order, because every provider surfaces its own wording.
func classifyFailure(errText string) string {
	lower := strings.ToLower(strings.TrimSpace(errText))
	if lower == "" {
		return ""
	}
	switch {
	case containsAny(lower, "connection error", "network", "econnreset", "timed out", "fetch failed"):
		return "provider_network"
	case containsAny(lower, "401", "403", "api key", "authentication"):
		return "provider_auth"
	case containsAny(lower, "429", "rate limit", "quota"):
		return "provider_quota"
	case containsAny(lower, "context window", "too many tokens", "context_overflow"):
		return "context_overflow"
	case containsAny(lower, "exited with error", "signal: killed", "exit status"):
		return "process_failure"
	default:
		return "agent_error"
	}
}

func containsAny(s string, substrings ...string) bool {
	for _, sub := range substrings {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
