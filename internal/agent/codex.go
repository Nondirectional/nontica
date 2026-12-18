package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A backend holds no live process or credentials. A run owns one transport,
// thread and turn, even when two runs use the same working directory.
type codexBackend struct{}

func NewCodexBackend() Backend { return codexBackend{} }

const (
	codexErrorMaxBytes  = 32 << 10
	codexStartupTimeout = 45 * time.Second
	codexInterruptGrace = 2 * time.Second
	codexSteerTimeout   = 30 * time.Second
)

type codexRun struct {
	rpc          *codexRPC
	thread, turn string
	messages     chan Message
	result       chan Result
	done         chan struct{}
	stopping     atomic.Bool
	terminal     atomic.Bool

	// Persistent-thread bookkeeping. confirmNeeded is set once a persistent
	// turn is submitted; confirmTurnID is the turn whose history must be
	// present before the state can move to confirmed.
	confirmNeeded bool
	confirmTurnID string

	mu      sync.Mutex
	nextID  int
	pending *codexSteer
}

type codexSteer struct {
	id       string
	consumed chan struct{}
}

func (codexBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	if strings.TrimSpace(prompt) == "" && len(opts.Images) == 0 {
		return nil, errors.New("codex prompt must not be empty")
	}
	if err := validateCodexSkill(opts.CodexSkill); err != nil {
		return nil, err
	}
	if _, err := codexThreadParams(opts); err != nil {
		return nil, err
	}
	if opts.CodexPersistent {
		if _, err := codexThreadPlanFor(opts); err != nil {
			return nil, err
		}
		if opts.OnCodexThread == nil {
			return nil, errors.New("codex persistent thread requires OnCodexThread")
		}
	}
	started := time.Now()
	var runCtx context.Context
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	startup, stopStartup := context.WithTimeout(runCtx, codexStartupTimeout)
	defer stopStartup()
	var guardArgs []string
	if opts.Source == "auto" {
		// Process-wide overrides apply only to this Run's own app-server.
		// They are installed before initialize so configure responses cannot
		// re-enable hooks, plugins, apps, extras or web search later.
		guardArgs = codexGuardArgs()
	}
	rpc, err := startCodexRPCWithEnv(startup, opts.ExecutablePath, opts.Cwd, filteredEnv(os.Environ(), "NONTICA_"), guardArgs)
	if err != nil {
		cancel()
		return nil, err
	}
	run := &codexRun{rpc: rpc, messages: make(chan Message, 256), result: make(chan Result, 1), done: make(chan struct{})}
	session := &Session{Pid: rpc.PID(), Messages: run.messages, Result: run.result, Supplement: run.steer,
		SupplementReady: func() bool { return !run.stopping.Load() }, TerminalObserved: run.terminal.Load}
	model, err := run.start(startup, prompt, opts)
	// Once the child exists, even setup failures go through the cleanup and
	// single-result path. A cancelled start must not acknowledge a live child.
	if err != nil {
		failure := codexFailure(Result{}, err)
		if startup.Err() != nil {
			failure = codexStopResult(failure, startup.Err())
		}
		cancel()
		run.finish(started, failure)
		return session, nil
	}
	go func() {
		defer cancel()
		result := run.consume(runCtx, model, opts)
		// Confirm the persisted turn while the app-server is still alive. A
		// failed read leaves the state at submitted for the next run to check;
		// the turn is never re-executed here.
		run.confirmPersistentThread(runCtx, opts)
		run.finish(started, result)
	}()
	return session, nil
}

func (run *codexRun) start(ctx context.Context, prompt string, opts ExecOptions) (string, error) {
	if opts.Source == "auto" {
		if err := checkCodexAutoConfig(ctx, run.rpc, opts.Cwd); err != nil {
			return "", err
		}
	}
	if !opts.CodexPersistent {
		return run.startTemporary(ctx, prompt, opts)
	}
	return run.startPersistent(ctx, prompt, opts)
}

// startTemporary is the 2/7 behaviour: an ephemeral thread unless the caller
// explicitly selected an existing id, with no persistence reports or history
// reads.
func (run *codexRun) startTemporary(ctx context.Context, prompt string, opts ExecOptions) (string, error) {
	method := "thread/start"
	if opts.CodexThreadID != "" {
		method = "thread/resume"
	}
	params, err := codexThreadParams(opts)
	if err != nil {
		return "", err
	}
	var response json.RawMessage
	if err = run.rpc.Call(ctx, method, params, &response); err != nil {
		return "", fmt.Errorf("%s: %w", method, err)
	}
	thread, model, err := checkCodexThread(opts, response)
	if err != nil {
		return "", err
	}
	if opts.Model != "" && opts.Model != model {
		return "", fmt.Errorf("codex selected model %q instead of requested %q", model, opts.Model)
	}
	turnOpts := opts
	turnOpts.Model = model
	input, err := codexTurnParams(thread, prompt, turnOpts)
	if err != nil {
		return "", err
	}
	if err = verifyCodexSkill(ctx, run.rpc, opts.Cwd, opts.CodexSkill); err != nil {
		return "", err
	}
	var start struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err = run.rpc.Call(ctx, "turn/start", input, &start); err != nil {
		return "", fmt.Errorf("turn/start: %w", err)
	}
	if start.Turn.ID == "" {
		return "", errors.New("codex turn/start returned no turn id")
	}
	run.thread, run.turn = thread, start.Turn.ID
	return model, nil
}

func (run *codexRun) startPersistent(ctx context.Context, prompt string, opts ExecOptions) (string, error) {
	plan, err := codexThreadPlanFor(opts)
	if err != nil {
		return "", err
	}
	if opts.OnCodexThread == nil {
		return "", errors.New("codex persistent thread requires OnCodexThread")
	}

	// Submitted/confirmed threads may already have executed a turn. Read the
	// persisted history before resuming the original id: a gone or empty
	// thread is reported lost; an in-progress turn blocks re-submission; any
	// other error stays diagnosable and never creates a silent new thread.
	if plan.checkHistory {
		summary, historyErr := codexThreadHistory(ctx, run.rpc, plan.threadID)
		if historyErr != nil {
			if errors.Is(historyErr, errCodexThreadNotFound) {
				return "", run.reportLost(ctx, opts, plan.threadID, historyErr)
			}
			return "", fmt.Errorf("verify codex thread history: %w", historyErr)
		}
		if summary.inProgress {
			return "", errCodexTurnInProgress
		}
		if !summary.hasHistory {
			return "", run.reportLost(ctx, opts, plan.threadID, nil)
		}
		// The reference is now confirmed. Report confirmed as its own step
		// before the independent submitted signal for this turn.
		if err = opts.OnCodexThread(ctx, plan.threadID, codexThreadConfirmed); err != nil {
			return "", fmt.Errorf("report codex thread confirmed: %w", err)
		}
	}

	threadOpts := opts
	threadOpts.CodexThreadID = plan.threadID
	method := "thread/resume"
	if plan.create {
		method = "thread/start"
	}
	params, err := codexThreadParams(threadOpts)
	if err != nil {
		return "", err
	}
	var response json.RawMessage
	if err = run.rpc.Call(ctx, method, params, &response); err != nil {
		if method == "thread/resume" && codexNotFoundMessage(err.Error()) {
			return "", run.reportLost(ctx, opts, plan.threadID, err)
		}
		return "", fmt.Errorf("%s: %w", method, err)
	}
	thread, model, err := checkCodexThread(threadOpts, response)
	if err != nil {
		return "", err
	}
	if opts.Model != "" && opts.Model != model {
		return "", fmt.Errorf("codex selected model %q instead of requested %q", model, opts.Model)
	}
	turnOpts := opts
	turnOpts.Model = model

	// A newly created thread first records candidate (no input yet, and an
	// empty candidate may be replaced). Validate the turn parameters before
	// reporting submitted: a local validation failure (for example an
	// unsupported image) must leave a fresh thread at candidate, not submitted.
	if plan.create {
		if err = opts.OnCodexThread(ctx, thread, codexThreadCandidate); err != nil {
			return "", fmt.Errorf("report codex thread candidate: %w", err)
		}
	}
	input, err := codexTurnParams(thread, prompt, turnOpts)
	if err != nil {
		return "", err
	}
	if err = verifyCodexSkill(ctx, run.rpc, opts.Cwd, opts.CodexSkill); err != nil {
		return "", err
	}
	// Every persistent run — created or resumed — reports submitted after the
	// input is validated and before turn/start. A reporting failure never
	// delivers the turn.
	if err = opts.OnCodexThread(ctx, thread, codexThreadSubmitted); err != nil {
		return "", fmt.Errorf("report codex thread submitted: %w", err)
	}
	var start struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err = run.rpc.Call(ctx, "turn/start", input, &start); err != nil {
		return "", fmt.Errorf("turn/start: %w", err)
	}
	if start.Turn.ID == "" {
		return "", errors.New("codex turn/start returned no turn id")
	}
	run.thread, run.turn = thread, start.Turn.ID
	run.confirmNeeded = true
	run.confirmTurnID = start.Turn.ID
	return model, nil
}

func codexFailure(result Result, err error) Result {
	result.Status = StatusFailed
	result.Error = codexBoundedText(err.Error(), codexErrorMaxBytes)
	switch {
	case errors.Is(err, errCodexSkillInvalid):
		result.FailureReason = "agent_error"
	case errors.Is(err, ErrCodexCatalogChanged):
		result.FailureReason = "runtime_recovery"
	case errors.Is(err, errCodexCapabilityUnsupported):
		result.FailureReason = "agent_error"
	case errors.Is(err, errCodexPolicyDenied):
		result.FailureReason = "agent_error"
	case errors.Is(err, ErrSessionUnrecoverable):
		result.FailureReason = SessionUnrecoverableReason
	case errors.Is(err, errCodexTurnInProgress):
		result.FailureReason = "session_turn_in_progress"
	default:
		result.FailureReason = classifyFailure(result.Error)
	}
	return result
}

func codexStopResult(result Result, cause error) Result {
	result.Error = cause.Error()
	result.Status = StatusAborted
	result.FailureReason = ""
	if errors.Is(cause, context.DeadlineExceeded) {
		result.Status = StatusTimeout
		result.FailureReason = "timeout"
	}
	return result
}

func (run *codexRun) finish(started time.Time, result Result) {
	run.stopping.Store(true)
	run.terminal.Store(true)
	close(run.done)
	if err := run.rpc.Close(); err != nil {
		result.Status = StatusCleanupUnconfirmed
		result.FailureReason = "cleanup_unconfirmed"
		result.Error = fmt.Sprintf("codex process cleanup: %v", err)
	}
	result.DurationMs = time.Since(started).Milliseconds()
	close(run.messages)
	run.result <- result
	close(run.result)
}

func (run *codexRun) consume(ctx context.Context, model string, opts ExecOptions) Result {
	idle := opts.IdleWatchdogTimeout
	if idle <= 0 {
		idle = defaultPiIdleWatchdog
	}
	watchdog := time.NewTimer(idle)
	defer watchdog.Stop()
	// The RPC reader dispatches responses independently of transcript delivery.
	// Stop forwarding if a slow consumer holds up cancellation.
	emit := func(msg Message) {
		select {
		case run.messages <- msg:
		case <-ctx.Done():
		}
	}
	events := newCodexEvents(run.thread, run.turn, model, emit, opts.OnContextUsage)
	cancelSignal := ctx.Done()
	var stopErr error
	var grace <-chan time.Time
	for {
		select {
		case event, ok := <-run.rpc.Notifications():
			if !ok {
				if stopErr != nil {
					return codexStopResult(events.Result(), stopErr)
				}
				err := run.rpc.Err()
				if err == nil {
					err = errors.New("unexpected EOF")
				}
				return codexFailure(events.Result(), fmt.Errorf("codex stream closed before turn/completed: %w", err))
			}
			run.observeSteer(event)
			final, err := events.Handle(event.Method, event.Params)
			if stopErr == nil && events.activity {
				watchdog.Reset(idle)
			}
			if err != nil {
				return codexFailure(events.Result(), err)
			}
			if final != nil {
				// A completed turn can win the interrupt race. A successful interrupt
				// response alone is never a terminal event.
				if final.Status == StatusAborted && stopErr != nil {
					return codexStopResult(*final, stopErr)
				}
				return *final
			}
			continue
		case <-cancelSignal:
			stopErr = ctx.Err()
		case <-watchdog.C:
			stopErr = context.DeadlineExceeded
		case <-grace:
			return codexStopResult(events.Result(), stopErr)
		}
		run.stopping.Store(true)
		watchdog.Stop()
		cancelSignal = nil
		grace = time.After(codexInterruptGrace)
		go run.interrupt()
	}
}

func (run *codexRun) interrupt() {
	ctx, cancel := context.WithTimeout(context.Background(), codexInterruptGrace)
	defer cancel()
	// The grace timer still enforces process cleanup on refusal or lost replies.
	_ = run.rpc.Call(ctx, "turn/interrupt", map[string]string{"threadId": run.thread, "turnId": run.turn}, nil)
}

// The RPC reply confirms acceptance. Only the matching clientId on the
// server's completed userMessage confirms actual delivery to this turn.
func (run *codexRun) steer(ctx context.Context, text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("empty codex supplement")
	}
	run.mu.Lock()
	if run.stopping.Load() || run.pending != nil {
		run.mu.Unlock()
		return errors.New("codex turn is stopping or another supplement is pending")
	}
	run.nextID++
	pending := &codexSteer{id: fmt.Sprintf("nontica-%d", run.nextID), consumed: make(chan struct{})}
	run.pending = pending
	run.mu.Unlock()
	defer func() { run.mu.Lock(); run.pending = nil; run.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, codexSteerTimeout)
	defer cancel()
	params := map[string]any{
		"threadId": run.thread, "expectedTurnId": run.turn, "clientUserMessageId": pending.id,
		"input": []map[string]string{{"type": "text", "text": text}},
	}
	var reply struct {
		TurnID string `json:"turnId"`
	}
	if err := run.rpc.Call(ctx, "turn/steer", params, &reply); err != nil {
		return fmt.Errorf("turn/steer: %w", err)
	}
	if reply.TurnID != run.turn {
		return errors.New("turn/steer returned a different turn")
	}
	select {
	case <-pending.consumed:
		return nil
	case <-run.done:
	case <-ctx.Done():
	}
	select {
	case <-pending.consumed:
		return nil
	default:
		return errors.New("codex did not confirm supplement consumption before the turn ended or timed out")
	}
}

func (run *codexRun) observeSteer(event codexNotification) {
	if event.Method != "item/completed" {
		return
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.pending == nil {
		return
	}
	var item struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
		Item     struct {
			Type     string `json:"type"`
			ClientID string `json:"clientId"`
		} `json:"item"`
	}
	if json.Unmarshal(event.Params, &item) != nil || item.ThreadID != run.thread || item.TurnID != run.turn ||
		item.Item.Type != "userMessage" || item.Item.ClientID != run.pending.id {
		return
	}
	select {
	case <-run.pending.consumed:
	default:
		close(run.pending.consumed)
	}
}
