package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
	models.setModels([]protocol.RuntimeModel{{ID: "vision", Input: []string{"text", "image"}}, {ID: "text"}})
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
	if opts.Source != "api" || opts.ThinkingLevel != "high" || len(opts.AppendSystemPrompts) != 1 || opts.CodexSupportsImages == nil || !opts.CodexSupportsImages("vision") || opts.CodexSupportsImages("text") || opts.CodexSupportsImages("missing") {
		t.Fatalf("execution options %+v", opts)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	models.probeLoop(ctx, d.logger, stubModelLister(func(context.Context, string) ([]protocol.RuntimeModel, error) {
		cancel()
		return nil, agent.ErrCodexLoginRequired
	}), "codex", time.Hour)
	if opts.CodexSupportsImages("vision") || d.validateRoute(task) == nil || string(models.pendingModels()) != "[]" {
		t.Fatal("stale Codex catalog after logout")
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
