package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Persisted thread states. A fresh thread has no id. A candidate only proves
// that a reference was written; no input was submitted, so an empty thread can
// be rebuilt. Once submitted, a turn may have executed and history must be
// read before the thread is resumed. Confirmed means that check already passed
// in an earlier run. Lost is reported only when a recovery proved the history
// is gone; it never auto-creates a thread, and a manual reopen resets to fresh.
const (
	codexThreadFresh     = "fresh"
	codexThreadCandidate = "candidate"
	codexThreadSubmitted = "submitted"
	codexThreadConfirmed = "confirmed"
	codexThreadLost      = "lost"

	// SessionUnrecoverableReason is the server-facing failure reason for a
	// thread whose history is provably gone. The server stops retrying and
	// waits for a manual reopen instead of silently starting a new thread.
	SessionUnrecoverableReason = "session_unrecoverable"

	// codexThreadConfirmTimeout bounds the post-turn history read and the
	// confirmation/lost callback together. The daemon's whole cancellation
	// budget is 10s, and process-group cleanup still needs its own grace, so
	// keep this share at ~2s.
	codexThreadConfirmTimeout = 2 * time.Second
)

var (
	// ErrSessionUnrecoverable is returned only when thread/read proves that a
	// thread is missing or empty. Transport, permission and other transient
	// failures keep their own diagnosable errors. Callers that receive it from
	// Execute should report FailureReason "session_unrecoverable" instead of
	// "agent_error".
	ErrSessionUnrecoverable = errors.New("session_unrecoverable: codex thread history is gone")
	errCodexThreadNotFound  = errors.New("codex thread does not exist")
	// errCodexTurnInProgress blocks resubmitting a turn whose predecessor is
	// still in progress: the previous process died mid-turn and re-sending the
	// same prompt would duplicate work.
	errCodexTurnInProgress = errors.New("codex thread has a turn still in progress; refusing to resubmit")
)

// codexThreadPlan is the decision taken before any thread RPC. create selects
// thread/start; otherwise thread/resume is used. checkHistory enforces the
// read-before-resume rule for submitted/confirmed threads.
type codexThreadPlan struct {
	state        string
	threadID     string
	create       bool
	checkHistory bool
}

// codexThreadPlanFor resolves a persisted state conservatively. An id with an
// empty state is submitted rather than fresh because it may already have run.
// Lost is terminal: it never auto-creates a thread; only an explicit reopen
// (which sets the state to fresh outside this backend) starts a new one.
// Submitted/confirmed require an existing id, otherwise fail closed.
func codexThreadPlanFor(opts ExecOptions) (codexThreadPlan, error) {
	state := strings.ToLower(strings.TrimSpace(opts.CodexThreadState))
	id := strings.TrimSpace(opts.CodexThreadID)
	if state == "" {
		if id == "" {
			state = codexThreadFresh
		} else {
			state = codexThreadSubmitted
		}
	}
	switch state {
	case codexThreadFresh, codexThreadCandidate:
		// A candidate is proven to have no submitted turn. Resuming an empty
		// thread across processes often fails, so create a new thread and
		// report a replacement candidate, exactly like fresh. The server
		// accepts replacing an empty candidate reference.
		return codexThreadPlan{state: state, create: true}, nil
	case codexThreadLost:
		return codexThreadPlan{}, fmt.Errorf("%w: manual reopen required", ErrSessionUnrecoverable)
	case codexThreadSubmitted, codexThreadConfirmed:
		if id == "" {
			return codexThreadPlan{}, fmt.Errorf("codex thread state %s requires an id", state)
		}
		return codexThreadPlan{state: state, threadID: id, checkHistory: true}, nil
	default:
		if id == "" {
			return codexThreadPlan{}, fmt.Errorf("unknown codex thread state %q requires an id", state)
		}
		return codexThreadPlan{state: state, threadID: id, checkHistory: true}, nil
	}
}

type codexThreadTurn struct {
	ID     string
	Status string
	Items  int
}

// readCodexThreadTurns reads persisted turns with thread/read includeTurns.
// A structured not-found answer is tagged so callers can distinguish a gone
// thread from a transport or permission failure.
func readCodexThreadTurns(ctx context.Context, rpc *codexRPC, threadID string) ([]codexThreadTurn, error) {
	var response json.RawMessage
	params := map[string]any{"threadId": threadID, "includeTurns": true}
	if err := rpc.Call(ctx, "thread/read", params, &response); err != nil {
		if codexNotFoundMessage(err.Error()) {
			return nil, fmt.Errorf("%w: %s", errCodexThreadNotFound, err)
		}
		return nil, fmt.Errorf("thread/read: %w", err)
	}
	var envelope struct {
		Thread json.RawMessage `json:"thread"`
	}
	if err := json.Unmarshal(response, &envelope); err != nil {
		return nil, fmt.Errorf("decode codex thread/read: %w", err)
	}
	rawThread := bytes.TrimSpace(envelope.Thread)
	if len(rawThread) == 0 || bytes.Equal(rawThread, []byte("null")) {
		return nil, errors.New("codex thread/read response has no thread")
	}
	var thread struct {
		ID    *string         `json:"id"`
		Turns json.RawMessage `json:"turns"`
	}
	if err := json.Unmarshal(rawThread, &thread); err != nil {
		return nil, fmt.Errorf("decode codex thread/read thread: %w", err)
	}
	wantID := strings.TrimSpace(threadID)
	if thread.ID == nil || strings.TrimSpace(*thread.ID) == "" {
		return nil, errors.New("codex thread/read response has no thread.id")
	}
	if gotID := strings.TrimSpace(*thread.ID); gotID != wantID {
		return nil, fmt.Errorf("codex thread/read thread.id = %q, want %q", gotID, wantID)
	}
	rawTurns := bytes.TrimSpace(thread.Turns)
	if len(rawTurns) == 0 || bytes.Equal(rawTurns, []byte("null")) {
		return nil, errors.New("codex thread/read response has no turns array")
	}
	if rawTurns[0] != '[' {
		return nil, errors.New("codex thread/read turns is not an array")
	}
	var decodedTurns []struct {
		ID     *string         `json:"id"`
		Status *string         `json:"status"`
		Items  json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rawTurns, &decodedTurns); err != nil {
		return nil, fmt.Errorf("decode codex thread/read turns: %w", err)
	}
	turns := make([]codexThreadTurn, 0, len(decodedTurns))
	for _, turn := range decodedTurns {
		if turn.ID == nil || strings.TrimSpace(*turn.ID) == "" {
			return nil, errors.New("codex thread/read turn has no id")
		}
		if turn.Status == nil || strings.TrimSpace(*turn.Status) == "" {
			return nil, errors.New("codex thread/read turn has no status")
		}
		rawItems := bytes.TrimSpace(turn.Items)
		if len(rawItems) == 0 || bytes.Equal(rawItems, []byte("null")) || rawItems[0] != '[' {
			return nil, errors.New("codex thread/read turn has no items array")
		}
		var items []json.RawMessage
		if err := json.Unmarshal(rawItems, &items); err != nil {
			return nil, fmt.Errorf("decode codex thread/read turn items: %w", err)
		}
		turns = append(turns, codexThreadTurn{ID: *turn.ID, Status: *turn.Status, Items: len(items)})
	}
	return turns, nil
}

// codexThreadHistorySummary classifies a thread before resuming it.
type codexThreadHistorySummary struct {
	hasHistory bool
	inProgress bool
}

func codexThreadHistory(ctx context.Context, rpc *codexRPC, threadID string) (codexThreadHistorySummary, error) {
	turns, err := readCodexThreadTurns(ctx, rpc, threadID)
	if err != nil {
		return codexThreadHistorySummary{}, err
	}
	var summary codexThreadHistorySummary
	for _, turn := range turns {
		if turn.Items > 0 {
			summary.hasHistory = true
		}
		if turn.Status == "inProgress" {
			summary.inProgress = true
		}
	}
	return summary, nil
}

// Only explicit "thread does not exist" answers count as not found. Network,
// auth and other transient errors keep their own wording so they stay
// diagnosable and never turn into a lost session.
func codexNotFoundMessage(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	return containsAny(lower,
		"thread not found",
		"unknown thread",
		"no such thread",
		"thread does not exist",
		"could not find thread",
		// Codex 0.178 reports a thread whose rollout file is gone with these
		// phrases. "invalid paginated history lineage" alone is not proof of
		// loss; only a missing rollout is.
		"no rollout found",
		"missing source rollout",
	)
}

// reportLost records a provably unrecoverable thread. The underlying cause is
// kept in the returned error so the terminal report stays diagnosable, and a
// failing report never turns the run into a silent new thread.
func (run *codexRun) reportLost(ctx context.Context, opts ExecOptions, threadID string, cause error) error {
	reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexThreadConfirmTimeout)
	defer cancel()
	lost := fmt.Errorf("%w: thread %s has no persisted history", ErrSessionUnrecoverable, threadID)
	if cause != nil {
		lost = fmt.Errorf("%w: %v", ErrSessionUnrecoverable, cause)
	}
	if opts.OnCodexThread != nil {
		if err := opts.OnCodexThread(reportCtx, threadID, codexThreadLost); err != nil {
			return fmt.Errorf("%w (report lost: %v)", lost, err)
		}
	}
	return lost
}

// confirmPersistentThread runs before process cleanup. It reports confirmed
// only when the turn started by this run is present in persisted history with
// a terminal status. Any failure leaves the state at submitted so a later run
// can check again; the turn is never re-executed because confirmation failed.
func (run *codexRun) confirmPersistentThread(ctx context.Context, opts ExecOptions) {
	if !run.confirmNeeded || opts.OnCodexThread == nil {
		return
	}
	run.confirmNeeded = false
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), codexThreadConfirmTimeout)
	defer cancel()
	turns, err := readCodexThreadTurns(readCtx, run.rpc, run.thread)
	if err != nil {
		return
	}
	for _, turn := range turns {
		if turn.ID == run.confirmTurnID && turn.Items > 0 && codexTurnTerminal(turn.Status) {
			_ = opts.OnCodexThread(readCtx, run.thread, codexThreadConfirmed)
			return
		}
	}
}

func codexTurnTerminal(status string) bool {
	switch status {
	case "completed", "failed", "interrupted":
		return true
	default:
		return false
	}
}
