package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// issueToolNodeHarness runs the generated extension in node with a mock
// fetch and a mock pi.registerTool, so the JS the model will actually call
// is exercised rather than only string-matched. The script receives the
// registered tools as `tools` and every fetch as `calls`; it must print
// exactly one JSON array on stdout. Skipped when node is not installed (the
// daemon never needs it; pi does).
func issueToolNodeHarness(t *testing.T, cfg IssueToolConfig, script string) []toolRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	ext := filepath.Join(dir, "nontica-issue-tools.js")
	if writeErr := os.WriteFile(ext, []byte(issueToolExtensionBody(cfg)), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	const prelude = `
const calls = [];
globalThis.fetch = async (url, init) => {
	calls.push({ url, method: init.method, body: init.body ? JSON.parse(init.body) : null });
	return globalThis.__respond(url, init);
};
const tools = {};
const pi = { registerTool(t) { tools[t.name] = t; } };
// pi loads an extension as an ESM module and calls its default export with
// the pi object; the import alone registers nothing.
const mod = await import(process.argv[2]);
await mod.default(pi);
`
	harness := filepath.Join(dir, "harness.mjs")
	if writeErr := os.WriteFile(harness, []byte(prelude+script), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	out, err := exec.Command(node, harness, ext).CombinedOutput()
	if err != nil {
		t.Fatalf("node harness: %v\n%s", err, out)
	}
	var runs []toolRun
	if err := json.Unmarshal(out, &runs); err != nil {
		t.Fatalf("harness output is not a JSON array of runs:\n%s\n%s", out, err)
	}
	return runs
}

type toolRun struct {
	Name    string `json:"name"`
	IsError bool   `json:"isError"`
	Text    string `json:"text"`
	Calls   []struct {
		URL    string         `json:"url"`
		Method string         `json:"method"`
		Body   map[string]any `json:"body"`
	} `json:"calls"`
}

// TestIssueToolProjectToolsRuntime pins the runtime behaviour the source
// assertions cannot: which HTTP method / path each tool hits, that
// update_project forwards only the fields the model passed (and treats
// instruction ” as a real value), that an empty update is refused before the
// network, that delete_project builds its success text from the request when
// the server answers 204, and that a missing / undefined input yields the
// documented error text rather than a JS TypeError. Requires node.
func TestIssueToolProjectToolsRuntime(t *testing.T) {
	cfg := IssueToolConfig{
		ServerURL:   "http://127.0.0.1:18080",
		Token:       "t",
		WorkspaceID: "ws-1",
		ProjectID:   "pr-1",
		ProjectRoot: "/work/repo",
		AgentID:     "ag-1",
	}
	const script = `
const runs = [];
const run = async (name, input) => {
	const r = await tools[name].execute('call', input);
	runs.push({ name, isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });

globalThis.__respond = ok({ projects: [
	{ id: 'pr-1', name: 'Alpha', root_path: '/work/alpha' },
	{ id: 'pr-2', name: 'Beta', root_path: '/work/beta' },
] });
await run('list_projects', {});
await run('list_projects', undefined);
globalThis.__respond = ok({ projects: [] });
await run('list_projects', {});

globalThis.__respond = ok({ id: 'pr-2', name: 'Beta2', root_path: '/work/beta', instruction: '' });
await run('update_project', { project_id: ' pr-2 ', name: 'Beta2' });
await run('update_project', { project_id: 'pr-2', instruction: '' });
await run('update_project', { project_id: 'pr-2', name: null, instruction: 'keep me' });
await run('update_project', { project_id: 'pr-2' });
await run('update_project', { project_id: 'pr-2', name: '   ' });
await run('update_project', { name: 'x' });
await run('update_project', undefined);
globalThis.__respond = () => new Response('project root_path already exists', { status: 409 });
await run('update_project', { project_id: 'pr-2', root_path: '/work/alpha' });

globalThis.__respond = () => new Response(null, { status: 204 });
await run('delete_project', { project_id: 'pr-2' });
globalThis.__respond = () => new Response('project has active tasks', { status: 409 });
await run('delete_project', { project_id: 'pr-2' });
await run('delete_project', {});
await run('delete_project', undefined);

console.log(JSON.stringify(runs));
`
	runs := issueToolNodeHarness(t, cfg, script)
	if len(runs) != 15 {
		t.Fatalf("runs = %d, want 15:\n%+v", len(runs), runs)
	}

	// list_projects
	for _, i := range []int{0, 1} {
		r := runs[i]
		if r.IsError || r.Text != "pr-1 — Alpha — /work/alpha (current)\npr-2 — Beta — /work/beta" {
			t.Fatalf("list_projects run %d = %+v", i, r)
		}
		if len(r.Calls) != 1 || r.Calls[0].Method != "GET" || r.Calls[0].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/projects" {
			t.Fatalf("list_projects run %d calls = %+v", i, r.Calls)
		}
	}
	if r := runs[2]; r.IsError || r.Text != "No projects in this workspace yet." {
		t.Fatalf("empty list_projects = %+v", r)
	}

	// update_project
	wantUpdate := []struct {
		err  bool
		text string
		body map[string]any // nil = must not reach the network
	}{
		{false, `Updated project pr-2 ("Beta2", root /work/beta).`, map[string]any{"name": "Beta2"}},
		{false, `Updated project pr-2 ("Beta2", root /work/beta); instruction cleared.`, map[string]any{"instruction": ""}},
		{false, `Updated project pr-2 ("Beta2", root /work/beta); instruction updated.`, map[string]any{"instruction": "keep me"}},
		{true, "nothing to update: pass name, root_path or instruction", nil},
		{true, "name must not be empty", nil},
		{true, "project_id is required", nil},
		{true, "project_id is required", nil},
		{true, "nontica server returned 409: project root_path already exists", map[string]any{"root_path": "/work/alpha"}},
	}
	for i, want := range wantUpdate {
		r := runs[3+i]
		if r.IsError != want.err || r.Text != want.text {
			t.Fatalf("update_project run %d = %+v, want isError=%v text=%q", i, r, want.err, want.text)
		}
		if want.body == nil {
			if len(r.Calls) != 0 {
				t.Fatalf("update_project run %d must not reach the network, calls = %+v", i, r.Calls)
			}
			continue
		}
		if len(r.Calls) != 1 || r.Calls[0].Method != "PATCH" || r.Calls[0].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/projects/pr-2" {
			t.Fatalf("update_project run %d calls = %+v", i, r.Calls)
		}
		if got := r.Calls[0].Body; !reflect.DeepEqual(got, want.body) {
			t.Fatalf("update_project run %d body = %#v, want exactly %v", i, got, want.body)
		}
	}

	// delete_project
	if r := runs[11]; r.IsError || r.Text != "Deleted project pr-2." || len(r.Calls) != 1 || r.Calls[0].Method != "DELETE" || r.Calls[0].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/projects/pr-2" || r.Calls[0].Body != nil {
		t.Fatalf("delete_project success = %+v", r)
	}
	if r := runs[12]; !r.IsError || !strings.Contains(r.Text, "project has active tasks") {
		t.Fatalf("delete_project 409 = %+v", r)
	}
	for _, i := range []int{13, 14} {
		if r := runs[i]; !r.IsError || r.Text != "project_id is required" || len(r.Calls) != 0 {
			t.Fatalf("delete_project run %d = %+v", i, r)
		}
	}
}

// TestIssueToolCreateIssueRuntime pins create_issue in the real JS: it
// POSTs to the issue collection with the run's project pinned, the issuing
// agent as the new issue's default agent (12-04-create-issue-inherit-
// conversation-agent: without it the issue fell back to the project /
// workspace agent), and the source trailer naming where it was born — the
// conversation for a chat turn, the task for an issue run. A server error is
// relayed as an isError result.
func TestIssueToolCreateIssueRuntime(t *testing.T) {
	chat := IssueToolConfig{
		ServerURL:      "http://127.0.0.1:18080",
		Token:          "t",
		WorkspaceID:    "ws-1",
		ProjectID:      "pr-1",
		ProjectRoot:    "/work/repo",
		ConversationID: "cv-1",
		AgentID:        "ag-1",
	}
	const script = `
const runs = [];
const run = async (name, input) => {
	const r = await tools[name].execute('call', input);
	runs.push({ name, isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body, status) => () => new Response(JSON.stringify(body), { status: status || 200 });

globalThis.__respond = ok({ id: 'is-9' }, 201);
await run('create_issue', { title: ' Ship it ', description: 'Do the thing.' });
globalThis.__respond = () => new Response('title is required', { status: 400 });
await run('create_issue', { description: 'no title' });

console.log(JSON.stringify(runs));
`
	runs := issueToolNodeHarness(t, chat, script)
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2:\n%+v", len(runs), runs)
	}

	// run 0: chat turn — project pinned, conversation agent inherited, trailer
	// names the conversation.
	r := runs[0]
	if r.IsError || r.Text != "Created issue is-9 (project pr-1). See it in the Issues page." {
		t.Fatalf("create_issue result = %+v", r)
	}
	if len(r.Calls) != 1 || r.Calls[0].Method != "POST" || r.Calls[0].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/issues" {
		t.Fatalf("create_issue must POST the issue collection, got %+v", r.Calls)
	}
	wantBody := map[string]any{
		"project_id":       "pr-1",
		"default_agent_id": "ag-1",
		"title":            "Ship it",
		"description":      "Do the thing.\n\n来源：对话 cv-1",
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("create_issue body = %#v, want exactly %v", got, wantBody)
	}

	// run 1: the server's own message is surfaced, marked as a tool error.
	if r := runs[1]; !r.IsError || r.Text != "nontica server returned 400: title is required" || len(r.Calls) != 1 {
		t.Fatalf("create_issue 400 = %+v", r)
	}

	// An issue run files the issue on its own agent too; only the trailer
	// differs (the task id instead of the conversation id).
	issueRun := chat
	issueRun.ConversationID = ""
	issueRun.IssueID = "is-3"
	issueRun.TaskID = "task-7"
	issueRun.AgentID = "ag-2"
	runs = issueToolNodeHarness(t, issueRun, script)
	r = runs[0]
	if r.IsError || len(r.Calls) != 1 {
		t.Fatalf("issue-run create_issue = %+v", r)
	}
	wantBody["default_agent_id"] = "ag-2"
	wantBody["description"] = "Do the thing.\n\n来源：run task-7"
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("issue-run create_issue body = %#v, want exactly %v", got, wantBody)
	}
}

// TestIssueToolRunIssueCommentsRuntime pins the 12-03 comment-dispatch
// behaviour in the real JS: run_issue POSTs a comment (the /runs route is
// gone server-side), relays the response's dispatch field in the result
// text, refuses to run itself, and strips both create_issue trailer forms
// before composing the default prompt.
func TestIssueToolRunIssueCommentsRuntime(t *testing.T) {
	cfg := IssueToolConfig{
		ServerURL:      "http://127.0.0.1:18080",
		Token:          "t",
		WorkspaceID:    "ws-1",
		ProjectID:      "pr-1",
		ProjectRoot:    "/work/repo",
		ConversationID: "cv-1",
		IssueID:        "is-mine",
		TaskID:         "task-7",
		AgentID:        "ag-2",
	}
	const script = `
const runs = [];
const run = async (name, input) => {
	const r = await tools[name].execute('call', input);
	runs.push({ name, isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });

// Default prompt: issue description with a conversation trailer is stripped.
globalThis.__respond = ok({ id: 'is-5', title: 'Fix login', description: 'Steps to repro.\n\n来源：对话 cv-9' });
await run('run_issue', { issue_id: ' is-5 ' });

// A run-form trailer (来源：run …) is stripped just the same.
globalThis.__respond = ok({ id: 'is-6', title: 'Fix cache', description: 'Details.\n\n来源：run task-1', dispatch: 'queued' });
await run('run_issue', { issue_id: 'is-6' });

// dispatch=none → comment wording; queued/steered → run wording.
globalThis.__respond = ok({ id: 'is-7', title: 'T', description: '', dispatch: 'none' });
await run('run_issue', { issue_id: 'is-7', prompt: 'just do it' });
globalThis.__respond = ok({ id: 'is-7', title: 'T', description: '', dispatch: 'steered' });
await run('run_issue', { issue_id: 'is-7', prompt: 'steer this' });

// Self-reference guard fires before any fetch.
globalThis.__respond = () => { throw new Error('must not be called'); };
await run('run_issue', { issue_id: 'is-mine' });

console.log(JSON.stringify(runs));
`
	runs := issueToolNodeHarness(t, cfg, script)
	if len(runs) != 5 {
		t.Fatalf("runs = %d, want 5:\n%+v", len(runs), runs)
	}

	base := "http://127.0.0.1:18080/api/workspaces/ws-1/issues/"
	// run 0: default prompt, trailer stripped, comment posted with agent_id.
	r := runs[0]
	if r.IsError {
		t.Fatalf("run_issue default-prompt run errored: %+v", r)
	}
	if len(r.Calls) != 2 || r.Calls[0].Method != "GET" || r.Calls[0].URL != base+"is-5" {
		t.Fatalf("run 0 calls = %+v", r.Calls)
	}
	post := r.Calls[1]
	if post.Method != "POST" || post.URL != base+"is-5/comments" {
		t.Fatalf("run 0 must POST the comments route, got %+v", post)
	}
	wantPrompt := "Run issue is-5: Fix login\n\nSteps to repro."
	if post.Body["body"] != wantPrompt {
		t.Fatalf("comment body = %#v, want %q", post.Body["body"], wantPrompt)
	}
	if post.Body["agent_id"] != "ag-2" {
		t.Fatalf("comment agent_id = %#v, want ag-2", post.Body["agent_id"])
	}

	// run 1: run-form trailer stripped.
	r = runs[1]
	if r.IsError {
		t.Fatalf("run-form trailer run errored: %+v", r)
	}
	if len(r.Calls) != 2 {
		t.Fatalf("run 1 calls = %+v, want GET + POST", r.Calls)
	}
	post = r.Calls[1]
	wantPrompt = "Run issue is-6: Fix cache\n\nDetails."
	if post.Body["body"] != wantPrompt {
		t.Fatalf("run-form trailer not stripped: %#v, want %q", post.Body["body"], wantPrompt)
	}

	// runs 2–3: dispatch wording.
	r2 := runs[2]
	if r2.IsError || r2.Text != "Comment left on issue is-7" || len(r2.Calls) != 2 || r2.Calls[1].URL != base+"is-7/comments" || r2.Calls[1].Body["body"] != "just do it" {
		t.Fatalf("dispatch=none run = %+v", r2)
	}
	if r := runs[3]; r.IsError || r.Text != "Run steered on issue is-7" {
		t.Fatalf("dispatch=steered run = %+v", r)
	}

	// run 4: self-reference refused, no network.
	if r := runs[4]; !r.IsError || r.Text != "this run belongs to that issue; reply in your final message instead" || len(r.Calls) != 0 {
		t.Fatalf("self-reference run = %+v", r)
	}
}
