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
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// refusingBackend fails the test if the daemon ever tries to launch an agent.
type refusingBackend struct{}

func (refusingBackend) Execute(context.Context, string, agent.ExecOptions) (*agent.Session, error) {
	panic("Execute must not be called")
}

// The daemon runs tasks directly in task.Cwd (no worktree layer since
// 11-27-no-worktree), so an empty cwd must fail the task up front instead of
// launching pi in the daemon's own working directory.
func TestHandleTaskEmptyCwdFailsBeforeStart(t *testing.T) {
	var failBody protocol.TaskFailRequest
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/daemon/tasks/abc/fail" {
			_ = json.NewDecoder(r.Body).Decode(&failBody)
			_, _ = w.Write([]byte(`{"id":"00000000-0000-0000-0000-000000000001","status":"failed"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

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
	d := New(cfg, logger, refusingBackend{})
	d.client = NewClient(cfg, "d1", server.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)

	d.handleTask(context.Background(), protocol.ClaimedTask{ID: "abc", Cwd: "   ", Prompt: "x"})

	if failBody.FailureReason != "agent_error" || failBody.Error != "task has no cwd" {
		t.Fatalf("fail report = %+v, want agent_error / task has no cwd", failBody)
	}
	for _, p := range paths {
		if p == "POST /api/daemon/tasks/abc/start" {
			t.Fatalf("StartTask was called for an empty cwd; requests: %v", paths)
		}
	}
}

// Since 11-29-workspace-project the cwd is a project root_path whose
// existence the server does not check; the daemon must fail the task with a
// message naming the path, before StartTask and before pi is launched.
func TestHandleTaskMissingRootPathFailsBeforeStart(t *testing.T) {
	var failBody protocol.TaskFailRequest
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/daemon/tasks/abc/fail" {
			_ = json.NewDecoder(r.Body).Decode(&failBody)
			_, _ = w.Write([]byte(`{"id":"00000000-0000-0000-0000-000000000001","status":"failed"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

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
	d := New(cfg, logger, refusingBackend{})
	d.client = NewClient(cfg, "d1", server.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)

	missing := filepath.Join(t.TempDir(), "not-cloned-yet")
	d.handleTask(context.Background(), protocol.ClaimedTask{ID: "abc", Cwd: missing, Prompt: "x"})

	if failBody.FailureReason != "agent_error" || !strings.HasPrefix(failBody.Error, "project root_path does not exist on this runtime: ") {
		t.Fatalf("fail report = %+v, want agent_error / project root_path does not exist…", failBody)
	}
	if !strings.Contains(failBody.Error, missing) {
		t.Fatalf("error must name the path %q: %q", missing, failBody.Error)
	}
	for _, p := range paths {
		if p == "POST /api/daemon/tasks/abc/start" {
			t.Fatalf("StartTask was called for a missing root_path; requests: %v", paths)
		}
	}
}

// TestHandleTaskProjectlessCreatesWorkspaceDir pins R2: the turn of a
// project-less conversation runs in a workspace directory nobody created
// yet, and the daemon is what creates it (only for tasks without a project;
// the missing-root_path guard above must keep failing project tasks).
func TestHandleTaskProjectlessCreatesWorkspaceDir(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root) // keep the session file out of the real ~/.nontica
	created := filepath.Join(root, "workspaces", "ws-1")

	var started bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/daemon/tasks/abc/start":
			started = true
			_, _ = w.Write([]byte(`{"id":"abc","status":"running"}`))
		case r.URL.Path == "/api/daemon/tasks/abc/fail":
			_, _ = w.Write([]byte(`{"id":"abc","status":"failed"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	cfg := Config{
		ServerURL:          server.URL,
		DaemonToken:        "t",
		WorkspacesRoot:     root,
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := &execRecorder{started: make(chan struct{}), release: make(chan struct{})}
	d := New(cfg, logger, backend)
	d.client = NewClient(cfg, "d1", server.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)

	var cwd string
	var sessionPath string
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), protocol.ClaimedTask{
			ID: "abc", Cwd: created, Prompt: "x", ConversationID: "cv-1", ProjectID: "",
		})
	}()
	select {
	case <-backend.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Execute was not reached for a project-less turn")
	}
	backend.mu.Lock()
	cwd, sessionPath = backend.cwd, backend.sessionPath
	backend.mu.Unlock()
	close(backend.release)
	<-done
	if cwd != created {
		t.Fatalf("Execute cwd = %q, want %q", cwd, created)
	}
	if !strings.HasSuffix(sessionPath, "pi-sessions/conversation-cv-1.jsonl") {
		t.Fatalf("session path = %q, want the conversation file", sessionPath)
	}
	info, err := os.Stat(created)
	if err != nil || !info.IsDir() {
		t.Fatalf("workspace dir %s was not created: %v", created, err)
	}
	if !started {
		t.Fatal("StartTask was not called for a project-less turn whose dir the daemon created")
	}
}
