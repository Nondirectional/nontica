package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

const agentNinoWorkspace = "11111111-1111-1111-1111-111111111111"

func TestAgentNinoSimpleUsageBootstrapsAndDisplays(t *testing.T) {
	var methods []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents/nino" && r.Method == http.MethodPost:
			writeJSONResponse(w, http.StatusOK, agentView{
				ID:                 "a1",
				Name:               "Nino",
				SystemKey:          "nino",
				Provider:           "pi",
				Model:              ptrString("anthropic/claude"),
				ThinkingLevel:      ptrString("high"),
				RuntimeID:          ptrString("runtime-pi-12345678"),
				MaxConcurrentTasks: 1,
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler, "agent", "nino", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("agent nino: %v", err)
	}
	if got := strings.Join(methods, ","); got != "GET /api/workspaces/"+agentNinoWorkspace+",POST /api/workspaces/"+agentNinoWorkspace+"/agents/nino" {
		t.Fatalf("requests = %s, want workspace lookup then bootstrap (no PATCH)", got)
	}
	for _, want := range []string{
		"Nino (a1)",
		"provider:       pi",
		"model:          anthropic/claude",
		"thinking:       high",
		"max_concurrent: 1",
		"permissions:    Pi 运行时现有权限与自动任务策略",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAgentNinoConfiguresProviderAndRestoresHint(t *testing.T) {
	var patchBody map[string]any
	var methods []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents/nino" && r.Method == http.MethodPost:
			writeJSONResponse(w, http.StatusOK, agentView{ID: "a1", Name: "Nino", SystemKey: "nino", Provider: "pi"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents/a1" && r.Method == http.MethodPatch:
			if err := json.NewDecoder(r.Body).Decode(&patchBody); err != nil {
				t.Fatalf("decode PATCH: %v", err)
			}
			writeJSONResponse(w, http.StatusOK, agentView{
				ID:                  "a1",
				Name:                "Nino",
				SystemKey:           "nino",
				Provider:            "codex",
				Model:               ptrString("gpt-5"),
				ThinkingLevel:       ptrString("high"),
				RuntimeID:           ptrString("runtime-codex-12345678"),
				MaxConcurrentTasks:  3,
				Instruction:         ptrString("be concise"),
				Skills:              []string{"/skills/a"},
				FollowupSuggestions: true,
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route"})
		}
	})

	out, err := runHTTPCLI(t, handler,
		"agent", "nino", "--workspace", agentNinoWorkspace,
		"--provider", "codex",
		"--model", "gpt-5",
		"--thinking", "high",
		"--runtime", "runtime-codex-12345678",
		"--instruction", "be concise",
		"--skill", "/skills/a",
		"--max-concurrent", "3",
		"--followup-suggestions",
	)
	if err != nil {
		t.Fatalf("agent nino configure: %v\noutput:\n%s", err, out)
	}
	if got := strings.Join(methods, ","); !strings.Contains(got, "POST /api/workspaces/"+agentNinoWorkspace+"/agents/nino,PATCH /api/workspaces/"+agentNinoWorkspace+"/agents/a1") {
		t.Fatalf("requests = %s", got)
	}
	wantBody := map[string]any{
		"provider":             "codex",
		"model":                "gpt-5",
		"thinking_level":       "high",
		"runtime_id":           "runtime-codex-12345678",
		"instruction":          "be concise",
		"skills":               []any{"/skills/a"},
		"max_concurrent_tasks": float64(3),
		"followup_suggestions": true,
	}
	for key, want := range wantBody {
		if got := patchBody[key]; !jsonEqual(got, want) {
			t.Errorf("PATCH[%s] = %#v, want %#v", key, got, want)
		}
	}
	for _, want := range []string{
		"provider:       codex",
		"permissions:    人工发起的 Codex 任务使用 YOLO",
		"闲时自动任务仅工作区可写、无额外网络、不等待人工",
		"切换 Nino 只影响后续新对话、新 Issue 会话和新独立任务",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAgentNinoClearedPatchResponseDoesNotRetainBootstrapFields(t *testing.T) {
	var patchBody map[string]any
	var methods []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents/nino" && r.Method == http.MethodPost:
			writeJSONResponse(w, http.StatusOK, agentView{
				ID:                 "a1",
				Name:               "Nino",
				SystemKey:          "nino",
				Provider:           "codex",
				Model:              ptrString("gpt-5"),
				ThinkingLevel:      ptrString("high"),
				RuntimeID:          ptrString("runtime-codex-12345678"),
				MaxConcurrentTasks: 1,
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents/a1" && r.Method == http.MethodPatch:
			if err := json.NewDecoder(r.Body).Decode(&patchBody); err != nil {
				t.Fatalf("decode PATCH: %v", err)
			}
			// Mirrors the HTTP contract after switching back to an unconfigured
			// Pi engine: cleared optional pointer fields are omitted.
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"id":                   "a1",
				"name":                 "Nino",
				"system_key":           "nino",
				"provider":             "pi",
				"max_concurrent_tasks": 1,
				"skills":               []string{},
				"followup_suggestions": false,
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route"})
		}
	})

	out, err := runHTTPCLI(t, handler,
		"agent", "nino", "--workspace", agentNinoWorkspace, "--provider", "pi",
	)
	if err != nil {
		t.Fatalf("agent nino switch back to pi: %v\noutput:\n%s", err, out)
	}
	if got := strings.Join(methods, ","); got != "GET /api/workspaces/"+agentNinoWorkspace+",POST /api/workspaces/"+agentNinoWorkspace+"/agents/nino,PATCH /api/workspaces/"+agentNinoWorkspace+"/agents/a1" {
		t.Fatalf("requests = %s", got)
	}
	if len(patchBody) != 1 || patchBody["provider"] != "pi" {
		t.Fatalf("PATCH body = %#v, want provider only", patchBody)
	}
	for _, want := range []string{
		"provider:       pi",
		"model:          -",
		"thinking:       -",
		"runtime:        -",
		"permissions:    Pi 运行时现有权限与自动任务策略",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	for _, stale := range []string{"gpt-5", "high", "runtime-"} {
		if strings.Contains(out, stale) {
			t.Errorf("output retained bootstrap field %q:\n%s", stale, out)
		}
	}
}

func TestAgentNinoServerValidationErrorIsVerbatim(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/" + agentNinoWorkspace:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case "/api/workspaces/" + agentNinoWorkspace + "/agents/nino":
			writeJSONResponse(w, http.StatusOK, agentView{ID: "a1", Name: "Nino", SystemKey: "nino", Provider: "pi"})
		case "/api/workspaces/" + agentNinoWorkspace + "/agents/a1":
			writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "runtime belongs to another provider"})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})
	_, err := runHTTPCLI(t, handler,
		"agent", "nino", "--workspace", agentNinoWorkspace,
		"--provider", "codex", "--runtime", "pi-runtime-id",
	)
	if err == nil || err.Error() != "server returned 400: runtime belongs to another provider" {
		t.Fatalf("err = %v, want server validation text verbatim", err)
	}
}

func TestAgentCreateAndListExposeProvider(t *testing.T) {
	var createBody map[string]any
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&createBody); err != nil {
				t.Fatalf("decode create: %v", err)
			}
			writeJSONResponse(w, http.StatusCreated, agentView{ID: "a2", Name: "reviewer", Provider: "codex", MaxConcurrentTasks: 1})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/agents" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"agents": []agentView{
					{ID: "a1", Name: "Nino", SystemKey: "nino", Provider: "pi", MaxConcurrentTasks: 1},
					{ID: "a2", Name: "reviewer", Provider: "codex", MaxConcurrentTasks: 1},
				},
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/projects" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, map[string]any{"projects": []any{}})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})

	if _, err := runHTTPCLI(t, handler,
		"agent", "create", "reviewer", "--workspace", agentNinoWorkspace,
		"--provider", "codex", "--model", "gpt-5", "--thinking", "high",
	); err != nil {
		t.Fatalf("agent create: %v", err)
	}
	if createBody["provider"] != "codex" || createBody["model"] != "gpt-5" || createBody["thinking_level"] != "high" {
		t.Fatalf("create body = %#v", createBody)
	}

	out, err := runHTTPCLI(t, handler, "agent", "list", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("agent list: %v", err)
	}
	if !strings.Contains(out, "PROVIDER") || !strings.Contains(out, "codex") {
		t.Fatalf("agent list lacks provider column/value:\n%s", out)
	}
}

func ptrString(value string) *string {
	return &value
}

func jsonEqual(got, want any) bool {
	gotJSON, gotErr := json.Marshal(got)
	wantJSON, wantErr := json.Marshal(want)
	return gotErr == nil && wantErr == nil && string(gotJSON) == string(wantJSON)
}
