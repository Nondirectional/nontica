package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// execOptsRecorder captures the ExecOptions of every Execute call and returns
// a completed result, so handleTask runs through to its terminal report and
// the test can assert on what the run was actually launched with.
type execOptsRecorder struct {
	mu   sync.Mutex
	opts []agent.ExecOptions
}

func (e *execOptsRecorder) Execute(_ context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	e.mu.Lock()
	e.opts = append(e.opts, opts)
	e.mu.Unlock()
	msgs := make(chan agent.Message)
	close(msgs)
	resCh := make(chan agent.Result, 1)
	resCh <- agent.Result{Status: agent.StatusCompleted, Output: "done", SessionID: opts.SessionPath}
	return &agent.Session{Pid: 0, Messages: msgs, Result: resCh}, nil
}

func (e *execOptsRecorder) first(t *testing.T) agent.ExecOptions {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.opts) == 0 {
		t.Fatal("Execute was not called")
	}
	return e.opts[0]
}

// newExtensionEnvTestDaemon wires a daemon whose config carries a human token
// (legacy data only) against an httptest server that accepts the
// whole task lifecycle. HOME is redirected so the static extensions unpack
// into the temp dir instead of the real ~/.nontica.
func newExtensionEnvTestDaemon(t *testing.T, backend agent.Backend, humanToken string) *Daemon {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/start"),
			strings.HasSuffix(r.URL.Path, "/complete"),
			strings.HasSuffix(r.URL.Path, "/fail"),
			strings.HasSuffix(r.URL.Path, "/cancel_ack"):
			_, _ = w.Write([]byte(`{"id":"abc","status":"ok"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	cfg := Config{
		ServerURL:          server.URL,
		DaemonToken:        "t",
		HumanToken:         humanToken,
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
	return d
}

// envValue returns the value of key in a "KEY=VALUE" list, and whether the
// key is present at all (an empty value is still presence).
func envValue(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, prefix); ok {
			return v, true
		}
	}
	return "", false
}

func forbidEnv(t *testing.T, env []string, key string) {
	t.Helper()
	if got, ok := envValue(env, key); ok {
		t.Fatalf("%s must not be set, got %q (full env %v)", key, got, env)
	}
}

func TestHandleTaskExtensionEnv(t *testing.T) {
	servers := []protocol.MCPServerConfig{
		{Name: "fs", Command: "npx", Args: []string{"-y", "server"}},
	}
	t.Run("issue run with mcp", func(t *testing.T) {
		backend := &execOptsRecorder{}
		d := newExtensionEnvTestDaemon(t, backend, "human-tok")
		cwd := t.TempDir()
		d.handleTask(context.Background(), protocol.ClaimedTask{
			RunMCP: true, RuntimeID: "rt-1", SessionGeneration: 1, DispatchedAt: "2026-12-17T10:00:00Z", Source: "api",
			ID: "task-1", Cwd: cwd, Prompt: "x",
			WorkspaceID: "ws-1", ProjectID: "pr-1",
			IssueID: "is-1", AgentID: "ag-1",
			AgentMCPEnabled: true, AgentMCPServers: servers,
		})

		opts := backend.first(t)
		for _, key := range []string{"NONTICA_TOKEN", "NONTICA_DAEMON_TOKEN", "NONTICA_SERVER_URL", "NONTICA_WORKSPACE_ID", "NONTICA_ISSUE_ID"} {
			forbidEnv(t, opts.Env, key)
		}
		got, ok := envValue(opts.Env, "NONTICA_MCP_SERVERS")
		var entries []struct {
			Name   string                   `json:"name"`
			Config protocol.MCPServerConfig `json:"config"`
		}
		if !ok || strings.Contains(got, "human-tok") || json.Unmarshal([]byte(got), &entries) != nil || len(entries) != 2 ||
			entries[0].Name != "fs" || entries[0].Config.Command != "npx" || entries[1].Name != runServerName("task-1") || entries[1].Name == "nontica" {
			t.Fatal("expected the existing and run MCP servers without user credentials")
		}
		run := entries[1].Config
		if !filepath.IsAbs(run.Command) || len(run.Args) != 1 || run.Args[0] != "mcp" || run.Exposure != "direct" || len(run.Env["NONTICA_RUN_MCP_KEY"]) != 64 {
			t.Fatal("invalid run server")
		}
		// The per-run listener and its key have already been revoked.
		res, err := http.Get(run.Env["NONTICA_RUN_MCP_URL"])
		if err == nil {
			_ = res.Body.Close()
			t.Fatal("run server still reachable")
		}
		home := homeDirForTest(t)
		if opts.MCPExtensionPath != filepath.Join(home, ".nontica", "extensions", "nontica-mcp.js") {
			t.Fatalf("MCPExtensionPath = %q", opts.MCPExtensionPath)
		}
		if len(opts.ExtensionPaths) != 0 {
			t.Fatal("legacy tools were also loaded")
		}
		for _, p := range append([]string{opts.MCPExtensionPath}, opts.ExtensionPaths...) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "human-tok") || strings.Contains(string(raw), run.Env["NONTICA_RUN_MCP_KEY"]) {
				t.Fatalf("%s carries the human token on disk", p)
			}
		}
	})

	t.Run("mcp disabled leaves the server env out", func(t *testing.T) {
		backend := &execOptsRecorder{}
		d := newExtensionEnvTestDaemon(t, backend, "human-tok")
		d.handleTask(context.Background(), protocol.ClaimedTask{
			ID: "task-2", Cwd: t.TempDir(), Prompt: "x",
			IssueID: "is-1", AgentID: "ag-1",
			// Servers configured but the per-agent gate off.
			AgentMCPEnabled: false, AgentMCPServers: servers,
		})

		opts := backend.first(t)
		forbidEnv(t, opts.Env, "NONTICA_MCP_SERVERS")
		if opts.MCPExtensionPath != "" {
			t.Fatalf("MCPExtensionPath = %q, want no extension", opts.MCPExtensionPath)
		}
		forbidEnv(t, opts.Env, "NONTICA_ISSUE_ID")
	})

	t.Run("inherit Pi MCP and extensions without injecting custom servers", func(t *testing.T) {
		backend := &execOptsRecorder{}
		d := newExtensionEnvTestDaemon(t, backend, "human-tok")
		d.handleTask(context.Background(), protocol.ClaimedTask{
			ID: "task-3", Cwd: t.TempDir(), Prompt: "x",
			AgentMCPEnabled:          true,
			AgentMCPInheritPi:        true,
			AgentExtensionsInheritPi: true,
		})

		opts := backend.first(t)
		if !opts.InheritPiMCP || !opts.InheritPiExtensions {
			t.Fatal("task must inherit both Pi MCP and extensions")
		}
		forbidEnv(t, opts.Env, "NONTICA_MCP_SERVERS")
		if opts.MCPExtensionPath != "" {
			t.Fatalf("MCPExtensionPath = %q, want no extension for an empty server list", opts.MCPExtensionPath)
		}
		if opts.ExtensionPaths != nil {
			t.Fatalf("ExtensionPaths = %v, want nil for a task with no issue context", opts.ExtensionPaths)
		}
	})

	t.Run("old server has no run authorization", func(t *testing.T) {
		backend := &execOptsRecorder{}
		d := newExtensionEnvTestDaemon(t, backend, "  ")
		d.handleTask(context.Background(), protocol.ClaimedTask{
			ID: "task-4", Cwd: t.TempDir(), Prompt: "x",
			IssueID: "is-1", AgentID: "ag-1",
			AgentMCPEnabled: true, AgentMCPServers: servers,
		})

		opts := backend.first(t)
		forbidEnv(t, opts.Env, "NONTICA_TOKEN")
		forbidEnv(t, opts.Env, "NONTICA_SERVER_URL")
		forbidEnv(t, opts.Env, "NONTICA_ISSUE_ID")
		if opts.ExtensionPaths != nil {
			t.Fatalf("ExtensionPaths = %v, want nil without a human token", opts.ExtensionPaths)
		}
		// The MCP channel is independent of the issue tools' gate.
		if _, ok := envValue(opts.Env, "NONTICA_MCP_SERVERS"); !ok {
			t.Fatalf("NONTICA_MCP_SERVERS missing from %v", opts.Env)
		}
	})
}

// homeDirForTest resolves the home the daemon unpacks into — the redirected
// one this test set, not the real ~/.nontica.
func homeDirForTest(t *testing.T) string {
	t.Helper()
	home, err := homeDir()
	if err != nil {
		t.Fatal(err)
	}
	return home
}
