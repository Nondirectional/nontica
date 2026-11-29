package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// fakeAPI answers the handful of routes the CLI resolvers touch and records
// every request path so tests can assert which lookup was made.
type fakeAPI struct {
	workspaces []workspaceView
	projects   map[string][]projectView // workspace id → projects
	agents     map[string][]agentView   // workspace id → agents
	paths      []string
	status     map[string]int // path prefix → forced status (0 = 200)
}

func (f *fakeAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": f.workspaces})
	})
	mux.HandleFunc("/api/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		f.paths = append(f.paths, r.Method+" "+r.URL.Path)
		rest := strings.TrimPrefix(r.URL.Path, "/api/workspaces/")
		parts := strings.SplitN(rest, "/", 2)
		for prefix, status := range f.status {
			if status != 0 && strings.HasPrefix(r.URL.Path, prefix) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"forced"}`))
				return
			}
		}
		if len(parts) == 1 {
			for _, ws := range f.workspaces {
				if ws.ID == parts[0] {
					_ = json.NewEncoder(w).Encode(ws)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"workspace not found"}`))
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_ = json.NewEncoder(w).Encode(map[string]any{"projects": f.projects[parts[0]]})
		case strings.HasSuffix(r.URL.Path, "/agents"):
			_ = json.NewEncoder(w).Encode(map[string]any{"agents": f.agents[parts[0]]})
		case strings.Contains(r.URL.Path, "/projects/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			for _, p := range f.projects[parts[0]] {
				if p.ID == id {
					_ = json.NewEncoder(w).Encode(p)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"project not found"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	return mux
}

func newFakeClient(t *testing.T, f *fakeAPI) *apiClient {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	return newAPIClientFor(srv.URL, "")
}

func TestResolveWorkspaceRefAutoSelectAndErrors(t *testing.T) {
	ctx := context.Background()

	// No workspace → actionable error.
	f := &fakeAPI{}
	if _, err := resolveWorkspaceRef(ctx, newFakeClient(t, f), ""); err == nil || !strings.Contains(err.Error(), "nontica workspace create") {
		t.Fatalf("empty server: err = %v", err)
	}

	// Exactly one → auto-selected.
	f = &fakeAPI{workspaces: []workspaceView{{ID: "11111111-1111-1111-1111-111111111111", Name: "solo"}}}
	ws, err := resolveWorkspaceRef(ctx, newFakeClient(t, f), "")
	if err != nil || ws.Name != "solo" {
		t.Fatalf("auto-select: ws = %+v, err = %v", ws, err)
	}

	// Several → error listing candidates.
	f = &fakeAPI{workspaces: []workspaceView{
		{ID: "11111111-1111-1111-1111-111111111111", Name: "alpha"},
		{ID: "22222222-2222-2222-2222-222222222222", Name: "beta"},
	}}
	_, err = resolveWorkspaceRef(ctx, newFakeClient(t, f), "")
	if err == nil || !strings.Contains(err.Error(), "--workspace") || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("several: err = %v", err)
	}
}

func TestResolveWorkspaceRefByUUIDAndName(t *testing.T) {
	ctx := context.Background()
	f := &fakeAPI{workspaces: []workspaceView{
		{ID: "11111111-1111-1111-1111-111111111111", Name: "alpha"},
		{ID: "22222222-2222-2222-2222-222222222222", Name: "beta"},
	}}
	client := newFakeClient(t, f)

	ws, err := resolveWorkspaceRef(ctx, client, "22222222-2222-2222-2222-222222222222")
	if err != nil || ws.Name != "beta" {
		t.Fatalf("by uuid: ws = %+v, err = %v", ws, err)
	}
	// A UUID goes straight to GET /api/workspaces/{id}, never the list.
	for _, p := range f.paths {
		if p == "GET /api/workspaces" {
			t.Fatalf("uuid lookup must not list workspaces; paths = %v", f.paths)
		}
	}

	ws, err = resolveWorkspaceRef(ctx, client, "alpha")
	if err != nil || ws.ID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("by name: ws = %+v, err = %v", ws, err)
	}
	_, err = resolveWorkspaceRef(ctx, client, "gamma")
	if err == nil || !strings.Contains(err.Error(), `"gamma" not found`) || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("unknown name: err = %v", err)
	}
	_, err = resolveWorkspaceRef(ctx, client, "33333333-3333-3333-3333-333333333333")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unknown uuid: err = %v", err)
	}
}

func TestWorkspaceRefFromCmdFlagBeatsEnv(t *testing.T) {
	t.Setenv(workspaceEnvVar, "from-env")
	cmd := newTaskListCmd()
	cmd.PersistentFlags().String("workspace", "", "")
	if err := cmd.ParseFlags([]string{"--workspace", " from-flag "}); err != nil {
		t.Fatal(err)
	}
	if got := workspaceRefFromCmd(cmd); got != "from-flag" {
		t.Fatalf("flag: got %q", got)
	}
	cmd = newTaskListCmd()
	cmd.PersistentFlags().String("workspace", "", "")
	if got := workspaceRefFromCmd(cmd); got != "from-env" {
		t.Fatalf("env: got %q", got)
	}
	t.Setenv(workspaceEnvVar, "")
	if got := workspaceRefFromCmd(cmd); got != "" {
		t.Fatalf("none: got %q", got)
	}
}

func TestResolveProjectRef(t *testing.T) {
	ctx := context.Background()
	ws := workspaceView{ID: "w1", Name: "ws"}
	f := &fakeAPI{projects: map[string][]projectView{"w1": {
		{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1", Name: "api", RootPath: "/src/api"},
		{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2", Name: "web", RootPath: "/src/web"},
		{ID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3", Name: "api", RootPath: "/other/api"},
	}}}
	client := newFakeClient(t, f)

	if p, err := resolveProjectRef(ctx, client, ws, "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2"); err != nil || p.Name != "web" {
		t.Fatalf("by uuid: p = %+v, err = %v", p, err)
	}
	if p, err := resolveProjectRef(ctx, client, ws, "/src/web"); err != nil || p.ID != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2" {
		t.Fatalf("by root_path: p = %+v, err = %v", p, err)
	}
	_, err := resolveProjectRef(ctx, client, ws, "api")
	if err == nil || !strings.Contains(err.Error(), "several projects are named") {
		t.Fatalf("ambiguous name: err = %v", err)
	}
	_, err = resolveProjectRef(ctx, client, ws, "nope")
	if err == nil || !strings.Contains(err.Error(), `"nope" not found`) || !strings.Contains(err.Error(), "/src/api") {
		t.Fatalf("unknown: err = %v", err)
	}
	empty := newFakeClient(t, &fakeAPI{})
	_, err = resolveProjectRef(ctx, empty, ws, "nope")
	if err == nil || !strings.Contains(err.Error(), "nontica project create") {
		t.Fatalf("no projects: err = %v", err)
	}
}

func TestResolveAgentIDInWorkspace(t *testing.T) {
	ctx := context.Background()
	f := &fakeAPI{agents: map[string][]agentView{"w1": {{ID: "a1", Name: "reviewer"}}}}
	client := newFakeClient(t, f)
	if id, err := resolveAgentIDIn(ctx, client, "w1", "reviewer"); err != nil || id != "a1" {
		t.Fatalf("by name: id = %q, err = %v", id, err)
	}
	if id, err := resolveAgentIDIn(ctx, client, "w1", "11111111-1111-1111-1111-111111111111"); err != nil || id != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("by uuid: id = %q, err = %v", id, err)
	}
	if _, err := resolveAgentIDIn(ctx, client, "w1", "ghost"); err == nil || !strings.Contains(err.Error(), "reviewer") {
		t.Fatalf("unknown: err = %v", err)
	}
	if _, err := resolveAgentIDIn(ctx, client, "w2", "ghost"); err == nil || !strings.Contains(err.Error(), "no agents") {
		t.Fatalf("no agents: err = %v", err)
	}
}

func TestBuildProjectUpdateBody(t *testing.T) {
	fs, flags := newProjectUpdateFlagSet(t, "--name", "renamed", "--root-path", "/srv/repo/", "--default-agent", "")
	body, err := buildProjectUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildProjectUpdateBody: %v", err)
	}
	if body["name"] != "renamed" || body["root_path"] != "/srv/repo" {
		t.Fatalf("body = %v", body)
	}
	if v, ok := body["default_agent_id"]; !ok || v != "" {
		t.Fatalf("--default-agent \"\" must clear: body = %v", body)
	}

	fs, flags = newProjectUpdateFlagSet(t, "--root-path", "relative/path")
	_, err2 := buildProjectUpdateBody(fs, flags)
	if err2 == nil || !strings.Contains(err2.Error(), "absolute path") {
		t.Fatalf("relative root_path: err = %v", err)
	}

	fs, flags = newProjectUpdateFlagSet(t, "--clear-context")
	body, err = buildProjectUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("clear-context: %v", err)
	}
	if files, ok := body["context_files"].([]map[string]string); !ok || len(files) != 0 {
		t.Fatalf("--clear-context must send an empty list: %v", body["context_files"])
	}

	fs, flags = newProjectUpdateFlagSet(t, "--clear-context", "--context", "a.txt")
	if _, err := buildProjectUpdateBody(fs, flags); err == nil || !strings.Contains(err.Error(), "不能同时使用") {
		t.Fatalf("clear + context: err = %v", err)
	}

	fs, flags = newProjectUpdateFlagSet(t)
	if _, err := buildProjectUpdateBody(fs, flags); !errors.Is(err, errNoProjectUpdateFields) {
		t.Fatalf("no flags: err = %v", err)
	}
}

func newProjectUpdateFlagSet(t *testing.T, args ...string) (*pflag.FlagSet, projectUpdateFlags) {
	t.Helper()
	var flags projectUpdateFlags
	fs := pflag.NewFlagSet("update", pflag.ContinueOnError)
	fs.StringVar(&flags.name, "name", "", "")
	fs.StringVar(&flags.rootPath, "root-path", "", "")
	fs.StringVar(&flags.defaultAgent, "default-agent", "", "")
	fs.StringVar(&flags.instruction, "instruction", "", "")
	fs.StringVar(&flags.instructionFile, "instruction-file", "", "")
	fs.StringArrayVar(&flags.contextPaths, "context", nil, "")
	fs.BoolVar(&flags.clearContext, "clear-context", false, "")
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	return fs, flags
}

func TestNormalizeRootPath(t *testing.T) {
	cases := map[string]string{
		"  /srv/repo/  ":     "/srv/repo",
		"/srv//repo/../repo": "/srv/repo",
		"relative":           "",
		"":                   "",
	}
	for in, want := range cases {
		if got := normalizeRootPath(in); got != want {
			t.Errorf("normalizeRootPath(%q) = %q, want %q", in, got, want)
		}
	}
}
