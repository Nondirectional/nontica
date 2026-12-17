// Adapted from multica server/pkg/agent/pi.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// piBackend implements Backend by spawning the Pi CLI in RPC mode and parsing
// its JSONL event stream on stdout.
//
// The MVP fixes RPC mode: task steering and abort need the bidirectional
// protocol, and agent_settled gives an unambiguous terminal boundary.
//
// 采集粒度（12-09-run-load-more-count）：thinking_delta 经 pi_thinking.go 按行缓冲后
// 逐行转发（一行一条 Message，行内容含结尾 \n；thinking_end / turn_start / 流末
// flush 残余）；text 仍逐 delta 直发——text 是最终回复，打字机效果依赖逐 delta
// 的粒度，不能缓冲。
type piBackend struct{}

const (
	// piExitPipeDrainGrace lets buffered protocol events drain after the
	// runtime itself exits, before a descendant-held pipe is released.
	piExitPipeDrainGrace = 250 * time.Millisecond
	// piTerminateGrace is the SIGTERM-to-SIGKILL window during cancellation.
	piTerminateGrace = 2 * time.Second
	// piContextSampleFlushGrace bounds how long the settled path waits for an
	// in-flight get_session_stats write before closing stdin (12-13-context-
	// usage-ring). The write itself is ~40 bytes, so this only fires when the
	// child has stopped consuming stdin entirely.
	piContextSampleFlushGrace = 250 * time.Millisecond
	// defaultPiIdleWatchdog is the no-message safety net. It matches multica's
	// daemon default and is far below any reasonable task runtime.
	defaultPiIdleWatchdog = 2 * time.Hour
	// idleWatchdogTickInterval is how often the watchdog compares the last
	// protocol activity against its window.
	idleWatchdogTickInterval = 30 * time.Second
)

// awakeOrigin anchors the awake clock used by the idle watchdog.
//
// Liveness budgets must measure awake time, not wall time: nothing can run
// while the host is suspended, so slept time says nothing about whether Pi is
// hung. multica measures this through server/pkg/awakeclock, whose Linux
// implementation is Go's monotonic clock — it stops during suspend there and
// on macOS. On Windows the runtime monotonic clock keeps counting through
// sleep, and multica corrects it with GetTickCount64 minus
// QueryUnbiasedInterruptTime; this MVP targets Linux and omits that
// correction. awakeNow is a variable so tests can inject a fake clock.
var awakeOrigin = time.Now()

var awakeNow = func() time.Duration { return time.Since(awakeOrigin) }

// closePiReadPipe interrupts a scanner/copy blocked in Read before releasing
// the adapter's descriptor. The deadline matters on Unix, where Close from a
// different goroutine need not interrupt a syscall already in the kernel.
func closePiReadPipe(pipe io.ReadCloser) {
	if deadlinePipe, ok := pipe.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = deadlinePipe.SetReadDeadline(time.Now())
	}
	_ = pipe.Close()
}

// trySend never blocks the stream reader on a slow consumer.
func trySend(ch chan<- Message, msg Message) bool {
	select {
	case ch <- msg:
		return true
	default:
		// Channel full — drop the live event. Result.Output is accumulated
		// independently, so only live transcript consumers are affected.
		return false
	}
}

// logWriter adapts a *slog.Logger to an io.Writer for capturing stderr.
type logWriter struct {
	logger *slog.Logger
	prefix string
}

func newLogWriter(logger *slog.Logger, prefix string) *logWriter {
	return &logWriter{logger: logger, prefix: prefix}
}

func (w *logWriter) Write(p []byte) (int, error) {
	text := strings.TrimSpace(string(p))
	if text != "" {
		w.logger.Debug(w.prefix + text)
	}
	return len(p), nil
}

// runContext applies the configured execution deadline. A zero timeout leaves
// liveness entirely to the idle watchdog.
func runContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithCancel(ctx)
}

// buildPiArgs assembles the argv for a Pi RPC invocation.
//
//	--mode rpc          bidirectional JSONL protocol
//	--session <path>    session log file (created upfront) or --no-session
//	--no-extensions     no extensions at all: neither the daemon user's nor the
//	                    task directory's .pi/extensions load (they run JS
//	                    inside the pi process; --approve does not override this).
//	                    Dropped when InheritPiExtensions is set: pi then loads
//	                    the runtime user's extensions (~/.pi/agent/extensions,
//	                    settings packages) and the task directory's
//	                    .pi/extensions, their extension-implemented hooks, and
//	                    pi's builtin extensions (builtin:mcp, builtin:codemode,
//	                    ...).
//	--approve           trust the task directory's project-local resources:
//	                    user and project skills are auto-discovered, and the
//	                    repo's .pi/settings.json, prompts, SYSTEM.md and
//	                    APPEND_SYSTEM.md take effect. Deliberately not
//	                    configurable: the operator owns every repo nontica
//	                    runs against.
//	--no-mcp            don't connect user or project MCP servers (--approve
//	                    does not override this either). Dropped when the agent
//	                    carries MCP servers: -e builtin:mcp -e <unpacked
//	                    static extension> then connects exactly those and
//	                    nothing from mcp.json, because --no-extensions still
//	                    excludes every discovered extension. Also dropped when
//	                    InheritPiMCP is set and no nontica extension is
//	                    injected: pi then loads the daemon user's
//	                    ~/.pi/agent/mcp.json and the trusted task directory's
//	                    .pi/mcp.json on its own. That inherit branch emits
//	                    -e builtin:mcp as well, but only without
//	                    InheritPiExtensions: --no-extensions disables builtin
//	                    extensions too (resource-loader.js then loads only the
//	                    explicit -e list), so without the -e the builtin MCP
//	                    connector never loads and pi exposes no mcp support at
//	                    all. With extensions inherited the builtins load
//	                    anyway; the explicit -e is unnecessary (mergePaths
//	                    dedups it).
//	--model <selector>  model selector, passed through verbatim
//	--thinking <level>  per-agent reasoning level override
//	--append-system-prompt <file>  prompt files (task brief, agent
//	                    instruction), appended to Pi's system prompt in order
//
// The prompt is deliberately absent from argv; it arrives on stdin as a
// "prompt" command. ExtraArgs are appended last so callers can add provider
// flags without disturbing the daemon-owned protocol flags.
func buildPiArgs(opts ExecOptions) []string {
	args := []string{"--mode", "rpc"}
	if opts.SessionPath != "" {
		args = append(args, "--session", opts.SessionPath)
	} else {
		args = append(args, "--no-session")
	}
	if !opts.InheritPiExtensions {
		args = append(args, "--no-extensions")
	}
	args = append(args, "--approve")
	if opts.MCPExtensionPath != "" {
		args = append(args, "-e", "builtin:mcp", "-e", opts.MCPExtensionPath)
	} else if opts.InheritPiMCP {
		// --no-extensions reduces the extension load list to the explicit -e
		// paths, which excludes the builtin extensions too: inheriting the
		// runtime user's mcp.json therefore needs an explicit -e builtin:mcp
		// unless extensions are inherited as well — then pi discovers the
		// builtin on its own.
		if !opts.InheritPiExtensions {
			args = append(args, "-e", "builtin:mcp")
		}
	} else {
		args = append(args, "--no-mcp")
	}
	for _, path := range opts.ExtensionPaths {
		if path = strings.TrimSpace(path); path != "" {
			args = append(args, "-e", path)
		}
	}
	for _, skill := range opts.Skills {
		if skill = strings.TrimSpace(skill); skill != "" {
			args = append(args, "--skill", skill)
		}
	}
	if model := strings.TrimSpace(opts.Model); model != "" {
		args = append(args, "--model", model)
	}
	if opts.ThinkingLevel != "" {
		args = append(args, "--thinking", opts.ThinkingLevel)
	}
	for _, path := range opts.AppendSystemPrompts {
		if path == "" {
			continue
		}
		args = append(args, "--append-system-prompt", path)
	}
	args = append(args, opts.ExtraArgs...)
	return args
}

// ensurePiSessionFile creates an empty session file if one does not yet
// exist at path. Pi refuses to start when --session points at a missing file;
// paths that already exist (a resumed session) are left untouched.
func ensurePiSessionFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	return f.Close()
}

// userMessageFromStart turns Pi's message_start event into a user transcript
// row. ok is false for assistant messages and undecodable payloads.
func userMessageFromStart(raw json.RawMessage) (Message, bool) {
	msg := decodePiMessage(raw)
	if msg == nil || msg.Role != "user" {
		return Message{}, false
	}
	return Message{Type: MessageUser, Content: piUserMessageText(msg.Content)}, true
}

// filteredEnv drops every entry whose key carries prefix. The pi child
// must never inherit the daemon's own NONTICA_* config overrides
// (NONTICA_HUMAN_TOKEN / NONTICA_DAEMON_TOKEN / NONTICA_SERVER_URL): opts.Env
// is the single sanctioned NONTICA_* source, so a secret exported on the
// daemon process cannot be read back by a model running `env` in a task
// that never enabled the issue tools.
func filteredEnv(env []string, prefix string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); strings.HasPrefix(strings.ToUpper(key), prefix) || strings.EqualFold(key, "HUMAN_TOKEN") || strings.EqualFold(key, "DAEMON_TOKEN") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (b *piBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	// Pi trims piped stdin before building its initial message. Reject an empty
	// task here so whitespace-only input cannot turn into a successful process
	// with no turn and no output.
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("pi prompt must not be empty")
	}

	execName := opts.ExecutablePath
	if execName == "" {
		execName = "pi"
	}
	lookedUp, err := exec.LookPath(execName)
	if err != nil {
		return nil, fmt.Errorf("pi executable not found at %q: %w", execName, err)
	}
	if cleanupErr := checkPiCleanupSupport(); cleanupErr != nil {
		return nil, fmt.Errorf("pi process cleanup unavailable before start: %w", cleanupErr)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	sessionPath := opts.SessionPath
	var sessionLock *os.File
	if sessionPath != "" {
		if sessionErr := ensurePiSessionFile(sessionPath); sessionErr != nil {
			return nil, fmt.Errorf("pi session file: %w", sessionErr)
		}
		var locked bool
		sessionLock, locked, err = tryLockPiSessionFile(sessionPath)
		if err != nil {
			return nil, fmt.Errorf("pi session lock: %w", err)
		}
		if !locked {
			return nil, fmt.Errorf("pi session file %q is already in use by another execution", sessionPath)
		}
	}

	runCtx, cancel := runContext(ctx, opts.Timeout)
	processCtx, cancelProcess := context.WithCancel(runCtx)

	args := buildPiArgs(opts)
	cmd := exec.CommandContext(processCtx, lookedUp, args...)
	// The joined cleanup below owns SIGTERM, escalation and pipe release.
	cmd.Cancel = func() error { return nil }
	cmd.WaitDelay = 10 * time.Second
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	// opts.Env carries the run's config (e.g. the NONTICA_* variables the
	// static extensions read); the agent layer never invents names. The
	// daemon's own NONTICA_* config overrides (NONTICA_HUMAN_TOKEN etc.) are
	// stripped first: opts.Env is the only sanctioned NONTICA_* source for
	// the child, so a secret set on the daemon process cannot leak into
	// every pi run through os.Environ().
	cmd.Env = append(filteredEnv(os.Environ(), "NONTICA_"), opts.Env...)
	configureProcessGroup(cmd)

	releaseOnError := func() {
		releasePiSessionFileLock(sessionLock)
		cancelProcess()
		cancel()
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		releaseOnError()
		return nil, fmt.Errorf("pi stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		closePiReadPipe(stdout)
		releaseOnError()
		return nil, fmt.Errorf("pi stdin pipe: %w", err)
	}
	var closeStdinOnce sync.Once
	closeStdin := func() { closeStdinOnce.Do(func() { _ = stdin.Close() }) }
	// Own stderr directly instead of letting os/exec hide it behind a copy
	// goroutine: an escaped descendant can inherit stderr too, and cleanup must
	// be able to release every read that could hold Result finalization open.
	stderrRead, err := cmd.StderrPipe()
	if err != nil {
		closeStdin()
		closePiReadPipe(stdout)
		releaseOnError()
		return nil, fmt.Errorf("pi stderr pipe: %w", err)
	}
	var stderrWatch io.Writer = newLogWriter(logger, "[pi:stderr] ")
	// Extensions can print configuration errors with all MCP environment values.
	if opts.MCPExtensionPath != "" {
		stderrWatch = io.Discard
	}

	if err := cmd.Start(); err != nil {
		closeStdin()
		closePiReadPipe(stdout)
		closePiReadPipe(stderrRead)
		releaseOnError()
		return nil, fmt.Errorf("start pi: %w", err)
	}
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(stderrWatch, stderrRead)
		close(stderrDone)
	}()
	cleanup := newPiRunCleanup(cmd)
	closePipes := func() {
		closePiReadPipe(stdout)
		closePiReadPipe(stderrRead)
	}
	finishCleanup := func() error {
		return cleanup.finish(cmd, closeStdin, closePipes, piTerminateGrace)
	}

	logger.Info("pi started", "pid", cmd.Process.Pid, "cwd", opts.Cwd, "model", opts.Model)

	supplements := newPiSupplementSession(stdin)
	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)
	turnErrors := newPiTurnErrorGuard(defaultPiTurnErrorGrace, func() {
		logger.Info("pi turn error recovery grace expired; stopping runtime")
		cancelProcess()
	})

	// Context sampling (12-13-context-usage-ring): pi owns the only correct
	// answer to "how full is the context window" (get_session_stats →
	// contextUsage, which accounts for compaction and trailing messages). Ask
	// once the session is restored and after every assistant turn; the answer
	// arrives as a `response` event and is handed to OnContextUsage.
	//
	// The write runs on its own goroutine: the stdout reader must never block on
	// a stdin pipe that a child blocked on a full stdout buffer cannot drain.
	// sampleWG tracks those writes so the settled path can flush them before it
	// closes stdin (see below).
	var sampleWG sync.WaitGroup
	requestContextSample := func() {
		if opts.OnContextUsage == nil {
			return
		}
		sampleWG.Add(1)
		go func() {
			defer sampleWG.Done()
			if err := supplements.write(processCtx, map[string]string{"type": "get_session_stats"}); err != nil {
				logger.Debug("context usage sample request failed", "error", err)
			}
		}()
	}
	// flushContextSamples waits (bounded) for in-flight sample writes. Without
	// it the last turn_end's request can lose a race with closeStdin: pi emits
	// turn_end / agent_end / agent_settled in one burst, the isSettled branch
	// below closes stdin microseconds later, and pi exits on EOF — the final
	// sample would never be asked for, leaving the UI one turn behind.
	flushContextSamples := func(wait time.Duration) {
		done := make(chan struct{})
		go func() {
			sampleWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(wait):
		}
	}

	lastActivity := new(atomic.Int64)
	lastActivity.Store(int64(awakeNow()))
	idleWindow := opts.IdleWatchdogTimeout
	if idleWindow <= 0 {
		idleWindow = defaultPiIdleWatchdog
	}
	go runPiIdleWatchdog(processCtx, idleWindow, lastActivity, turnErrors.terminalObserved, cancelProcess, logger)

	// Write concurrently with stdout consumption. A large prompt can fill the
	// stdin pipe while the child fills stdout; serialising those operations can
	// deadlock both processes. RPC keeps stdin open until agent_settled.
	//
	// The frame is a struct rather than map[string]string so the optional
	// images[] array has a typed home (12-13-conversation-attachments);
	// `omitempty` keeps a text-only turn free of the key, so pi sees the same
	// command it always has.
	promptCommand := promptFrame{
		ID:      "initial-prompt",
		Type:    "prompt",
		Message: prompt,
		Images:  opts.Images,
	}
	writeErrCh := make(chan error, 1)
	go func() {
		err := supplements.write(processCtx, promptCommand)
		if err != nil {
			cancelProcess()
		}
		writeErrCh <- err
	}()

	go func() {
		select {
		case <-processCtx.Done():
			_ = finishCleanup()
		case <-cleanup.exited:
			// Descendants can inherit stdout after a successful parent exit.
			// Allow buffered protocol events to drain before ending that read.
			// In-flight tool accounting below decides whether termination is
			// required.
			if pipe, ok := stdout.(interface{ SetReadDeadline(time.Time) error }); ok {
				_ = pipe.SetReadDeadline(time.Now().Add(piExitPipeDrainGrace))
			}
			select {
			case <-processCtx.Done():
				_ = finishCleanup()
			case <-cleanup.done:
			}
		case <-cleanup.done:
		}
	}()

	go func() {
		defer supplements.stop()
		defer func() { releasePiSessionFileLock(sessionLock) }()
		defer cancelProcess()
		defer cancel()
		defer close(msgCh)
		defer close(resCh)

		startTime := time.Now()
		var output strings.Builder
		finalStatus := StatusCompleted
		var finalError string
		usage := make(map[string]TokenUsage)

		scanner := newAgentStreamScanner(stdout)
		var textBuffer strings.Builder
		// thinking 的按行缓冲（pi_thinking.go）：攒满一整行（含结尾 \n）才发一条
		// Message，把「每 delta 一行」的 DB 行数降一个数量级。
		var thinkingBuffer strings.Builder

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var evt piStreamEvent
			if err := json.Unmarshal([]byte(line), &evt); err != nil {
				continue
			}
			// Every parseable protocol record counts as activity. The daemon's
			// watchdog sees the Messages this backend forwards; refreshing here
			// also covers records that only advance protocol state.
			lastActivity.Store(int64(awakeNow()))

			if response := piExtensionDialogResponse([]byte(line)); response != nil {
				// A dialog can arrive while the initial prompt is still being
				// written. Keep stdout draining independently of stdin writes.
				go func() {
					if err := supplements.write(processCtx, response); err != nil {
						cancelProcess()
					}
				}()
			}
			if err := supplements.observe([]byte(line)); err != nil {
				finalStatus = StatusFailed
				finalError = err.Error()
				supplements.stop()
				closeStdin()
			}
			if supplements.isSettled() {
				// Let an in-flight context sample reach pi before stdin closes:
				// 40 bytes are already inside the pipe buffer, and pi answers
				// while it still drains stdout. Bounded so a pathological child
				// that stopped reading stdin cannot wedge the reader here.
				flushContextSamples(piContextSampleFlushGrace)
				supplements.stop()
				closeStdin()
			}
			turnErrors.observeEvent(evt.Type)
			cleanup.observe(evt.Type)

			switch evt.Type {
			case "agent_settled":
				// No context sample here on purpose: the loop closes stdin as soon as
				// pi reports settled (the isSettled block above), so a late write
				// would race the close. The final turn_end already carries the final
				// estimate — there is nothing settled would add.
				if evt.Aborted && finalStatus == StatusCompleted {
					finalStatus = StatusAborted
					finalError = "pi execution aborted"
				}

			case "agent_start":
				// Deliberately silent: agent_start is a protocol boundary only. The
				// idle watchdog refreshes lastActivity per parsed record (the
				// lastActivity.Store above), so it never depended on a forwarded row,
				// and a status row here rendered as a meaningless「执行过程 · 共 1 条 /
				// running」block in every tool-less turn (12-02-drop-running-status-row).
				// It is however the first point where pi has the session loaded, so
				// it is where the run's initial context sample is taken.
				requestContextSample()

			case "message_start":
				// Report the text Pi actually started processing as a user row so
				// the transcript shows what the user asked. Input handlers may
				// rewrite a steer; handled (consumed) steers produce no user
				// message at all.
				if msg, ok := userMessageFromStart(evt.Message); ok {
					trySend(msgCh, msg)
				}

			case "turn_start":
				// 先 flush 上一轮未闭合的 thinking 行，再做重置：flush 会把残余作为
				// Message 发出，若放在 Reset 之后，上一轮最后一行没等到 \n 的思考就
				// 被直接清掉、不会出现在转录里。（text 的 Reset 直接丢弃残余是既有
				// 行为——最终回复只保留最后一轮——保持不动。）
				for _, line := range flushPiThinkingLines(&thinkingBuffer) {
					trySend(msgCh, Message{Type: MessageThinking, Content: line})
				}
				// Retain only the final turn's text: the last assistant turn is
				// the task's answer, earlier turns are intermediate work.
				output.Reset()
				textBuffer.Reset()

			case "message_update":
				if evt.AssistantMessageEvent == nil {
					break
				}
				switch evt.AssistantMessageEvent.Type {
				case "text_delta":
					if d := drainPiTextBuffer(&textBuffer, evt.AssistantMessageEvent.Delta); d != "" {
						output.WriteString(d)
						trySend(msgCh, Message{Type: MessageText, Content: d})
					}
				case "thinking_delta":
					// 按行缓冲：drainPiThinkingLines 攒满一整行才返回并发送，残余留在
					// thinkingBuffer 等下一个 delta（12-09，替代此前的逐 delta 直发）。
					if d := evt.AssistantMessageEvent.Delta; d != "" {
						for _, line := range drainPiThinkingLines(&thinkingBuffer, d) {
							trySend(msgCh, Message{Type: MessageThinking, Content: line})
						}
					}
				case "thinking_end":
					// 一个思考块结束，把没等到 \n 的最后一行补发出去。pi 的 thinking_end
					// 事件还带权威完整 content，但这里刻意不读它、也不给
					// piAssistantMessageEvent 加字段：task_message 是 append-only，无法用
					// 它覆盖已入库的行，只把它当 flush 信号（见 pi_thinking.go 文件头，D2）。
					for _, line := range flushPiThinkingLines(&thinkingBuffer) {
						trySend(msgCh, Message{Type: MessageThinking, Content: line})
					}
				}

			case "tool_execution_start":
				var params map[string]any
				if len(evt.Args) > 0 {
					_ = json.Unmarshal(evt.Args, &params)
				}
				trySend(msgCh, Message{
					Type:   MessageToolUse,
					Tool:   evt.ToolName,
					CallID: evt.ToolCallID,
					Input:  params,
				})

			case "tool_execution_end":
				trySend(msgCh, Message{
					Type:    MessageToolResult,
					Tool:    evt.ToolName,
					CallID:  evt.ToolCallID,
					Output:  decodePiResult(evt.Result),
					IsError: evt.IsError,
				})

			case "turn_end":
				msg := decodePiMessage(evt.Message)
				if msg == nil {
					break
				}
				if msg.Usage != nil {
					model := msg.Model
					if model == "" {
						model = opts.Model
					}
					if model == "" {
						model = "unknown"
					}
					u := usage[model]
					u.Input += msg.Usage.Input
					u.Output += msg.Usage.Output
					u.CacheRead += msg.Usage.CacheRead
					u.CacheWrite += msg.Usage.CacheWrite
					usage[model] = u
				}
				// A turn Pi ends on an error is only terminal when nothing
				// follows it. Pi emits the same stopReason before an automatic
				// retry, and turn_start clears this, so a later successful turn
				// leaves nothing behind.
				if msg.StopReason == "error" {
					turnError := msg.ErrorMessage
					if turnError == "" {
						turnError = "pi ended the turn with an error"
					}
					turnErrors.record(turnError)
				} else {
					// A successful terminal turn is positive recovery evidence
					// even if a future Pi version omits the expected turn_start.
					turnErrors.clear()
				}
				// turn_end is the only boundary where an assistant message has
				// landed, so the context estimate is stable here (12-13).
				requestContextSample()

			case "agent_end":
				// agent_end closes the run, and its last assistant message holds
				// the run's terminal state. Pi can report a failure raised
				// outside a model stream only here: no turn_end, no error event.
				// Record it like a turn_end error, so automatic retry or a later
				// successful turn still clears it.
				msg := lastPiAssistantMessage(evt.Messages)
				if msg == nil || msg.StopReason != "error" {
					break
				}
				runError := msg.ErrorMessage
				if runError == "" {
					runError = "pi ended the run with an error"
				}
				turnErrors.record(runError)

			case "response":
				// get_session_stats answers as {type:"response", command:...}; the
				// prompt/steer replies are matched by id in piSupplementSession,
				// so the command name is enough to tell this one apart.
				if evt.Command == "get_session_stats" && evt.Success && opts.OnContextUsage != nil {
					if sampled, ok := decodePiContextUsage(evt.Data); ok {
						opts.OnContextUsage(sampled)
					}
				}

			case "error":
				errText := decodePiString(evt.Message)
				trySend(msgCh, Message{Type: MessageError, Content: errText})
				if finalStatus == StatusCompleted {
					finalStatus = StatusFailed
					finalError = errText
				}

			case "auto_retry_end":
				if evt.Success {
					turnErrors.clear()
				} else if finalStatus == StatusCompleted {
					finalStatus = StatusFailed
					if evt.FinalError != "" {
						finalError = evt.FinalError
					} else {
						finalError = "pi exhausted automatic retries"
					}
				}
			}
		}

		scanErr := scanner.Err()
		if scanErr == nil && !supplements.isSettled() && processCtx.Err() == nil && finalStatus == StatusCompleted {
			// A clean stdout EOF before agent_settled is not a successful run:
			// Pi exited while it still had automatic work to report.
			finalStatus = StatusFailed
			finalError = "pi RPC exited before agent_settled"
		}
		if errors.Is(scanErr, os.ErrDeadlineExceeded) {
			select {
			case <-cleanup.exited:
				// This deadline only releases an inherited pipe after the
				// runtime's own exit; all available events were consumed.
				scanErr = nil
			default:
			}
		}
		if scanErr != nil {
			// Scanner stopped consuming stdout. Close the pipe before Wait so Pi,
			// still writing an oversized event, cannot deadlock on the full OS
			// pipe; the scanner error remains the primary failure.
			closePiReadPipe(stdout)
		}
		if d := flushPiTextBuffer(&textBuffer); d != "" {
			output.WriteString(d)
			trySend(msgCh, Message{Type: MessageText, Content: d})
		}
		// 流末兜底：pi 可能不发 thinking_end（agent_end / error 结束流），把仍留在
		// 缓冲里的未闭合思考行补发，保证转录无损。
		for _, line := range flushPiThinkingLines(&thinkingBuffer) {
			trySend(msgCh, Message{Type: MessageThinking, Content: line})
		}

		// Do not reap the root before the cancellation owner releases its numeric
		// process group: an unreaped root prevents PGID reuse during cleanup.
		if scanErr == nil && cleanup.tools.Load() == 0 && processCtx.Err() == nil {
			if piCanObserveRuntimeExit && !piRuntimeExited(cmd) {
				select {
				case <-cleanup.exited:
				case <-processCtx.Done():
				}
			}
			// Read any final stderr before complete closes the pipe. A descendant
			// may still hold the write end.
			drain := time.NewTimer(piExitPipeDrainGrace)
			select {
			case <-stderrDone:
			case <-processCtx.Done():
			case <-drain.C:
			}
			drain.Stop()
		}
		var cleanupErr error
		if scanErr != nil || cleanup.tools.Load() > 0 || processCtx.Err() != nil {
			cleanupErr = finishCleanup()
		} else {
			cleanupErr = cleanup.complete(closeStdin, closePipes)
		}
		<-stderrDone

		waitErr := cmd.Wait()
		releaseProcessGroup(cmd)
		duration := time.Since(startTime)
		lastTurnError, turnErrorGraceExpired := turnErrors.finish()
		if cleanupErr == nil {
			cleanupErr = cleanup.toolOwnershipError()
		}

		// Wait closes the process pipes, so a prompt write still blocked when the
		// child exited has returned by now. The writer sends exactly once.
		writeErr := <-writeErrCh
		authoritativeTerminal := false

		if runCtx.Err() == context.DeadlineExceeded {
			finalStatus = StatusTimeout
			finalError = fmt.Sprintf("pi timed out after %s", opts.Timeout)
		} else if runCtx.Err() == context.Canceled {
			if lastTurnError != "" {
				// A daemon watchdog or user cancellation must not replace a
				// provider failure Pi had already reported with a generic
				// local cancellation. The daemon can then persist and
				// classify the original provider message.
				finalStatus = StatusFailed
				finalError = lastTurnError
				authoritativeTerminal = true
			} else {
				finalStatus = StatusAborted
				finalError = "execution cancelled"
			}
		} else if turnErrorGraceExpired {
			finalStatus = StatusFailed
			finalError = lastTurnError
			authoritativeTerminal = true
		} else if scanErr != nil && finalStatus == StatusCompleted {
			// The unread rest of the stream may hold the run's terminal state
			// (agent_end repeats every message of the run, so it is the line
			// most likely to overflow), so the run cannot count as a success.
			// Ranked above waitErr: closing stdout is what made Pi exit.
			authoritativeTerminal = true
			finalStatus = StatusFailed
			finalError = fmt.Sprintf("pi stdout read error: %v", scanErr)
			if lastTurnError != "" {
				finalError = lastTurnError + "; " + finalError
			}
		} else if waitErr != nil && finalStatus == StatusCompleted {
			authoritativeTerminal = true
			finalStatus = StatusFailed
			// Prefer the turn's provider message over the process exit code:
			// Pi exits 1 after stopReason=error, and reporting only "exit
			// status 1" would classify a transient provider failure as
			// process_failure. Keep the exit status as a suffix so a genuine
			// crash is still visible.
			if lastTurnError != "" {
				finalError = fmt.Sprintf("%s; pi exited with error: %v", lastTurnError, waitErr)
			} else {
				finalError = fmt.Sprintf("pi exited with error: %v", waitErr)
			}
		} else if writeErr != nil && finalStatus == StatusCompleted {
			authoritativeTerminal = true
			finalStatus = StatusFailed
			finalError = fmt.Sprintf("pi prompt write failed: %v", writeErr)
		} else if lastTurnError != "" && finalStatus == StatusCompleted {
			authoritativeTerminal = true
			// Pi exits 0 after a turn it could not complete and did not retry,
			// and emits neither an error event nor auto_retry_end. Without this
			// the run reports success with no output.
			finalStatus = StatusFailed
			finalError = lastTurnError
		} else if runCtx.Err() == nil {
			authoritativeTerminal = true
		}

		if cleanupErr != nil {
			finalStatus = StatusCleanupUnconfirmed
			finalError = fmt.Sprintf("pi process cleanup unconfirmed: %v; background processes may still be running. Check them before manually rerunning this task. %s", cleanupErr, finalError)
			authoritativeTerminal = true
		}

		failureReason := ""
		switch finalStatus {
		case StatusTimeout:
			failureReason = "timeout"
		case StatusCleanupUnconfirmed:
			failureReason = "cleanup_unconfirmed"
		case StatusFailed:
			failureReason = classifyFailure(finalError)
			if failureReason == "" {
				failureReason = "agent_error"
			}
		}

		logger.Info("pi finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())
		// Publish the authoritative terminal boundary before Result. The daemon
		// uses this ordering to let an already-observed provider failure outrank
		// a watchdog cancellation that raced with adapter finalization.
		if authoritativeTerminal {
			turnErrors.markTerminal()
		}

		// Publish the terminal result only after the transcript is available to
		// a follow-up run. The result channel is buffered, so relying on a defer
		// would let the receiver race ahead and spuriously treat the session as
		// still busy after Pi had already exited.
		releasePiSessionFileLock(sessionLock)
		sessionLock = nil
		resCh <- Result{
			Status:        finalStatus,
			Output:        output.String(),
			Error:         finalError,
			DurationMs:    duration.Milliseconds(),
			SessionID:     sessionPath,
			Usage:         usage,
			FailureReason: failureReason,
		}
	}()

	return &Session{
		Pid:              cmd.Process.Pid,
		Messages:         msgCh,
		Result:           resCh,
		Supplement:       supplements.send,
		SupplementReady:  supplements.ready,
		TerminalObserved: turnErrors.terminalObserved,
	}, nil
}

// runPiIdleWatchdog force-stops a run whose event stream has been silent for
// the whole window. It measures awake time, not wall time, and never fires
// once the result goroutine has published a terminal boundary.
func runPiIdleWatchdog(ctx context.Context, window time.Duration, lastActivity *atomic.Int64, terminalObserved func() bool, stop func(), logger *slog.Logger) {
	ticker := time.NewTicker(idleWatchdogTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if terminalObserved != nil && terminalObserved() {
				return
			}
			idleFor := awakeNow() - time.Duration(lastActivity.Load())
			if idleFor < window {
				continue
			}
			logger.Warn("pi idle watchdog firing: no agent activity, force-stopping run",
				"idle_for", idleFor.Round(time.Second).String(),
				"threshold", window.String(),
			)
			stop()
			return
		}
	}
}

// ── Pi event types ──

// promptFrame is the RPC command that starts a turn: the initial prompt plus
// (since 12-13-conversation-attachments) any images the user attached, which
// pi forwards to the provider as multimodal content blocks. The `images` key
// is omitted when there are none, and the field order matches the alphabetical
// key order the former map[string]string] produced (id/message/type), so a
// text-only turn sends byte-for-byte the command it always did.
type promptFrame struct {
	ID      string         `json:"id"`
	Message string         `json:"message"`
	Type    string         `json:"type"`
	Images  []ImageContent `json:"images,omitempty"`
}

// piStreamEvent is the union of fields we consume from Pi's JSONL event
// stream. Fields that can be either string or object across event types
// (e.g. `message`, `result`) are held as json.RawMessage and decoded on
// demand by the switch arms.
type piStreamEvent struct {
	Type    string `json:"type"`
	Aborted bool   `json:"aborted,omitempty"`

	// message_update
	AssistantMessageEvent *piAssistantMessageEvent `json:"assistantMessageEvent,omitempty"`

	// tool_execution_start / tool_execution_end
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	IsError    bool            `json:"isError,omitempty"`

	// error: Message is a string. turn_end: Message is an object.
	Message json.RawMessage `json:"message,omitempty"`

	// agent_end: the messages the agent run produced, oldest first.
	Messages json.RawMessage `json:"messages,omitempty"`

	// auto_retry_end
	Success    bool   `json:"success,omitempty"`
	FinalError string `json:"finalError,omitempty"`

	// response: get_session_stats (12-13). Data is the command's payload.
	Command string          `json:"command,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type piAssistantMessageEvent struct {
	Type  string `json:"type"`
	Delta string `json:"delta,omitempty"`
}

type piMessage struct {
	Role    string          `json:"role,omitempty"`
	Content json.RawMessage `json:"content,omitempty"` // only consumed for message_start role=user
	Model   string          `json:"model,omitempty"`
	Usage   *piUsage        `json:"usage,omitempty"`

	// turn_end carries the terminal state of the turn, and agent_end's last
	// assistant message that of the run. Pi sets StopReason to "error" for a
	// provider call it could not complete, whether or not it goes on to retry,
	// and puts the provider's message in ErrorMessage.
	StopReason   string `json:"stopReason,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

type piUsage struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CacheRead   int64 `json:"cacheRead"`
	CacheWrite  int64 `json:"cacheWrite"`
	TotalTokens int64 `json:"totalTokens"`
}

// piContextUsage is the contextUsage block of a get_session_stats response.
// Tokens and percent are null right after compaction until a fresh assistant
// response lands; ContextWindow is absent when no model is known.
type piContextUsage struct {
	Tokens        *int64   `json:"tokens"`
	ContextWindow *int64   `json:"contextWindow"`
	Percent       *float64 `json:"percent"`
}

// decodePiContextUsage extracts the contextUsage block from a
// get_session_stats response. ok is false when the response carries no
// contextUsage at all (no model or no context window known): there is then
// nothing to report, and the UI keeps whatever it had.
func decodePiContextUsage(raw json.RawMessage) (ContextUsage, bool) {
	if len(raw) == 0 {
		return ContextUsage{}, false
	}
	var data struct {
		ContextUsage *piContextUsage `json:"contextUsage"`
	}
	if err := json.Unmarshal(raw, &data); err != nil || data.ContextUsage == nil {
		return ContextUsage{}, false
	}
	return ContextUsage{Tokens: data.ContextUsage.Tokens, Window: data.ContextUsage.ContextWindow}, true
}

func decodePiMessage(raw json.RawMessage) *piMessage {
	if len(raw) == 0 {
		return nil
	}
	var m piMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return &m
}

// lastPiAssistantMessage returns the newest assistant message in agent_end's
// messages, or nil when there is none. Messages are decoded one at a time so
// an unexpected shape elsewhere in the run cannot hide the last one.
func lastPiAssistantMessage(raw json.RawMessage) *piMessage {
	var messages []json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if m := decodePiMessage(messages[i]); m != nil && m.Role == "assistant" {
			return m
		}
	}
	return nil
}

func decodePiString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.Trim(string(raw), `"`)
}

func decodePiResult(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}
