package daemon

import (
	"testing"

	"nontica/internal/protocol"
)

// Unit tests for the session / extension path helpers in daemon.go. They used
// to live in issue_tool_extension_test.go, which went away with the per-task
// extension renderer; the helpers themselves are still the run's contract.

func TestSessionPathFor(t *testing.T) {
	plain := protocol.ClaimedTask{ID: "t-1"}
	if got := sessionPathFor("/home/u", plain); got != "/home/u/.nontica/pi-sessions/t-1.jsonl" {
		t.Fatalf("plain task session path = %q", got)
	}
	turn := protocol.ClaimedTask{ID: "t-2", ConversationID: "c-9"}
	if got := sessionPathFor("/home/u", turn); got != "/home/u/.nontica/pi-sessions/conversation-c-9.jsonl" {
		t.Fatalf("conversation turn session path = %q", got)
	}
	// Issue run resumes the server-recorded file (file NAME only, relative to
	// ~/.nontica/pi-sessions) and beats the conversation file.
	issue := protocol.ClaimedTask{ID: "t-3", ConversationID: "c-9", IssueID: "is-5", IssueSessionPath: "issue-is-5-ag-1-t-2.jsonl"}
	if got := sessionPathFor("/home/u", issue); got != "/home/u/.nontica/pi-sessions/issue-is-5-ag-1-t-2.jsonl" {
		t.Fatalf("issue run session path = %q", got)
	}
	firstRun := protocol.ClaimedTask{ID: "t-4", IssueID: "is-5"}
	if got := sessionPathFor("/home/u", firstRun); got != "/home/u/.nontica/pi-sessions/t-4.jsonl" {
		t.Fatalf("first issue run session path = %q", got)
	}
}

func TestIssueDegradeSessionPath(t *testing.T) {
	task := protocol.ClaimedTask{ID: "task-7", IssueID: "is-3", AgentID: "ag-2"}
	got := issueDegradeSessionPath("/home/u", task)
	want := "/home/u/.nontica/pi-sessions/issue-is-3-ag-2-task-7.jsonl"
	if got != want {
		t.Fatalf("degrade path = %q, want %q", got, want)
	}
}

func TestExtensionPaths(t *testing.T) {
	if got := extensionPaths(""); got != nil {
		t.Fatalf("empty list = %#v, want nil", got)
	}
	if got := extensionPaths(" ", "/tmp/a.js", ""); len(got) != 1 || got[0] != "/tmp/a.js" {
		t.Fatalf("extensionPaths = %#v", got)
	}
}
