package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadContextFiles(t *testing.T) {
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cwd, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "notes.md"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "docs", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("out"), 0o644); err != nil {
		t.Fatal(err)
	}

	files, err := readContextFiles(cwd, []string{"notes.md", "docs/a.txt", outside})
	if err != nil {
		t.Fatalf("readContextFiles: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %d, want 3", len(files))
	}
	if files[0]["path"] != "notes.md" || files[1]["path"] != "docs/a.txt" {
		t.Fatalf("paths = %v / %v, want notes.md / docs/a.txt", files[0]["path"], files[1]["path"])
	}
	if files[2]["path"] != "outside.txt" {
		t.Fatalf("outside path = %q, want base name outside.txt", files[2]["path"])
	}
	if decoded, _ := base64.StdEncoding.DecodeString(files[0]["content_base64"]); string(decoded) != "notes" {
		t.Fatalf("content = %q", decoded)
	}

	for _, p := range []string{"missing.txt", "docs", "  "} {
		if _, err := readContextFiles(cwd, []string{p}); err == nil {
			t.Fatalf("path %q: expected error", p)
		}
	}
	if _, err := readContextFiles(cwd, []string{"notes.md", "missing.txt"}); err == nil || !strings.Contains(err.Error(), "missing.txt") {
		t.Fatalf("second path missing: err = %v", err)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[int]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 1 << 20: "1.0 MiB"}
	for n, want := range cases {
		if got := humanBytes(n); got != want {
			t.Fatalf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
