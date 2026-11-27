package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// runCLI executes the cobra root with args and returns stdout. It is only
// exercised by the Linux autostart tests (daemon_autostart_linux_test.go);
// keep it in a platform-neutral file so both builds share one helper.
// golangci-lint `unused` flags it on darwin, so it is excluded in .golangci.yml.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestBuildAutostartSpec(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin")
	spec, err := buildAutostartSpec("")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(spec.Exe) {
		t.Fatalf("Exe not absolute: %q", spec.Exe)
	}
	if got, want := strings.Join(spec.Args, " "), "daemon start --foreground"; got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if spec.PathEnv != "/usr/bin:/bin" {
		t.Fatalf("PathEnv = %q", spec.PathEnv)
	}

	dir := t.TempDir()
	rel := filepath.Join(dir, "cfg.yaml")
	spec, err = buildAutostartSpec(rel)
	if err != nil {
		t.Fatal(err)
	}
	want := "daemon start --foreground --config " + rel
	if got := strings.Join(spec.Args, " "); got != want {
		t.Fatalf("args with config = %q, want %q", got, want)
	}
}

func TestAutostartCommentMarked(t *testing.T) {
	if !autostartCommentMarked(autostartMarker + "\n[Unit]\n") {
		t.Fatal("marker on first line not detected")
	}
	if autostartCommentMarked("[Unit]\n# something else\n") {
		t.Fatal("unmarked content reported as marked")
	}
	if autostartCommentMarked("[Unit]\n#" + strings.TrimPrefix(autostartMarker, "# ") + "\n") {
		t.Fatal("a different comment must not count as the marker")
	}
}

func TestStoredLine(t *testing.T) {
	if got := storedLine("a\nExecStart=/x/nontica daemon start\nb\n", "ExecStart"); got != "/x/nontica daemon start" {
		t.Fatalf("storedLine = %q", got)
	}
	if got := storedLine("a\n", "ExecStart"); got != "" {
		t.Fatalf("storedLine missing key = %q", got)
	}
}
