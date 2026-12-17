// Chat follow-up suggestions (12-01-chat-followup-suggestions), adapted from
// Multica's chat quick actions (https://github.com/multica-ai/multica),
// Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License;
// see LICENSE.
//
// After a conversation turn completes, the daemon runs one isolated,
// session-free helper call (Pi or Codex) over a server-rendered excerpt of
// the last turns and asks the model for up to three questions the USER might
// ask next. The result is stored by the server and pushed to the UI as
// clickable pills under the reply. Every failure here is silent: the turn is
// already complete, nothing is retried, and the client's pending skeleton
// simply times out (design §10).

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

const (
	// followupRunTimeout bounds the one-off generation; the desktop's pending
	// deadline is this plus the delivery slack.
	followupRunTimeout = 60 * time.Second
	// followupResultGrace is how long a cancelled run still waits for the
	// backend's Result before the run is abandoned (consumeSession's shape).
	// Helper runs (follow-up suggestions, conversation title) share it.
	followupResultGrace = 10 * time.Second
	// followupReportTimeout bounds the storing POST, which must outlive a
	// cancelled run context (the daemon may be shutting down mid-report).
	followupReportTimeout = 10 * time.Second
	// followupContextTimeout bounds the excerpt GET. ctx is the daemon
	// lifetime context (no deadline of its own), and until the run's pid is
	// registered a hung GET could neither be killed nor waited for at
	// shutdown.
	followupContextTimeout = 10 * time.Second

	followupMaxSuggestions = 3
	followupLabelMaxRunes  = 40
	followupPromptMaxRunes = 2000
	// followupNearDuplicateThreshold is the bigram-set Jaccard similarity at
	// or above which two labels (or two prompts) count as the same suggestion.
	// 0.7 was too aggressive for short CJK labels (「怎么验证」vs「怎么测试」
	// overlapped on most bigrams), leaving the user one or two pills instead
	// of three; 0.85 only merges punctuation / case / word-order variants.
	followupNearDuplicateThreshold = 0.85
)

// helperPiArgs neutralises what buildPiArgs adds unconditionally for task
// runs. The last occurrence of a flag wins in pi, and ExtraArgs is appended
// after --approve (TestPiArgs pins the order), so a session-free helper run
// (follow-up suggestions, conversation title — 12-01 R6 / 12-11 D2) trusts no
// project-local resources, loads no skills or prompt templates and exposes no
// tools at all: their "no tools / skills" contract is only true with these
// flags, not with zero-valued ExecOptions.
var helperPiArgs = []string{"--no-approve", "--no-skills", "--no-prompt-templates", "--no-tools"}

// followupInstruction is appended to the selected provider helper's system
// prompt through a 0600 temp file (AppendSystemPrompts), never as argv text.
// It tells the model it is writing follow-up QUESTION suggestions for the
// user — in the conversation's language — and nothing else: one JSON object,
// no tools, no Markdown.
const followupInstruction = `[后续提问建议] 你现在的任务不是回答用户，而是根据用户消息里给出的对话记录，为「用户」生成接下来可能想问的问题建议。请遵守：
- 建议必须站在用户视角：是用户下一步可能向助手提出的问题，而不是助手的回答。
- label 和 prompt 都使用对话本身的语言（对话是中文就写中文，是英文就写英文）。
- label 是 1 到 40 个字符的简短标题；prompt 是完整、自包含、可以直接作为下一条消息发送的问题，不超过 2000 个字符。
- 最多 3 条，每条取不同的方向（例如深入细节、换个角度、落地实操），不要互相改写，也不要重复对话里已经问过的问题。
- 不要调用任何工具，不要输出 Markdown，不要解释。
- 只输出一个 JSON 对象：{"suggestions":[{"label":"…","prompt":"…"}]}；如果对话记录里确实没有值得追问的内容，输出 {"suggestions":[]}。`

// runFollowupSuggestions orchestrates the one-off generation for one completed
// conversation turn: fetch the excerpt, run the isolated provider helper once,
// parse and normalise the output, report it. It never reports task messages
// and never changes the turn's state. ctx should be the daemon
// lifetime context (the per-task context is cancelled when handleTask
// returns). workDir is the directory the turn ran in for the Pi helper path;
// taskLog already carries task_id.
func (d *Daemon) runFollowupSuggestions(ctx context.Context, task protocol.ClaimedTask, workDir string, taskLog *slog.Logger) {
	started := time.Now()
	contextCtx, contextCancel := context.WithTimeout(ctx, followupContextTimeout)
	defer contextCancel()
	excerpt, err := d.client.FollowupContext(contextCtx, task.ID)
	if err != nil {
		// 404 / 409 are expected: an old server without the endpoint, or a
		// turn that is not (yet) completed server-side.
		taskLog.Info("followup context unavailable; skipping", "error", err)
		return
	}
	if excerpt == nil || strings.TrimSpace(excerpt.Prompt) == "" {
		taskLog.Info("followup context is empty; skipping")
		return
	}

	switch task.ExecutionProvider() {
	case protocol.ProviderCodex:
		d.runCodexFollowupSuggestions(ctx, task, excerpt.Prompt, taskLog, started)
		return
	case protocol.ProviderPi:
	default:
		taskLog.Warn("followup helper provider unsupported; skipping", "provider", task.ExecutionProvider())
		return
	}

	instructionPath, err := writeInstructionFile(taskLog, "followup-instruction.md", followupInstruction)
	if err != nil {
		taskLog.Warn("write followup instruction file failed", "error", err)
		return
	}
	defer cleanupTempPromptDir(taskLog, filepath.Dir(instructionPath))

	runCtx, cancel := context.WithTimeout(ctx, followupRunTimeout)
	defer cancel()
	session, err := d.engines[protocol.ProviderPi].backend.Execute(runCtx, excerpt.Prompt, agent.ExecOptions{
		Cwd:                 workDir,
		Model:               task.Model,
		ThinkingLevel:       "off",
		SessionPath:         "",
		Timeout:             followupRunTimeout,
		AppendSystemPrompts: []string{instructionPath},
		ExtraArgs:           helperPiArgs,
		ExecutablePath:      d.cfg.PiExecutable,
		Logger:              taskLog,
	})
	if err != nil {
		taskLog.Warn("followup run failed to start", "error", err)
		return
	}
	d.trackTaskProcess(task.ID+":followup", session.Pid)
	defer d.untrackTaskProcess(task.ID + ":followup")

	result := consumeHelperSession(runCtx, session)
	if result.Status != agent.StatusCompleted {
		taskLog.Warn("followup run did not complete", "status", result.Status, "error", result.Error)
		return
	}
	d.handleFollowupSuggestionOutput(ctx, task.ID, result.Output, taskLog, started)
}

// handleFollowupSuggestionOutput is the shared Pi/Codex suggestion validation
// and best-effort report path. Invalid output keeps the empty UI state, and a
// failed report is dropped after one attempt.
func (d *Daemon) handleFollowupSuggestionOutput(
	ctx context.Context,
	taskID string,
	output string,
	taskLog *slog.Logger,
	started time.Time,
) {
	items, ok := parseFollowupSuggestions(output)
	if !ok {
		taskLog.Info("followup output is not valid JSON; dropping")
		return
	}
	normalized := normalizeFollowupSuggestions(items)

	reportCtx, reportCancel := context.WithTimeout(context.WithoutCancel(ctx), followupReportTimeout)
	defer reportCancel()
	if err := d.client.ReportFollowupSuggestions(reportCtx, taskID, protocol.ReportFollowupSuggestionsRequest{Suggestions: normalized}); err != nil {
		taskLog.Warn("report followup suggestions failed; dropping", "error", err, "count", len(normalized))
		return
	}
	// Never log the excerpt or the suggestions' text: they are the user's
	// conversation. The count and the duration are enough to attribute a run.
	taskLog.Info("followup suggestions reported",
		"count", len(normalized),
		"duration_ms", time.Since(started).Milliseconds(),
	)
}

// runCodexFollowupSuggestions uses the completed turn's confirmed model.
// handleTask applies the Agent switch and conversation/completion checks.
func (d *Daemon) runCodexFollowupSuggestions(
	ctx context.Context,
	task protocol.ClaimedTask,
	prompt string,
	taskLog *slog.Logger,
	started time.Time,
) {
	result, ok := d.runCodexHelper(
		ctx,
		task,
		"followup",
		task.Model,
		"followup-instruction.md",
		followupInstruction,
		prompt,
		followupRunTimeout,
		taskLog,
	)
	if !ok {
		return
	}
	d.handleFollowupSuggestionOutput(ctx, task.ID, result.Output, taskLog, started)
}

// consumeHelperSession drains a session-free helper run: every message is
// discarded (tool_use etc. is never persisted) and only the terminal Result is
// kept. Messages closes before Result is published; when runCtx is cancelled
// the Result still gets followupResultGrace before the run is abandoned.
func consumeHelperSession(runCtx context.Context, session *agent.Session) agent.Result {
	messages := session.Messages
	for messages != nil {
		select {
		case _, ok := <-messages:
			if !ok {
				messages = nil
			}
		case result, ok := <-session.Result:
			if !ok {
				return agent.Result{Status: agent.StatusFailed, Error: "helper run produced no result"}
			}
			return result
		case <-runCtx.Done():
			return followupResultAfterCancel(messages, session)
		}
	}
	// Messages closed: the backend publishes Result right after, but a backend
	// that never does must not pin this goroutine past the run's own budget.
	select {
	case result, ok := <-session.Result:
		if !ok {
			return agent.Result{Status: agent.StatusFailed, Error: "helper run produced no result"}
		}
		return result
	case <-time.After(followupResultGrace):
		return agent.Result{Status: agent.StatusFailed, Error: "helper run produced no result"}
	}
}

// followupResultAfterCancel waits a bounded time for the backend's result once
// the run context was cancelled, ignoring further messages.
func followupResultAfterCancel(messages <-chan agent.Message, session *agent.Session) agent.Result {
	deadline := time.After(followupResultGrace)
	for {
		select {
		case _, ok := <-messages:
			if !ok {
				messages = nil
			}
		case result, ok := <-session.Result:
			if !ok {
				return agent.Result{Status: agent.StatusFailed, Error: "followup run produced no result"}
			}
			return result
		case <-deadline:
			return agent.Result{Status: agent.StatusAborted, Error: "followup run did not finalize after cancellation"}
		}
	}
}

// writeInstructionFile materializes a helper run's instruction text as a 0600
// file under a fresh temp directory, ready to be handed to a provider helper
// through AppendSystemPrompts. The caller removes the directory with
// cleanupTempPromptDir(logger, filepath.Dir(path)) when the run is over.
// Shared by the follow-up and conversation-title runs (12-11).
func writeInstructionFile(logger *slog.Logger, name, instruction string) (string, error) {
	dir, err := os.MkdirTemp("", "nontica-helper-")
	if err != nil {
		return "", fmt.Errorf("create helper temp dir: %w", err)
	}
	path := filepath.Join(dir, name)
	if err := writeFile0600(path, instruction); err != nil {
		cleanupTempPromptDir(logger, dir)
		return "", err
	}
	return path, nil
}

// followupEnvelope is the instructed output shape {"suggestions":[…]}.
type followupEnvelope struct {
	Suggestions []protocol.FollowupSuggestion `json:"suggestions"`
}

// parseFollowupSuggestions extracts the suggestions JSON from the model's
// raw output. It is deliberately tolerant: a leading ```json / ``` fence and
// a trailing ``` are stripped, prose before and after the JSON is skipped by
// scanning for the first balanced '{…}' / '[…]' block that decodes (prose
// may itself contain brackets, so "first opener … last closer" is not
// enough), and both {"suggestions":[…]} and a bare array […] are accepted.
// Any other shape returns (nil, false) — the caller drops the run
// (unparseable output is a failure, R5; valid JSON with zero valid items is
// not).
func parseFollowupSuggestions(output string) ([]protocol.FollowupSuggestion, bool) {
	text := stripCodeFence(strings.TrimSpace(output))
	if text == "" {
		return nil, false
	}
	if items, ok := decodeFollowupJSON(text); ok {
		return items, true
	}
	// Every opener in order: the balanced block starting there is the
	// candidate; a bracket inside prose ("[draft] and the JSON:") yields a
	// slice that does not decode, and the scan simply moves on.
	for i, r := range text {
		if r != '{' && r != '[' {
			continue
		}
		if end := balancedBlockEnd(text[i:]); end > 0 {
			if items, ok := decodeFollowupJSON(text[i : i+end]); ok {
				return items, true
			}
		}
	}
	return nil, false
}

// balancedBlockEnd returns the length of the balanced block that starts at
// text[0] ('{' or '['), honouring JSON string escapes, or 0 when the block
// never closes.
func balancedBlockEnd(text string) int {
	depth := 0
	inString := false
	escaped := false
	for i, r := range text {
		if inString {
			switch {
			case escaped:
				escaped = false
			case r == '\\':
				escaped = true
			case r == '"':
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				// Range index is the byte offset of r; the block ends after it.
				return i + utf8.RuneLen(r)
			}
		}
	}
	return 0
}

// stripCodeFence removes a leading ``` (with an optional language tag) and
// the matching trailing ``` from a fenced block.
func stripCodeFence(text string) string {
	if !strings.HasPrefix(text, "```") {
		return text
	}
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = text[nl+1:]
	} else {
		text = text[3:]
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "```"))
}

// decodeFollowupJSON accepts the envelope object or a bare array. A
// {"suggestions": null} envelope and a non-array suggestions value do not
// decode (the run is dropped), exactly like any other shape.
func decodeFollowupJSON(s string) ([]protocol.FollowupSuggestion, bool) {
	if !json.Valid([]byte(s)) {
		return nil, false
	}
	var envelope followupEnvelope
	if err := json.Unmarshal([]byte(s), &envelope); err == nil && envelope.Suggestions != nil {
		return envelope.Suggestions, true
	}
	var items []protocol.FollowupSuggestion
	if err := json.Unmarshal([]byte(s), &items); err == nil && items != nil {
		return items, true
	}
	// `[]` and {"suggestions":[]} both decode to a non-nil empty slice, so
	// reaching here means the shape was something else entirely.
	return nil, false
}

// normalizeFollowupSuggestions turns raw parsed items into a list the server
// accepts: fields trimmed, empty / over-limit items dropped, exact and
// near-duplicates removed (first wins), capped at followupMaxSuggestions. The
// result is never nil so an all-invalid list is reported as [] ("generated,
// nothing suggested") rather than skipped.
func normalizeFollowupSuggestions(items []protocol.FollowupSuggestion) []protocol.FollowupSuggestion {
	out := make([]protocol.FollowupSuggestion, 0, min(len(items), followupMaxSuggestions))
	for _, item := range items {
		if len(out) >= followupMaxSuggestions {
			break
		}
		label := strings.TrimSpace(item.Label)
		prompt := strings.TrimSpace(item.Prompt)
		if label == "" || prompt == "" {
			continue
		}
		if utf8.RuneCountInString(label) > followupLabelMaxRunes || utf8.RuneCountInString(prompt) > followupPromptMaxRunes {
			continue
		}
		if followupNearDuplicate(label, prompt, out) {
			continue
		}
		out = append(out, protocol.FollowupSuggestion{Label: label, Prompt: prompt})
	}
	return out
}

// followupNearDuplicate reports whether (label, prompt) duplicates an item
// already kept. Two items are the same suggestion when their normalized
// labels are equal or their normalized prompts are equal (followupKey:
// lowercase, non-alphanumeric runes dropped, whitespace collapsed), or when
// the bigram-set Jaccard similarity of their labels — or of their prompts —
// reaches followupNearDuplicateThreshold. Bigrams (adjacent rune pairs of
// the key) are used instead of words so CJK text without spaces compares
// too: "Reset the password?" vs "reset the password" is 1.0, "How do I
// reset the password?" vs "… reset the password now?" ≈ 0.90 (dropped),
// vs "How do I change the password?" ≈ 0.63 (kept). Labels are short, so
// the label comparison mostly catches punctuation / case variants.
func followupNearDuplicate(label, prompt string, kept []protocol.FollowupSuggestion) bool {
	labelKey, promptKey := followupKey(label), followupKey(prompt)
	labelGrams, promptGrams := followupBigrams(labelKey), followupBigrams(promptKey)
	for _, k := range kept {
		if labelKey == followupKey(k.Label) || promptKey == followupKey(k.Prompt) {
			return true
		}
		if jaccard(labelGrams, followupBigrams(followupKey(k.Label))) >= followupNearDuplicateThreshold {
			return true
		}
		if jaccard(promptGrams, followupBigrams(followupKey(k.Prompt))) >= followupNearDuplicateThreshold {
			return true
		}
	}
	return false
}

// followupKey lowercases, drops non-alphanumeric runes (keeping letters and
// digits of every script) and collapses whitespace so punctuation and case
// never keep two copies of the same question apart.
func followupKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
		} else {
			space = true
		}
	}
	return b.String()
}

// followupBigrams is the set of adjacent rune pairs of a key. Bigrams are
// used instead of words so CJK text (no spaces) and short questions compare
// meaningfully: "reset the password" vs "change the password" differs in
// one bigram out of many, "reset the password" vs "reset the password from
// the CLI" in a handful.
func followupBigrams(key string) map[string]struct{} {
	runes := []rune(key)
	set := make(map[string]struct{}, len(runes))
	for i := 0; i+1 < len(runes); i++ {
		set[string(runes[i:i+2])] = struct{}{}
	}
	return set
}

// jaccard is |a ∩ b| / |a ∪ b|; an empty side never matches.
func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter, union := 0, len(a)+len(b)
	for t := range a {
		if _, ok := b[t]; ok {
			inter++
			union--
		}
	}
	return float64(inter) / float64(union)
}
