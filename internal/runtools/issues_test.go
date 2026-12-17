package runtools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	issueTestWorkspaceID  = "00000000-0000-0000-0000-000000000001"
	issueTestProjectID    = "11111111-1111-1111-1111-111111111111"
	issueTestOtherID      = "22222222-2222-2222-2222-222222222222"
	issueTestAgentID      = "33333333-3333-3333-3333-333333333333"
	issueTestConversation = "44444444-4444-4444-4444-444444444444"
	issueTestTaskID       = "55555555-5555-5555-5555-555555555555"
	issueTestIssueID      = "66666666-6666-6666-6666-666666666666"
	issueTestRunID        = "77777777-7777-7777-7777-777777777777"
	issueTestCreatedID    = "88888888-8888-8888-8888-888888888888"
)

type issueTestCall struct {
	method string
	path   string
	body   map[string]any
}

type issueTestAPI struct {
	calls   []issueTestCall
	respond func(issueTestCall, int) (json.RawMessage, error)
}

func (mock *issueTestAPI) call(_ context.Context, method, path string, body map[string]any) (json.RawMessage, error) {
	call := issueTestCall{method: method, path: path, body: body}
	mock.calls = append(mock.calls, call)
	if mock.respond == nil {
		return nil, errors.New("unexpected API call")
	}
	return mock.respond(call, len(mock.calls))
}

func issueTestScope() Scope {
	return Scope{
		WorkspaceID:    issueTestWorkspaceID,
		ProjectID:      issueTestProjectID,
		AgentID:        issueTestAgentID,
		TaskID:         issueTestTaskID,
		ConversationID: issueTestConversation,
		IssueID:        issueTestIssueID,
		Source:         "human",
	}
}

func issueTestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal mock response: %v", err)
	}
	return raw
}

func issueTestInvoke(
	t *testing.T,
	scope Scope,
	action string,
	input map[string]any,
	respond func(issueTestCall, int) (json.RawMessage, error),
) (string, []issueTestCall, error) {
	t.Helper()
	mock := &issueTestAPI{respond: respond}
	text, err := Issues(context.Background(), scope, action, input, mock.call)
	return text, mock.calls, err
}

func TestIssuesCreateIssue(t *testing.T) {
	scope := issueTestScope()
	got, calls, err := issueTestInvoke(t, scope, "nontica_create_issue", map[string]any{
		"title":       " Ship it ",
		"description": "Do the thing.",
	}, func(call issueTestCall, _ int) (json.RawMessage, error) {
		if call.method != "POST" || call.path != "/issues" {
			t.Fatalf("create call = %+v, want POST /issues", call)
		}
		return issueTestJSON(t, map[string]any{"id": issueTestCreatedID}), nil
	})
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	if want := "Created issue " + issueTestCreatedID + " (project " + issueTestProjectID +
		"). See it in the Issues page."; got != want {
		t.Fatalf("create issue text = %q, want %q", got, want)
	}
	if len(calls) != 1 {
		t.Fatalf("create issue calls = %d, want 1", len(calls))
	}
	wantBody := map[string]any{
		"project_id":       issueTestProjectID,
		"default_agent_id": issueTestAgentID,
		"title":            "Ship it",
		"description":      "Do the thing.\n\n来源：对话 " + issueTestConversation,
	}
	if !reflect.DeepEqual(calls[0].body, wantBody) {
		t.Fatalf("create issue body = %#v, want %#v", calls[0].body, wantBody)
	}

	issueScope := scope
	issueScope.ConversationID = ""
	issueScope.AgentID = issueTestOtherID
	got, calls, err = issueTestInvoke(t, issueScope, "nontica_create_issue", map[string]any{
		"title": "From an issue",
	}, func(issueTestCall, int) (json.RawMessage, error) {
		return issueTestJSON(t, map[string]any{"id": issueTestCreatedID}), nil
	})
	if err != nil {
		t.Fatalf("create issue from run: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("create issue from run calls = %d, want 1", len(calls))
	}
	wantBody = map[string]any{
		"project_id":       issueTestProjectID,
		"default_agent_id": issueTestOtherID,
		"title":            "From an issue",
		"description":      "\n\n来源：run " + issueTestTaskID,
	}
	if !reflect.DeepEqual(calls[0].body, wantBody) {
		t.Fatalf("create issue from run body = %#v, want %#v", calls[0].body, wantBody)
	}
	if !strings.Contains(got, issueTestCreatedID) {
		t.Fatalf("create issue from run text = %q, want created id", got)
	}

	apiErr := errors.New("nontica server returned 400: title is required")
	_, calls, err = issueTestInvoke(t, scope, "nontica_create_issue", map[string]any{
		"description": "no title",
	}, func(issueTestCall, int) (json.RawMessage, error) {
		return nil, apiErr
	})
	if err == nil || err.Error() != apiErr.Error() {
		t.Fatalf("create issue error = %v, want %q", err, apiErr)
	}
	if len(calls) != 1 {
		t.Fatalf("create issue error calls = %d, want 1", len(calls))
	}
}

func TestIssuesRunIssueDefaultAndFocusedPrompt(t *testing.T) {
	scope := issueTestScope()
	scope.IssueID = issueTestOtherID

	got, calls, err := issueTestInvoke(t, scope, "nontica_run_issue", map[string]any{
		"issue_id": " " + issueTestIssueID + " ",
	}, func(call issueTestCall, index int) (json.RawMessage, error) {
		if index == 1 {
			if call.method != "GET" || call.path != "/issues/"+issueTestIssueID || call.body != nil {
				t.Fatalf("first run call = %+v, want GET issue", call)
			}
			return issueTestJSON(t, map[string]any{
				"id":          issueTestIssueID,
				"title":       "Fix login",
				"description": "Steps to repro.\n\n来源：对话 old",
			}), nil
		}
		return issueTestJSON(t, map[string]any{"dispatch": "none"}), nil
	})
	if err != nil {
		t.Fatalf("run issue: %v", err)
	}
	if want := "Comment left on issue " + issueTestIssueID; got != want {
		t.Fatalf("run issue text = %q, want %q", got, want)
	}
	if len(calls) != 2 {
		t.Fatalf("run issue calls = %d, want 2", len(calls))
	}
	if calls[1].method != "POST" || calls[1].path != "/issues/"+issueTestIssueID+"/comments" {
		t.Fatalf("comment call = %+v", calls[1])
	}
	wantBody := map[string]any{
		"body":     "Run issue " + issueTestIssueID + ": Fix login\n\nSteps to repro.",
		"agent_id": scope.AgentID,
	}
	if !reflect.DeepEqual(calls[1].body, wantBody) {
		t.Fatalf("comment body = %#v, want %#v", calls[1].body, wantBody)
	}

	got, calls, err = issueTestInvoke(t, scope, "nontica_run_issue", map[string]any{
		"issue_id": issueTestIssueID,
		"prompt":   " only reproduce the bug ",
	}, func(call issueTestCall, index int) (json.RawMessage, error) {
		if index == 1 {
			return issueTestJSON(t, map[string]any{
				"id":          issueTestIssueID,
				"title":       "Fix cache",
				"description": "Details.",
			}), nil
		}
		return issueTestJSON(t, map[string]any{
			"dispatch": "queued",
			"run":      map[string]any{"id": issueTestRunID},
		}), nil
	})
	if err != nil {
		t.Fatalf("run issue focused: %v", err)
	}
	if want := "Started run " + issueTestRunID + " on issue " + issueTestIssueID +
		". Poll it with nontica_api get_task."; got != want {
		t.Fatalf("focused run text = %q, want %q", got, want)
	}
	if len(calls) != 2 || calls[1].body["body"] != "only reproduce the bug" {
		t.Fatalf("focused comment calls = %+v", calls)
	}
}

func TestIssuesRunIssueDispatchWording(t *testing.T) {
	scope := issueTestScope()
	scope.IssueID = issueTestOtherID
	cases := []struct {
		name     string
		response map[string]any
		want     string
	}{
		{
			name:     "coalesced",
			response: map[string]any{"dispatch": "coalesced", "run": map[string]any{"id": issueTestRunID}},
			want: "Comment folded into the queued run " + issueTestRunID +
				" on issue " + issueTestIssueID + ".",
		},
		{
			name:     "steered",
			response: map[string]any{"dispatch": "steered", "run": map[string]any{"id": issueTestRunID}},
			want: "Comment folded into the running run " + issueTestRunID +
				" on issue " + issueTestIssueID + ". Poll it with nontica_api get_task.",
		},
		{
			name:     "queued without run id",
			response: map[string]any{"dispatch": "queued"},
			want:     "Run queued on issue " + issueTestIssueID,
		},
		{
			name:     "unknown dispatch with run id",
			response: map[string]any{"dispatch": "paused", "run": map[string]any{"id": issueTestRunID}},
			want:     "Run paused on issue " + issueTestIssueID,
		},
		{
			name:     "missing dispatch",
			response: map[string]any{},
			want:     "Comment left on issue " + issueTestIssueID,
		},
		{
			name:     "null dispatch",
			response: map[string]any{"dispatch": nil, "run": map[string]any{"id": issueTestRunID}},
			want:     "Comment left on issue " + issueTestIssueID,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, calls, err := issueTestInvoke(t, scope, "nontica_run_issue", map[string]any{
				"issue_id": issueTestIssueID,
				"prompt":   "kick it off",
			}, func(_ issueTestCall, index int) (json.RawMessage, error) {
				if index == 1 {
					return issueTestJSON(t, map[string]any{
						"id":          issueTestIssueID,
						"title":       "T",
						"description": "",
					}), nil
				}
				return issueTestJSON(t, tc.response), nil
			})
			if err != nil {
				t.Fatalf("run issue: %v", err)
			}
			if got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
			if len(calls) != 2 || calls[1].method != "POST" ||
				calls[1].path != "/issues/"+issueTestIssueID+"/comments" {
				t.Fatalf("calls = %+v", calls)
			}
		})
	}
}

func TestIssuesRunIssueGuardsAndUUIDs(t *testing.T) {
	scope := issueTestScope()
	scope.IssueID = issueTestOtherID

	for _, input := range []map[string]any{nil, {}, {"issue_id": "   "}} {
		_, calls, err := issueTestInvoke(t, scope, "nontica_run_issue", input, nil)
		if err == nil || err.Error() != "issue_id is required" {
			t.Fatalf("missing issue id error = %v", err)
		}
		if len(calls) != 0 {
			t.Fatalf("missing issue id made %d calls", len(calls))
		}
	}

	for _, rawID := range []string{"../tasks", "is-5", "not-a-uuid"} {
		_, calls, err := issueTestInvoke(t, scope, "nontica_run_issue", map[string]any{"issue_id": rawID}, nil)
		if err == nil || err.Error() != issueInvalidIssueUUID {
			t.Fatalf("invalid issue id %q error = %v", rawID, err)
		}
		if len(calls) != 0 {
			t.Fatalf("invalid issue id %q made %d calls", rawID, len(calls))
		}
	}

	nonCanonicalScopeID := "{" + strings.ToUpper(issueTestIssueID) + "}"
	selfScope := scope
	selfScope.IssueID = nonCanonicalScopeID
	for _, inputID := range []string{
		issueTestIssueID,
		strings.ToUpper(issueTestIssueID),
		strings.ReplaceAll(issueTestIssueID, "-", ""),
	} {
		_, calls, err := issueTestInvoke(t, selfScope, "nontica_run_issue", map[string]any{"issue_id": inputID}, nil)
		if err == nil || err.Error() != "this run belongs to that issue; reply in your final message instead" {
			t.Fatalf("self guard for %q error = %v", inputID, err)
		}
		if len(calls) != 0 {
			t.Fatalf("self guard for %q made %d calls", inputID, len(calls))
		}
	}

	apiErr := errors.New("nontica server returned 404: issue not found")
	_, calls, err := issueTestInvoke(t, scope, "nontica_run_issue", map[string]any{
		"issue_id": strings.ToUpper(issueTestIssueID),
	}, func(call issueTestCall, _ int) (json.RawMessage, error) {
		if call.path != "/issues/"+issueTestIssueID {
			t.Fatalf("canonical path = %q, want %q", call.path, "/issues/"+issueTestIssueID)
		}
		return nil, apiErr
	})
	if err == nil || err.Error() != apiErr.Error() {
		t.Fatalf("API error = %v, want %q", err, apiErr)
	}
	if len(calls) != 1 {
		t.Fatalf("canonical UUID calls = %d, want 1", len(calls))
	}
}

func TestIssuesListIssues(t *testing.T) {
	t.Run("scope defaults and rows", func(t *testing.T) {
		scope := issueTestScope()
		got, calls, err := issueTestInvoke(t, scope, "list_issues", nil, func(call issueTestCall, _ int) (json.RawMessage, error) {
			if call.method != "GET" || call.path != "/issues?project_id="+issueTestProjectID {
				t.Fatalf("list call = %+v", call)
			}
			return issueTestJSON(t, map[string]any{"issues": []any{}}), nil
		})
		if err != nil || got != "No issues in this project." {
			t.Fatalf("empty project list = %q, %v", got, err)
		}
		if len(calls) != 1 {
			t.Fatalf("empty project calls = %d", len(calls))
		}

		got, calls, err = issueTestInvoke(t, scope, "list_issues", map[string]any{
			"project_id": " " + issueTestOtherID + " ",
			"status":     " open ",
			"limit":      "20",
			"offset":     float64(5),
		}, func(call issueTestCall, _ int) (json.RawMessage, error) {
			wantPath := "/issues?project_id=" + issueTestOtherID + "&status=open&limit=20&offset=5"
			if call.path != wantPath {
				t.Fatalf("explicit project path = %q, want %q", call.path, wantPath)
			}
			return issueTestJSON(t, map[string]any{"issues": []map[string]any{
				{"id": "is-1", "status": "open", "title": "Alpha", "auto_run": true, "project_id": issueTestOtherID},
				{"id": "is-2", "status": "in_review", "title": "Beta", "auto_run": false, "project_id": issueTestOtherID},
			}}), nil
		})
		if err != nil {
			t.Fatalf("list issues: %v", err)
		}
		if want := "is-1 — [open] Alpha — auto_run=on\nis-2 — [in_review] Beta — auto_run=off"; got != want {
			t.Fatalf("list rows = %q, want %q", got, want)
		}
		if len(calls) != 1 {
			t.Fatalf("list calls = %d", len(calls))
		}

		projectless := issueTestScope()
		projectless.ProjectID = ""
		got, _, err = issueTestInvoke(t, projectless, "list_issues", nil, func(call issueTestCall, _ int) (json.RawMessage, error) {
			if call.path != "/issues" {
				t.Fatalf("projectless path = %q", call.path)
			}
			return issueTestJSON(t, map[string]any{"issues": []map[string]any{
				{"id": "is-1", "status": "open", "title": "Alpha", "auto_run": true, "project_id": issueTestProjectID},
			}}), nil
		})
		if err != nil {
			t.Fatalf("projectless list: %v", err)
		}
		if want := "is-1 — [open] Alpha — auto_run=on — project " + issueTestProjectID; got != want {
			t.Fatalf("projectless row = %q, want %q", got, want)
		}

		got, _, err = issueTestInvoke(t, projectless, "list_issues", map[string]any{"status": "open"},
			func(call issueTestCall, _ int) (json.RawMessage, error) {
				if call.path != "/issues?status=open" {
					t.Fatalf("projectless status path = %q", call.path)
				}
				return issueTestJSON(t, map[string]any{"issues": []any{}}), nil
			})
		if err != nil || got != "No open issues in this workspace." {
			t.Fatalf("projectless status empty = %q, %v", got, err)
		}
	})

	t.Run("validation", func(t *testing.T) {
		scope := issueTestScope()
		cases := []struct {
			name  string
			input map[string]any
			want  string
		}{
			{"project type", map[string]any{"project_id": float64(1)}, "list_issues: project_id and status must be strings"},
			{"status type", map[string]any{"status": false}, "list_issues: project_id and status must be strings"},
			{"limit text", map[string]any{"limit": "abc"}, "list_issues: limit must be a positive integer"},
			{"limit empty", map[string]any{"limit": ""}, "list_issues: limit must be a positive integer"},
			{"limit separator", map[string]any{"limit": "1_0"}, "list_issues: limit must be a positive integer"},
			{"limit zero", map[string]any{"limit": float64(0)}, "list_issues: limit must be a positive integer"},
			{"limit negative", map[string]any{"limit": float64(-1)}, "list_issues: limit must be a positive integer"},
			{"limit fraction", map[string]any{"limit": float64(1.5)}, "list_issues: limit must be a positive integer"},
			{"limit bool", map[string]any{"limit": true}, "list_issues: limit must be a positive integer"},
			{"offset negative", map[string]any{"offset": float64(-1)}, "list_issues: offset must be a non-negative integer"},
			{"offset text", map[string]any{"offset": "1.5"}, "list_issues: offset must be a non-negative integer"},
			{"offset separator", map[string]any{"offset": "1_0"}, "list_issues: offset must be a non-negative integer"},
			{"offset bool", map[string]any{"offset": false}, "list_issues: offset must be a non-negative integer"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, calls, err := issueTestInvoke(t, scope, "list_issues", tc.input, nil)
				if err == nil || err.Error() != tc.want {
					t.Fatalf("error = %v, want %q", err, tc.want)
				}
				if len(calls) != 0 {
					t.Fatalf("validation made %d calls", len(calls))
				}
			})
		}

		got, _, err := issueTestInvoke(t, scope, "list_issues", map[string]any{"limit": "2.0", "offset": "0"},
			func(call issueTestCall, _ int) (json.RawMessage, error) {
				if call.path != "/issues?project_id="+issueTestProjectID+"&limit=2&offset=0" {
					t.Fatalf("numeric string path = %q", call.path)
				}
				return issueTestJSON(t, map[string]any{"issues": []any{}}), nil
			})
		if err != nil || got != "No issues in this project." {
			t.Fatalf("numeric strings result = %q, %v", got, err)
		}

		apiErr := errors.New("nontica server returned 500: failed to list issues")
		_, _, err = issueTestInvoke(t, scope, "list_issues", nil, func(issueTestCall, int) (json.RawMessage, error) {
			return nil, apiErr
		})
		if err == nil || err.Error() != apiErr.Error() {
			t.Fatalf("list API error = %v", err)
		}
	})
}

func TestIssueParseNumberStringMatchesManagement(t *testing.T) {
	for _, raw := range []string{
		"", " ", "abc", "1.5", "-1", "1_0", "0x1_0", "0b1_0", "0o1_0",
		"0", "2.0", " 5 ", "0x10", "0b10", "0o10",
	} {
		got, gotOK := issueParseNumberString(raw)
		want, wantOK := mgmtParseNumberString(raw)
		if gotOK != wantOK || (gotOK && got != want) {
			t.Fatalf("issueParseNumberString(%q) = (%v, %v), management = (%v, %v)",
				raw, got, gotOK, want, wantOK)
		}
	}
}

func TestIssuesUpdateIssue(t *testing.T) {
	scope := issueTestScope()

	got, calls, err := issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id":         issueTestIssueID,
		"title":            "New title",
		"description":      "New description",
		"status":           "done",
		"default_agent_id": issueTestAgentID,
		"auto_run":         false,
	}, func(call issueTestCall, _ int) (json.RawMessage, error) {
		if call.method != "PATCH" || call.path != "/issues/"+issueTestIssueID {
			t.Fatalf("update call = %+v", call)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("update issue: %v", err)
	}
	if want := "Updated issue " + issueTestIssueID +
		"; title updated; description updated; status=done; default_agent_id=" +
		issueTestAgentID + "; auto_run=false."; got != want {
		t.Fatalf("update text = %q, want %q", got, want)
	}
	wantBody := map[string]any{
		"title":            "New title",
		"description":      "New description",
		"status":           "done",
		"default_agent_id": issueTestAgentID,
		"auto_run":         false,
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].body, wantBody) {
		t.Fatalf("update body = %#v, want %#v", calls, wantBody)
	}

	got, calls, err = issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id":         issueTestIssueID,
		"title":            nil,
		"description":      "",
		"status":           nil,
		"default_agent_id": "",
		"auto_run":         true,
	}, func(issueTestCall, int) (json.RawMessage, error) {
		return nil, nil
	})
	if err != nil {
		t.Fatalf("clear issue: %v", err)
	}
	if want := "Updated issue " + issueTestIssueID +
		"; description cleared; default_agent_id unset; auto_run=true."; got != want {
		t.Fatalf("clear text = %q, want %q", got, want)
	}
	wantBody = map[string]any{"description": "", "default_agent_id": "", "auto_run": true}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0].body, wantBody) {
		t.Fatalf("clear body = %#v, want %#v", calls, wantBody)
	}

	_, calls, err = issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id": issueTestIssueID,
	}, nil)
	if err == nil || err.Error() != "nothing to update: pass title, description, status, default_agent_id or auto_run" {
		t.Fatalf("empty update error = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("empty update made %d calls", len(calls))
	}

	_, calls, err = issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id": issueTestIssueID,
		"cwd":      "",
	}, nil)
	if err == nil || err.Error() != "update_issue: cwd is derived from the project and cannot be changed" {
		t.Fatalf("cwd error = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("cwd made %d calls", len(calls))
	}

	cases := []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"missing id", map[string]any{}, "update_issue requires: issue_id (string)"},
		{"numeric id", map[string]any{"issue_id": float64(1)}, "update_issue requires: issue_id (string)"},
		{"invalid uuid", map[string]any{"issue_id": "not-a-uuid"}, issueInvalidIssueUUID},
		{"title type", map[string]any{"issue_id": issueTestIssueID, "title": float64(1)},
			"update_issue: title, description, status and default_agent_id must be strings"},
		{"status type", map[string]any{"issue_id": issueTestIssueID, "status": true},
			"update_issue: title, description, status and default_agent_id must be strings"},
		{"auto_run type", map[string]any{"issue_id": issueTestIssueID, "auto_run": "true"},
			"update_issue: auto_run must be a boolean"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, validationCalls, invokeErr := issueTestInvoke(t, scope, "update_issue", tc.input, nil)
			if invokeErr == nil || invokeErr.Error() != tc.want {
				t.Fatalf("error = %v, want %q", invokeErr, tc.want)
			}
			if len(validationCalls) != 0 {
				t.Fatalf("validation made %d calls", len(validationCalls))
			}
		})
	}

	nonCanonical := strings.ReplaceAll(strings.ToUpper(issueTestIssueID), "-", "")
	_, calls, err = issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id": nonCanonical,
		"status":   "open",
	}, func(call issueTestCall, _ int) (json.RawMessage, error) {
		if call.path != "/issues/"+issueTestIssueID {
			t.Fatalf("noncanonical update path = %q", call.path)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("noncanonical update: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("noncanonical update calls = %d", len(calls))
	}

	apiErr := errors.New("nontica server returned 409: cannot move issue from in_review to in_progress")
	_, _, err = issueTestInvoke(t, scope, "update_issue", map[string]any{
		"issue_id": issueTestIssueID,
		"status":   "in_progress",
	}, func(issueTestCall, int) (json.RawMessage, error) {
		return nil, apiErr
	})
	if err == nil || err.Error() != apiErr.Error() {
		t.Fatalf("update API error = %v", err)
	}
}

func TestIssuesGetTask(t *testing.T) {
	scope := issueTestScope()

	got, calls, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(call issueTestCall, _ int) (json.RawMessage, error) {
			if call.method != "GET" || call.path != "/tasks/"+issueTestTaskID {
				t.Fatalf("get task call = %+v", call)
			}
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "running",
				"source":   "human",
				"agent_id": issueTestAgentID,
				"issue_id": issueTestIssueID,
				"result":   map[string]any{"output": "not yet"},
			}), nil
		})
	if err != nil {
		t.Fatalf("get running task: %v", err)
	}
	want := "task " + issueTestTaskID + " — running — source=human — agent=" + issueTestAgentID +
		" — issue=" + issueTestIssueID + "\nStill running; poll again later with get_task."
	if got != want {
		t.Fatalf("running task text = %q, want %q", got, want)
	}
	if len(calls) != 1 {
		t.Fatalf("running task calls = %d", len(calls))
	}

	got, _, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":           issueTestTaskID,
				"status":       "completed",
				"source":       "human",
				"agent_id":     issueTestAgentID,
				"attempt":      1,
				"max_attempts": 1,
				"result":       map[string]any{"output": "done"},
			}), nil
		})
	if err != nil {
		t.Fatalf("get completed task: %v", err)
	}
	want = "task " + issueTestTaskID + " — completed — source=human — agent=" + issueTestAgentID +
		"\noutput:\ndone"
	if got != want {
		t.Fatalf("completed task text = %q, want %q", got, want)
	}

	got, _, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "completed",
				"source":   "human",
				"agent_id": issueTestAgentID,
			}), nil
		})
	if err != nil || !strings.HasSuffix(got, "\n(no output)") {
		t.Fatalf("no-output task = %q, %v", got, err)
	}

	longOutput := strings.Repeat("x", 5000)
	got, _, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "completed",
				"source":   "auto",
				"agent_id": issueTestAgentID,
				"result":   map[string]any{"output": longOutput},
			}), nil
		})
	if err != nil {
		t.Fatalf("long task: %v", err)
	}
	outputIndex := strings.Index(got, "output:\n")
	if outputIndex == -1 {
		t.Fatalf("long task missing output: %q", got)
	}
	markerIndex := strings.Index(got[outputIndex:], "\n[output truncated")
	if markerIndex == -1 {
		t.Fatalf("long task missing truncation marker: %q", got)
	}
	shown := strings.TrimPrefix(got[outputIndex:outputIndex+markerIndex], "output:\n")
	if len(shown) != issueTaskOutputLimit {
		t.Fatalf("shown output length = %d, want %d", len(shown), issueTaskOutputLimit)
	}
	wantMarker := "[output truncated: 5000 chars total; the full report is in the task's run_result comment on the issue]"
	if !strings.Contains(got, wantMarker) {
		t.Fatalf("truncation marker missing: %q", got)
	}

	unicodeOutput := strings.Repeat("中", issueTaskOutputLimit+1)
	got, _, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "completed",
				"source":   "human",
				"agent_id": issueTestAgentID,
				"result":   map[string]any{"output": unicodeOutput},
			}), nil
		})
	if err != nil {
		t.Fatalf("unicode task: %v", err)
	}
	if !utf8.ValidString(got) || !strings.Contains(got, "4001 chars total") {
		t.Fatalf("unicode truncation invalid: %q", got)
	}

	failed, _, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":             issueTestTaskID,
				"status":         "failed",
				"source":         "human",
				"agent_id":       issueTestAgentID,
				"failure_reason": "agent_error",
				"error":          "boom",
			}), nil
		})
	if err != nil || !strings.Contains(failed, "\nfailed: agent_error — boom") {
		t.Fatalf("failed task = %q, %v", failed, err)
	}
	failedUnknown, _, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "failed",
				"source":   "human",
				"agent_id": issueTestAgentID,
				"error":    "boom",
			}), nil
		})
	if err != nil || !strings.Contains(failedUnknown, "\nfailed: unknown — boom") {
		t.Fatalf("failed task without reason = %q, %v", failedUnknown, err)
	}
	failedReasonOnly, _, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":             issueTestTaskID,
				"status":         "failed",
				"source":         "human",
				"agent_id":       issueTestAgentID,
				"failure_reason": "agent_error",
			}), nil
		})
	if err != nil || !strings.Contains(failedReasonOnly, "\nfailed: agent_error") {
		t.Fatalf("failed task with reason only = %q, %v", failedReasonOnly, err)
	}
	cancelled, _, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "cancelled",
				"source":   "human",
				"agent_id": issueTestAgentID,
				"error":    "stopped",
			}), nil
		})
	if err != nil || !strings.Contains(cancelled, "\ncancelled: stopped.") {
		t.Fatalf("cancelled task = %q, %v", cancelled, err)
	}
	attempted, _, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return issueTestJSON(t, map[string]any{
				"id":           issueTestTaskID,
				"status":       "completed",
				"source":       "human",
				"agent_id":     issueTestAgentID,
				"attempt":      2,
				"max_attempts": 3,
			}), nil
		})
	if err != nil || !strings.Contains(attempted, " — attempt 2/3\n") {
		t.Fatalf("attempt task = %q, %v", attempted, err)
	}
}

func TestIssuesGetTaskValidationAndUUIDs(t *testing.T) {
	scope := issueTestScope()
	for _, input := range []map[string]any{nil, {}, {"task_id": "   "}, {"task_id": float64(1)}} {
		_, calls, err := issueTestInvoke(t, scope, "get_task", input, nil)
		if err == nil || err.Error() != "get_task requires: task_id (string)" {
			t.Fatalf("invalid task input %#v error = %v", input, err)
		}
		if len(calls) != 0 {
			t.Fatalf("invalid task input made %d calls", len(calls))
		}
	}
	_, calls, err := issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": "../tasks"}, nil)
	if err == nil || err.Error() != issueInvalidTaskUUID {
		t.Fatalf("invalid task uuid error = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("invalid task uuid made %d calls", len(calls))
	}

	nonCanonical := "{" + strings.ToUpper(issueTestTaskID) + "}"
	_, calls, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": nonCanonical},
		func(call issueTestCall, _ int) (json.RawMessage, error) {
			if call.path != "/tasks/"+issueTestTaskID {
				t.Fatalf("canonical task path = %q", call.path)
			}
			return issueTestJSON(t, map[string]any{
				"id":       issueTestTaskID,
				"status":   "running",
				"source":   "human",
				"agent_id": issueTestAgentID,
			}), nil
		})
	if err != nil {
		t.Fatalf("noncanonical task id: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("noncanonical task calls = %d", len(calls))
	}

	apiErr := errors.New("nontica server returned 404: task not found")
	_, _, err = issueTestInvoke(t, scope, "get_task", map[string]any{"task_id": issueTestTaskID},
		func(issueTestCall, int) (json.RawMessage, error) {
			return nil, apiErr
		})
	if err == nil || err.Error() != apiErr.Error() {
		t.Fatalf("task API error = %v", err)
	}
}

func TestIssuesUnknownAction(t *testing.T) {
	_, calls, err := issueTestInvoke(t, issueTestScope(), "archive_project", nil, nil)
	if err == nil || err.Error() != `unknown action "archive_project"` {
		t.Fatalf("unknown action error = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("unknown action made %d calls", len(calls))
	}
}
