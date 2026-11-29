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
	"sync"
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	task := protocol.ClaimedTask{Cwd: root, ContextFiles: files}
	if err := writeContextFiles(logger, root, task); err != nil {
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
	task.ContextFiles = files[:1]
	if err := writeContextFiles(logger, root, task); err != nil {
		t.Fatalf("second writeContextFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "sub")); !os.IsNotExist(err) {
		t.Fatalf("previous task's sub/ survived: err=%v", err)
	}

	// No files → no-op, existing directory left alone.
	if err := writeContextFiles(logger, root, protocol.ClaimedTask{Cwd: root}); err != nil {
		t.Fatalf("no-op writeContextFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "a.txt")); err != nil {
		t.Fatalf("no-op must keep existing files: %v", err)
	}
}

func TestWriteContextFilesRejectsEscapingPaths(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, p := range []string{"../escape.txt", "a/../../escape.txt", "/abs.txt", ".", "  "} {
		err := writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
			ContextFiles: []protocol.TaskContextFile{{Path: p, ContentBase64: b64("x")}},
		})
		if err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("path %q: err = %v, want escapes error", p, err)
		}
	}
	err := writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
		ContextFiles: []protocol.TaskContextFile{{Path: "ok.txt", ContentBase64: "%%%not base64%%%"}},
	})
	if err == nil {
		t.Fatal("invalid base64 must fail")
	}
	// A project-level file must go through the same re-validation.
	err = writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "../proj.txt", ContentBase64: b64("x")}},
	})
	if err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("project-level escaping path: err = %v, want escapes error", err)
	}
}

// Since 11-29-workspace-project: project-level context files are merged with
// the task's; on the same path the task-level content wins (design §3.5).
func TestMergeContextFilesTaskOverridesProject(t *testing.T) {
	project := []protocol.TaskContextFile{
		{Path: "docs/arch.md", ContentBase64: b64("project arch")},
		{Path: "shared.md", ContentBase64: b64("project shared")},
	}
	task := []protocol.TaskContextFile{
		{Path: "./shared.md", ContentBase64: b64("task shared")}, // Clean() collides with shared.md
		{Path: "specs/feature.md", ContentBase64: b64("task feature")},
	}
	merged := mergeContextFiles(project, task)
	if len(merged) != 3 {
		t.Fatalf("merged %d files, want 3: %+v", len(merged), merged)
	}
	if merged[0].Path != "docs/arch.md" || merged[1].Path != "./shared.md" || merged[2].Path != "specs/feature.md" {
		t.Fatalf("merged order = %+v; want project first with the override in place, then new task files", merged)
	}
	if merged[1].ContentBase64 != b64("task shared") {
		t.Fatal("task-level shared.md must override the project-level one")
	}
	// Inputs untouched.
	if project[1].ContentBase64 != b64("project shared") {
		t.Fatal("mergeContextFiles must not mutate its inputs")
	}

	root := t.TempDir()
	if err := writeContextFiles(slog.New(slog.NewTextHandler(io.Discard, nil)), root,
		protocol.ClaimedTask{Cwd: root, ProjectContextFiles: project, ContextFiles: task}); err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, ".nontica", "context", "shared.md"))
	if err != nil || string(got) != "task shared" {
		t.Fatalf("shared.md = %q, %v; want task-level content", got, err)
	}
	for _, p := range []string{"docs/arch.md", "specs/feature.md"} {
		if _, err := os.Stat(filepath.Join(root, ".nontica", "context", p)); err != nil {
			t.Fatalf("%s missing after merge: %v", p, err)
		}
	}
}

func TestMergeContextFilesEmptySides(t *testing.T) {
	project := []protocol.TaskContextFile{{Path: "a", ContentBase64: b64("a")}}
	task := []protocol.TaskContextFile{{Path: "b", ContentBase64: b64("b")}}
	if got := mergeContextFiles(nil, nil); len(got) != 0 {
		t.Fatalf("nil,nil → %+v", got)
	}
	if got := mergeContextFiles(nil, task); len(got) != 1 || got[0].Path != "b" {
		t.Fatalf("nil,task → %+v", got)
	}
	if got := mergeContextFiles(project, nil); len(got) != 1 || got[0].Path != "a" {
		t.Fatalf("project,nil → %+v", got)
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

	mu          sync.Mutex
	cwd         string
	sessionPath string
}

func (e *execRecorder) Execute(ctx context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	e.mu.Lock()
	e.cwd = opts.Cwd
	e.sessionPath = opts.SessionPath
	e.mu.Unlock()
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

// Since 11-29-workspace-project: the section lists project-level files first
// with a "(project)" tag, then task-level ones tagged "(task)"; a task with
// only project-level files still gets a section.
func TestTaskContextFilesSectionTagsProjectAndTask(t *testing.T) {
	task := protocol.ClaimedTask{
		Cwd:                 "/w",
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "docs/arch.md"}},
		ContextFiles:        []protocol.TaskContextFile{{Path: "specs/feature.md"}},
	}
	sec := taskContextFilesSection(task)
	proj := strings.Index(sec, "/w/.nontica/context/docs/arch.md (project)")
	tsk := strings.Index(sec, "/w/.nontica/context/specs/feature.md (task)")
	if proj < 0 || tsk < 0 || proj > tsk {
		t.Fatalf("section must list project files before task files with tags:\n%s", sec)
	}
	onlyProject := taskContextFilesSection(protocol.ClaimedTask{Cwd: "/w", ProjectContextFiles: task.ProjectContextFiles})
	if !strings.Contains(onlyProject, "docs/arch.md (project)") {
		t.Fatalf("project-only task must still list its files:\n%s", onlyProject)
	}
}
