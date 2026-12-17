package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type codexHarness struct {
	events   *codexEvents
	messages []Message
	usages   []ContextUsage
}

func newCodexHarness() *codexHarness {
	h := &codexHarness{}
	h.events = newCodexEvents("thread-1", "turn-1", "gpt-test", func(msg Message) {
		h.messages = append(h.messages, msg)
	}, func(usage ContextUsage) {
		h.usages = append(h.usages, usage)
	})
	return h
}

func codexParams(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return raw
}

func (h *codexHarness) handle(t *testing.T, method string, value any) *Result {
	t.Helper()
	result, err := h.events.Handle(method, codexParams(t, value))
	if err != nil {
		t.Fatalf("Handle(%s): %v", method, err)
	}
	return result
}

func TestCodexEventsIgnoresOtherThreadsAndTurns(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-2", "turnId": "turn-1", "itemId": "a", "delta": "wrong thread",
	})
	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-2", "itemId": "b", "delta": "wrong turn",
	})
	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "c", "delta": "right turn ",
	})
	h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn":     map[string]any{"id": "turn-2", "status": "completed", "items": []any{}},
	})

	if len(h.messages) != 1 || h.messages[0].Content != "right turn " {
		t.Fatalf("unexpected messages: %+v", h.messages)
	}
	if result := h.events.Result(); result.Status != "" || result.Output != "right turn " {
		t.Fatalf("wrong turn reached the result: %+v", result)
	}
}

func TestCodexEventsTextDeltaAndFinalDedup(t *testing.T) {
	h := newCodexHarness()

	for _, delta := range []string{"你", "好，", "世界"} {
		h.handle(t, "item/agentMessage/delta", map[string]any{
			"threadId": "thread-1", "turnId": "turn-1", "itemId": "msg-1", "delta": delta,
		})
	}
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "msg-1", "type": "agentMessage", "text": "你好，世界",
		},
	})
	result := h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn":     map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
	})

	got := make([]string, 0, len(h.messages))
	for _, msg := range h.messages {
		if msg.Type != MessageText {
			t.Fatalf("unexpected message type %q", msg.Type)
		}
		got = append(got, msg.Content)
	}
	if !reflect.DeepEqual(got, []string{"你", "好，", "世界"}) {
		t.Fatalf("text deltas were duplicated: %q", got)
	}
	if result == nil || result.Output != "你好，世界" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestCodexEventsFinalItemCompensatesMissingDeltas(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "msg-1", "type": "agentMessage", "text": "完整回答",
		},
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "msg-1", "type": "agentMessage", "text": "忽略重复终项",
		},
	})

	if len(h.messages) != 1 || h.messages[0].Content != "完整回答" {
		t.Fatalf("final compensation failed: %+v", h.messages)
	}
}

func TestCodexEventsUserMessageOnlyFromConsumedInput(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "turn/started", map[string]any{
		"threadId": "thread-1",
		"turn":     map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}},
	})
	h.handle(t, "item/started", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id":      "user-1",
			"type":    "userMessage",
			"content": []map[string]any{{"type": "text", "text": "原始指令"}},
		},
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id":      "user-2",
			"type":    "userMessage",
			"content": []map[string]any{{"type": "text", "text": "实际消费的输入"}},
		},
	})

	if len(h.messages) != 1 || h.messages[0].Type != MessageUser || h.messages[0].Content != "实际消费的输入" {
		t.Fatalf("user row must come only from consumed input: %+v", h.messages)
	}
}

func TestCodexEventsToolPairAndBoundedOutput(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "item/started", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "tool-1", "type": "commandExecution", "command": "echo ok",
		},
	})
	h.handle(t, "item/commandExecution/outputDelta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "tool-1", "delta": "running ",
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "tool-1", "type": "commandExecution", "command": "echo ok",
			"status": "failed", "output": strings.Repeat("x", codexToolResultMaxBytes*2),
		},
	})

	if len(h.messages) != 2 {
		t.Fatalf("expected one start and one aggregated result, got %d", len(h.messages))
	}
	start := h.messages[0]
	if start.Type != MessageToolUse || start.Tool != "shell" || start.CallID != "tool-1" || start.Input["command"] != "echo ok" {
		t.Fatalf("unexpected tool start: %+v", start)
	}
	last := h.messages[1]
	if last.Type != MessageToolResult || !last.IsError || !strings.HasPrefix(last.Output, "xxx") || !strings.HasSuffix(last.Output, "…") {
		t.Fatalf("unexpected aggregated tool result: type=%s error=%v output=%q", last.Type, last.IsError, last.Output)
	}
	if len(last.Output) > codexToolResultMaxBytes {
		t.Fatalf("tool output exceeded bound: %d", len(last.Output))
	}
}

func TestCodexEventsReasoningSummaryNotRawThinking(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "item/reasoning/textDelta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "r-1",
		"contentIndex": 0, "delta": "绝不能外泄的原始推理",
	})
	h.handle(t, "item/reasoning/summaryPartAdded", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "r-1", "summaryIndex": 1,
	})
	h.handle(t, "item/reasoning/summaryTextDelta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "r-1",
		"summaryIndex": 1, "delta": "检查输入",
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"item": map[string]any{
			"id": "r-1", "type": "reasoning", "summary": []string{"已确认"},
		},
	})

	if len(h.messages) != 1 || h.messages[0].Type != MessageThinking || h.messages[0].Content != "已确认" {
		t.Fatalf("expected the completed public summary: %+v", h.messages)
	}
	for _, msg := range h.messages {
		if strings.Contains(msg.Content, "绝不能外泄") {
			t.Fatalf("raw reasoning escaped: %+v", msg)
		}
	}
}

func TestCodexEventsUsageStripsCacheAndKeepsWindow(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "thread/tokenUsage/updated", map[string]any{
		"threadId": "thread-1",
		"turnId":   "turn-1",
		"tokenUsage": map[string]any{
			"last": map[string]any{"totalTokens": 19},
			"total": map[string]any{
				"inputTokens": 30, "outputTokens": 12,
				"cachedInputTokens": 7, "cacheWriteInputTokens": 2,
				"reasoningOutputTokens": 6, "totalTokens": 51,
			},
			"modelContextWindow": 200000,
		},
	})
	result := h.events.Result()

	if len(h.usages) != 1 || h.usages[0].Tokens == nil || *h.usages[0].Tokens != 19 {
		t.Fatalf("unexpected context sample: %+v", h.usages)
	}
	if h.usages[0].Window == nil || *h.usages[0].Window != 200000 {
		t.Fatalf("context window was lost: %+v", h.usages[0])
	}
	want := map[string]TokenUsage{"gpt-test": {Input: 21, Output: 12, CacheRead: 7, CacheWrite: 2}}
	if !reflect.DeepEqual(result.Usage, want) {
		t.Fatalf("unexpected accumulated usage: got %+v want %+v", result.Usage, want)
	}
}

func TestCodexEventsUsageUsesLatestTotalWithCacheDeducted(t *testing.T) {
	h := newCodexHarness()
	for _, total := range []map[string]any{
		{"inputTokens": 10, "outputTokens": 2, "cachedInputTokens": 5, "cacheWriteInputTokens": 1, "totalTokens": 18},
		{"inputTokens": 14, "outputTokens": 5, "cachedInputTokens": 7, "cacheWriteInputTokens": 3, "totalTokens": 29},
	} {
		h.handle(t, "thread/tokenUsage/updated", map[string]any{
			"threadId": "thread-1", "turnId": "turn-1",
			"tokenUsage": map[string]any{
				"last":               map[string]any{"totalTokens": 29},
				"total":              total,
				"modelContextWindow": 200000,
			},
		})
	}

	want := map[string]TokenUsage{
		"gpt-test": {Input: 4, Output: 5, CacheRead: 7, CacheWrite: 3},
	}
	if got := h.events.Result().Usage; !reflect.DeepEqual(got, want) {
		t.Fatalf("cumulative usage should be latest total, not sum of snapshots: got %+v want %+v", got, want)
	}
}

func TestCodexEventsIgnoresUnrelatedTurnCompletion(t *testing.T) {
	h := newCodexHarness()
	result := h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn": map[string]any{
			"id": "turn-2", "status": "failed", "items": []any{},
			"error": map[string]any{"message": "unrelated failure"},
		},
	})
	if result != nil {
		t.Fatalf("unrelated turn completion must be ignored: %+v", result)
	}
	if len(h.messages) != 0 || h.events.Result().Status != "" {
		t.Fatalf("unrelated completion was consumed: messages=%+v result=%+v", h.messages, h.events.Result())
	}
}

func TestCodexEventsCommandAggregatedOutput(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{
			"id": "cmd-1", "type": "commandExecution", "command": "echo ok",
			"status": "completed", "aggregatedOutput": "ok\n",
		},
	})

	if len(h.messages) != 2 || h.messages[1].Type != MessageToolResult || h.messages[1].Output != "ok\n" {
		t.Fatalf("aggregated command output was not used: %+v", h.messages)
	}
}

func TestCodexBoundedTextEdges(t *testing.T) {
	for _, tc := range []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{name: "zero", text: "abc", limit: 0, want: ""},
		{name: "one", text: "abc", limit: 1, want: "."},
		{name: "two", text: "abc", limit: 2, want: ".."},
		{name: "three", text: "中文", limit: 3, want: "…"},
		{name: "chinese", text: strings.Repeat("中", 10), limit: 7, want: "中…"},
		{name: "exact", text: "abc", limit: 3, want: "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := codexBoundedText(tc.text, tc.limit); got != tc.want {
				t.Fatalf("codexBoundedText(%q, %d) = %q, want %q", tc.text, tc.limit, got, tc.want)
			}
		})
	}
}

func TestCodexEventsToolFullOutputWinsOverDelta(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/started", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{"id": "cmd-1", "type": "commandExecution", "command": "echo ok"},
	})
	h.handle(t, "item/commandExecution/outputDelta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "cmd-1", "delta": "重复输出\n",
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{
			"id": "cmd-1", "type": "commandExecution", "command": "echo ok",
			"status": "completed", "aggregatedOutput": "重复输出\n",
		},
	})

	if len(h.messages) != 2 || h.messages[1].Type != MessageToolResult || h.messages[1].Output != "重复输出\n" {
		t.Fatalf("full item must win over deltas: %+v", h.messages)
	}
}

func TestCodexEventsReasoningFullSummaryWinsOverDelta(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/reasoning/summaryTextDelta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "r-1", "delta": "摘要",
	})
	h.handle(t, "item/completed", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1",
		"item": map[string]any{"id": "r-1", "type": "reasoning", "summary": []string{"摘要"}},
	})

	if len(h.messages) != 1 || h.messages[0].Content != "摘要" {
		t.Fatalf("full summary must win over deltas: %+v", h.messages)
	}
}

func TestCodexEventsUnknownNotificationWithoutParamsIgnored(t *testing.T) {
	h := newCodexHarness()
	result, err := h.events.Handle("unknown/method", nil)
	if err != nil || result != nil {
		t.Fatalf("unknown notification should be ignored: result=%+v err=%v", result, err)
	}
}

func TestCodexEventsWillRetryErrorStaysVisible(t *testing.T) {
	h := newCodexHarness()

	h.handle(t, "error", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "willRetry": true,
		"error": map[string]any{"message": "provider temporarily unavailable"},
	})
	interim := h.events.Result()
	h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn": map[string]any{
			"id": "turn-1", "status": "completed", "items": []any{},
		},
	})
	final := h.events.Result()

	if len(h.messages) != 1 || h.messages[0].Type != MessageError ||
		!strings.Contains(h.messages[0].Content, "retrying") ||
		!strings.Contains(h.messages[0].Content, "temporarily unavailable") {
		t.Fatalf("retry error was hidden: %+v", h.messages)
	}
	if interim.Status != "" {
		t.Fatalf("willRetry must not decide the terminal state: %+v", interim)
	}
	if final.Status != StatusCompleted || final.Error != "" || final.FailureReason != "" {
		t.Fatalf("retry must not poison a successful terminal: %+v", final)
	}
}

func TestCodexEventsFailedTerminalUsesErrorAndReason(t *testing.T) {
	h := newCodexHarness()

	result := h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn": map[string]any{
			"id": "turn-1", "status": "failed",
			"error": map[string]any{"message": "rate limit exceeded"},
			"items": []any{},
		},
	})

	if result == nil || result.Status != StatusFailed || result.Error != "rate limit exceeded" {
		t.Fatalf("unexpected failed result: %+v", result)
	}
	if result.FailureReason != "provider_quota" {
		t.Fatalf("unexpected failure reason: %q", result.FailureReason)
	}
	if again := h.events.Result(); !reflect.DeepEqual(again, *result) {
		t.Fatalf("Result changed after terminal: got %+v want %+v", again, *result)
	}
}

func TestCodexEventsInterruptedTerminal(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "a", "delta": "部分输出",
	})

	result := h.handle(t, "turn/completed", map[string]any{
		"threadId": "thread-1",
		"turn":     map[string]any{"id": "turn-1", "status": "interrupted", "items": []any{}},
	})

	if result == nil || result.Status != StatusAborted || result.Error == "" {
		t.Fatalf("unexpected interrupted result: %+v", result)
	}
	if result.Output != "部分输出" {
		t.Fatalf("partial output was lost: %+v", result)
	}
}

func TestCodexEventsSnapshotBeforeTerminalAndMalformedInputs(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "a", "delta": "异常收尾",
	})
	if result := h.events.Result(); result.Status != "" || result.Output != "异常收尾" {
		t.Fatalf("abnormal snapshot lost output: %+v", result)
	}

	if _, err := h.events.Handle("error", nil); err == nil {
		t.Fatal("nil params must be rejected")
	}
	if _, err := h.events.Handle("item/started", json.RawMessage("}{")); err == nil {
		t.Fatal("malformed JSON must be rejected")
	}
	result, err := h.events.Handle("turn/completed", codexParams(t, map[string]any{
		"threadId": "thread-1", "turn": map[string]any{"id": "turn-1", "status": "completed", "items": []any{}},
	}))
	if err != nil || result == nil || result.Status != StatusCompleted {
		t.Fatalf("valid completion after malformed input failed: result=%+v err=%v", result, err)
	}
}

func TestCodexEventsTextBudgetIsBoundedAtRuneBoundary(t *testing.T) {
	h := newCodexHarness()
	h.handle(t, "item/agentMessage/delta", map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "itemId": "a",
		"delta": strings.Repeat("中", codexMessageMaxBytes),
	})

	if len(h.messages) != 1 || len(h.messages[0].Content) > codexMessageMaxBytes {
		t.Fatalf("delta was not bounded: count=%d len=%d", len(h.messages), len(h.messages[0].Content))
	}
}

func TestCodexToolCompletionFallsBackToDeltas(t *testing.T) {
	h := newCodexHarness()
	for _, delta := range []string{"你", "好"} {
		h.handle(t, "item/commandExecution/outputDelta", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "itemId": "cmd", "delta": delta})
	}
	h.handle(t, "item/completed", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "item": map[string]any{"id": "cmd", "type": "commandExecution", "status": "completed"}})
	if len(h.messages) != 2 || h.messages[1].Output != "你好" {
		t.Fatalf("lost tool deltas %+v", h.messages)
	}
}

func TestCodexRevisedTextUsesAuthoritativeResult(t *testing.T) {
	for _, kind := range []string{"agentMessage", "plan"} {
		h := newCodexHarness()
		for _, delta := range []string{"A", "C"} {
			h.handle(t, "item/"+kind+"/delta", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "itemId": "a", "delta": delta})
		}
		h.handle(t, "item/completed", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "item": map[string]any{"id": "a", "type": kind, "text": "ABC"}})
		if got := h.events.Result().Output; got != "ABC" || len(h.messages) != 2 {
			t.Fatalf("%s final=%q transcript=%+v", kind, got, h.messages)
		}
	}
}

func TestCodexStructuredFailuresFitTerminalReport(t *testing.T) {
	for _, tc := range []struct {
		info   any
		want   string
		notify bool
	}{
		{map[string]any{"responseStreamDisconnected": map[string]any{"httpStatusCode": nil}}, "provider_network", false},
		{"unauthorized", "provider_auth", true},
		{"usageLimitExceeded", "provider_quota", false},
		{"contextWindowExceeded", "context_overflow", true},
	} {
		h := newCodexHarness()
		failure := map[string]any{"message": "请求失败", "codexErrorInfo": tc.info}
		turn := map[string]any{"id": "turn-1", "status": "failed"}
		if tc.notify {
			h.handle(t, "error", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "error": failure})
		} else {
			failure["message"] = strings.Repeat("<\x01中", 250000)
			turn["error"] = failure
		}
		result := h.handle(t, "turn/completed", map[string]any{"threadId": "thread-1", "turn": turn})
		if result == nil || result.FailureReason != tc.want || len(result.Error) > codexErrorMaxBytes || len(codexParams(t, result)) >= 1<<20 {
			t.Fatalf("want bounded error classified as %s", tc.want)
		}
	}
}

func TestCodexUsageAcrossReroute(t *testing.T) {
	h := newCodexHarness()
	usage := func(n int) {
		h.handle(t, "thread/tokenUsage/updated", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "tokenUsage": map[string]any{"total": map[string]any{"inputTokens": n, "outputTokens": n / 2}}})
	}
	usage(10)
	if got := h.events.Result().ActualModel; got != "gpt-test" {
		t.Fatalf("initial model = %q", got)
	}
	h.handle(t, "model/rerouted", map[string]any{"threadId": "thread-1", "turnId": "turn-1", "fromModel": "gpt-test", "toModel": "second"})
	usage(16)
	usage(16)
	if got := h.events.Result().ActualModel; got != "second" {
		t.Fatalf("rerouted model = %q", got)
	}
	want := map[string]TokenUsage{"gpt-test": {Input: 10, Output: 5}, "second": {Input: 6, Output: 3}}
	if got := h.events.Result().Usage; !reflect.DeepEqual(got, want) {
		t.Fatalf("wrong model usage %+v", got)
	}
}

func TestCodexImageViewAndDeclinedPatch(t *testing.T) {
	h := newCodexHarness()
	for _, item := range []map[string]any{{"id": "view", "type": "imageView", "path": "/tmp/demo.png"}, {"id": "patch", "type": "fileChange", "status": "declined"}} {
		for _, method := range []string{"item/started", "item/completed"} {
			h.handle(t, method, map[string]any{"threadId": "thread-1", "turnId": "turn-1", "item": item})
		}
	}
	if len(h.messages) != 4 || h.messages[0].Tool != "view_image" || h.messages[0].Input["path"] != "/tmp/demo.png" || !h.messages[3].IsError {
		t.Fatalf("tool transcript %+v", h.messages)
	}
}
