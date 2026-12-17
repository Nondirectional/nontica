// Chat follow-up suggestions (12-01-chat-followup-suggestions).
// Adapted from Multica's chat quick actions (https://github.com/multica-ai/multica),
// Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.
//
// Two daemon endpoints bracket the generation run, which is daemon-side and
// session-free (design §1): the server renders the input excerpt (GET
// followup_context), the daemon runs pi once with it, and the daemon reports
// the parsed suggestions back (POST followup_suggestions) for the server to
// validate, store and push to the UI. The server never calls a model.

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Excerpt caps (design §3): the latest turns, each field and the total are
// rune-capped so the generation call stays cheap (R6). The newest turn is
// always included even when it alone exceeds the total.
const (
	followupContextTurns      = 6
	followupContextFieldChars = 6000
	followupContextTotalChars = 12000
)

// Validation limits of a reported suggestion (R3).
const (
	followupMaxItems       = 3
	followupLabelMax       = 40
	followupPromptMax      = 2000
	followupTruncationMark = "…（已截断）"
)

// FollowupContext renders the excerpt for the follow-up run of one completed
// conversation turn: the latest turns of the conversation as plain text,
// chronological, under the caps above. 404 when the task is missing, 409 when
// it is not a conversation turn or not completed (design §3, §10).
func (h *Handler) FollowupContext(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	task, err := h.DB.GetTask(r.Context(), taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if !task.ConversationID.Valid {
		writeError(w, http.StatusConflict, "task is not a conversation turn")
		return
	}
	if task.Status != "completed" {
		writeError(w, http.StatusConflict, "task is not completed")
		return
	}

	turns, err := h.DB.ListConversationTasksTail(r.Context(), db.ListConversationTasksTailParams{
		ConversationID: task.ConversationID,
		ThroughTime:    task.CreatedAt,
		ThroughID:      task.ID,
		Lim:            followupContextTurns,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversation turns")
		return
	}

	// Walk newest → oldest under the caps, then reverse to chronological. A
	// turn that is not completed yet (queued, running, failed) has no
	// assistant reply to render and is not part of the transcript, so it is
	// skipped; the newest row is still always considered.
	blocks := make([]string, 0, len(turns))
	total := 0
	for i := range turns {
		turn := turns[i]
		if turn.Status != "completed" {
			continue
		}
		if len(blocks) > 0 && total >= followupContextTotalChars {
			break
		}
		user := truncateRunes(turn.Prompt, followupContextFieldChars)
		assistant, err := assistantText(r.Context(), h.DB, turn)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list task messages")
			return
		}
		var b strings.Builder
		if user != "" {
			b.WriteString("### 用户\n")
			b.WriteString(user)
			b.WriteString("\n\n")
		}
		if assistant != "" {
			b.WriteString("### 助手\n")
			b.WriteString(assistant)
			b.WriteString("\n\n")
		}
		if b.Len() == 0 {
			continue
		}
		total += utf8.RuneCountInString(user) + utf8.RuneCountInString(assistant)
		blocks = append(blocks, b.String())
	}

	var prompt strings.Builder
	prompt.WriteString("以下是本次对话最近的记录。请基于它为「助手」最后一条回复生成后续提问建议。\n\n")
	for i := len(blocks) - 1; i >= 0; i-- {
		prompt.WriteString(blocks[i])
	}

	writeJSON(w, http.StatusOK, protocol.FollowupContextResponse{
		TaskID:         uuidString(task.ID),
		ConversationID: uuidString(task.ConversationID),
		Prompt:         prompt.String(),
	})
}

// assistantText returns the said text of one turn: its task_message rows of
// type 'text' concatenated in seq order; when there is none, the Output of the
// stored result (a turn that produced no transcript rows, e.g. a report that
// carried only the final output). Empty when both are empty.
func assistantText(ctx context.Context, q *db.Queries, turn db.Task) (string, error) {
	rows, err := q.ListTaskTextMessages(ctx, turn.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, row := range rows {
		if !row.Content.Valid {
			continue
		}
		b.WriteString(row.Content.String)
	}
	text := b.String()
	if text == "" && len(turn.Result) > 0 {
		var result protocol.TaskResult
		if err := json.Unmarshal(turn.Result, &result); err == nil {
			text = result.Output
		}
	}
	return truncateRunes(text, followupContextFieldChars), nil
}

// truncateRunes caps s at max runes and marks the cut.
func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + followupTruncationMark
}

// ReportFollowupSuggestions validates and stores the suggestions generated for
// one completed conversation turn, then pushes them to the task's workspace
// (design §5). Idempotent: a repeat report overwrites (latest wins, D3) and
// broadcasts again. The UPDATE's WHERE clause is the 409 rule — a task that is
// not a conversation turn or not completed matches zero rows.
func (h *Handler) ReportFollowupSuggestions(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req protocol.ReportFollowupSuggestionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	// A missing or null list is a malformed report, not "generated, nothing
	// suggested": that state is the explicit empty array (stored as [] so
	// replay can tell it from NULL = never generated).
	if req.Suggestions == nil {
		writeError(w, http.StatusBadRequest, "suggestions is required")
		return
	}
	if len(req.Suggestions) > followupMaxItems {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("followup_suggestions must hold at most %d items", followupMaxItems))
		return
	}
	items := make([]protocol.FollowupSuggestion, 0, len(req.Suggestions))
	for i, s := range req.Suggestions {
		s.Label = strings.TrimSpace(sanitizeText(s.Label))
		s.Prompt = strings.TrimSpace(sanitizeText(s.Prompt))
		if n := utf8.RuneCountInString(s.Label); n < 1 || n > followupLabelMax {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("followup_suggestions[%d].label must be 1-%d characters", i, followupLabelMax))
			return
		}
		if n := utf8.RuneCountInString(s.Prompt); n < 1 || n > followupPromptMax {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("followup_suggestions[%d].prompt must be 1-%d characters", i, followupPromptMax))
			return
		}
		items = append(items, s)
	}
	// Always an array: [] means "generated, nothing suggested" and is
	// distinguishable from NULL ("never generated") in replay.
	raw, err := json.Marshal(items)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode follow-up suggestions")
		return
	}
	task, err := h.DB.SetTaskFollowupSuggestions(r.Context(), db.SetTaskFollowupSuggestionsParams{
		FollowupSuggestions: raw,
		ID:                  taskID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "task is not a completed conversation turn")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store follow-up suggestions")
		return
	}
	h.notifyFollowupSuggestions(task)
	writeJSON(w, http.StatusOK, protocol.ReportFollowupSuggestionsResponse{Suggestions: items})
}

// notifyFollowupSuggestions pushes the stored suggestions of one turn to its
// workspace, after the storing UPDATE committed. The list is decoded back
// from the stored column so the frame carries exactly what replay will serve.
func (h *Handler) notifyFollowupSuggestions(task db.Task) {
	h.Notifier.NotifyFollowupSuggestions(uuidString(task.WorkspaceID), uuidString(task.ID),
		decodeFollowupSuggestions(task))
}

// decodeFollowupSuggestions reads a task's stored follow-up column for the
// UI frame and the conversation replay: NULL / empty → nil (never generated),
// invalid JSON → nil with a warning rather than a broken frame or a 500.
func decodeFollowupSuggestions(task db.Task) []protocol.FollowupSuggestion {
	if len(task.FollowupSuggestions) == 0 {
		return nil
	}
	var suggestions []protocol.FollowupSuggestion
	if err := json.Unmarshal(task.FollowupSuggestions, &suggestions); err != nil {
		slog.Warn("decode stored follow-up suggestions", "err", err, "task_id", uuidString(task.ID))
		return nil
	}
	return suggestions
}
