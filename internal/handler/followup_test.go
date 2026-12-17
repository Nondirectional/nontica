package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// seedTextMessages inserts the given 'text' rows (seq order = slice order)
// for one turn so the follow-up excerpt has assistant text to render. Unlike
// seedTranscript the contents are real strings (an empty one is stored as
// NULL and skipped when rendering).
func seedTextMessages(t *testing.T, q *db.Queries, taskID string, contents ...string) {
	t.Helper()
	id, err := uuid.Parse(taskID)
	if err != nil {
		t.Fatalf("parse task id: %v", err)
	}
	ids := make([]pgtype.UUID, 0, len(contents))
	types := make([]string, 0, len(contents))
	for range contents {
		ids = append(ids, pgtype.UUID{Bytes: uuid.New(), Valid: true})
		types = append(types, "text")
	}
	if _, err := q.CreateTaskMessages(context.Background(), db.CreateTaskMessagesParams{
		TaskID:   pgtype.UUID{Bytes: id, Valid: true},
		Ids:      ids,
		Seqs:     seqs(len(contents)),
		Types:    types,
		Contents: contents,
	}); err != nil {
		t.Fatalf("insert text messages: %v", err)
	}
}

// completeConversationTurn drives one conversation turn through the daemon
// path: claim, start, report, complete. The 'text' rows are inserted before
// completion so the turn looks like a real finished turn. Returns the task.
func completeConversationTurn(t *testing.T, q *db.Queries, router http.Handler, daemonID string, env testEnv, conv conversationResponse, prompt string, texts ...string) taskResponse {
	t.Helper()
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", fmt.Sprintf(`{"prompt":%q}`, prompt))
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != task.ID {
		t.Fatalf("claim = %+v, want task %s", claimed.Tasks, task.ID)
	}
	startClaimedRun(t, q, task.ID)
	seedTextMessages(t, q, task.ID, texts...)
	rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/complete", `{"output":"done"}`)
	requireStatus(t, rec, http.StatusOK)
	return task
}

// TestFollowupContextRendersExcerpt pins design §3: the excerpt is the latest
// turns of the conversation as plain text, chronological, 用户 then 助手 per
// turn, and only a completed conversation turn qualifies (409 otherwise, 404
// when the task is missing).
func TestFollowupContextRendersExcerpt(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	conv := newConversation(t, router, env, "excerpt")

	first := completeConversationTurn(t, q, router, daemonID, env, conv, "第一问", "第一段回复", "第二段回复")
	second := completeConversationTurn(t, q, router, daemonID, env, conv, "第二问", "第二段回复")

	// A slow title helper may defer the first context request until after a
	// second turn (with suggestions disabled) has already completed.
	late := requestJSON(t, router, http.MethodGet, "/api/daemon/tasks/"+first.ID+"/followup_context", "")
	requireStatus(t, late, http.StatusOK)
	excerpt := decodeBody[protocol.FollowupContextResponse](t, late).Prompt
	if !strings.Contains(excerpt, "第一问") || strings.Contains(excerpt, "第二问") || strings.Count(excerpt, "### 助手") != 1 {
		t.Fatalf("suggestion context included a later turn: %q", excerpt)
	}

	// A queued turn is not eligible.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"第三问"}`)
	requireStatus(t, rec, http.StatusCreated)
	queued := decodeBody[taskResponse](t, rec)

	cases := []struct {
		name string
		id   string
		want int
	}{
		{"unknown id", uuid.NewString(), http.StatusNotFound},
		{"queued turn", queued.ID, http.StatusConflict},
		{"completed turn", second.ID, http.StatusOK},
	}
	for _, tc := range cases {
		res := requestJSON(t, router, http.MethodGet, "/api/daemon/tasks/"+tc.id+"/followup_context", "")
		requireStatus(t, res, tc.want)
		if tc.want != http.StatusOK {
			if !strings.Contains(res.Body.String(), "error") {
				t.Fatalf("%s: body %s lacks error", tc.name, res.Body.String())
			}
			continue
		}
		got := decodeBody[protocol.FollowupContextResponse](t, res)
		if got.TaskID != second.ID || got.ConversationID != conv.ID {
			t.Fatalf("ids = %s / %s, want %s / %s", got.TaskID, got.ConversationID, second.ID, conv.ID)
		}
		p := got.Prompt
		if !strings.HasPrefix(p, "以下是本次对话最近的记录。请基于它为「助手」最后一条回复生成后续提问建议。\n\n") {
			t.Fatalf("prompt lacks the instruction header: %q", p)
		}
		for _, want := range []string{"### 用户\n第一问", "### 助手\n第一段回复第二段回复", "### 用户\n第二问", "### 助手\n第二段回复"} {
			if !strings.Contains(p, want) {
				t.Fatalf("prompt lacks %q: %q", want, p)
			}
		}
		// Chronological: the first turn precedes the second. The queued third
		// turn has no assistant reply yet and is not part of the transcript.
		if i, j := strings.Index(p, "第一问"), strings.Index(p, "第二问"); i < 0 || j < 0 || i > j {
			t.Fatalf("turns not oldest-first: %q", p)
		}
		if strings.Contains(p, "第三问") {
			t.Fatalf("queued turn rendered: %q", p)
		}
	}

	// Fallback (design §3): a turn with no 'text' rows renders result.output
	// as its 助手 block. The queued third turn is completed without rows to
	// pin that; it also proves the tail holds the latest turns oldest-first.
	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != queued.ID {
		t.Fatalf("claim = %+v, want queued task %s", claimed.Tasks, queued.ID)
	}
	startClaimedRun(t, q, queued.ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+queued.ID+"/complete", `{"output":"仅结果"}`)
	requireStatus(t, rec, http.StatusOK)
	rec = requestJSON(t, router, http.MethodGet, "/api/daemon/tasks/"+queued.ID+"/followup_context", "")
	requireStatus(t, rec, http.StatusOK)
	got := decodeBody[protocol.FollowupContextResponse](t, rec)
	if !strings.Contains(got.Prompt, "### 用户\n第三问\n\n### 助手\n仅结果\n") {
		t.Fatalf("fallback to result.output missing: %q", got.Prompt)
	}
	if i, j := strings.Index(got.Prompt, "第二段回复"), strings.Index(got.Prompt, "仅结果"); i < 0 || j < 0 || i > j {
		t.Fatalf("turns not oldest-first after third turn: %q", got.Prompt)
	}
}

// TestReportFollowupSuggestions pins design §5: validation (400), eligibility
// (409), storing + notifying after the write, replay carrying the list, and
// latest-wins on a repeat report.
func TestReportFollowupSuggestions(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	conv := newConversation(t, router, env, "report")
	done := completeConversationTurn(t, q, router, daemonID, env, conv, "你好", "你好！")

	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"排队中"}`)
	requireStatus(t, rec, http.StatusCreated)
	queued := decodeBody[taskResponse](t, rec)

	post := func(id, body string) *httptest.ResponseRecorder {
		return postJSON(t, router, "/api/daemon/tasks/"+id+"/followup_suggestions", body)
	}

	// Validation → 400, nothing stored.
	bad := map[string]string{
		"4 items":      `{"suggestions":[{"label":"a","prompt":"p"},{"label":"b","prompt":"p"},{"label":"c","prompt":"p"},{"label":"d","prompt":"p"}]}`,
		"label 41":     fmt.Sprintf(`{"suggestions":[{"label":%q,"prompt":"p"}]}`, strings.Repeat("长", 41)),
		"empty prompt": `{"suggestions":[{"label":"a","prompt":"   "}]}`,
		// null / missing list ≠ generated-empty ([]): a malformed report must
		// not be stored as "nothing suggested".
		"null list":    `{"suggestions":null}`,
		"missing list": `{}`,
		"prompt 2001":  fmt.Sprintf(`{"suggestions":[{"label":"a","prompt":%q}]}`, strings.Repeat("长", 2001)),
	}
	for name, body := range bad {
		res := post(done.ID, body)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400 — body %s", name, res.Code, res.Body.String())
		}
	}
	if calls := notifier.followupCallsSnapshot(); len(calls) != 0 {
		t.Fatalf("validation failures notified: %+v", calls)
	}

	// Queued turn → 409; unknown id → 409 (zero rows updated).
	if res := post(queued.ID, `{"suggestions":[]}`); res.Code != http.StatusConflict {
		t.Fatalf("queued turn (after generated-empty): status = %d, want 409 — body %s", res.Code, res.Body.String())
	}
	if res := post(uuid.NewString(), `{"suggestions":[]}`); res.Code != http.StatusConflict {
		t.Fatalf("unknown id: status = %d, want 409 — body %s", res.Code, res.Body.String())
	}

	// Queued turn → 409; unknown id → 409 (zero rows updated).
	if res := post(queued.ID, `{"suggestions":[]}`); res.Code != http.StatusConflict {
		t.Fatalf("queued turn (after generated-empty): status = %d, want 409 — body %s", res.Code, res.Body.String())
	}
	if res := post(uuid.NewString(), `{"suggestions":[]}`); res.Code != http.StatusConflict {
		t.Fatalf("unknown id: status = %d, want 409 — body %s", res.Code, res.Body.String())
	}

	// Completed turn → 200 with the trimmed list; the notifier was called
	// after the write with the task's workspace, the task and the list.
	rec = post(done.ID, `{"suggestions":[{"label":"  为什么  ","prompt":" 为什么选这个方案？ "},{"label":"风险","prompt":"有哪些风险？"}]}`)
	requireStatus(t, rec, http.StatusOK)
	got := decodeBody[protocol.ReportFollowupSuggestionsResponse](t, rec)
	want := []protocol.FollowupSuggestion{{Label: "为什么", Prompt: "为什么选这个方案？"}, {Label: "风险", Prompt: "有哪些风险？"}}
	if len(got.Suggestions) != 2 || got.Suggestions[0] != want[0] || got.Suggestions[1] != want[1] {
		t.Fatalf("response = %+v, want %+v", got.Suggestions, want)
	}
	calls := notifier.followupCallsSnapshot()
	if len(calls) != 1 {
		t.Fatalf("notifier calls = %d, want 1", len(calls))
	}
	if calls[0].workspaceID != uuidString(env.WS.ID) || calls[0].taskID != done.ID || len(calls[0].suggestions) != 2 || calls[0].suggestions[0] != want[0] {
		t.Fatalf("notifier call = %+v", calls[0])
	}

	// Replay carries the list for that turn only.
	rec = requestJSON(t, router, http.MethodGet, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", "")
	requireStatus(t, rec, http.StatusOK)
	replay := decodeBody[conversationMessagesResponse](t, rec)
	var found bool
	for _, tm := range replay.Tasks {
		if tm.TaskID != done.ID {
			continue
		}
		found = true
		if len(tm.FollowupSuggestions) != 2 || tm.FollowupSuggestions[1] != want[1] {
			t.Fatalf("replay followup_suggestions = %+v, want %+v", tm.FollowupSuggestions, want)
		}
	}
	if !found {
		t.Fatalf("turn %s missing from replay (%d tasks)", done.ID, len(replay.Tasks))
	}

	// Latest wins: a repeat report overwrites and broadcasts again.
	rec = post(done.ID, `{"suggestions":[{"label":"新","prompt":"新的问题"}]}`)
	requireStatus(t, rec, http.StatusOK)
	calls = notifier.followupCallsSnapshot()
	if len(calls) != 2 || len(calls[1].suggestions) != 1 || calls[1].suggestions[0].Label != "新" {
		t.Fatalf("second notifier call = %+v", calls)
	}
	rec = requestJSON(t, router, http.MethodGet, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", "")
	requireStatus(t, rec, http.StatusOK)
	replay = decodeBody[conversationMessagesResponse](t, rec)
	for _, tm := range replay.Tasks {
		if tm.TaskID == done.ID && (len(tm.FollowupSuggestions) != 1 || tm.FollowupSuggestions[0].Label != "新") {
			t.Fatalf("replay after overwrite = %+v, want one 新", tm.FollowupSuggestions)
		}
	}

	// A failed turn never gets suggestions (R2). The queued turn above is
	// cancelled first (the human path: a queued task cannot be failed) so the
	// conversation is free; then claim-start-fail a new turn.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks/"+queued.ID+"/cancel", `{}`)
	requireStatus(t, rec, http.StatusOK)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"失败轮"}`)
	requireStatus(t, rec, http.StatusCreated)
	failed := decodeBody[taskResponse](t, rec)
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, failed.ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+failed.ID+"/fail", `{"error":"boom","failure_reason":"agent_error"}`)
	requireStatus(t, rec, http.StatusOK)
	if res := post(failed.ID, `{"suggestions":[{"label":"a","prompt":"p"}]}`); res.Code != http.StatusConflict {
		t.Fatalf("failed turn: status = %d, want 409 — body %s", res.Code, res.Body.String())
	}
	if len(notifier.followupCallsSnapshot()) != 2 {
		t.Fatalf("a refused report must not notify: %+v", notifier.followupCallsSnapshot())
	}
}
