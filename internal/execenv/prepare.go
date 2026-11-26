// Package execenv prepares the working directory for one agent execution.
//
// When the task cwd is a git repository the daemon runs the agent in a
// dedicated worktree so concurrent tasks cannot fight over the same checkout.
// Otherwise the task runs directly in the requested directory.
package execenv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"nontica/internal/protocol"
)

const agentsFileName = "AGENTS.md"

// Environment is the resolved execution directory.
type Environment struct {
	WorkDir string
	// RepoDir is the main checkout the worktree belongs to. Empty when the
	// task runs directly in its cwd.
	RepoDir    string
	IsWorktree bool
	Branch     string
}

// Prepare resolves the directory an agent run should use.
//
// A git cwd gets a branch-per-task worktree under root/<task-id>; anything else
// runs in place. A worktree failure degrades to running in the original cwd so
// a git quirk cannot block the task.
func Prepare(ctx context.Context, root string, task protocol.ClaimedTask) (*Environment, error) {
	cwd := strings.TrimSpace(task.Cwd)
	if cwd == "" {
		return nil, errors.New("task has no cwd")
	}
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("workspaces root is empty")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("create workspaces root: %w", err)
	}

	if !isGitWorkTree(ctx, cwd) {
		return &Environment{WorkDir: cwd}, nil
	}

	workDir := filepath.Join(root, task.ID)
	branch := "nontica/" + task.ID

	// Reuse a worktree left behind by a previous attempt of the same task.
	if isGitWorkTree(ctx, workDir) {
		return &Environment{WorkDir: workDir, RepoDir: cwd, IsWorktree: true, Branch: branch}, nil
	}
	if _, err := os.Stat(workDir); err == nil {
		slog.Warn("task workspace already exists and is not a git worktree; running in the original cwd",
			"task_id", task.ID, "work_dir", workDir)
		return &Environment{WorkDir: cwd}, nil
	}

	output, err := runGit(ctx, "-C", cwd, "worktree", "add", "-b", branch, workDir)
	if err != nil && strings.Contains(strings.ToLower(string(output)), "already exists") {
		// The branch survived a previous task attempt; attach a new worktree
		// to it instead of failing.
		output, err = runGit(ctx, "-C", cwd, "worktree", "add", workDir, branch)
	}
	if err != nil {
		slog.Warn("create task worktree failed; running in the original cwd",
			"task_id", task.ID, "cwd", cwd, "error", err, "output", strings.TrimSpace(string(output)))
		return &Environment{WorkDir: cwd}, nil
	}

	env := &Environment{WorkDir: workDir, RepoDir: cwd, IsWorktree: true, Branch: branch}
	if err := ensureAgentsFile(workDir, task.Prompt); err != nil {
		slog.Warn("write task AGENTS.md failed", "task_id", task.ID, "error", err)
	}
	return env, nil
}

// Cleanup removes the task worktree and its branch. It is best-effort: a
// failed removal is logged and the task result is unaffected.
//
// The MVP keeps no branch after a task: artifacts are whatever the agent left
// in the worktree, and a surviving nontica/<task-id> branch would collide with
// the next attempt of the same task (worktree add -b fails, the retry would
// have to attach to the stale branch).
func Cleanup(env *Environment) {
	if env == nil || !env.IsWorktree || env.RepoDir == "" {
		return
	}
	ctx := context.Background()
	output, err := runGit(ctx, "-C", env.RepoDir, "worktree", "remove", "--force", env.WorkDir)
	if err != nil {
		// A worktree holding modified or locked files can refuse a single
		// --force; the double force removes it unconditionally.
		output, err = runGit(ctx, "-C", env.RepoDir, "worktree", "remove", "--force", "--force", env.WorkDir)
	}
	if err != nil {
		slog.Warn("remove task worktree failed",
			"work_dir", env.WorkDir, "error", err, "output", strings.TrimSpace(string(output)))
		return
	}
	if env.Branch == "" {
		return
	}
	if branchOutput, branchErr := runGit(ctx, "-C", env.RepoDir, "branch", "-D", env.Branch); branchErr != nil {
		slog.Warn("delete task branch failed",
			"branch", env.Branch, "error", branchErr, "output", strings.TrimSpace(string(branchOutput)))
	}
}

func isGitWorkTree(ctx context.Context, dir string) bool {
	if dir == "" {
		return false
	}
	output, err := runGit(ctx, "-C", dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(output)) == "true"
}

func runGit(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	return cmd.CombinedOutput()
}

// ensureAgentsFile writes a short task brief. An operator-provided AGENTS.md
// always wins; it is never overwritten.
func ensureAgentsFile(workDir, prompt string) error {
	path := filepath.Join(workDir, agentsFileName)
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := "# nontica task brief\n\n" +
		"You are an agent scheduled by nontica. Work only inside this directory.\n" +
		"When the task is complete, report the result in your final message.\n\n" +
		"## Task\n\n" + prompt + "\n"
	return os.WriteFile(path, []byte(content), 0o644)
}
