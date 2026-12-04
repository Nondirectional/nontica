package daemon

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestWriteIssueToolExtension(t *testing.T) {
	path, err := writeIssueToolExtension(testLogger(), IssueToolConfig{
		ServerURL:      "http://127.0.0.1:18080/",
		Token:          "secret\"token",
		WorkspaceID:    "ws-1",
		ProjectID:      "pr-1",
		ProjectRoot:    "/work/repo \"quoted\"",
		ConversationID: "cv-1",
		AgentID:        "ag-1",
	})
	if err != nil {
		t.Fatalf("writeIssueToolExtension: %v", err)
	}
	t.Cleanup(func() { removeIssueToolExtension(testLogger(), path) })

	if !strings.HasPrefix(filepath.Dir(path), os.TempDir()) {
		t.Fatalf("extension written outside the temp dir: %s", path)
	}
	if filepath.Base(path) != "nontica-issue-tools.js" {
		t.Fatalf("file name = %s", filepath.Base(path))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("perm = %o, want 600", perm)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(body)
	// Config constants are JSON-escaped strings: a quote in a value must not
	// break out of the module.
	for _, want := range []string{
		`const server = "http://127.0.0.1:18080";`,
		`const token = "secret\"token";`,
		`const workspaceId = "ws-1";`,
		`const projectId = "pr-1";`,
		`const projectRoot = "/work/repo \"quoted\"";`,
		`const conversationId = "cv-1";`,
		`const currentIssueId = "";`,
		`const currentTaskId = "";`,
		`const agentId = "ag-1";`,
		`pi.registerTool({`,
		`name: 'create_issue',`,
		`name: 'run_issue',`,
		`name: 'create_project',`,
		`name: 'list_projects',`,
		`name: 'update_project',`,
		`name: 'delete_project',`,
		`project_id: projectId,`,
		`default_agent_id: agentId,`,
		`'/api/workspaces/' + workspaceId + '/projects',`,
		`'/api/workspaces/' + workspaceId + '/projects/' + id,`,
		`method: 'GET' });`,
		`method: 'PATCH',`,
		`method: 'DELETE' });`,
		`'project_id is required'`,
		`nothing to update: pass name, root_path or instruction`,
		`if (Object.keys(body).length === 0) {`,
		`No projects in this workspace yet.`,
		`return 'Deleted project ' + id + '.';`,
		`signal: AbortSignal.timeout(requestTimeoutMs),`,
		`prompt: { type: 'string'`,
		`来源：对话 `,
		`来源：run `,
		// run_issue leaves a comment (12-03-issue-as-thread) instead of POSTing
		// the removed /runs route; the response's dispatch field decides the
		// wording.
		`/issues/' + issueId + '/comments`,
		`body: JSON.stringify({ body: prompt, agent_id: agentId }),`,
		`const dispatch = String((res && res.dispatch) || 'none');`,
		`'Comment left on issue ' + issueId`,
		`'Run ' + dispatch + ' on issue ' + issueId`,
		// Self-reference guard: run_issue on the issue this run serves is
		// refused, with a pointer back to the final report.
		`if (issueId === currentIssueId) {`,
		`this run belongs to that issue; reply in your final message instead`,
		// The trailer strip must cover both create_issue trailer forms (对话 / run).
		`rawDescription.indexOf('\n\n来源：')`,
		// The desktop app has no hash routing: tool results must not point at
		// URLs that go nowhere.
		`See it in the Issues page.`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("extension missing %q:\n%s", want, src)
		}
	}
	// create_issue inherits the issuing agent (12-04-create-issue-inherit-
	// conversation-agent). Checked on the createIssue function alone: the
	// same `default_agent_id: agentId` line also lives in createProject and
	// would satisfy a whole-source Contains.
	_, createIssueSrc, ok := strings.Cut(src, "async function createIssue(input) {")
	if !ok {
		t.Fatalf("extension lacks createIssue:\n%s", src)
	}
	createIssueSrc, _, ok = strings.Cut(createIssueSrc, "\nasync function ")
	if !ok {
		t.Fatalf("createIssue is not followed by another tool function:\n%s", src)
	}
	for _, want := range []string{`project_id: projectId,`, `default_agent_id: agentId,`} {
		if !strings.Contains(createIssueSrc, want) {
			t.Fatalf("createIssue body missing %q:\n%s", want, createIssueSrc)
		}
	}
	if strings.Contains(src, "/#/") {
		t.Fatalf("extension must not emit hash-route links:\n%s", src)
	}
	if strings.Count(src, "export default function (pi) {") != 1 {
		t.Fatalf("extension must have exactly one default export:\n%s", src)
	}
	if !strings.HasSuffix(src, "}\n") {
		t.Fatalf("extension must close the factory function:\n%s", src)
	}
	// removeIssueToolExtension wipes the whole temp dir.
	removeIssueToolExtension(testLogger(), path)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("temp dir still exists after removeIssueToolExtension: %v", err)
	}
}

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

// TestIssueToolExtensionProjectless pins R4: a project-less conversation does
// not get create_issue — it needs a project_id the conversation does not have,
// so registering it would only produce 400s. The project tools (list / update
// / delete) take a project_id instead of relying on the conversation's, so
// they are registered either way.
func TestIssueToolExtensionProjectless(t *testing.T) {
	src := issueToolExtensionBody(IssueToolConfig{
		ServerURL:      "http://127.0.0.1:18080",
		Token:          "t",
		WorkspaceID:    "ws-1",
		ProjectID:      "",
		ProjectRoot:    "/home/u/.nontica/workspaces/ws-1",
		ConversationID: "cv-1",
		AgentID:        "ag-1",
	})
	for _, want := range []string{
		`name: 'run_issue',`,
		`name: 'create_project',`,
		`name: 'list_projects',`,
		`name: 'update_project',`,
		`name: 'delete_project',`,
		`const projectId = "";`,
		// run_issue must keep working for a project-less conversation: the
		// comments route and the self-reference guard do not need a project.
		`/issues/' + issueId + '/comments`,
		`if (issueId === currentIssueId) {`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("project-less extension lacks %s", want)
		}
	}
	if strings.Contains(src, `name: 'create_issue'`) {
		t.Fatal("project-less extension must not register create_issue")
	}
	// A project-bound conversation still gets all six.
	withProject := issueToolExtensionBody(IssueToolConfig{ProjectID: "pr-1"})
	for _, want := range []string{
		`name: 'create_issue',`,
		`name: 'run_issue',`,
		`name: 'create_project',`,
		`name: 'list_projects',`,
		`name: 'update_project',`,
		`name: 'delete_project',`,
	} {
		if !strings.Contains(withProject, want) {
			t.Fatalf("project-bound extension lacks %s", want)
		}
	}
}

// TestIssueToolExtensionIssueRun pins the issue-run-specific generation: the
// run's own identity drives run_issue's self-reference guard and
// create_issue's `来源：run <task>` trailer (a run that files an issue marks
// the birth place with its task id, not a conversation id).
func TestIssueToolExtensionIssueRun(t *testing.T) {
	src := issueToolExtensionBody(IssueToolConfig{
		ServerURL:   "http://127.0.0.1:18080",
		Token:       "t",
		WorkspaceID: "ws-1",
		ProjectID:   "pr-1",
		ProjectRoot: "/work/repo",
		IssueID:     "is-3",
		TaskID:      "task-7",
		AgentID:     "ag-2",
	})
	for _, want := range []string{
		`const currentIssueId = "is-3";`,
		`const currentTaskId = "task-7";`,
		`if (issueId === currentIssueId) {`,
		`'\n\n来源：run ' + currentTaskId`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("issue-run extension lacks %s:\n%s", want, src)
		}
	}
}
