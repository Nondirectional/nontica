package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestStripPiToolCallMarkup(t *testing.T) {
	tests := map[string]string{
		`before <|tool_call|>call:bash{command:<|"|>cd repo/path && ls -F<|"|>}<tool_call|> after`: "before  after",
		`before call:read{path:<|"|>repo/path/roles/example/verify.yml<|"|>} after`:                "before  after",
		`before response:bash{command:<|"|>printf '{"key":"value"}'<|"|>} after`:                   "before  after",
		`before <|turn>model after`: "before  after",
		// An unterminated tool-call block is preserved: only complete markup is
		// safe to remove.
		`plain call:bash{command:<|"|>unterminated`: `plain call:bash{command:<|"|>unterminated`,
	}
	for in, want := range tests {
		if got := stripPiToolCallMarkup(in); got != want {
			t.Fatalf("stripPiToolCallMarkup(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDrainPiTextBufferHoldsPartialPrefix(t *testing.T) {
	// The first chunk ends in the middle of "call:" and must not be emitted.
	var buf strings.Builder
	first := drainPiTextBuffer(&buf, "before ca")
	if first != "before " {
		t.Fatalf("first chunk emitted %q, want %q", first, "before ")
	}
	if got := buf.String(); got != "ca" {
		t.Fatalf("held prefix = %q, want %q", got, "ca")
	}

	var got strings.Builder
	got.WriteString(first)
	for _, chunk := range []string{
		`ll:bash{command:<|"|>ls -R repo/path`,
		`/roles/example<|"|>}`,
		" after",
	} {
		got.WriteString(drainPiTextBuffer(&buf, chunk))
	}
	got.WriteString(flushPiTextBuffer(&buf))
	if got.String() != "before  after" {
		t.Fatalf("streamed text = %q, want %q", got.String(), "before  after")
	}
}

func TestDrainPiTextBufferSplitControlToken(t *testing.T) {
	var buf strings.Builder
	var got strings.Builder
	for _, chunk := range []string{"before <|tu", "rn>model after"} {
		got.WriteString(drainPiTextBuffer(&buf, chunk))
	}
	got.WriteString(flushPiTextBuffer(&buf))
	if got.String() != "before  after" {
		t.Fatalf("streamed text = %q, want %q", got.String(), "before  after")
	}
}

func TestClassifyFailure(t *testing.T) {
	tests := map[string]string{
		"connection error: dial tcp: i/o timeout": "provider_network",
		"read: ECONNRESET":                        "provider_network",
		"request timed out":                       "provider_network",
		"401 Unauthorized":                        "provider_auth",
		"invalid API key":                         "provider_auth",
		"authentication failed":                   "provider_auth",
		"429 Too Many Requests":                   "provider_quota",
		"rate limit exceeded":                     "provider_quota",
		"monthly quota exhausted":                 "provider_quota",
		"maximum context window exceeded":         "context_overflow",
		"too many tokens":                         "context_overflow",
		"provider context_overflow":               "context_overflow",
		"pi exited with error: exit status 1":     "process_failure",
		"signal: killed":                          "process_failure",
		"something unexpected happened":           "agent_error",
		"   ":                                     "",
	}
	for in, want := range tests {
		if got := classifyFailure(in); got != want {
			t.Fatalf("classifyFailure(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPiTurnErrorGuard(t *testing.T) {
	const grace = 80 * time.Millisecond
	expired := make(chan struct{}, 1)
	g := newPiTurnErrorGuard(grace, func() {
		select {
		case expired <- struct{}{}:
		default:
		}
	})

	// A recovered turn cancels the pending expiry.
	g.record("provider exploded")
	g.observeEvent("turn_start")
	select {
	case <-expired:
		t.Fatal("guard expired after turn_start recovery")
	case <-time.After(4 * grace):
	}
	if last, wasExpired := g.finish(); last != "" || wasExpired {
		t.Fatalf("after recovery lastError=%q expired=%v", last, wasExpired)
	}

	// A new error with no recovery must expire.
	g = newPiTurnErrorGuard(grace, func() {
		select {
		case expired <- struct{}{}:
		default:
		}
	})
	g.record("provider exploded")
	select {
	case <-expired:
	case <-time.After(4 * grace):
		t.Fatal("guard did not expire after the grace window")
	}
	last, wasExpired := g.finish()
	if last != "provider exploded" || !wasExpired {
		t.Fatalf("finish() = (%q, %v), want (%q, true)", last, wasExpired, "provider exploded")
	}
}

func TestPiSupplementObserve(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close() //nolint:errcheck
	defer w.Close() //nolint:errcheck
	s := newPiSupplementSession(w)
	_ = s.observe([]byte(`{"type":"agent_start"}`))
	if !s.ready() {
		t.Fatal("not ready after agent_start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, "original request") }()

	line, err := bufio.NewReader(r).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var cmd map[string]string
	if err := json.Unmarshal(line, &cmd); err != nil {
		t.Fatal(err)
	}
	if cmd["type"] != "steer" || cmd["message"] != "original request" || cmd["id"] != "steer-1" {
		t.Fatalf("unexpected steer command: %s", line)
	}

	// Pi rewrites the message through an input handler, announces the queued
	// text, queues it, then consumes it with an exact-match user message.
	_ = s.observe([]byte(`{"type":"queue_update","steering":["rewritten request"]}`))
	_ = s.observe([]byte(`{"type":"response","id":"steer-1","command":"steer","success":true,"data":{"disposition":"queued"}}`))
	_ = s.observe([]byte(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"rewritten request"}]}}`))

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("steer delivery failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steer delivery blocked")
	}

	_ = s.observe([]byte(`{"type":"agent_end","messages":[]}`))
	if err := s.send(context.Background(), "late"); err == nil {
		t.Fatal("steer accepted after agent_end")
	}
}

func TestPiUserMessageReported(t *testing.T) {
	t.Run("plain string content", func(t *testing.T) {
		var evt piStreamEvent
		line := []byte(`{"type":"message_start","message":{"role":"user","content":"fix the login bug","timestamp":1730000000}}`)
		if err := json.Unmarshal(line, &evt); err != nil {
			t.Fatal(err)
		}
		msg, ok := userMessageFromStart(evt.Message)
		if !ok {
			t.Fatal("user message_start did not produce a message")
		}
		if msg.Type != MessageUser || msg.Content != "fix the login bug" {
			t.Fatalf("unexpected message: type=%s content=%q", msg.Type, msg.Content)
		}
	})

	t.Run("text part array content", func(t *testing.T) {
		var evt piStreamEvent
		line := []byte(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"part one"},{"type":"text","text":"part two"}]}}`)
		if err := json.Unmarshal(line, &evt); err != nil {
			t.Fatal(err)
		}
		msg, ok := userMessageFromStart(evt.Message)
		if !ok {
			t.Fatal("user message_start did not produce a message")
		}
		if msg.Type != MessageUser || msg.Content != "part onepart two" {
			t.Fatalf("unexpected message: type=%s content=%q", msg.Type, msg.Content)
		}
	})

	t.Run("image part is dropped, text stays byte-identical to the prompt", func(t *testing.T) {
		// 12-13-conversation-attachments: the bubble draws images from the
		// task's context_files view, so the transcript row must carry exactly
		// the prompt text — the same string the synthesized (queued / failed-
		// before-start) bubble renders from task.prompt. A "[图片]" suffix here
		// would make the two paths disagree.
		var evt piStreamEvent
		line := []byte(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"look at this"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}}`)
		if err := json.Unmarshal(line, &evt); err != nil {
			t.Fatal(err)
		}
		msg, ok := userMessageFromStart(evt.Message)
		if !ok {
			t.Fatal("user message_start did not produce a message")
		}
		if msg.Content != "look at this" {
			t.Fatalf("content = %q, want the prompt text only", msg.Content)
		}
	})

	t.Run("image-only content is not empty", func(t *testing.T) {
		// An empty prompt with only images must still produce a row (NULLIF
		// would drop an empty one): the one case that falls back to "[图片]".
		if got := piUserMessageText(json.RawMessage(`[{"type":"image","data":"AAAA","mimeType":"image/png"}]`)); got != "[图片]" {
			t.Fatalf("piUserMessageText = %q, want [图片]", got)
		}
		// And only when there is no text at all.
		if got := piUserMessageText(json.RawMessage(`[{"type":"text","text":" "},{"type":"image","data":"AAAA"}]`)); got != " " {
			t.Fatalf("piUserMessageText = %q, want the raw text (even blank)", got)
		}
	})

	t.Run("assistant message_start produces nothing", func(t *testing.T) {
		var evt piStreamEvent
		line := []byte(`{"type":"message_start","message":{"role":"assistant","content":"should not surface"}}`)
		if err := json.Unmarshal(line, &evt); err != nil {
			t.Fatal(err)
		}
		if msg, ok := userMessageFromStart(evt.Message); ok {
			t.Fatalf("assistant message_start produced %+v", msg)
		}
	})

	t.Run("empty or malformed message produces nothing", func(t *testing.T) {
		if msg, ok := userMessageFromStart(nil); ok {
			t.Fatalf("nil payload produced %+v", msg)
		}
		if msg, ok := userMessageFromStart(json.RawMessage(`{`)); ok {
			t.Fatalf("malformed payload produced %+v", msg)
		}
	})
}

// TestPiAgentStartForwardsNoMessage pins the agent_start branch of
// PiBackend.Execute's event switch as silent. The switch is inline and cannot
// be fed an event from a unit test, so the guard reads the source: the branch
// must not forward a transcript row again (12-02-drop-running-status-row).
func TestPiAgentStartForwardsNoMessage(t *testing.T) {
	// Reads the source file (not a compiled unit), so it relies on `go test`
	// running the binary with the package directory as CWD.
	src, err := os.ReadFile("pi.go")
	if err != nil {
		t.Fatal(err)
	}
	const label = `case "agent_start":`
	start := strings.Index(string(src), label)
	if start < 0 {
		t.Fatalf("case %q not found in pi.go; update TestPiAgentStartForwardsNoMessage if the label changed", "agent_start")
	}
	branch := string(src[start:])
	// The switch is nested two levels deep (func body → for body), so a
	// sibling case label starts with three tabs after the newline; cases are
	// separated by a blank line, so fold those first.
	branch = strings.ReplaceAll(branch, "\n\n", "\n")
	if next := strings.Index(branch[1:], "\n\t\t\tcase "); next >= 0 {
		branch = branch[:next+1]
	}
	if strings.Contains(branch, "trySend(msgCh") || strings.Contains(branch, "MessageStatus") {
		t.Fatal("agent_start must not forward a transcript row; it rendered as a meaningless「执行过程 · 共 1 条 / running」block in every tool-less turn (12-02-drop-running-status-row)")
	}
}

// TestPiThinkingDeltaBuffered 钉住 PiBackend.Execute 事件 switch 里 thinking 相关
// 分支的接线（12-09-run-load-more-count）。switch 内联无法从单测喂事件，所以沿用
// TestPiAgentStartForwardsNoMessage 的读源码 guard 模式：thinking 必须经
// pi_thinking.go 按行缓冲后逐行转发，不得回到逐 delta 直发——否则几千个 delta
// 就是几千行 task_message，而渲染层只把它们合成一个「执行过程」块，
// 「加载更多」计数失真。
//
// 断言只看代码不看注释：分支里的中文注释本身就提到了 drainPiThinkingLines，
// 若直接 strings.Contains 整段文本，注释会让「必须走缓冲」永真、让「改名直发」
// （Content: chunk}）这种回归漏网。所以先剥掉 // 行注释再断言。
func TestPiThinkingDeltaBuffered(t *testing.T) {
	src, err := os.ReadFile("pi.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(src)

	// thinking_delta：必须走 drainPiThinkingLines 按行缓冲，不得直发原始 delta。
	// 分支文本按同一缩进的下一个 case 截断：内层 switch（message_update 的子
	// case）缩进是 4 个 tab，外层（如 turn_start）是 3 个 tab。
	deltaBranch := piSourceCaseBranch(t, source, "\n\t\t\t\tcase \"thinking_delta\":")
	// 直发形态：构造 MessageThinking 时 Content 直接是某个标识符（d / delta /
	// chunk …），而不是 range 变量 line。合法写法是 Content: line（for range 的
	// 元素），所以这里反过来要求：出现 Content: 且后面不是 line 的就判为直发。
	if direct := piDirectSend(deltaBranch); direct != "" {
		t.Fatalf("thinking_delta forwards the raw delta directly (%q); buffer it through drainPiThinkingLines (12-09-run-load-more-count)", direct)
	}
	if !strings.Contains(deltaBranch, "drainPiThinkingLines(") {
		t.Fatal("thinking_delta must route deltas through drainPiThinkingLines(…) (pi_thinking.go)")
	}

	// thinking_end：必须 flush 行缓冲，把没等到 \n 的最后一行补发。
	endBranch := piSourceCaseBranch(t, source, "\n\t\t\t\tcase \"thinking_end\":")
	if !strings.Contains(endBranch, "flushPiThinkingLines(") {
		t.Fatal("thinking_end must flush the thinking buffer via flushPiThinkingLines(…)")
	}
	if direct := piDirectSend(endBranch); direct != "" {
		t.Fatalf("thinking_end forwards content directly (%q); it must only flush the line buffer and must not read the event's authoritative content (D2)", direct)
	}

	// turn_start：flush 必须在 Reset 之前——先发上一轮残余再清缓冲，顺序反过来
	// 会直接丢掉上一轮最后一行没换行的思考。
	turnStart := piSourceCaseBranch(t, source, "\n\t\t\tcase \"turn_start\":")
	flushIdx := strings.Index(turnStart, "flushPiThinkingLines(")
	if flushIdx < 0 {
		t.Fatal("turn_start must flush the thinking buffer before resetting it")
	}
	resetIdx := strings.Index(turnStart, "textBuffer.Reset()")
	if resetIdx < 0 {
		t.Fatal("turn_start lost textBuffer.Reset(); update this guard")
	}
	if flushIdx > resetIdx {
		t.Fatal("turn_start must flush the thinking buffer BEFORE the resets; flushing after would drop the previous turn's unterminated thinking line")
	}

	// 流末兜底：flushPiTextBuffer 之后必须还有 thinking 的 flush，否则错误/
	// 提前退出结束流时，缓冲里的最后一行思考会丢失。
	textFlushIdx := strings.Index(source, "flushPiTextBuffer(&textBuffer)")
	if textFlushIdx < 0 {
		t.Fatal("flushPiTextBuffer(&textBuffer) not found in pi.go; update this guard")
	}
	if strings.Index(source[textFlushIdx:], "flushPiThinkingLines(&thinkingBuffer)") < 0 {
		t.Fatal("end of stream must flush the thinking buffer after flushPiTextBuffer, or the last unterminated thinking line is lost")
	}
}

// piContentIdentRE 匹配「Message{… Content: <标识符> …}」里的那个标识符。按行缓冲后的
// 合法写法只有 `Content: line`（for range 的元素变量）；拿到标识符后由
// piDirectSend 判定是不是直发。
var piContentIdentRE = regexp.MustCompile(`Content:\s*([A-Za-z_]\w*)\s*[,})]`)

// piDirectSend 返回分支源码里第一处「把非 line 标识符直接当 Content 发出去」的
// 直发形态（`d` / `delta` / `chunk` …），没有则返回 ""。只有 drain / flush 的 range
// 元素 `line` 才是经过行缓冲的合法来源。
func piDirectSend(branch string) string {
	for _, m := range piContentIdentRE.FindAllStringSubmatch(branch, -1) {
		if ident := m[1]; ident != "line" {
			return m[0]
		}
	}
	return ""
}

// piLineCommentRE 匹配 Go 的 // 行注释（含行首缩进后的），用于把分支文本里的
// 注释剥掉——guard 只看代码。
var piLineCommentRE = regexp.MustCompile(`(?m)^\s*//.*$`)

// piSourceCaseBranch 返回 label（形如 "\n<缩进>case ..."）引出的 switch 分支源码，
// 剥掉 // 行注释，截到同一缩进深度的下一个 case 或 switch 的闭合括号为止
// （内层 switch 的最后一个 case 后面没有同级 case，若不认闭合括号会一路切到
// 文件末尾、把外层分支也包进来）。相邻 case 之间有空行，先折叠——与
// TestPiAgentStartForwardsNoMessage 的做法一致。折叠只删空行、保持单调，所以
// 分支内的下标比较（如 flush vs Reset 的顺序）不受影响。
func piSourceCaseBranch(t *testing.T, src, label string) string {
	t.Helper()
	start := strings.Index(src, label)
	if start < 0 {
		t.Fatalf("case label %q not found in pi.go; update this guard if the switch moved", strings.TrimSpace(label))
	}
	body := src[start+1:] // 去掉前导换行，让缩进 tab 从头数
	depth := strings.Count(label[:strings.Index(label, "case ")], "\t")
	body = strings.ReplaceAll(body, "\n\n", "\n")
	// 两个候选终点，都与 case 标签同缩进（gofmt 风格里 switch 体的闭合 "}" 与
	// 它的 case 对齐）：同级下一个 case，或 switch 的闭合 "}"。内层 switch 的最后
	// 一个 case（如 thinking_end）后面没有同级 case，若不认闭合括号会一路切到
	// 文件末尾、把外层分支也包进来。取先出现者。
	end := len(body)
	for _, stop := range []string{"\n" + strings.Repeat("\t", depth) + "case ", "\n" + strings.Repeat("\t", depth) + "}"} {
		if i := strings.Index(body[1:], stop); i >= 0 && i+1 < end {
			end = i + 1
		}
	}
	return piLineCommentRE.ReplaceAllString(body[:end], "")
}

func TestPiStreamEventParse(t *testing.T) {
	turnRaw := []byte(`{"type":"turn_end","message":{"role":"assistant","model":"anthropic/claude","stopReason":"error","errorMessage":"provider exploded","usage":{"input":10,"output":5,"cacheRead":3,"cacheWrite":2,"totalTokens":20}}}`)
	var turn piStreamEvent
	if err := json.Unmarshal(turnRaw, &turn); err != nil {
		t.Fatal(err)
	}
	msg := decodePiMessage(turn.Message)
	if msg == nil {
		t.Fatal("turn_end message did not decode")
	}
	if msg.Model != "anthropic/claude" || msg.StopReason != "error" || msg.ErrorMessage != "provider exploded" {
		t.Fatalf("unexpected message: %+v", msg)
	}
	if msg.Usage == nil || msg.Usage.Input != 10 || msg.Usage.Output != 5 || msg.Usage.CacheRead != 3 || msg.Usage.CacheWrite != 2 {
		t.Fatalf("unexpected usage: %+v", msg.Usage)
	}

	endRaw := []byte(`{"type":"agent_end","messages":[{"role":"user"},{"role":"assistant","stopReason":"stop"},{"role":"assistant","stopReason":"error","errorMessage":"run exploded"}]}`)
	var end piStreamEvent
	if err := json.Unmarshal(endRaw, &end); err != nil {
		t.Fatal(err)
	}
	last := lastPiAssistantMessage(end.Messages)
	if last == nil {
		t.Fatal("agent_end last assistant message missing")
	}
	if last.StopReason != "error" || last.ErrorMessage != "run exploded" {
		t.Fatalf("unexpected terminal message: %+v", last)
	}
}

func TestPiArgs(t *testing.T) {
	tests := []struct {
		name string
		opts ExecOptions
		want []string
	}{
		{
			name: "no session",
			opts: ExecOptions{},
			want: []string{"--mode", "rpc", "--no-session", "--no-extensions", "--approve", "--no-mcp"},
		},
		{
			name: "session model thinking and extra args",
			opts: ExecOptions{
				SessionPath:   "/tmp/nontica/pi-sessions/t1.jsonl",
				Model:         " anthropic/claude-sonnet ",
				ThinkingLevel: "high",
				ExtraArgs:     []string{"--verbose"},
			},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/nontica/pi-sessions/t1.jsonl",
				"--no-extensions",
				"--approve", "--no-mcp",
				"--model", "anthropic/claude-sonnet",
				"--thinking", "high",
				"--verbose",
			},
		},
		{
			name: "empty model and thinking are omitted",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", Model: "   ", ThinkingLevel: ""},
			want: []string{"--mode", "rpc", "--session", "/tmp/s.jsonl", "--no-extensions", "--approve", "--no-mcp"},
		},
		{
			name: "skills become repeated --skill after the trust flags; blank skipped",
			opts: ExecOptions{
				SessionPath: "/tmp/s.jsonl",
				Skills:      []string{"/skills/a", "  ", "/skills/b/SKILL.md"},
			},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve", "--no-mcp",
				"--skill", "/skills/a",
				"--skill", "/skills/b/SKILL.md",
			},
		},
		{
			name: "mcp extension drops --no-mcp and keeps only builtin:mcp plus the generated file",
			opts: ExecOptions{
				SessionPath:      "/tmp/s.jsonl",
				MCPExtensionPath: "/tmp/nontica-mcp-x/mcp.js",
				ExtraArgs:        []string{"--verbose"},
			},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve",
				"-e", "builtin:mcp", "-e", "/tmp/nontica-mcp-x/mcp.js",
				"--verbose",
			},
		},
		{
			name: "inherit pi mcp drops --no-mcp and enables builtin:mcp explicitly",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", InheritPiMCP: true, Skills: []string{"/skills/a"}},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve",
				"-e", "builtin:mcp",
				"--skill", "/skills/a",
			},
		},
		{
			name: "inherit pi extensions drops --no-extensions but keeps --no-mcp",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", InheritPiExtensions: true, Skills: []string{"/skills/a"}},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--approve",
				"--no-mcp",
				"--skill", "/skills/a",
			},
		},
		{
			name: "inherit both: no extension gate, no mcp flag at all, builtins load once",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", InheritPiExtensions: true, InheritPiMCP: true},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--approve",
			},
		},
		{
			name: "inherit extensions plus custom mcp servers: builtin:mcp exactly once",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", InheritPiExtensions: true, MCPExtensionPath: "/tmp/nontica-mcp-x/mcp.js"},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--approve",
				"-e", "builtin:mcp", "-e", "/tmp/nontica-mcp-x/mcp.js",
			},
		},
		{
			name: "mcp extension wins over inherit: same argv as without the flag",
			opts: ExecOptions{SessionPath: "/tmp/s.jsonl", InheritPiMCP: true, MCPExtensionPath: "/tmp/nontica-mcp-x/mcp.js"},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve",
				"-e", "builtin:mcp", "-e", "/tmp/nontica-mcp-x/mcp.js",
			},
		},
		{
			name: "extension paths become -e after the MCP block and before skills; blank skipped",
			opts: ExecOptions{
				SessionPath:    "/tmp/s.jsonl",
				ExtensionPaths: []string{"/tmp/nontica-tools-x/tools.js", "  "},
				Skills:         []string{"/skills/a"},
			},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve", "--no-mcp",
				"-e", "/tmp/nontica-tools-x/tools.js",
				"--skill", "/skills/a",
			},
		},
		{
			name: "append system prompts keep order and skip empty entries",
			opts: ExecOptions{
				SessionPath:         "/tmp/s.jsonl",
				AppendSystemPrompts: []string{"/tmp/nontica-prompt-x/brief.md", "", "/tmp/nontica-prompt-x/agent.md"},
			},
			want: []string{
				"--mode", "rpc",
				"--session", "/tmp/s.jsonl",
				"--no-extensions",
				"--approve", "--no-mcp",
				"--append-system-prompt", "/tmp/nontica-prompt-x/brief.md",
				"--append-system-prompt", "/tmp/nontica-prompt-x/agent.md",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildPiArgs(tt.opts); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("buildPiArgs() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestPiExecuteRejectsEmptyPrompt(t *testing.T) {
	backend := NewPiBackend()
	if _, err := backend.Execute(context.Background(), "  \n\t", ExecOptions{}); err == nil {
		t.Fatal("empty prompt was accepted")
	}
}

func TestPiExecuteIntegration(t *testing.T) {
	if os.Getenv("NONTICA_PI_INTEGRATION") == "" {
		t.Skip("set NONTICA_PI_INTEGRATION=1 to run against a real pi binary")
	}
	if _, err := exec.LookPath("pi"); err != nil {
		t.Skip("pi is not installed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	session, err := NewPiBackend().Execute(ctx, "Reply with exactly: pong", ExecOptions{Timeout: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	var text strings.Builder
	for msg := range session.Messages {
		if msg.Type == MessageText {
			text.WriteString(msg.Content)
		}
	}
	result := <-session.Result
	if result.Status != StatusCompleted {
		t.Fatalf("status = %s, error = %s", result.Status, result.Error)
	}
	if !strings.Contains(strings.ToLower(text.String()), "pong") {
		t.Fatalf("assistant text = %q, want a pong reply", text.String())
	}
}

// TestFilteredEnv pins the NONTICA_* strip on the pi child environment
// (task 12-04): the daemon's own config overrides must never reach pi.
func TestFilteredEnv(t *testing.T) {
	env := []string{
		"PATH=/bin",
		"NONTICA_HUMAN_TOKEN=daemon-secret",
		"NONTICA_DAEMON_TOKEN=daemon-token",
		"HOME=/Users/x",
		"NONTICA_SERVER_URL=https://x",
		"WEIRD_NO_EQ",
		"Human_Token=sensitive", "DAEMON_TOKEN=sensitive", "nontica_run_mcp_key=foreign",
	}
	got := filteredEnv(env, "NONTICA_")
	want := []string{"PATH=/bin", "HOME=/Users/x", "WEIRD_NO_EQ"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filteredEnv = %q, want %q", got, want)
	}
}

// TestPiExecuteEnvIsolation pins the env contract end to end against a fake
// pi binary (task 12-04): every opts.Env entry reaches the child process,
// while NONTICA_* variables exported on the daemon process itself do not —
// opts.Env is the only sanctioned NONTICA_* source.
func TestPiExecuteEnvIsolation(t *testing.T) {
	dump := filepath.Join(t.TempDir(), "child-env")
	script := filepath.Join(t.TempDir(), "fake-pi.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintenv > "+dump+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NONTICA_HUMAN_TOKEN", "daemon-secret")
	t.Setenv("NONTICA_SERVER_URL", "https://daemon.example")

	opts := ExecOptions{
		ExecutablePath: script,
		Timeout:        10 * time.Second,
		Env:            []string{"NONTICA_TOKEN={{SECRET_k77spn9f}}"},
	}
	// The fake binary exits without speaking RPC, so the run ends in a
	// failure result; the assertion is about the environment the child
	// actually received, so wait for the session to settle first.
	sess, err := NewPiBackend().Execute(context.Background(), "hi", opts)
	if err != nil {
		t.Fatal(err)
	}
	for range sess.Messages {
	}
	<-sess.Result

	dumped, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("fake pi did not dump its env: %v", err)
	}
	childEnv := string(dumped)
	if !strings.Contains(childEnv, "NONTICA_TOKEN={{SECRET_k77spn9f}}") {
		t.Fatalf("opts.Env entry missing from child env:\n%s", childEnv)
	}
	for _, leaked := range []string{"NONTICA_HUMAN_TOKEN", "NONTICA_SERVER_URL", "daemon-secret"} {
		if strings.Contains(childEnv, leaked) {
			t.Fatalf("daemon-owned %q leaked into child env:\n%s", leaked, childEnv)
		}
	}
}

// TestPiPromptFrameCarriesImages pins the shape of the initial `prompt` frame
// (12-13-conversation-attachments): images ride it as pi's own ImageContent
// array, and a text-only turn sends no `images` key at all — the frame pi
// receives for a plain message must stay exactly what it was before.
func TestPiPromptFrameCarriesImages(t *testing.T) {
	cases := []struct {
		name   string
		images []ImageContent
	}{
		{"no images", nil},
		{"one image", []ImageContent{{Type: "image", Data: "aGVsbG8=", MimeType: "image/png"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dump := filepath.Join(dir, "frame.json")
			script := filepath.Join(dir, "fake-pi.sh")
			// Dump the first stdin line (the prompt frame) and exit; the backend
			// then reports a failed run, which this test does not look at.
			fake := "#!/bin/sh\nIFS= read -r line\nprintf '%s' \"$line\" > " + dump + "\nexit 0\n"
			if err := os.WriteFile(script, []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}

			sess, err := NewPiBackend().Execute(context.Background(), "hi", ExecOptions{
				ExecutablePath: script,
				Timeout:        10 * time.Second,
				Images:         tc.images,
			})
			if err != nil {
				t.Fatal(err)
			}
			for range sess.Messages {
			}
			<-sess.Result

			raw, err := os.ReadFile(dump)
			if err != nil {
				t.Fatalf("fake pi did not dump the prompt frame: %v", err)
			}
			var frame map[string]any
			if err := json.Unmarshal(raw, &frame); err != nil {
				t.Fatalf("prompt frame is not JSON: %v (%s)", err, raw)
			}
			if frame["id"] != "initial-prompt" || frame["type"] != "prompt" || frame["message"] != "hi" {
				t.Fatalf("frame = %v", frame)
			}

			images, hasImages := frame["images"]
			if len(tc.images) == 0 {
				if hasImages || strings.Contains(string(raw), `"images"`) {
					t.Fatalf("a text-only turn must not carry images: %s", raw)
				}
				return
			}
			list, ok := images.([]any)
			if !ok || len(list) != len(tc.images) {
				t.Fatalf("images = %v, want %d entries", images, len(tc.images))
			}
			got, _ := list[0].(map[string]any)
			if got["type"] != "image" || got["data"] != tc.images[0].Data || got["mimeType"] != tc.images[0].MimeType {
				t.Fatalf("images[0] = %v, want pi's {type,data,mimeType} shape", got)
			}
		})
	}
}

// TestPiContextUsageSampling pins the context-window sampling chain
// (12-13-context-usage-ring) against a fake pi binary: the backend asks for
// get_session_stats once the session exists and once per settled assistant
// turn, decodes data.contextUsage, and forwards nulls unchanged — a
// post-compaction sample must be delivered as「unknown」, not dropped.
func TestPiContextUsageSampling(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-pi.sh")
	const fake = `#!/bin/sh
printf '{"type":"agent_start"}\n'
n=0
while IFS= read -r line; do
  case "$line" in
    *get_session_stats*)
      n=$((n+1))
      if [ "$n" -ge 2 ]; then
        # Post-compaction sample: tokens/percent unknown until the next
        # assistant response, context window still known.
        printf '{"type":"response","command":"get_session_stats","success":true,"data":{"contextUsage":{"tokens":null,"contextWindow":200000,"percent":null}}}\n'
        printf '{"type":"agent_end"}\n'
        printf '{"type":"agent_settled"}\n'
        exit 0
      fi
      printf '{"type":"response","command":"get_session_stats","success":true,"data":{"contextUsage":{"tokens":60000,"contextWindow":200000,"percent":30}}}\n'
      ;;
    *prompt*)
      printf '{"type":"turn_end","message":{"role":"assistant","model":"m","usage":{"input":10,"output":5}}}\n'
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}

	samples := make(chan ContextUsage, 8)
	sess, err := NewPiBackend().Execute(context.Background(), "hi", ExecOptions{
		ExecutablePath: script,
		Timeout:        20 * time.Second,
		OnContextUsage: func(u ContextUsage) { samples <- u },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.Messages {
	}
	<-sess.Result
	close(samples)

	var got []ContextUsage
	for s := range samples {
		got = append(got, s)
	}
	if len(got) != 2 {
		t.Fatalf("samples = %d (%+v), want 1 pre-turn sample + 1 post-compaction sample", len(got), got)
	}
	if got[0].Tokens == nil || *got[0].Tokens != 60000 || got[0].Window == nil || *got[0].Window != 200000 {
		t.Fatalf("first sample = %+v, want tokens=60000 window=200000", got[0])
	}
	if got[1].Tokens != nil || got[1].Window == nil || *got[1].Window != 200000 {
		t.Fatalf("second sample = %+v, want tokens=nil window=200000 (post-compaction)", got[1])
	}
}

// TestDecodePiContextUsage pins the decode contract: an absent contextUsage
// block means「nothing to report」(no model known), while a block with null
// tokens is a real sample that must overwrite the previous one.
func TestDecodePiContextUsage(t *testing.T) {
	t.Run("value", func(t *testing.T) {
		got, ok := decodePiContextUsage(json.RawMessage(`{"contextUsage":{"tokens":60000,"contextWindow":200000,"percent":30}}`))
		if !ok || got.Tokens == nil || *got.Tokens != 60000 || got.Window == nil || *got.Window != 200000 {
			t.Fatalf("got %+v ok=%v", got, ok)
		}
	})
	t.Run("nulls after compaction", func(t *testing.T) {
		got, ok := decodePiContextUsage(json.RawMessage(`{"contextUsage":{"tokens":null,"contextWindow":200000,"percent":null}}`))
		if !ok || got.Tokens != nil || got.Window == nil || *got.Window != 200000 {
			t.Fatalf("got %+v ok=%v", got, ok)
		}
	})
	t.Run("no contextUsage block", func(t *testing.T) {
		if _, ok := decodePiContextUsage(json.RawMessage(`{"tokens":{"input":1}}`)); ok {
			t.Fatal("a response without contextUsage must not report a sample")
		}
		if _, ok := decodePiContextUsage(nil); ok {
			t.Fatal("an empty payload must not report a sample")
		}
	})
}

// TestPiContextSampleSurvivesSettledBurst pins the race the settled flush
// closes (12-13-context-usage-ring): pi can emit turn_end → agent_end →
// agent_settled in one burst, and the loop closes stdin as soon as it sees
// settled — so the last turn_end's get_session_stats write must be flushed
// before that close, or the UI stays one turn behind forever.
func TestPiContextSampleSurvivesSettledBurst(t *testing.T) {
	script := filepath.Join(t.TempDir(), "fake-pi.sh")
	const fake = `#!/bin/sh
printf '{"type":"agent_start"}\n'
n=0
while IFS= read -r line; do
  case "$line" in
    *prompt*)
      # No pause: the whole tail of the run arrives in one burst, exactly like
      # a fast tool-less turn.
      printf '{"type":"turn_end","message":{"role":"assistant","model":"m","usage":{"input":10,"output":5}}}\n'
      printf '{"type":"agent_end"}\n'
      printf '{"type":"agent_settled"}\n'
      ;;
    *get_session_stats*)
      n=$((n+1))
      printf '{"type":"response","command":"get_session_stats","success":true,"data":{"contextUsage":{"tokens":1000,"contextWindow":200000,"percent":1}}}\n'
      printf '{"type":"response","command":"noop_%s","success":true}\n' "$n"
      ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}

	samples := make(chan ContextUsage, 8)
	sess, err := NewPiBackend().Execute(context.Background(), "hi", ExecOptions{
		ExecutablePath: script,
		Timeout:        20 * time.Second,
		OnContextUsage: func(u ContextUsage) { samples <- u },
	})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.Messages {
	}
	<-sess.Result
	close(samples)

	var got []ContextUsage
	for s := range samples {
		got = append(got, s)
	}
	// Start sample + the burst's turn_end sample. Losing the second one is the
	// regression: it means the settled path closed stdin before the write.
	if len(got) != 2 {
		t.Fatalf("samples = %d, want the start sample and the burst turn_end sample", len(got))
	}
	for _, s := range got {
		if s.Tokens == nil || *s.Tokens != 1000 {
			t.Fatalf("sample = %+v, want tokens=1000", s)
		}
	}
}
