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
func writeContextFiles(logger *slog.Logger, workDir string, files []protocol.TaskContextFile) error {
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
