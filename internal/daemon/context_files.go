package daemon

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // decoders for collectContextImages' DecodeConfig pass
	_ "image/jpeg"
	_ "image/png"
	"io"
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
const (
	contextParentDirName = ".nontica"
	contextLeafDirName   = "context"
	contextDirName       = contextParentDirName + "/" + contextLeafDirName
)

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
// All filesystem access below workDir is anchored through os.Root. A symlink
// planted by an earlier unattended run cannot redirect a write, cleanup or
// readback outside cwd. Each file is written to a fresh temp file and renamed
// into place, which replaces a symlink or hard link at the destination instead
// of truncating whatever that link points to.
//
// images holds an ImageContent per task-level entry whose Kind is "image" and
// whose written bytes still sniff as a whitelisted image, in context_files
// order. dropped names the entries that claimed to be images but failed that
// re-check: they stay on disk as ordinary files (a mislabelled attachment must
// not fail the whole run) and the brief must not tell the agent it can already
// see them.
func writeContextFiles(logger *slog.Logger, workDir string, task protocol.ClaimedTask) (images []agent.ImageContent, dropped map[string]bool, err error) {
	if len(task.ProjectContextFiles) == 0 && len(task.ContextFiles) == 0 {
		images, dropped = collectContextImages(logger, nil, task.ContextFiles)
		return images, dropped, nil
	}

	contextRoot, err := openContextDir(workDir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = contextRoot.Close() }()

	if len(task.ProjectContextFiles) > 0 {
		if err := writeContextFileSet(contextRoot, task.ProjectContextFiles, "project"); err != nil {
			return nil, nil, err
		}
	}

	var taskRoot *os.Root
	if len(task.ContextFiles) > 0 {
		dirName := contextTaskDirName(task.ID)
		if dirName == "." || dirName == ".." ||
			strings.ContainsAny(dirName, `/\`) || strings.Contains(dirName, "..") {
			// Defensive: os.RemoveAll on a crafted id would reach outside the
			// context root. The server sends UUIDs, but the daemon validates
			// every path it touches from the wire.
			return nil, nil, fmt.Errorf("context files: task id %q is not a safe directory name", task.ID)
		}
		// Remove only this task's subdirectory: a retry must start from a clean
		// slate, and no other task may lose its attachments.
		if err := contextRoot.RemoveAll(dirName); err != nil {
			return nil, nil, fmt.Errorf("clear %s/%s: %w", contextDirName, dirName, err)
		}
		root, err := openAnchoredDir(contextRoot, dirName)
		if err != nil {
			return nil, nil, fmt.Errorf("create %s/%s: %w", contextDirName, dirName, err)
		}
		defer func() { _ = root.Close() }()
		taskRoot = root
		if err := writeContextFileSet(taskRoot, task.ContextFiles, "task"); err != nil {
			return nil, nil, err
		}
	}

	images, dropped = collectContextImages(logger, taskRoot, task.ContextFiles)
	if len(task.ProjectContextFiles) > 0 || len(task.ContextFiles) > 0 {
		logger.Info("context files written",
			"dir", filepath.Join(workDir, contextDirName),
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

// openContextDir creates <cwd>/.nontica/context one level at a time and
// refuses a symlink at either level. A link planted inside cwd (for example
// context -> ../src) would otherwise let a later write overwrite src files or
// let RemoveAll delete src/<task-id>. The directory is reopened through the
// parent Root and its identity is checked against the Lstat result so a swap
// between the check and OpenRoot is also rejected.
func openContextDir(workDir string) (*os.Root, error) {
	cwdRoot, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, fmt.Errorf("open cwd: %w", err)
	}
	defer func() { _ = cwdRoot.Close() }()
	nonticaRoot, err := openAnchoredDir(cwdRoot, contextParentDirName)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", contextParentDirName, err)
	}
	defer func() { _ = nonticaRoot.Close() }()
	contextRoot, err := openAnchoredDir(nonticaRoot, contextLeafDirName)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", contextDirName, err)
	}
	return contextRoot, nil
}

// openAnchoredDir ensures name is a real directory under parent and returns a
// Root for it. Lstat rejects links before anything is traversed or created;
// Stat(".") after OpenRoot catches replacement races with another directory.
func openAnchoredDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if err = parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", name)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	current, err := root.Stat(".")
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	if !os.SameFile(info, current) {
		_ = root.Close()
		return nil, fmt.Errorf("%s changed while opening", name)
	}
	return root, nil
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
func writeContextFileSet(destRoot *os.Root, files []protocol.TaskContextFile, level string) error {
	for i, f := range files {
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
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
		parent, base, opened, err := openContextParent(destRoot, rel)
		if err != nil {
			return fmt.Errorf("%s context_files[%d] (%s): create dir: %w", level, i, rel, err)
		}
		err = writeContextFileAtomic(parent, base, raw)
		closeRoots(opened)
		if err != nil {
			return fmt.Errorf("%s context_files[%d] (%s): %w", level, i, rel, err)
		}
	}
	return nil
}

// openContextParent walks every parent component as a real directory, so a
// link such as docs -> ../../src is rejected before any nested directory or
// file is created through it.
func openContextParent(root *os.Root, rel string) (*os.Root, string, []*os.Root, error) {
	parts := strings.Split(rel, string(filepath.Separator))
	var opened []*os.Root
	parent := root
	for _, part := range parts[:len(parts)-1] {
		next, err := openAnchoredDir(parent, part)
		if err != nil {
			closeRoots(opened)
			return nil, "", nil, err
		}
		opened = append(opened, next)
		parent = next
	}
	return parent, parts[len(parts)-1], opened, nil
}

func closeRoots(roots []*os.Root) {
	for i := len(roots) - 1; i >= 0; i-- {
		_ = roots[i].Close()
	}
}

// writeContextFileAtomic publishes raw with Rename instead of truncating the
// destination. A symlink at the destination is replaced, a hard link to a file
// outside cwd keeps that other link intact, and a reader never sees a partial
// file. The random temp file is created O_EXCL in the destination's own
// directory, so Rename replaces only that directory entry and stays on one
// filesystem.
func writeContextFileAtomic(parent *os.Root, name string, raw []byte) error {
	tmp := ".context-" + rand.Text() + ".tmp"
	file, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	n, writeErr := file.Write(raw)
	if writeErr == nil && n != len(raw) {
		writeErr = fmt.Errorf("short write: %d of %d bytes", n, len(raw))
	}
	var chmodErr error
	if writeErr == nil {
		chmodErr = file.Chmod(0o644)
	}
	closeErr := file.Close()
	if writeErr != nil {
		_ = parent.Remove(tmp)
		return writeErr
	}
	if chmodErr != nil {
		_ = parent.Remove(tmp)
		return chmodErr
	}
	if closeErr != nil {
		_ = parent.Remove(tmp)
		return closeErr
	}
	if err := parent.Rename(tmp, name); err != nil {
		_ = parent.Remove(tmp)
		return err
	}
	return nil
}

// A concurrent workspace writer could replace the published file between
// writing and readback. Only forward the image from this claim.
func readContextImage(parent *os.Root, name, encoded string) ([]byte, error) {
	before, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > maxContextImageWriteBytes {
		return nil, errors.New("invalid image file")
	}
	file, err := parent.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, opened) {
		return nil, errors.New("image changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxContextImageWriteBytes+1))
	if err != nil {
		return nil, err
	}
	want, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !bytes.Equal(raw, want) {
		return nil, errors.New("image differs from task attachment")
	}
	return raw, nil
}

// collectContextImages checks the published bytes and image headers. WebP
// gets a signature check only. Failed entries stay on disk as ordinary files,
// and dropped tells the brief to omit the vision shortcut.
func collectContextImages(logger *slog.Logger, taskRoot *os.Root, files []protocol.TaskContextFile) ([]agent.ImageContent, map[string]bool) {
	var images []agent.ImageContent
	var dropped map[string]bool
	markDropped := func(path string) {
		if dropped == nil {
			dropped = make(map[string]bool)
		}
		dropped[path] = true
	}
	for _, f := range files {
		if f.Kind != "image" || taskRoot == nil {
			continue
		}
		rel := filepath.Clean(strings.TrimSpace(f.Path))
		if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			logger.Warn("context image path invalid, serving as file", "path", f.Path)
			markDropped(f.Path)
			continue
		}
		parent, base, opened, err := openContextParent(taskRoot, rel)
		if err != nil {
			logger.Warn("context image parent invalid, serving as file", "path", f.Path, "error", err)
			markDropped(f.Path)
			continue
		}
		raw, err := readContextImage(parent, base, f.ContentBase64)
		closeRoots(opened)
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
