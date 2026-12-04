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

// The static extensions under assets/ are what pi actually loads, so a
// string-level assertion cannot cover them: this harness runs the embedded
// bytes in node with a mock pi and a mock fetch, exercising the real module.
// Skipped when node is not installed (the daemon never needs it; pi does).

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
	for i, want := range []struct{ text string }{
		{`unknown action "archive_project": expected create_project, list_projects, update_project or delete_project`},
		{`unknown action "": expected create_project, list_projects, update_project or delete_project`},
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
