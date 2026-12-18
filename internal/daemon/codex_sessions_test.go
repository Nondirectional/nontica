package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func codexTestDaemon(t *testing.T, backend *followupBackend) (*Daemon, *runtimeModels) {
	t.Helper()
	d := New(Config{Providers: []string{"codex"}, WorkspacesRoot: t.TempDir()}, nil, nil)
	d.engines["codex"] = mockEngine("codex", backend)
	models := newRuntimeModels()
	models.setModels([]protocol.RuntimeModel{{ID: "codex-model"}})
	models.markModelsReported(models.pendingModels())
	d.installRuntime(Runtime{ID: "r", Provider: "codex", models: models})
	return d, models
}

func TestCodexSessionCapabilitiesAdvertised(t *testing.T) {
	d, _ := codexTestDaemon(t, &followupBackend{})
	req := d.registerRequest(protocol.ProviderCodex, "codex 1.0")
	if len(req.Runtimes) != 1 {
		t.Fatalf("runtimes: %+v", req.Runtimes)
	}
	caps := req.Runtimes[0].Capabilities
	if !slices.Contains(caps, protocol.CapabilityCodex) || !slices.Contains(caps, protocol.CapabilityCodexSessions) || !slices.Contains(caps, protocol.CapabilityCodexSkills) || !slices.Contains(caps, protocol.CapabilityCodexAuto) {
		t.Fatalf("register capabilities = %v", caps)
	}
	if caps := d.registerRequest(protocol.ProviderPi, "pi 1.0").Runtimes[0].Capabilities; len(caps) != 0 {
		t.Fatalf("pi capabilities = %v", caps)
	}
	ids, claimCaps := d.claimTargets()
	if !slices.Contains(ids, "r") || !slices.Contains(claimCaps, protocol.CapabilityCodex) || !slices.Contains(claimCaps, protocol.CapabilityCodexSessions) || !slices.Contains(claimCaps, protocol.CapabilityCodexSkills) || !slices.Contains(claimCaps, protocol.CapabilityCodexAuto) {
		t.Fatalf("claim ids=%v caps=%v", ids, claimCaps)
	}
}

func TestValidateCodexSessionRoutes(t *testing.T) {
	d, _ := codexTestDaemon(t, &followupBackend{})
	base := protocol.ClaimedTask{
		Provider:          "codex",
		RuntimeID:         "r",
		Source:            "api",
		Prompt:            "hi",
		ConversationID:    "conv",
		SessionGeneration: 1,
		CodexThreadState:  "fresh",
	}
	for _, tc := range []struct {
		name    string
		mutate  func(*protocol.ClaimedTask)
		allowed bool
	}{
		{"fresh-conversation", func(task *protocol.ClaimedTask) {}, true},
		{"skill-on-owner", func(task *protocol.ClaimedTask) {
			task.CodexSkill = &protocol.CodexSkill{Name: "review", Path: "/repo/SKILL.md", RuntimeID: "r"}
		}, true},
		{"skill-from-another-runtime", func(task *protocol.ClaimedTask) {
			task.CodexSkill = &protocol.CodexSkill{Name: "review", Path: "/repo/SKILL.md", RuntimeID: "other"}
		}, false},
		{"fresh-issue", func(task *protocol.ClaimedTask) {
			task.ConversationID, task.IssueID = "", "issue"
		}, true},
		{"candidate", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "candidate", "thread-1"
		}, true},
		{"submitted", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "submitted", "thread-1"
		}, true},
		{"confirmed", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "confirmed", "thread-1"
		}, true},
		{"cli-source", func(task *protocol.ClaimedTask) { task.Source = "cli" }, true},
		{"standalone-p2", func(task *protocol.ClaimedTask) {
			task.ConversationID, task.SessionGeneration, task.CodexThreadState = "", 0, ""
		}, true},
		{"auto-issue", func(task *protocol.ClaimedTask) {
			task.Source, task.IssueID, task.ConversationID, task.RunMCP = "auto", "issue", "", true
		}, true},
		{"auto-no-tools", func(task *protocol.ClaimedTask) { task.Source, task.IssueID, task.ConversationID = "auto", "issue", "" }, false},
		{"auto-source", func(task *protocol.ClaimedTask) { task.Source = "auto" }, false},
		{"unknown-source", func(task *protocol.ClaimedTask) { task.Source = "unknown" }, false},
		{"empty-source", func(task *protocol.ClaimedTask) { task.Source = "" }, false},
		{"zero-generation", func(task *protocol.ClaimedTask) { task.SessionGeneration = 0 }, false},
		{"fresh-with-id", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "fresh", "thread-1"
		}, false},
		{"candidate-without-id", func(task *protocol.ClaimedTask) {
			task.CodexThreadState = "candidate"
		}, false},
		{"submitted-without-id", func(task *protocol.ClaimedTask) {
			task.CodexThreadState = "submitted"
		}, false},
		{"confirmed-without-id", func(task *protocol.ClaimedTask) {
			task.CodexThreadState = "confirmed"
		}, false},
		{"lost", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "lost", "thread-1"
		}, false},
		{"unknown-state", func(task *protocol.ClaimedTask) {
			task.CodexThreadState, task.CodexThreadID = "mystery", "thread-1"
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := base
			tc.mutate(&task)
			err := d.validateRoute(task)
			if tc.allowed && err != nil {
				t.Fatalf("rejected valid route: %v", err)
			}
			if !tc.allowed && err == nil {
				t.Fatalf("accepted invalid route: %+v", task)
			}
		})
	}
}

func TestCodexSessionWiringAndReport(t *testing.T) {
	var posted atomic.Int32
	var got protocol.CodexThreadRequest
	received := make(chan struct{}, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/tasks/task-1/codex-thread" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if posted.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
		select {
		case received <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	backend := &followupBackend{}
	d, _ := codexTestDaemon(t, backend)
	d.cfg.ServerURL = srv.URL
	d.client = NewClient(d.cfg, "test", srv.Client())
	task := protocol.ClaimedTask{
		ID:                "task-1",
		Provider:          "codex",
		RuntimeID:         "r",
		Source:            "api",
		Prompt:            "hi",
		ConversationID:    "conv",
		SessionGeneration: 3,
		CodexThreadID:     "thread-1",
		CodexThreadState:  "confirmed",
		DispatchedAt:      "2026-12-17T10:00:00Z",
	}
	if _, err := d.executeTaskAttempt(t.Context(), task, t.TempDir(), "", nil, "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	opts := backend.turnOpts
	if !opts.CodexPersistent || opts.CodexThreadID != "thread-1" || opts.CodexThreadState != "confirmed" || opts.OnCodexThread == nil {
		t.Fatalf("persistent options %+v", opts)
	}
	if opts.SessionPath != "" {
		t.Fatalf("codex got a Pi session path: %q", opts.SessionPath)
	}

	// The callback retries a transient 503 and reports the exact claim/session
	// generation tuple, then survives cancellation for its bounded tail.
	if err := opts.OnCodexThread(t.Context(), "thread-1", "candidate"); err != nil {
		t.Fatalf("callback failed: %v", err)
	}
	if posted.Load() != 2 {
		t.Fatalf("expected one retry, got %d requests", posted.Load())
	}
	if got.RuntimeID != "r" || got.DispatchedAt != "2026-12-17T10:00:00Z" || got.SessionGeneration != 3 || got.ThreadID != "thread-1" || got.State != "candidate" {
		t.Fatalf("request %+v", got)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := opts.OnCodexThread(cancelled, "thread-1", "confirmed"); err != nil {
		t.Fatalf("post-cancel callback failed: %v", err)
	}
	if got.State != "confirmed" {
		t.Fatalf("post-cancel request %+v", got)
	}
	// Pre-submit states must fail closed once the run context is cancelled.
	if err := opts.OnCodexThread(cancelled, "thread-1", "candidate"); err == nil {
		t.Fatal("cancelled pre-submit callback must fail closed")
	}
}

func TestStandaloneCodexStaysTemporary(t *testing.T) {
	backend := &followupBackend{}
	d, _ := codexTestDaemon(t, backend)
	task := protocol.ClaimedTask{
		ID: "task-1", Provider: "codex", RuntimeID: "r", Source: "api", Prompt: "hi",
	}
	if _, err := d.executeTaskAttempt(t.Context(), task, t.TempDir(), "", nil, "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	opts := backend.turnOpts
	if opts.CodexPersistent || opts.OnCodexThread != nil || opts.CodexThreadID != "" || opts.CodexThreadState != "" {
		t.Fatalf("standalone task got persistent options: %+v", opts)
	}
}

func TestCodexSessionIssueTask(t *testing.T) {
	backend := &followupBackend{}
	d, _ := codexTestDaemon(t, backend)
	task := protocol.ClaimedTask{
		ID: "task-2", Provider: "codex", RuntimeID: "r", Source: "cli", Prompt: "hi",
		IssueID: "issue-1", SessionGeneration: 2, CodexThreadState: "fresh",
	}
	if err := d.validateRoute(task); err != nil {
		t.Fatal(err)
	}
	if _, err := d.executeTaskAttempt(t.Context(), task, t.TempDir(), "", nil, "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if !backend.turnOpts.CodexPersistent || backend.turnOpts.CodexThreadState != "fresh" || backend.turnOpts.OnCodexThread == nil {
		t.Fatalf("issue options %+v", backend.turnOpts)
	}
}

func TestReportCodexThreadStopsOnPermanentError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "stale claim", http.StatusConflict)
	}))
	defer srv.Close()
	d, _ := codexTestDaemon(t, &followupBackend{})
	d.cfg.ServerURL = srv.URL
	d.client = NewClient(d.cfg, "test", srv.Client())
	task := protocol.ClaimedTask{ID: "task-1", Provider: "codex", RuntimeID: "r", SessionGeneration: 1}
	err := d.reportCodexThread(t.Context(), task, "thread-1", "candidate")
	if err == nil {
		t.Fatal("expected permanent error")
	}
	if hits.Load() != 1 {
		t.Fatalf("permanent error retried %d times", hits.Load())
	}
}

func TestReportCodexThreadSuccessClearsFailedCheckpoint(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "stale claim", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d, _ := codexTestDaemon(t, &followupBackend{})
	d.cfg.ServerURL = srv.URL
	d.client = NewClient(d.cfg, "test", srv.Client())
	task := protocol.ClaimedTask{ID: "task-1", Provider: "codex", RuntimeID: "r", SessionGeneration: 1}
	if err := d.reportCodexThread(t.Context(), task, "thread-1", "confirmed"); err == nil {
		t.Fatal("expected first callback to fail")
	}
	if _, ok := d.pendingCodexThreads.Load(task.ID); !ok {
		t.Fatal("failed confirmed checkpoint was not retained")
	}
	fail.Store(false)
	if err := d.reportCodexThread(t.Context(), task, "thread-1", "confirmed"); err != nil {
		t.Fatalf("later callback failed: %v", err)
	}
	if _, ok := d.pendingCodexThreads.Load(task.ID); ok {
		t.Fatal("pending checkpoint remained after a successful callback")
	}
}

func TestReportCodexThreadHangingRespectsCallerDeadline(t *testing.T) {
	for _, tc := range []struct {
		state       string
		wantPending bool
	}{
		{"confirmed", true},
		{"lost", true},
		{"candidate", false},
		{"submitted", false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			var hits atomic.Int32
			var serverCanceled atomic.Bool
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				started <- struct{}{}
				select {
				case <-r.Context().Done():
					serverCanceled.Store(true)
				case <-release:
				}
			}))
			defer func() {
				close(release)
				srv.Close()
			}()

			d, _ := codexTestDaemon(t, &followupBackend{})
			d.cfg.ServerURL = srv.URL
			d.client = NewClient(d.cfg, "test", srv.Client())

			// The agent passes confirmed/lost a timeout context detached from
			// the cancelled run. The daemon must keep that tighter deadline
			// instead of extending it to messageHTTPTimeout.
			runCtx, cancelRun := context.WithCancel(t.Context())
			cancelRun()
			shortCtx, cancelShort := context.WithTimeout(context.WithoutCancel(runCtx), 150*time.Millisecond)
			defer cancelShort()

			task := protocol.ClaimedTask{
				ID: "task-1", Provider: "codex", RuntimeID: "r", Source: "api",
				ConversationID: "conv", SessionGeneration: 4,
				DispatchedAt: "2026-12-17T10:00:00Z",
			}
			start := time.Now()
			err := d.reportCodexThread(shortCtx, task, "thread-1", tc.state)
			elapsed := time.Since(start)
			if err == nil {
				t.Fatal("hanging callback succeeded")
			}
			if elapsed >= 2*time.Second {
				t.Fatalf("callback waited %s; caller deadline was not preserved", elapsed)
			}
			select {
			case <-started:
			default:
				t.Fatal("callback never reached the server")
			}
			deadline := time.Now().Add(time.Second)
			for !serverCanceled.Load() && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if !serverCanceled.Load() {
				t.Fatal("hanging server request was not cancelled at the caller deadline")
			}
			if hits.Load() != 1 {
				t.Fatalf("hanging request retried %d times after the deadline", hits.Load())
			}

			value, ok := d.pendingCodexThreads.Load("task-1")
			if !tc.wantPending {
				if ok {
					t.Fatalf("%s checkpoint unexpectedly retained: %+v", tc.state, value)
				}
				return
			}
			if !ok {
				t.Fatalf("%s checkpoint was not retained", tc.state)
			}
			got, ok := value.(protocol.CodexThreadRequest)
			if !ok || got.RuntimeID != "r" || got.DispatchedAt != "2026-12-17T10:00:00Z" ||
				got.SessionGeneration != 4 || got.ThreadID != "thread-1" || got.State != tc.state {
				t.Fatalf("retained checkpoint = %+v", value)
			}
		})
	}
}

func TestReportTerminalAttachesPendingFinalCodexThread(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    string
		payload any
	}{
		{"complete", terminalReportKindComplete, protocol.TaskCompleteRequest{Output: "done"}},
		{"fail", terminalReportKindFail, protocol.TaskFailRequest{Error: "boom", FailureReason: agent.SessionUnrecoverableReason}},
		{"cancel-ack", terminalReportKindCancelAck, protocol.TaskCancelAckRequest{Output: "partial"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got struct {
				CodexThread *protocol.CodexThreadRequest `json:"codex_thread"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/daemon/tasks/task-1/codex-thread":
					http.Error(w, "stale claim", http.StatusConflict)
				default:
					if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
						t.Errorf("decode terminal payload: %v", err)
					}
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer srv.Close()

			d, _ := codexTestDaemon(t, &followupBackend{})
			d.cfg.ServerURL = srv.URL
			d.client = NewClient(d.cfg, "test", srv.Client())
			d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
			task := protocol.ClaimedTask{
				ID: "task-1", Provider: "codex", RuntimeID: "r", Source: "api",
				ConversationID: "conv", SessionGeneration: 2,
				DispatchedAt: "2026-12-17T10:00:00Z",
			}
			if err := d.reportCodexThread(t.Context(), task, "thread-2", "confirmed"); err == nil {
				t.Fatal("expected callback failure")
			}
			d.reportTerminal(t.Context(), tc.kind, task.ID, tc.payload)

			want := protocol.CodexThreadRequest{
				RuntimeID: "r", DispatchedAt: "2026-12-17T10:00:00Z",
				SessionGeneration: 2, ThreadID: "thread-2", State: "confirmed",
			}
			if got.CodexThread == nil || *got.CodexThread != want {
				t.Fatalf("terminal codex_thread = %+v, want %+v", got.CodexThread, want)
			}
			if _, ok := d.pendingCodexThreads.Load("task-1"); ok {
				t.Fatal("pending checkpoint remained after terminal enqueue")
			}
		})
	}
}

func TestCodexThreadFailedCheckpointSurvivesTerminalOutboxReplay(t *testing.T) {
	var codexHits, terminalHits atomic.Int32
	var failTerminal atomic.Bool
	failTerminal.Store(true)
	bodies := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/daemon/tasks/task-1/codex-thread":
			codexHits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case "/api/daemon/tasks/task-1/cancel-ack":
			terminalHits.Add(1)
			bodies <- body
			if failTerminal.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d, _ := codexTestDaemon(t, &followupBackend{})
	d.cfg.ServerURL = srv.URL
	d.client = NewClient(d.cfg, "test", srv.Client())
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	task := protocol.ClaimedTask{
		ID: "task-1", Provider: "codex", RuntimeID: "r", Source: "api",
		ConversationID: "conv", SessionGeneration: 7,
		DispatchedAt: "2026-12-17T10:00:00Z",
	}
	if err := d.reportCodexThread(t.Context(), task, "thread-7", "lost"); err == nil {
		t.Fatal("expected 503 callback failure")
	}
	if codexHits.Load() != 3 {
		t.Fatalf("codex callback attempts = %d, want 3", codexHits.Load())
	}
	if _, ok := d.pendingCodexThreads.Load(task.ID); !ok {
		t.Fatal("lost checkpoint was not retained after 503")
	}

	// The terminal endpoint is also down. reportTerminal must persist the
	// checkpoint in the outbox rather than losing it.
	d.reportTerminal(t.Context(), terminalReportKindCancelAck, task.ID, protocol.TaskCancelAckRequest{
		Output: "partial", WorkDir: "/tmp/work",
	})
	if terminalHits.Load() != 1 {
		t.Fatalf("terminal attempts = %d, want 1", terminalHits.Load())
	}
	if _, ok := d.pendingCodexThreads.Load(task.ID); ok {
		t.Fatal("pending checkpoint remained in memory after outbox enqueue")
	}
	firstBody := <-bodies
	want := protocol.CodexThreadRequest{
		RuntimeID: "r", DispatchedAt: "2026-12-17T10:00:00Z",
		SessionGeneration: 7, ThreadID: "thread-7", State: "lost",
	}
	var first struct {
		CodexThread *protocol.CodexThreadRequest `json:"codex_thread"`
	}
	if err := json.Unmarshal(firstBody, &first); err != nil {
		t.Fatalf("decode first terminal payload: %v", err)
	}
	if first.CodexThread == nil || *first.CodexThread != want {
		t.Fatalf("first terminal codex_thread = %+v, want %+v", first.CodexThread, want)
	}

	// Simulate a restart: the replacement store reads the persisted outbox
	// payload and replays it unchanged.
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	failTerminal.Store(false)
	pending, delivered := d.reports.replayOnce(t.Context(), d.deliverTerminalReport)
	if pending != 0 || delivered != 1 {
		t.Fatalf("replay = pending %d delivered %d, want 0/1", pending, delivered)
	}
	replayedBody := <-bodies
	if !bytes.Equal(firstBody, replayedBody) {
		t.Fatalf("replayed payload changed:\nfirst:  %s\nreplay: %s", firstBody, replayedBody)
	}
	var replayed struct {
		CodexThread *protocol.CodexThreadRequest `json:"codex_thread"`
	}
	if err := json.Unmarshal(replayedBody, &replayed); err != nil {
		t.Fatalf("decode replayed terminal payload: %v", err)
	}
	if replayed.CodexThread == nil || *replayed.CodexThread != want {
		t.Fatalf("replayed terminal codex_thread = %+v, want %+v", replayed.CodexThread, want)
	}
	if items, err := d.reports.pending(); err != nil || len(items) != 0 {
		t.Fatalf("outbox after replay = %+v, err %v", items, err)
	}
}

func TestPendingCodexThreadIsPerTaskAndRejectsNonFinalStates(t *testing.T) {
	var mu sync.Mutex
	got := make(map[string]*protocol.CodexThreadRequest)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		taskID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/daemon/tasks/"), "/fail")
		var req struct {
			CodexThread *protocol.CodexThreadRequest `json:"codex_thread"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode terminal payload: %v", err)
		}
		mu.Lock()
		got[taskID] = req.CodexThread
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	d, _ := codexTestDaemon(t, &followupBackend{})
	d.cfg.ServerURL = srv.URL
	d.client = NewClient(d.cfg, "test", srv.Client())
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	checkpoint := protocol.CodexThreadRequest{
		RuntimeID: "r", DispatchedAt: "2026-12-17T10:00:00Z",
		SessionGeneration: 1, ThreadID: "thread-a", State: "confirmed",
	}
	d.pendingCodexThreads.Store("task-a", checkpoint)
	d.pendingCodexThreads.Store("task-b", protocol.CodexThreadRequest{
		RuntimeID: "r", DispatchedAt: "2026-12-17T10:00:00Z",
		SessionGeneration: 1, ThreadID: "thread-b", State: "submitted",
	})

	d.reportTerminal(t.Context(), terminalReportKindFail, "task-b", protocol.TaskFailRequest{Error: "boom", FailureReason: "agent_error"})
	d.reportTerminal(t.Context(), terminalReportKindFail, "task-c", protocol.TaskFailRequest{Error: "boom", FailureReason: "agent_error"})
	if _, ok := d.pendingCodexThreads.Load("task-a"); !ok {
		t.Fatal("task-a checkpoint was consumed by another task")
	}
	if _, ok := d.pendingCodexThreads.Load("task-b"); ok {
		t.Fatal("non-final checkpoint was not discarded")
	}
	mu.Lock()
	if got["task-b"] != nil || got["task-c"] != nil {
		t.Fatalf("non-final or cross-task checkpoint attached: task-b=%+v task-c=%+v", got["task-b"], got["task-c"])
	}
	mu.Unlock()

	d.reportTerminal(t.Context(), terminalReportKindFail, "task-a", protocol.TaskFailRequest{Error: "boom", FailureReason: "agent_error"})
	mu.Lock()
	defer mu.Unlock()
	if got["task-a"] == nil || *got["task-a"] != checkpoint {
		t.Fatalf("task-a checkpoint = %+v, want %+v", got["task-a"], checkpoint)
	}
	if _, ok := d.pendingCodexThreads.Load("task-a"); ok {
		t.Fatal("task-a checkpoint remained after terminal delivery")
	}
}

func TestClassifyExecuteFailureSessionUnrecoverable(t *testing.T) {
	if got := classifyExecuteFailure(agent.ErrSessionUnrecoverable); got != agent.SessionUnrecoverableReason {
		t.Fatalf("classifyExecuteFailure(ErrSessionUnrecoverable) = %q, want %q", got, agent.SessionUnrecoverableReason)
	}
	wrapped := fmt.Errorf("verify codex thread history: %w", agent.ErrSessionUnrecoverable)
	if got := classifyExecuteFailure(wrapped); got != agent.SessionUnrecoverableReason {
		t.Fatalf("classifyExecuteFailure(wrapped) = %q, want %q", got, agent.SessionUnrecoverableReason)
	}
}

func TestLostStateMapsToSessionUnrecoverable(t *testing.T) {
	d, _ := codexTestDaemon(t, &followupBackend{})
	task := protocol.ClaimedTask{
		Provider: "codex", RuntimeID: "r", Source: "api", Prompt: "hi",
		ConversationID: "conv", SessionGeneration: 1,
		CodexThreadState: "lost", CodexThreadID: "thread-1",
	}
	err := d.validateRoute(task)
	if err == nil {
		t.Fatal("lost session was accepted")
	}
	if got := classifyExecuteFailure(err); got != agent.SessionUnrecoverableReason {
		t.Fatalf("lost state classified as %q, want %q (%v)", got, agent.SessionUnrecoverableReason, err)
	}
}

type unrecoverableBackend struct {
	result agent.Result
	err    error
}

func (b *unrecoverableBackend) Execute(context.Context, string, agent.ExecOptions) (*agent.Session, error) {
	if b.err != nil {
		return nil, b.err
	}
	messages := make(chan agent.Message)
	close(messages)
	results := make(chan agent.Result, 1)
	results <- b.result
	close(results)
	return &agent.Session{Messages: messages, Result: results}, nil
}

func TestHandleTaskReportsSessionUnrecoverable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend agent.Backend
	}{
		{"execute-error", &unrecoverableBackend{err: fmt.Errorf("verify codex thread history: %w", agent.ErrSessionUnrecoverable)}},
		{"result-reason", &unrecoverableBackend{result: agent.Result{Status: agent.StatusFailed, Error: "codex session history is gone", FailureReason: agent.SessionUnrecoverableReason}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var failBody protocol.TaskFailRequest
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/status"):
					_, _ = w.Write([]byte(`{"task_id":"task-1","status":"running"}`))
				case strings.HasSuffix(r.URL.Path, "/start"):
					_, _ = w.Write([]byte(`{"id":"task-1","status":"running"}`))
				case strings.HasSuffix(r.URL.Path, "/fail"):
					_ = json.NewDecoder(r.Body).Decode(&failBody)
					_, _ = w.Write([]byte(`{"id":"task-1","status":"failed"}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			cfg := Config{
				ServerURL:          server.URL,
				DaemonToken:        "t",
				WorkspacesRoot:     t.TempDir(),
				PollInterval:       time.Hour,
				HeartbeatInterval:  time.Hour,
				CancelPollInterval: time.Hour,
				DeviceName:         "test",
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := New(cfg, logger, nil)
			d.client = NewClient(cfg, "d1", server.Client())
			d.reports = newTerminalReportStore(cfg, "d1", logger)
			d.engines["codex"] = mockEngine("codex", tc.backend)
			models := newRuntimeModels()
			models.setModels([]protocol.RuntimeModel{{ID: "codex-model"}})
			models.markModelsReported(models.pendingModels())
			d.installRuntime(Runtime{ID: "r", Provider: "codex", models: models})

			task := protocol.ClaimedTask{
				ID: "task-1", Provider: "codex", RuntimeID: "r", Source: "api", Prompt: "hi",
				Cwd: t.TempDir(), Model: "codex-model",
				ConversationID: "conv", SessionGeneration: 1,
				CodexThreadState: "confirmed", CodexThreadID: "thread-1",
			}
			d.handleTask(context.Background(), task)
			if failBody.FailureReason != agent.SessionUnrecoverableReason {
				t.Fatalf("fail reason = %q, want %q (%+v)", failBody.FailureReason, agent.SessionUnrecoverableReason, failBody)
			}
		})
	}
}
