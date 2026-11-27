package daemon

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

func TestWritePromptFilesWithoutInstruction(t *testing.T) {
	task := protocol.ClaimedTask{ID: "task-1", Prompt: "write a haiku"}

	files, err := writePromptFiles(slog.Default(), task)
	if err != nil {
		t.Fatalf("writePromptFiles: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1 (brief only): %v", len(files), files)
	}

	brief, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(brief), taskBriefHeader) {
		t.Fatalf("brief missing header:\n%s", brief)
	}
	if !strings.Contains(string(brief), "write a haiku") {
		t.Fatalf("brief missing the prompt:\n%s", brief)
	}
	info, err := os.Stat(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("brief perm = %o, want 600", perm)
	}

	dir := filepath.Dir(files[0])
	removePromptFiles(slog.Default(), files)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("prompt dir %s still exists after removePromptFiles: %v", dir, err)
	}
}

func TestWritePromptFilesWithInstruction(t *testing.T) {
	task := protocol.ClaimedTask{
		ID:               "task-2",
		Prompt:           "refactor the parser",
		AgentInstruction: "Always answer in Chinese.",
	}

	files, err := writePromptFiles(slog.Default(), task)
	if err != nil {
		t.Fatalf("writePromptFiles: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2 (brief + instruction): %v", len(files), files)
	}
	if filepath.Base(files[0]) != "brief.md" || filepath.Base(files[1]) != "agent-instruction.md" {
		t.Fatalf("unexpected file names: %v", files)
	}

	instruction, err := os.ReadFile(files[1])
	if err != nil {
		t.Fatal(err)
	}
	if string(instruction) != "Always answer in Chinese." {
		t.Fatalf("instruction file = %q, want the verbatim agent instruction", instruction)
	}
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s perm = %o, want 600", f, perm)
		}
	}

	dir := filepath.Dir(files[0])
	if filepath.Dir(files[1]) != dir {
		t.Fatalf("files live in different dirs: %v", files)
	}
	removePromptFiles(slog.Default(), files)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("prompt dir %s still exists after removePromptFiles: %v", dir, err)
	}
}

func TestRemovePromptFilesNoop(t *testing.T) {
	removePromptFiles(slog.Default(), nil) // must not panic
}
