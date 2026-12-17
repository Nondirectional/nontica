package daemon

import (
	"context"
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
// (the gate for the issue tools) against an httptest server that accepts the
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

func mustEnv(t *testing.T, env []string, key, want string) {
	t.Helper()
	got, ok := envValue(env, key)
	if !ok {
		t.Fatalf("%s missing from %v", key, env)
	}
	if got != want {
		t.Fatalf("%s = %q, want %q", key, got, want)
	}
}

func forbidEnv(t *testing.T, env []string, key string) {
	t.Helper()
	if got, ok := envValue(env, key); ok {
		t.Fatalf("%s must not be set, got %q (full env %v)", key, got, env)
	}
}

// The static extensions carry no per-run data, so everything that used to be
// rendered into them now rides along as environment: the issue tools' nine
// identity / endpoint scalars and, for an MCP-enabled agent, its server list.
// This pins the combination the daemon actually launches with.
func TestHandleTaskExtensionEnv(t *testing.T) {
	servers := []protocol.MCPServerConfig{
		{Name: "fs", Command: "npx", Args: []string{"-y", "server"}},
	}
	// The exact wire shape the static extension parses (config keys are sorted
	// because mcpServerEntryJSON marshals a map).
	wantMCP := `[{"name":"fs","config":{"args":["-y","server"],"command":"npx","exposure":"direct"}}]`

	t.Run("issue run with mcp", func(t *testing.T) {
		backend := &execOptsRecorder{}
		d := newExtensionEnvTestDaemon(t, backend, "human-tok")
		cwd := t.TempDir()
		d.handleTask(context.Background(), protocol.ClaimedTask{
			ID: "task-1", Cwd: cwd, Prompt: "x",
			WorkspaceID: "ws-1", ProjectID: "pr-1",
			IssueID: "is-1", AgentID: "ag-1",
			AgentMCPEnabled: true, AgentMCPServers: servers,
		})

		opts := backend.first(t)
		mustEnv(t, opts.Env, "NONTICA_SERVER_URL", d.cfg.ServerURL)
		mustEnv(t, opts.Env, "NONTICA_TOKEN", "human-tok")
		mustEnv(t, opts.Env, "NONTICA_WORKSPACE_ID", "ws-1")
		mustEnv(t, opts.Env, "NONTICA_PROJECT_ID", "pr-1")
		mustEnv(t, opts.Env, "NONTICA_PROJECT_ROOT", cwd)
		// All nine scalars are always sent, so a run of an issue carries an
		// empty (not missing) conversation id — the module treats empty and
		// absent the same way.
		mustEnv(t, opts.Env, "NONTICA_CONVERSATION_ID", "")
		mustEnv(t, opts.Env, "NONTICA_ISSUE_ID", "is-1")
		mustEnv(t, opts.Env, "NONTICA_TASK_ID", "task-1")
		mustEnv(t, opts.Env, "NONTICA_AGENT_ID", "ag-1")

		got, ok := envValue(opts.Env, "NONTICA_MCP_SERVERS")
		if !ok {
			t.Fatalf("NONTICA_MCP_SERVERS missing from %v", opts.Env)
		}
		if got != wantMCP {
			t.Fatalf("NONTICA_MCP_SERVERS = %s, want %s", got, wantMCP)
		}

		home := homeDirForTest(t)
		if opts.MCPExtensionPath != filepath.Join(home, ".nontica", "extensions", "nontica-mcp.js") {
			t.Fatalf("MCPExtensionPath = %q", opts.MCPExtensionPath)
		}
		if want := []string{filepath.Join(home, ".nontica", "extensions", "nontica-issue-tools.js")}; !equalStrings(opts.ExtensionPaths, want) {
			t.Fatalf("ExtensionPaths = %v, want %v", opts.ExtensionPaths, want)
		}
		// The token reaches the module through env only.
		for _, p := range append([]string{opts.MCPExtensionPath}, opts.ExtensionPaths...) {
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "human-tok") {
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
		mustEnv(t, opts.Env, "NONTICA_ISSUE_ID", "is-1")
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

	t.Run("no human token means no issue tools", func(t *testing.T) {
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

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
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
