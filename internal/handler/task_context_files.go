package handler

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"

	"nontica/internal/protocol"
)

// Limits for task-level context files (11-28-task-context-files). base64
// inflates by 4/3, so every cap is checked on the decoded size.
//
// Since 12-13-conversation-attachments one entry may be an image that the
// daemon also sends to the model as a multimodal block. Images get their own
// budget: chat screenshots are megabytes, so counting them against the 8 MiB
// "reference text" budget would make a single paste crowd out every document
// the user meant to attach.
const (
	maxContextFileBytes     = 1 << 20  // 1 MiB per plain file, decoded
	maxContextFilesPerTask  = 20       // plain files + images together
	maxContextFilesTotal    = 8 << 20  // 8 MiB per task over plain files only, decoded
	maxContextImageBytes    = 5 << 20  // 5 MiB per image, decoded
	maxContextImagesPerTask = 8        // images per task (a subset of the 20 above)
	maxContextImagesTotal   = 32 << 20 // 32 MiB per task over images only, decoded
)

// contextFileKinds are the accepted values of TaskContextFile.Kind. "" and
// "file" mean the same thing; the empty value is what old rows and plain
// attachments carry, so it is never normalised to "file" on the way in.
var contextFileKinds = map[string]bool{"": true, "file": true, "image": true}

// imageMimeByMagic maps http.DetectContentType output to the image types pi
// accepts as multimodal input. Only these four reach the model as images; a
// kind=image entry whose bytes sniff as anything else is rejected here and
// (defensively) downgraded to a plain file by the daemon.
var imageMimeByMagic = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

// sniffImageMime reports the image MIME type of raw bytes, or "" when the
// bytes are not one of the four whitelisted image types. Extension is never
// consulted: the client-declared path could be renamed and the declared kind
// is not proof of content. http.DetectContentType only needs the first 512
// bytes (it is the sniffing length the standard library documents).
func sniffImageMime(raw []byte) string {
	head := raw
	if len(head) > 512 {
		head = head[:512]
	}
	if mime := http.DetectContentType(head); imageMimeByMagic[mime] {
		return mime
	}
	return ""
}

// validateContextFiles normalises and validates the submitted context files.
// It returns the normalised wire shape stored in the DB alongside the
// response view (path + decoded size + kind; never content). A nil/empty
// input yields nil slices so the column stays NULL.
func validateContextFiles(files []protocol.TaskContextFile) ([]protocol.TaskContextFile, []taskContextFileView, error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	if len(files) > maxContextFilesPerTask {
		return nil, nil, fmt.Errorf("too many context_files: %d (max %d)", len(files), maxContextFilesPerTask)
	}
	out := make([]protocol.TaskContextFile, 0, len(files))
	views := make([]taskContextFileView, 0, len(files))
	totalFiles := 0
	totalImages := 0
	imageCount := 0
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
		if !contextFileKinds[f.Kind] {
			return nil, nil, fmt.Errorf("context_files[%d].kind %q is not supported", i, f.Kind)
		}
		raw, err := base64.StdEncoding.DecodeString(f.ContentBase64)
		if err != nil {
			return nil, nil, fmt.Errorf("context_files[%d].content_base64 is not valid base64: %v", i, err)
		}
		if len(raw) == 0 {
			return nil, nil, fmt.Errorf("context_files[%d] (%s) is empty", i, p)
		}
		if f.Kind == "image" {
			if len(raw) > maxContextImageBytes {
				return nil, nil, fmt.Errorf("context_files[%d] (%s) is %d bytes, max %d for an image", i, p, len(raw), maxContextImageBytes)
			}
			if mime := sniffImageMime(raw); mime == "" {
				return nil, nil, fmt.Errorf("context_files[%d] (%s) is declared as image but its content is %q",
					i, p, http.DetectContentType(firstBytes(raw, 512)))
			}
			imageCount++
			if imageCount > maxContextImagesPerTask {
				return nil, nil, fmt.Errorf("too many image context_files: %d (max %d)", imageCount, maxContextImagesPerTask)
			}
			totalImages += len(raw)
			if totalImages > maxContextImagesTotal {
				return nil, nil, fmt.Errorf("context_files image total %d bytes exceeds %d", totalImages, maxContextImagesTotal)
			}
		} else {
			if len(raw) > maxContextFileBytes {
				return nil, nil, fmt.Errorf("context_files[%d] (%s) is %d bytes, max %d", i, p, len(raw), maxContextFileBytes)
			}
			totalFiles += len(raw)
			if totalFiles > maxContextFilesTotal {
				return nil, nil, fmt.Errorf("context_files total %d bytes exceeds %d", totalFiles, maxContextFilesTotal)
			}
		}
		out = append(out, protocol.TaskContextFile{Path: p, ContentBase64: f.ContentBase64, Kind: f.Kind})
		views = append(views, taskContextFileView{Path: p, Size: len(raw), Kind: f.Kind})
	}
	return out, views, nil
}

// firstBytes returns at most n leading bytes of raw, for the error message
// that reports what a mislabelled image actually contains.
func firstBytes(raw []byte, n int) []byte {
	if len(raw) > n {
		return raw[:n]
	}
	return raw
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
