// Conversation-title helper run (12-11-conversation-title-tool-model).
//
// These tests reuse the follow-up fixtures: the same session-free helper-run
// shape, the same daemon-facing fake server (now also answering
// conversation_title) and the same taskWG wait, so the 12-01 and 12-11
// disciplines cannot drift apart.

package daemon

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func setTitleModels(d *Daemon, raw string) {
	cache := newRuntimeModels()
	cache.json = []byte(raw)
	d.installRuntime(Runtime{Provider: protocol.ProviderPi, ID: "title-pi", models: cache})
}

func titleTask(toolModel, conversationID string) protocol.ClaimedTask {
	return protocol.ClaimedTask{
		ID: "abc", Cwd: "", Prompt: "帮我修一下登录页的验证码超时问题",
		Model: "m1", ThinkingLevel: "off",
		ConversationID: conversationID, ConversationNeedsTitle: true, ToolModel: toolModel,
	}
}

func TestConversationTitleHappyPath(t *testing.T) {
	backend := &followupBackend{followupOutput: "\"标题：修复登录页验证码超时。\"\n第二行是模型多写的废话"}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	// The probe result is the source of truth for D3.
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake","name":"Tiny","context_window":1000}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls, opts, prompt, instruction := backend.calls, backend.followupOpts, backend.followupPrompt, backend.instruction
	backend.mu.Unlock()
	if calls != 2 {
		t.Fatalf("Execute calls = %d, want 2 (turn + title)", calls)
	}
	if opts.Model != "fake/tiny-model" {
		t.Fatalf("title run model = %q, want the workspace tool model", opts.Model)
	}
	if opts.SessionPath != "" || opts.ThinkingLevel != "off" || opts.Timeout != titleRunTimeout {
		t.Fatalf("title ExecOptions = %+v, want session-free, thinking off, %s timeout", opts, titleRunTimeout)
	}
	if !reflect.DeepEqual(opts.ExtraArgs, helperPiArgs) {
		t.Fatalf("title ExtraArgs = %v, want %v", opts.ExtraArgs, helperPiArgs)
	}
	if prompt != task.Prompt {
		t.Fatalf("title prompt = %q, want the first user message", prompt)
	}
	if !strings.Contains(instruction, "[会话标题]") {
		t.Fatalf("title instruction file missing the title contract: %q", instruction)
	}
	if len(opts.AppendSystemPrompts) != 1 {
		t.Fatalf("AppendSystemPrompts = %v, want exactly the instruction file", opts.AppendSystemPrompts)
	}
	for _, p := range opts.AppendSystemPrompts {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("instruction file %s must be removed after the run (stat err = %v)", p, err)
		}
	}

	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported == nil {
		t.Fatal("no conversation_title report")
	}
	if *reported != "修复登录页验证码超时" {
		t.Fatalf("reported title = %q, want the normalised first line without decoration", *reported)
	}
}

func TestConversationTitleUnavailableModelSkips(t *testing.T) {
	backend := &followupBackend{followupOutput: "不该被使用"}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	// The configured tool model is not in this runtime's list (D3).
	setTitleModels(d, `[{"id":"some-other-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Execute calls = %d, want 1: an unavailable tool model must skip the run, not fall back", calls)
	}
	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("title reported despite an unavailable tool model: %q", *reported)
	}
}

func TestConversationTitleSkippedWhenTurnNotCompleted(t *testing.T) {
	backend := &followupBackend{turnErr: errors.New("pi exploded")}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Execute calls = %d, want 1: a failed turn must not generate a title", calls)
	}
	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("title reported for a failed turn: %q", *reported)
	}
}

func TestNormalizeConversationTitle(t *testing.T) {
	long := strings.Repeat("长", titleMaxRunes+5)
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "修复登录页验证码超时", "修复登录页验证码超时"},
		{"first line only", "修复登录\n第二行", "修复登录"},
		{"markdown heading", "# 修复登录", "修复登录"},
		{"quoted label", `“标题：修复登录。”`, "修复登录"},
		{"book marks", "《修复登录》", "修复登录"},
		{"collapsed whitespace", "  修复   登录  ", "修复 登录"},
		{"trailing full stop", "修复登录。", "修复登录"},
		{"english label", "Title: Fix login", "Fix login"},
		{"fence only", "```\nsomething\n```", ""},
		{"empty", "   ", ""},
		{"over the cap", long, string([]rune(long)[:titleMaxRunes])},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeConversationTitle(tc.in); got != tc.want {
				t.Fatalf("normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDaemonHasModel(t *testing.T) {
	d := New(Config{ServerURL: "http://unused", DaemonToken: "t"}, nil, nil)
	if available, probed := d.hasModel("fake/tiny-model"); available || probed {
		t.Fatalf("before the first probe: available=%v probed=%v, want false/false", available, probed)
	}
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	if available, probed := d.hasModel("fake/tiny-model"); !available || !probed {
		t.Fatalf("probed selector: available=%v probed=%v, want true/true", available, probed)
	}
	if available, probed := d.hasModel("fake/missing"); available || !probed {
		t.Fatalf("missing model: available=%v probed=%v, want false/true", available, probed)
	}
	if available, probed := d.hasModel(""); available || probed {
		t.Fatalf("empty selector: available=%v probed=%v, want false/false", available, probed)
	}
	setTitleModels(d, `not json`)
	if available, probed := d.hasModel("fake/tiny-model"); available || probed {
		t.Fatalf("undecodable probe: available=%v probed=%v, want false/false", available, probed)
	}
}

func TestConversationTitleSkipsWhenModelsNotProbed(t *testing.T) {
	backend := &followupBackend{followupOutput: "不该被使用"}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	// No modelsJSON at all: the daemon never finished its first probe.
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Execute calls = %d, want 1: no probe result means no title run", calls)
	}
	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("title reported without a probed model list: %q", *reported)
	}
}

func TestConversationTitleSkipsWhenRunNotCompleted(t *testing.T) {
	backend := &followupBackend{followupOutput: "半截输出", helperStatus: agent.StatusFailed}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	calls := backend.calls
	backend.mu.Unlock()
	if calls != 2 {
		t.Fatalf("Execute calls = %d, want 2 (turn + attempted title)", calls)
	}
	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("a failed title run must not report anything, got %q", *reported)
	}
}

func TestConversationTitleSkipsEmptyOutput(t *testing.T) {
	backend := &followupBackend{followupOutput: "   \n  "}
	server := &followupServer{}
	d := newFollowupTestDaemon(t, backend, server)
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	server.mu.Lock()
	reported := server.title
	server.mu.Unlock()
	if reported != nil {
		t.Fatalf("an unusable title must not be reported, got %q", *reported)
	}
}

func TestConversationTitleReportRefusedIsDropped(t *testing.T) {
	backend := &followupBackend{followupOutput: "修复登录"}
	server := &followupServer{titleStatus: 409}
	d := newFollowupTestDaemon(t, backend, server)
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.Cwd = t.TempDir()
	// The 409 must be swallowed: no retry, no panic, the turn is untouched.
	runTurnAndFollowup(t, d, task)

	if !server.saw("POST /api/daemon/tasks/abc/conversation_title") {
		t.Fatal("no conversation_title report attempted")
	}
}

func TestHelperRunsAreSequentialTitleFirst(t *testing.T) {
	backend := &followupBackend{followupOutput: "修复登录"}
	server := &followupServer{excerpt: "### 用户\nhello"}
	d := newFollowupTestDaemon(t, backend, server)
	setTitleModels(d, `[{"id":"tiny-model","provider":"fake"}]`)
	task := titleTask("fake/tiny-model", "cv-1")
	task.AgentFollowupSuggestions = true
	task.Cwd = t.TempDir()
	runTurnAndFollowup(t, d, task)

	backend.mu.Lock()
	models := append([]string(nil), backend.models...)
	backend.mu.Unlock()
	if len(models) != 3 {
		t.Fatalf("Execute calls = %d, want 3 (turn + title + follow-up)", len(models))
	}
	if models[0] != task.Model {
		t.Fatalf("turn model = %q, want %q", models[0], task.Model)
	}
	if models[1] != "fake/tiny-model" {
		t.Fatalf("second run model = %q, want the tool model (title first)", models[1])
	}
	if models[2] != task.Model {
		t.Fatalf("third run model = %q, want the turn model (follow-up keeps task.Model)", models[2])
	}
}
