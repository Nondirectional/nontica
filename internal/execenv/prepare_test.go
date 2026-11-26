package execenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q")
	gitCmd(t, dir, "config", "user.email", "test@example.com")
	gitCmd(t, dir, "config", "user.name", "Test")
	gitCmd(t, dir, "commit", "-q", "--allow-empty", "-m", "init")
	return dir
}

func TestPrepareCreatesWorktree(t *testing.T) {
	repo := initGitRepo(t)
	root := t.TempDir()
	task := protocol.ClaimedTask{ID: "task-123", Cwd: repo, Prompt: "write a haiku"}

	env, err := Prepare(context.Background(), root, task)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !env.IsWorktree {
		t.Fatalf("IsWorktree = false, want true (env: %+v)", env)
	}
	if env.Branch != "nontica/task-123" {
		t.Fatalf("Branch = %q, want nontica/task-123", env.Branch)
	}
	if env.WorkDir != filepath.Join(root, task.ID) {
		t.Fatalf("WorkDir = %q", env.WorkDir)
	}
	if _, statErr := os.Stat(filepath.Join(env.WorkDir, ".git")); statErr != nil {
		t.Fatalf("worktree .git missing: %v", statErr)
	}
	if branch := gitCmd(t, env.WorkDir, "rev-parse", "--abbrev-ref", "HEAD"); branch != env.Branch {
		t.Fatalf("worktree branch = %q, want %q", branch, env.Branch)
	}

	agents, err := os.ReadFile(filepath.Join(env.WorkDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if !strings.Contains(string(agents), "write a haiku") {
		t.Fatalf("AGENTS.md does not contain the prompt:\n%s", agents)
	}

	Cleanup(env)
	if _, err := os.Stat(env.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after Cleanup: %v", err)
	}
	if branch := gitCmd(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); branch == env.Branch {
		t.Fatalf("main checkout moved to the task branch %q", branch)
	}
}

func TestPrepareNonGitRunsInPlace(t *testing.T) {
	dir := t.TempDir()
	env, err := Prepare(context.Background(), t.TempDir(), protocol.ClaimedTask{ID: "task-456", Cwd: dir})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if env.WorkDir != dir || env.IsWorktree {
		t.Fatalf("env = %+v, want in-place cwd %s", env, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, agentsFileName)); !os.IsNotExist(err) {
		t.Fatalf("AGENTS.md was written for a non-worktree task: %v", err)
	}
}

func TestEnsureAgentsFileDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, agentsFileName)
	if err := os.WriteFile(path, []byte("operator-owned instructions\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureAgentsFile(dir, "task prompt"); err != nil {
		t.Fatalf("ensureAgentsFile: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "operator-owned instructions\n" {
		t.Fatalf("AGENTS.md was overwritten: %q", content)
	}
}

func TestPrepareReusesExistingWorktree(t *testing.T) {
	repo := initGitRepo(t)
	root := t.TempDir()
	task := protocol.ClaimedTask{ID: "task-789", Cwd: repo, Prompt: "first"}

	first, err := Prepare(context.Background(), root, task)
	if err != nil {
		t.Fatalf("first Prepare: %v", err)
	}
	// Do not clean up: emulate a crash between attempts.
	second, err := Prepare(context.Background(), root, task)
	if err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
	if second.WorkDir != first.WorkDir || !second.IsWorktree {
		t.Fatalf("second env = %+v, want reused worktree %s", second, first.WorkDir)
	}
	Cleanup(second)
}
