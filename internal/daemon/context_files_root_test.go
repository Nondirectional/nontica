package daemon

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"nontica/internal/protocol"
)

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustReadFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
	}
}

func outsideCanary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "canary.txt")
	mustWriteFile(t, path, "untouched")
	return path
}

// Relative links inside cwd must be rejected at .nontica and
// .nontica/context. Following context -> ../src would overwrite src/README
// and RemoveAll(src/task-1) would delete the task sentinel.
func TestWriteContextFilesRejectsLinkedAncestors(t *testing.T) {
	for _, tc := range []struct {
		name string
		link func(t *testing.T, cwd string)
	}{
		{
			name: "nontica",
			link: func(t *testing.T, cwd string) {
				if err := os.Symlink("src", filepath.Join(cwd, ".nontica")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
		{
			name: "context",
			link: func(t *testing.T, cwd string) {
				if err := os.MkdirAll(filepath.Join(cwd, ".nontica"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../src", filepath.Join(cwd, ".nontica", "context")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := t.TempDir()
			projectFile := filepath.Join(cwd, "src", "README")
			taskSentinel := filepath.Join(cwd, "src", "task-1", "sentinel")
			mustWriteFile(t, projectFile, "project-original")
			mustWriteFile(t, taskSentinel, "task-sentinel")
			tc.link(t, cwd)

			task := protocol.ClaimedTask{
				ID:                  "task-1",
				Cwd:                 cwd,
				ProjectContextFiles: []protocol.TaskContextFile{{Path: "README", ContentBase64: b64("overwrite")}},
				ContextFiles:        []protocol.TaskContextFile{{Path: "a.txt", ContentBase64: b64("leak")}},
			}
			if _, _, err := writeContextFiles(discardLogger(), cwd, task); err == nil {
				t.Fatal("a linked context ancestor must fail")
			}
			mustReadFile(t, projectFile, "project-original")
			mustReadFile(t, taskSentinel, "task-sentinel")
			if _, err := os.Stat(filepath.Join(cwd, "src", "context")); !os.IsNotExist(err) {
				t.Fatalf("write created nested dir through link: %v", err)
			}
		})
	}
}

// A directory link below the context root (docs -> ../../src) must not be
// followed for project writes. A task whose id names that link safely unlinks
// it and rebuilds a real directory; the same-name project file and task
// sentinel inside src survive untouched.
func TestWriteContextFilesRejectsLinkedFileParent(t *testing.T) {
	cwd := t.TempDir()
	projectFile := filepath.Join(cwd, "src", "README")
	taskSentinel := filepath.Join(cwd, "src", "docs", "sentinel")
	mustWriteFile(t, projectFile, "project-original")
	mustWriteFile(t, taskSentinel, "task-sentinel")
	contextDir := filepath.Join(cwd, ".nontica", "context")
	if err := os.MkdirAll(contextDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../src", filepath.Join(contextDir, "docs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	projectTask := protocol.ClaimedTask{Cwd: cwd,
		ProjectContextFiles: []protocol.TaskContextFile{{Path: "docs/README", ContentBase64: b64("overwrite")}}}
	if _, _, err := writeContextFiles(discardLogger(), cwd, projectTask); err == nil {
		t.Fatal("a project-level directory link must fail")
	}
	mustReadFile(t, projectFile, "project-original")

	task := protocol.ClaimedTask{ID: "docs", Cwd: cwd,
		ContextFiles: []protocol.TaskContextFile{{Path: "sentinel", ContentBase64: b64("rebuilt")}}}
	if _, _, err := writeContextFiles(discardLogger(), cwd, task); err != nil {
		t.Fatalf("task with id matching link: %v", err)
	}
	mustReadFile(t, taskSentinel, "task-sentinel")
	mustReadFile(t, filepath.Join(contextDir, "docs", "sentinel"), "rebuilt")
}

// Project-level files are written in place, so these links are present when
// the daemon writes. Rename must replace the directory entry without touching
// the link target (a task-level test would clear the entry first).
func TestWriteContextFilesReplacesProjectLinkedFiles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, dst, target string)
	}{
		{
			name: "symlink",
			plant: func(t *testing.T, dst, target string) {
				if err := os.Symlink(target, dst); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
		{
			name: "hard link",
			plant: func(t *testing.T, dst, target string) {
				if err := os.Link(target, dst); err != nil {
					t.Skipf("hard links unavailable: %v", err)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cwd := t.TempDir()
			target := outsideCanary(t)
			contextDir := filepath.Join(cwd, ".nontica", "context")
			if err := os.MkdirAll(contextDir, 0o755); err != nil {
				t.Fatal(err)
			}
			projectFile := filepath.Join(contextDir, "README")
			tc.plant(t, projectFile, target)

			task := protocol.ClaimedTask{Cwd: cwd,
				ProjectContextFiles: []protocol.TaskContextFile{{Path: "README", ContentBase64: b64("replaced")}}}
			if _, _, err := writeContextFiles(discardLogger(), cwd, task); err != nil {
				t.Fatalf("writeContextFiles: %v", err)
			}
			mustReadFile(t, target, "untouched")
			mustReadFile(t, projectFile, "replaced")
			info, err := os.Lstat(projectFile)
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("project file is not regular: %v, %v", info, err)
			}
		})
	}
}

// A symlink at the task directory is safely unlinked and rebuilt as a real
// directory; the link target is never written.
func TestWriteContextFilesReplacesLinkedTaskDir(t *testing.T) {
	cwd := t.TempDir()
	target := outsideCanary(t)
	outsideDir := filepath.Dir(target)
	contextDir := filepath.Join(cwd, ".nontica", "context")
	if err := os.MkdirAll(contextDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(contextDir, "task-1")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	task := protocol.ClaimedTask{ID: "task-1", Cwd: cwd,
		ContextFiles: []protocol.TaskContextFile{{Path: "a.txt", ContentBase64: b64("safe")}}}
	if _, _, err := writeContextFiles(discardLogger(), cwd, task); err != nil {
		t.Fatalf("writeContextFiles: %v", err)
	}
	mustReadFile(t, target, "untouched")
	if _, err := os.Stat(filepath.Join(outsideDir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("task file escaped cwd: %v", err)
	}
	mustReadFile(t, filepath.Join(contextDir, "task-1", "a.txt"), "safe")
}

// Image readback uses the same rooted parent walk; linked files or parent
// directories are downgraded to dropped rather than read through the link.
func TestContextImageReadbackRejectsSymlink(t *testing.T) {
	cwd := t.TempDir()
	outsideDir := t.TempDir()
	outsidePNG := filepath.Join(outsideDir, "outside.png")
	if err := os.WriteFile(outsidePNG, realPNG(), 0o644); err != nil {
		t.Fatal(err)
	}
	taskDir := filepath.Join(cwd, ".nontica", "context", "task-img")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "other.png"), realPNG(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.png", filepath.Join(taskDir, "local.png")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outsidePNG, filepath.Join(taskDir, "shot.png")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(taskDir, "imgs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	root, err := os.OpenRoot(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	png := base64.StdEncoding.EncodeToString(realPNG())
	images, dropped := collectContextImages(discardLogger(), root, []protocol.TaskContextFile{
		{Path: "shot.png", ContentBase64: png, Kind: "image"},
		{Path: "local.png", ContentBase64: png, Kind: "image"},
		{Path: "other.png", ContentBase64: "YWJj", Kind: "image"},
		{Path: "imgs/outside.png", ContentBase64: png, Kind: "image"},
	})
	if len(images) != 0 || !dropped["shot.png"] || !dropped["other.png"] || !dropped["local.png"] || !dropped["imgs/outside.png"] {
		t.Fatalf("linked images must be dropped: images=%v dropped=%v", images, dropped)
	}
}

// The no-op path must not create the context directory tree at all.
func TestWriteContextFilesNoOpDoesNotCreateDirectories(t *testing.T) {
	cwd := t.TempDir()
	if _, _, err := writeContextFiles(discardLogger(), cwd, protocol.ClaimedTask{ID: "task-none", Cwd: cwd}); err != nil {
		t.Fatalf("no-op writeContextFiles: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, contextDirName)); !os.IsNotExist(err) {
		t.Fatalf("no-op must not create %s: %v", contextDirName, err)
	}
}
