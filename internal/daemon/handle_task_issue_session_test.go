package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// issueSessionRecorder records every Execute attempt (in order, session paths
// matter for the degrade test) and fails on demand: the n-th call returns an
// error, later calls succeed just enough for handleTask to consume a result.
type issueSessionRecorder struct {
	mu               sync.Mutex
	paths            []string // SessionPath per Execute call, in order
	calls            int
	callsBeforeError int
	release          chan struct{} // closed by the test to unblock the successful run
}

func (e *issueSessionRecorder) Execute(_ context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	e.mu.Lock()
	e.paths = append(e.paths, opts.SessionPath)
	e.calls++
	n := e.calls
	e.mu.Unlock()
	if n <= e.callsBeforeError {
		return nil, errors.New("pi session file is corrupt")
	}
	// Successful run: messages closed immediately, result buffered.
	msgs := make(chan agent.Message)
	close(msgs)
	resCh := make(chan agent.Result, 1)
	resCh <- agent.Result{Status: agent.StatusCompleted, Output: "done", SessionID: opts.SessionPath}
	return &agent.Session{Pid: 0, Messages: msgs, Result: resCh}, nil
}

func (e *issueSessionRecorder) recorded() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.paths...)
}

// newIssueSessionTestDaemon wires a daemon against an httptest server that
// accepts the whole task lifecycle (start / complete / fail / cancel-ack) and
// records the SessionFile of every terminal report.
func newIssueSessionTestDaemon(t *testing.T, backend agent.Backend, reports *[]protocol.TaskCompleteRequest, fails *[]protocol.TaskFailRequest, acks *[]protocol.TaskCancelAckRequest) (*Daemon, *httptest.Server) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	mu := sync.Mutex{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/start"):
			_, _ = w.Write([]byte(`{"id":"abc","status":"running"}`))
		case strings.HasSuffix(r.URL.Path, "/complete"):
			var req protocol.TaskCompleteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			*reports = append(*reports, req)
			_, _ = w.Write([]byte(`{"id":"abc","status":"completed"}`))
		case strings.HasSuffix(r.URL.Path, "/fail"):
			var req protocol.TaskFailRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			*fails = append(*fails, req)
			_, _ = w.Write([]byte(`{"id":"abc","status":"failed"}`))
		case strings.HasSuffix(r.URL.Path, "/cancel_ack"):
			var req protocol.TaskCancelAckRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			*acks = append(*acks, req)
			_, _ = w.Write([]byte(`{"id":"abc","status":"cancelled"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	cfg := Config{
		ServerURL:          server.URL,
		DaemonToken:        "t",
		WorkspacesRoot:     t.TempDir(),
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, logger, backend)
	d.client = NewClient(cfg, "d1", server.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)
	return d, server
}

// TestHandleTaskIssueSessionDegrade pins design 12-03 §4.2: an issue run
// whose recorded session file fails to resume retries ONCE on a fresh
// issue-<issue>-<agent>-<task>.jsonl file, and the terminal report carries
// the file actually used — not the one that failed.
func TestHandleTaskIssueSessionDegrade(t *testing.T) {
	var reports []protocol.TaskCompleteRequest
	var fails []protocol.TaskFailRequest
	var acks []protocol.TaskCancelAckRequest
	backend := &issueSessionRecorder{callsBeforeError: 1, release: make(chan struct{})}
	d, _ := newIssueSessionTestDaemon(t, backend, &reports, &fails, &acks)

	cwd := t.TempDir()
	task := protocol.ClaimedTask{
		ID:               "task-9",
		Cwd:              cwd,
		Prompt:           "x",
		IssueID:          "is-3",
		AgentID:          "ag-2",
		IssueSessionPath: "issue-is-3-ag-2-stale.jsonl",
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), task)
	}()
	<-done

	paths := backend.recorded()
	if len(paths) != 2 {
		t.Fatalf("Execute called %d times (paths %v), want exactly 2 (resume + degrade)", len(paths), paths)
	}
	if !strings.HasSuffix(paths[0], "issue-is-3-ag-2-stale.jsonl") {
		t.Fatalf("first attempt = %q, want the recorded issue session", paths[0])
	}
	want := filepath.Join(".nontica", "pi-sessions", "issue-is-3-ag-2-task-9.jsonl")
	if !strings.HasSuffix(paths[1], want) {
		t.Fatalf("second attempt = %q, want fresh file …%s", paths[1], want)
	}
	if len(fails) != 0 {
		t.Fatalf("a recovered degrade must not report a failure: %+v", fails)
	}
	if len(reports) != 1 {
		t.Fatalf("want exactly one complete report, got %d", len(reports))
	}
	if reports[0].SessionFile != "issue-is-3-ag-2-task-9.jsonl" {
		t.Fatalf("complete SessionFile = %q, want the degraded file", reports[0].SessionFile)
	}
}

// TestHandleTaskFirstIssueSessionNotRetried pins the other half of §4.2: a
// run whose IssueSessionPath is empty (first session — the daemon names the
// file) fails straight through with no second Execute attempt.
func TestHandleTaskFirstIssueSessionNotRetried(t *testing.T) {
	var reports []protocol.TaskCompleteRequest
	var fails []protocol.TaskFailRequest
	var acks []protocol.TaskCancelAckRequest
	backend := &issueSessionRecorder{callsBeforeError: 99, release: make(chan struct{})}
	d, _ := newIssueSessionTestDaemon(t, backend, &reports, &fails, &acks)

	task := protocol.ClaimedTask{
		ID:      "task-10",
		Cwd:     t.TempDir(),
		Prompt:  "x",
		IssueID: "is-3",
		AgentID: "ag-2",
		// IssueSessionPath empty: first session, file named by the daemon.
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), task)
	}()
	<-done

	paths := backend.recorded()
	if len(paths) != 1 {
		t.Fatalf("Execute called %d times (paths %v), want exactly 1 — first sessions are not retried", len(paths), paths)
	}
	if !strings.HasSuffix(paths[0], "task-10.jsonl") {
		t.Fatalf("session path = %q, want the per-task file", paths[0])
	}
	if len(fails) != 1 {
		t.Fatalf("want exactly one fail report, got %d", len(fails))
	}
	if fails[0].SessionFile != "task-10.jsonl" {
		t.Fatalf("fail SessionFile = %q, want the file the run attempted", fails[0].SessionFile)
	}
}
