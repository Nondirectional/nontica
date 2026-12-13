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

	files, err := writePromptFiles(slog.Default(), task, briefOptions{}, nil)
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

	files, err := writePromptFiles(slog.Default(), task, briefOptions{}, nil)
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

// Since 11-29-workspace-project: the project instruction is a third
// --append-system-prompt file placed after the agent instruction (pi
// concatenates them in argv order, so the later, more specific text wins).
func TestWritePromptFilesProjectInstructionAfterAgent(t *testing.T) {
	task := protocol.ClaimedTask{
		ID:                 "task-3",
		Prompt:             "ship it",
		AgentInstruction:   "agent rules",
		ProjectInstruction: "project rules",
	}
	files, err := writePromptFiles(slog.Default(), task, briefOptions{}, nil)
	if err != nil {
		t.Fatalf("writePromptFiles: %v", err)
	}
	defer removePromptFiles(slog.Default(), files)
	want := []string{"brief.md", "agent-instruction.md", "project-instruction.md"}
	if len(files) != len(want) {
		t.Fatalf("got %d files, want %d: %v", len(files), len(want), files)
	}
	for i, base := range want {
		if filepath.Base(files[i]) != base {
			t.Fatalf("files[%d] = %s, want %s (order is the concatenation order)", i, files[i], base)
		}
	}
	agent, _ := os.ReadFile(files[1])
	project, _ := os.ReadFile(files[2])
	if string(agent) != "agent rules" || string(project) != "project rules" {
		t.Fatalf("agent=%q project=%q", agent, project)
	}

	// Project-only (no agent instruction) is still appended after the brief.
	files, err = writePromptFiles(slog.Default(), protocol.ClaimedTask{Prompt: "p", ProjectInstruction: "only project"}, briefOptions{}, nil)
	if err != nil {
		t.Fatalf("writePromptFiles(project only): %v", err)
	}
	defer removePromptFiles(slog.Default(), files)
	if len(files) != 2 || filepath.Base(files[1]) != "project-instruction.md" {
		t.Fatalf("project-only: got %v, want [brief.md project-instruction.md]", files)
	}
}

func TestWritePromptFilesConversationBrief(t *testing.T) {
	task := protocol.ClaimedTask{ID: "turn-1", Prompt: "这个模块是做什么的", ConversationID: "conv-1"}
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
		"tools":    {conversation: true, issueTools: true},
		"no tools": {conversation: true},
	} {
		brief := read(opts)
		if !strings.HasPrefix(brief, conversationBriefPrefix) {
			t.Fatalf("[%s] conversation brief must start with the conversation prefix:\n%s", name, brief)
		}
		if strings.Contains(brief, taskBriefHeader) {
			t.Fatalf("[%s] conversation brief must not carry the scheduled-task preamble:\n%s", name, brief)
		}
		if !strings.Contains(brief, "## Task\n\n"+task.Prompt) {
			t.Fatalf("[%s] brief missing the prompt:\n%s", name, brief)
		}
		hasTools := strings.Contains(brief, conversationBriefTools)
		hasNoTools := strings.Contains(brief, conversationBriefNoTools)
		if opts.issueTools && (!hasTools || hasNoTools) {
			t.Fatalf("[%s] brief must mention the tools and not the no-tools notice:\n%s", name, brief)
		}
		if !opts.issueTools && (hasTools || !hasNoTools) {
			t.Fatalf("[%s] brief must carry the no-tools notice and not the tools line:\n%s", name, brief)
		}
	}
}

// TestWritePromptFilesProjectlessBrief pins R4: the turn of a project-less
// conversation is told it runs in the workspace directory and gets every tool
// except nontica_create_issue (an issue needs a project); the project tools are
// advertised in both variants.
func TestWritePromptFilesProjectlessBrief(t *testing.T) {
	task := protocol.ClaimedTask{ID: "turn-1", Prompt: "帮我建个项目", ConversationID: "conv-1"}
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
		"tools":    {conversation: true, issueTools: true, projectless: true},
		"no tools": {conversation: true, projectless: true},
	} {
		brief := read(opts)
		if !strings.Contains(brief, conversationBriefProjectless) {
			t.Fatalf("[%s] brief must carry the project-less paragraph:\n%s", name, brief)
		}
		if strings.Contains(brief, conversationBriefTools) || strings.Contains(brief, "nontica_create_issue") {
			t.Fatalf("[%s] project-less brief must not advertise nontica_create_issue:\n%s", name, brief)
		}
		hasTools := strings.Contains(brief, conversationBriefProjectlessTools)
		hasNoTools := strings.Contains(brief, conversationBriefNoTools)
		if opts.issueTools && (!hasTools || hasNoTools) {
			t.Fatalf("[%s] brief must mention the project tools and not the no-tools notice:\n%s", name, brief)
		}
		if !opts.issueTools && (hasTools || !hasNoTools) {
			t.Fatalf("[%s] brief must carry the no-tools notice and not the tools line:\n%s", name, brief)
		}
	}
}

// TestConversationBriefMentionsProjectTools pins R5: both tool lines name the
// project tools, and the no-tools notice covers them too.
func TestConversationBriefMentionsProjectTools(t *testing.T) {
	for name, brief := range map[string]string{
		"tools":       conversationBriefTools,
		"projectless": conversationBriefProjectlessTools,
	} {
		for _, want := range []string{
			"nontica_api", "list_projects", "update_project", "delete_project",
			"create_agent", "list_agents", "update_agent", "delete_agent",
			"list_issues", "update_issue", "get_task",
			"确认", "不可恢复",
		} {
			if !strings.Contains(brief, want) {
				t.Fatalf("%s brief lacks %q", name, want)
			}
		}
	}
	if !strings.Contains(conversationBriefNoTools, "修改 / 删除项目") {
		t.Fatalf("no-tools notice must name project changes:\n%s", conversationBriefNoTools)
	}
}
