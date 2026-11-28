package handler

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"nontica/internal/protocol"
)

// Limits for task-level context files (11-28-task-context-files). base64
// inflates by 4/3, so the per-task cap is checked on the decoded size.
const (
	maxContextFileBytes    = 1 << 20 // 1 MiB per file, decoded
	maxContextFilesPerTask = 20
	maxContextFilesTotal   = 8 << 20 // 8 MiB per task, decoded
)

// validateContextFiles normalises and validates the submitted context files.
// It returns the decoded total size per entry (for the response) alongside
// the normalised wire shape stored in the DB. A nil/empty input yields nil
// slices so the column stays NULL.
func validateContextFiles(files []protocol.TaskContextFile) ([]protocol.TaskContextFile, []taskContextFileView, error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	if len(files) > maxContextFilesPerTask {
		return nil, nil, fmt.Errorf("too many context_files: %d (max %d)", len(files), maxContextFilesPerTask)
	}
	out := make([]protocol.TaskContextFile, 0, len(files))
	views := make([]taskContextFileView, 0, len(files))
	total := 0
	seen := make(map[string]struct{}, len(files))
	for i, f := range files {
		p := path.Clean(strings.TrimSpace(f.Path))
		switch {
		case p == "" || p == ".":
			return nil, nil, fmt.Errorf("context_files[%d].path is required", i)
		case strings.HasPrefix(p, "/"):
			return nil, nil, fmt.Errorf("context_files[%d].path must be relative, got %q", i, f.Path)
		case p == ".." || strings.HasPrefix(p, "../"):
			return nil, nil, fmt.Errorf("context_files[%d].path must not escape the context directory, got %q", i, f.Path)
		}
		if _, dup := seen[p]; dup {
			return nil, nil, fmt.Errorf("context_files[%d].path %q is duplicated", i, p)
		}
		seen[p] = struct{}{}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return nil, nil, fmt.Errorf("context_files[%d].content_base64 is not valid base64: %v", i, err)
		}
		if len(raw) == 0 {
			return nil, nil, fmt.Errorf("context_files[%d] (%s) is empty", i, p)
		}
		if len(raw) > maxContextFileBytes {
			return nil, nil, fmt.Errorf("context_files[%d] (%s) is %d bytes, max %d", i, p, len(raw), maxContextFileBytes)
		}
		total += len(raw)
		if total > maxContextFilesTotal {
			return nil, nil, fmt.Errorf("context_files total %d bytes exceeds %d", total, maxContextFilesTotal)
		}
		out = append(out, protocol.TaskContextFile{Path: p, ContentBase64: f.ContentBase64})
		views = append(views, taskContextFileView{Path: p, Size: len(raw)})
	}
	return out, views, nil
}

// encodeContextFiles renders the stored JSONB shape; nil when there are no
// files so the column stays NULL rather than "null".
// nonNilJSONB turns a nil slice into a JSON "[]" so NOT NULL jsonb columns
// never receive SQL NULL (the issue table's context_files is NOT NULL).
func nonNilJSONB(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte("[]")
	}
	return raw
}

func encodeContextFiles(files []protocol.TaskContextFile) []byte {
	if len(files) == 0 {
		return nil
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return nil
	}
	return raw
}

// decodeContextFiles parses the stored JSONB shape defensively; a malformed
// column never fails a task, it just yields no files.
func decodeContextFiles(raw []byte) []protocol.TaskContextFile {
	if len(raw) == 0 {
		return nil
	}
	var files []protocol.TaskContextFile
	if err := json.Unmarshal(raw, &files); err != nil {
		return nil
	}
	return files
}
