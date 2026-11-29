package daemon

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"nontica/internal/protocol"
)

// taskBriefHeader is the fixed behavioral preamble prepended to every task
// brief. The brief travels to pi as an --append-system-prompt file, not as a
// worktree AGENTS.md, so it reaches the agent regardless of repository
// context files or whether the cwd is a git repository at all.
const taskBriefHeader = "You are an agent scheduled by nontica. Work only inside this directory. When the task is complete, report the result in your final message."

// writePromptFiles materializes the task brief and the agent instruction as
// 0600 files under a fresh temp directory, ready to be handed to pi as
// --append-system-prompt arguments. The brief always exists; the instruction
// file is written only when the claimed task carries one. On any failure the
// created directory is removed before returning the error. logger should
// already carry task_id / runtime_id so a cleanup failure is attributable.
//
// The caller owns the returned paths and must call removePromptFiles when the
// task is done.
func writePromptFiles(logger *slog.Logger, task protocol.ClaimedTask) ([]string, error) {
	dir, err := os.MkdirTemp("", "nontica-prompt-")
	if err != nil {
		return nil, fmt.Errorf("create prompt temp dir: %w", err)
	}

	files := []string{filepath.Join(dir, "brief.md")}
	brief := taskBriefHeader + taskContextFilesSection(task) + "\n\n## Task\n\n" + task.Prompt + "\n"
	if err := writeFile0600(files[0], brief); err != nil {
		cleanupTempPromptDir(logger, dir)
		return nil, err
	}

	if task.AgentInstruction != "" {
		path := filepath.Join(dir, "agent-instruction.md")
		if err := writeFile0600(path, task.AgentInstruction); err != nil {
			cleanupTempPromptDir(logger, dir)
			return nil, err
		}
		files = append(files, path)
	}

	// The project instruction is appended after the agent instruction: pi
	// concatenates every --append-system-prompt file in argv order, and the
	// later text sits closer to the user message, so the project (more
	// specific than the agent's defaults) wins on conflict (design §3.4).
	if task.ProjectInstruction != "" {
		path := filepath.Join(dir, "project-instruction.md")
		if err := writeFile0600(path, task.ProjectInstruction); err != nil {
			cleanupTempPromptDir(logger, dir)
			return nil, err
		}
		files = append(files, path)
	}
	return files, nil
}

// taskContextFilesSection renders the brief section that lists the task's
// context files by absolute path. The daemon materialised them under
// <cwd>/.nontica/context before pi started; the brief only needs to tell the
// agent where they are. Project-level files (since 11-29-workspace-project)
// come first and are tagged "(project)"; task-level files are tagged
// "(task)" and win when both carry the same path (mergeContextFiles). Empty
// when neither level carries files.
func taskContextFilesSection(task protocol.ClaimedTask) string {
	if len(task.ContextFiles) == 0 && len(task.ProjectContextFiles) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Context files\n\n")
	b.WriteString("The following reference files were attached to this task and written under this directory. Read them when relevant; do not modify or delete them.\n")
	for _, f := range task.ProjectContextFiles {
		b.WriteString("- " + filepath.Join(task.Cwd, contextDirName, f.Path) + " (project)\n")
	}
	for _, f := range task.ContextFiles {
		b.WriteString("- " + filepath.Join(task.Cwd, contextDirName, f.Path) + " (task)\n")
	}
	return b.String()
}

// cleanupTempPromptDir removes a half-written prompt temp dir. Cleanup is
// best-effort: a leftover under os.TempDir() is swept by the system, so a
// failure is only logged.
func cleanupTempPromptDir(logger *slog.Logger, dir string) {
	if err := os.RemoveAll(dir); err != nil {
		logger.Warn("remove task prompt temp dir failed", "dir", dir, "error", err)
	}
}

// removePromptFiles deletes the prompt files' parent temp directory. It is
// best-effort: a leftover under os.TempDir() is cleaned up by the system and
// only logged here. logger should already carry task_id / runtime_id.
func removePromptFiles(logger *slog.Logger, files []string) {
	if len(files) == 0 {
		return
	}
	dir := filepath.Dir(files[0])
	if err := os.RemoveAll(dir); err != nil {
		logger.Warn("remove task prompt files failed", "dir", dir, "error", err)
	}
}

func writeFile0600(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
