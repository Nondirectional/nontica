package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// fakeConversationAPI answers the conversation routes and records the bodies
// so tests can assert what `send` / `create` posted.
type fakeConversationAPI struct {
	paths  []string
	bodies []map[string]any
	// taskArchiveStatus, when non-zero, makes DELETE /tasks/t1 answer that
	// status with a server-style error body instead of 204 (conflict tests).
	taskArchiveStatus int
}

func (f *fakeConversationAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []workspaceView{{ID: "ws1", Name: "solo"}}})
	})
	mux.HandleFunc("/api/workspaces/", func(w http.ResponseWriter, r *http.Request) {
		f.paths = append(f.paths, r.Method+" "+r.URL.RequestURI())
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.bodies = append(f.bodies, body)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/conversations") && r.Method == http.MethodPost:
			// 服务端语义的简化模拟：响应的 project_id 回显请求里的；请求没给
			// 时为 null（工作区对话）—— agent 自动带出由下方 auto-bound 用例
			// 单独模拟。
			if pid := f.bodies[len(f.bodies)-1]["project_id"]; pid != nil {
				_, _ = w.Write([]byte(`{"id":"c1","workspace_id":"ws1","project_id":"` + pid.(string) + `","agent_id":"a1","title":"","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}`))
			} else {
				_, _ = w.Write([]byte(`{"id":"c1","workspace_id":"ws1","project_id":null,"agent_id":"a1","title":"","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}`))
			}
		case strings.HasSuffix(r.URL.Path, "/conversations"):
			_, _ = w.Write([]byte(`{"conversations":[{"id":"c1","workspace_id":"ws1","project_id":"p1","agent_id":"a1","title":"计划","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T02:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/messages") && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"t2","agent_id":"a1","status":"queued","prompt":"下一题","workspace_id":"ws1","project_id":"p1","source":"api","priority":0,"cwd":"/repo","created_at":"2026-11-30T02:00:00Z"}`))
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(`{"conversation_id":"c1","tasks":[{"task_id":"t1","status":"completed","messages":[{"seq":1,"type":"user","content":"你好","created_at":"2026-11-30T01:00:00Z"},{"seq":2,"type":"assistant","content":"在的","created_at":"2026-11-30T01:00:00Z"}]}],"truncated":false}`))
		case r.URL.Path == "/api/workspaces/ws1/projects":
			_, _ = w.Write([]byte(`{"projects":[{"id":"p1","workspace_id":"ws1","name":"demo","root_path":"/repo","default_agent_id":null,"instruction":"","created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}]}`))
		case strings.HasPrefix(r.URL.Path, "/api/workspaces/ws1/projects/"):
			_, _ = w.Write([]byte(`{"id":"p1","workspace_id":"ws1","name":"demo","root_path":"/repo","default_agent_id":null,"instruction":"","created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}`))
		case r.URL.Path == "/api/workspaces/ws1/agents":
			_, _ = w.Write([]byte(`{"agents":[{"id":"a1","workspace_id":"ws1","name":"Nino","system_key":"nino","runtime_id":null,"instruction":"","max_concurrent_tasks":1,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}]}`))
		case strings.HasPrefix(r.URL.Path, "/api/workspaces/ws1/agents/"):
			_, _ = w.Write([]byte(`{"id":"a1","workspace_id":"ws1","name":"Nino","system_key":"nino","runtime_id":null,"instruction":"","max_concurrent_tasks":1,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}`))
		case strings.HasSuffix(r.URL.Path, "/conversations/c1/restore") && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"c1","workspace_id":"ws1","project_id":"p1","agent_id":"a1","title":"计划","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T03:00:00Z"}`))
		case strings.HasSuffix(r.URL.Path, "/conversations/c1") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/conversations/c1"):
			_, _ = w.Write([]byte(`{"id":"c1","workspace_id":"ws1","project_id":"p1","agent_id":"a1","title":"计划","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T02:00:00Z"}`))
		case strings.HasSuffix(r.URL.Path, "/tasks/t1/restore") && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"t1","agent_id":"a1","status":"completed","archived":false,"workspace_id":"ws1","prompt":"hello","cwd":"/repo","source":"api","priority":0,"created_at":"2026-11-30T01:00:00Z"}`))
		case strings.HasSuffix(r.URL.Path, "/tasks/t1") && r.Method == http.MethodDelete:
			if f.taskArchiveStatus != 0 {
				w.WriteHeader(f.taskArchiveStatus)
				_, _ = w.Write([]byte(`{"error":"task is not terminal; cancel it first"}`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/tasks"):
			_, _ = w.Write([]byte(`{"tasks":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	})
	return mux
}

func runConversationCmd(t *testing.T, f *fakeConversationAPI, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	// A fresh root: the persistent --server flag defaults to the env value,
	// exactly like the real binary.
	t.Setenv("NONTICA_SERVER_URL", srv.URL)
	root := &cobra.Command{Use: "nontica", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", "", "daemon bearer token")
	root.PersistentFlags().String("workspace", os.Getenv(workspaceEnvVar), "workspace id or name")
	root.AddCommand(newConversationCmd(), newTaskCmd())
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	// Commands print their reports with fmt.Println → capture os.Stdout.
	restore := captureStdout(t)
	err := root.ExecuteContext(t.Context())
	out := restore()
	return out, err
}

// captureStdout swaps os.Stdout for a pipe for the duration of one command
// and returns the text written once the command finished.
func captureStdout(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdout
	os.Stdout = w
	return func() string {
		os.Stdout = old
		_ = w.Close()
		data, _ := io.ReadAll(r)
		return string(data)
	}
}

func TestConversationSendPostsPromptAndPrintsTurn(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "conversation", "send", "c1", "下一题")
	if err != nil {
		t.Fatalf("send: err = %v, out = %s", err, out)
	}
	if len(f.bodies) != 1 || f.bodies[0]["prompt"] != "下一题" {
		t.Fatalf("body = %+v", f.bodies)
	}
	if !strings.Contains(out, "turn t2 queued") {
		t.Fatalf("out = %q", out)
	}
}

func TestConversationCreateResolvesProjectAndAgent(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "conversation", "create", "--project", "demo", "--agent", "Nino", "--title", "计划")
	if err != nil {
		t.Fatalf("create: err = %v, out = %s", err, out)
	}
	if len(f.bodies) != 1 || f.bodies[0]["project_id"] != "p1" || f.bodies[0]["agent_id"] != "a1" || f.bodies[0]["title"] != "计划" {
		t.Fatalf("body = %+v", f.bodies)
	}
}

func TestTaskListAllAddsIncludeConversations(t *testing.T) {
	f := &fakeConversationAPI{}
	_, err := runConversationCmd(t, f, "task", "list", "--all")
	if err != nil {
		t.Fatalf("task list --all: err = %v", err)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "include_conversations=1") {
		t.Fatalf("paths = %s", joined)
	}
}

func TestConversationShowReplaysTurns(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "conversation", "show", "c1")
	if err != nil {
		t.Fatalf("show: err = %v, out = %s", err, out)
	}
	for _, want := range []string{"--- turn t1 (completed) ---", "你好", "在的"} {
		if !strings.Contains(out, want) {
			t.Fatalf("out missing %q: %s", want, out)
		}
	}
}

// TestConversationCreateProjectless pins AC6: without --project the body has
// no project_id key (the server then creates a workspace-level conversation),
// a positional title is accepted, and list prints '-' in the PROJECT column
// for a project-less row.
func TestConversationCreateProjectless(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "conversation", "create", "工作区聊天")
	if err != nil {
		t.Fatalf("create: err = %v, out = %s", err, out)
	}
	if len(f.bodies) != 1 {
		t.Fatalf("bodies = %+v", f.bodies)
	}
	if _, has := f.bodies[0]["project_id"]; has {
		t.Fatalf("body must omit project_id, got %+v", f.bodies[0])
	}
	if f.bodies[0]["title"] != "工作区聊天" {
		t.Fatalf("title = %+v", f.bodies[0]["title"])
	}
	if !strings.Contains(out, "created at workspace level") {
		t.Fatalf("out = %s", out)
	}
	if strings.Contains(out, "created in project") {
		t.Fatalf("must not print the project line for a project-less conversation: %s", out)
	}
}

func TestConversationCreateTitleConflict(t *testing.T) {
	f := &fakeConversationAPI{}
	_, err := runConversationCmd(t, f, "conversation", "create", "--title", "a", "b")
	if err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("want a title conflict error, got %v", err)
	}
	if len(f.bodies) != 0 {
		t.Fatalf("no request must be sent on a conflict, got %+v", f.bodies)
	}
}

// TestConversationCreateAutoBoundReportsProject 钉住 12-08 的服务端推导：
// CLI 不传 --project，但选中的 agent 绑定了项目 → 服务端自动带出，响应
// project_id 非空，输出必须反映真实结果（不是“workspace level”）。
func TestConversationCreateAutoBoundReportsProject(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/workspaces":
			_ = json.NewEncoder(w).Encode(map[string]any{"workspaces": []workspaceView{{ID: "ws1", Name: "solo"}}})
		case r.URL.Path == "/api/workspaces/ws1/conversations" && r.Method == http.MethodPost:
			// agent 绑定项目 p1，服务端自动带出。
			_, _ = w.Write([]byte(`{"id":"c1","workspace_id":"ws1","project_id":"p1","agent_id":"a1","title":"","archived":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}`))
		case r.URL.Path == "/api/workspaces/ws1/agents":
			_, _ = w.Write([]byte(`{"agents":[{"id":"a1","workspace_id":"ws1","name":"bound","project_id":"p1","max_concurrent_tasks":1}]}`))
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("NONTICA_SERVER_URL", srv.URL)
	root := &cobra.Command{Use: "nontica", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", "", "daemon bearer token")
	root.PersistentFlags().String("workspace", "", "workspace id or name")
	root.AddCommand(newConversationCmd())
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"conversation", "create", "--agent", "bound"})
	restore := captureStdout(t)
	err := root.ExecuteContext(t.Context())
	out := restore()
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.Contains(out, "project auto-bound from agent") {
		t.Fatalf("out = %q, want the auto-bound notice", out)
	}
}
