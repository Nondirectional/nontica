package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestConversationSessionShowAndRestart(t *testing.T) {
	target := "runtime-target-123456789"
	bound := "runtime-bound-123456789"
	model := "gpt-5"
	level := "high"
	var paths []string
	var restartGeneration float64

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/conversations/c1/session" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, executionSessionView{
				Provider:       "codex",
				AgentID:        "a1",
				Generation:     7,
				RuntimeID:      &target,
				BoundRuntimeID: &bound,
				Model:          &model,
				ThinkingLevel:  &level,
				State:          "lost",
				BlockedReason:  "session_unrecoverable",
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/conversations/c1/session/restart" && r.Method == http.MethodPost:
			var body struct {
				Generation int64 `json:"generation"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode restart: %v", err)
			}
			restartGeneration = float64(body.Generation)
			writeJSONResponse(w, http.StatusOK, executionSessionView{
				Provider:      "codex",
				AgentID:       "a1",
				Generation:    body.Generation + 1,
				RuntimeID:     &bound,
				Model:         &model,
				ThinkingLevel: &level,
				State:         "active",
				BlockedReason: "bound_runtime_offline",
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler, "conversation", "session", "show", "c1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("session show: %v", err)
	}
	for _, want := range []string{
		"provider:       codex",
		"generation:     7",
		"runtime:        " + target,
		"bound_runtime:  " + bound,
		"blocked_reason: session_unrecoverable",
		"历史不可自动恢复",
		"permissions:    人工发起的 Codex 任务使用 YOLO",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q:\n%s", want, out)
		}
	}

	paths = nil
	out, err = runHTTPCLI(t, handler, "conversation", "session", "restart", "c1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("session restart: %v", err)
	}
	if restartGeneration != 7 {
		t.Fatalf("restart generation = %v, want current generation 7", restartGeneration)
	}
	if len(paths) < 2 || !strings.HasSuffix(paths[len(paths)-2], "/session") || !strings.HasSuffix(paths[len(paths)-1], "/session/restart") {
		t.Fatalf("restart should GET current session then POST restart, paths = %v", paths)
	}
	for _, want := range []string{
		"conversation c1 session restarted",
		"generation:     8",
		"blocked_reason: bound_runtime_offline",
		"会话绑定的执行机离线",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("restart output missing %q:\n%s", want, out)
		}
	}

	paths = nil
	restartGeneration = 0
	if _, err := runHTTPCLI(t, handler,
		"conversation", "session", "restart", "c1", "--workspace", agentNinoWorkspace,
		"--generation", "9",
	); err != nil {
		t.Fatalf("session restart with explicit generation: %v", err)
	}
	if restartGeneration != 9 {
		t.Fatalf("explicit restart generation = %v, want 9", restartGeneration)
	}
	for _, path := range paths {
		if path == "GET /api/workspaces/"+agentNinoWorkspace+"/conversations/c1/session" {
			t.Fatalf("explicit --generation must skip the preflight GET, paths = %v", paths)
		}
	}
}

func TestConversationSessionRestartServerErrorIsVerbatim(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case strings.HasSuffix(r.URL.Path, "/session/restart"):
			writeJSONResponse(w, http.StatusConflict, map[string]any{"error": "session generation changed; reload session and retry"})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})
	_, err := runHTTPCLI(t, handler,
		"conversation", "session", "restart", "c1", "--workspace", agentNinoWorkspace,
		"--generation", "3",
	)
	if err == nil || err.Error() != "server returned 409: session generation changed; reload session and retry" {
		t.Fatalf("err = %v, want server error verbatim", err)
	}
}

func TestIssueSessionResolvesAgentAndRestarts(t *testing.T) {
	projectID := "project1"
	agentID := "agent-issue-default"
	runtimeID := "runtime-from-session"
	var paths []string
	var restartGeneration float64
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/issues/i1" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, issueView{
				ID:             "i1",
				ProjectID:      projectID,
				DefaultAgentID: &agentID,
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/issues/i1/sessions/"+agentID && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, executionSessionView{
				Provider:   "codex",
				AgentID:    agentID,
				Generation: 4,
				RuntimeID:  &runtimeID,
				State:      "active",
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/issues/i1/sessions/"+agentID+"/restart" && r.Method == http.MethodPost:
			var body struct {
				Generation int64 `json:"generation"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode restart: %v", err)
			}
			restartGeneration = float64(body.Generation)
			writeJSONResponse(w, http.StatusOK, executionSessionView{
				Provider:   "codex",
				AgentID:    agentID,
				Generation: body.Generation + 1,
				RuntimeID:  &runtimeID,
				State:      "active",
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler, "issue", "session", "show", "i1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("issue session show: %v", err)
	}
	if !strings.Contains(out, "provider:       codex") || !strings.Contains(out, "generation:     4") {
		t.Fatalf("issue session output = %s", out)
	}
	if len(paths) < 2 || !strings.HasSuffix(paths[len(paths)-2], "/issues/i1") || !strings.HasSuffix(paths[len(paths)-1], "/sessions/"+agentID) {
		t.Fatalf("default agent resolution paths = %v", paths)
	}

	paths = nil
	if _, err := runHTTPCLI(t, handler, "issue", "session", "restart", "i1", "--workspace", agentNinoWorkspace); err != nil {
		t.Fatalf("issue session restart: %v", err)
	}
	if restartGeneration != 4 {
		t.Fatalf("restart generation = %v, want 4", restartGeneration)
	}
}

func TestIssueSessionExplicitAgentAndNoDefaultFallback(t *testing.T) {
	projectID := "p1"
	reviewerID := "agent-reviewer"
	var paths []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/workspaces/" + agentNinoWorkspace:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case "/api/workspaces/" + agentNinoWorkspace + "/agents":
			writeJSONResponse(w, http.StatusOK, map[string]any{"agents": []agentView{
				{ID: "agent-nino", Name: "Nino", SystemKey: "nino"},
				{ID: reviewerID, Name: "reviewer"},
			}})
		case "/api/workspaces/" + agentNinoWorkspace + "/issues/i1":
			writeJSONResponse(w, http.StatusOK, issueView{ID: "i1", ProjectID: projectID})
		case "/api/workspaces/" + agentNinoWorkspace + "/projects/p1":
			writeJSONResponse(w, http.StatusOK, projectView{ID: projectID})
		case "/api/workspaces/" + agentNinoWorkspace + "/issues/i1/sessions/" + reviewerID:
			writeJSONResponse(w, http.StatusOK, executionSessionView{Provider: "pi", AgentID: reviewerID, Generation: 2, State: "active"})
		case "/api/workspaces/" + agentNinoWorkspace + "/issues/i1/sessions/agent-nino":
			writeJSONResponse(w, http.StatusOK, executionSessionView{Provider: "codex", AgentID: "agent-nino", Generation: 1, State: "active"})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler,
		"issue", "session", "show", "i1", "--workspace", agentNinoWorkspace,
		"--agent", "reviewer",
	)
	if err != nil {
		t.Fatalf("issue session explicit agent: %v", err)
	}
	if !strings.Contains(out, "provider:       pi") || !strings.Contains(out, "agent:          "+reviewerID) {
		t.Fatalf("explicit agent output = %s", out)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "/issues/i1") {
			t.Fatalf("explicit --agent must skip issue default resolution, paths = %v", paths)
		}
	}

	paths = nil
	out, err = runHTTPCLI(t, handler, "issue", "session", "show", "i1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("issue session Nino fallback: %v", err)
	}
	if !strings.Contains(out, "provider:       codex") {
		t.Fatalf("Nino fallback output = %s", out)
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "/projects/p1") || !strings.Contains(joined, "/agents") || !strings.Contains(joined, "/sessions/agent-nino") {
		t.Fatalf("Nino fallback paths = %s", joined)
	}
}
