package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskCreateImageAndContextAttachments(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "doc.txt"), []byte("doc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pic.png"), []byte{0x89, 'P', 'N', 'G'}, 0o644); err != nil {
		t.Fatal(err)
	}

	var taskBody map[string]any
	failCreate := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/projects" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, map[string]any{"projects": []projectView{
				{ID: "p1", Name: "demo", RootPath: root},
			}})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/tasks" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&taskBody); err != nil {
				t.Fatalf("decode task body: %v", err)
			}
			if failCreate {
				writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "context_files[1] path is duplicated"})
				return
			}
			writeJSONResponse(w, http.StatusCreated, taskView{
				ID:       "t1",
				Provider: "codex",
				Source:   "cli",
				Status:   "queued",
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler,
		"task", "create", "检查文件",
		"--workspace", agentNinoWorkspace,
		"--project", "demo",
		"--context", "doc.txt",
		"--image", "pic.png",
	)
	if err != nil {
		t.Fatalf("task create: %v\noutput:\n%s", err, out)
	}
	files, ok := taskBody["context_files"].([]any)
	if !ok || len(files) != 2 {
		t.Fatalf("context_files = %#v", taskBody["context_files"])
	}
	plain := files[0].(map[string]any)
	image := files[1].(map[string]any)
	if plain["path"] != "doc.txt" || plain["kind"] != nil ||
		plain["content_base64"] != base64.StdEncoding.EncodeToString([]byte("doc")) {
		t.Fatalf("plain context = %#v", plain)
	}
	if image["path"] != "pic.png" || image["kind"] != "image" ||
		image["content_base64"] != base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("image context = %#v", image)
	}
	if !strings.Contains(out, "task t1 created (queued, provider codex, policy YOLO)") {
		t.Fatalf("task create output = %s", out)
	}

	if _, err = runHTTPCLI(t, handler,
		"task", "create", "坏附件",
		"--workspace", agentNinoWorkspace,
		"--project", "demo",
		"--image", "missing.png",
	); err == nil || !strings.Contains(err.Error(), "--image missing.png:") {
		t.Fatalf("missing image err = %v", err)
	}

	failCreate = true
	_, err = runHTTPCLI(t, handler,
		"task", "create", "重复附件",
		"--workspace", agentNinoWorkspace,
		"--project", "demo",
		"--image", "pic.png",
	)
	if err == nil || err.Error() != "server returned 400: context_files[1] path is duplicated" {
		t.Fatalf("server attachment err = %v, want verbatim", err)
	}
}

func TestTaskListGetCancelAndSteerForCodex(t *testing.T) {
	originalRuntime := "runtime-original-123456789"
	runningRuntime := "runtime-running-123456789"
	cancelAt := "2026-11-30T02:30:00Z"
	var steerBody map[string]any
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/tasks" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, map[string]any{"tasks": []taskView{
				{
					ID:              "t-origin",
					Provider:        "codex",
					Status:          "queued",
					Priority:        42,
					Source:          "cli",
					TargetRuntimeID: &originalRuntime,
					Prompt:          "等待原机",
					CreatedAt:       "2026-11-30T01:00:00Z",
				},
				{
					ID:        "t-auto",
					Provider:  "codex",
					Status:    "queued",
					Source:    "auto",
					Prompt:    "闲时任务",
					CreatedAt: "2026-11-30T01:05:00Z",
				},
			}})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/tasks/t-origin" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, taskView{
				ID:                "t-origin",
				AgentID:           "a1",
				Provider:          "codex",
				Status:            "queued",
				Source:            "cli",
				TargetRuntimeID:   &originalRuntime,
				SessionGeneration: 3,
				Prompt:            "等待原机",
				Cwd:               "/repo",
				CreatedAt:         "2026-11-30T01:00:00Z",
				ContextFiles: []taskContextFileView{
					{Path: "pic.png", Size: 8, Kind: "image"},
				},
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/tasks/t-cancel/cancel" && r.Method == http.MethodPost:
			writeJSONResponse(w, http.StatusOK, taskView{
				ID:                "t-cancel",
				Provider:          "codex",
				Status:            "running",
				Source:            "cli",
				RuntimeID:         &runningRuntime,
				CancelRequestedAt: &cancelAt,
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/tasks/t-steer/steer" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&steerBody); err != nil {
				t.Fatalf("decode steer: %v", err)
			}
			writeJSONResponse(w, http.StatusAccepted, map[string]any{
				"id": "s1", "task_id": "t-steer", "message": steerBody["message"], "status": "pending", "created_at": "2026-11-30T03:00:00Z",
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler, "task", "list", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("task list: %v", err)
	}
	for _, want := range []string{
		"ENGINE",
		"RUNTIME",
		"POLICY",
		"wait:runtime-",
		"YOLO",
		"工作区可写",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("task list missing %q:\n%s", want, out)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("task list lines = %d, want header plus 2 rows:\n%s", len(lines), out)
	}
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "ID STATUS PRIORITY ENGINE RUNTIME POLICY CREATED ISSUE PROMPT" {
		t.Fatalf("task list header = %q", got)
	}
	fields := strings.Fields(lines[1])
	wantFields := []string{"t-origin", "queued", "42", "codex", "wait:runtime-", "YOLO"}
	if len(fields) < len(wantFields) {
		t.Fatalf("task list fields = %#v, want prefix %#v", fields, wantFields)
	}
	for i, want := range wantFields {
		if fields[i] != want {
			t.Fatalf("task list field %d = %q, want %q in row %q", i, fields[i], want, lines[1])
		}
	}

	out, err = runHTTPCLI(t, handler, "task", "get", "t-origin", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("task get: %v", err)
	}
	for _, want := range []string{
		"provider: codex",
		"target_runtime: " + originalRuntime,
		"session_generation: 3",
		"policy:   人工 Codex 运行：YOLO（danger-full-access，关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）",
		"waiting:  等待指定执行机 " + originalRuntime,
		"pic.png (8 B, image)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("task get missing %q:\n%s", want, out)
		}
	}

	out, err = runHTTPCLI(t, handler, "task", "cancel", "t-cancel", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("task cancel: %v", err)
	}
	for _, want := range []string{
		"task t-cancel: running (provider codex, policy YOLO)",
		"waiting: 已请求取消，等待执行机确认",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("task cancel missing %q:\n%s", want, out)
		}
	}

	out, err = runHTTPCLI(t, handler, "task", "steer", "t-steer", "先检查日志", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("task steer: %v", err)
	}
	if steerBody["message"] != "先检查日志" {
		t.Fatalf("steer body = %#v", steerBody)
	}
	if !strings.Contains(out, "steering message s1 queued (pending)") {
		t.Fatalf("task steer output = %s", out)
	}
}
