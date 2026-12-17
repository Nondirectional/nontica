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

func TestConversationSendAttachmentsAndPolicy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shot.png"), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}

	projectID := "p1"
	var paths []string
	var messageBody map[string]any
	failSend := false
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/conversations/c1" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, conversationView{
				ID:        "c1",
				ProjectID: &projectID,
				AgentID:   "a1",
				Provider:  "codex",
			})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/projects/p1" && r.Method == http.MethodGet:
			writeJSONResponse(w, http.StatusOK, projectView{ID: projectID, Name: "demo", RootPath: root})
		case r.URL.Path == "/api/workspaces/"+agentNinoWorkspace+"/conversations/c1/messages" && r.Method == http.MethodPost:
			if err := json.NewDecoder(r.Body).Decode(&messageBody); err != nil {
				t.Fatalf("decode message body: %v", err)
			}
			if failSend {
				writeJSONResponse(w, http.StatusBadRequest, map[string]any{"error": "context_files[1] must be an image (png, jpeg, webp or gif)"})
				return
			}
			writeJSONResponse(w, http.StatusCreated, taskView{
				ID:       "t1",
				Provider: "codex",
				Source:   "api",
				Status:   "queued",
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.Method + " " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler,
		"conversation", "send", "c1", "看一下附件",
		"--workspace", agentNinoWorkspace,
		"--model", "gpt-5",
		"--thinking", "high",
		"--context", "notes.md",
		"--image", "shot.png",
	)
	if err != nil {
		t.Fatalf("conversation send: %v\noutput:\n%s", err, out)
	}
	if len(paths) < 3 ||
		!strings.HasSuffix(paths[len(paths)-3], "/conversations/c1") ||
		!strings.HasSuffix(paths[len(paths)-2], "/projects/p1") ||
		!strings.HasSuffix(paths[len(paths)-1], "/conversations/c1/messages") {
		t.Fatalf("attachment resolution paths = %v", paths)
	}
	if messageBody["prompt"] != "看一下附件" || messageBody["model"] != "gpt-5" || messageBody["thinking_level"] != "high" {
		t.Fatalf("message body = %#v", messageBody)
	}
	files, ok := messageBody["context_files"].([]any)
	if !ok || len(files) != 2 {
		t.Fatalf("context_files = %#v", messageBody["context_files"])
	}
	first := files[0].(map[string]any)
	second := files[1].(map[string]any)
	if first["path"] != "notes.md" || first["kind"] != nil ||
		first["content_base64"] != base64.StdEncoding.EncodeToString([]byte("notes")) {
		t.Fatalf("plain attachment = %#v", first)
	}
	if second["path"] != "shot.png" || second["kind"] != "image" ||
		second["content_base64"] != base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("image attachment = %#v", second)
	}
	if !strings.Contains(out, "turn t1 queued (queued, provider codex, policy YOLO)") {
		t.Fatalf("send output = %s", out)
	}

	failSend = true
	_, err = runHTTPCLI(t, handler,
		"conversation", "send", "c1", "再看一次",
		"--workspace", agentNinoWorkspace,
		"--image", "shot.png",
	)
	if err == nil || err.Error() != "server returned 400: context_files[1] must be an image (png, jpeg, webp or gif)" {
		t.Fatalf("err = %v, want server validation text verbatim", err)
	}
}

func TestConversationShowShowsHistoricalProviderAndAttachments(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	projectID := "p1"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/" + agentNinoWorkspace:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case "/api/workspaces/" + agentNinoWorkspace + "/conversations/c1":
			writeJSONResponse(w, http.StatusOK, conversationView{
				ID:        "c1",
				ProjectID: &projectID,
				AgentID:   "a1",
				Provider:  "codex",
				Title:     "附件排查",
			})
		case "/api/workspaces/" + agentNinoWorkspace + "/conversations/c1/messages":
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"conversation_id": "c1",
				"truncated":       false,
				"tasks": []conversationTurnMessagesView{
					{
						TaskID:   "t1",
						Status:   "completed",
						Provider: "codex",
						Prompt:   "看一下附件",
						Messages: []messageView{
							{Seq: 1, Type: "user", Content: ptrString("看一下附件")},
						},
						ContextFiles: []taskContextFileView{
							{Path: "shot.png", Size: 8, Kind: "image"},
							{Path: "notes.md", Size: 5},
						},
					},
					{
						TaskID:        "t2",
						Status:        "failed",
						Provider:      "pi",
						Prompt:        "重试",
						FailureReason: "runtime_offline",
						Error:         "执行机离线",
						Messages:      []messageView{},
					},
				},
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "unexpected route " + r.URL.Path})
		}
	})

	out, err := runHTTPCLI(t, handler, "conversation", "show", "c1", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("conversation show: %v", err)
	}
	for _, want := range []string{
		"provider codex",
		"--- turn t1 (completed) ---",
		"provider: codex",
		"policy: 人工 Codex 运行：YOLO",
		"attachment: shot.png (8 B, image)",
		"attachment: notes.md (5 B, file)",
		"--- turn t2 (failed) ---",
		"provider: pi",
		"failure_reason: runtime_offline",
		"error: 执行机离线",
		"prompt: 重试",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("conversation show missing %q:\n%s", want, out)
		}
	}
}

func TestConversationListShowsProvider(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces/" + agentNinoWorkspace:
			writeJSONResponse(w, http.StatusOK, workspaceView{ID: agentNinoWorkspace, Name: "demo"})
		case "/api/workspaces/" + agentNinoWorkspace + "/conversations":
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"conversations": []conversationView{
					{ID: "c1", Provider: "codex", Title: "计划", UpdatedAt: "2026-11-30T02:00:00Z"},
				},
			})
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})
	out, err := runHTTPCLI(t, handler, "conversation", "list", "--workspace", agentNinoWorkspace)
	if err != nil {
		t.Fatalf("conversation list: %v", err)
	}
	if !strings.Contains(out, "PROVIDER") || !strings.Contains(out, "codex") {
		t.Fatalf("conversation list missing provider:\n%s", out)
	}
}
