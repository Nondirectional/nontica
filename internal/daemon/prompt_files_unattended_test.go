package daemon

import (
	"log/slog"
	"os"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

// TestTaskBriefUnattendedForAutoSource pins AC8: a run whose task carries
// source=auto gets the unattended paragraph appended to its brief; human runs
// (api/cli) and conversation runs never do. The wording contract is asserted
// on the keywords the acceptance criteria call out.
func TestTaskBriefUnattendedForAutoSource(t *testing.T) {
	autoTask := protocol.ClaimedTask{ID: "auto-1", Source: "auto", Prompt: "polish the docs"}

	files, err := writePromptFiles(slog.Default(), autoTask, briefOptions{unattended: true})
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
	text := string(brief)
	if !strings.Contains(text, taskBriefHeader) {
		t.Fatalf("brief missing header:\n%s", text)
	}
	for _, keyword := range []string{"unattended", "no human", "do not stop"} {
		if !strings.Contains(text, keyword) {
			t.Fatalf("unattended brief missing %q:\n%s", keyword, text)
		}
	}
	if !strings.Contains(text, "polish the docs") {
		t.Fatalf("brief missing the prompt:\n%s", text)
	}
	// The paragraph must live in the preamble, before the task body.
	if idx := strings.Index(text, taskBriefUnattended); idx >= 0 && idx >= strings.Index(text, "## Task") {
		t.Fatalf("unattended paragraph must precede the task section")
	}
	removePromptFiles(slog.Default(), files)
}

// TestTaskBriefHumanSourcesNeverUnattended pins the negative: api/cli and
// conversation tasks must not carry the unattended paragraph, no matter what
// the daemon's source field says about other tasks.
func TestTaskBriefHumanSourcesNeverUnattended(t *testing.T) {
	for _, tt := range []struct {
		name string
		task protocol.ClaimedTask
		opts briefOptions
	}{
		{"api scheduled", protocol.ClaimedTask{ID: "t-api", Source: "api", Prompt: "x"}, briefOptions{unattended: false}},
		{"cli scheduled", protocol.ClaimedTask{ID: "t-cli", Source: "cli", Prompt: "x"}, briefOptions{}},
		{"conversation", protocol.ClaimedTask{ID: "t-conv", ConversationID: "c-1", Prompt: "x"}, briefOptions{conversation: true, unattended: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files, err := writePromptFiles(slog.Default(), tt.task, tt.opts)
			if err != nil {
				t.Fatalf("writePromptFiles: %v", err)
			}
			brief, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(brief), taskBriefUnattended) {
				t.Fatalf("brief must not contain the unattended paragraph:\n%s", brief)
			}
			removePromptFiles(slog.Default(), files)
		})
	}
}
