package daemon

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"nontica/internal/protocol"
)

// contextDirName is the directory (relative to the task cwd) where the task's
// context files are materialised before the agent starts.
const contextDirName = ".nontica/context"

// writeContextFiles materialises the claimed task's context files under
// <workDir>/.nontica/context/. The directory is wiped first so a task never
// sees files left by an earlier task that shared the same cwd (tasks run in
// place since 11-27-no-worktree). Files are written 0644 with parent
// directories created as needed. Paths are validated again here even though
// the server already rejected escaping paths: the daemon must not trust the
// wire shape with filesystem writes. An empty list is a no-op and leaves any
// existing directory alone.
//
// Since 11-29-workspace-project the list is the merge of the project-level
// and task-level files (mergeContextFiles): project files first, task files
// overriding the same path.
func writeContextFiles(logger *slog.Logger, workDir string, task protocol.ClaimedTask) error {
	files := mergeContextFiles(task.ProjectContextFiles, task.ContextFiles)
	if len(files) == 0 {
		return nil
	}
	root := filepath.Join(workDir, contextDirName)
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("clear %s: %w", contextDirName, err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", contextDirName, err)
	}
	for i, f := range files {
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		if rel == "" || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("context_files[%d]: path %q escapes %s", i, f.Path, contextDirName)
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return fmt.Errorf("context_files[%d] (%s): %w", i, rel, err)
		}
		dst := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("context_files[%d] (%s): create dir: %w", i, rel, err)
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			return fmt.Errorf("context_files[%d] (%s): %w", i, rel, err)
		}
	}
	logger.Info("context files written", "dir", root, "count", len(files))
	return nil
}

// mergeContextFiles merges project-level context files with task-level ones.
// Project files come first in their given order; a task file whose path
// (after Clean) equals a project file's path replaces it in place, so the
// merged list keeps a stable order and the task-level content wins. Paths
// are compared after filepath.Clean so "./a.txt" and "a.txt" collide as
// intended. The inputs are not mutated.
func mergeContextFiles(project, task []protocol.TaskContextFile) []protocol.TaskContextFile {
	if len(project) == 0 {
		return task
	}
	if len(task) == 0 {
		return project
	}
	out := make([]protocol.TaskContextFile, 0, len(project)+len(task))
	out = append(out, project...)
	for _, tf := range task {
		replaced := false
		key := filepath.Clean(strings.TrimSpace(tf.Path))
		for i := range out {
			if filepath.Clean(strings.TrimSpace(out[i].Path)) == key {
				out[i] = tf
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, tf)
		}
	}
	return out
}
