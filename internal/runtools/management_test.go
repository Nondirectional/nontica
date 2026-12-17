package runtools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	mgmtTestProjectA = "22222222-2222-4222-8222-222222222222"
	mgmtTestProjectB = "33333333-3333-4333-8333-333333333333"
	mgmtTestAgentA   = "44444444-4444-4444-8444-444444444444"
	mgmtTestAgentB   = "55555555-5555-4555-8555-555555555555"
)

type mgmtTestCall struct {
	Method string
	Path   string
	Body   map[string]any
}

type mgmtTestAPI struct {
	calls   []mgmtTestCall
	respond func(mgmtTestCall) (json.RawMessage, error)
}

func (m *mgmtTestAPI) call(_ context.Context, method, path string, body map[string]any) (json.RawMessage, error) {
	call := mgmtTestCall{Method: method, Path: path, Body: body}
	m.calls = append(m.calls, call)
	if m.respond == nil {
		return nil, errors.New("unexpected API call")
	}
	return m.respond(call)
}

func mgmtTestScope() Scope {
	return Scope{
		WorkspaceID: "11111111-1111-4111-8111-111111111111",
		ProjectID:   mgmtTestProjectA,
		AgentID:     mgmtTestAgentA,
		Source:      "api",
	}
}

func mgmtTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal mock response: %v", err)
	}
	return raw
}

func mgmtTestAssertCall(t *testing.T, api *mgmtTestAPI, method, path string) {
	t.Helper()
	if len(api.calls) != 1 {
		t.Fatalf("calls = %d (%+v), want 1", len(api.calls), api.calls)
	}
	call := api.calls[0]
	if call.Method != method || call.Path != path {
		t.Fatalf("call = %s %s, want %s %s", call.Method, call.Path, method, path)
	}
}

func mgmtTestAssertBody(t *testing.T, got, want map[string]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %#v, want %#v", got, want)
	}
}

func mgmtTestAssertError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want %q", want)
	}
	if err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}

func TestManagementListProjects(t *testing.T) {
	scope := mgmtTestScope()
	api := &mgmtTestAPI{}
	api.respond = func(call mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"projects": []map[string]any{
			{"id": mgmtTestProjectA, "name": "Alpha", "root_path": "/work/alpha"},
			{"id": mgmtTestProjectB, "name": "Beta", "root_path": "/work/beta"},
		}}), nil
	}
	text, err := Management(context.Background(), scope, "list_projects", nil, api.call)
	if err != nil {
		t.Fatalf("list_projects: %v", err)
	}
	mgmtTestAssertCall(t, api, "GET", "/projects")
	if api.calls[0].Body != nil {
		t.Fatalf("list_projects body = %#v, want nil", api.calls[0].Body)
	}
	want := mgmtTestProjectA + " — Alpha — /work/alpha (current)\n" +
		mgmtTestProjectB + " — Beta — /work/beta"
	if text != want {
		t.Fatalf("list_projects text = %q, want %q", text, want)
	}

	emptyAPI := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"projects": []any{}}), nil
	}}
	text, err = Management(context.Background(), scope, "list_projects", map[string]any{}, emptyAPI.call)
	if err != nil {
		t.Fatalf("list_projects empty: %v", err)
	}
	if text != "No projects in this workspace yet." {
		t.Fatalf("list_projects empty text = %q", text)
	}
}

func TestManagementCreateProject(t *testing.T) {
	scope := mgmtTestScope()
	api := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":        mgmtTestProjectB,
			"name":      "Gamma",
			"root_path": "/work/gamma",
		}), nil
	}}
	text, err := Management(context.Background(), scope, "create_project", map[string]any{
		"name":        " Gamma ",
		"root_path":   " /work/gamma ",
		"instruction": "rules",
	}, api.call)
	if err != nil {
		t.Fatalf("create_project: %v", err)
	}
	mgmtTestAssertCall(t, api, "POST", "/projects")
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"name":             "Gamma",
		"root_path":        "/work/gamma",
		"instruction":      "rules",
		"default_agent_id": mgmtTestAgentA,
	})
	want := `Created project ` + mgmtTestProjectB + ` ("Gamma", root /work/gamma) in this workspace. See it in the Projects page; a new conversation under it starts on that directory.`
	if text != want {
		t.Fatalf("create_project text = %q, want %q", text, want)
	}

	noInstruction := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":        mgmtTestProjectB,
			"name":      "Delta",
			"root_path": "/work/delta",
		}), nil
	}}
	if _, err = Management(context.Background(), scope, "create_project", map[string]any{
		"name":      "Delta",
		"root_path": "/work/delta",
	}, noInstruction.call); err != nil {
		t.Fatalf("create_project without instruction: %v", err)
	}
	mgmtTestAssertBody(t, noInstruction.calls[0].Body, map[string]any{
		"name":             "Delta",
		"root_path":        "/work/delta",
		"instruction":      "",
		"default_agent_id": mgmtTestAgentA,
	})
}

func TestManagementUpdateProject(t *testing.T) {
	api := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":        mgmtTestProjectB,
			"name":      "Beta2",
			"root_path": "/work/beta",
		}), nil
	}}
	text, err := Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id":  mgmtTestProjectB,
		"instruction": "",
	}, api.call)
	if err != nil {
		t.Fatalf("update_project clear instruction: %v", err)
	}
	mgmtTestAssertCall(t, api, "PATCH", "/projects/"+mgmtTestProjectB)
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{"instruction": ""})
	want := `Updated project ` + mgmtTestProjectB + ` ("Beta2", root /work/beta); instruction cleared.`
	if text != want {
		t.Fatalf("update_project text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":        mgmtTestProjectB,
			"name":      "Renamed",
			"root_path": "/work/renamed",
		}), nil
	}}
	text, err = Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id":  " " + mgmtTestProjectB + " ",
		"name":        " Renamed ",
		"root_path":   " /work/renamed ",
		"instruction": "  ",
	}, api.call)
	if err != nil {
		t.Fatalf("update_project all fields: %v", err)
	}
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"name":        "Renamed",
		"root_path":   "/work/renamed",
		"instruction": "  ",
	})
	if !strings.HasSuffix(text, "; instruction cleared.") {
		t.Fatalf("update_project whitespace instruction text = %q", text)
	}

	api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":        mgmtTestProjectB,
			"name":      "Beta",
			"root_path": "/work/beta",
		}), nil
	}}
	text, err = Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id":  mgmtTestProjectB,
		"instruction": "new rules",
	}, api.call)
	if err != nil {
		t.Fatalf("update_project instruction: %v", err)
	}
	if !strings.HasSuffix(text, "; instruction updated.") {
		t.Fatalf("update_project updated text = %q", text)
	}

	api = &mgmtTestAPI{}
	_, err = Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id": mgmtTestProjectB,
	}, api.call)
	mgmtTestAssertError(t, err, "nothing to update: pass name, root_path or instruction")
	if len(api.calls) != 0 {
		t.Fatalf("nothing-to-update calls = %+v, want none", api.calls)
	}

	_, err = Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id": mgmtTestProjectB,
		"name":       "   ",
	}, api.call)
	mgmtTestAssertError(t, err, "name must not be empty")
	_, err = Management(context.Background(), mgmtTestScope(), "update_project", map[string]any{
		"project_id": mgmtTestProjectB,
		"root_path":  " ",
	}, api.call)
	mgmtTestAssertError(t, err, "root_path must not be empty")
	if len(api.calls) != 0 {
		t.Fatalf("empty update calls = %+v, want none", api.calls)
	}
}

func TestManagementDeleteProject(t *testing.T) {
	for _, source := range []string{"api", "cli"} {
		scope := mgmtTestScope()
		scope.Source = source
		api := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
			return nil, nil
		}}
		text, err := Management(context.Background(), scope, "delete_project", map[string]any{
			"project_id": mgmtTestProjectB,
			"confirm":    true,
		}, api.call)
		if err != nil {
			t.Fatalf("delete_project source %s: %v", source, err)
		}
		mgmtTestAssertCall(t, api, "DELETE", "/projects/"+mgmtTestProjectB)
		if api.calls[0].Body != nil {
			t.Fatalf("delete_project body = %#v, want nil", api.calls[0].Body)
		}
		if want := "Deleted project " + mgmtTestProjectB + "."; text != want {
			t.Fatalf("delete_project text = %q, want %q", text, want)
		}
	}

	api := &mgmtTestAPI{}
	for _, tc := range []struct {
		name   string
		source string
		input  map[string]any
		want   string
	}{
		{
			name:   "missing confirm",
			source: "api",
			input:  map[string]any{"project_id": mgmtTestProjectB},
			want:   "delete_project requires confirm: true after the user confirms",
		},
		{
			name:   "false confirm",
			source: "api",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": false},
			want:   "delete_project requires confirm: true after the user confirms",
		},
		{
			name:   "string confirm",
			source: "api",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": "true"},
			want:   "delete_project requires confirm: true after the user confirms",
		},
		{
			name:   "auto source",
			source: "auto",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": true},
			want:   "delete_project requires a human api or cli source",
		},
		{
			name:   "empty source",
			source: "",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": true},
			want:   "delete_project requires a human api or cli source",
		},
		{
			name:   "human label is not api or cli",
			source: "human",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": true},
			want:   "delete_project requires a human api or cli source",
		},
		{
			name:   "missing id",
			source: "api",
			input:  map[string]any{"confirm": true},
			want:   "delete_project requires: project_id (string)",
		},
		{
			name:   "invalid uuid",
			source: "api",
			input:  map[string]any{"project_id": "not-a-uuid", "confirm": true},
			want:   "project_id must be a UUID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := mgmtTestScope()
			scope.Source = tc.source
			_, err := Management(context.Background(), scope, "delete_project", tc.input, api.call)
			mgmtTestAssertError(t, err, tc.want)
		})
	}
	if len(api.calls) != 0 {
		t.Fatalf("rejected delete_project calls = %+v, want none", api.calls)
	}
}

func TestManagementCreateAgent(t *testing.T) {
	scope := mgmtTestScope()
	api := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":         mgmtTestAgentB,
			"name":       "reviewer",
			"project_id": mgmtTestProjectA,
		}), nil
	}}
	text, err := Management(context.Background(), scope, "create_agent", map[string]any{
		"name":                 "reviewer",
		"model":                "m",
		"thinking_level":       "high",
		"instruction":          "be brief",
		"max_concurrent_tasks": float64(2),
		"followup_suggestions": true,
		"provider":             "codex",
	}, api.call)
	if err != nil {
		t.Fatalf("create_agent: %v", err)
	}
	mgmtTestAssertCall(t, api, "POST", "/agents")
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"name":                 "reviewer",
		"model":                "m",
		"thinking_level":       "high",
		"instruction":          "be brief",
		"max_concurrent_tasks": 2,
		"followup_suggestions": true,
		"project_id":           mgmtTestProjectA,
		"provider":             "codex",
	})
	want := "Created agent " + mgmtTestAgentB + " — reviewer (project " + mgmtTestProjectA + "). Adjust it with update_agent."
	if text != want {
		t.Fatalf("create_agent text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{
			"id":         mgmtTestAgentB,
			"name":       "t",
			"project_id": mgmtTestProjectB,
		}), nil
	}}
	if _, err = Management(context.Background(), scope, "create_agent", map[string]any{
		"name":                 "t",
		"project_id":           " " + mgmtTestProjectB + " ",
		"max_concurrent_tasks": "3",
		"provider":             "pi",
	}, api.call); err != nil {
		t.Fatalf("create_agent explicit project: %v", err)
	}
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"name":                 "t",
		"project_id":           mgmtTestProjectB,
		"max_concurrent_tasks": 3,
		"provider":             "pi",
	})

	for _, provider := range []any{nil, ""} {
		api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
			return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB, "name": "t"}), nil
		}}
		input := map[string]any{"name": "t"}
		if provider != nil {
			input["provider"] = provider
		}
		if _, err = Management(context.Background(), scope, "create_agent", input, api.call); err != nil {
			t.Fatalf("create_agent provider %#v: %v", provider, err)
		}
		if _, has := api.calls[0].Body["provider"]; has {
			t.Fatalf("create_agent provider %#v body must omit provider: %#v", provider, api.calls[0].Body)
		}
	}

	projectless := mgmtTestScope()
	projectless.ProjectID = ""
	for _, input := range []map[string]any{
		{"name": "t"},
		{"name": "t", "project_id": ""},
		{"name": "t", "project_id": "   "},
	} {
		api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
			return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB, "name": "t"}), nil
		}}
		text, err = Management(context.Background(), projectless, "create_agent", input, api.call)
		if err != nil {
			t.Fatalf("projectless create_agent: %v", err)
		}
		if _, has := api.calls[0].Body["project_id"]; has {
			t.Fatalf("projectless create_agent body must omit project_id: %#v", api.calls[0].Body)
		}
		want = "Created agent " + mgmtTestAgentB + " — t (workspace-level). Adjust it with update_agent."
		if text != want {
			t.Fatalf("projectless create_agent text = %q, want %q", text, want)
		}
	}
}

func TestManagementListAgents(t *testing.T) {
	scope := mgmtTestScope()
	api := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		switch call.Path {
		case "/agents":
			return mgmtTestJSON(t, map[string]any{"agents": []map[string]any{
				{
					"id":                   mgmtTestAgentB,
					"name":                 "nino",
					"system_key":           "nino",
					"model":                "x",
					"thinking_level":       "low",
					"max_concurrent_tasks": 1,
					"project_id":           mgmtTestProjectA,
				},
				{
					"id":                   mgmtTestAgentA,
					"name":                 "worker",
					"max_concurrent_tasks": 2,
				},
			}}), nil
		case "/projects":
			return mgmtTestJSON(t, map[string]any{"projects": []map[string]any{
				{"id": mgmtTestProjectA, "name": "Alpha", "root_path": "/work/alpha"},
			}}), nil
		default:
			return nil, errors.New("unexpected path " + call.Path)
		}
	}}
	text, err := Management(context.Background(), scope, "list_agents", nil, api.call)
	if err != nil {
		t.Fatalf("list_agents: %v", err)
	}
	if len(api.calls) != 2 {
		t.Fatalf("list_agents calls = %+v, want agents + projects", api.calls)
	}
	if api.calls[0].Method != "GET" || api.calls[0].Path != "/agents" ||
		api.calls[1].Method != "GET" || api.calls[1].Path != "/projects" {
		t.Fatalf("list_agents calls = %+v", api.calls)
	}
	want := mgmtTestAgentB + " — nino — model=x thinking=low max=1 — project Alpha (workspace agent)\n" +
		mgmtTestAgentA + " — worker — model=(default) thinking=(default) max=2 (current)"
	if text != want {
		t.Fatalf("list_agents text = %q, want %q", text, want)
	}

	emptyAPI := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"agents": []any{}}), nil
	}}
	text, err = Management(context.Background(), scope, "list_agents", map[string]any{}, emptyAPI.call)
	if err != nil {
		t.Fatalf("list_agents empty: %v", err)
	}
	if text != "No agents in this workspace." {
		t.Fatalf("list_agents empty text = %q", text)
	}
	mgmtTestAssertCall(t, emptyAPI, "GET", "/agents")

	failingProjects := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
		if call.Path == "/agents" {
			return mgmtTestJSON(t, map[string]any{"agents": []map[string]any{
				{"id": mgmtTestAgentB, "name": "bound", "project_id": mgmtTestProjectB, "max_concurrent_tasks": 1},
			}}), nil
		}
		return nil, errors.New("projects unavailable")
	}}
	text, err = Management(context.Background(), scope, "list_agents", nil, failingProjects.call)
	if err != nil {
		t.Fatalf("list_agents with failing projects: %v", err)
	}
	want = mgmtTestAgentB + " — bound — model=(default) thinking=(default) max=1 — project " + mgmtTestProjectB
	if text != want {
		t.Fatalf("list_agents fallback text = %q, want %q", text, want)
	}
}

func TestManagementUpdateAgent(t *testing.T) {
	api := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB}), nil
	}}
	text, err := Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
		"agent_id":    mgmtTestAgentB,
		"model":       "",
		"instruction": "new",
	}, api.call)
	if err != nil {
		t.Fatalf("update_agent: %v", err)
	}
	mgmtTestAssertCall(t, api, "PATCH", "/agents/"+mgmtTestAgentB)
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"model":       "",
		"instruction": "new",
	})
	want := "Updated agent " + mgmtTestAgentB + "; model cleared; instruction updated."
	if text != want {
		t.Fatalf("update_agent text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB}), nil
	}}
	text, err = Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
		"agent_id":             mgmtTestAgentB,
		"name":                 "renamed",
		"model":                "m2",
		"thinking_level":       "medium",
		"instruction":          "updated",
		"max_concurrent_tasks": float64(3),
		"followup_suggestions": false,
		"project_id":           mgmtTestProjectB,
	}, api.call)
	if err != nil {
		t.Fatalf("update_agent all fields: %v", err)
	}
	mgmtTestAssertBody(t, api.calls[0].Body, map[string]any{
		"name":                 "renamed",
		"model":                "m2",
		"thinking_level":       "medium",
		"instruction":          "updated",
		"max_concurrent_tasks": 3,
		"followup_suggestions": false,
		"project_id":           mgmtTestProjectB,
	})
	want = "Updated agent " + mgmtTestAgentB +
		"; name updated; model updated; thinking_level updated; instruction updated" +
		"; max_concurrent_tasks=3; followup_suggestions=false; project " + mgmtTestProjectB + "."
	if text != want {
		t.Fatalf("update_agent all text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB}), nil
	}}
	text, err = Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
		"agent_id":       mgmtTestAgentB,
		"model":          "",
		"thinking_level": "",
		"instruction":    "",
		"project_id":     "",
	}, api.call)
	if err != nil {
		t.Fatalf("update_agent clears: %v", err)
	}
	want = "Updated agent " + mgmtTestAgentB +
		"; model cleared; thinking_level cleared; instruction cleared; project unbound."
	if text != want {
		t.Fatalf("update_agent clears text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
		return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB}), nil
	}}
	text, err = Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
		"agent_id": mgmtTestAgentB,
		"name":     "renamed",
	}, api.call)
	if err != nil {
		t.Fatalf("update_agent name only: %v", err)
	}
	if want = "Updated agent " + mgmtTestAgentB + "; name updated."; text != want {
		t.Fatalf("update_agent name only text = %q, want %q", text, want)
	}

	api = &mgmtTestAPI{}
	_, err = Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
		"agent_id": mgmtTestAgentB,
	}, api.call)
	mgmtTestAssertError(t, err, "nothing to update: pass name, model, thinking_level, instruction, max_concurrent_tasks, followup_suggestions or project_id")
	if len(api.calls) != 0 {
		t.Fatalf("nothing-to-update calls = %+v, want none", api.calls)
	}
}

func TestManagementDeleteAgent(t *testing.T) {
	for _, source := range []string{"api", "cli"} {
		scope := mgmtTestScope()
		scope.Source = source
		api := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
			return nil, nil
		}}
		text, err := Management(context.Background(), scope, "delete_agent", map[string]any{
			"agent_id": mgmtTestAgentB,
			"confirm":  true,
		}, api.call)
		if err != nil {
			t.Fatalf("delete_agent source %s: %v", source, err)
		}
		mgmtTestAssertCall(t, api, "DELETE", "/agents/"+mgmtTestAgentB)
		if api.calls[0].Body != nil {
			t.Fatalf("delete_agent body = %#v, want nil", api.calls[0].Body)
		}
		if want := "Deleted agent " + mgmtTestAgentB + "."; text != want {
			t.Fatalf("delete_agent text = %q, want %q", text, want)
		}
	}

	api := &mgmtTestAPI{}
	for _, tc := range []struct {
		name   string
		source string
		input  map[string]any
		want   string
	}{
		{
			name:   "missing confirm",
			source: "api",
			input:  map[string]any{"agent_id": mgmtTestAgentB},
			want:   "delete_agent requires confirm: true after the user confirms",
		},
		{
			name:   "false confirm",
			source: "api",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "confirm": false},
			want:   "delete_agent requires confirm: true after the user confirms",
		},
		{
			name:   "auto source",
			source: "auto",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "confirm": true},
			want:   "delete_agent requires a human api or cli source",
		},
		{
			name:   "missing id",
			source: "api",
			input:  map[string]any{"confirm": true},
			want:   "delete_agent requires: agent_id (string)",
		},
		{
			name:   "invalid uuid",
			source: "api",
			input:  map[string]any{"agent_id": "not-a-uuid", "confirm": true},
			want:   "agent_id must be a UUID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := mgmtTestScope()
			scope.Source = tc.source
			_, err := Management(context.Background(), scope, "delete_agent", tc.input, api.call)
			mgmtTestAssertError(t, err, tc.want)
		})
	}
	if len(api.calls) != 0 {
		t.Fatalf("rejected delete_agent calls = %+v, want none", api.calls)
	}
}

func TestManagementAgentWhitelist(t *testing.T) {
	api := &mgmtTestAPI{}
	for _, key := range []string{
		"mcp", "mcp_enabled", "mcp_inherit_pi", "extensions_inherit_pi", "skills", "runtime_id",
	} {
		for _, action := range []string{"create_agent", "update_agent"} {
			input := map[string]any{key: "x"}
			if action == "create_agent" {
				input["name"] = "x"
			} else {
				input["agent_id"] = mgmtTestAgentB
			}
			_, err := Management(context.Background(), mgmtTestScope(), action, input, api.call)
			mgmtTestAssertError(t, err, action+": "+key+" is not settable through this tool")
		}
	}
	for _, action := range []string{"create_agent", "update_agent"} {
		input := map[string]any{"skills": nil}
		if action == "create_agent" {
			input["name"] = "x"
		} else {
			input["agent_id"] = mgmtTestAgentB
		}
		_, err := Management(context.Background(), mgmtTestScope(), action, input, api.call)
		mgmtTestAssertError(t, err, action+": skills is not settable through this tool")
	}
	for _, provider := range []any{"pi", "codex", "", nil} {
		_, err := Management(context.Background(), mgmtTestScope(), "update_agent", map[string]any{
			"agent_id": mgmtTestAgentB,
			"provider": provider,
		}, api.call)
		mgmtTestAssertError(t, err, "update_agent: provider is not settable through this tool")
	}
	if len(api.calls) != 0 {
		t.Fatalf("whitelist rejection calls = %+v, want none", api.calls)
	}

	for _, level := range []string{"off", "minimal", "low", "medium", "high", "xhigh", ""} {
		api = &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
			return mgmtTestJSON(t, map[string]any{"id": mgmtTestAgentB, "name": "x"}), nil
		}}
		_, err := Management(context.Background(), mgmtTestScope(), "create_agent", map[string]any{
			"name":           "x",
			"thinking_level": level,
		}, api.call)
		if err != nil {
			t.Fatalf("thinking_level %q: %v", level, err)
		}
	}
	for _, action := range []string{"create_agent", "update_agent"} {
		input := map[string]any{"thinking_level": "ultra"}
		if action == "create_agent" {
			input["name"] = "x"
		} else {
			input["agent_id"] = mgmtTestAgentB
		}
		api = &mgmtTestAPI{}
		_, err := Management(context.Background(), mgmtTestScope(), action, input, api.call)
		mgmtTestAssertError(t, err, `thinking_level must be one of off, minimal, low, medium, high, xhigh (or "" to clear)`)
		if len(api.calls) != 0 {
			t.Fatalf("%s invalid thinking_level calls = %+v, want none", action, api.calls)
		}
	}
}

func TestManagementProviderValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider any
		want     string
	}{
		{name: "unknown string", provider: "gemini", want: "provider must be one of pi, codex"},
		{name: "blank", provider: " ", want: "provider must be one of pi, codex"},
		{name: "padded", provider: " pi ", want: "provider must be one of pi, codex"},
		{name: "wrong case", provider: "Codex", want: "provider must be one of pi, codex"},
		{name: "number", provider: 123, want: "create_agent: provider must be a string"},
		{name: "bool", provider: true, want: "create_agent: provider must be a string"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &mgmtTestAPI{}
			_, err := Management(context.Background(), mgmtTestScope(), "create_agent", map[string]any{
				"name":     "x",
				"provider": tc.provider,
			}, api.call)
			mgmtTestAssertError(t, err, tc.want)
			if len(api.calls) != 0 {
				t.Fatalf("invalid provider calls = %+v, want none", api.calls)
			}
		})
	}
}

func TestManagementPathUUIDProtection(t *testing.T) {
	badIDs := []string{
		"not-a-uuid",
		"../issues",
		"../../other/workspace",
		"id/../../x",
		"id?x=1",
		"id#frag",
		"00000000-0000-0000-0000-000000000000/extra",
	}
	for _, rawID := range badIDs {
		for _, action := range []string{"update_project", "delete_project", "update_agent", "delete_agent"} {
			input := map[string]any{
				"confirm": true,
			}
			want := "project_id must be a UUID"
			switch action {
			case "update_project":
				input["project_id"] = rawID
				input["instruction"] = "x"
			case "delete_project":
				input["project_id"] = rawID
			case "update_agent":
				input["agent_id"] = rawID
				input["model"] = "m"
				want = "agent_id must be a UUID"
			case "delete_agent":
				input["agent_id"] = rawID
				want = "agent_id must be a UUID"
			}
			api := &mgmtTestAPI{}
			_, err := Management(context.Background(), mgmtTestScope(), action, input, api.call)
			mgmtTestAssertError(t, err, want)
			if len(api.calls) != 0 {
				t.Fatalf("%s with %q calls = %+v, want none", action, rawID, api.calls)
			}
		}
	}

	// Non-canonical but valid UUIDs are normalised before they enter a path.
	noHyphens := strings.ReplaceAll(strings.ToUpper(mgmtTestProjectB), "-", "")
	for _, tc := range []struct {
		action string
		input  map[string]any
		method string
		path   string
		body   any
	}{
		{
			action: "update_project",
			input:  map[string]any{"project_id": noHyphens, "instruction": "x"},
			method: "PATCH",
			path:   "/projects/" + mgmtTestProjectB,
			body:   mgmtTestJSON(t, map[string]any{"id": mgmtTestProjectB, "name": "B", "root_path": "/b"}),
		},
		{
			action: "delete_project",
			input:  map[string]any{"project_id": noHyphens, "confirm": true},
			method: "DELETE",
			path:   "/projects/" + mgmtTestProjectB,
		},
		{
			action: "update_agent",
			input:  map[string]any{"agent_id": noHyphens, "model": "m"},
			method: "PATCH",
			path:   "/agents/" + mgmtTestProjectB,
			body:   mgmtTestJSON(t, map[string]any{}),
		},
		{
			action: "delete_agent",
			input:  map[string]any{"agent_id": noHyphens, "confirm": true},
			method: "DELETE",
			path:   "/agents/" + mgmtTestProjectB,
		},
	} {
		api := &mgmtTestAPI{respond: func(call mgmtTestCall) (json.RawMessage, error) {
			if tc.body != nil {
				return tc.body.(json.RawMessage), nil
			}
			return nil, nil
		}}
		if _, err := Management(context.Background(), mgmtTestScope(), tc.action, tc.input, api.call); err != nil {
			t.Fatalf("%s canonical UUID: %v", tc.action, err)
		}
		mgmtTestAssertCall(t, api, tc.method, tc.path)
	}
}

func TestManagementValidation(t *testing.T) {
	api := &mgmtTestAPI{}
	for _, tc := range []struct {
		name   string
		action string
		input  map[string]any
		want   string
	}{
		{
			name:   "create_project missing name",
			action: "create_project",
			input:  map[string]any{"root_path": "/w"},
			want:   "create_project requires: name (string), root_path (string)",
		},
		{
			name:   "create_project missing root",
			action: "create_project",
			input:  map[string]any{"name": "P"},
			want:   "create_project requires: name (string), root_path (string)",
		},
		{
			name:   "create_project instruction type",
			action: "create_project",
			input:  map[string]any{"name": "P", "root_path": "/w", "instruction": 1},
			want:   "create_project: instruction must be a string",
		},
		{
			name:   "update_project missing id",
			action: "update_project",
			input:  map[string]any{"instruction": "x"},
			want:   "update_project requires: project_id (string)",
		},
		{
			name:   "update_project types",
			action: "update_project",
			input:  map[string]any{"project_id": mgmtTestProjectB, "name": 1},
			want:   "update_project: name, root_path and instruction must be strings",
		},
		{
			name:   "delete_project missing id",
			action: "delete_project",
			input:  map[string]any{"confirm": true},
			want:   "delete_project requires: project_id (string)",
		},
		{
			name:   "create_agent missing name",
			action: "create_agent",
			input:  map[string]any{},
			want:   "create_agent requires: name (string)",
		},
		{
			name:   "create_agent string types",
			action: "create_agent",
			input:  map[string]any{"name": "x", "model": 1},
			want:   "create_agent: model, thinking_level and instruction must be strings",
		},
		{
			name:   "create_agent project type",
			action: "create_agent",
			input:  map[string]any{"name": "x", "project_id": 123},
			want:   "create_agent: project_id must be a string",
		},
		{
			name:   "create_agent max zero",
			action: "create_agent",
			input:  map[string]any{"name": "x", "max_concurrent_tasks": 0},
			want:   "create_agent: max_concurrent_tasks must be an integer >= 1",
		},
		{
			name:   "create_agent max empty string",
			action: "create_agent",
			input:  map[string]any{"name": "x", "max_concurrent_tasks": ""},
			want:   "create_agent: max_concurrent_tasks must be an integer >= 1",
		},
		{
			name:   "create_agent max bool",
			action: "create_agent",
			input:  map[string]any{"name": "x", "max_concurrent_tasks": true},
			want:   "create_agent: max_concurrent_tasks must be an integer >= 1",
		},
		{
			name:   "create_agent max fraction",
			action: "create_agent",
			input:  map[string]any{"name": "x", "max_concurrent_tasks": 2.5},
			want:   "create_agent: max_concurrent_tasks must be an integer >= 1",
		},
		{
			name:   "create_agent followup string",
			action: "create_agent",
			input:  map[string]any{"name": "x", "followup_suggestions": "false"},
			want:   "create_agent: followup_suggestions must be a boolean",
		},
		{
			name:   "update_agent missing id",
			action: "update_agent",
			input:  map[string]any{"model": "m"},
			want:   "update_agent requires: agent_id (string)",
		},
		{
			name:   "update_agent string types",
			action: "update_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "instruction": []any{"x"}},
			want:   "update_agent: name, model, thinking_level and instruction must be strings",
		},
		{
			name:   "update_agent project type",
			action: "update_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "project_id": 123},
			want:   "update_agent: project_id must be a string",
		},
		{
			name:   "update_agent max zero",
			action: "update_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "max_concurrent_tasks": 0},
			want:   "update_agent: max_concurrent_tasks must be an integer >= 1",
		},
		{
			name:   "update_agent followup number",
			action: "update_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "followup_suggestions": 0},
			want:   "update_agent: followup_suggestions must be a boolean",
		},
		{
			name:   "delete_agent missing id",
			action: "delete_agent",
			input:  map[string]any{"confirm": true},
			want:   "delete_agent requires: agent_id (string)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Management(context.Background(), mgmtTestScope(), tc.action, tc.input, api.call)
			mgmtTestAssertError(t, err, tc.want)
		})
	}
	if len(api.calls) != 0 {
		t.Fatalf("validation rejection calls = %+v, want none", api.calls)
	}
}

func TestManagementUnknownAction(t *testing.T) {
	api := &mgmtTestAPI{}
	const expected = "create_project, list_projects, update_project, delete_project, create_agent, list_agents, update_agent, delete_agent, list_issues, update_issue or get_task"
	for _, action := range []string{"archive_project", ""} {
		_, err := Management(context.Background(), mgmtTestScope(), action, map[string]any{}, api.call)
		mgmtTestAssertError(t, err, `unknown action "`+action+`": expected `+expected)
	}
	if len(api.calls) != 0 {
		t.Fatalf("unknown action calls = %+v, want none", api.calls)
	}
}

func TestManagementAPIErrorPropagation(t *testing.T) {
	serverErr := errors.New("nontica server returned 409: project has active tasks")
	for _, tc := range []struct {
		action string
		input  map[string]any
	}{
		{
			action: "list_projects",
			input:  map[string]any{},
		},
		{
			action: "create_project",
			input:  map[string]any{"name": "P", "root_path": "/p"},
		},
		{
			action: "update_project",
			input:  map[string]any{"project_id": mgmtTestProjectB, "instruction": "x"},
		},
		{
			action: "delete_project",
			input:  map[string]any{"project_id": mgmtTestProjectB, "confirm": true},
		},
		{
			action: "list_agents",
			input:  map[string]any{},
		},
		{
			action: "create_agent",
			input:  map[string]any{"name": "x"},
		},
		{
			action: "update_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "model": "m"},
		},
		{
			action: "delete_agent",
			input:  map[string]any{"agent_id": mgmtTestAgentB, "confirm": true},
		},
	} {
		t.Run(tc.action, func(t *testing.T) {
			api := &mgmtTestAPI{respond: func(mgmtTestCall) (json.RawMessage, error) {
				return nil, serverErr
			}}
			_, err := Management(context.Background(), mgmtTestScope(), tc.action, tc.input, api.call)
			if !errors.Is(err, serverErr) || err.Error() != serverErr.Error() {
				t.Fatalf("error = %v, want %v", err, serverErr)
			}
		})
	}
}
