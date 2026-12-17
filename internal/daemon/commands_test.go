package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// fakeCommandLister records the probe options and returns a canned catalog, so
// these tests never spawn a real pi.
type fakeCommandLister struct {
	mu            sync.Mutex
	calls         int
	lastOpts      agent.ExecOptions
	commands      []protocol.CommandInfo
	err           error
	codexCalls    int
	lastCodexExec string
	lastCodexOpts agent.ExecOptions
	codexCommands []protocol.CommandInfo
	codexErr      error
	codexHook     func(agent.ExecOptions)
}

func (f *fakeCommandLister) ListCommands(_ context.Context, _ string, opts agent.ExecOptions) ([]protocol.CommandInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastOpts = opts
	return f.commands, f.err
}

func (f *fakeCommandLister) ListCodexSkills(_ context.Context, executable string, opts agent.ExecOptions) ([]protocol.CommandInfo, error) {
	f.mu.Lock()
	f.codexCalls++
	f.lastCodexExec = executable
	f.lastCodexOpts = opts
	commands, err, hook := f.codexCommands, f.codexErr, f.codexHook
	f.mu.Unlock()
	if hook != nil {
		hook(opts)
	}
	return commands, err
}

func (f *fakeCommandLister) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeCommandLister) codexCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.codexCalls
}

func (f *fakeCommandLister) codexProbe() (string, agent.ExecOptions) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastCodexExec, f.lastCodexOpts
}

// commandReportServer is a stand-in for POST /api/daemon/runtime-commands.
type commandReportServer struct {
	mu       sync.Mutex
	requests []protocol.ReportRuntimeCommandsRequest
	status   int
	srv      *httptest.Server
}

func newCommandReportServer(t *testing.T, status int) *commandReportServer {
	t.Helper()
	rs := &commandReportServer{status: status}
	rs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/runtime-commands" || r.Method != http.MethodPost {
			http.Error(w, "unexpected route", http.StatusNotFound)
			return
		}
		var req protocol.ReportRuntimeCommandsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		rs.mu.Lock()
		rs.requests = append(rs.requests, req)
		rs.mu.Unlock()
		w.WriteHeader(rs.status)
	}))
	t.Cleanup(rs.srv.Close)
	return rs
}

func (rs *commandReportServer) snapshot() []protocol.ReportRuntimeCommandsRequest {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return append([]protocol.ReportRuntimeCommandsRequest(nil), rs.requests...)
}

// newCommandsTestDaemon builds a daemon wired to a fake report server and an
// isolated HOME (the MCP extension is unpacked under ~/.nontica/extensions; a
// test must never touch the developer's real one).
func newCommandsTestDaemon(t *testing.T, serverURL string, logTo io.Writer) *Daemon {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg := Config{
		ServerURL:          serverURL,
		DaemonToken:        "t",
		WorkspacesRoot:     t.TempDir(),
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(logTo, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := New(cfg, logger, refusingBackend{})
	d.client = NewClient(cfg, "d1", &http.Client{})
	d.daemonID = "d1"
	return d
}

// setRuntimes installs runtime fixtures through the production installation
// path. Runtime is the daemon's local view, not the server's wire DTO.
func (d *Daemon) setRuntimes(runtimes []Runtime) {
	for _, rt := range runtimes {
		d.installRuntime(rt)
	}
}

func commandRequestPayload() protocol.DaemonRequestCommandsPayload {
	return protocol.DaemonRequestCommandsPayload{
		RequestID: "req-1",
		RuntimeID: "rt-1",
		AgentID:   "agent-1",
		ProjectID: "project-1",
		Cwd:       "/repo",
		Agent: protocol.CommandAgentSnapshot{
			Skills:              []string{"/repo/.pi/skills/deploy"},
			ExtensionsInheritPi: true,
			MCPEnabled:          true,
			MCPServers:          []protocol.MCPServerConfig{{Name: "fs", Command: "npx"}},
			MCPInheritPi:        true,
		},
	}
}

func TestCommandProbeInheritsPiWithoutCustomServers(t *testing.T) {
	d := newCommandsTestDaemon(t, "http://localhost", io.Discard)
	req := commandRequestPayload()
	req.Agent.MCPServers = nil
	opts, ok := d.commandProbeOptions(req)
	if !ok || !opts.InheritPiMCP || !opts.InheritPiExtensions {
		t.Fatal("command probe must inherit both Pi MCP and extensions")
	}
	if opts.MCPExtensionPath != "" {
		t.Fatalf("unexpected custom MCP extension %q", opts.MCPExtensionPath)
	}
	forbidEnv(t, opts.Env, "NONTICA_MCP_SERVERS")
}

// TestHandleCommandsRequestReportsCatalog pins the whole daemon-side path: the
// agent snapshot becomes probe options, the catalog is reported under the
// requested runtime with the daemon's identity and pi version.
func TestHandleCommandsRequestReportsCatalog(t *testing.T) {
	rs := newCommandReportServer(t, http.StatusNoContent)
	d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
	d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"}})
	lister := &fakeCommandLister{commands: []protocol.CommandInfo{{
		Name: "review", Source: "prompt", Path: "/home/u/.pi/agent/prompts/review.md", Scope: "user", Origin: "top-level",
	}}}
	d.commands = lister

	d.handleCommandsRequest(context.Background(), commandRequestPayload())

	if lister.callCount() != 1 {
		t.Fatalf("probe calls = %d, want 1", lister.callCount())
	}
	opts := lister.lastOpts
	if opts.Cwd != "/repo" || len(opts.Skills) != 1 || !opts.InheritPiMCP || !opts.InheritPiExtensions {
		t.Fatalf("probe options = %+v", opts)
	}
	// The agent's MCP servers must reach pi through the shared static extension
	// plus NONTICA_MCP_SERVERS — the same contract a task run has.
	if opts.MCPExtensionPath == "" {
		t.Fatal("MCP servers enabled but no extension path was prepared")
	}
	wantServersJSON, err := mcpServersEnvJSON(commandRequestPayload().Agent.MCPServers)
	if err != nil {
		t.Fatalf("render mcp servers: %v", err)
	}
	if len(opts.Env) != 1 || opts.Env[0] != "NONTICA_MCP_SERVERS="+wantServersJSON {
		t.Fatalf("probe env = %q, want NONTICA_MCP_SERVERS=%s", opts.Env, wantServersJSON)
	}

	reqs := rs.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("reports = %d, want 1", len(reqs))
	}
	got := reqs[0]
	if got.DaemonID != "d1" || got.RequestID != "req-1" || got.RuntimeID != "rt-1" ||
		got.AgentID != "agent-1" || got.ProjectID != "project-1" || got.Cwd != "/repo" || got.PiVersion != "1.6.1" {
		t.Fatalf("report = %+v", got)
	}
	if len(got.Commands) != 1 || got.Commands[0].Name != "review" {
		t.Fatalf("report commands = %+v", got.Commands)
	}
}

// TestHandleCommandsRequestBroadcastAndMerge covers the routing edges: an empty
// runtime id answers under this daemon's own runtime, a foreign one is ignored,
// and a request for the configuration already being probed never starts a
// second pi.
func TestHandleCommandsRequestBroadcastAndMerge(t *testing.T) {
	t.Run("empty runtime id uses this daemon's first runtime", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-b", Provider: protocol.ProviderPi, CLIVersion: "1.6.2"},
			{ID: "rt-a", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"},
		})
		d.commands = &fakeCommandLister{}
		payload := commandRequestPayload()
		payload.RuntimeID = ""

		d.handleCommandsRequest(context.Background(), payload)

		reqs := rs.snapshot()
		if len(reqs) != 1 || reqs[0].RuntimeID != "rt-a" {
			t.Fatalf("reports = %+v, want one report under the sorted first runtime rt-a", reqs)
		}
	})

	t.Run("foreign runtime is ignored", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi}})
		lister := &fakeCommandLister{}
		d.commands = lister

		payload := commandRequestPayload()
		payload.RuntimeID = "rt-other"
		d.handleCommandsRequest(context.Background(), payload)

		if lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("a foreign runtime must not be probed or reported (calls=%d, reports=%d)",
				lister.callCount(), len(rs.snapshot()))
		}
	})

	t.Run("duplicate key while probing is merged", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi}})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := commandRequestPayload()
		d.commandInflight = commandProbeKey(payload.AgentID, payload.ProjectID)

		d.handleCommandsRequest(context.Background(), payload)

		if lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("a merged request must not probe (calls=%d, reports=%d)",
				lister.callCount(), len(rs.snapshot()))
		}
		if d.commandInflight == "" {
			t.Fatal("a merged request must not clear the in-flight key of the running probe")
		}
	})
}

func TestHandleCommandsRequestSkipsNonPiRuntimes(t *testing.T) {
	t.Run("codex-only daemon ignores broadcast and codex target", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderCodex}})
		lister := &fakeCommandLister{}
		d.commands = lister

		d.handleCommandsRequest(context.Background(), commandRequestPayload())
		targeted := commandRequestPayload()
		targeted.RuntimeID = "rt-codex"
		d.handleCommandsRequest(context.Background(), targeted)

		if lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("a Codex-only daemon must not probe Pi (calls=%d, reports=%d)",
				lister.callCount(), len(rs.snapshot()))
		}
	})

	t.Run("codex target in mixed daemon is ignored", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-codex", Provider: protocol.ProviderCodex},
			{ID: "rt-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"},
		})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := commandRequestPayload()
		payload.RuntimeID = "rt-codex"

		d.handleCommandsRequest(context.Background(), payload)

		if lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("a Codex-targeted request must not probe Pi (calls=%d, reports=%d)",
				lister.callCount(), len(rs.snapshot()))
		}
	})

	t.Run("broadcast picks the first sorted pi runtime", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-a-codex", Provider: protocol.ProviderCodex},
			{ID: "rt-b-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"},
			{ID: "rt-c-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.2"},
		})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := commandRequestPayload()
		payload.RuntimeID = ""

		d.handleCommandsRequest(context.Background(), payload)

		reqs := rs.snapshot()
		if lister.callCount() != 1 || len(reqs) != 1 {
			t.Fatalf("broadcast probes = %d, reports = %d, want one of each", lister.callCount(), len(reqs))
		}
		if reqs[0].RuntimeID != "rt-b-pi" || reqs[0].PiVersion != "1.6.1" {
			t.Fatalf("report runtime = %q, version = %q, want rt-b-pi / 1.6.1", reqs[0].RuntimeID, reqs[0].PiVersion)
		}
	})
}

// TestHandleCommandsRequestIsBestEffort pins the failure contract: a probe
// error reports nothing, and a 404 report (old server) stays a single Debug
// line — no retry, no second POST.
func TestHandleCommandsRequestIsBestEffort(t *testing.T) {
	t.Run("probe failure reports nothing", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi}})
		d.commands = &fakeCommandLister{err: errors.New("pi exploded")}

		d.handleCommandsRequest(context.Background(), commandRequestPayload())

		if count := len(rs.snapshot()); count != 0 {
			t.Fatalf("reports = %d, want 0 after a probe failure", count)
		}
	})

	t.Run("404 report is dropped once", func(t *testing.T) {
		var logBuf bytes.Buffer
		var logMu sync.Mutex
		writer := writerFunc(func(p []byte) (int, error) {
			logMu.Lock()
			defer logMu.Unlock()
			return logBuf.Write(p)
		})
		rs := newCommandReportServer(t, http.StatusNotFound)
		d := newCommandsTestDaemon(t, rs.srv.URL, writer)
		d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi}})
		d.commands = &fakeCommandLister{}

		d.handleCommandsRequest(context.Background(), commandRequestPayload())

		reqs := rs.snapshot()
		if len(reqs) != 1 {
			t.Fatalf("reports = %d, want exactly one (no retry)", len(reqs))
		}
		logMu.Lock()
		logs := logBuf.String()
		logMu.Unlock()
		if !strings.Contains(logs, "does not accept runtime commands") {
			t.Fatalf("a 404 must be logged as an unsupported server, got:\n%s", logs)
		}
	})
}

// writerFunc adapts a function to io.Writer.
type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestReadTaskWakeupMessagesCommands checks the frame dispatch: the WS reader
// decodes daemon:request_commands and only queues it, so the reader goroutine
// never runs a pi process itself.
func TestReadTaskWakeupMessagesCommands(t *testing.T) {
	serverSide := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverSide <- conn
	}))
	defer srv.Close()

	d := newCommandsTestDaemon(t, srv.URL, io.Discard)
	wakeups := make(chan taskWakeup, 1)
	done := make(chan struct{}, 1)
	go func() {
		// The reader returns the socket's read error when the peer closes; that
		// is the expected end of this test, so only the exit itself matters.
		_ = d.readTaskWakeupMessages(wsConn(t, "ws"+strings.TrimPrefix(srv.URL, "http")), wakeups)
		done <- struct{}{}
	}()
	srvConn := <-serverSide

	payload, err := json.Marshal(commandRequestPayload())
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	frame, err := json.Marshal(protocol.Message{Type: protocol.EventDaemonRequestCommands, Payload: payload})
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if err := srvConn.WriteMessage(websocket.TextMessage, frame); err != nil {
		t.Fatalf("write frame: %v", err)
	}

	select {
	case got := <-d.commandRequests:
		if got.RequestID != "req-1" || got.RuntimeID != "rt-1" || got.AgentID != "agent-1" {
			t.Fatalf("queued payload = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the command request was not queued")
	}

	_ = srvConn.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the wakeup reader did not stop after the socket closed")
	}
}

// TestEnqueueCommandRequestDropsOldest pins the backpressure rule: the queue
// keeps the newest requests, so a burst of composer opens cannot grow memory or
// starve the request the user is actually waiting for.
func TestEnqueueCommandRequestDropsOldest(t *testing.T) {
	d := newCommandsTestDaemon(t, "http://127.0.0.1:1", io.Discard)
	for len(d.commandRequests) < commandRequestBuffer {
		d.enqueueCommandRequest(protocol.DaemonRequestCommandsPayload{RequestID: "old"})
	}
	d.enqueueCommandRequest(protocol.DaemonRequestCommandsPayload{RequestID: "newest"})

	if got := len(d.commandRequests); got != commandRequestBuffer {
		t.Fatalf("queue length = %d, want %d", got, commandRequestBuffer)
	}
	var newestSeen bool
	for len(d.commandRequests) > 0 {
		if req := <-d.commandRequests; req.RequestID == "newest" {
			newestSeen = true
		}
	}
	if !newestSeen {
		t.Fatal("the newest request must survive a full queue")
	}
}

func codexCommandRequestPayload() protocol.DaemonRequestCommandsPayload {
	payload := commandRequestPayload()
	payload.Provider = protocol.ProviderCodex
	payload.WorkspaceID = "ws-1"
	payload.RuntimeID = "rt-codex"
	return payload
}

func TestHandleCommandsRequestCodexCatalogAndIsolation(t *testing.T) {
	rs := newCommandReportServer(t, http.StatusNoContent)
	d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
	codexEngine := d.engines[protocol.ProviderCodex]
	codexEngine.executable = "/opt/codex"
	d.engines[protocol.ProviderCodex] = codexEngine
	d.setRuntimes([]Runtime{
		{ID: "rt-codex", Provider: protocol.ProviderCodex},
		{ID: "rt-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"},
	})
	want := protocol.CommandInfo{
		Name: "review", Description: "Review changes", Source: "skill",
		Path: "/repo/.codex/skills/review/SKILL.md", Scope: "repo", Origin: "codex",
	}
	lister := &fakeCommandLister{codexCommands: []protocol.CommandInfo{want}}
	d.commands = lister
	payload := codexCommandRequestPayload()

	d.handleCommandsRequest(context.Background(), payload)

	if lister.codexCallCount() != 1 || lister.callCount() != 0 {
		t.Fatalf("probe calls: codex=%d pi=%d, want 1 and 0", lister.codexCallCount(), lister.callCount())
	}
	executable, opts := lister.codexProbe()
	if executable != "/opt/codex" || opts.Cwd != "/repo" || opts.Logger == nil {
		t.Fatalf("codex probe = executable %q opts %+v", executable, opts)
	}
	if len(opts.Skills) != 0 || opts.InheritPiMCP || opts.InheritPiExtensions ||
		opts.MCPExtensionPath != "" || len(opts.Env) != 0 {
		t.Fatalf("codex probe inherited Pi configuration or credentials: %+v", opts)
	}
	reqs := rs.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("reports = %d, want 1", len(reqs))
	}
	got := reqs[0]
	if got.Provider != protocol.ProviderCodex || got.WorkspaceID != "ws-1" ||
		got.RequestID != "req-1" || got.RuntimeID != "rt-codex" ||
		got.AgentID != "agent-1" || got.ProjectID != "project-1" || got.Cwd != "/repo" || got.PiVersion != "" {
		t.Fatalf("report = %+v", got)
	}
	if !reflect.DeepEqual(got.Commands, []protocol.CommandInfo{want}) {
		t.Fatalf("report commands = %#v, want %#v", got.Commands, []protocol.CommandInfo{want})
	}
}

func TestHandleCommandsRequestEmptyResultsAndPiCompatibility(t *testing.T) {
	t.Run("codex empty result reports an empty array", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderCodex}})
		d.commands = &fakeCommandLister{}
		payload := codexCommandRequestPayload()

		d.handleCommandsRequest(context.Background(), payload)

		reqs := rs.snapshot()
		if len(reqs) != 1 {
			t.Fatalf("reports = %d, want 1", len(reqs))
		}
		if reqs[0].Provider != protocol.ProviderCodex || reqs[0].WorkspaceID != "ws-1" ||
			reqs[0].RequestID != "req-1" || reqs[0].PiVersion != "" {
			t.Fatalf("report = %+v", reqs[0])
		}
		if reqs[0].Commands == nil || len(reqs[0].Commands) != 0 {
			t.Fatalf("commands = %#v, want non-nil empty slice", reqs[0].Commands)
		}
	})

	t.Run("legacy pi request keeps empty provider and workspace", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-1", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"}})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := commandRequestPayload()

		d.handleCommandsRequest(context.Background(), payload)

		if lister.callCount() != 1 {
			t.Fatalf("pi probe calls = %d, want 1", lister.callCount())
		}
		reqs := rs.snapshot()
		if len(reqs) != 1 {
			t.Fatalf("reports = %d, want 1", len(reqs))
		}
		got := reqs[0]
		if got.Provider != "" || got.WorkspaceID != "" || got.RequestID != "req-1" ||
			got.RuntimeID != "rt-1" || got.PiVersion != "1.6.1" {
			t.Fatalf("legacy report = %+v", got)
		}
		if got.Commands == nil || len(got.Commands) != 0 {
			t.Fatalf("legacy commands = %#v, want non-nil empty slice", got.Commands)
		}
	})

	t.Run("scoped pi request reports provider and workspace", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.2"}})
		d.commands = &fakeCommandLister{}
		payload := commandRequestPayload()
		payload.Provider = protocol.ProviderPi
		payload.WorkspaceID = "ws-1"
		payload.RuntimeID = "rt-pi"

		d.handleCommandsRequest(context.Background(), payload)

		reqs := rs.snapshot()
		if len(reqs) != 1 || reqs[0].Provider != protocol.ProviderPi ||
			reqs[0].WorkspaceID != "ws-1" || reqs[0].PiVersion != "1.6.2" {
			t.Fatalf("scoped pi reports = %+v", reqs)
		}
	})
}

func TestHandleCommandsRequestProviderAndRuntimeIsolation(t *testing.T) {
	t.Run("unknown provider is ignored", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-pi", Provider: protocol.ProviderPi},
			{ID: "rt-codex", Provider: protocol.ProviderCodex},
		})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := codexCommandRequestPayload()
		payload.Provider = "unknown"

		d.handleCommandsRequest(context.Background(), payload)

		if lister.callCount() != 0 || lister.codexCallCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("unknown provider probed: pi=%d codex=%d reports=%d",
				lister.callCount(), lister.codexCallCount(), len(rs.snapshot()))
		}
	})

	t.Run("codex request needs a codex runtime", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"}})
		lister := &fakeCommandLister{}
		d.commands = lister

		d.handleCommandsRequest(context.Background(), codexCommandRequestPayload())

		if lister.codexCallCount() != 0 || lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("codex request used a Pi runtime: pi=%d codex=%d reports=%d",
				lister.callCount(), lister.codexCallCount(), len(rs.snapshot()))
		}
	})

	t.Run("codex target cannot select a pi runtime", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-codex", Provider: protocol.ProviderCodex},
			{ID: "rt-pi", Provider: protocol.ProviderPi},
		})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := codexCommandRequestPayload()
		payload.RuntimeID = "rt-pi"

		d.handleCommandsRequest(context.Background(), payload)

		if lister.codexCallCount() != 0 || lister.callCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("cross-provider target probed: pi=%d codex=%d reports=%d",
				lister.callCount(), lister.codexCallCount(), len(rs.snapshot()))
		}
	})

	t.Run("codex broadcast picks the first sorted codex runtime", func(t *testing.T) {
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{
			{ID: "rt-z-pi", Provider: protocol.ProviderPi, CLIVersion: "1.6.1"},
			{ID: "rt-b-codex", Provider: protocol.ProviderCodex},
			{ID: "rt-a-codex", Provider: protocol.ProviderCodex},
		})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := codexCommandRequestPayload()
		payload.RuntimeID = ""

		d.handleCommandsRequest(context.Background(), payload)

		reqs := rs.snapshot()
		if lister.codexCallCount() != 1 || lister.callCount() != 0 || len(reqs) != 1 {
			t.Fatalf("calls pi=%d codex=%d reports=%d", lister.callCount(), lister.codexCallCount(), len(reqs))
		}
		if reqs[0].RuntimeID != "rt-a-codex" || reqs[0].Provider != protocol.ProviderCodex {
			t.Fatalf("broadcast report = %+v, want rt-a-codex / codex", reqs[0])
		}
	})
}

func TestCommandRequestKeyPartitionsProviderRuntimeWorkspaceAndCwd(t *testing.T) {
	base := commandRequestPayload()
	base.Provider = protocol.ProviderPi
	base.WorkspaceID = "ws-1"
	base.RuntimeID = "rt-1"
	consumerKey := commandRequestKey(base, protocol.ProviderPi, "rt-1")

	legacy := base
	legacy.Provider = ""
	legacy.WorkspaceID = ""
	legacyKey := commandRequestKey(legacy, protocol.ProviderPi, "rt-1")
	if want := commandProbeKey(legacy.AgentID, legacy.ProjectID); legacyKey != want {
		t.Fatalf("legacy key = %q, want %q", legacyKey, want)
	}

	provider := base
	provider.Provider = protocol.ProviderCodex
	workspaceChanged := base
	workspaceChanged.WorkspaceID = "ws-2"
	agentChanged := base
	agentChanged.AgentID = "agent-2"
	projectChanged := base
	projectChanged.ProjectID = "project-2"
	cwdChanged := base
	cwdChanged.Cwd = "/other"

	keys := map[string]string{
		"scoped":    consumerKey,
		"legacy":    legacyKey,
		"provider":  commandRequestKey(provider, protocol.ProviderCodex, "rt-1"),
		"runtime":   commandRequestKey(base, protocol.ProviderPi, "rt-2"),
		"workspace": commandRequestKey(workspaceChanged, protocol.ProviderPi, "rt-1"),
		"agent":     commandRequestKey(agentChanged, protocol.ProviderPi, "rt-1"),
		"project":   commandRequestKey(projectChanged, protocol.ProviderPi, "rt-1"),
		"cwd":       commandRequestKey(cwdChanged, protocol.ProviderPi, "rt-1"),
	}
	seen := make(map[string]string, len(keys))
	for name, key := range keys {
		if previous, ok := seen[key]; ok {
			t.Fatalf("keys for %s and %s collided: %q", previous, name, key)
		}
		seen[key] = name
	}
}

func TestHandleCommandsRequestCreatesOnlyWorkspaceDirectory(t *testing.T) {
	t.Run("workspace-level probe creates the workspace directory", func(t *testing.T) {
		root := t.TempDir()
		workspaceDir := filepath.Join(root, "workspace-ws")
		if _, err := os.Stat(workspaceDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("workspace dir unexpectedly exists before probe: %v", err)
		}
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderCodex}})
		lister := &fakeCommandLister{codexHook: func(opts agent.ExecOptions) {
			info, err := os.Stat(opts.Cwd)
			if err != nil || !info.IsDir() {
				t.Errorf("probe cwd %q was not created before lister call: %v", opts.Cwd, err)
			}
		}}
		d.commands = lister
		payload := codexCommandRequestPayload()
		payload.ProjectID = ""
		payload.WorkspaceID = "ws-1"
		payload.Cwd = workspaceDir

		d.handleCommandsRequest(context.Background(), payload)

		info, err := os.Stat(workspaceDir)
		if err != nil || !info.IsDir() {
			t.Fatalf("workspace dir %q was not created: %v", workspaceDir, err)
		}
		if lister.codexCallCount() != 1 || len(rs.snapshot()) != 1 {
			t.Fatalf("calls = %d, reports = %d, want one each", lister.codexCallCount(), len(rs.snapshot()))
		}
	})

	t.Run("missing project root is never created", func(t *testing.T) {
		root := t.TempDir()
		projectDir := filepath.Join(root, "project-missing")
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderCodex}})
		d.commands = &fakeCommandLister{}
		payload := codexCommandRequestPayload()
		payload.ProjectID = "project-1"
		payload.WorkspaceID = "ws-1"
		payload.Cwd = projectDir

		d.handleCommandsRequest(context.Background(), payload)

		if _, err := os.Stat(projectDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing project root %q was created or inaccessible: %v", projectDir, err)
		}
	})

	t.Run("legacy payload without workspace is not created", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "legacy-missing")
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-pi", Provider: protocol.ProviderPi}})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := commandRequestPayload()
		payload.Provider = ""
		payload.WorkspaceID = ""
		payload.ProjectID = ""
		payload.RuntimeID = "rt-pi"
		payload.Cwd = dir

		d.handleCommandsRequest(context.Background(), payload)

		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy cwd %q was created: %v", dir, err)
		}
	})

	t.Run("workspace path that is a file blocks the probe", func(t *testing.T) {
		root := t.TempDir()
		filePath := filepath.Join(root, "not-a-dir")
		if err := os.WriteFile(filePath, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		rs := newCommandReportServer(t, http.StatusNoContent)
		d := newCommandsTestDaemon(t, rs.srv.URL, io.Discard)
		d.setRuntimes([]Runtime{{ID: "rt-codex", Provider: protocol.ProviderCodex}})
		lister := &fakeCommandLister{}
		d.commands = lister
		payload := codexCommandRequestPayload()
		payload.ProjectID = ""
		payload.WorkspaceID = "ws-1"
		payload.Cwd = filePath

		d.handleCommandsRequest(context.Background(), payload)

		if lister.codexCallCount() != 0 || len(rs.snapshot()) != 0 {
			t.Fatalf("probe ran with a non-directory cwd: calls=%d reports=%d",
				lister.codexCallCount(), len(rs.snapshot()))
		}
	})
}
