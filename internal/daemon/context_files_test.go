package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func TestWriteContextFiles(t *testing.T) {
	root := t.TempDir()
	// Leftover from an earlier task sharing the same cwd must not survive.
	if err := os.MkdirAll(filepath.Join(root, ".nontica", "context", "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".nontica", "context", "old", "stale.txt"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := []protocol.TaskContextFile{
		{Path: "a.txt", ContentBase64: b64("alpha")},
		{Path: "sub/b.md", ContentBase64: b64("# beta")},
	}
	if err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), root, files); err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(root, ".nontica", "context", "a.txt"))
	if err != nil || string(got) != "alpha" {
		t.Fatalf("a.txt = %q, %v; want alpha", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, ".nontica", "context", "sub", "b.md"))
	if err != nil || string(got) != "# beta" {
		t.Fatalf("sub/b.md = %q, %v; want # beta", got, err)
	}
	info, err := os.Stat(filepath.Join(root, ".nontica", "context", "a.txt"))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("a.txt mode = %v, %v; want 0644", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "old")); !os.IsNotExist(err) {
		t.Fatalf("stale context dir survived: err=%v", err)
	}

	// A second task with fewer files wipes the first task's files.
	if err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), root, files[:1]); err != nil {
		t.Fatalf("second writeContextFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "sub")); !os.IsNotExist(err) {
		t.Fatalf("previous task's sub/ survived: err=%v", err)
	}

	// No files → no-op, existing directory left alone.
	if err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), root, nil); err != nil {
		t.Fatalf("no-op writeContextFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "a.txt")); err != nil {
		t.Fatalf("no-op must keep existing files: %v", err)
	}
}

func TestWriteContextFilesRejectsEscapingPaths(t *testing.T) {
	for _, p := range []string{"../escape.txt", "a/../../escape.txt", "/abs.txt", ".", "  "} {
		err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(),
			[]protocol.TaskContextFile{{Path: p, ContentBase64: b64("x")}})
		if err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("path %q: err = %v, want escapes error", p, err)
		}
	}
	err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(),
		[]protocol.TaskContextFile{{Path: "ok.txt", ContentBase64: "%%%not base64%%%"}})
	if err == nil {
		t.Fatal("invalid base64 must fail")
	}
}

func TestHandleTaskWritesContextFilesAfterStart(t *testing.T) {
	var paths []string
	var failBody protocol.TaskFailRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "/start"):
			_, _ = w.Write([]byte(`{"id":"00000000-0000-0000-0000-000000000001","status":"running"}`))
		case strings.HasSuffix(r.URL.Path, "/fail"):
			_ = json.NewDecoder(r.Body).Decode(&failBody)
			_, _ = w.Write([]byte(`{"id":"00000000-0000-0000-0000-000000000001","status":"failed"}`))
		case strings.HasSuffix(r.URL.Path, "/logs"):
			w.WriteHeader(http.StatusNoContent)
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
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := &execRecorder{started: make(chan struct{}), release: make(chan struct{})}
	d := New(cfg, logger, backend)
	d.client = NewClient(cfg, "d1", server.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)

	cwd := t.TempDir()
	task := protocol.ClaimedTask{
		ID: "abc", Cwd: cwd, Prompt: "x", RuntimeID: "r1", DispatchedAt: "2026-01-01T00:00:00Z",
		ContextFiles: []protocol.TaskContextFile{{Path: "notes.md", ContentBase64: b64("hello notes")}},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), task)
	}()

	select {
	case <-backend.started:
	case <-time.After(2 * time.Second):
		t.Fatal("backend was not started")
	}
	got, err := os.ReadFile(filepath.Join(cwd, ".nontica", "context", "notes.md"))
	if err != nil || string(got) != "hello notes" {
		t.Fatalf("notes.md = %q, %v", got, err)
	}
	if failBody.Error != "" {
		t.Fatalf("unexpected fail report: %+v", failBody)
	}
	close(backend.release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleTask did not return")
	}
}

// execRecorder signals when Execute is called and holds the run open until
// released, then returns an error; handleTask reports it through /fail which
// the httptest server swallows.
type execRecorder struct {
	started chan struct{}
	release chan struct{}
}

func (e *execRecorder) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	close(e.started)
	<-e.release
	return nil, errors.New("execRecorder done")
}

func TestTaskContextFilesSection(t *testing.T) {
	task := protocol.ClaimedTask{Cwd: "/w", Prompt: "p", ContextFiles: []protocol.TaskContextFile{{Path: "a.txt"}, {Path: "s/b.md"}}}
	sec := taskContextFilesSection(task)
	for _, want := range []string{"## Context files", "/w/.nontica/context/a.txt", "/w/.nontica/context/s/b.md", "do not modify"} {
		if !strings.Contains(sec, want) {
			t.Fatalf("section missing %q:\n%s", want, sec)
		}
	}
	if taskContextFilesSection(protocol.ClaimedTask{Cwd: "/w"}) != "" {
		t.Fatal("empty task must yield no section")
	}
}
