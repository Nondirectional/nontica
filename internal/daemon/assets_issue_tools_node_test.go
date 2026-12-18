package daemon

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// This frozen Pi extension is a compatibility fixture only. Production
// loads nontica-mcp.js and shares the Go implementation with Codex.
//
//go:embed testdata/legacy-issue-tools.js
var nonticaIssueToolsJS []byte

const (
	issueToolsAssetName = "nontica-issue-tools.js"
	mcpAssetName        = "nontica-mcp.js"
)

// toolRun is one tool call the harness script made: the result the model sees
// plus every HTTP request the module fired while producing it.
type toolRun struct {
	Name    string `json:"name"`
	IsError bool   `json:"isError"`
	Text    string `json:"text"`
	Calls   []struct {
		URL    string         `json:"url"`
		Method string         `json:"method"`
		Body   map[string]any `json:"body"`
		Auth   string         `json:"auth"`
	} `json:"calls"`
}

// assetsNodeOutput is what the harness prints on stdout.
type assetsNodeOutput struct {
	Tools   []string       `json:"tools"`
	Servers map[string]any `json:"servers"`
	Runs    []toolRun      `json:"runs"`
}

// assetsNodePrelude is prepended to every harness script. The script sees
// `tools` (registered issue tools, keyed by name), `servers` (registered MCP
// servers), `calls` (the fetch log, cleared per run with splice) and
// `__respond` (what the mocked server answers). It must finish by calling
// emit(runs).
const assetsNodePrelude = `
import { pathToFileURL } from 'node:url';
const calls = [];
globalThis.fetch = async (url, init) => {
	calls.push({
		url,
		method: init.method,
		body: init.body ? JSON.parse(init.body) : null,
		auth: (init.headers && init.headers.Authorization) || '',
	});
	return globalThis.__respond(url, init);
};
const tools = {};
const servers = {};
const pi = {
	registerTool(tool) { tools[tool.name] = tool; },
	registerMcpServer(name, config) { servers[name] = config; },
};
// pi loads an extension as an ESM module and calls its default export with the
// pi object; the import alone registers nothing.
const mod = await import(pathToFileURL(process.argv[2]).href);
await mod.default(pi);
const emit = (runs) => console.log(JSON.stringify({ tools: Object.keys(tools), servers, runs: runs || [] }));
`

// assetsNodeRun runs the extension named fileName with the given asset bytes
// and script under node and returns its combined output. The child environment
// is replaced rather than merged: only PATH is inherited, so the test neither
// reads the developer's real NONTICA_* values nor leaks its own.
func assetsNodeRun(t *testing.T, asset []byte, fileName string, env []string, script string) (string, error) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	// The assets are plain .js modules; this marker keeps them ESM on node
	// versions without module-syntax detection instead of relying on the
	// ambient one.
	if writeErr := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	ext := filepath.Join(dir, fileName)
	if writeErr := os.WriteFile(ext, asset, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	harness := filepath.Join(dir, "harness.mjs")
	if writeErr := os.WriteFile(harness, []byte(assetsNodePrelude+script), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	cmd := exec.Command(node, harness, ext)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// loadAssetsExtension runs the module and returns its registrations plus the
// runs the script made.
func loadAssetsExtension(t *testing.T, asset []byte, fileName string, env []string, script string) assetsNodeOutput {
	t.Helper()
	out, err := assetsNodeRun(t, asset, fileName, env, script)
	if err != nil {
		t.Fatalf("node harness: %v\n%s", err, out)
	}
	var parsed assetsNodeOutput
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("harness output is not the expected JSON:\n%s\n%s", out, err)
	}
	return parsed
}

// requireAssetsExtensionFailure asserts the module throws while loading
// instead of registering something half-working, and that the thrown message
// mentions want.
func requireAssetsExtensionFailure(t *testing.T, asset []byte, fileName string, env []string, want string) {
	t.Helper()
	out, err := assetsNodeRun(t, asset, fileName, env, "emit([]);")
	if err == nil {
		t.Fatalf("extension must fail to load, but the harness succeeded:\n%s", out)
	}
	if !strings.Contains(out, want) {
		t.Fatalf("failure output does not mention %q:\n%s", want, out)
	}
}

// issueToolEnv is the minimum the issue-tools asset demands; pairs extend it
// (a missing NONTICA_PROJECT_ID is the project-less run, empty ids default).
func issueToolEnv(pairs ...string) []string {
	return append([]string{
		"NONTICA_SERVER_URL=http://127.0.0.1:18080",
		"NONTICA_TOKEN=t",
		"NONTICA_WORKSPACE_ID=ws-1",
	}, pairs...)
}

// The registration surface is the whole point of the split: one run-issue
// tool, one management tool dispatching on action, and the create-issue tool
// only when there is a project to pin it to.
func TestAssetsIssueToolsNodeRegisters(t *testing.T) {
	load := func(env []string) []string {
		out := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, "emit([]);")
		return out.Tools
	}

	withProject := load(issueToolEnv("NONTICA_PROJECT_ID=pr-1"))
	if want := []string{"nontica_run_issue", "nontica_api", "nontica_create_issue"}; !reflect.DeepEqual(withProject, want) {
		t.Fatalf("tools with a project = %v, want %v", withProject, want)
	}

	projectless := load(issueToolEnv())
	if want := []string{"nontica_run_issue", "nontica_api"}; !reflect.DeepEqual(projectless, want) {
		t.Fatalf("tools without a project = %v, want %v", projectless, want)
	}
}

// The required-endpoint gate fires at load: a run launched without the
// daemon's server / human token / workspace never reaches a tool call.
func TestAssetsIssueToolsNodeRequiresEnv(t *testing.T) {
	for name, env := range map[string][]string{
		"no server url": {"NONTICA_TOKEN=t", "NONTICA_WORKSPACE_ID=ws-1"},
		"no token":      {"NONTICA_SERVER_URL=http://127.0.0.1:18080", "NONTICA_WORKSPACE_ID=ws-1"},
		"no workspace":  {"NONTICA_SERVER_URL=http://127.0.0.1:18080", "NONTICA_TOKEN=t"},
		"no env at all": nil,
	} {
		t.Run(name, func(t *testing.T) {
			requireAssetsExtensionFailure(t, nonticaIssueToolsJS, issueToolsAssetName, env, "are required")
		})
	}
}

// nontica_run_issue is the comment channel: it reads the issue, posts the comment (the
// prompt defaults to the issue's own title and description, with a
// create-issue source trailer stripped) and relays whether the server folded
// it into a running run or dispatched a new one. Calling it on the issue this
// run belongs to is refused before any request leaves.
func TestAssetsIssueToolsNodeRunIssue(t *testing.T) {
	env := issueToolEnv(
		"NONTICA_PROJECT_ID=pr-1",
		"NONTICA_CONVERSATION_ID=cv-1",
		"NONTICA_ISSUE_ID=is-mine",
		"NONTICA_TASK_ID=task-7",
		"NONTICA_AGENT_ID=ag-1",
	)
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_run_issue.execute('call', input);
	runs.push({ name: 'nontica_run_issue', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });

// Default prompt: the issue description, minus a create-issue source trailer.
globalThis.__respond = ok({ id: 'is-5', title: 'Fix login', description: 'Steps to repro.\n\n来源：对话 cv-9' });
await run({ issue_id: ' is-5 ' });

// A focused prompt is used verbatim; dispatch=queued is relayed.
globalThis.__respond = ok({ id: 'is-6', title: 'Fix cache', description: 'Details.', dispatch: 'queued' });
await run({ issue_id: 'is-6', prompt: 'only reproduce the bug' });

// No active run: the comment wording.
globalThis.__respond = ok({ id: 'is-7', title: 'T', description: '', dispatch: 'none' });
await run({ issue_id: 'is-7', prompt: 'kick it off' });

// Missing id, then the self-reference guard — neither may reach the network.
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({});
await run({ issue_id: 'is-mine' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	if len(runs) != 5 {
		t.Fatalf("runs = %d, want 5:\n%+v", len(runs), runs)
	}

	base := "http://127.0.0.1:18080/api/workspaces/ws-1/issues/"
	// Run 0: GET the issue, then POST the composed default prompt as a comment.
	r := runs[0]
	if r.IsError {
		t.Fatalf("nontica_run_issue errored: %+v", r)
	}
	if len(r.Calls) != 2 || r.Calls[0].Method != "GET" || r.Calls[0].URL != base+"is-5" {
		t.Fatalf("run 0 calls = %+v", r.Calls)
	}
	comment := r.Calls[1]
	if comment.Method != "POST" || comment.URL != base+"is-5/comments" {
		t.Fatalf("run 0 must comment on the issue, got %+v", comment)
	}
	if want := "Run issue is-5: Fix login\n\nSteps to repro."; comment.Body["body"] != want {
		t.Fatalf("comment body = %#v, want %q", comment.Body["body"], want)
	}
	if comment.Body["agent_id"] != "ag-1" {
		t.Fatalf("comment agent_id = %#v, want ag-1", comment.Body["agent_id"])
	}
	// The human token rides in the header only, never in the URL or body.
	if comment.Auth != "Bearer t" || strings.Contains(comment.URL, "Bearer") {
		t.Fatalf("run 0 auth = %q, url = %q", comment.Auth, comment.URL)
	}

	// Run 1: the caller's prompt wins, dispatch is relayed.
	if r := runs[1]; r.IsError || r.Text != "Run queued on issue is-6" || r.Calls[1].Body["body"] != "only reproduce the bug" {
		t.Fatalf("run 1 = %+v", r)
	}
	// Run 2: dispatch=none is worded as a plain comment.
	if r := runs[2]; r.IsError || r.Text != "Comment left on issue is-7" {
		t.Fatalf("run 2 = %+v", r)
	}
	// Runs 3-4: both refusals come back as tool errors with no request.
	for i, want := range []string{"issue_id is required", "this run belongs to that issue; reply in your final message instead"} {
		if r := runs[3+i]; !r.IsError || r.Text != want || len(r.Calls) != 0 {
			t.Fatalf("run %d = %+v, want isError with %q and no calls", 3+i, r, want)
		}
	}
}

// nontica_api is the whole project surface behind one action parameter: each
// action hits its own route with its own body, a server error is relayed
// verbatim, and anything the schema cannot catch (unknown action, missing
// field) is refused before the network with the expected fields named.
func TestAssetsIssueToolsNodeAPI(t *testing.T) {
	env := issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-1")
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body, status) => () => new Response(JSON.stringify(body), { status: status || 200 });

globalThis.__respond = ok({ projects: [
	{ id: 'pr-1', name: 'Alpha', root_path: '/work/alpha' },
	{ id: 'pr-2', name: 'Beta', root_path: '/work/beta' },
] });
await run({ action: 'list_projects' });
globalThis.__respond = ok({ projects: [] });
await run({ action: 'list_projects' });

globalThis.__respond = ok({ id: 'pr-3', name: 'Gamma', root_path: '/work/gamma' }, 201);
await run({ action: 'create_project', name: ' Gamma ', root_path: '/work/gamma', instruction: 'rules' });

globalThis.__respond = ok({ id: 'pr-2', name: 'Beta2', root_path: '/work/beta', instruction: '' });
await run({ action: 'update_project', project_id: 'pr-2', instruction: '' });

globalThis.__respond = () => new Response(null, { status: 204 });
await run({ action: 'delete_project', project_id: 'pr-2' });
globalThis.__respond = () => new Response('project has active tasks', { status: 409 });
await run({ action: 'delete_project', project_id: 'pr-2' });

// Refused before the network, naming what each action expects.
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'archive_project' });
await run({});
await run({ action: 'create_project', name: 'Gamma' });
await run({ action: 'update_project' });
await run({ action: 'delete_project' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	if len(runs) != 11 {
		t.Fatalf("runs = %d, want 11:\n%+v", len(runs), runs)
	}

	const projectsURL = "http://127.0.0.1:18080/api/workspaces/ws-1/projects"
	// list_projects: one GET, ids — names — roots, the current project marked.
	for _, i := range []int{0, 1} {
		r := runs[i]
		want := "pr-1 — Alpha — /work/alpha (current)\npr-2 — Beta — /work/beta"
		if i == 1 {
			want = "No projects in this workspace yet."
		}
		if r.IsError || r.Text != want || len(r.Calls) != 1 || r.Calls[0].Method != "GET" || r.Calls[0].URL != projectsURL {
			t.Fatalf("list_projects run %d = %+v", i, r)
		}
	}
	// create_project: POST the collection, trimmed values, the run's agent
	// inherited as the project's default.
	r := runs[2]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "POST" || r.Calls[0].URL != projectsURL {
		t.Fatalf("create_project = %+v", r)
	}
	wantBody := map[string]any{"name": "Gamma", "root_path": "/work/gamma", "instruction": "rules", "default_agent_id": "ag-1"}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("create_project body = %#v, want exactly %v", got, wantBody)
	}
	// update_project: PATCH by id, only the field the caller sent.
	r = runs[3]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "PATCH" || r.Calls[0].URL != projectsURL+"/pr-2" {
		t.Fatalf("update_project = %+v", r)
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, map[string]any{"instruction": ""}) {
		t.Fatalf("update_project body = %#v, want exactly the empty instruction", got)
	}
	if want := `Updated project pr-2 ("Beta2", root /work/beta); instruction cleared.`; r.Text != want {
		t.Fatalf("update_project text = %q, want %q", r.Text, want)
	}
	// delete_project: 204 has no body, so the success text comes from the
	// request; a 409 is the server's own message.
	if r := runs[4]; r.IsError || r.Text != "Deleted project pr-2." || len(r.Calls) != 1 || r.Calls[0].Method != "DELETE" || r.Calls[0].Body != nil {
		t.Fatalf("delete_project success = %+v", r)
	}
	if r := runs[5]; !r.IsError || !strings.Contains(r.Text, "project has active tasks") {
		t.Fatalf("delete_project 409 = %+v", r)
	}
	// The five refusals never reach the network.
	const actions = `create_project, list_projects, update_project, delete_project, create_agent, list_agents, update_agent, delete_agent, list_issues, update_issue or get_task`
	for i, want := range []struct{ text string }{
		{`unknown action "archive_project": expected ` + actions},
		{`unknown action "": expected ` + actions},
		{"create_project requires: name (string), root_path (string)"},
		{"update_project requires: project_id (string)"},
		{"delete_project requires: project_id (string)"},
	} {
		r := runs[6+i]
		if !r.IsError || r.Text != want.text || len(r.Calls) != 0 {
			t.Fatalf("api run %d = %+v, want isError %q and no calls", 6+i, r, want.text)
		}
	}
}

// nontica_create_issue pins the run's project and agent onto the new issue and
// the source trailer naming where the issue was born — the conversation for a
// chat turn, this run's task for an issue run.
func TestAssetsIssueToolsNodeCreateIssue(t *testing.T) {
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_create_issue.execute('call', input);
	runs.push({ name: 'nontica_create_issue', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 201 });

globalThis.__respond = ok({ id: 'is-9' });
await run({ title: ' Ship it ', description: 'Do the thing.' });
globalThis.__respond = () => new Response('title is required', { status: 400 });
await run({ description: 'no title' });

emit(runs);
`
	chat := loadAssetsExtension(t,
		nonticaIssueToolsJS, issueToolsAssetName,
		issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_CONVERSATION_ID=cv-1", "NONTICA_AGENT_ID=ag-1"),
		script).Runs
	if len(chat) != 2 {
		t.Fatalf("runs = %d, want 2:\n%+v", len(chat), chat)
	}
	r := chat[0]
	if r.IsError || r.Text != "Created issue is-9 (project pr-1). See it in the Issues page." {
		t.Fatalf("create issue result = %+v", r)
	}
	if len(r.Calls) != 1 || r.Calls[0].Method != "POST" || r.Calls[0].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/issues" {
		t.Fatalf("create issue must POST the issue collection, got %+v", r.Calls)
	}
	wantBody := map[string]any{
		"project_id":       "pr-1",
		"default_agent_id": "ag-1",
		"title":            "Ship it",
		"description":      "Do the thing.\n\n来源：对话 cv-1",
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("create issue body = %#v, want exactly %v", got, wantBody)
	}
	if r := chat[1]; !r.IsError || r.Text != "nontica server returned 400: title is required" {
		t.Fatalf("create issue 400 = %+v", r)
	}

	// An issue run files on its own agent too; only the trailer differs.
	issueRun := loadAssetsExtension(t,
		nonticaIssueToolsJS, issueToolsAssetName,
		issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_ISSUE_ID=is-3", "NONTICA_TASK_ID=task-7", "NONTICA_AGENT_ID=ag-2"),
		script).Runs
	wantBody["default_agent_id"] = "ag-2"
	wantBody["description"] = "Do the thing.\n\n来源：run task-7"
	if got := issueRun[0].Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("issue-run create issue body = %#v, want exactly %v", got, wantBody)
	}
}

// The MCP asset is the other half of the env channel: it registers exactly the
// servers NONTICA_MCP_SERVERS describes, with each entry's config untouched,
// and refuses to load on a payload pi could not use.
func TestAssetsMCPNodeRegistersServers(t *testing.T) {
	t.Run("registers every server", func(t *testing.T) {
		out := loadAssetsExtension(t, nonticaMCPJS, mcpAssetName, []string{
			`NONTICA_MCP_SERVERS=[{"name":"fs","config":{"command":"npx","args":["-y","server"],"exposure":"direct"}},{"name":"remote","config":{"type":"http","url":"https://example.com/mcp"}}]`,
		}, "emit([]);")
		want := map[string]any{
			"fs": map[string]any{
				"command":  "npx",
				"args":     []any{"-y", "server"},
				"exposure": "direct",
			},
			"remote": map[string]any{
				"type": "http",
				"url":  "https://example.com/mcp",
			},
		}
		if !reflect.DeepEqual(out.Servers, want) {
			t.Fatalf("servers = %#v, want %#v", out.Servers, want)
		}
	})

	t.Run("no env registers nothing", func(t *testing.T) {
		out := loadAssetsExtension(t, nonticaMCPJS, mcpAssetName, nil, "emit([]);")
		if len(out.Servers) != 0 {
			t.Fatalf("servers = %#v, want none", out.Servers)
		}
	})

	for name, env := range map[string][2]string{
		"not json":     {`NONTICA_MCP_SERVERS={oops`, "not valid JSON"},
		"not an array": {`NONTICA_MCP_SERVERS={"name":"fs"}`, "must be a JSON array"},
	} {
		t.Run(name, func(t *testing.T) {
			requireAssetsExtensionFailure(t, nonticaMCPJS, mcpAssetName, []string{env[0]}, env[1])
		})
	}
}

// The comment channel reports WHICH run the comment landed on: the server
// answers with dispatch plus the touched run, and the wording follows — a new
// run, a fold into a queued / running one, or the honest fallback when the
// server said "queued" without naming a run.
func TestAssetsIssueToolsNodeRunIssueReturnsRunID(t *testing.T) {
	env := issueToolEnv(
		"NONTICA_PROJECT_ID=pr-1",
		"NONTICA_CONVERSATION_ID=cv-1",
		"NONTICA_AGENT_ID=ag-1",
	)
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_run_issue.execute('call', input);
	runs.push({ name: 'nontica_run_issue', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });
const issue = (extra) => Object.assign({ id: 'is-5', title: 'Fix login', description: 'Steps.' }, extra);

globalThis.__respond = ok(issue({ dispatch: 'queued', run: { id: 'run-1', status: 'queued' } }));
await run({ issue_id: 'is-5' });

globalThis.__respond = ok(issue({ dispatch: 'coalesced', run: { id: 'run-1', status: 'queued' } }));
await run({ issue_id: 'is-5' });

globalThis.__respond = ok(issue({ dispatch: 'steered', run: { id: 'run-1', status: 'running' } }));
await run({ issue_id: 'is-5' });

// A dispatch the server could not back with a run id keeps the old wording.
globalThis.__respond = ok(issue({ dispatch: 'queued' }));
await run({ issue_id: 'is-5' });

globalThis.__respond = ok(issue({ dispatch: 'none' }));
await run({ issue_id: 'is-5' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	if len(runs) != 5 {
		t.Fatalf("runs = %d, want 5:\n%+v", len(runs), runs)
	}
	wantTexts := []string{
		"Started run run-1 on issue is-5. Poll it with nontica_api get_task.",
		"Comment folded into the queued run run-1 on issue is-5.",
		"Comment folded into the running run run-1 on issue is-5. Poll it with nontica_api get_task.",
		"Run queued on issue is-5",
		"Comment left on issue is-5",
	}
	for i, want := range wantTexts {
		r := runs[i]
		if r.IsError || r.Text != want {
			t.Fatalf("run %d = %+v, want %q", i, r, want)
		}
		// Every case still reads the issue and then comments on it.
		if len(r.Calls) != 2 || r.Calls[1].Method != "POST" ||
			!strings.HasSuffix(r.Calls[1].URL, "/issues/is-5/comments") {
			t.Fatalf("run %d calls = %+v", i, r.Calls)
		}
	}
}

// The agent surface is create / list / update / delete over
// /api/workspaces/ws-1/agents, and it is a whitelist: runtime binding, skills
// and the MCP / extension trust switches stay operator-only and are refused
// before any request leaves.
func TestAssetsIssueToolsNodeAgentActions(t *testing.T) {
	env := issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-current")
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body, status) => () => new Response(JSON.stringify(body), { status: status || 200 });

globalThis.__respond = ok({ id: 'ag-1', name: 'reviewer' }, 201);
await run({ action: 'create_agent', name: 'reviewer', model: 'm', thinking_level: 'high',
	instruction: 'be brief', max_concurrent_tasks: 2, followup_suggestions: true });

// The operator-only fields are refused with the field named, one per call.
globalThis.__respond = () => { throw new Error('must not be called'); };
for (const key of ['runtime_id', 'mcp', 'mcp_enabled', 'mcp_inherit_pi', 'extensions_inherit_pi', 'skills']) {
	await run({ action: 'create_agent', name: 'x', [key]: 'x' });
	await run({ action: 'update_agent', agent_id: 'a1', [key]: 'x' });
}
await run({ action: 'create_agent' });
await run({ action: 'update_agent' });
await run({ action: 'delete_agent' });

// thinking_level is gated on the JS side: the server stores anything.
globalThis.__respond = ok({ id: 'ag-1', name: 'reviewer' }, 201);
await run({ action: 'create_agent', name: 'x', thinking_level: 'ultra' });

globalThis.__respond = ok({ agents: [
	{ id: 'a1', name: 'nino', system_key: 'nino', model: 'x', thinking_level: 'low', max_concurrent_tasks: 1 },
	{ id: 'ag-current', name: 'worker', max_concurrent_tasks: 2 },
] });
await run({ action: 'list_agents' });
globalThis.__respond = ok({ agents: [] });
await run({ action: 'list_agents' });

// model / instruction accept '' as a real clearing value; an update without
// any field is refused before the network.
globalThis.__respond = ok({ id: 'a1', name: 'nino' });
await run({ action: 'update_agent', agent_id: 'a1', model: '', instruction: 'new' });
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'update_agent', agent_id: 'a1' });

globalThis.__respond = () => new Response(null, { status: 204 });
await run({ action: 'delete_agent', agent_id: 'a1' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	if len(runs) != 22 {
		t.Fatalf("runs = %d, want 22:\n%+v", len(runs), runs)
	}

	const agentsURL = "http://127.0.0.1:18080/api/workspaces/ws-1/agents"
	// create_agent: the whitelist fields and nothing else.
	r := runs[0]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "POST" || r.Calls[0].URL != agentsURL {
		t.Fatalf("create_agent = %+v", r)
	}
	wantBody := map[string]any{
		"name":                 "reviewer",
		"model":                "m",
		"thinking_level":       "high",
		"instruction":          "be brief",
		"max_concurrent_tasks": float64(2),
		"followup_suggestions": true,
		// 无显式 project_id 时缺省继承当前 run 的项目（12-08 agent 绑定项目）。
		"project_id": "pr-1",
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, wantBody) {
		t.Fatalf("create_agent body = %#v, want exactly %v", got, wantBody)
	}
	if !strings.Contains(r.Text, "ag-1") || !strings.Contains(r.Text, "reviewer") {
		t.Fatalf("create_agent text = %q, want the new id and name", r.Text)
	}
	// AC2: every operator-only field is an error naming it, with zero requests.
	for i, key := range []string{"runtime_id", "mcp", "mcp_enabled", "mcp_inherit_pi", "extensions_inherit_pi", "skills"} {
		for j, action := range []string{"create_agent", "update_agent"} {
			rejected := runs[1+i*2+j]
			want := action + ": " + key + " is not settable through this tool"
			if !rejected.IsError || rejected.Text != want || len(rejected.Calls) != 0 {
				t.Fatalf("%s with %s = %+v, want isError %q and no calls", action, key, rejected, want)
			}
		}
	}
	// Missing required field, per action, before the network.
	for i, want := range []string{
		"create_agent requires: name (string)",
		"update_agent requires: agent_id (string)",
		"delete_agent requires: agent_id (string)",
	} {
		incomplete := runs[13+i]
		if !incomplete.IsError || incomplete.Text != want || len(incomplete.Calls) != 0 {
			t.Fatalf("run %d = %+v, want isError %q and no calls", 13+i, incomplete, want)
		}
	}
	// thinking_level is gated against the product's enum.
	if invalidLevel := runs[16]; !invalidLevel.IsError || !strings.Contains(invalidLevel.Text, "thinking_level must be one of") || len(invalidLevel.Calls) != 0 {
		t.Fatalf("create_agent thinking_level = %+v", invalidLevel)
	}
	// list_agents: workspace agents and the current one are marked; an unset
	// model / thinking reads as (default) rather than an empty field. The rows
	// carry no project, so the annotation pass adds one GET .../projects after
	// the agents list (its answer has no projects key → names fall back to ids).
	r = runs[17]
	if r.IsError || len(r.Calls) != 2 || r.Calls[0].Method != "GET" || r.Calls[0].URL != agentsURL ||
		r.Calls[1].Method != "GET" || r.Calls[1].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/projects" {
		t.Fatalf("list_agents = %+v", r)
	}
	lines := strings.Split(r.Text, "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "(workspace agent)") {
		t.Fatalf("list_agents lines = %#v", lines)
	}
	if !strings.Contains(lines[1], "(current)") || !strings.Contains(lines[1], "model=(default)") {
		t.Fatalf("list_agents current line = %q", lines[1])
	}
	if want := "No agents in this workspace."; runs[18].IsError || runs[18].Text != want {
		t.Fatalf("list_agents empty = %+v, want %q", runs[18], want)
	}
	// update_agent: only the fields sent reach the PATCH, and the text
	// describes this call ("model cleared", not "model updated").
	r = runs[19]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "PATCH" || r.Calls[0].URL != agentsURL+"/a1" {
		t.Fatalf("update_agent = %+v", r)
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, map[string]any{"model": "", "instruction": "new"}) {
		t.Fatalf("update_agent body = %#v, want exactly the cleared model and new instruction", got)
	}
	if !strings.Contains(r.Text, "model cleared") || !strings.Contains(r.Text, "instruction updated") {
		t.Fatalf("update_agent text = %q, want it to name the cleared model and updated instruction", r.Text)
	}
	if r := runs[20]; !r.IsError || !strings.Contains(r.Text, "nothing to update") || len(r.Calls) != 0 {
		t.Fatalf("update_agent without a field = %+v", r)
	}
	// delete_agent: 204 has no body, so the success text comes from the request.
	if r := runs[21]; r.IsError || r.Text != "Deleted agent a1." || len(r.Calls) != 1 ||
		r.Calls[0].Method != "DELETE" || r.Calls[0].URL != agentsURL+"/a1" || r.Calls[0].Body != nil {
		t.Fatalf("delete_agent = %+v", r)
	}
}

// The agent↔project binding surface (12-08-agent-project-binding): create
// defaults to the run's project (a workspace run creates unbound), an
// explicit project_id wins, update sends ” as a real unbind value,
// list_agents names the bound project, and a wrongly typed project_id is
// refused with zero fetches (forbidden coercion, same rule as the other
// typed fields).
func TestAssetsIssueToolsNodeAgentProjectBinding(t *testing.T) {
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body, status) => () => new Response(JSON.stringify(body), { status: status || 200 });

// No explicit project_id: the body carries the run's own project.
globalThis.__respond = ok({ id: 'ag-new', name: 't', project_id: 'pr-1' }, 201);
await run({ action: 'create_agent', name: 't' });

// An explicit project_id overrides the default (and is trimmed).
globalThis.__respond = ok({ id: 'ag-x', name: 't', project_id: 'X' }, 201);
await run({ action: 'create_agent', name: 't', project_id: ' X ' });

// update_agent: '' is a real value that reaches the PATCH (unbind).
globalThis.__respond = ok({ id: 'a1', name: 't' });
await run({ action: 'update_agent', agent_id: 'a1', project_id: '' });

// list_agents: one bound row (named via one extra /projects GET) and one
// unbound row that must not mention a project at all.
globalThis.__respond = (url) => url.endsWith('/agents')
	? new Response(JSON.stringify({ agents: [
		{ id: 'a1', name: 'bound', project_id: 'p1', max_concurrent_tasks: 1 },
		{ id: 'a2', name: 'free', max_concurrent_tasks: 1 },
	] }), { status: 200 })
	: new Response(JSON.stringify({ projects: [{ id: 'p1', name: 'Alpha', root_path: '/w/a' }] }), { status: 200 });
await run({ action: 'list_agents' });

// A non-string project_id is refused before the network.
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'update_agent', agent_id: 'a1', project_id: 123 });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName,
		issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-other"), script).Runs
	if len(runs) != 5 {
		t.Fatalf("runs = %d, want 5:\n%+v", len(runs), runs)
	}
	const agentsURL = "http://127.0.0.1:18080/api/workspaces/ws-1/agents"
	// create_agent without project_id inherits the run's project.
	r := runs[0]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "POST" || r.Calls[0].URL != agentsURL {
		t.Fatalf("create_agent = %+v", r)
	}
	if got := r.Calls[0].Body["project_id"]; got != "pr-1" {
		t.Fatalf("create_agent project_id = %#v, want the run's pr-1", got)
	}
	if want := "Created agent ag-new — t (project pr-1). Adjust it with update_agent."; r.Text != want {
		t.Fatalf("create_agent text = %q, want %q", r.Text, want)
	}
	// An explicit project_id wins over the default.
	if got := runs[1].Calls[0].Body["project_id"]; got != "X" {
		t.Fatalf("create_agent explicit project_id = %#v, want X", got)
	}
	// update_agent sends the explicit '' so the server unbinds.
	r = runs[2]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "PATCH" || r.Calls[0].URL != agentsURL+"/a1" {
		t.Fatalf("update_agent = %+v", r)
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, map[string]any{"project_id": ""}) {
		t.Fatalf("update_agent body = %#v, want exactly the empty project_id", got)
	}
	if !strings.Contains(r.Text, "; project unbound") {
		t.Fatalf("update_agent text = %q, want the unbind wording", r.Text)
	}
	// list_agents: two calls (agents + projects); the bound row names the
	// project, the unbound row must not mention one.
	r = runs[3]
	if r.IsError || len(r.Calls) != 2 || r.Calls[0].URL != agentsURL ||
		r.Calls[1].URL != "http://127.0.0.1:18080/api/workspaces/ws-1/projects" {
		t.Fatalf("list_agents calls = %+v", r.Calls)
	}
	lines := strings.Split(r.Text, "\n")
	if len(lines) != 2 {
		t.Fatalf("list_agents lines = %#v", lines)
	}
	if !strings.Contains(lines[0], "— project Alpha") {
		t.Fatalf("bound line = %q, want the project name", lines[0])
	}
	if strings.Contains(lines[1], "project") {
		t.Fatalf("unbound line must not mention a project: %q", lines[1])
	}
	// Forbidden coercion: a numeric project_id errors with zero fetches.
	if r := runs[4]; !r.IsError || r.Text != "update_agent: project_id must be a string" || len(r.Calls) != 0 {
		t.Fatalf("update_agent numeric project_id = %+v", r)
	}

	// A project-less (workspace-level) run creates the agent unbound: the body
	// has no project_id key at all, and the wording says workspace-level. An
	// explicit '' stays a no-bind too (omitted from the body).
	const projectlessScript = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
globalThis.__respond = () => new Response(JSON.stringify({ id: 'ag-w', name: 't' }), { status: 201 });
await run({ action: 'create_agent', name: 't' });
await run({ action: 'create_agent', name: 't', project_id: '' });
emit(runs);
`
	pRuns := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, issueToolEnv(), projectlessScript).Runs
	if len(pRuns) != 2 {
		t.Fatalf("projectless runs = %d, want 2:\n%+v", len(pRuns), pRuns)
	}
	for i, r := range pRuns {
		if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "POST" {
			t.Fatalf("projectless create %d = %+v", i, r)
		}
		if _, has := r.Calls[0].Body["project_id"]; has {
			t.Fatalf("projectless create %d body must omit project_id, got %+v", i, r.Calls[0].Body)
		}
	}
	if want := "Created agent ag-w — t (workspace-level). Adjust it with update_agent."; pRuns[0].Text != want {
		t.Fatalf("projectless create text = %q, want %q", pRuns[0].Text, want)
	}
}

// Wrongly typed numeric and boolean fields are refused before the network.
// Coercing would be silent corruption in both directions: Boolean('false') is
// true, and Number of an empty string or an empty array is 0.
func TestAssetsIssueToolsNodeCoercionGuards(t *testing.T) {
	env := issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-1")
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};

globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'create_agent', name: 'x', followup_suggestions: 'false' });
await run({ action: 'update_agent', agent_id: 'a1', followup_suggestions: 0 });
await run({ action: 'create_agent', name: 'x', max_concurrent_tasks: '' });
await run({ action: 'create_agent', name: 'x', max_concurrent_tasks: 0 });
await run({ action: 'update_agent', agent_id: 'a1', max_concurrent_tasks: true });
await run({ action: 'list_issues', limit: 'abc' });
await run({ action: 'list_issues', limit: '' });
await run({ action: 'list_issues', offset: -1 });

// A number or a numeric string is still an integer.
globalThis.__respond = () => new Response(JSON.stringify({ issues: [] }), { status: 200 });
await run({ action: 'list_issues', limit: '20', offset: 5 });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	want := []string{
		"create_agent: followup_suggestions must be a boolean",
		"update_agent: followup_suggestions must be a boolean",
		"create_agent: max_concurrent_tasks must be an integer >= 1",
		"create_agent: max_concurrent_tasks must be an integer >= 1",
		"update_agent: max_concurrent_tasks must be an integer >= 1",
		"list_issues: limit must be a positive integer",
		"list_issues: limit must be a positive integer",
		"list_issues: offset must be a non-negative integer",
	}
	if len(runs) != len(want)+1 {
		t.Fatalf("runs = %d, want %d:\n%+v", len(runs), len(want)+1, runs)
	}
	for i, text := range want {
		if r := runs[i]; !r.IsError || r.Text != text || len(r.Calls) != 0 {
			t.Fatalf("run %d = %+v, want isError %q and no calls", i, r, text)
		}
	}
	const wantURL = "http://127.0.0.1:18080/api/workspaces/ws-1/issues?project_id=pr-1&limit=20&offset=5"
	if r := runs[len(want)]; r.IsError || len(r.Calls) != 1 || r.Calls[0].URL != wantURL {
		t.Fatalf("list_issues paging = %+v, want GET %s", r, wantURL)
	}
}

// The issue surface: list_issues defaults to the run's own project and takes
// status, update_issue is an all-pointer PATCH over title / description /
// status / default_agent_id / auto_run. cwd is derived from the project
// server-side, so asking for it here is an error rather than a dropped field.
func TestAssetsIssueToolsNodeIssueActions(t *testing.T) {
	env := issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-1")
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body, status) => () => new Response(JSON.stringify(body), { status: status || 200 });

// The project default, an explicit other project, and a status filter.
globalThis.__respond = ok({ issues: [] });
await run({ action: 'list_issues' });
await run({ action: 'list_issues', project_id: 'p-other' });
await run({ action: 'list_issues', status: 'open' });

globalThis.__respond = ok({ issues: [
	{ id: 'is-1', status: 'open', title: 'Alpha', auto_run: true, project_id: 'pr-1' },
	{ id: 'is-2', status: 'in_review', title: 'Beta', auto_run: false, project_id: 'pr-1' },
] });
await run({ action: 'list_issues' });

// The empty wording names the scope it searched.
globalThis.__respond = ok({ issues: [] });
await run({ action: 'list_issues' });
await run({ action: 'list_issues', project_id: 'pr-1' });
await run({ action: 'list_issues', project_id: 'pr-1', status: 'open' });

globalThis.__respond = ok({ id: 'i1', title: 'T' });
await run({ action: 'update_issue', issue_id: 'i1', auto_run: true, status: 'in_review' });
await run({ action: 'update_issue', issue_id: 'i1', description: '' });

// cwd is derived, and an update without any field is refused — both before
// the network.
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'update_issue', issue_id: 'i1', cwd: '/tmp' });
await run({ action: 'update_issue' });

// A rejected status move is the server's own message.
globalThis.__respond = () => new Response('{"error":"cannot move issue from in_review to in_progress"}', { status: 409 });
await run({ action: 'update_issue', issue_id: 'i1', status: 'in_progress' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, env, script).Runs
	if len(runs) != 12 {
		t.Fatalf("runs = %d, want 12:\n%+v", len(runs), runs)
	}
	const issuesURL = "http://127.0.0.1:18080/api/workspaces/ws-1/issues"
	// The run's project is the default; an explicit project_id wins; status
	// rides along as a second parameter.
	for i, want := range []string{"?project_id=pr-1", "?project_id=p-other", "?project_id=pr-1&status=open"} {
		r := runs[i]
		if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "GET" || r.Calls[0].URL != issuesURL+want {
			t.Fatalf("list_issues %s = %+v, want URL %s", want, r, issuesURL+want)
		}
	}
	// Two issues, one line each: id — [status] title — auto_run=on|off.
	r := runs[3]
	want := "is-1 — [open] Alpha — auto_run=on\nis-2 — [in_review] Beta — auto_run=off"
	if r.IsError || r.Text != want {
		t.Fatalf("list_issues rows = %q, want %q", r.Text, want)
	}
	// The empty wording names the scope the query actually had, whether the
	// project was passed or defaulted from the run.
	if got := runs[4].Text; got != "No issues in this project." {
		t.Fatalf("list_issues empty, project defaulted = %q", got)
	}
	if got := runs[6].Text; got != "No open issues in this project." {
		t.Fatalf("list_issues empty, project defaulted + status = %q", got)
	}
	if got := runs[5].Text; got != "No issues in this project." {
		t.Fatalf("list_issues empty with an explicit project = %q", got)
	}
	// update_issue: only the fields sent, and the text reports this call.
	r = runs[7]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].Method != "PATCH" || r.Calls[0].URL != issuesURL+"/i1" {
		t.Fatalf("update_issue = %+v", r)
	}
	if got := r.Calls[0].Body; !reflect.DeepEqual(got, map[string]any{"auto_run": true, "status": "in_review"}) {
		t.Fatalf("update_issue body = %#v, want exactly the two fields sent", got)
	}
	if !strings.Contains(r.Text, "auto_run=true") || !strings.Contains(r.Text, "status=in_review") {
		t.Fatalf("update_issue text = %q", r.Text)
	}
	r = runs[8]
	if r.IsError || !reflect.DeepEqual(r.Calls[0].Body, map[string]any{"description": ""}) ||
		!strings.Contains(r.Text, "description cleared") {
		t.Fatalf("update_issue clear description = %+v", r)
	}
	// cwd and the empty update never reach the network.
	for i, want := range []string{
		"update_issue: cwd is derived from the project and cannot be changed",
		"update_issue requires: issue_id (string)",
	} {
		r := runs[9+i]
		if !r.IsError || r.Text != want || len(r.Calls) != 0 {
			t.Fatalf("run %d = %+v, want isError %q and no calls", 9+i, r, want)
		}
	}
	// A 409 is relayed as the server's own message.
	if r := runs[11]; !r.IsError || !strings.Contains(r.Text, "cannot move issue from in_review to in_progress") {
		t.Fatalf("update_issue 409 = %+v", r)
	}
}

// A project-less conversation has no project to default to, so list_issues
// lists the whole workspace and says so when it finds nothing.
func TestAssetsIssueToolsNodeListIssuesProjectless(t *testing.T) {
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });

globalThis.__respond = ok({ issues: [] });
await run({ action: 'list_issues' });
await run({ action: 'list_issues', status: 'open' });
// Rows carry their project, since the caller has none to compare against.
globalThis.__respond = ok({ issues: [
	{ id: 'is-1', status: 'open', title: 'Alpha', auto_run: true, project_id: 'pr-1' },
] });
await run({ action: 'list_issues' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName, issueToolEnv(), script).Runs
	if len(runs) != 3 {
		t.Fatalf("runs = %d, want 3:\n%+v", len(runs), runs)
	}
	const issuesURL = "http://127.0.0.1:18080/api/workspaces/ws-1/issues"
	if runs[0].IsError || runs[0].Text != "No issues in this workspace." ||
		runs[0].Calls[0].URL != issuesURL {
		t.Fatalf("projectless list_issues = %+v", runs[0])
	}
	if runs[1].IsError || runs[1].Text != "No open issues in this workspace." ||
		runs[1].Calls[0].URL != issuesURL+"?status=open" {
		t.Fatalf("projectless list_issues with status = %+v", runs[1])
	}
	if want := "is-1 — [open] Alpha — auto_run=on — project pr-1"; runs[2].Text != want {
		t.Fatalf("projectless list_issues rows = %q, want %q", runs[2].Text, want)
	}
}

// get_task is the poll half of nontica_run_issue: a running task says so and
// nothing else, a terminal one carries its (truncated) output or its failure.
func TestAssetsIssueToolsNodeGetTask(t *testing.T) {
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
const ok = (body) => () => new Response(JSON.stringify(body), { status: 200 });

globalThis.__respond = ok({ id: 'run-1', status: 'running', source: 'human', agent_id: 'ag-1', issue_id: 'is-5' });
await run({ action: 'get_task', task_id: 'run-1' });

globalThis.__respond = ok({ id: 'run-2', status: 'completed', source: 'human', agent_id: 'ag-1', result: { output: 'done' } });
await run({ action: 'get_task', task_id: 'run-2' });

// Exactly 5000 chars: the head is 4000 and the rest is named.
globalThis.__respond = ok({ id: 'run-3', status: 'completed', source: 'auto', agent_id: 'ag-1',
	result: { output: 'x'.repeat(5000) } });
await run({ action: 'get_task', task_id: 'run-3' });

globalThis.__respond = ok({ id: 'run-4', status: 'failed', source: 'human', agent_id: 'ag-1',
	failure_reason: 'agent_error', error: 'boom' });
await run({ action: 'get_task', task_id: 'run-4' });

globalThis.__respond = ok({ id: 'run-5', status: 'cancelled', source: 'human', agent_id: 'ag-1' });
await run({ action: 'get_task', task_id: 'run-5' });

globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'get_task' });

emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName,
		issueToolEnv("NONTICA_PROJECT_ID=pr-1", "NONTICA_AGENT_ID=ag-1"), script).Runs
	if len(runs) != 6 {
		t.Fatalf("runs = %d, want 6:\n%+v", len(runs), runs)
	}
	const tasksURL = "http://127.0.0.1:18080/api/workspaces/ws-1/tasks/"

	// Running: no output section yet, and the model is told to poll again.
	r := runs[0]
	if r.IsError || len(r.Calls) != 1 || r.Calls[0].URL != tasksURL+"run-1" || r.Calls[0].Method != "GET" {
		t.Fatalf("get_task running = %+v", r)
	}
	if !strings.HasPrefix(r.Text, "task run-1 — running") ||
		!strings.Contains(r.Text, "Still running; poll again later with get_task.") ||
		strings.Contains(r.Text, "output:") {
		t.Fatalf("get_task running text = %q", r.Text)
	}
	// Completed: the output is relayed, and a short one carries no marker.
	if completed := runs[1]; completed.IsError || !strings.Contains(completed.Text, "output:\ndone") ||
		strings.Contains(completed.Text, "truncated") {
		t.Fatalf("get_task completed = %+v", completed)
	}
	// Truncation: 4000 of 5000 chars, with the pointer to the full report.
	r = runs[2]
	if r.IsError {
		t.Fatalf("get_task long output errored: %+v", r)
	}
	idx := strings.Index(r.Text, "output:\n")
	if idx == -1 {
		t.Fatalf("get_task long output missing the output section: %q", r.Text)
	}
	section := r.Text[idx:]
	shown := section[:strings.Index(section, "\n[output truncated")]
	shown = strings.TrimPrefix(shown, "output:\n")
	if len(shown) != 4000 {
		t.Fatalf("get_task showed %d output chars, want exactly 4000", len(shown))
	}
	wantMarker := "[output truncated: 5000 chars total; the full report is in the task's run_result comment on the issue]"
	if !strings.Contains(r.Text, wantMarker) {
		t.Fatalf("get_task truncation marker missing:\n%q", r.Text)
	}
	// Failed: the reason and the error, on their own line.
	if r := runs[3]; r.IsError || !strings.Contains(r.Text, "failed: agent_error — boom") {
		t.Fatalf("get_task failed = %+v", r)
	}
	if r := runs[4]; r.IsError || !strings.Contains(r.Text, "cancelled") {
		t.Fatalf("get_task cancelled = %+v", r)
	}
	if r := runs[5]; !r.IsError || r.Text != "get_task requires: task_id (string)" || len(r.Calls) != 0 {
		t.Fatalf("get_task without an id = %+v", r)
	}
}

// Every action's required field is checked before the network: a missing one
// comes back as a tool error naming the expected fields, never as a request.
// list_agents and list_issues take no required field, so they are not covered.
func TestAssetsIssueToolsNodeAPIRequiresFields(t *testing.T) {
	const script = `
const runs = [];
const run = async (input) => {
	const r = await tools.nontica_api.execute('call', input);
	runs.push({ name: 'nontica_api', isError: r.isError, text: r.content[0].text, calls: calls.splice(0) });
};
globalThis.__respond = () => { throw new Error('must not be called'); };
await run({ action: 'create_agent' });
await run({ action: 'update_agent' });
await run({ action: 'delete_agent' });
await run({ action: 'get_task' });
await run({ action: 'update_issue' });
emit(runs);
`
	runs := loadAssetsExtension(t, nonticaIssueToolsJS, issueToolsAssetName,
		issueToolEnv("NONTICA_PROJECT_ID=pr-1"), script).Runs
	if len(runs) != 5 {
		t.Fatalf("runs = %d, want 5:\n%+v", len(runs), runs)
	}
	for i, want := range []string{
		"create_agent requires: name (string)",
		"update_agent requires: agent_id (string)",
		"delete_agent requires: agent_id (string)",
		"get_task requires: task_id (string)",
		"update_issue requires: issue_id (string)",
	} {
		r := runs[i]
		if !r.IsError || r.Text != want || len(r.Calls) != 0 {
			t.Fatalf("run %d = %+v, want isError %q and no calls", i, r, want)
		}
	}
}
