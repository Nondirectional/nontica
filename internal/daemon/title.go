// Conversation titles from the workspace tool model
// (12-11-conversation-title-tool-model, PRD D2/D3).
//
// After the FIRST turn of a conversation completes, the daemon runs one
// isolated, session-free helper call over the user's first message and asks
// the workspace's tool model for a short conversation title. Pi uses the
// existing workspace tool-model selector; Codex uses ExecuteCodexHelper with
// its acknowledged runtime catalog. The server already stored the first-line
// fallback when the message was sent, so every failure here is silent:
// nothing is retried, no task state changes, and the server's conditional
// UPDATE (title_state='pending') is what protects a human rename.
//
// The selector is validated against this runtime's probed model list first
// (D3): a model this machine does not offer is a Warn and a skip, never a
// silent fallback to the turn's own model. Codex additionally requires the
// original runtime's acknowledged catalog. All concurrency / process-tracking
// / shutdown discipline is shared with the follow-up run (helperPiArgs or
// ExecuteCodexHelper, consumeHelperSession, trackTaskProcess key
// "<task>:title").

package daemon

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

const (
	// titleRunTimeout bounds the one-off generation: the model reads one
	// message and answers with one line.
	titleRunTimeout = 45 * time.Second
	// titleReportTimeout bounds the storing POST; it must outlive a cancelled
	// run context (the daemon may be shutting down mid-report).
	titleReportTimeout = 10 * time.Second
	// titleMaxRunes mirrors the server's conversationAutoTitleRunes: a longer
	// report is rejected with 400, so the daemon trims before sending.
	titleMaxRunes = 40
)

// titleInstruction is appended to the selected provider helper's system
// prompt through a 0600 temp file (AppendSystemPrompts), never as argv text.
// It asks for the title only, in the message's language, with no decoration
// and no tools.
const titleInstruction = `[会话标题] 你的任务是根据用户的第一条消息，为这段对话生成一个简短的标题。请遵守：
- 使用这条消息本身的语言（中文消息写中文标题，英文消息写英文标题）。
- 标题不超过 40 个字符，只输出一行纯文本。
- 不要使用引号、书名号、Markdown 标题符号或句末标点，不要解释，不要调用任何工具。
- 只输出标题本身，例如：修复登录页的验证码超时问题。`

// runConversationTitle orchestrates the one-off title generation for the first
// turn of a conversation: validate the tool model, run the isolated provider
// helper once, normalise the output, report it. It never reports task messages
// and never changes the turn's state. ctx should be the daemon lifetime
// context (the per-task context is cancelled when handleTask returns). workDir
// is the directory the turn ran in for the Pi helper path.
func (d *Daemon) runConversationTitle(ctx context.Context, task protocol.ClaimedTask, workDir string, taskLog *slog.Logger) {
	started := time.Now()
	prompt := strings.TrimSpace(task.Prompt)
	if prompt == "" {
		taskLog.Info("title prompt is empty; skipping")
		return
	}
	switch task.ExecutionProvider() {
	case protocol.ProviderCodex:
		d.runCodexConversationTitle(ctx, task, prompt, taskLog, started)
		return
	case protocol.ProviderPi:
	default:
		taskLog.Warn("title helper provider unsupported; skipping", "provider", task.ExecutionProvider())
		return
	}
	available, probed := d.hasModel(task.ToolModel)
	if !probed {
		// "No model list yet" is a timing fact; the conversation is not
		// retried, so keep the wording distinct from an actually missing model.
		taskLog.Warn("model list not probed yet; skipping title generation", "model", task.ToolModel)
		return
	}
	if !available {
		// D3: the configured selector is the only model this run may use.
		taskLog.Warn("tool model unavailable on this runtime; skipping title generation", "model", task.ToolModel)
		return
	}

	instructionPath, err := writeInstructionFile(taskLog, "title-instruction.md", titleInstruction)
	if err != nil {
		taskLog.Warn("write title instruction file failed", "error", err)
		return
	}
	defer cleanupTempPromptDir(taskLog, filepath.Dir(instructionPath))

	runCtx, cancel := context.WithTimeout(ctx, titleRunTimeout)
	defer cancel()
	session, err := d.engines[protocol.ProviderPi].backend.Execute(runCtx, prompt, agent.ExecOptions{
		Cwd:                 workDir,
		Model:               task.ToolModel,
		ThinkingLevel:       "off",
		SessionPath:         "",
		Timeout:             titleRunTimeout,
		AppendSystemPrompts: []string{instructionPath},
		ExtraArgs:           helperPiArgs,
		ExecutablePath:      d.cfg.PiExecutable,
		Logger:              taskLog,
	})
	if err != nil {
		taskLog.Warn("title run failed to start", "error", err)
		return
	}
	d.trackTaskProcess(task.ID+":title", session.Pid)
	defer d.untrackTaskProcess(task.ID + ":title")

	result := consumeHelperSession(runCtx, session)
	if result.Status != agent.StatusCompleted {
		taskLog.Warn("title run did not complete", "status", result.Status, "error", result.Error)
		return
	}
	d.handleConversationTitleOutput(ctx, task.ID, result.Output, taskLog, started)
}

// handleConversationTitleOutput is the shared Pi/Codex title validation and
// best-effort report path. Invalid or empty output keeps the server fallback,
// and a failed report is dropped after one attempt.
func (d *Daemon) handleConversationTitleOutput(
	ctx context.Context,
	taskID string,
	output string,
	taskLog *slog.Logger,
	started time.Time,
) {
	title := normalizeConversationTitle(output)
	if title == "" {
		taskLog.Info("title run produced no usable title; keeping the fallback")
		return
	}

	reportCtx, reportCancel := context.WithTimeout(context.WithoutCancel(ctx), titleReportTimeout)
	defer reportCancel()
	if err := d.client.ReportConversationTitle(reportCtx, taskID, title); err != nil {
		// 404 (old server) / 409 (no longer pending) are dead ends by design.
		taskLog.Warn("report conversation title failed; keeping the fallback", "error", err)
		return
	}
	// Never log the title itself: it repeats the user's first message.
	taskLog.Info("conversation title reported",
		"duration_ms", time.Since(started).Milliseconds(),
		"chars", utf8.RuneCountInString(title),
	)
}

// runCodexConversationTitle forces the workspace Codex tool model validated
// against the original runtime's acknowledged catalog. It never falls back to
// the turn model or a catalog default.
func (d *Daemon) runCodexConversationTitle(
	ctx context.Context,
	task protocol.ClaimedTask,
	prompt string,
	taskLog *slog.Logger,
	started time.Time,
) {
	result, ok := d.runCodexHelper(
		ctx,
		task,
		"title",
		task.ToolModel,
		"title-instruction.md",
		titleInstruction,
		prompt,
		titleRunTimeout,
		taskLog,
	)
	if !ok {
		return
	}
	d.handleConversationTitleOutput(ctx, task.ID, result.Output, taskLog, started)
}

// normalizeConversationTitle turns the model's raw output into the single line
// the server accepts: first line only, Markdown heading / quote / 「标题：」 /
// plain-quote decoration stripped, whitespace collapsed, trailing sentence
// punctuation dropped, capped at titleMaxRunes runes. Empty means "nothing
// usable" and the caller keeps the first-line fallback.
func normalizeConversationTitle(output string) string {
	text := strings.TrimSpace(output)
	if nl := strings.IndexByte(text, '\n'); nl >= 0 {
		text = text[:nl]
	}
	// A fenced first line ("```") carries no title.
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "```"))
	// Markdown heading / blockquote markers.
	for strings.HasPrefix(text, "#") {
		text = strings.TrimSpace(text[1:])
	}
	text = strings.TrimSpace(strings.TrimPrefix(text, ">"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "*"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "-"))
	// Quotation and a leading label may alternate; two passes cover both.
	text = stripTitleDecoration(text)
	text = stripTitleDecoration(text)
	text = strings.Join(strings.Fields(text), " ")
	text = strings.TrimRight(text, "。.！!；;，,")
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > titleMaxRunes {
		text = strings.TrimSpace(string([]rune(text)[:titleMaxRunes]))
	}
	return text
}

// stripTitleDecoration removes surrounding quotes / book marks and one leading
// 「标题：」 label. pi sometimes echoes the requested shape even when told not
// to; the stored title should not carry it.
func stripTitleDecoration(text string) string {
	text = strings.TrimSpace(strings.Trim(text, "`\"'“”‘’《》「」【】"))
	for _, prefix := range []string{"会话标题：", "会话标题:", "标题：", "标题:", "Title:", "title:"} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
			break
		}
	}
	return strings.TrimSpace(text)
}
