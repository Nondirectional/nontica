package main

import (
	"net/http"
	"strings"
	"testing"
)

func TestIssueShowRendersHistoricalProviderPolicyAndQueuedRuntime(t *testing.T) {
	originalRuntime := "runtime-original-123456789"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/issues/i1" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"id":               "i1",
				"title":            "运行诊断",
				"status":           "in_progress",
				"project_id":       "p1",
				"cwd":              "/repo",
				"context_files":    []any{},
				"created_at":       "2026-11-30T01:00:00Z",
				"updated_at":       "2026-11-30T03:00:00Z",
				"comments":         []any{},
				"default_agent_id": nil,
				"source":           "api",
				"runs": []map[string]any{
					{
						"id":                "t-wait",
						"provider":          "codex",
						"status":            "queued",
						"source":            "cli",
						"target_runtime_id": originalRuntime,
						"created_at":        "2026-11-30T02:00:00Z",
						"prompt":            "等待原机",
						"workspace_id":      agentNinoWorkspace,
						"priority":          0,
					},
					{
						"id":           "t-auto",
						"provider":     "codex",
						"status":       "queued",
						"source":       "auto",
						"created_at":   "2026-11-30T02:10:00Z",
						"prompt":       "闲时任务",
						"workspace_id": agentNinoWorkspace,
						"priority":     0,
					},
					{
						"id":           "t-pi",
						"provider":     "pi",
						"status":       "queued",
						"source":       "api",
						"created_at":   "2026-11-30T02:20:00Z",
						"prompt":       "Pi 任务",
						"workspace_id": agentNinoWorkspace,
						"priority":     0,
					},
				},
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})

	out, err := runHTTPCLI(t, handler, "issue", "show", "i1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("issue show: %v", err)
	}
	for _, want := range []string{
		"provider=codex",
		"runtime=wait:runtime-",
		"policy=YOLO",
		"wait=等待指定执行机 " + originalRuntime,
		"policy=工作区可写",
		"provider=pi",
		"policy=Pi",
		"wait=等待任一在线 pi 执行机",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("issue show missing %q:\n%s", want, out)
		}
	}
}
