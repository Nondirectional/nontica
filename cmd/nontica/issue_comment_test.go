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

// fakeIssueAPI answers the issue routes and records paths and bodies so
// tests can assert what `issue comment add` / `issue run` posted.
type fakeIssueAPI struct {
	paths  []string
	bodies []map[string]any
	// commentStatus, when non-zero, makes POST …/comments answer that
	// status with a server-style error body instead of 201 (conflict tests).
	commentStatus int
}

const fakeCommentJSON = `{"id":"c1a2b3c4-0000-0000-0000-000000000000","issue_id":"i1","author_type":"member","type":"comment","body":"看一下登录失败","agent_id":null,"source_task_id":null,"trigger_task_id":null,"dispatch":"queued","parent_id":null,"created_at":"2026-11-30T02:00:00Z"}`

func (f *fakeIssueAPI) handler() http.Handler {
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
		case strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodPost:
			if f.commentStatus != 0 {
				w.WriteHeader(f.commentStatus)
				_, _ = w.Write([]byte(`{"error":"comment rejected"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(fakeCommentJSON))
		case strings.HasSuffix(r.URL.Path, "/comments"):
			_, _ = w.Write([]byte(`{"comments":[` +
				`{"id":"c1","issue_id":"i1","author_type":"member","type":"comment","body":"先查日志","dispatch":"none","created_at":"2026-11-30T01:00:00Z"},` +
				`{"id":"c2","issue_id":"i1","author_type":"agent","type":"run_error","body":"run 失败\nexit status 1","dispatch":"none","created_at":"2026-11-30T02:00:00Z"},` +
				`{"id":"c3","issue_id":"i1","author_type":"system","type":"status_change","body":"状态 open → in_progress","dispatch":"none","created_at":"2026-11-30T03:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/issues/i1") && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"id":"i1","title":"登录失败排查","description":"","status":"in_progress","default_agent_id":null,"cwd":"/repo","workspace_id":"ws1","project_id":"p1","context_files":[],"auto_run":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T03:00:00Z",` +
				`"runs":[{"id":"t9","agent_id":"a1","status":"completed","prompt":"先查日志","cwd":"/repo","workspace_id":"ws1","source":"issue","priority":0,"created_at":"2026-11-30T02:00:00Z","trigger_comment_id":"c1a2b3c4-0000-0000-0000-000000000000","coalesced_comment_ids":["c2"]}],` +
				`"comments":[{"id":"c1","issue_id":"i1","author_type":"member","type":"comment","body":"先查日志","dispatch":"none","created_at":"2026-11-30T01:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_, _ = w.Write([]byte(`{"projects":[{"id":"p1","workspace_id":"ws1","name":"demo","root_path":"/repo","default_agent_id":null,"instruction":"","created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/agents"):
			_, _ = w.Write([]byte(`{"agents":[{"id":"a1","workspace_id":"ws1","name":"Nino","system_key":"nino","runtime_id":null,"instruction":"","max_concurrent_tasks":1,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z"}]}`))
		case strings.HasSuffix(r.URL.Path, "/issues"):
			_, _ = w.Write([]byte(`{"id":"i1","title":"登录失败排查","description":"","status":"open","default_agent_id":null,"cwd":"/repo","workspace_id":"ws1","project_id":"p1","context_files":[],"auto_run":false,"created_at":"2026-11-30T01:00:00Z","updated_at":"2026-11-30T01:00:00Z","comments":[{"id":"c0","issue_id":"i1","author_type":"member","type":"comment","body":"描述首评","dispatch":"none","created_at":"2026-11-30T01:00:00Z"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	})
	return mux
}

// runIssueCmd runs the CLI against a fresh fake server, capturing stdout.
func runIssueCmd(t *testing.T, f *fakeIssueAPI, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	t.Setenv("NONTICA_SERVER_URL", srv.URL)
	root := &cobra.Command{Use: "nontica", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", "", "daemon bearer token")
	root.PersistentFlags().String("workspace", os.Getenv(workspaceEnvVar), "workspace id or name")
	root.AddCommand(newIssueCmd())
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	restore := captureStdout(t)
	err := root.ExecuteContext(t.Context())
	out := restore()
	return out, err
}

// runIssueCmdCaptureStderr is runIssueCmd that also returns what the command
// wrote to stderr (the hidden `issue run` alias prints its hint there).
func runIssueCmdCaptureStderr(t *testing.T, f *fakeIssueAPI, args ...string) (string, string, error) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	t.Setenv("NONTICA_SERVER_URL", srv.URL)
	root := &cobra.Command{Use: "nontica", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", "", "daemon bearer token")
	root.PersistentFlags().String("workspace", os.Getenv(workspaceEnvVar), "workspace id or name")
	root.AddCommand(newIssueCmd())
	stderr := &strings.Builder{}
	root.SetOut(io.Discard)
	root.SetErr(stderr)
	root.SetArgs(args)
	restore := captureStdout(t)
	err := root.ExecuteContext(t.Context())
	out := restore()
	return out, stderr.String(), err
}

func TestIssueCommentAddPostsBodyAndPrintsDispatch(t *testing.T) {
	f := &fakeIssueAPI{}
	out, err := runIssueCmd(t, f, "issue", "comment", "add", "i1", "--body", "看一下登录失败")
	if err != nil {
		t.Fatalf("comment add: %v", err)
	}
	if got := strings.Join(f.paths, ","); !strings.Contains(got, "POST /api/workspaces/ws1/issues/i1/comments") {
		t.Fatalf("expected POST to comments endpoint, got paths: %s", got)
	}
	body := f.bodies[len(f.bodies)-1]
	if body["body"] != "看一下登录失败" {
		t.Fatalf("unexpected body: %v", body)
	}
	if v, ok := body["notify"]; ok && v == false {
		t.Fatalf("notify must default to true (absent or true), got %v", body)
	}
	if !strings.Contains(out, "已添加评论 c1a2b3c4") {
		t.Fatalf("expected comment id in output, got: %s", out)
	}
	if !strings.Contains(out, "已排队 run") {
		t.Fatalf("expected dispatch label in output, got: %s", out)
	}
}

func TestIssueCommentAddPositionalBody(t *testing.T) {
	f := &fakeIssueAPI{}
	if _, err := runIssueCmd(t, f, "issue", "comment", "add", "i1", "直接写的正文"); err != nil {
		t.Fatalf("comment add positional: %v", err)
	}
	if body := f.bodies[len(f.bodies)-1]["body"]; body != "直接写的正文" {
		t.Fatalf("unexpected body: %v", f.bodies[len(f.bodies)-1])
	}
}

func TestIssueCommentAddNoNotify(t *testing.T) {
	f := &fakeIssueAPI{}
	if _, err := runIssueCmd(t, f, "issue", "comment", "add", "i1", "--body", "记一笔", "--no-notify"); err != nil {
		t.Fatalf("comment add --no-notify: %v", err)
	}
	body := f.bodies[len(f.bodies)-1]
	if body["notify"] != false {
		t.Fatalf("expected notify:false, got %v", body)
	}
	if !strings.Contains(strings.Join(f.paths, ","), "POST /api/workspaces/ws1/issues/i1/comments") {
		t.Fatalf("unexpected paths: %v", f.paths)
	}
}

func TestIssueCommentListTailSendsLimit(t *testing.T) {
	f := &fakeIssueAPI{}
	out, err := runIssueCmd(t, f, "issue", "comment", "list", "i1", "--tail", "5")
	if err != nil {
		t.Fatalf("comment list: %v", err)
	}
	if !strings.Contains(strings.Join(f.paths, ","), "/comments?limit=5") {
		t.Fatalf("expected limit=5 query, got paths: %v", f.paths)
	}
	// Timeline order is oldest → newest; run_error keeps two body lines.
	if !strings.Contains(out, "先查日志") || !strings.Contains(out, "run 失败") || !strings.Contains(out, "exit status 1") {
		t.Fatalf("expected comment bodies in output, got: %s", out)
	}
}

func TestIssueRunIsHiddenAliasPostingComment(t *testing.T) {
	run := newIssueRunCmd()
	if !run.Hidden {
		t.Fatal("issue run must be a hidden command")
	}
	f := &fakeIssueAPI{}
	out, stderr, err := runIssueCmdCaptureStderr(t, f, "issue", "run", "i1", "--prompt", "继续排查")
	if err != nil {
		t.Fatalf("issue run: %v", err)
	}
	if got := strings.Join(f.paths, ","); !strings.Contains(got, "POST /api/workspaces/ws1/issues/i1/comments") {
		t.Fatalf("issue run must POST to comments, got: %s", got)
	}
	body := f.bodies[len(f.bodies)-1]
	if body["body"] != "继续排查" {
		t.Fatalf("unexpected body: %v", body)
	}
	if v, ok := body["notify"]; ok && v == false {
		t.Fatalf("issue run must default to notify:true, got %v", body)
	}
	if !strings.Contains(stderr, "提示：issue run 已改为 issue comment add；本次已按发评论处理。") {
		t.Fatalf("expected deprecation hint on stderr, got: %s", stderr)
	}
	if !strings.Contains(out, "已排队 run") {
		t.Fatalf("expected queued hint in output, got: %s", out)
	}
}

func TestIssueShowPrintsCommentsAndTriggerCommentID(t *testing.T) {
	f := &fakeIssueAPI{}
	out, err := runIssueCmd(t, f, "issue", "show", "i1")
	if err != nil {
		t.Fatalf("issue show: %v", err)
	}
	if !strings.Contains(out, "评论（1）") {
		t.Fatalf("expected 评论（1） header, got: %s", out)
	}
	if !strings.Contains(out, "先查日志") {
		t.Fatalf("expected comment line in output, got: %s", out)
	}
	if !strings.Contains(out, "c1a2b3c4") {
		t.Fatalf("expected run trigger_comment_id prefix in output, got: %s", out)
	}
}

func TestIssueCreatePrintsFirstCommentHint(t *testing.T) {
	f := &fakeIssueAPI{}
	out, err := runIssueCmd(t, f, "issue", "create", "登录失败排查", "--project", "demo", "--description", "描述首评")
	if err != nil {
		t.Fatalf("issue create: %v", err)
	}
	if !strings.Contains(out, "首评已写入时间线") {
		t.Fatalf("expected first-comment hint, got: %s", out)
	}
}
