package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// followupBackend answers two Execute calls: the first is the conversation
// turn (completed, output "answer"), the second is the follow-up one-off. It
// records the second call's options and prompt, reads the instruction file
// while the run is still alive, and returns followupOutput as the result.
type followupBackend struct {
	mu             sync.Mutex
	calls          int
	turnErr        error // when set, the turn's Execute fails
	turnOpts       agent.ExecOptions
	actualModel    string
	followupOpts   agent.ExecOptions
	followupPrompt string
	instruction    string
	instrErr       error
	followupOutput string
	// helperStatus, when set, is the status the SECOND/THIRD (helper) call
	// returns; the conversation-title tests use it to pin the "run did not
	// complete" path (12-11).
	helperStatus agent.Status
	// models records the Model of every Execute call, in order, so the
	// title-then-follow-up sequencing can be asserted.
	models []string
}

func (b *followupBackend) Execute(_ context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
	b.mu.Lock()
	b.calls++
	n := b.calls
	b.models = append(b.models, opts.Model)
	if n == 1 {
		b.turnOpts = opts
	} else {
		b.followupOpts = opts
		b.followupPrompt = prompt
		for _, p := range opts.AppendSystemPrompts {
			data, err := os.ReadFile(p)
			if err != nil {
				b.instrErr = err
				continue
			}
			b.instruction += string(data)
		}
	}
	output := b.followupOutput
	status := agent.StatusCompleted
	if n == 1 {
		if b.turnErr != nil {
			b.mu.Unlock()
			return nil, b.turnErr
		}
		output = "answer"
	} else if b.helperStatus != "" {
		status = b.helperStatus
	}
	b.mu.Unlock()

	messages := make(chan agent.Message)
	close(messages)
	result := make(chan agent.Result, 1)
	result <- agent.Result{Status: status, Output: output, SessionID: "session-1", ActualModel: b.actualModel}
	close(result)
	return &agent.Session{Pid: 0, Messages: messages, Result: result}, nil
}

// followupServer is a daemon-facing test server: the task lifecycle endpoints
// the daemon touches, plus the two follow-up endpoints under test.
type followupServer struct {
	mu             sync.Mutex
	paths          []string
	excerpt        string
	contextStatus  int
	reported       *protocol.ReportFollowupSuggestionsRequest
	followupStatus int
	// title is the last conversation_title report body; the conversation-title
	// tests (12-11) reuse this server instead of growing a second fake.
	title *string
	// titleStatus, when non-zero, is answered for conversation_title instead of
	// 200 (e.g. 409 "no longer pending").
	titleStatus int
}

func (s *followupServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		task := "/api/daemon/tasks/abc"
		switch {
		case r.Method == http.MethodGet && r.URL.Path == task+"/status":
			_, _ = w.Write([]byte(`{"task_id":"abc","status":"running"}`))
		case r.Method == http.MethodPost && r.URL.Path == task+"/start":
			_, _ = w.Write([]byte(`{"id":"abc","status":"running"}`))
		case r.Method == http.MethodPost && r.URL.Path == task+"/messages":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == task+"/complete":
			_, _ = w.Write([]byte(`{"id":"abc","status":"completed"}`))
		case r.Method == http.MethodPost && r.URL.Path == task+"/fail":
			_, _ = w.Write([]byte(`{"id":"abc","status":"failed"}`))
		case r.Method == http.MethodGet && r.URL.Path == task+"/followup_context":
			s.mu.Lock()
			status, excerpt := s.contextStatus, s.excerpt
			s.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"task is not completed"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.FollowupContextResponse{TaskID: "abc", ConversationID: "cv-1", Prompt: excerpt})
		case r.Method == http.MethodPost && r.URL.Path == task+"/conversation_title":
			var req protocol.ReportConversationTitleRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.mu.Lock()
			s.title = &req.Title
			status := s.titleStatus
			s.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"conversation title is not pending"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.ReportConversationTitleResponse{ConversationID: "cv-1", Title: req.Title})
		case r.Method == http.MethodPost && r.URL.Path == task+"/followup_suggestions":
			var req protocol.ReportFollowupSuggestionsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			s.mu.Lock()
			s.reported = &req
			status := s.followupStatus
			s.mu.Unlock()
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"task is not a completed conversation turn"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.ReportFollowupSuggestionsResponse(req))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func (s *followupServer) saw(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.paths {
		if p == path {
			return true
		}
	}
	return false
}

func (s *followupServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.paths {
		if p == path {
			n++
		}
	}
	return n
}

func newFollowupTestDaemon(t *testing.T, backend agent.Backend, server *followupServer) *Daemon {
	t.Helper()
	srv := httptest.NewServer(server.handler())
	t.Cleanup(srv.Close)

	root := t.TempDir()
	t.Setenv("HOME", root) // keep the conversation session file out of ~/.nontica
	cfg := Config{
		ServerURL:          srv.URL,
		DaemonToken:        "t",
		WorkspacesRoot:     root,
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, logger, backend)
	d.client = NewClient(cfg, "d1", srv.Client())
	d.reports = newTerminalReportStore(cfg, "d1", logger)
	return d
}

// runTurnAndFollowup drives one handleTask call and waits for the follow-up
// goroutine (taskWG) so assertions never race with the background run.
func runTurnAndFollowup(t *testing.T, d *Daemon, task protocol.ClaimedTask) {
	t.Helper()
	d.handleTask(context.Background(), task)
	waitForFollowup(t, d)
}

func waitForFollowup(t *testing.T, d *Daemon) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		d.taskWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("follow-up goroutine did not finish")
	}
}

func followupTask(followup bool, conversationID string) protocol.ClaimedTask {
	return protocol.ClaimedTask{
		ID: "abc", Cwd: "", Prompt: "hello", Model: "m1", ThinkingLevel: "off",
		ConversationID: conversationID, AgentFollowupSuggestions: followup,
	}
}

func TestHandleTaskFollowupSuggestionsHappyPath(t *testing.T) {
	excerpt := "### 用户\nhello\n### 助手\nanswer"
	backend := &followupBackend{followupOutput: `{"suggestions":[{"label":" 深入细节 ","prompt":" 这段逻辑的边界条件是什么？ "},{"label":"深入细节","prompt":"这段逻辑的边界条件是什么？"},{"label":"换个角度","prompt":"如果换成异步实现会怎样？"},{"label":"落地实操","prompt":"我该怎么在本地跑起来？"}]}`}
	server := &followupServer{excerpt: excerpt}
	d := newFollowupTestDaemon(t, backend, server)
	task := followupTask(true, "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls, opts, prompt, instruction, instrErr := backend.calls, backend.followupOpts, backend.followupPrompt, backend.instruction, backend.instrErr
	backend.mu.Unlock()
	if calls != 2 {
		t.Fatalf("Execute calls = %d, want 2 (turn + follow-up)", calls)
	}
	if instrErr != nil {
		t.Fatalf("instruction file could not be read during the run: %v", instrErr)
	}
	if !strings.Contains(instruction, `{"suggestions":[{"label":"…","prompt":"…"}]}`) {
		t.Fatalf("instruction file must contain the JSON output contract; got %q", instruction)
	}
	if prompt != excerpt {
		t.Fatalf("follow-up prompt = %q, want the server-rendered excerpt", prompt)
	}
	if opts.SessionPath != "" || opts.ThinkingLevel != "off" || opts.Timeout != followupRunTimeout {
		t.Fatalf("follow-up ExecOptions = %+v, want session-free, thinking off, 60s timeout", opts)
	}
	if len(opts.AppendSystemPrompts) != 1 {
		t.Fatalf("AppendSystemPrompts = %v, want exactly the instruction file", opts.AppendSystemPrompts)
	}
	if opts.Skills != nil || opts.ExtensionPaths != nil || opts.MCPExtensionPath != "" || opts.InheritPiMCP || opts.InheritPiExtensions {
		t.Fatalf("follow-up run must not carry skills / extensions / MCP: %+v", opts)
	}
	// buildPiArgs adds --approve unconditionally; the one-off run must undo
	// it (and drop skills / prompt templates / tools) through ExtraArgs,
	// which are appended last so they win.
	if !reflect.DeepEqual(opts.ExtraArgs, helperPiArgs) {
		t.Fatalf("follow-up ExtraArgs = %v, want %v", opts.ExtraArgs, helperPiArgs)
	}
	if opts.Model != task.Model || opts.Cwd != task.Cwd {
		t.Fatalf("follow-up Model/Cwd = %q/%q, want %q/%q", opts.Model, opts.Cwd, task.Model, task.Cwd)
	}
	if opts.ExecutablePath != d.cfg.PiExecutable || opts.Logger == nil {
		t.Fatalf("ExecutablePath/Logger = %q/%v", opts.ExecutablePath, opts.Logger)
	}
	for _, p := range opts.AppendSystemPrompts {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("instruction file %s must be removed after the run (stat err = %v)", p, err)
		}
	}

	server.mu.Lock()
	reported := server.reported
	server.mu.Unlock()
	if reported == nil {
		t.Fatal("server did not receive the follow-up suggestions report")
	}
	want := []protocol.FollowupSuggestion{
		{Label: "深入细节", Prompt: "这段逻辑的边界条件是什么？"},
		{Label: "换个角度", Prompt: "如果换成异步实现会怎样？"},
		{Label: "落地实操", Prompt: "我该怎么在本地跑起来？"},
	}
	if len(reported.Suggestions) != 3 {
		t.Fatalf("reported %d suggestions, want 3: %+v", len(reported.Suggestions), reported.Suggestions)
	}
	for i := range want {
		if reported.Suggestions[i] != want[i] {
			t.Fatalf("suggestion[%d] = %+v, want %+v", i, reported.Suggestions[i], want[i])
		}
	}
	if !server.saw("POST /api/daemon/tasks/abc/complete") || !server.saw("POST /api/daemon/tasks/abc/start") {
		t.Fatal("the turn's own lifecycle reports must be unaffected")
	}
}

func TestHandleTaskFollowupSuggestionsSkipped(t *testing.T) {
	cases := []struct {
		name string
		task func() protocol.ClaimedTask
	}{
		{name: "switch off", task: func() protocol.ClaimedTask { return followupTask(false, "cv-1") }},
		{name: "not a conversation turn", task: func() protocol.ClaimedTask { return followupTask(true, "") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &followupBackend{}
			server := &followupServer{excerpt: "### 用户\nhello"}
			d := newFollowupTestDaemon(t, backend, server)
			task := tc.task()
			task.Cwd = t.TempDir()
			runTurnAndFollowup(t, d, task)
			assertNoFollowup(t, backend, server)
		})
	}
}

func TestHandleTaskFollowupSuggestionsFailedTurn(t *testing.T) {
	backend := &followupBackend{turnErr: errors.New("pi exploded")}
	server := &followupServer{excerpt: "### 用户\nhello"}
	d := newFollowupTestDaemon(t, backend, server)
	task := followupTask(true, "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)
	assertNoFollowup(t, backend, server)
}

func TestHandleTaskFollowupSuggestionsNotJSON(t *testing.T) {
	backend := &followupBackend{followupOutput: "I cannot think of anything to ask."}
	server := &followupServer{excerpt: "### 用户\nhello"}
	d := newFollowupTestDaemon(t, backend, server)
	task := followupTask(true, "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)
	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	if calls != 2 {
		t.Fatalf("Execute calls = %d, want 2", calls)
	}
	server.mu.Lock()
	reported := server.reported
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("unparseable output must be dropped, got a report: %+v", reported)
	}
}

func TestHandleTaskFollowupSuggestionsContextConflict(t *testing.T) {
	backend := &followupBackend{followupOutput: `{"suggestions":[]}`}
	server := &followupServer{excerpt: "### 用户\nhello", contextStatus: http.StatusConflict}
	d := newFollowupTestDaemon(t, backend, server)
	task := followupTask(true, "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)
	assertNoFollowup(t, backend, server)
	if !server.saw("GET /api/daemon/tasks/abc/followup_context") {
		t.Fatal("followup_context must be requested before skipping")
	}
}

func assertNoFollowup(t *testing.T, backend *followupBackend, server *followupServer) {
	t.Helper()
	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	server.mu.Lock()
	reported := server.reported
	server.mu.Unlock()
	if calls > 1 {
		t.Fatalf("Execute calls = %d, want no follow-up run", calls)
	}
	if reported != nil {
		t.Fatalf("follow-up report must not be sent: %+v", reported)
	}
}
