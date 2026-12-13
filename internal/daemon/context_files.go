package daemon

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif" // decoders for collectContextImages' DecodeConfig pass
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// contextDirName is the directory (relative to the task cwd) where the task's
// context files are materialised before the agent starts.
const contextDirName = ".nontica/context"

// contextImageMimes whitelists what may reach the model as an image. The
// server already rejected other kinds by magic bytes; the daemon re-checks
// because it never trusts the wire shape (and because "declared as image" is
// the client's claim, not proof). See collectContextImages for what this
// re-check does and does not catch.
var contextImageMimes = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

// writeContextFiles materialises the claimed task's context files and returns
// the images the model should also receive.
//
// Layout (12-13-conversation-attachments D12):
//
//	<cwd>/.nontica/context/<path>            project-level files ("environment")
//	<cwd>/.nontica/context/<task-id>/<path>  task-level files (this turn's attachments)
//
// The split exists because tasks run in place and share the cwd: wiping the
// whole context root for every task (the pre-12-13 behaviour) deleted the
// previous turn's attachments, so historical image thumbnails and earlier
// files broke as soon as a conversation sent a second message with files.
// Task-level writes therefore only ever remove the task's own subdirectory
// (idempotent on retry); project-level files are written in place and never
// removed, so a file deleted from the project config stays on disk — the same
// "the app doesn't manage that directory" stance as the no-cleanup rule.
//
// Files are written 0644 with parent directories created as needed. Paths are
// validated again here even though the server already rejected escaping
// paths: the daemon must not trust the wire shape with filesystem writes. An
// empty task-level list is a no-op and leaves the task's subdirectory alone.
//
// images holds an ImageContent per task-level entry whose Kind is "image" and
// whose written bytes still sniff as a whitelisted image, in context_files
// order. dropped names the entries that claimed to be images but failed that
// re-check: they stay on disk as ordinary files (a mislabelled attachment must
// not fail the whole run) and the brief must not tell the agent it can already
// see them.
func writeContextFiles(logger *slog.Logger, workDir string, task protocol.ClaimedTask) (images []agent.ImageContent, dropped map[string]bool, err error) {
	root := filepath.Join(workDir, contextDirName)

	if len(task.ProjectContextFiles) > 0 {
		if err := writeContextFileSet(root, task.ProjectContextFiles, "project"); err != nil {
			return nil, nil, err
		}
	}

	taskRoot := ""
	if len(task.ContextFiles) > 0 {
		dirName := contextTaskDirName(task.ID)
		if dirName == "." || dirName == ".." ||
			strings.ContainsAny(dirName, `/\`) || strings.Contains(dirName, "..") {
			// Defensive: os.RemoveAll on a crafted id would reach outside the
			// context root. The server sends UUIDs, but the daemon validates
			// every path it touches from the wire.
			return nil, nil, fmt.Errorf("context files: task id %q is not a safe directory name", task.ID)
		}
		taskRoot = filepath.Join(root, dirName)
		// Remove only this task's subdirectory: a retry must start from a clean
		// slate, and no other task may lose its attachments.
		if err := os.RemoveAll(taskRoot); err != nil {
			return nil, nil, fmt.Errorf("clear %s/%s: %w", contextDirName, dirName, err)
		}
		if err := writeContextFileSet(taskRoot, task.ContextFiles, "task"); err != nil {
			return nil, nil, err
		}
	}

	images, dropped = collectContextImages(logger, taskRoot, task.ContextFiles)
	if len(task.ProjectContextFiles) > 0 || len(task.ContextFiles) > 0 {
		logger.Info("context files written",
			"dir", root,
			"project_count", len(task.ProjectContextFiles),
			"task_count", len(task.ContextFiles),
			"images", len(images),
		)
	}
	return images, dropped, nil
}

// contextTaskDirName is the subdirectory under the context root that holds one
// task's own attachments. The brief quotes that path, so both sides derive it
// through this one function. A claim without an id only happens in tests /
// hand-built claims; the fallback still gives it a private subdirectory instead
// of the shared root, and is deliberately not a UUID shape so it can never
// collide with a real task id.
func contextTaskDirName(taskID string) string {
	if dir := strings.TrimSpace(taskID); dir != "" {
		return dir
	}
	return "__task__"
}

// maxContextFileWriteBytes / maxContextImageWriteBytes bound what the daemon
// will put on disk per entry, decoded. They mirror the server's caps
// (internal/handler/task_context_files.go) and are enforced here again
// because the daemon does not trust the wire shape: a row written by an older
// server or by hand must not be able to make this process materialise an
// unbounded file (and then feed it, base64, into pi's stdin).
const (
	maxContextFileWriteBytes  = 1 << 20
	maxContextImageWriteBytes = 5 << 20
)

// writeContextFileSet writes one level's files under destRoot, decoding each
// base64 body and re-validating its path and size. level only appears in
// error text so a failure names which list (project / task) was at fault.
func writeContextFileSet(destRoot string, files []protocol.TaskContextFile, level string) error {
	if err := os.MkdirAll(destRoot, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", contextDirName, err)
	}
	for i, f := range files {
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		if rel == "" || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%s context_files[%d]: path %q escapes %s", level, i, f.Path, contextDirName)
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return fmt.Errorf("%s context_files[%d] (%s): %w", level, i, rel, err)
		}
		limit := maxContextFileWriteBytes
		if f.Kind == "image" {
			limit = maxContextImageWriteBytes
		}
		if len(raw) > limit {
			return fmt.Errorf("%s context_files[%d] (%s): %d bytes exceeds the %d byte cap", level, i, rel, len(raw), limit)
		}
		dst := filepath.Join(destRoot, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("%s context_files[%d] (%s): create dir: %w", level, i, rel, err)
		}
		if err := os.WriteFile(dst, raw, 0o644); err != nil {
			return fmt.Errorf("%s context_files[%d] (%s): %w", level, i, rel, err)
		}
	}
	return nil
}

// collectContextImages re-reads each task-level image entry from disk and turns
// it into an ImageContent. Reading the materialised file (instead of trusting
// the base64 in the claim) verifies what the model will actually be shown:
// the daemon's own write, at the path the brief quotes.
//
// A mismatch is a downgrade, never a failure — the file is already on disk and
// the agent can still read it; only the vision shortcut is lost.
// collectContextImages turns the task's kind=image entries into the
// ImageContent list pi receives. It is a re-check, not a second decoder: the
// bytes are the ones this process just wrote, so against the current server
// the magic-number pass sees exactly what the handler already saw. What it
// does catch is a row from an older server or a hand-edited DB whose content
// does not even carry a whitelisted signature — and, for png / jpeg / gif
// (the stdlib decoders), a file whose header parses but whose body does not
// (a signature followed by garbage). webp has no stdlib decoder, so for it
// only the signature is checked; a broken webp is then dropped by pi itself
// (its resize failure becomes an "image omitted" hint in the prompt, not a
// failed task). Anything rejected stays on disk as an ordinary file and is
// reported in `dropped` so the brief does not tell the agent it can already
// see it.
func collectContextImages(logger *slog.Logger, taskRoot string, files []protocol.TaskContextFile) ([]agent.ImageContent, map[string]bool) {
	var images []agent.ImageContent
	var dropped map[string]bool
	markDropped := func(path string) {
		if dropped == nil {
			dropped = make(map[string]bool)
		}
		dropped[path] = true
	}
	for _, f := range files {
		if f.Kind != "image" || taskRoot == "" {
			continue
		}
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		raw, err := os.ReadFile(filepath.Join(taskRoot, rel))
		if err != nil {
			logger.Warn("context image unreadable, serving as file", "path", f.Path, "error", err)
			markDropped(f.Path)
			continue
		}
		head := raw
		if len(head) > 512 {
			head = head[:512]
		}
		mime := http.DetectContentType(head)
		if !contextImageMimes[mime] {
			logger.Warn("context image kind mismatch, serving as file", "path", f.Path, "detected", mime)
			markDropped(f.Path)
			continue
		}
		// png / jpeg / gif: make the stdlib parse the header, so a valid
		// signature glued to arbitrary bytes is caught here instead of by pi.
		if mime != "image/webp" {
			if _, _, err := image.DecodeConfig(bytes.NewReader(raw)); err != nil {
				logger.Warn("context image does not decode, serving as file", "path", f.Path, "error", err)
				markDropped(f.Path)
				continue
			}
		}
		images = append(images, agent.ImageContent{
			Type:     "image",
			Data:     base64.StdEncoding.EncodeToString(raw),
			MimeType: mime,
		})
	}
	return images, dropped
}
