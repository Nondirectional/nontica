package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// contextUsageRecorder captures every context-usage sample the daemon forwards
// (12-13-context-usage-ring).
type contextUsageRecorder struct {
	mu     sync.Mutex
	paths  []string
	bodies []protocol.ReportTaskContextUsageRequest
}

func (r *contextUsageRecorder) snapshot() ([]string, []protocol.ReportTaskContextUsageRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...), append([]protocol.ReportTaskContextUsageRequest(nil), r.bodies...)
}

// newUsageServer serves the one route the sampler posts to; every other path
// answers 404, the way an older server treats an unknown route.
func newUsageServer(t *testing.T) (*httptest.Server, *contextUsageRecorder) {
	t.Helper()
	rec := &contextUsageRecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/t1/context_usage" {
			var body protocol.ReportTaskContextUsageRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.mu.Lock()
			rec.paths = append(rec.paths, r.Method+" "+r.URL.Path)
			rec.bodies = append(rec.bodies, body)
			rec.mu.Unlock()
			_, _ = w.Write([]byte(`{"stored":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	return server, rec
}

func newUsageDaemon(serverURL string) *Daemon {
	cfg := Config{
		ServerURL:          serverURL,
		DaemonToken:        "t",
		WorkspacesRoot:     "/tmp",
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), refusingBackend{})
	d.client = NewClient(cfg, "d1", http.DefaultClient)
	return d
}

// TestReportContextUsageForwardsSampleAndNulls pins the daemon half of the
// sampling chain: the sample reaches the task-scoped route as-is, and a
// post-compaction sample keeps its nulls instead of being dropped.
func TestReportContextUsageForwardsSampleAndNulls(t *testing.T) {
	server, rec := newUsageServer(t)
	d := newUsageDaemon(server.URL)
	task := protocol.ClaimedTask{ID: "t1", ConversationID: "c1", AgentID: "a1", WorkspaceID: "w1"}

	tokens, window := int64(60000), int64(200000)
	d.reportContextUsage(context.Background(), task, agent.ContextUsage{Tokens: &tokens, Window: &window})
	d.reportContextUsage(context.Background(), task, agent.ContextUsage{Window: &window})

	paths, bodies := rec.snapshot()
	if len(bodies) != 2 {
		t.Fatalf("reports = %d, want 2", len(bodies))
	}
	if paths[0] != "POST /api/daemon/tasks/t1/context_usage" {
		t.Fatalf("path = %q", paths[0])
	}
	if bodies[0].Tokens == nil || *bodies[0].Tokens != 60000 || bodies[0].ContextWindow == nil || *bodies[0].ContextWindow != 200000 {
		t.Fatalf("first body = %+v, want the sample", bodies[0])
	}
	if bodies[1].Tokens != nil || bodies[1].ContextWindow == nil || *bodies[1].ContextWindow != 200000 {
		t.Fatalf("second body = %+v, want tokens=null window=200000", bodies[1])
	}
}

// TestReportContextUsageDropsErrorWhenRouteMissing pins the best-effort
// contract: an older server (404) must not panic, retry or block the run — the
// call simply returns.
func TestReportContextUsageDropsErrorWhenRouteMissing(t *testing.T) {
	server, rec := newUsageServer(t)
	d := newUsageDaemon(server.URL)
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.reportContextUsage(context.Background(), protocol.ClaimedTask{ID: "unknown"}, agent.ContextUsage{})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reportContextUsage blocked on a 404 route")
	}
	if paths, _ := rec.snapshot(); len(paths) != 0 {
		t.Fatalf("unexpected recorded paths: %v", paths)
	}
}

// samplingBackend reports one context sample from Execute, then ends the run —
// the shape a real pi backend has (the callback fires on its stdout reader).
type samplingBackend struct {
	usage agent.ContextUsage
}

func (b samplingBackend) Execute(ctx context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	if opts.OnContextUsage == nil {
		return nil, errNoCallback
	}
	opts.OnContextUsage(b.usage)
	messages := make(chan agent.Message)
	result := make(chan agent.Result, 1)
	close(messages)
	result <- agent.Result{Status: agent.StatusCompleted}
	close(result)
	return &agent.Session{Messages: messages, Result: result}, nil
}

var errNoCallback = &callbackMissingError{}

type callbackMissingError struct{}

func (*callbackMissingError) Error() string { return "ExecOptions.OnContextUsage was not wired" }

// TestExecuteTaskAttemptWiresContextUsage pins the wiring: the daemon hands the
// backend a callback that forwards to the server, so dropping the option (or
// the call) fails here rather than silently in production.
func TestExecuteTaskAttemptWiresContextUsage(t *testing.T) {
	server, rec := newUsageServer(t)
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
	tokens, window := int64(120000), int64(200000)
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)),
		samplingBackend{usage: agent.ContextUsage{Tokens: &tokens, Window: &window}})
	d.client = NewClient(cfg, "d1", http.DefaultClient)

	task := protocol.ClaimedTask{ID: "t1", ConversationID: "c1", AgentID: "a1", WorkspaceID: "w1"}
	session, err := d.executeTaskAttempt(context.Background(), task, t.TempDir(), "", nil, "", nil, nil, nil)
	if err != nil {
		t.Fatalf("executeTaskAttempt: %v", err)
	}
	for range session.Messages {
	}
	<-session.Result

	// The report runs on its own goroutine so the stdout reader never blocks.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, bodies := rec.snapshot()
		if len(bodies) == 1 {
			if bodies[0].Tokens == nil || *bodies[0].Tokens != 120000 {
				t.Fatalf("forwarded sample = %+v", bodies[0])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sample was not forwarded (bodies=%d): ExecOptions.OnContextUsage wiring is broken", len(bodies))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
