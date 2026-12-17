package daemon

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

type codexHelperCall struct {
	prompt      string
	opts        agent.ExecOptions
	instruction string
}

type codexHelperFunc func(context.Context, string, agent.ExecOptions) (*agent.Session, error)

func replaceCodexHelper(t *testing.T, fn codexHelperFunc) {
	t.Helper()
	previous := executeCodexHelper
	executeCodexHelper = fn
	t.Cleanup(func() { executeCodexHelper = previous })
}

func newCodexAssistTestDaemon(
	t *testing.T,
	server *followupServer,
	models []protocol.RuntimeModel,
	acknowledged bool,
) (*Daemon, *followupBackend, *runtimeModels) {
	t.Helper()
	srv := httptest.NewServer(server.handler())
	t.Cleanup(srv.Close)

	root := t.TempDir()
	t.Setenv("HOME", root)
	cfg := Config{
		ServerURL:          srv.URL,
		DaemonToken:        "t",
		WorkspacesRoot:     root,
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		CodexExecutable:    "/fixture/codex",
		DeviceName:         "test",
		Providers:          []string{protocol.ProviderCodex},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	backend := &followupBackend{}
	d := New(cfg, logger, nil)
	codexEngine := mockEngine(protocol.ProviderCodex, backend)
	codexEngine.executable = d.cfg.CodexExecutable
	d.engines[protocol.ProviderCodex] = codexEngine

	cache := newRuntimeModels()
	cache.setModels(models)
	if acknowledged {
		cache.markModelsReported(cache.pendingModels())
	}
	d.installRuntime(Runtime{ID: "r", Provider: protocol.ProviderCodex, models: cache})
	d.client = NewClient(d.cfg, "d1", srv.Client())
	d.reports = newTerminalReportStore(d.cfg, "d1", logger)
	return d, backend, cache
}

func codexAssistTask(t *testing.T, model, toolModel string) protocol.ClaimedTask {
	t.Helper()
	return protocol.ClaimedTask{
		ID:                     "abc",
		Provider:               protocol.ProviderCodex,
		RuntimeID:              "r",
		Source:                 "api",
		Prompt:                 "帮我修复登录页的验证码超时",
		Cwd:                    t.TempDir(),
		Model:                  model,
		ConversationID:         "cv-1",
		SessionGeneration:      1,
		CodexThreadState:       "fresh",
		ToolModel:              toolModel,
		ConversationNeedsTitle: toolModel != "",
	}
}

func completedCodexHelperSession(output string, pid int) *agent.Session {
	messages := make(chan agent.Message)
	close(messages)
	results := make(chan agent.Result, 1)
	results <- agent.Result{Status: agent.StatusCompleted, Output: output}
	close(results)
	return &agent.Session{Pid: pid, Messages: messages, Result: results}
}

func captureCodexHelperCalls(
	calls chan<- codexHelperCall,
	output func(prompt string, opts agent.ExecOptions) (*agent.Session, error),
) codexHelperFunc {
	return func(ctx context.Context, prompt string, opts agent.ExecOptions) (*agent.Session, error) {
		var instruction string
		if len(opts.AppendSystemPrompts) == 1 {
			data, _ := os.ReadFile(opts.AppendSystemPrompts[0])
			instruction = string(data)
		}
		calls <- codexHelperCall{prompt: prompt, opts: opts, instruction: instruction}
		return output(prompt, opts)
	}
}

func assertIsolatedCodexHelperOptions(
	t *testing.T,
	call codexHelperCall,
	wantModel, wantExecutable string,
	wantTimeout time.Duration,
	wantInstruction string,
) {
	t.Helper()
	if call.opts.Logger == nil {
		t.Fatal("helper Logger is nil")
	}
	if len(call.opts.AppendSystemPrompts) != 1 {
		t.Fatalf("AppendSystemPrompts = %v, want exactly one instruction file", call.opts.AppendSystemPrompts)
	}
	instructionPath := call.opts.AppendSystemPrompts[0]
	if !strings.Contains(call.instruction, wantInstruction) {
		t.Fatalf("instruction file = %q, want contract marker %q", call.instruction, wantInstruction)
	}
	if _, err := os.Stat(instructionPath); !os.IsNotExist(err) {
		t.Fatalf("instruction file %s must be removed after the run (stat err = %v)", instructionPath, err)
	}

	got := call.opts
	got.Logger = nil
	got.AppendSystemPrompts = []string{"<instruction>"}
	want := agent.ExecOptions{
		Model:               wantModel,
		AppendSystemPrompts: []string{"<instruction>"},
		ExecutablePath:      wantExecutable,
		Timeout:             wantTimeout,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExecuteCodexHelper options = %+v, want only isolated fields %+v", got, want)
	}
}

func TestCodexConversationTitleUsesConfirmedWorkspaceToolModel(t *testing.T) {
	server := &followupServer{}
	d, backend, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{
		{ID: "turn-model", Provider: "openai"},
		{ID: "tool-model", Provider: "openai"},
	}, true)
	calls := make(chan codexHelperCall, 2)
	replaceCodexHelper(t, captureCodexHelperCalls(calls, func(string, agent.ExecOptions) (*agent.Session, error) {
		return completedCodexHelperSession("“标题：修复登录页验证码超时。”\n多余内容", 0), nil
	}))

	task := codexAssistTask(t, "turn-model", "tool-model")
	runTurnAndFollowup(t, d, task)

	var call codexHelperCall
	select {
	case call = <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("Codex title helper was not called")
	}
	if call.prompt != task.Prompt {
		t.Fatalf("title prompt = %q, want first user message %q", call.prompt, task.Prompt)
	}
	assertIsolatedCodexHelperOptions(t, call, "tool-model", d.cfg.CodexExecutable, titleRunTimeout, "[会话标题]")

	backend.mu.Lock()
	turnCalls := backend.calls
	backend.mu.Unlock()
	if turnCalls != 1 {
		t.Fatalf("backend Execute calls = %d, want only the original turn", turnCalls)
	}
	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported == nil || *reported != "修复登录页验证码超时" {
		t.Fatalf("conversation title report = %v, want normalised tool-model title", reported)
	}
	if got := server.count("POST /api/daemon/tasks/abc/complete"); got != 1 {
		t.Fatalf("complete reports = %d, want 1", got)
	}
	if got := server.count("POST /api/daemon/tasks/abc/fail"); got != 0 {
		t.Fatalf("fail reports = %d, want 0", got)
	}
}

func TestCodexFollowupSuggestionsUseActualTurnModel(t *testing.T) {
	for _, tc := range []struct {
		name        string
		taskModel   string
		actualModel string
		wantModel   string
	}{
		{name: "explicit turn model", taskModel: "turn-model", wantModel: "turn-model"},
		{name: "inherited model differs from catalog default", actualModel: "turn-model", wantModel: "turn-model"},
		{name: "rerouted", taskModel: "default-model", actualModel: "turn-model", wantModel: "turn-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &followupServer{excerpt: "### 用户\nhello\n### 助手\nanswer"}
			d, backend, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{
				{ID: "turn-model", Provider: "openai"},
				{ID: "tool-model", Provider: "openai"},
				{ID: "default-model", Provider: "openai", Default: true},
			}, true)
			calls := make(chan codexHelperCall, 2)
			replaceCodexHelper(t, captureCodexHelperCalls(calls, func(string, agent.ExecOptions) (*agent.Session, error) {
				return completedCodexHelperSession(`{"suggestions":[{"label":"深入细节","prompt":"边界条件是什么？"}]}`, 0), nil
			}))

			backend.actualModel = tc.actualModel
			task := codexAssistTask(t, tc.taskModel, "tool-model")
			task.ConversationNeedsTitle = false
			task.AgentFollowupSuggestions = true
			runTurnAndFollowup(t, d, task)

			var call codexHelperCall
			select {
			case call = <-calls:
			case <-time.After(2 * time.Second):
				t.Fatal("Codex follow-up helper was not called")
			}
			if call.prompt != server.excerpt {
				t.Fatalf("follow-up prompt = %q, want excerpt %q", call.prompt, server.excerpt)
			}
			assertIsolatedCodexHelperOptions(t, call, tc.wantModel, d.cfg.CodexExecutable, followupRunTimeout, "[后续提问建议]")

			backend.mu.Lock()
			turnCalls := backend.calls
			backend.mu.Unlock()
			if turnCalls != 1 {
				t.Fatalf("backend Execute calls = %d, want only the original turn", turnCalls)
			}
			server.mu.Lock()
			reported := server.reported
			server.mu.Unlock()
			want := []protocol.FollowupSuggestion{{Label: "深入细节", Prompt: "边界条件是什么？"}}
			if reported == nil || !reflect.DeepEqual(reported.Suggestions, want) {
				t.Fatalf("follow-up report = %+v, want %+v", reported, want)
			}
			if got := server.count("POST /api/daemon/tasks/abc/complete"); got != 1 {
				t.Fatalf("complete reports = %d, want 1", got)
			}
		})
	}
}

func TestCodexAssistHelpersSkipWithoutAcknowledgedOriginalCatalog(t *testing.T) {
	confirmed := []protocol.RuntimeModel{
		{ID: "tool-model", Provider: "openai"},
		{ID: "turn-model", Provider: "openai"},
		{ID: "default-model", Provider: "openai", Default: true},
	}
	cases := []struct {
		name   string
		kind   string
		model  string
		models []protocol.RuntimeModel
		acked  bool
		mutate func(*Daemon)
	}{
		{name: "title without tool model", kind: "title", model: "", models: confirmed, acked: true},
		{name: "title model not offered", kind: "title", model: "missing-model", models: confirmed, acked: true},
		{name: "title catalog not acknowledged", kind: "title", model: "tool-model", models: confirmed, acked: false},
		{name: "title original runtime removed", kind: "title", model: "tool-model", models: confirmed, acked: true, mutate: func(d *Daemon) {
			d.mu.Lock()
			delete(d.runtimes, "r")
			d.mu.Unlock()
		}},
		{name: "title runtime changed provider", kind: "title", model: "tool-model", models: confirmed, acked: true, mutate: func(d *Daemon) {
			d.installRuntime(Runtime{ID: "r", Provider: protocol.ProviderPi, models: newRuntimeModels()})
		}},
		{name: "followup model not offered", kind: "followup", model: "missing-model", models: confirmed, acked: true},
		{name: "followup whitespace model does not inherit default", kind: "followup", model: " ", models: confirmed, acked: true},
		{name: "followup model unknown even with default", kind: "followup", model: "", models: confirmed, acked: true},
		{name: "followup catalog not acknowledged", kind: "followup", model: "turn-model", models: confirmed, acked: false},
		{name: "followup original runtime removed", kind: "followup", model: "turn-model", models: confirmed, acked: true, mutate: func(d *Daemon) {
			d.mu.Lock()
			delete(d.runtimes, "r")
			d.mu.Unlock()
		}},
		{name: "followup runtime changed provider", kind: "followup", model: "turn-model", models: confirmed, acked: true, mutate: func(d *Daemon) {
			d.installRuntime(Runtime{ID: "r", Provider: protocol.ProviderPi, models: newRuntimeModels()})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &followupServer{excerpt: "### 用户\nhello"}
			d, _, _ := newCodexAssistTestDaemon(t, server, tc.models, tc.acked)
			if tc.mutate != nil {
				tc.mutate(d)
			}
			var calls atomic.Int32
			replaceCodexHelper(t, func(context.Context, string, agent.ExecOptions) (*agent.Session, error) {
				calls.Add(1)
				return completedCodexHelperSession("must not be used", 0), nil
			})
			task := codexAssistTask(t, tc.model, "")
			task.AgentFollowupSuggestions = tc.kind == "followup"
			taskLog := d.logger.With("task_id", task.ID)

			if tc.kind == "title" {
				task.ToolModel = tc.model
				d.runConversationTitle(t.Context(), task, task.Cwd, taskLog)
			} else {
				d.runFollowupSuggestions(t.Context(), task, task.Cwd, taskLog)
			}
			if calls.Load() != 0 {
				t.Fatalf("Codex helper called %d times, want skip", calls.Load())
			}
			server.mu.Lock()
			title, reported := server.title, server.reported
			server.mu.Unlock()
			if title != nil || reported != nil {
				t.Fatalf("unexpected report: title=%v followup=%+v", title, reported)
			}
		})
	}
}

func TestCodexHelperDropsLateSuccess(t *testing.T) {
	for _, kind := range []string{"title", "followup"} {
		t.Run(kind, func(t *testing.T) {
			server := &followupServer{excerpt: "first turn"}
			d, _, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{{ID: "turn-model"}}, true)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := false
			replaceCodexHelper(t, func(runCtx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
				called = true
				cancel()
				<-runCtx.Done()
				text := "迟到的标题"
				if kind == "followup" {
					text = `{"suggestions":[{"label":"建议","prompt":"再试一次？"}]}`
				}
				return completedCodexHelperSession(text, 0), nil
			})
			task := codexAssistTask(t, "turn-model", "turn-model")
			if kind == "title" {
				d.runConversationTitle(ctx, task, task.Cwd, d.logger)
			} else {
				d.runFollowupSuggestions(ctx, task, task.Cwd, d.logger)
			}
			if !called || server.count("POST /api/daemon/tasks/abc/conversation_title") != 0 ||
				server.count("POST /api/daemon/tasks/abc/followup_suggestions") != 0 {
				t.Fatalf("expected a helper call with no report after cancellation, called=%v", called)
			}
		})
	}
}

func TestCodexHelperFailureKeepsCompletedTurn(t *testing.T) {
	server := &followupServer{excerpt: "### 用户\nhello"}
	d, backend, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{
		{ID: "turn-model", Provider: "openai"},
		{ID: "tool-model", Provider: "openai"},
	}, true)
	calls := make(chan codexHelperCall, 2)
	replaceCodexHelper(t, captureCodexHelperCalls(calls, func(_ string, opts agent.ExecOptions) (*agent.Session, error) {
		path := opts.AppendSystemPrompts[0]
		if strings.HasSuffix(path, "title-instruction.md") {
			return &agent.Session{
				Messages: closedCodexMessageChannel(),
				Result:   codexOneResult(agent.Result{Status: agent.StatusFailed, Output: "partial"}),
			}, nil
		}
		return nil, errors.New("codex helper unavailable")
	}))

	task := codexAssistTask(t, "turn-model", "tool-model")
	task.AgentFollowupSuggestions = true
	runTurnAndFollowup(t, d, task)

	for _, want := range []struct {
		suffix string
		model  string
	}{
		{"title-instruction.md", "tool-model"},
		{"followup-instruction.md", "turn-model"},
	} {
		select {
		case call := <-calls:
			if call.opts.Model != want.model {
				t.Fatalf("%s model = %q, want %q", want.suffix, call.opts.Model, want.model)
			}
			if len(call.opts.AppendSystemPrompts) != 1 || !strings.HasSuffix(call.opts.AppendSystemPrompts[0], want.suffix) {
				t.Fatalf("%s instruction path = %v", want.suffix, call.opts.AppendSystemPrompts)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s helper was not attempted", want.suffix)
		}
	}

	server.mu.Lock()
	title, reported := server.title, server.reported
	server.mu.Unlock()
	if title != nil || reported != nil {
		t.Fatalf("failed helpers must not report: title=%v followup=%+v", title, reported)
	}
	if got := server.count("POST /api/daemon/tasks/abc/complete"); got != 1 {
		t.Fatalf("complete reports = %d, want exactly 1", got)
	}
	if got := server.count("POST /api/daemon/tasks/abc/fail"); got != 0 {
		t.Fatalf("fail reports = %d, helper failure must not change terminal state", got)
	}
	backend.mu.Lock()
	turnCalls := backend.calls
	backend.mu.Unlock()
	if turnCalls != 1 {
		t.Fatalf("turn Execute calls = %d, want no retry", turnCalls)
	}
}

func TestCodexConversationTitleTimeoutAndInvalidOutputAreDropped(t *testing.T) {
	for _, tc := range []struct {
		name        string
		timeout     bool
		output      string
		titleStatus int
	}{
		{name: "deadline", timeout: true},
		{name: "empty fenced output", output: "```\n\n```"},
		{name: "report conflict", output: "修复登录", titleStatus: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &followupServer{titleStatus: tc.titleStatus}
			d, _, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{{ID: "tool-model", Provider: "openai"}}, true)
			var logs bytes.Buffer
			d.logger = slog.New(slog.NewTextHandler(&logs, nil))
			var calls atomic.Int32
			replaceCodexHelper(t, func(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
				calls.Add(1)
				if tc.timeout {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return completedCodexHelperSession(tc.output, 0), nil
			})

			task := codexAssistTask(t, "turn-model", "tool-model")
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			started := time.Now()
			d.runConversationTitle(ctx, task, task.Cwd, d.logger.With("task_id", task.ID))
			if elapsed := time.Since(started); elapsed > 2*time.Second {
				t.Fatalf("title failure took %s, want bounded by caller deadline", elapsed)
			}
			if calls.Load() != 1 {
				t.Fatalf("title helper calls = %d, want 1", calls.Load())
			}
			if tc.timeout {
				logText := logs.String()
				if !strings.Contains(logText, "codex helper run failed to start") ||
					!strings.Contains(logText, "context deadline exceeded") {
					t.Fatalf("timeout diagnostic missing from logs: %s", logText)
				}
				if strings.Contains(logText, task.Prompt) {
					t.Fatalf("timeout log leaked prompt: %s", logText)
				}
			}
			server.mu.Lock()
			reported := server.title
			server.mu.Unlock()
			if tc.titleStatus == 0 && reported != nil {
				t.Fatalf("unexpected title report: %q", *reported)
			}
			wantReports := 0
			if tc.titleStatus != 0 {
				wantReports = 1
				if reported == nil || *reported != tc.output {
					t.Fatalf("conflicting title report not attempted: %v", reported)
				}
			}
			if got := server.count("POST /api/daemon/tasks/abc/conversation_title"); got != wantReports {
				t.Fatalf("title report attempts = %d, want %d", got, wantReports)
			}
			if got := server.count("POST /api/daemon/tasks/abc/fail"); got != 0 {
				t.Fatalf("fail reports = %d, want 0", got)
			}
		})
	}
}

func TestCodexFollowupTimeoutAndInvalidOutputAreDropped(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout bool
		status  agent.Status
		output  string
	}{
		{name: "deadline", timeout: true},
		{name: "timeout result", status: agent.StatusTimeout, output: `{"suggestions":[]}`},
		{name: "failed result", status: agent.StatusFailed, output: `{"suggestions":[]}`},
		{name: "invalid JSON", status: agent.StatusCompleted, output: "not JSON"},
		{name: "report conflict", status: agent.StatusCompleted, output: `{"suggestions":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &followupServer{excerpt: "### 用户\nhello"}
			if tc.name == "report conflict" {
				server.followupStatus = http.StatusConflict
			}
			d, _, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{{ID: "turn-model", Provider: "openai"}}, true)
			var calls atomic.Int32
			replaceCodexHelper(t, func(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
				calls.Add(1)
				if tc.timeout {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return &agent.Session{
					Messages: closedCodexMessageChannel(),
					Result:   codexOneResult(agent.Result{Status: tc.status, Output: tc.output}),
				}, nil
			})

			task := codexAssistTask(t, "turn-model", "")
			task.ConversationNeedsTitle = false
			task.AgentFollowupSuggestions = true
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			started := time.Now()
			d.runFollowupSuggestions(ctx, task, task.Cwd, d.logger.With("task_id", task.ID))
			if elapsed := time.Since(started); elapsed > 2*time.Second {
				t.Fatalf("helper failure took %s, want bounded by caller deadline", elapsed)
			}
			if calls.Load() != 1 {
				t.Fatalf("helper calls = %d, want 1", calls.Load())
			}
			wantReports := 0
			if tc.name == "report conflict" {
				wantReports = 1
			}
			if got := server.count("POST /api/daemon/tasks/abc/followup_suggestions"); got != wantReports {
				t.Fatalf("follow-up report attempts = %d", got)
			}
			if tc.name != "report conflict" {
				server.mu.Lock()
				reported := server.reported
				server.mu.Unlock()
				if reported != nil {
					t.Fatalf("unexpected follow-up report: %+v", reported)
				}
			}
			if got := server.count("POST /api/daemon/tasks/abc/fail"); got != 0 {
				t.Fatalf("fail reports = %d, want 0", got)
			}
		})
	}
}

func TestCodexAssistHelpersTrackAndReleaseProcess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		kind   string
		output string
	}{
		{name: "title", kind: "title", output: "修复登录"},
		{name: "followup", kind: "followup", output: `{"suggestions":[{"label":"细节","prompt":"展开看看"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &followupServer{excerpt: "### 用户\nhello"}
			d, _, _ := newCodexAssistTestDaemon(t, server, []protocol.RuntimeModel{{ID: "turn-model", Provider: "openai"}, {ID: "tool-model", Provider: "openai"}}, true)
			started := make(chan struct{}, 1)
			resultCh := make(chan agent.Result, 1)
			replaceCodexHelper(t, func(context.Context, string, agent.ExecOptions) (*agent.Session, error) {
				started <- struct{}{}
				return &agent.Session{Pid: 4321, Messages: closedCodexMessageChannel(), Result: resultCh}, nil
			})

			task := codexAssistTask(t, "turn-model", "tool-model")
			task.ConversationNeedsTitle = tc.kind == "title"
			task.AgentFollowupSuggestions = tc.kind == "followup"
			done := make(chan struct{})
			go func() {
				defer close(done)
				taskLog := d.logger.With("task_id", task.ID)
				if tc.kind == "title" {
					d.runConversationTitle(context.Background(), task, task.Cwd, taskLog)
				} else {
					d.runFollowupSuggestions(context.Background(), task, task.Cwd, taskLog)
				}
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("helper did not start")
			}
			processKey := task.ID + ":" + tc.kind
			if !waitCodexTrackedPID(d, processKey, 4321) {
				t.Fatalf("process %s was not tracked while helper was running", processKey)
			}
			resultCh <- agent.Result{Status: agent.StatusCompleted, Output: tc.output}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("helper did not finish after publishing its result")
			}
			if !waitCodexTrackedPID(d, processKey, 0) {
				t.Fatalf("process %s remained tracked after completion", processKey)
			}
		})
	}
}

func closedCodexMessageChannel() <-chan agent.Message {
	ch := make(chan agent.Message)
	close(ch)
	return ch
}

func codexOneResult(result agent.Result) <-chan agent.Result {
	ch := make(chan agent.Result, 1)
	ch <- result
	close(ch)
	return ch
}

func waitCodexTrackedPID(d *Daemon, key string, want int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.processMu.Lock()
		got, ok := d.processPIDs[key]
		d.processMu.Unlock()
		if want == 0 && !ok {
			return true
		}
		if ok && got == want {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}
