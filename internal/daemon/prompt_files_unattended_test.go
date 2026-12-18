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

	files, err := writePromptFiles(slog.Default(), autoTask, briefOptions{unattended: true}, nil)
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
			files, err := writePromptFiles(slog.Default(), tt.task, tt.opts, nil)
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

// TestIssueBriefNeverScheduledHeader pins the issue-run brief shape
// (12-03-issue-as-thread §5): an issue run is a turn on the issue's thread,
// so it gets the conversation prefix + the tools/no-tools wording and NEVER
// the scheduled-task preamble; an auto-sourced issue run (idle auto-run on
// the issue) also carries the unattended paragraph.
func TestIssueBriefNeverScheduledHeader(t *testing.T) {
	task := protocol.ClaimedTask{ID: "run-1", Prompt: "修复这个 bug", IssueID: "is-9"}
	read := func(opts briefOptions) string {
		files, err := writePromptFiles(slog.Default(), task, opts, nil)
		if err != nil {
			t.Fatalf("writePromptFiles: %v", err)
		}
		defer removePromptFiles(slog.Default(), files)
		brief, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		return string(brief)
	}

	for name, opts := range map[string]briefOptions{
		"tools":            {issue: true, issueTools: true},
		"no tools":         {issue: true},
		"auto tools":       {issue: true, issueTools: true, unattended: true},
		"auto no tools":    {issue: true, unattended: true},
		"conv+issue tools": {conversation: true, issue: true, issueTools: true},
	} {
		brief := read(opts)
		if !strings.HasPrefix(brief, conversationBriefPrefix) {
			t.Fatalf("[%s] issue brief must start with the conversation prefix:\n%s", name, brief)
		}
		if strings.Contains(brief, taskBriefHeader) {
			t.Fatalf("[%s] issue brief must not carry the scheduled-task preamble:\n%s", name, brief)
		}
		if strings.Contains(brief, conversationBriefProjectless) {
			t.Fatalf("[%s] issue brief must not carry the project-less paragraph (an issue always has a project):\n%s", name, brief)
		}
		hasTools := strings.Contains(brief, conversationBriefTools)
		if opts.unattended && !opts.conversation {
			hasTools = strings.Contains(brief, conversationBriefReadOnly) && !strings.Contains(brief, "nontica_run_issue")
		}
		hasNoTools := strings.Contains(brief, conversationBriefNoTools)
		if opts.issueTools && (!hasTools || hasNoTools) {
			t.Fatalf("[%s] brief must mention the tools and not the no-tools notice:\n%s", name, brief)
		}
		if !opts.issueTools && (hasTools || !hasNoTools) {
			t.Fatalf("[%s] brief must carry the no-tools notice and not the tools line:\n%s", name, brief)
		}
		if opts.unattended && !strings.Contains(brief, taskBriefUnattended) {
			t.Fatalf("[%s] auto issue brief must carry the unattended paragraph:\n%s", name, brief)
		}
		if !opts.unattended && strings.Contains(brief, taskBriefUnattended) {
			t.Fatalf("[%s] human issue brief must not carry the unattended paragraph:\n%s", name, brief)
		}
	}
}

func TestCodexAutoBriefLimitsDelegation(t *testing.T) {
	task := protocol.ClaimedTask{Provider: protocol.ProviderCodex, IssueID: "target", Source: "auto"}
	opts := briefOptions{issue: true, issueTools: true, unattended: true}
	brief := taskBrief(task, opts)
	for _, want := range []string{"nontica_api", "nontica_run_issue", "闲时预算", "同项目", "同默认 Agent", "工作区可写沙箱", taskBriefUnattended} {
		if !strings.Contains(brief, want) {
			t.Fatalf("missing %q in %q", want, brief)
		}
	}
	if strings.Contains(brief, "nontica_create_issue") {
		t.Fatal("automatic brief offered issue creation")
	}
	opts.issueTools = false
	if strings.Contains(taskBrief(task, opts), "nontica_run_issue") {
		t.Fatal("automatic brief offered unavailable delegation")
	}
}
