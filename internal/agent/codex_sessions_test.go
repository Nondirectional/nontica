package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCodexThreadPlanFor(t *testing.T) {
	tests := []struct {
		name      string
		opts      ExecOptions
		wantPlan  codexThreadPlan
		wantErr   bool
		wantUnrec bool
	}{
		{
			name:     "fresh without id",
			opts:     ExecOptions{CodexPersistent: true},
			wantPlan: codexThreadPlan{state: codexThreadFresh, create: true},
		},
		{
			name:     "fresh ignores stale id",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "fresh", CodexThreadID: "old"},
			wantPlan: codexThreadPlan{state: codexThreadFresh, create: true},
		},
		{
			name:     "candidate behaves like fresh",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "candidate", CodexThreadID: "old"},
			wantPlan: codexThreadPlan{state: codexThreadCandidate, create: true},
		},
		{
			name:     "candidate without id rebuilds",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "candidate"},
			wantPlan: codexThreadPlan{state: codexThreadCandidate, create: true},
		},
		{
			name:     "submitted requires history check",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "submitted", CodexThreadID: "t1"},
			wantPlan: codexThreadPlan{state: codexThreadSubmitted, threadID: "t1", checkHistory: true},
		},
		{
			name:     "confirmed requires history check",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "confirmed", CodexThreadID: "t1"},
			wantPlan: codexThreadPlan{state: codexThreadConfirmed, threadID: "t1", checkHistory: true},
		},
		{
			name:     "empty state with id is submitted",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadID: "t1"},
			wantPlan: codexThreadPlan{state: codexThreadSubmitted, threadID: "t1", checkHistory: true},
		},
		{
			name:      "lost never creates a thread",
			opts:      ExecOptions{CodexPersistent: true, CodexThreadState: "lost", CodexThreadID: "t1"},
			wantErr:   true,
			wantUnrec: true,
		},
		{
			name:      "lost without id still fails",
			opts:      ExecOptions{CodexPersistent: true, CodexThreadState: "lost"},
			wantErr:   true,
			wantUnrec: true,
		},
		{
			name:    "submitted without id fails",
			opts:    ExecOptions{CodexPersistent: true, CodexThreadState: "submitted"},
			wantErr: true,
		},
		{
			name:    "confirmed without id fails",
			opts:    ExecOptions{CodexPersistent: true, CodexThreadState: "confirmed"},
			wantErr: true,
		},
		{
			name:     "unknown state with id checks history",
			opts:     ExecOptions{CodexPersistent: true, CodexThreadState: "weird", CodexThreadID: "t1"},
			wantPlan: codexThreadPlan{state: "weird", threadID: "t1", checkHistory: true},
		},
		{
			name:    "unknown state without id fails",
			opts:    ExecOptions{CodexPersistent: true, CodexThreadState: "weird"},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := codexThreadPlanFor(tc.opts)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("codexThreadPlanFor = %+v, want error", plan)
				}
				if tc.wantUnrec && !errors.Is(err, ErrSessionUnrecoverable) {
					t.Fatalf("error = %v, want ErrSessionUnrecoverable", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("codexThreadPlanFor: %v", err)
			}
			if plan != tc.wantPlan {
				t.Fatalf("plan = %+v, want %+v", plan, tc.wantPlan)
			}
		})
	}
}

func TestCodexPersistentThreadParams(t *testing.T) {
	persistent, err := codexThreadParams(ExecOptions{Source: "api", Cwd: "/tmp/work", CodexPersistent: true})
	if err != nil {
		t.Fatal(err)
	}
	if persistent["ephemeral"] != false {
		t.Fatalf("persistent thread ephemeral = %v, want false", persistent["ephemeral"])
	}
	temporary, err := codexThreadParams(ExecOptions{Source: "api", Cwd: "/tmp/work"})
	if err != nil {
		t.Fatal(err)
	}
	if temporary["ephemeral"] != true {
		t.Fatalf("temporary thread ephemeral = %v, want true", temporary["ephemeral"])
	}
}

func TestCodexNotFoundMessage(t *testing.T) {
	for message, want := range map[string]bool{
		"codex RPC error -32600: invalid paginated history lineage for t1: missing source rollout": true,
		"codex RPC error -32600: missing source rollout for t1":                                    true,
		"no rollout found for thread t1":                                                           true,
		"Thread not found":                                                                         true,
		"unknown thread id":                                                                        true,
		"thread does not exist":                                                                    true,
		"codex RPC error -32600: invalid paginated history lineage for t1":                         false,
		"connection error: upstream unavailable":                                                   false,
		"permission denied":                                                                        false,
		"temporary failure":                                                                        false,
	} {
		if got := codexNotFoundMessage(message); got != want {
			t.Errorf("codexNotFoundMessage(%q) = %v, want %v", message, got, want)
		}
	}
}

func TestCodexTurnTerminal(t *testing.T) {
	for status, want := range map[string]bool{
		"completed":   true,
		"failed":      true,
		"interrupted": true,
		"inProgress":  false,
		"":            false,
		"unknown":     false,
	} {
		if got := codexTurnTerminal(status); got != want {
			t.Errorf("codexTurnTerminal(%q) = %v, want %v", status, got, want)
		}
	}
}

func TestReadCodexThreadTurns(t *testing.T) {
	tests := []struct {
		name         string
		response     string
		wantTurns    int
		wantNotFound bool
		wantErr      bool
	}{
		{
			name:      "history present",
			response:  `{"thread":{"id":"t1","turns":[{"id":"turn-1","status":"completed","items":[{"type":"userMessage"}]}]}}`,
			wantTurns: 1,
		},
		{
			name:      "empty thread",
			response:  `{"thread":{"id":"t1","turns":[]}}`,
			wantTurns: 0,
		},
		{
			name:      "turn with empty items is valid",
			response:  `{"thread":{"id":"t1","turns":[{"id":"turn-1","status":"completed","items":[]}]}}`,
			wantTurns: 1,
		},
		{
			name:         "missing source rollout is not found",
			response:     `{"__error__":-32600,"__message__":"invalid paginated history lineage for t1: missing source rollout"}`,
			wantNotFound: true,
			wantErr:      true,
		},
		{
			name:         "no rollout found is not found",
			response:     `{"__error__":-32600,"__message__":"no rollout found for t1"}`,
			wantNotFound: true,
			wantErr:      true,
		},
		{
			name:     "invalid lineage alone is not loss",
			response: `{"__error__":-32600,"__message__":"invalid paginated history lineage for t1"}`,
			wantErr:  true,
		},
		{
			name:     "transient error is not loss",
			response: `{"__error__":-32603,"__message__":"connection error: upstream unavailable"}`,
			wantErr:  true,
		},
		{
			name:     "malformed response is an error",
			response: `not-json`,
			wantErr:  true,
		},
		{
			name:     "empty object is not loss",
			response: `{}`,
			wantErr:  true,
		},
		{
			name:     "null thread is not loss",
			response: `{"thread":null}`,
			wantErr:  true,
		},
		{
			name:     "empty thread object is not loss",
			response: `{"thread":{}}`,
			wantErr:  true,
		},
		{
			name:     "missing turns is not loss",
			response: `{"thread":{"id":"t1"}}`,
			wantErr:  true,
		},
		{
			name:     "null turns is not loss",
			response: `{"thread":{"id":"t1","turns":null}}`,
			wantErr:  true,
		},
		{
			name:     "object turns is not loss",
			response: `{"thread":{"id":"t1","turns":{}}}`,
			wantErr:  true,
		},
		{
			name:     "string turns is not loss",
			response: `{"thread":{"id":"t1","turns":"none"}}`,
			wantErr:  true,
		},
		{
			name:     "mismatched thread id is not loss",
			response: `{"thread":{"id":"other","turns":[]}}`,
			wantErr:  true,
		},
		{
			name:     "turn missing items is not loss",
			response: `{"thread":{"id":"t1","turns":[{"id":"turn-1","status":"completed"}]}}`,
			wantErr:  true,
		},
		{
			name:     "turn with null items is not loss",
			response: `{"thread":{"id":"t1","turns":[{"id":"turn-1","status":"completed","items":null}]}}`,
			wantErr:  true,
		},
		{
			name:     "turn missing id is not loss",
			response: `{"thread":{"id":"t1","turns":[{"status":"completed","items":[]}]}}`,
			wantErr:  true,
		},
		{
			name:     "turn missing status is not loss",
			response: `{"thread":{"id":"t1","turns":[{"id":"turn-1","items":[]}]}}`,
			wantErr:  true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rpc, server := newCodexRPCPipe(t)
			type outcome struct {
				turns []codexThreadTurn
				err   error
			}
			done := make(chan outcome, 1)
			go func() {
				turns, err := readCodexThreadTurns(t.Context(), rpc, "t1")
				done <- outcome{turns, err}
			}()
			req := server.request()
			if req["method"] != "thread/read" {
				t.Fatalf("method = %v, want thread/read", req["method"])
			}
			params, _ := req["params"].(map[string]any)
			if params["threadId"] != "t1" || params["includeTurns"] != true {
				t.Fatalf("params = %#v, want threadId t1 and includeTurns true", params)
			}
			encodedID, _ := json.Marshal(req["id"])
			var marker struct {
				Code    int    `json:"__error__"`
				Message string `json:"__message__"`
			}
			if strings.HasPrefix(tc.response, `{"__error__"`) && json.Unmarshal([]byte(tc.response), &marker) == nil {
				server.send(`{"id":%s,"error":{"code":%d,"message":%q}}`, encodedID, marker.Code, marker.Message)
			} else {
				server.send(`{"id":%s,"result":%s}`, encodedID, tc.response)
			}
			got := <-done
			if tc.wantErr {
				if got.err == nil {
					t.Fatalf("readCodexThreadTurns = %+v, want error", got.turns)
				}
				if gotNotFound := errors.Is(got.err, errCodexThreadNotFound); gotNotFound != tc.wantNotFound {
					t.Fatalf("notFound = %v, want %v (err=%v)", gotNotFound, tc.wantNotFound, got.err)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("readCodexThreadTurns: %v", got.err)
			}
			if len(got.turns) != tc.wantTurns {
				t.Fatalf("turns = %+v, want %d", got.turns, tc.wantTurns)
			}
		})
	}
}

// --- mock app-server peer for full Execute tests ---

type codexThreadReports struct {
	mu      sync.Mutex
	journal string
	states  []string
	ids     []string
	failOn  map[string]bool
}

func (r *codexThreadReports) callback(_ context.Context, threadID, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states = append(r.states, state)
	r.ids = append(r.ids, threadID)
	if r.journal != "" {
		file, err := os.OpenFile(r.journal, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "REPORT %s %s\n", state, threadID)
			_ = file.Close()
		}
	}
	if r.failOn[state] {
		return fmt.Errorf("report %s rejected", state)
	}
	return nil
}

func (r *codexThreadReports) recorded() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.states...), append([]string(nil), r.ids...)
}

func codexSessionPeer(t *testing.T, scenario string) (ExecOptions, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	journal := filepath.Join(t.TempDir(), "journal.log")
	path := filepath.Join(dir, "codex")
	script := fmt.Sprintf("#!/bin/sh\nexport GORACE=atexit_sleep_ms=0 P3_TEST_SCENARIO=%s P3_TEST_JOURNAL=%q\nexec \"$P3_TEST_BIN\" -test.run '^TestCodexSessionPeerProcess$'\n", scenario, journal)
	if err = os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("P3_TEST_BIN", exe)
	return ExecOptions{
		ExecutablePath:  path,
		Source:          "api",
		Cwd:             dir,
		Model:           "demo",
		Timeout:         10 * time.Second,
		CodexPersistent: true,
	}, journal
}

func TestCodexSessionPeerProcess(t *testing.T) {
	scenario := os.Getenv("P3_TEST_SCENARIO")
	if scenario == "" {
		return
	}
	defer os.Exit(0)
	journal, err := os.OpenFile(os.Getenv("P3_TEST_JOURNAL"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = journal.Close() }()
	emit := func(v any) {
		if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
			os.Exit(3)
		}
	}
	reply := func(id any, result any) { emit(map[string]any{"id": id, "result": result}) }
	replyErr := func(id any, code int, message string) {
		emit(map[string]any{"id": id, "error": map[string]any{"code": code, "message": message}})
	}
	threadResponse := func(id string) map[string]any {
		return map[string]any{
			"thread":         map[string]any{"id": id},
			"approvalPolicy": "never",
			"sandbox":        map[string]any{"type": "dangerFullAccess"},
			"model":          "demo",
		}
	}
	turnObj := func(id, status string, items int) map[string]any {
		list := make([]any, 0, items)
		for range items {
			list = append(list, map[string]any{"type": "userMessage", "id": "item"})
		}
		return map[string]any{"id": id, "status": status, "items": list}
	}
	readTurns := func(id any, threadID string, turns ...any) {
		if turns == nil {
			turns = []any{}
		}
		reply(id, map[string]any{"thread": map[string]any{"id": threadID, "turns": turns}})
	}
	reads := 0
	currentThread := "thread"
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var req struct {
			ID     any
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			os.Exit(4)
		}
		_, _ = fmt.Fprintf(journal, "RPC %s %s\n", req.Method, string(req.Params))
		switch req.Method {
		case "initialize":
			reply(req.ID, map[string]any{"userAgent": "test"})
		case "initialized":
		case "thread/start":
			id := "thread-new"
			if scenario == "candidate" {
				id = "thread-rebuilt"
			}
			currentThread = id
			reply(req.ID, threadResponse(id))
		case "thread/resume":
			currentThread = "thread-old"
			reply(req.ID, threadResponse("thread-old"))
		case "thread/read":
			reads++
			var readParams struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &readParams)
			switch scenario {
			case "fresh":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "completed", 1))
			case "fresh-failed":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "failed", 1))
			case "fresh-interrupted":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "interrupted", 1))
			case "fresh-confirm-other-turn":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-other", "completed", 1))
			case "fresh-confirm-fail":
				replyErr(req.ID, -32603, "temporary read failure")
			case "fresh-confirm-no-items":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "completed", 0))
			case "fresh-confirm-inprogress":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "inProgress", 1))
			case "resume-submitted", "resume-confirmed":
				if reads == 1 {
					readTurns(req.ID, readParams.ThreadID, turnObj("turn-0", "completed", 1))
				} else {
					readTurns(req.ID, readParams.ThreadID, turnObj("turn-0", "completed", 1), turnObj("turn-1", "completed", 1))
				}
			case "resume-submitted-empty":
				readTurns(req.ID, readParams.ThreadID)
			case "resume-submitted-empty-object":
				reply(req.ID, map[string]any{})
			case "resume-submitted-empty-thread":
				reply(req.ID, map[string]any{"thread": map[string]any{}})
			case "resume-submitted-missing-turns":
				reply(req.ID, map[string]any{"thread": map[string]any{"id": readParams.ThreadID}})
			case "resume-submitted-wrong-id":
				readTurns(req.ID, "thread-other", turnObj("turn-0", "completed", 1))
			case "resume-submitted-malformed-turns":
				reply(req.ID, map[string]any{"thread": map[string]any{"id": readParams.ThreadID, "turns": map[string]any{}}})
			case "resume-submitted-notfound":
				replyErr(req.ID, -32000, "thread not found")
			case "resume-submitted-lineage":
				replyErr(req.ID, -32600, "invalid paginated history lineage for thread-old: missing source rollout")
			case "resume-submitted-lineage-only":
				replyErr(req.ID, -32600, "invalid paginated history lineage for thread-old")
			case "resume-submitted-no-rollout":
				replyErr(req.ID, -32600, "no rollout found for thread-old")
			case "resume-submitted-transient":
				replyErr(req.ID, -32603, "connection error: upstream unavailable")
			case "resume-submitted-inprogress":
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-0", "inProgress", 1))
			case "resume-confirmed-gone":
				replyErr(req.ID, -32600, "no rollout found for thread-old")
			case "resume-confirmed-transient":
				replyErr(req.ID, -32603, "permission denied")
			case "cancel-slow-read":
				time.Sleep(30 * time.Second)
			default:
				readTurns(req.ID, readParams.ThreadID, turnObj("turn-1", "completed", 1))
			}
		case "turn/start":
			reply(req.ID, map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})
			if scenario == "cancel-slow-read" {
				continue
			}
			status := "completed"
			switch scenario {
			case "fresh-failed":
				status = "failed"
			case "fresh-interrupted":
				status = "interrupted"
			}
			emit(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": currentThread,
				"turn":     map[string]any{"id": "turn-1", "status": status},
			}})
		case "turn/interrupt":
			reply(req.ID, map[string]any{})
			emit(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": currentThread,
				"turn":     map[string]any{"id": "turn-1", "status": "interrupted"},
			}})
		default:
			os.Exit(6)
		}
	}
}

func readCodexJournal(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func journalIndexes(lines []string, prefix string) []int {
	var indexes []int
	for i, line := range lines {
		if strings.HasPrefix(line, prefix) {
			indexes = append(indexes, i)
		}
	}
	return indexes
}

func requireOrder(t *testing.T, lines []string, prefixes ...string) {
	t.Helper()
	previous := -1
	for _, prefix := range prefixes {
		indexes := journalIndexes(lines, prefix)
		if len(indexes) == 0 {
			t.Fatalf("journal missing %q: %v", prefix, lines)
		}
		index := indexes[0]
		if index <= previous {
			t.Fatalf("journal out of order at %q (index %d after %d): %v", prefix, index, previous, lines)
		}
		previous = index
	}
}

func runCodexSession(t *testing.T, opts ExecOptions, reports *codexThreadReports, want Status) Result {
	t.Helper()
	opts.OnCodexThread = reports.callback
	session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return codexTestResult(t, session, want)
}

func TestCodexPersistentFirstTurnReportsAndConfirms(t *testing.T) {
	opts, journal := codexSessionPeer(t, "fresh")
	reports := &codexThreadReports{journal: journal}
	result := runCodexSession(t, opts, reports, StatusCompleted)
	if result.FailureReason != "" {
		t.Fatalf("FailureReason = %q, want empty", result.FailureReason)
	}
	states, ids := reports.recorded()
	wantStates := []string{"candidate", "submitted", "confirmed"}
	if strings.Join(states, ",") != strings.Join(wantStates, ",") {
		t.Fatalf("reports = %v, want %v", states, wantStates)
	}
	for _, id := range ids {
		if id != "thread-new" {
			t.Fatalf("report thread id = %q, want thread-new", id)
		}
	}
	lines := readCodexJournal(t, journal)
	requireOrder(t, lines, "RPC thread/start", "REPORT candidate", "REPORT submitted", "RPC turn/start", "RPC thread/read", "REPORT confirmed")
	if !strings.Contains(strings.Join(lines, "\n"), `"ephemeral":false`) {
		t.Fatalf("persistent thread/start missing ephemeral=false: %v", lines)
	}
}

func TestCodexPersistentCandidateRebuildsLikeFresh(t *testing.T) {
	opts, journal := codexSessionPeer(t, "candidate")
	opts.CodexThreadID, opts.CodexThreadState = "thread-old", "candidate"
	reports := &codexThreadReports{journal: journal}
	runCodexSession(t, opts, reports, StatusCompleted)
	states, ids := reports.recorded()
	if strings.Join(states, ",") != "candidate,submitted,confirmed" {
		t.Fatalf("reports = %v", states)
	}
	for _, id := range ids {
		if id != "thread-rebuilt" {
			t.Fatalf("report id = %q, want thread-rebuilt", id)
		}
	}
	lines := readCodexJournal(t, journal)
	if len(journalIndexes(lines, "RPC thread/resume")) != 0 {
		t.Fatalf("candidate attempted thread/resume: %v", lines)
	}
	requireOrder(t, lines, "RPC thread/start", "REPORT candidate", "REPORT submitted", "RPC turn/start", "RPC thread/read", "REPORT confirmed")
}

func TestCodexPersistentReportFailureBlocksDelivery(t *testing.T) {
	for _, failState := range []string{"candidate", "submitted"} {
		t.Run(failState, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, "fresh")
			reports := &codexThreadReports{journal: journal, failOn: map[string]bool{failState: true}}
			result := runCodexSession(t, opts, reports, StatusFailed)
			if result.FailureReason != "agent_error" {
				t.Fatalf("FailureReason = %q, want agent_error", result.FailureReason)
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC turn/start")) != 0 {
				t.Fatalf("turn/start delivered after report failure: %v", lines)
			}
			states, _ := reports.recorded()
			if failState == "candidate" && strings.Join(states, ",") != "candidate" {
				t.Fatalf("reports = %v, want [candidate]", states)
			}
			if failState == "submitted" && strings.Join(states, ",") != "candidate,submitted" {
				t.Fatalf("reports = %v, want [candidate submitted]", states)
			}
		})
	}
}

func TestCodexPersistentConfirmFailuresKeepSubmitted(t *testing.T) {
	for _, scenario := range []string{"fresh-confirm-fail", "fresh-confirm-no-items", "fresh-confirm-inprogress", "fresh-confirm-other-turn"} {
		t.Run(scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, scenario)
			reports := &codexThreadReports{journal: journal}
			runCodexSession(t, opts, reports, StatusCompleted)
			states, _ := reports.recorded()
			if strings.Join(states, ",") != "candidate,submitted" {
				t.Fatalf("reports = %v, want candidate then submitted without confirmed", states)
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC turn/start")) != 1 {
				t.Fatalf("turn/start count = %d, want 1: %v", len(journalIndexes(lines, "RPC turn/start")), lines)
			}
		})
	}
}

func TestCodexPersistentConfirmTerminalTurn(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		want     Status
	}{
		{"fresh-failed", StatusFailed},
		{"fresh-interrupted", StatusAborted},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, tc.scenario)
			reports := &codexThreadReports{journal: journal}
			runCodexSession(t, opts, reports, tc.want)
			states, _ := reports.recorded()
			if strings.Join(states, ",") != "candidate,submitted,confirmed" {
				t.Fatalf("reports = %v, want candidate,submitted,confirmed", states)
			}
			lines := readCodexJournal(t, journal)
			requireOrder(t, lines, "RPC turn/start", "RPC thread/read", "REPORT confirmed")
			if len(journalIndexes(lines, "RPC turn/start")) != 1 {
				t.Fatalf("turn/start count = %d, want 1: %v", len(journalIndexes(lines, "RPC turn/start")), lines)
			}
		})
	}
}

func TestCodexPersistentResumeRequiresHistory(t *testing.T) {
	for _, tc := range []struct {
		scenario  string
		state     string
		wantState string
		wantID    string
	}{
		{"resume-submitted", "submitted", "confirmed,submitted,confirmed", "thread-old"},
		{"resume-confirmed", "confirmed", "confirmed,submitted,confirmed", "thread-old"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, tc.scenario)
			opts.CodexThreadID, opts.CodexThreadState = "thread-old", tc.state
			reports := &codexThreadReports{journal: journal}
			runCodexSession(t, opts, reports, StatusCompleted)
			states, ids := reports.recorded()
			if strings.Join(states, ",") != tc.wantState {
				t.Fatalf("reports = %v, want %s", states, tc.wantState)
			}
			for _, id := range ids {
				if id != tc.wantID {
					t.Fatalf("report id = %q, want %q", id, tc.wantID)
				}
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC thread/start")) != 0 {
				t.Fatalf("resume created a new thread: %v", lines)
			}
			reads := journalIndexes(lines, "RPC thread/read")
			if len(reads) != 2 {
				t.Fatalf("thread/read count = %d, want 2: %v", len(reads), lines)
			}
			resumes := journalIndexes(lines, "RPC thread/resume")
			if len(resumes) != 1 || resumes[0] < reads[0] || resumes[0] > reads[1] {
				t.Fatalf("thread/resume must follow the pre-resume read: %v", lines)
			}
			requireOrder(t, lines, "RPC thread/read", "REPORT confirmed", "RPC thread/resume", "REPORT submitted", "RPC turn/start")
			confirmations := journalIndexes(lines, "REPORT confirmed")
			if len(confirmations) != 2 || confirmations[1] < reads[1] {
				t.Fatalf("final confirmed must follow post-turn thread/read: %v", lines)
			}
			if !strings.Contains(lines[reads[0]], `"includeTurns":true`) {
				t.Fatalf("thread/read missing includeTurns=true: %q", lines[reads[0]])
			}
		})
	}
}

func TestCodexPersistentLostOnMissingHistory(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		state    string
	}{
		{"resume-submitted-empty", "submitted"},
		{"resume-submitted-notfound", "submitted"},
		{"resume-submitted-lineage", "submitted"},
		{"resume-submitted-no-rollout", "submitted"},
		{"resume-confirmed-gone", "confirmed"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, tc.scenario)
			opts.CodexThreadID, opts.CodexThreadState = "thread-old", tc.state
			reports := &codexThreadReports{journal: journal}
			result := runCodexSession(t, opts, reports, StatusFailed)
			if result.FailureReason != SessionUnrecoverableReason {
				t.Fatalf("FailureReason = %q, want %q (error=%q)", result.FailureReason, SessionUnrecoverableReason, result.Error)
			}
			states, ids := reports.recorded()
			if strings.Join(states, ",") != "lost" || len(ids) != 1 || ids[0] != "thread-old" {
				t.Fatalf("reports = %v ids = %v, want lost for thread-old", states, ids)
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC thread/start")) != 0 || len(journalIndexes(lines, "RPC thread/resume")) != 0 || len(journalIndexes(lines, "RPC turn/start")) != 0 {
				t.Fatalf("lost session resumed or created a thread: %v", lines)
			}
		})
	}
}

func TestCodexPersistentTransientReadFailureIsNotLost(t *testing.T) {
	for _, tc := range []struct {
		scenario   string
		state      string
		wantReason string
	}{
		{"resume-submitted-transient", "submitted", "provider_network"},
		{"resume-submitted-lineage-only", "submitted", "agent_error"},
		{"resume-confirmed-transient", "confirmed", "agent_error"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, tc.scenario)
			opts.CodexThreadID, opts.CodexThreadState = "thread-old", tc.state
			reports := &codexThreadReports{journal: journal}
			result := runCodexSession(t, opts, reports, StatusFailed)
			if result.FailureReason == SessionUnrecoverableReason {
				t.Fatalf("transient failure misclassified as session_unrecoverable: %+v", result)
			}
			if result.FailureReason != tc.wantReason {
				t.Fatalf("FailureReason = %q, want %q (error=%q)", result.FailureReason, tc.wantReason, result.Error)
			}
			states, _ := reports.recorded()
			if len(states) != 0 {
				t.Fatalf("reports = %v, want none", states)
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC thread/start")) != 0 || len(journalIndexes(lines, "RPC thread/resume")) != 0 {
				t.Fatalf("transient failure created or resumed a thread: %v", lines)
			}
		})
	}
}

func TestCodexPersistentMalformedReadIsNotLost(t *testing.T) {
	for _, scenario := range []string{
		"resume-submitted-empty-object",
		"resume-submitted-empty-thread",
		"resume-submitted-missing-turns",
		"resume-submitted-wrong-id",
		"resume-submitted-malformed-turns",
	} {
		t.Run(scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, scenario)
			opts.CodexThreadID, opts.CodexThreadState = "thread-old", "submitted"
			reports := &codexThreadReports{journal: journal}
			result := runCodexSession(t, opts, reports, StatusFailed)
			if result.FailureReason == SessionUnrecoverableReason {
				t.Fatalf("malformed thread/read misclassified as session_unrecoverable: %+v", result)
			}
			states, _ := reports.recorded()
			if len(states) != 0 {
				t.Fatalf("reports = %v, want none", states)
			}
			lines := readCodexJournal(t, journal)
			if len(journalIndexes(lines, "RPC thread/start")) != 0 || len(journalIndexes(lines, "RPC thread/resume")) != 0 || len(journalIndexes(lines, "RPC turn/start")) != 0 {
				t.Fatalf("malformed history created, resumed or submitted a thread: %v", lines)
			}
		})
	}
}

func TestCodexPersistentInProgressBlocksResubmit(t *testing.T) {
	opts, journal := codexSessionPeer(t, "resume-submitted-inprogress")
	opts.CodexThreadID, opts.CodexThreadState = "thread-old", "submitted"
	reports := &codexThreadReports{journal: journal}
	result := runCodexSession(t, opts, reports, StatusFailed)
	if result.FailureReason != "session_turn_in_progress" {
		t.Fatalf("FailureReason = %q, want session_turn_in_progress", result.FailureReason)
	}
	states, _ := reports.recorded()
	if len(states) != 0 {
		t.Fatalf("reports = %v, want none", states)
	}
	lines := readCodexJournal(t, journal)
	if len(journalIndexes(lines, "RPC turn/start")) != 0 || len(journalIndexes(lines, "RPC thread/resume")) != 0 {
		t.Fatalf("in-progress history was resent: %v", lines)
	}
}

func TestCodexPersistentLostAndMissingIDFailBeforeSpawn(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts ExecOptions
	}{
		{"lost", ExecOptions{CodexPersistent: true, CodexThreadState: "lost", CodexThreadID: "thread-old"}},
		{"submitted without id", ExecOptions{CodexPersistent: true, CodexThreadState: "submitted"}},
		{"confirmed without id", ExecOptions{CodexPersistent: true, CodexThreadState: "confirmed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, "fresh")
			opts.CodexThreadState, opts.CodexThreadID = tc.opts.CodexThreadState, tc.opts.CodexThreadID
			opts.OnCodexThread = func(context.Context, string, string) error { return nil }
			session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
			if err == nil {
				t.Fatalf("Execute succeeded (session=%v), want error", session)
			}
			if tc.name == "lost" && !errors.Is(err, ErrSessionUnrecoverable) {
				t.Fatalf("error = %v, want ErrSessionUnrecoverable", err)
			}
			if !strings.Contains(err.Error(), "session_unrecoverable") && tc.name == "lost" {
				t.Fatalf("lost error text lacks session_unrecoverable: %v", err)
			}
			if lines := readCodexJournal(t, journal); len(lines) != 0 {
				t.Fatalf("app-server spawned for invalid state: %v", lines)
			}
		})
	}
}

func TestCodexNonPersistentKeepsP2Behavior(t *testing.T) {
	t.Run("fresh ephemeral", func(t *testing.T) {
		opts, journal := codexSessionPeer(t, "fresh")
		opts.CodexPersistent = false
		opts.CodexThreadState = "lost"
		reports := &codexThreadReports{journal: journal}
		opts.OnCodexThread = reports.callback
		session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
		if err != nil {
			t.Fatal(err)
		}
		codexTestResult(t, session, StatusCompleted)
		lines := readCodexJournal(t, journal)
		if len(journalIndexes(lines, "RPC thread/read")) != 0 || len(journalIndexes(lines, "REPORT ")) != 0 {
			t.Fatalf("non-persistent run used persistence hooks: %v", lines)
		}
		if !strings.Contains(strings.Join(lines, "\n"), `"ephemeral":true`) {
			t.Fatalf("non-persistent thread/start missing ephemeral=true: %v", lines)
		}
	})
	t.Run("resume without history read", func(t *testing.T) {
		opts, journal := codexSessionPeer(t, "resume-confirmed")
		opts.CodexPersistent = false
		opts.CodexThreadID = "thread-old"
		opts.CodexThreadState = "confirmed"
		reports := &codexThreadReports{journal: journal}
		opts.OnCodexThread = reports.callback
		session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
		if err != nil {
			t.Fatal(err)
		}
		codexTestResult(t, session, StatusCompleted)
		lines := readCodexJournal(t, journal)
		if len(journalIndexes(lines, "RPC thread/read")) != 0 || len(journalIndexes(lines, "REPORT ")) != 0 {
			t.Fatalf("non-persistent resume used persistence hooks: %v", lines)
		}
		if len(journalIndexes(lines, "RPC thread/resume")) != 1 {
			t.Fatalf("non-persistent resume did not call thread/resume: %v", lines)
		}
	})
}

func TestCodexPersistentFirstTurnValidationFailureLeavesCandidate(t *testing.T) {
	opts, journal := codexSessionPeer(t, "fresh")
	// CodexModelCapabilities is nil, so codexTurnParams rejects the image before
	// the turn can be submitted.
	opts.Images = []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}
	reports := &codexThreadReports{journal: journal}
	result := runCodexSession(t, opts, reports, StatusFailed)
	if result.FailureReason == "" {
		t.Fatalf("FailureReason empty, want diagnostic: %+v", result)
	}
	states, _ := reports.recorded()
	if strings.Join(states, ",") != "candidate" {
		t.Fatalf("reports = %v, want only candidate", states)
	}
	lines := readCodexJournal(t, journal)
	if len(journalIndexes(lines, "RPC turn/start")) != 0 {
		t.Fatalf("turn/start delivered after validation failure: %v", lines)
	}
	requireOrder(t, lines, "RPC thread/start", "REPORT candidate")
}

func TestCodexPersistentResumeValidationFailureKeepsConfirmed(t *testing.T) {
	opts, journal := codexSessionPeer(t, "resume-submitted")
	opts.CodexThreadID, opts.CodexThreadState = "thread-old", "submitted"
	opts.Images = []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}
	reports := &codexThreadReports{journal: journal}
	result := runCodexSession(t, opts, reports, StatusFailed)
	if result.FailureReason == "" {
		t.Fatalf("FailureReason empty, want diagnostic: %+v", result)
	}
	states, _ := reports.recorded()
	if strings.Join(states, ",") != "confirmed" {
		t.Fatalf("reports = %v, want only confirmed (no submitted)", states)
	}
	lines := readCodexJournal(t, journal)
	if len(journalIndexes(lines, "RPC turn/start")) != 0 {
		t.Fatalf("turn/start delivered after validation failure: %v", lines)
	}
}

func TestCodexPersistentCancelBoundsConfirmRead(t *testing.T) {
	opts, journal := codexSessionPeer(t, "cancel-slow-read")
	reports := &codexThreadReports{journal: journal}
	opts.OnCodexThread = reports.callback
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session, err := NewCodexBackend().Execute(ctx, "start", opts)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	cancel()
	result := codexTestResult(t, session, StatusAborted)
	if elapsed := time.Since(start); elapsed > 7*time.Second {
		t.Fatalf("cancelled run took %s, want bounded confirm read and cleanup", elapsed)
	}
	if result.Status != StatusAborted {
		t.Fatalf("result = %+v, want aborted", result)
	}
	states, _ := reports.recorded()
	if strings.Join(states, ",") != "candidate,submitted" {
		t.Fatalf("reports = %v, want candidate,submitted without confirmed", states)
	}
}

func TestCodexPersistentConfirmCallbackRespectsBound(t *testing.T) {
	opts, journal := codexSessionPeer(t, "fresh")
	reports := &codexThreadReports{journal: journal}
	sawDone := make(chan struct{})
	opts.OnCodexThread = func(ctx context.Context, threadID, state string) error {
		if state == "confirmed" {
			<-ctx.Done()
			close(sawDone)
			return ctx.Err()
		}
		return reports.callback(ctx, threadID, state)
	}
	start := time.Now()
	session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
	if err != nil {
		t.Fatal(err)
	}
	codexTestResult(t, session, StatusCompleted)
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("slow confirm callback took %s, want bounded", elapsed)
	}
	select {
	case <-sawDone:
	default:
		t.Fatal("confirm callback did not observe the bounded context")
	}
	states, _ := reports.recorded()
	if strings.Join(states, ",") != "candidate,submitted" {
		t.Fatalf("reports = %v, want candidate,submitted without confirmed", states)
	}
}

func TestCodexPersistentReportLostCallbackRespectsBound(t *testing.T) {
	opts, _ := codexSessionPeer(t, "resume-submitted-notfound")
	opts.CodexThreadID, opts.CodexThreadState = "thread-old", "submitted"
	sawDone := make(chan error, 1)
	opts.OnCodexThread = func(ctx context.Context, threadID, state string) error {
		if state == "lost" {
			<-ctx.Done()
			sawDone <- ctx.Err()
			return ctx.Err()
		}
		return nil
	}
	start := time.Now()
	session, err := NewCodexBackend().Execute(t.Context(), "start", opts)
	if err != nil {
		t.Fatal(err)
	}
	result := codexTestResult(t, session, StatusFailed)
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("slow lost callback took %s, want bounded", elapsed)
	}
	if result.FailureReason != SessionUnrecoverableReason {
		t.Fatalf("FailureReason = %q, want %q (error=%q)", result.FailureReason, SessionUnrecoverableReason, result.Error)
	}
	select {
	case ctxErr := <-sawDone:
		if !errors.Is(ctxErr, context.DeadlineExceeded) {
			t.Fatalf("lost callback context error = %v, want deadline exceeded", ctxErr)
		}
	default:
		t.Fatal("lost callback did not observe the bounded context")
	}
}
