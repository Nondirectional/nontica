package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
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

// realPNG returns the bytes of a valid 1×1 opaque PNG. collectContextImages
// runs image.DecodeConfig on png / jpeg / gif, so a bare signature followed by
// padding (what the handler-side tests use) is rejected by the daemon as
// "does not decode" — the image fixtures here must be real images.
func realPNG() []byte {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// pngSignature returns n bytes that start with the PNG signature but are not
// a decodable image: exactly what http.DetectContentType alone would let
// through and the DecodeConfig pass must reject.
func pngSignature(n int) []byte {
	out := make([]byte, n)
	copy(out, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
	return out
}

// TestWriteContextFiles pins the per-task directory layout (design 12-13 §3.1,
// D12): task-level files land in <cwd>/.nontica/context/<task-id>/ and only
// that subdirectory is reset on a re-run, so a sibling task's attachments and
// the project-level files in the root survive a second write. That is what
// makes AC3b (two attachment-bearing turns in one conversation) work.
func TestWriteContextFiles(t *testing.T) {
	root := t.TempDir()
	// Siblings from other tasks sharing this cwd, plus a project-level file in
	// the context root: none of them may be touched by this task.
	otherTask := filepath.Join(root, ".nontica", "context", "other-task")
	if err := os.MkdirAll(otherTask, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherTask, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootFile := filepath.Join(root, ".nontica", "context", "env.txt")
	if err := os.WriteFile(rootFile, []byte("env"), 0o644); err != nil {
		t.Fatal(err)
	}

	files := []protocol.TaskContextFile{
		{Path: "a.txt", ContentBase64: b64("alpha")},
		{Path: "sub/b.md", ContentBase64: b64("# beta")},
	}
	logger := discardLogger()
	task := protocol.ClaimedTask{ID: "task-1", Cwd: root, ContextFiles: files}
	images, dropped, err := writeContextFiles(logger, root, task)
	if err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}
	if len(images) != 0 || len(dropped) != 0 {
		t.Fatalf("plain files must not yield images: images=%v dropped=%v", images, dropped)
	}

	taskDir := filepath.Join(root, ".nontica", "context", "task-1")
	got, err := os.ReadFile(filepath.Join(taskDir, "a.txt"))
	if err != nil || string(got) != "alpha" {
		t.Fatalf("a.txt = %q, %v; want alpha", got, err)
	}
	got, err = os.ReadFile(filepath.Join(taskDir, "sub", "b.md"))
	if err != nil || string(got) != "# beta" {
		t.Fatalf("sub/b.md = %q, %v; want # beta", got, err)
	}
	info, err := os.Stat(filepath.Join(taskDir, "a.txt"))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("a.txt mode = %v, %v; want 0644", info.Mode().Perm(), err)
	}

	// A second run of the SAME task with fewer files resets its own
	// subdirectory only.
	task.ContextFiles = files[:1]
	if _, _, err = writeContextFiles(logger, root, task); err != nil {
		t.Fatalf("second writeContextFiles: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(taskDir, "sub")); !os.IsNotExist(statErr) {
		t.Fatalf("the task's own stale sub/ survived: err=%v", statErr)
	}
	for _, keep := range []string{filepath.Join(otherTask, "keep.txt"), rootFile, filepath.Join(taskDir, "a.txt")} {
		if _, statErr := os.Stat(keep); statErr != nil {
			t.Fatalf("%s must survive another task's write: %v", keep, statErr)
		}
	}

	// No files → no-op, existing directories left alone.
	if _, _, err = writeContextFiles(logger, root, protocol.ClaimedTask{ID: "task-2", Cwd: root}); err != nil {
		t.Fatalf("no-op writeContextFiles: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(taskDir, "a.txt")); statErr != nil {
		t.Fatalf("no-op must keep existing files: %v", statErr)
	}
}

// TestWriteContextFilesProjectLevel pins the other half of the layout: project
// files ("environment") are written to the context root, overwritten in place
// and never removed, and a task-level file with the same relative path no
// longer shadows them (each level has its own directory now).
func TestWriteContextFilesProjectLevel(t *testing.T) {
	root := t.TempDir()
	task := protocol.ClaimedTask{
		ID:                  "task-9",
		Cwd:                 root,
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "docs/arch.md", ContentBase64: b64("project v1")}},
		ContextFiles:        []protocol.TaskContextFile{{Path: "docs/arch.md", ContentBase64: b64("task copy")}},
	}
	logger := discardLogger()
	if _, _, err := writeContextFiles(logger, root, task); err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}
	projectPath := filepath.Join(root, ".nontica", "context", "docs", "arch.md")
	got, err := os.ReadFile(projectPath)
	if err != nil || string(got) != "project v1" {
		t.Fatalf("project file = %q, %v; want project v1", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, ".nontica", "context", "task-9", "docs", "arch.md"))
	if err != nil || string(got) != "task copy" {
		t.Fatalf("task file = %q, %v; want task copy", got, err)
	}

	// A later run with a different project body overwrites the root copy and
	// leaves files that are no longer configured alone (the app does not
	// manage that directory — same stance as "no cleanup after a run").
	task.ProjectContextFiles = []protocol.TaskContextFile{{Path: "docs/arch.md", ContentBase64: b64("project v2")}}
	if _, _, err = writeContextFiles(logger, root, task); err != nil {
		t.Fatalf("second writeContextFiles: %v", err)
	}
	got, err = os.ReadFile(projectPath)
	if err != nil || string(got) != "project v2" {
		t.Fatalf("project file after rewrite = %q, %v; want project v2", got, err)
	}
}

func TestWriteContextFilesRejectsEscapingPaths(t *testing.T) {
	logger := discardLogger()
	for _, p := range []string{"../escape.txt", "a/../../escape.txt", "/abs.txt", ".", "  "} {
		_, _, err := writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
			ID:           "task-1",
			ContextFiles: []protocol.TaskContextFile{{Path: p, ContentBase64: b64("x")}},
		})
		if err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("path %q: err = %v, want escapes error", p, err)
		}
	}
	_, _, err := writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
		ID:           "task-1",
		ContextFiles: []protocol.TaskContextFile{{Path: "ok.txt", ContentBase64: "%%%not base64%%%"}},
	})
	if err == nil {
		t.Fatal("invalid base64 must fail")
	}
	// A project-level file must go through the same re-validation.
	_, _, err = writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "../proj.txt", ContentBase64: b64("x")}},
	})
	if err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("project-level escaping path: err = %v, want escapes error", err)
	}
	// A task id is a directory name: one that could step outside the context
	// root must be refused before any RemoveAll runs.
	_, _, err = writeContextFiles(logger, t.TempDir(), protocol.ClaimedTask{
		ID:           "../up",
		ContextFiles: []protocol.TaskContextFile{{Path: "a.txt", ContentBase64: b64("x")}},
	})
	if err == nil || !strings.Contains(err.Error(), "not a safe directory name") {
		t.Fatalf("unsafe task id: err = %v", err)
	}
}

// TestWriteContextFilesImages pins the image half of writeContextFiles
// (design §3.2): a kind=image entry whose written bytes still sniff as a
// whitelisted image becomes an agent.ImageContent carrying the file's exact
// bytes; a mislabelled one stays on disk as a plain file and is reported in
// dropped instead of failing the run (AC10). Project-level entries never
// participate — they are the task's environment, not this message's images.
func TestWriteContextFilesImages(t *testing.T) {
	root := t.TempDir()
	png := realPNG()
	task := protocol.ClaimedTask{
		ID:  "task-img",
		Cwd: root,
		ProjectContextFiles: []protocol.TaskContextFile{
			{Path: "env.png", ContentBase64: base64.StdEncoding.EncodeToString(png), Kind: "image"},
		},
		ContextFiles: []protocol.TaskContextFile{
			{Path: "shot.png", ContentBase64: base64.StdEncoding.EncodeToString(png), Kind: "image"},
			{Path: "fake.png", ContentBase64: b64("just text, not a png"), Kind: "image"},
			{Path: "sig.png", ContentBase64: base64.StdEncoding.EncodeToString(pngSignature(64)), Kind: "image"},
			{Path: "notes.md", ContentBase64: b64("hello")},
		},
	}
	images, dropped, err := writeContextFiles(discardLogger(), root, task)
	if err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}
	if len(images) != 1 {
		t.Fatalf("images = %+v, want only the real task-level image", images)
	}
	if images[0].Type != "image" || images[0].MimeType != "image/png" {
		t.Fatalf("image = %+v, want {image image/png}", images[0])
	}
	raw, err := base64.StdEncoding.DecodeString(images[0].Data)
	if err != nil || string(raw) != string(png) {
		t.Fatalf("image data = %q, %v; want the file's bytes", raw, err)
	}
	// sig.png has a valid PNG signature but no decodable header: the sniff
	// pass alone would take it, the DecodeConfig pass must not.
	if !dropped["fake.png"] || !dropped["sig.png"] || dropped["shot.png"] || dropped["notes.md"] || dropped["env.png"] {
		t.Fatalf("dropped = %v, want exactly {fake.png sig.png}", dropped)
	}
	// The downgraded files are still on disk for the agent to read.
	for name, want := range map[string]string{"fake.png": "just text, not a png", "sig.png": string(pngSignature(64))} {
		got, err := os.ReadFile(filepath.Join(root, ".nontica", "context", "task-img", name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want the original bytes", name, got, err)
		}
	}
}

// TestWriteContextFilesEnforcesSizeOnWrite pins the daemon-side cap (review
// 12-13-conversation-attachments #3): a row that reaches the daemon with a
// body larger than the server would have stored is refused before it touches
// the disk, per Kind — the daemon does not trust the wire shape.
func TestWriteContextFilesEnforcesSizeOnWrite(t *testing.T) {
	root := t.TempDir()
	big := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0}, maxContextFileWriteBytes+1))
	task := protocol.ClaimedTask{ID: "task-big", Cwd: root, ContextFiles: []protocol.TaskContextFile{
		{Path: "big.md", ContentBase64: big},
	}}
	if _, _, err := writeContextFiles(discardLogger(), root, task); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("a %d-byte file entry must be refused, got %v", maxContextFileWriteBytes+1, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "task-big", "big.md")); !os.IsNotExist(err) {
		t.Fatalf("refused entry must not be written: err=%v", err)
	}
	// Same body declared as an image fits the image cap.
	task.ContextFiles[0] = protocol.TaskContextFile{Path: "big.png", ContentBase64: big, Kind: "image"}
	if _, dropped, err := writeContextFiles(discardLogger(), root, task); err != nil || dropped["big.png"] != true {
		t.Fatalf("a %d-byte image entry is written (and dropped by the decode pass), err=%v dropped=%v", maxContextFileWriteBytes+1, err, dropped)
	}
	if _, err := os.Stat(filepath.Join(root, ".nontica", "context", "task-big", "big.png")); err != nil {
		t.Fatalf("image entry under the image cap must be on disk: %v", err)
	}
}

func TestHandleTaskWritesContextFilesAfterStart(t *testing.T) {
	// The handler runs on the server's goroutines, so every field they touch is
	// guarded: the test reads paths while handleTask is still running.
	var mu sync.Mutex
	var paths []string
	var failBody protocol.TaskFailRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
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
	// Task-level attachments live in the task's own subdirectory.
	got, err := os.ReadFile(filepath.Join(cwd, ".nontica", "context", "abc", "notes.md"))
	if err != nil || string(got) != "hello notes" {
		t.Fatalf("abc/notes.md = %q, %v", got, err)
	}
	if failBody.Error != "" {
		t.Fatalf("unexpected fail report: %+v", failBody)
	}
	// StartTask must have happened before the files were written: a stale
	// claim must never touch the user's directory.
	mu.Lock()
	firstCall := ""
	if len(paths) > 0 {
		firstCall = paths[0]
	}
	mu.Unlock()
	if !strings.HasSuffix(firstCall, "/start") {
		t.Fatalf("first server call = %q, want /start before any local write", firstCall)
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
	images      []agent.ImageContent
}

func (e *execRecorder) Execute(ctx context.Context, _ string, opts agent.ExecOptions) (*agent.Session, error) {
	e.mu.Lock()
	e.cwd = opts.Cwd
	e.sessionPath = opts.SessionPath
	e.images = opts.Images
	e.mu.Unlock()
	close(e.started)
	<-e.release
	return nil, errors.New("execRecorder done")
}

func TestTaskContextFilesSection(t *testing.T) {
	task := protocol.ClaimedTask{ID: "task-9", Cwd: "/w", Prompt: "p", ContextFiles: []protocol.TaskContextFile{{Path: "a.txt"}, {Path: "s/b.md"}}}
	sec := taskContextFilesSection(task, nil)
	for _, want := range []string{"## Context files", "/w/.nontica/context/task-9/a.txt", "/w/.nontica/context/task-9/s/b.md", "do not modify"} {
		if !strings.Contains(sec, want) {
			t.Fatalf("section missing %q:\n%s", want, sec)
		}
	}
	if taskContextFilesSection(protocol.ClaimedTask{Cwd: "/w"}, nil) != "" {
		t.Fatal("empty task must yield no section")
	}
	// A claim without an id still gets a private subdirectory rather than the
	// shared context root.
	if sec := taskContextFilesSection(protocol.ClaimedTask{Cwd: "/w", ContextFiles: []protocol.TaskContextFile{{Path: "a.txt"}}}, nil); !strings.Contains(sec, "/w/.nontica/context/__task__/a.txt") {
		t.Fatalf("id-less task must use the %q subdirectory:\n%s", contextTaskDirName(""), sec)
	}
}

// TestTaskContextFilesSectionTagsProjectAndTask pins the two levels' paths and
// tags: project-level files stay in the context root, task-level ones in the
// per-task subdirectory, project first.
func TestTaskContextFilesSectionTagsProjectAndTask(t *testing.T) {
	task := protocol.ClaimedTask{
		ID:                  "task-9",
		Cwd:                 "/w",
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "docs/arch.md"}},
		ContextFiles:        []protocol.TaskContextFile{{Path: "specs/feature.md"}},
	}
	sec := taskContextFilesSection(task, nil)
	proj := strings.Index(sec, "/w/.nontica/context/docs/arch.md (project")
	tsk := strings.Index(sec, "/w/.nontica/context/task-9/specs/feature.md (task")
	if proj < 0 || tsk < 0 || proj > tsk {
		t.Fatalf("section must list project files before task files with tags:\n%s", sec)
	}
	onlyProject := taskContextFilesSection(protocol.ClaimedTask{Cwd: "/w", ProjectContextFiles: task.ProjectContextFiles}, nil)
	if !strings.Contains(onlyProject, "docs/arch.md (project") {
		t.Fatalf("project-only task must still list its files:\n%s", onlyProject)
	}
}

// TestTaskContextFilesSectionSizesAndImages pins the per-line size and the
// image annotation (design §3.3): an image the daemon actually handed to the
// model is marked as already seen, a downgraded one is not — the agent must
// read that one itself.
func TestTaskContextFilesSectionSizesAndImages(t *testing.T) {
	png := base64.StdEncoding.EncodeToString(realPNG())
	// The brief sizes an entry from the base64 length (DecodedLen), so the
	// expectation goes through the same function rather than len(realPNG()).
	pngSize := contextFileSize(protocol.TaskContextFile{ContentBase64: png})
	task := protocol.ClaimedTask{
		ID:  "task-9",
		Cwd: "/w",
		ContextFiles: []protocol.TaskContextFile{
			{Path: "shot.png", ContentBase64: png, Kind: "image"},
			{Path: "notes.md", ContentBase64: b64(strings.Repeat("x", 3000))},
			{Path: "fake.png", ContentBase64: b64("nope"), Kind: "image"},
		},
	}
	sec := taskContextFilesSection(task, map[string]bool{"fake.png": true})
	if !strings.Contains(sec, fmt.Sprintf("/w/.nontica/context/task-9/shot.png (task, %s, image — already provided to you visually, do not read it again)", pngSize)) {
		t.Fatalf("the delivered image must be marked as seen:\n%s", sec)
	}
	if !strings.Contains(sec, "/w/.nontica/context/task-9/notes.md (task, 2.9 KiB)") {
		t.Fatalf("plain file must carry a human-readable size:\n%s", sec)
	}
	if strings.Contains(sec, "fake.png (task, 6 B, image") || !strings.Contains(sec, "/w/.nontica/context/task-9/fake.png (task,") {
		t.Fatalf("a dropped image must NOT be marked as seen:\n%s", sec)
	}
	// nil dropped means "nothing was downgraded", so every image is marked.
	marked := taskContextFilesSection(task, nil)
	if !strings.Contains(marked, "fake.png (task, 6 B, image — already provided") {
		t.Fatalf("nil dropped must treat images as delivered:\n%s", marked)
	}
}
