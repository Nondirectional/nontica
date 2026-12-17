package runtools

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDispatchRefusesBeforeWorkspaceCall(t *testing.T) {
	deny := func(context.Context, string, string, map[string]any) (json.RawMessage, error) {
		t.Fatal("unauthorized API access")
		return nil, nil
	}
	for _, tc := range []struct{ source, project, name, args string }{
		{"api", "", "nontica_create_issue", `{"title":"a"}`},
		{"api", "p", "nontica_create_issue", `{"title":"a","project_id":"p"}`},
		{"api", "p", "nontica_create_issue", `{"title":"a","description":1}`},
		{"api", "p", "nontica_run_issue", `{"issue_id":"18a1c538-d974-48f4-9196-d328851ab725","agent_id":"fake"}`},
		{"api", "p", "nontica_api", `{"action":"list_agents","workspace_id":"foreign"}`},
		{"api", "p", "nontica_api", `{"action":"list_agents","source":"api"}`},
		{"api", "p", "nontica_api", `{"action":"nontica_create_issue","title":"a"}`},
		{"api", "p", "nontica_api", `{"action":"delete_project","project_id":"18a1c538-d974-48f4-9196-d328851ab725","confirm":"true"}`},
		{"auto", "p", "nontica_api", `{"action":"create_agent","name":"x"}`},
		{"auto", "p", "nontica_create_issue", `{"title":"a"}`},
		{"auto", "p", "nontica_run_issue", `{"issue_id":"18a1c538-d974-48f4-9196-d328851ab725"}`},
		{"auto", "p", "nontica_api", `{"action":"update_issue","issue_id":"18a1c538-d974-48f4-9196-d328851ab725","auto_run":true}`},
		{"unknown", "p", "nontica_api", `{"action":"list_agents"}`},
	} {
		params, err := json.Marshal(map[string]any{"name": tc.name, "arguments": json.RawMessage(tc.args)})
		if err != nil {
			t.Fatal(err)
		}
		if !Call(context.Background(), Scope{Source: tc.source, ProjectID: tc.project}, params, deny).IsError {
			t.Errorf("unexpected success %v", tc)
		}
	}
}

func TestDispatchAcceptsLegacyNumericStrings(t *testing.T) {
	called := false
	api := func(_ context.Context, method, path string, _ map[string]any) (json.RawMessage, error) {
		called = true
		if method != "GET" || path != "/issues?limit=20&offset=0" {
			t.Errorf("unexpected call %s %s", method, path)
		}
		return json.RawMessage(`{"issues":[]}`), nil
	}
	params := json.RawMessage(`{"name":"nontica_api","arguments":{"action":"list_issues","limit":"20","offset":"0"}}`)
	if got := Call(context.Background(), Scope{Source: "auto"}, params, api); got.IsError || !called {
		t.Fatal(got)
	}
}
