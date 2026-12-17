package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func TestCodexExecutionRequiresIndependentTaskAndCurrentCatalog(t *testing.T) {
	d := New(Config{Providers: []string{"codex"}}, nil, nil)
	backend := &followupBackend{}
	d.engines["codex"] = mockEngine("codex", backend)
	models := newRuntimeModels()
	thinking := []string{"high"}
	noThinking := []string{}
	models.setModels([]protocol.RuntimeModel{
		{ID: "vision", Input: []string{"text", "image"}, ThinkingLevels: &thinking},
		{ID: "text", ThinkingLevels: &noThinking},
	})
	models.markModelsReported(models.pendingModels())
	d.installRuntime(Runtime{ID: "r", Provider: "codex", models: models})
	task := protocol.ClaimedTask{Provider: "codex", RuntimeID: "r", Source: "api", Prompt: "test", ThinkingLevel: "high"}
	for _, invalid := range []protocol.ClaimedTask{{Source: "api", ConversationID: "conv"}, {Source: "cli", IssueID: "issue"}, {Source: "auto"}, {Source: "unknown"}, {}} {
		invalid.Provider, invalid.RuntimeID = task.Provider, task.RuntimeID
		if d.validateRoute(invalid) == nil {
			t.Fatalf("accepted unsupported route %+v", invalid)
		}
	}
	_, err := d.executeTaskAttempt(t.Context(), task, t.TempDir(), "", []string{"instructions"}, "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	opts := backend.turnOpts
	if opts.Source != "api" || opts.ThinkingLevel != "high" || len(opts.AppendSystemPrompts) != 1 ||
		opts.CodexModelCapabilities == nil {
		t.Fatalf("execution options %+v", opts)
	}
	if caps, err := opts.CodexModelCapabilities("vision"); err != nil || !caps.SupportsImages ||
		!caps.ThinkingLevelsKnown || len(caps.ThinkingLevels) != 1 || caps.ThinkingLevels[0] != "high" {
		t.Fatalf("vision capabilities = %+v, %v", caps, err)
	}
	if caps, err := opts.CodexModelCapabilities("text"); err != nil || caps.SupportsImages ||
		!caps.ThinkingLevelsKnown || len(caps.ThinkingLevels) != 0 {
		t.Fatalf("text capabilities = %+v, %v, want known empty thinking levels", caps, err)
	}
	if _, err := opts.CodexModelCapabilities("missing"); !errors.Is(err, errCatalogChanged) {
		t.Fatalf("missing capability error = %v, want catalog changed", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	models.probeLoop(ctx, d.logger, stubModelLister(func(context.Context, string) ([]protocol.RuntimeModel, error) {
		cancel()
		return nil, agent.ErrCodexLoginRequired
	}), "codex", time.Hour)
	staleCapabilities, staleCapabilityErr := opts.CodexModelCapabilities("vision")
	if staleCapabilities.SupportsImages || staleCapabilities.ThinkingLevelsKnown || staleCapabilities.ThinkingLevels != nil ||
		!errors.Is(staleCapabilityErr, errCatalogChanged) ||
		d.validateRoute(task) == nil || string(models.pendingModels()) != "[]" {
		t.Fatal("stale Codex catalog after logout")
	}
}

type controlledCodexThreadRun struct {
	result        agent.Result
	daemon        *Daemon
	models        *runtimeModels
	turnSubmitted string
}

// runControlledCodexThreadStart holds the fake app-server's thread/start
// response until onThreadStart completes, making registration and catalog
// changes deterministic at the point capability validation runs.
func runControlledCodexThreadStart(
	t *testing.T,
	task protocol.ClaimedTask,
	images []agent.ImageContent,
	onThreadStart func(*Daemon, *runtimeModels) error,
) controlledCodexThreadRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake codex is unix only")
	}
	dir := t.TempDir()
	executable := filepath.Join(dir, "codex")
	threadStarted := filepath.Join(dir, "thread-started")
	release := filepath.Join(dir, "release")
	turnSubmitted := filepath.Join(dir, "turn-submitted")
	t.Setenv("TEST_CODEX_THREAD_STARTED", threadStarted)
	t.Setenv("TEST_CODEX_RELEASE", release)
	t.Setenv("TEST_CODEX_TURN_SUBMITTED", turnSubmitted)
	script := `#!/bin/sh
read -r init || exit 1
id=$(printf '%s' "$init" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
printf '{"id":"%s","result":{"userAgent":"test"}}\n' "$id"
read -r initialized || exit 1
read -r thread || exit 1
case "$thread" in
  *'"method":"thread/start"'*) ;;
  *) exit 2 ;;
esac
: > "$TEST_CODEX_THREAD_STARTED"
while [ ! -f "$TEST_CODEX_RELEASE" ]; do sleep 0.01; done
id=$(printf '%s' "$thread" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
printf '{"id":"%s","result":{"thread":{"id":"thread-1"},"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"model":"demo"}}\n' "$id"
if IFS= read -r next; then
  case "$next" in
    *'"method":"turn/start"'*)
      : > "$TEST_CODEX_TURN_SUBMITTED"
      id=$(printf '%s' "$next" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
      printf '{"id":"%s","result":{"turn":{"id":"turn-1"}}}\n' "$id"
      printf '{"method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed"}}}\n'
      ;;
  esac
fi
`
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	levels := []string{"high"}
	models := newRuntimeModels()
	models.setModels([]protocol.RuntimeModel{{
		ID: "demo", Name: "Demo", Input: []string{"text", "image"}, ThinkingLevels: &levels,
	}})
	models.markModelsReported(models.pendingModels())
	d := New(Config{Providers: []string{"codex"}}, nil, nil)
	d.engines["codex"] = engine{backend: agent.NewCodexBackend(), executable: executable}
	d.installRuntime(Runtime{ID: "r", Provider: "codex", models: models})
	task.ID = "task"
	task.Provider = "codex"
	task.RuntimeID = "r"
	if task.Source == "" {
		task.Source = "api"
	}
	if task.Prompt == "" {
		task.Prompt = "hello"
	}

	changed := make(chan error, 1)
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(threadStarted); err == nil {
				break
			}
			if time.Now().After(deadline) {
				_ = os.WriteFile(release, []byte("release"), 0o600)
				changed <- errors.New("fake codex did not receive thread/start")
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		actionErr := onThreadStart(d, models)
		releaseErr := os.WriteFile(release, []byte("release"), 0o600)
		switch {
		case actionErr != nil:
			changed <- actionErr
		case releaseErr != nil:
			changed <- releaseErr
		default:
			changed <- nil
		}
	}()

	session, err := d.executeTaskAttempt(t.Context(), task, t.TempDir(), "", nil, "", nil, nil, images)
	if actionErr := <-changed; actionErr != nil {
		t.Fatal(actionErr)
	}
	if err != nil {
		t.Fatalf("executeTaskAttempt: %v", err)
	}
	var result agent.Result
	select {
	case result = <-session.Result:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Codex result")
	}
	return controlledCodexThreadRun{result: result, daemon: d, models: models, turnSubmitted: turnSubmitted}
}

func TestCodexCatalogRefreshDuringThreadStartStopsBeforeTurn(t *testing.T) {
	for _, tc := range []struct {
		name          string
		taskModel     string
		thinkingLevel string
		images        []agent.ImageContent
	}{
		{name: "explicit thinking", taskModel: "demo", thinkingLevel: "high"},
		{
			name:      "images without thinking override",
			taskModel: "demo",
			images:    []agent.ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}},
		},
		{name: "default text without overrides"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runControlledCodexThreadStart(t, protocol.ClaimedTask{
				Model: tc.taskModel, ThinkingLevel: tc.thinkingLevel,
			}, tc.images, func(_ *Daemon, models *runtimeModels) error {
				nextLevels := []string{"low"}
				if !models.setModels([]protocol.RuntimeModel{{
					ID: "demo", Name: "Demo", Input: []string{"text", "image"}, ThinkingLevels: &nextLevels,
				}}) {
					return errors.New("catalog refresh was not recorded")
				}
				return nil
			})
			if run.result.Status != agent.StatusFailed || run.result.FailureReason != "runtime_recovery" {
				t.Fatalf("result = %+v, want failed runtime_recovery", run.result)
			}
			if !strings.Contains(run.result.Error, errCatalogChanged.Error()) {
				t.Fatalf("error = %q, want catalog invalidation diagnostic", run.result.Error)
			}
			if _, err := os.Stat(run.turnSubmitted); err == nil || !os.IsNotExist(err) {
				t.Fatalf("turn/start was submitted after catalog invalidation (stat err=%v)", err)
			}
			if pending := run.models.pendingModels(); len(pending) == 0 || !strings.Contains(string(pending), `"low"`) {
				t.Fatalf("pending refreshed catalog = %s, want low", pending)
			}
		})
	}
}

func TestCodexRegistrationRemovedDuringThreadStartStopsBeforeTurn(t *testing.T) {
	run := runControlledCodexThreadStart(t, protocol.ClaimedTask{Model: "demo", ThinkingLevel: "high"}, nil,
		func(d *Daemon, models *runtimeModels) error {
			if models.pendingModels() != nil {
				return errors.New("old catalog was not acknowledged before removal")
			}
			d.mu.Lock()
			delete(d.runtimes, "r")
			d.mu.Unlock()
			d.runtimeChanged()
			return nil
		})
	if run.result.Status != agent.StatusFailed || run.result.FailureReason != "runtime_recovery" {
		t.Fatalf("result = %+v, want failed runtime_recovery", run.result)
	}
	if !strings.Contains(run.result.Error, errCatalogChanged.Error()) {
		t.Fatalf("error = %q, want registration invalidation diagnostic", run.result.Error)
	}
	if _, err := os.Stat(run.turnSubmitted); err == nil || !os.IsNotExist(err) {
		t.Fatalf("turn/start was submitted after registration removal (stat err=%v)", err)
	}
	run.daemon.mu.RLock()
	_, exists := run.daemon.runtimes["r"]
	run.daemon.mu.RUnlock()
	if exists {
		t.Fatal("simulated registration removal did not delete the runtime")
	}
}

func TestCodexTerminalReplayAndUnconfirmedCleanup(t *testing.T) {
	var completed, failed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/tasks/a/complete":
			var req protocol.TaskCompleteRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Output != "answer" || req.SessionFile != "" {
				t.Errorf("complete %+v", req)
			}
			if completed.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		case "/api/daemon/tasks/b/status":
			_, _ = w.Write([]byte(`{"cancel_requested":true}`))
			return
		case "/api/daemon/tasks/b/fail":
			var req protocol.TaskFailRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.FailureReason != "cleanup_unconfirmed" {
				t.Errorf("failure %+v", req)
			}
			failed.Add(1)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL, WorkspacesRoot: t.TempDir(), Providers: []string{"codex"}}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	d.finishTask(t.Context(), "a", "", "", agent.Result{Status: agent.StatusCompleted, Output: "answer"}, false, d.logger)
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	if pending, delivered := d.reports.replayOnce(t.Context(), d.deliverTerminalReport); pending != 0 || delivered != 1 {
		t.Fatalf("pending %d, delivered %d", pending, delivered)
	}
	d.finishTask(t.Context(), "b", "", "", agent.Result{Status: agent.StatusCleanupUnconfirmed}, true, d.logger)
	d.reports.replayOnce(t.Context(), d.deliverTerminalReport)
	if completed.Load() != 2 || failed.Load() != 1 {
		t.Fatalf("completed requests %d, failures %d", completed.Load(), failed.Load())
	}
}

func TestCodexSlowTranscriptPreservesFinalResult(t *testing.T) {
	var delivered atomic.Int32
	messages := make(chan agent.Message, 256)
	results := make(chan agent.Result, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.ReportTaskMessagesRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if delivered.Add(int32(len(req.Messages))) == taskMessageFlushSize {
			// The backend finishes while the first HTTP report is in flight.
			close(messages)
			results <- agent.Result{Status: agent.StatusCompleted, Output: "done"}
			close(results)
			time.Sleep(80 * time.Millisecond)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range cap(messages) {
		messages <- agent.Message{Type: agent.MessageText, Content: "x"}
	}
	result := d.consumeSession(ctx, "t", &agent.Session{Result: results, Messages: messages}, d.logger, 20*time.Millisecond, nil)
	if result.Status != agent.StatusCompleted || result.Output != "done" || delivered.Load() != 256 {
		t.Fatalf("result %+v, messages %d", result, delivered.Load())
	}
	stuck := &agent.Session{Result: make(chan agent.Result), Messages: make(chan agent.Message)}
	if r := d.consumeSession(ctx, "stuck", stuck, d.logger, 20*time.Millisecond, nil); r.Status != agent.StatusCleanupUnconfirmed {
		t.Fatalf("unconfirmed cleanup %+v", r)
	}
}

func TestCodexRetriesAckWithoutRepeatingSteer(t *testing.T) {
	var acks, steers atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/tasks/t/supplements/claim":
			_, _ = w.Write([]byte(`{"supplements":[{"id":"s","message":"hello"}]}`))
		case "/api/daemon/tasks/t/supplements/s/ack":
			var req protocol.AckSupplementRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Status != "delivered" {
				t.Errorf("unexpected ACK %+v", req)
			}
			if acks.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session := &agent.Session{Supplement: func(context.Context, string) error { steers.Add(1); cancel(); return nil }}
	d.pollSupplements(ctx, "t", session, d.logger)
	if acks.Load() != 2 || steers.Load() != 1 {
		t.Fatalf("steered %d acked %d", steers.Load(), acks.Load())
	}
}

func TestCodexVersionProbeKillsInheritedPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process group")
	}
	wrapper := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nsleep 15 & wait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := probeCodex(ctx, wrapper); err == nil || ctx.Err() == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("probe after %s: %v", time.Since(start), err)
	}
}
