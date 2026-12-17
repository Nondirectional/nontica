package daemon

import (
	"context"
	"encoding/json"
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

	"github.com/gorilla/websocket"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func mockEngine(provider string, backend agent.Backend) engine {
	return engine{
		backend: backend, executable: "fake-" + provider,
		probe: func(context.Context, string) (string, error) { return provider + "-version", nil },
		models: stubModelLister(func(context.Context, string) ([]protocol.RuntimeModel, error) {
			return []protocol.RuntimeModel{{ID: provider + "-model", Provider: "vendor"}}, nil
		}),
	}
}

func TestProviderRegistrationsAreIndependent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		providers []string
		legacy    bool
	}{
		{"codex-only", []string{"codex"}, false},
		{"both", []string{"pi", "codex"}, false},
		{"legacy-server", []string{"codex", "pi"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			var rejected atomic.Bool
			reported := make(chan string, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/daemon/register":
					var req protocol.DaemonRegisterRequest
					if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Runtimes) != 1 {
						t.Error("expected a single-provider registration")
						w.WriteHeader(400)
						return
					}
					rt := req.Runtimes[0]
					if !slices.Contains(tc.providers, rt.Provider) || rt.CLIVersion != rt.Provider+"-version" {
						t.Errorf("unexpected runtime: %+v", rt)
					}
					if rt.Provider == "codex" {
						if !slices.Contains(rt.Capabilities, protocol.CapabilityCodex) {
							t.Error("missing capability")
						}
						if tc.legacy {
							rejected.Store(true)
							http.Error(w, "unsupported provider: codex", 400)
							return
						}
					}
					_ = json.NewEncoder(w).Encode(protocol.DaemonRegisterResponse{Runtimes: []protocol.RegisteredRuntime{{ID: rt.Provider, Provider: rt.Provider}}})
				case "/api/daemon/heartbeat":
					var req protocol.DaemonHeartbeatRequestPayload
					_ = json.NewDecoder(r.Body).Decode(&req)
					if len(req.Models) > 0 {
						if req.Models[0].ID != req.RuntimeID+"-model" {
							t.Errorf("mixed catalog: %+v", req)
						}
						select {
						case reported <- req.RuntimeID:
						default:
						}
					}
					_ = json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: req.RuntimeID, Status: "ok"})
				case "/api/daemon/tasks/claim":
					var req protocol.ClaimTasksRequest
					_ = json.NewDecoder(r.Body).Decode(&req)
					if tc.legacy && slices.Contains(req.RuntimeIDs, "codex") {
						t.Error("rejected runtime still in poller")
					}
					_, _ = io.WriteString(w, "{}")
				default:
					if strings.HasSuffix(r.URL.Path, "recover-orphans") {
						_, _ = io.WriteString(w, "{}")
						return
					}
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			d := New(Config{Providers: tc.providers, ServerURL: srv.URL, DaemonToken: "test", WorkspacesRoot: root, HeartbeatInterval: 10 * time.Millisecond, PollInterval: 10 * time.Millisecond}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
			for _, p := range tc.providers {
				d.engines[p] = mockEngine(p, refusingBackend{})
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			done := make(chan error, 1)
			go func() { done <- d.Run(ctx) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			want := len(tc.providers)
			if tc.legacy {
				want--
			}
			got := map[string]bool{}
			for len(got) < want || (tc.legacy && !rejected.Load()) {
				select {
				case <-ctx.Done():
					t.Fatalf("reported=%v rejected=%v", got, rejected.Load())
				case id := <-reported:
					got[id] = true
				case <-time.After(20 * time.Millisecond):
				}
			}
			if len(d.runtimeIDs()) != want {
				t.Fatalf("runtimes=%v", d.runtimeIDs())
			}
		})
	}
}

func TestRuntimeHeartbeatRetriesOnlyItsOwnCatalog(t *testing.T) {
	var mu sync.Mutex
	var requests []protocol.DaemonHeartbeatRequestPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.DaemonHeartbeatRequestPayload
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, req)
		if len(requests) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: req.RuntimeID, Status: "ok"})
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	pi := Runtime{ID: "pi", models: newRuntimeModels()}
	codex := Runtime{ID: "codex", models: newRuntimeModels()}
	pi.models.setModels([]protocol.RuntimeModel{{ID: "x"}})
	codex.models.setModels([]protocol.RuntimeModel{{ID: "y"}})
	for _, rt := range []Runtime{pi, codex, pi, codex} {
		d.sendRuntimeHeartbeat(t.Context(), rt)
	}
	script := writeFakePi(t, `echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":[]}}'`)
	empty, err := (&rpcModelProbe{}).ListModels(t.Context(), script)
	if err != nil {
		t.Fatal(err)
	}
	pi.models.setModels(empty)
	d.sendRuntimeHeartbeat(t.Context(), pi)
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 5 || len(requests[0].Models) != 1 || len(requests[1].Models) != 1 || len(requests[2].Models) != 1 ||
		requests[0].Models[0].ID != "x" || requests[1].Models[0].ID != "y" || requests[2].Models[0].ID != "x" ||
		len(requests[3].Models) != 0 || requests[3].ModelsChanged || requests[4].RuntimeID != "pi" || !requests[4].ModelsChanged {
		t.Fatalf("expected x (failed), y, x, unchanged, clear: %+v", requests)
	}
}

// A single free slot must alternate providers even with both queues full.
// The fake server always gives work to the first runtime, just like the DB.
func TestMixedRuntimePollerSharesSlotsAndRotates(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	var claims, completed atomic.Int32
	complete := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/tasks/claim" {
			var req protocol.ClaimTasksRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.RuntimeIDs) != 2 || req.MaxTasks != 1 || !slices.Contains(req.Capabilities, protocol.CapabilityCodex) {
				t.Errorf("bad claim: %+v", req)
				w.WriteHeader(400)
				return
			}
			n := claims.Add(1)
			if n > 2 {
				_, _ = io.WriteString(w, "{}")
				return
			}
			if completed.Load() != n-1 {
				t.Error("claim exceeded shared slot limit")
			}
			id := req.RuntimeIDs[0]
			_ = json.NewEncoder(w).Encode(protocol.ClaimTasksResponse{Tasks: []protocol.ClaimedTask{{
				ID: "task-" + id, Provider: id, Source: "cli", RuntimeID: id, Cwd: root, Prompt: id, AgentMCPInheritPi: true, AgentExtensionsInheritPi: true,
			}}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/fail") {
			t.Error("unexpected task failure")
		}
		if strings.HasSuffix(r.URL.Path, "/complete") && completed.Add(1) == 2 {
			close(complete)
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()
	pi, codex := &followupBackend{}, &followupBackend{}
	d := New(Config{ServerURL: srv.URL, Providers: []string{"pi", "codex"}, MaxConcurrent: 1, WorkspacesRoot: root, PollInterval: 20 * time.Millisecond}, nil, pi)
	d.client = NewClient(d.cfg, "test", srv.Client())
	d.reports = newTerminalReportStore(d.cfg, "test", d.logger)
	d.engines["codex"] = mockEngine("codex", codex)
	for _, p := range d.cfg.Providers {
		catalog := newRuntimeModels()
		catalog.setModels([]protocol.RuntimeModel{{ID: p + "-model"}})
		catalog.markModelsReported(catalog.pendingModels())
		d.installRuntime(Runtime{ID: p, Provider: p, models: catalog})
	}
	if d.validateRoute(protocol.ClaimedTask{RuntimeID: "codex"}) == nil || d.validateRoute(protocol.ClaimedTask{Provider: "codex", RuntimeID: "pi"}) == nil {
		t.Fatal("provider mismatch accepted")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); _ = d.pollLoop(ctx, make(chan taskWakeup)) }()
	select {
	case <-complete:
		cancel()
	case <-ctx.Done():
		t.Error("poller stalled")
	}
	<-done
	if pi.calls != 1 || codex.calls != 1 || codex.turnOpts.ExecutablePath != "fake-codex" || codex.turnOpts.Source != "cli" || codex.turnOpts.SessionPath != "" || codex.turnOpts.InheritPiExtensions || codex.turnOpts.InheritPiMCP {
		t.Fatalf("pi=%d codex=%d opts=%+v", pi.calls, codex.calls, codex.turnOpts)
	}
}

func TestCodexOnlyWithoutAdapterFailsBeforeProbingPi(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	d := New(Config{Providers: []string{"codex"}, ServerURL: "http://localhost", DaemonToken: "test", WorkspacesRoot: root}, nil, nil)
	delete(d.engines, protocol.ProviderCodex)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := d.Run(ctx); err == nil || !strings.Contains(err.Error(), "no execution adapter") || ctx.Err() != nil {
		t.Fatalf("Codex-only startup with no adapter: %v", err)
	}
}

func TestGoneRenewsOnlyAffectedRegistration(t *testing.T) {
	var registrations, recoveries atomic.Int32
	renewed := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/daemon/register":
			id := "old"
			if registrations.Add(1) > 1 {
				id = "new"
			}
			_ = json.NewEncoder(w).Encode(protocol.DaemonRegisterResponse{Runtimes: []protocol.RegisteredRuntime{{ID: id, Provider: "codex"}}})
		case "/api/daemon/heartbeat":
			var req protocol.DaemonHeartbeatRequestPayload
			_ = json.NewDecoder(r.Body).Decode(&req)
			gone := req.RuntimeID == "old" && len(req.Models) > 0
			if req.RuntimeID == "new" && len(req.Models) == 1 && req.Models[0].ID == "codex-model" {
				signalPollerWakeup(renewed)
			}
			_ = json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: req.RuntimeID, RuntimeGone: gone})
		default:
			if strings.HasSuffix(r.URL.Path, "recover-orphans") {
				recoveries.Add(1)
			}
			_, _ = io.WriteString(w, "{}")
		}
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL, HeartbeatInterval: 10 * time.Millisecond}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	pi := Runtime{ID: "pi", Provider: "pi", models: newRuntimeModels()}
	pi.models.setModels([]protocol.RuntimeModel{{ID: "pi-model"}})
	d.installRuntime(pi)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); d.runProvider(ctx, "codex", mockEngine("codex", refusingBackend{})) }()
	defer func() { cancel(); <-done }()
	select {
	case <-renewed:
	case <-ctx.Done():
		t.Fatal("replacement registration failed to resend models")
	}
	if ids := d.runtimeIDs(); !slices.Equal(ids, []string{"new", "pi"}) || len(pi.models.pendingModels()) == 0 || recoveries.Load() != 1 {
		t.Fatalf("registered=%v recoveries=%d Pi pending=%s", ids, recoveries.Load(), pi.models.pendingModels())
	}
}

func TestCodexClaimPausesUntilCatalogAck(t *testing.T) {
	var beats atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if beats.Add(1) == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{RuntimeID: "codex", Status: "ok"})
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	backend := &followupBackend{}
	d.engines["codex"] = mockEngine("codex", backend)
	d.installRuntime(Runtime{ID: "pi", Provider: "pi"})
	rt := Runtime{ID: "codex", Provider: "codex", models: newRuntimeModels()}
	d.installRuntime(rt)
	check := func(ready bool) {
		t.Helper()
		ids, caps := d.claimTargets()
		if !slices.Contains(ids, "pi") || slices.Contains(ids, "codex") != ready || slices.Contains(caps, protocol.CapabilityCodex) != ready {
			t.Fatalf("ready=%t, ids=%v, caps=%v", ready, ids, caps)
		}
	}
	ctx := t.Context()
	rt.models.setModels([]protocol.RuntimeModel{{ID: "a"}})
	check(false)
	d.sendRuntimeHeartbeat(ctx, rt)
	check(true)
	task := protocol.ClaimedTask{Provider: "codex", RuntimeID: "codex", Source: "api", Model: "a"}
	if err := d.validateRoute(task); err != nil {
		t.Fatal(err)
	}
	// A response for A arrives while the daemon is trying to publish B.
	rt.models.setModels([]protocol.RuntimeModel{{ID: "b"}})
	d.sendRuntimeHeartbeat(ctx, rt)
	check(false)
	expectRejected := func() {
		t.Helper()
		if err := d.validateRoute(task); err == nil || classifyExecuteFailure(err) != "runtime_recovery" {
			t.Fatalf("stale route: %v", err)
		}
		if _, err := d.executeTaskAttempt(ctx, task, "", "", nil, "", nil, nil, nil); err == nil || backend.calls != 0 {
			t.Fatalf("started removed model, calls=%d err=%v", backend.calls, err)
		}
	}
	expectRejected()
	d.sendRuntimeHeartbeat(ctx, rt)
	check(true)
	expectRejected()
	task.Model = "b"
	if err := d.validateRoute(task); err != nil {
		t.Fatal(err)
	}
	rt.models.setModels(nil)
	d.sendRuntimeHeartbeat(ctx, rt)
	check(false)
}

func TestWakeupResubscribesWhenRuntimeSetChanges(t *testing.T) {
	subscriptions := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		subscriptions <- r.URL.Query().Get("runtime_ids")
		for {
			if _, _, err = conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	d := New(Config{ServerURL: srv.URL}, nil, nil)
	d.client = NewClient(d.cfg, "test", srv.Client())
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); d.taskWakeupLoop(ctx, make(chan taskWakeup, 4)) }()
	defer func() { cancel(); <-done }()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-subscriptions:
			if got != want {
				t.Fatalf("subscription=%q want=%q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("missing subscription for %q", want)
		}
	}
	d.installRuntime(Runtime{ID: "pi", Provider: "pi"})
	expect("pi")
	d.installRuntime(Runtime{ID: "codex", Provider: "codex"})
	expect("codex,pi")
	d.mu.Lock()
	delete(d.runtimes, "pi")
	d.mu.Unlock()
	d.runtimeChanged()
	expect("codex")
}
