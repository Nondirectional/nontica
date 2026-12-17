package agent

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"unicode/utf8"
)

// codexEvents converts one turn's App Server notifications into the existing
// agent message and result protocol. Callers serialize Handle and consume the
// emitted messages; the converter never starts a goroutine or blocks.
type codexEvents struct {
	threadID string
	turnID   string
	model    string
	emit     func(Message)
	usage    func(ContextUsage)

	items map[string]*codexItemState

	textItems      []*codexItemState
	textBytes      int
	activity       bool
	truncated      bool
	errorText      string
	failureReason  string
	terminalStatus Status
	terminalError  string
	terminalReason string
	terminal       bool

	usageTotal codexTokenBreakdown
	byModel    map[string]TokenUsage
}

const (
	// 160 KiB of raw text leaves room under the daemon's 1 MiB handler limit
	// even when most bytes expand to the 6-byte JSON \uXXXX escape form.
	codexMessageMaxBytes         = 160 << 10
	codexToolResultMaxBytes      = 64 << 10
	codexReasoningSummaryMaxLine = 4 << 10
)

type codexItemState struct {
	tool        string
	output      strings.Builder
	text        strings.Builder
	hasText     bool
	summaryText strings.Builder
	started     bool
	completed   bool
	toolStarted bool
}

type codexTokenBreakdown struct {
	Input      int64 `json:"inputTokens"`
	Output     int64 `json:"outputTokens"`
	CacheRead  int64 `json:"cachedInputTokens"`
	CacheWrite int64 `json:"cacheWriteInputTokens"`
}

type codexEnvelope struct {
	ToModel    string          `json:"toModel"`
	ThreadID   string          `json:"threadId"`
	TurnID     string          `json:"turnId"`
	ItemID     string          `json:"itemId"`
	Delta      string          `json:"delta"`
	Message    string          `json:"message"`
	Item       json.RawMessage `json:"item"`
	Turn       json.RawMessage `json:"turn"`
	Error      json.RawMessage `json:"error"`
	WillRetry  bool            `json:"willRetry"`
	TokenUsage struct {
		Last struct {
			Total int64 `json:"totalTokens"`
		} `json:"last"`
		Total  codexTokenBreakdown `json:"total"`
		Window *int64              `json:"modelContextWindow"`
	} `json:"tokenUsage"`
}

type codexTurn struct {
	ID     string            `json:"id"`
	Status string            `json:"status"`
	Error  json.RawMessage   `json:"error"`
	Items  []json.RawMessage `json:"items"`
}

type codexTurnError struct {
	Info    json.RawMessage `json:"codexErrorInfo"`
	Message string          `json:"message"`
}

type codexThreadItem struct {
	Path             string          `json:"path"`
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Text             string          `json:"text"`
	Content          json.RawMessage `json:"content"`
	Summary          json.RawMessage `json:"summary"`
	Command          string          `json:"command"`
	Name             string          `json:"name"`
	Tool             string          `json:"tool"`
	Server           string          `json:"server"`
	Status           string          `json:"status"`
	Output           json.RawMessage `json:"output"`
	ContentItems     json.RawMessage `json:"contentItems"`
	AggregatedOutput json.RawMessage `json:"aggregatedOutput"`
	Result           json.RawMessage `json:"result"`
	Error            json.RawMessage `json:"error"`
	Args             json.RawMessage `json:"arguments"`
	Query            string          `json:"query"`
	Prompt           string          `json:"prompt"`
	Changes          json.RawMessage `json:"changes"`
}

func newCodexEvents(threadID, turnID, model string, emit func(Message), usage func(ContextUsage)) *codexEvents {
	return &codexEvents{
		threadID: threadID,
		turnID:   turnID,
		model:    model,
		emit:     emit,
		usage:    usage,
		items:    make(map[string]*codexItemState),
		byModel:  make(map[string]TokenUsage),
	}
}

// Handle consumes a matching turn event. Only public reasoning summaries
// are mapped to the transcript. Unknown notifications can omit params.
func (events *codexEvents) Handle(method string, params json.RawMessage) (*Result, error) {
	events.activity = false
	switch method {
	case "model/rerouted", "error", "thread/tokenUsage/updated", "item/started", "item/completed",
		"item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/plan/delta",
		"item/commandExecution/outputDelta", "item/fileChange/outputDelta", "item/mcpToolCall/progress", "turn/completed":
	default:
		return nil, nil
	}
	var e codexEnvelope
	if err := json.Unmarshal(params, &e); err != nil {
		return nil, fmt.Errorf("decode codex event %q: %w", method, err)
	}
	if events.terminal || e.ThreadID != events.threadID {
		return nil, nil
	}
	if method == "turn/completed" {
		var turn codexTurn
		if err := json.Unmarshal(e.Turn, &turn); err != nil {
			return nil, fmt.Errorf("decode codex completion: %w", err)
		}
		if turn.ID != events.turnID {
			return nil, nil
		}
		result := events.handleCompleted(turn)
		return &result, nil
	}
	if e.TurnID != events.turnID {
		return nil, nil
	}
	events.activity = true
	switch method {
	case "model/rerouted":
		if e.ToModel != "" {
			events.model = e.ToModel
		}
	case "error":
		events.handleError(e)
	case "thread/tokenUsage/updated":
		events.handleUsage(e)
	case "item/started", "item/completed":
		events.handleItem(e.Item, method == "item/completed")
	case "item/agentMessage/delta", "item/plan/delta":
		events.handleTextDelta(e)
	case "item/reasoning/summaryTextDelta":
		events.handleReasoningSummaryDelta(e)
	case "item/commandExecution/outputDelta":
		events.handleToolOutputDelta(e, "shell")
	case "item/fileChange/outputDelta":
		events.handleToolOutputDelta(e, "apply_patch")
	case "item/mcpToolCall/progress":
		events.handleToolOutputDelta(e, "mcp")
	}
	return nil, nil
}

// Result returns the accumulated output and usage for abnormal cleanup paths
// where no turn/completed arrived. It is safe to call more than once.
func (events *codexEvents) Result() Result {
	var output strings.Builder
	for _, item := range events.textItems {
		output.WriteString(item.text.String())
	}
	result := Result{ActualModel: events.model, Output: output.String(), Usage: maps.Clone(events.byModel)}
	if events.terminal {
		result.Status = events.terminalStatus
		result.Error = events.terminalError
		result.FailureReason = events.terminalReason
	}
	return result
}

func (events *codexEvents) item(id string) *codexItemState {
	if id == "" {
		return nil
	}
	state := events.items[id]
	if state == nil {
		state = &codexItemState{}
		events.items[id] = state
	}
	return state
}

func (events *codexEvents) send(message Message) {
	if events.emit != nil {
		events.emit(message)
	}
}

// The transcript is append-only. A completed item can revise a plan or
// fill an earlier hole. Keep the authoritative version for the final result,
// and only append to the transcript if the streamed prefix actually matches.
func (events *codexEvents) addText(state *codexItemState, text string, complete bool) {
	if text == "" || events.truncated {
		return
	}
	if !state.hasText {
		state.hasText = true
		events.textItems = append(events.textItems, state)
	}
	emit := true
	if complete {
		if suffix, ok := strings.CutPrefix(text, state.text.String()); ok {
			text = suffix
		} else {
			events.textBytes -= state.text.Len()
			state.text.Reset()
			emit = false
		}
	}
	if text == "" {
		return
	}
	budget := codexMessageMaxBytes - events.textBytes
	if len(text) > budget-len("…") {
		if len(text) <= budget {
			text += "…"
		}
		text = codexBoundedText(text, budget)
		events.truncated = true
	}
	state.text.WriteString(text)
	events.textBytes += len(text)
	if emit {
		events.send(Message{Type: MessageText, Content: text})
	}
}

func (events *codexEvents) handleError(envelope codexEnvelope) {
	var turnError codexTurnError
	if err := json.Unmarshal(envelope.Error, &turnError); err != nil {
		return
	}
	text := codexBoundedText(strings.TrimSpace(turnError.Message), codexErrorMaxBytes)
	if text == "" {
		return
	}
	detail := text
	if envelope.WillRetry {
		detail = "retrying: " + text
	}
	events.send(Message{Type: MessageError, Content: detail})
	if !envelope.WillRetry {
		events.recordError(text, turnError.Info)
	}
}

func (events *codexEvents) recordError(text string, info json.RawMessage) {
	if events.errorText == "" {
		events.errorText = codexBoundedText(text, codexErrorMaxBytes)
	}
	if reason := codexErrorReason(info); reason != "" {
		events.failureReason = reason
	} else if events.failureReason == "" {
		events.failureReason = classifyFailure(text)
	}
}

// CodexErrorInfo is either a string or a tagged object with an optional
// HTTP status. Prefer this evidence to localized error messages.
func codexErrorReason(raw json.RawMessage) string {
	var kind string
	if json.Unmarshal(raw, &kind) != nil {
		var object map[string]struct {
			Status int `json:"httpStatusCode"`
		}
		if json.Unmarshal(raw, &object) != nil || len(object) != 1 {
			return ""
		}
		for k, v := range object {
			kind = k
			switch v.Status {
			case 401, 403:
				return "provider_auth"
			case 429:
				return "provider_quota"
			}
		}
	}
	switch kind {
	case "contextWindowExceeded":
		return "context_overflow"
	case "unauthorized":
		return "provider_auth"
	case "sessionBudgetExceeded", "usageLimitExceeded", "rateLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded", "organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		return "provider_quota"
	case "httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts":
		return "provider_network"
	default:
		return ""
	}
}

func (events *codexEvents) handleUsage(envelope codexEnvelope) {
	// total is a cumulative snapshot. last measures current context and
	// includes tokens served from cache.
	total := envelope.TokenUsage.Total
	prev := events.usageTotal
	if prev != total {
		u := events.byModel[events.model]
		u.Input += max(0, total.Input-prev.Input-(total.CacheRead-prev.CacheRead)-(total.CacheWrite-prev.CacheWrite))
		u.Output += max(0, total.Output-prev.Output)
		u.CacheRead += max(0, total.CacheRead-prev.CacheRead)
		u.CacheWrite += max(0, total.CacheWrite-prev.CacheWrite)
		events.byModel[events.model] = u
		events.usageTotal = total
	}
	if events.usage == nil {
		return
	}
	tokens := envelope.TokenUsage.Last.Total
	var window *int64
	if envelope.TokenUsage.Window != nil && *envelope.TokenUsage.Window >= 0 {
		window = envelope.TokenUsage.Window
	}
	events.usage(ContextUsage{Tokens: &tokens, Window: window})
}

func (events *codexEvents) handleItem(raw json.RawMessage, completed bool) {
	var item codexThreadItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return
	}
	id := item.ID
	if id == "" {
		return
	}
	state := events.item(id)
	if state == nil {
		return
	}
	if state.completed {
		return
	}
	if completed {
		state.completed = true
	} else {
		if state.started || state.toolStarted {
			return
		}
		state.started = true
	}

	switch item.Type {
	case "userMessage":
		if completed {
			if text := codexUserMessageText(item.Content); text != "" {
				events.send(Message{Type: MessageUser, Content: text})
			}
		}

	case "agentMessage", "plan":
		if completed {
			events.addText(state, item.Text, true)
		}

	case "reasoning":
		if completed {
			events.completeReasoningSummary(state, item.Summary)
		}

	case "commandExecution", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "webSearch", "fileChange", "imageView":
		if completed {
			events.completeTool(state, item)
		} else {
			state.tool = codexToolName(item)
			if state.tool == "" {
				state.tool = item.Type
			}
			state.toolStarted = true
			events.send(Message{
				Type:   MessageToolUse,
				Tool:   state.tool,
				CallID: id,
				Input:  codexToolInput(item),
			})
		}
	}
}

func (events *codexEvents) completeTool(state *codexItemState, item codexThreadItem) {
	if state.tool == "" {
		state.tool = codexToolName(item)
	}
	if state.tool == "" {
		state.tool = item.Type
	}
	if !state.toolStarted {
		state.toolStarted = true
		events.send(Message{
			Type:   MessageToolUse,
			Tool:   state.tool,
			CallID: item.ID,
			Input:  codexToolInput(item),
		})
	}
	output, isError := codexToolOutput(item)
	if output == "" {
		output = state.output.String()
	}
	state.output.Reset()
	events.send(Message{
		Type:    MessageToolResult,
		Tool:    state.tool,
		CallID:  item.ID,
		Output:  codexBoundedText(output, codexToolResultMaxBytes),
		IsError: isError || item.Status == "declined" || item.Status == "interrupted",
	})
}

func (events *codexEvents) completeReasoningSummary(state *codexItemState, raw json.RawMessage) {
	var summary []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &summary)
	}
	if len(summary) == 0 {
		if text := strings.TrimSpace(codexBoundedText(state.summaryText.String(), codexReasoningSummaryMaxLine)); text != "" {
			events.send(Message{Type: MessageThinking, Content: text})
		}
		state.summaryText.Reset()
		return
	}
	state.summaryText.Reset()
	for _, part := range summary {
		if part = codexReasoningSummaryLine(part); part != "" {
			events.send(Message{Type: MessageThinking, Content: part})
		}
	}
}

func (events *codexEvents) handleTextDelta(envelope codexEnvelope) {
	if envelope.Delta == "" {
		return
	}
	state := events.item(envelope.ItemID)
	if state == nil || state.completed {
		return
	}
	events.addText(state, envelope.Delta, false)
}

func (events *codexEvents) handleReasoningSummaryDelta(envelope codexEnvelope) {
	state := events.item(envelope.ItemID)
	if state == nil || state.completed {
		return
	}
	if state.summaryText.Len() >= codexReasoningSummaryMaxLine {
		return
	}
	state.summaryText.WriteString(codexBoundedText(envelope.Delta, codexReasoningSummaryMaxLine-state.summaryText.Len()))
}

func (events *codexEvents) handleToolOutputDelta(envelope codexEnvelope, kind string) {
	state := events.item(envelope.ItemID)
	if state == nil || state.completed {
		return
	}
	if state.tool == "" {
		state.tool = kind
		events.send(Message{Type: MessageToolUse, Tool: kind, CallID: envelope.ItemID})
	}
	state.toolStarted = true
	text := envelope.Delta
	if text == "" {
		text = envelope.Message
	}
	if text == "" {
		return
	}
	state.output.WriteString(codexBoundedText(text, codexToolResultMaxBytes-state.output.Len()))
}

func (events *codexEvents) handleCompleted(turn codexTurn) Result {
	events.terminal = true
	for _, raw := range turn.Items {
		events.handleItem(raw, true)
	}
	if len(turn.Error) > 0 && string(turn.Error) != "null" {
		var turnError codexTurnError
		if err := json.Unmarshal(turn.Error, &turnError); err == nil {
			if text := codexBoundedText(strings.TrimSpace(turnError.Message), codexErrorMaxBytes); text != "" {
				events.recordError(text, turnError.Info)
			}
		}
	}
	events.terminalStatus = codexStatus(turn.Status, events.errorText)
	events.terminalError = codexTerminalError(events.terminalStatus, events.errorText)
	events.terminalReason = codexFailureReason(events.terminalStatus, events.failureReason, events.errorText)
	return events.Result()
}

func codexStatus(status, errorText string) Status {
	switch status {
	case "completed":
		if errorText != "" {
			return StatusFailed
		}
		return StatusCompleted
	case "failed":
		return StatusFailed
	case "interrupted":
		return StatusAborted
	default:
		return StatusFailed
	}
}

func codexTerminalError(status Status, errorText string) string {
	if status == StatusCompleted {
		return ""
	}
	if errorText != "" {
		return errorText
	}
	switch status {
	case StatusAborted:
		return "codex turn was interrupted"
	default:
		return "codex turn failed"
	}
}

func codexFailureReason(status Status, reason, errorText string) string {
	if status == StatusCompleted {
		return ""
	}
	if reason == "" {
		reason = classifyFailure(errorText)
	}
	if reason == "" {
		return "agent_error"
	}
	return reason
}

func codexUserMessageText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var text strings.Builder
	for _, part := range parts {
		if part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}

func codexToolName(item codexThreadItem) string {
	switch item.Type {
	case "imageView":
		return "view_image"
	case "commandExecution":
		return "shell"
	case "mcpToolCall":
		if item.Server != "" && item.Tool != "" {
			return item.Server + "." + item.Tool
		}
		return item.Tool
	case "webSearch":
		return "web_search"
	case "fileChange":
		return "apply_patch"
	default:
		if item.Name != "" {
			return item.Name
		}
		return item.Tool
	}
}

func codexToolInput(item codexThreadItem) map[string]any {
	var input map[string]any
	switch item.Type {
	case "imageView":
		input = map[string]any{"path": item.Path}
	case "commandExecution":
		input = map[string]any{"command": item.Command}
	case "webSearch":
		input = map[string]any{"query": item.Query}
	case "collabAgentToolCall":
		input = map[string]any{"prompt": item.Prompt}
	default:
		if len(item.Args) > 0 {
			_ = json.Unmarshal(item.Args, &input)
		}
	}
	return input
}

func codexToolOutput(item codexThreadItem) (string, bool) {
	switch item.Type {
	case "commandExecution":
		output := item.AggregatedOutput
		if len(output) == 0 {
			output = item.Output
		}
		return codexPlainText(output), item.Status == "failed" || item.Status == "declined"
	case "mcpToolCall":
		var result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		_ = json.Unmarshal(item.Result, &result)
		var text strings.Builder
		for _, part := range result.Content {
			if part.Type == "text" || part.Type == "input_text" {
				text.WriteString(part.Text)
			}
		}
		var toolError struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(item.Error, &toolError)
		if text.Len() == 0 && toolError.Message != "" {
			text.WriteString(toolError.Message)
		}
		return text.String(), item.Status == "failed" || toolError.Message != ""
	case "dynamicToolCall":
		return codexPlainText(item.ContentItems), item.Status == "failed"
	case "collabAgentToolCall":
		return "", item.Status == "failed" || item.Status == "interrupted"
	case "fileChange":
		var changes []struct {
			Path string `json:"path"`
			Diff string `json:"diff"`
		}
		_ = json.Unmarshal(item.Changes, &changes)
		var text strings.Builder
		for _, change := range changes {
			text.WriteString(change.Path)
			text.WriteByte('\n')
			text.WriteString(change.Diff)
		}
		return text.String(), item.Status == "failed"
	default:
		return codexPlainText(item.Output), item.Status == "failed"
	}
}

func codexPlainText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var out strings.Builder
	for _, part := range parts {
		if part.Type == "input_text" || part.Type == "inputText" || part.Type == "text" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func codexReasoningSummaryLine(text string) string {
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = text[:idx]
	}
	return codexBoundedText(strings.TrimSpace(text), codexReasoningSummaryMaxLine)
}

func codexBoundedText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(text) <= limit {
		return text
	}
	if limit < len("…") {
		return strings.Repeat(".", limit)
	}
	cut := limit - len("…")
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}
