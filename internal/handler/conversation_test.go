package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/config"
	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// newConversation posts a conversation bound to env's project (+ optional
// title) and returns the created row.
func newConversation(t *testing.T, router http.Handler, env testEnv, title string) conversationResponse {
	t.Helper()
	rec := postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q,"title":%q}`, uuidString(env.Project.ID), title))
	requireStatus(t, rec, http.StatusCreated)
	return decodeBody[conversationResponse](t, rec)
}

// newProjectlessConversation creates a workspace-level conversation (no
// project_id) in env's workspace.
func newProjectlessConversation(t *testing.T, router http.Handler, env testEnv, title string) conversationResponse {
	t.Helper()
	rec := postJSON(t, router, wsPrefix(env)+"/conversations", fmt.Sprintf(`{"title":%q}`, title))
	requireStatus(t, rec, http.StatusCreated)
	return decodeBody[conversationResponse](t, rec)
}

// finishTurn drives one turn through the states a runtime would: claim
// (dispatched) → start (running) → complete. CompleteTask refuses
// non-running tasks, so a test cannot shortcut the lifecycle.
func finishTurn(t *testing.T, q *db.Queries, router http.Handler, env testEnv, taskID string) {
	t.Helper()
	claimOne(t, router, seededDaemonID(context.Background(), t, q, env.RuntimeID), env.RuntimeID)
	startClaimedRun(t, q, taskID)
	rec := postJSON(t, router, "/api/daemon/tasks/"+taskID+"/complete", `{"output":"ok"}`)
	requireStatus(t, rec, http.StatusOK)
}

// seedTranscript inserts the given message types for a task (seq starts at 1)
// the same way the daemon does.
func seedTranscript(t *testing.T, q *db.Queries, taskID string, types ...string) {
	t.Helper()
	ctx := context.Background()
	id, err := uuid.Parse(taskID)
	if err != nil {
		t.Fatalf("parse task id: %v", err)
	}
	ids := make([]pgtype.UUID, 0, len(types))
	for range types {
		ids = append(ids, pgtype.UUID{Bytes: uuid.New(), Valid: true})
	}
	_, err = q.CreateTaskMessages(ctx, db.CreateTaskMessagesParams{
		TaskID:   pgtype.UUID{Bytes: id, Valid: true},
		Ids:      ids,
		Seqs:     seqs(len(types)),
		Types:    types,
		Contents: make([]string, len(types)),
	})
	if err != nil {
		t.Fatalf("insert messages: %v", err)
	}
}

func seqs(n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = int32(i + 1)
	}
	return out
}

// TestConversationCRUD pins AC2: create fixes project + agent (project default
// → workspace agent), list shows unarchived rows, rename, archive is
// idempotent and hides the row; cross-workspace ids are 404.
func TestConversationCRUD(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	// A missing project_id is a project-less conversation since
	// 11-30-projectless-conversation (covered by TestCreateConversationProjectless);
	// a malformed one is still a 400.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations", `{"title":"no project"}`)
	requireStatus(t, rec, http.StatusCreated)
	if conv := decodeBody[conversationResponse](t, rec); conv.ProjectID != nil {
		t.Fatalf("project-less create must answer project_id null, got %v", conv.ProjectID)
	}
	// Malformed project_id → 400.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations", `{"project_id":"nope"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	// Unknown project → 404; another workspace's project → 404 (no leak).
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q}`, uuid.NewString()))
	requireStatus(t, rec, http.StatusNotFound)
	other := seedEnv(t, q, 4, 4)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q}`, uuidString(other.Project.ID)))
	requireStatus(t, rec, http.StatusNotFound)
	// Agent of another workspace → 400.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(other.Agent.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "agent belongs to another workspace") {
		t.Fatalf("body = %s", body)
	}

	// Happy path without title → auto title on first message.
	conv := newConversation(t, router, env, "")
	if conv.ProjectID == nil || *conv.ProjectID != uuidString(env.Project.ID) || conv.WorkspaceID != uuidString(env.WS.ID) {
		t.Fatalf("ownership = %v/%s", conv.ProjectID, conv.WorkspaceID)
	}
	if conv.Archived {
		t.Fatal("fresh conversation reported archived")
	}
	// Agent priority: the project has no default → workspace agent.
	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	if conv.AgentID != ninoID {
		t.Fatalf("agent = %s, want workspace nino %s", conv.AgentID, ninoID)
	}
	waitFor(func() bool { return len(notifier.conversations) > 0 })
	if got := notifier.conversations[len(notifier.conversations)-1].ID; got != conv.ID {
		t.Fatalf("pushed conversation = %s, want %s", got, conv.ID)
	}

	// List shows it.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations")
	requireStatus(t, rec, http.StatusOK)
	listed := decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec)
	// The project-less row created at the start is listed too; the newest
	// (project-bound) one comes first.
	if len(listed.Conversations) != 2 || listed.Conversations[0].ID != conv.ID || listed.Conversations[1].ProjectID != nil {
		t.Fatalf("listed = %+v", listed.Conversations)
	}
	// Project filter: this project → 1 (the project-less row is excluded by a
	// project filter), other project → 0.
	// Project filter: this project → 1, other project → 0.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations?project_id="+uuidString(env.Project.ID))
	requireStatus(t, rec, http.StatusOK)
	if n := len(decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec).Conversations); n != 1 {
		t.Fatalf("project filter: %d rows, want 1", n)
	}
	rec = getJSON(t, router, wsPrefix(env)+"/conversations?project_id="+uuid.NewString())
	requireStatus(t, rec, http.StatusOK)
	if n := len(decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec).Conversations); n != 0 {
		t.Fatalf("project filter (other): %d rows, want 0", n)
	}

	// Rename: too long → 400; valid → 200 with the new title and a push.
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/conversations/"+conv.ID,
		fmt.Sprintf(`{"title":%q}`, strings.Repeat("长", conversationTitleMax+1)))
	requireStatus(t, rec, http.StatusBadRequest)
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/conversations/"+conv.ID, `{"title":"计划"}`)
	requireStatus(t, rec, http.StatusOK)
	renamed := decodeBody[conversationResponse](t, rec)
	if renamed.Title != "计划" {
		t.Fatalf("title = %q", renamed.Title)
	}
	// GET by id.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusOK)
	if got := decodeBody[conversationResponse](t, rec).Title; got != "计划" {
		t.Fatalf("GET title = %q", got)
	}

	// Archive: no active task → 204, then the row is gone from the list but
	// still readable (archived=true) by id. Second archive → 204 (idempotent).
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	rec = getJSON(t, router, wsPrefix(env)+"/conversations")
	requireStatus(t, rec, http.StatusOK)
	if n := len(decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec).Conversations); n != 1 { // the project-less row from the start stays
		t.Fatalf("archived row still listed: %d (want 1 = the project-less one)", n)
	}
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusOK)
	if !decodeBody[conversationResponse](t, rec).Archived {
		t.Fatal("archived conversation read as active")
	}
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusNoContent)

	// Cross-workspace read → 404.
	rec = getJSON(t, router, wsPrefix(other)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusNotFound)
}

// TestSendMessage pins AC3/AC4: one message = one task (source api, agent and
// cwd fixed by the conversation, conversation_id set, title auto-derived),
// pushed as ui:task + ui:conversation; a second message while the first task
// is active is 409 busy; after the task completes the next one goes through.
func TestSendMessage(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	conv := newConversation(t, router, env, "")

	// Empty prompt → 400.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"  "}`)
	requireStatus(t, rec, http.StatusBadRequest)
	// Unknown conversation → 404.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+uuid.NewString()+"/messages", `{"prompt":"hi"}`)
	requireStatus(t, rec, http.StatusNotFound)

	// First message.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages",
		`{"prompt":"你好\n第二行","model":"gpt-5","thinking_level":"high"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	if task.ConversationID == nil || *task.ConversationID != conv.ID {
		t.Fatalf("conversation_id = %v", task.ConversationID)
	}
	if task.ProjectID == nil || *task.ProjectID != uuidString(env.Project.ID) || task.WorkspaceID != uuidString(env.WS.ID) {
		t.Fatalf("ownership = %v/%s", task.ProjectID, task.WorkspaceID)
	}
	if task.Cwd != env.Project.RootPath {
		t.Fatalf("cwd = %q, want %q", task.Cwd, env.Project.RootPath)
	}
	if task.AgentID != conv.AgentID || task.Source != "api" {
		t.Fatalf("agent/source = %s/%s", task.AgentID, task.Source)
	}
	// Auto title = first line of the first message.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusOK)
	if got := decodeBody[conversationResponse](t, rec).Title; got != "你好" {
		t.Fatalf("auto title = %q", got)
	}
	// Pushes: one ui:task carrying the turn, one ui:conversation with the title.
	waitFor(func() bool { return notifier.taskCalls() > 0 })
	last := notifier.tasks[len(notifier.tasks)-1]
	if last.ID != task.ID || last.ConversationID == nil || *last.ConversationID != conv.ID {
		t.Fatalf("pushed task = %+v", last)
	}
	if got := notifier.conversations[len(notifier.conversations)-1].Title; got != "你好" {
		t.Fatalf("pushed conversation title = %q", got)
	}

	// Second message while the turn is queued → 409 busy.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"再来"}`)
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "conversation is busy") {
		t.Fatalf("body = %s", body)
	}
	// Archiving while busy is refused too.
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusConflict)

	// Complete the turn (daemon endpoints) → the conversation is free again.
	finishTurn(t, q, router, env, task.ID)
	// ui:conversation is re-pushed so the sidebar re-sorts by last activity.
	before := len(notifier.conversations)
	waitFor(func() bool { return len(notifier.conversations) > before })
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"再来"}`)
	requireStatus(t, rec, http.StatusCreated)
	second := decodeBody[taskResponse](t, rec)
	if second.ConversationID == nil || *second.ConversationID != conv.ID {
		t.Fatalf("second turn conversation_id = %v", second.ConversationID)
	}
	// The title stays the user-visible first message (not re-derived).
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusOK)
	if got := decodeBody[conversationResponse](t, rec).Title; got != "你好" {
		t.Fatalf("title re-derived: %q", got)
	}
	_ = h
}

// TestSendMessageConcurrent pins the serialization behind the busy guard:
// N sends racing on the same conversation must yield exactly one task. The
// guard is GetConversationForUpdate (FOR UPDATE) before ConversationHasActiveTask,
// so the losers block on the row lock and then see the winner's task.
func TestSendMessageConcurrent(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 8, 8)
	conv := newConversation(t, router, env, "")

	const senders = 6
	type result struct {
		status int
		body   string
	}
	results := make(chan result, senders)
	start := make(chan struct{})
	for i := 0; i < senders; i++ {
		go func(i int) {
			<-start
			rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages",
				fmt.Sprintf(`{"prompt":"racer %d"}`, i))
			results <- result{rec.Code, rec.Body.String()}
		}(i)
	}
	close(start)
	created, busy, other := 0, 0, 0
	for i := 0; i < senders; i++ {
		r := <-results
		switch {
		case r.status == http.StatusCreated:
			created++
		case r.status == http.StatusConflict && strings.Contains(r.body, "conversation is busy"):
			busy++
		default:
			other++
			t.Errorf("unexpected response %d: %s", r.status, r.body)
		}
	}
	if created != 1 || busy != senders-1 || other != 0 {
		t.Fatalf("created=%d busy=%d other=%d (want 1/%d/0)", created, busy, other, senders-1)
	}
	// Exactly one task row carries the conversation id.
	rows, err := q.ListConversationTasks(context.Background(), parseUUIDMust(t, conv.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("tasks with conversation_id = %d, want 1", len(rows))
	}
}

func parseUUIDMust(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	id, err := parseUUID(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return id
}

// TestConversationMessagesReplay pins AC5 (tail-first replay): tasks stay in
// creation order (old→new on the wire) and messages in seq order, the
// DEFAULT window carries the latest rows (the newest turn is never the part
// that gets cut), truncation points older-wards (next_after = earliest
// delivered row), and after=next_after resumes strictly older-wards until
// truncated=false. Cursor/404/400/empty-conversation edges keep their shapes.
func TestConversationMessagesReplay(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	conv := newConversation(t, router, env, "")

	send := func(prompt string) taskResponse {
		t.Helper()
		rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages",
			fmt.Sprintf(`{"prompt":%q}`, prompt))
		requireStatus(t, rec, http.StatusCreated)
		task := decodeBody[taskResponse](t, rec)
		// Finish immediately so the next send is not blocked by the busy guard.
		finishTurn(t, q, router, env, task.ID)
		return task
	}
	first := send("一")
	second := send("二")
	seedTranscript(t, q, first.ID, "user", "assistant", "tool_use")
	seedTranscript(t, q, second.ID, "user", "assistant")

	// Full replay.
	rec := getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
	requireStatus(t, rec, http.StatusOK)
	out := decodeBody[conversationMessagesResponse](t, rec)
	if out.ConversationID != conv.ID || len(out.Tasks) != 2 || out.Truncated {
		t.Fatalf("replay = %+v", out)
	}
	if out.Tasks[0].TaskID != first.ID || out.Tasks[1].TaskID != second.ID {
		t.Fatalf("task order = %s, %s", out.Tasks[0].TaskID, out.Tasks[1].TaskID)
	}
	if len(out.Tasks[0].Messages) != 3 || out.Tasks[0].Messages[2].Seq != 3 || out.Tasks[0].Messages[0].Type != "user" {
		t.Fatalf("first task messages = %+v", out.Tasks[0].Messages)
	}
	if len(out.Tasks[1].Messages) != 2 {
		t.Fatalf("second task messages = %+v", out.Tasks[1].Messages)
	}

	// Cursor semantics flipped: after names the EARLIEST row already
	// delivered and the next page goes strictly older.
	// Cursor at the newest row (second:2) → the second task's seq<2 rows +
	// the older first task in full; wire order stays old→new.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+second.ID+":2")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if out.Truncated || len(out.Tasks) != 2 || out.Tasks[0].TaskID != first.ID || out.Tasks[1].TaskID != second.ID {
		t.Fatalf("cursor replay = %+v", out)
	}
	if len(out.Tasks[0].Messages) != 3 || len(out.Tasks[1].Messages) != 1 || out.Tasks[1].Messages[0].Seq != 1 {
		t.Fatalf("cursor rows = %+v / %+v", out.Tasks[0].Messages, out.Tasks[1].Messages)
	}
	// Cursor inside the second task at seq 1 → only the first task with
	// rows. The second task itself is NOT replayed here: the cursor sits on
	// its own row, and a task with no rows older than the cursor must not be
	// re-emitted as an empty turn (it would duplicate the page before).
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+second.ID+":1")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if out.Truncated || len(out.Tasks) != 1 || out.Tasks[0].TaskID != first.ID || len(out.Tasks[0].Messages) != 3 {
		t.Fatalf("end-of-task cursor = %+v", out.Tasks)
	}
	// Cursor inside the FIRST task (the oldest one) at seq 3 → only its own
	// seq<3 rows; there is no older task.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+first.ID+":3")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if out.Truncated || len(out.Tasks) != 1 || out.Tasks[0].TaskID != first.ID ||
		len(out.Tasks[0].Messages) != 2 || out.Tasks[0].Messages[0].Seq != 1 || out.Tasks[0].Messages[1].Seq != 2 {
		t.Fatalf("oldest-task cursor = %+v", out.Tasks)
	}
	// Cursor at the very oldest row → nothing older is left.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+first.ID+":1")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if out.Truncated || len(out.Tasks) != 0 || out.NextAfter != "" {
		t.Fatalf("oldest-row cursor = %+v", out)
	}
	// Malformed cursor → 400.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after=garbage")
	requireStatus(t, rec, http.StatusBadRequest)
	// Unknown conversation → 404.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+uuid.NewString()+"/messages")
	requireStatus(t, rec, http.StatusNotFound)

	// Empty conversation → 200, no tasks, not truncated.
	empty := newConversation(t, router, env, "empty")
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+empty.ID+"/messages")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if out.Truncated || out.NextAfter != "" || len(out.Tasks) != 0 || out.ConversationID != empty.ID {
		t.Fatalf("empty replay = %+v", out)
	}

	// A turn that failed before its first transcript row (the daemon's
	// os.Stat on project.root_path fails before pi starts, so there is no
	// user row either) must still be in the replay, with its prompt and
	// error — the conversation view has nothing else to show for it. It was
	// skipped until 12-01, which made a failed send vanish and the view
	// fall back to「发一条消息开始对话」. Send it raw (no finishTurn) so it
	// stays queued for the claim below.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"会失败的一轮"}`)
	requireStatus(t, rec, http.StatusCreated)
	failed := decodeBody[taskResponse](t, rec)
	// The real daemon fails this case after StartTask (os.Stat runs before pi
	// launches), so mirror that: claim → start → fail with no transcript row.
	claimed := claimOne(t, router, seededDaemonID(context.Background(), t, q, env.RuntimeID), env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != failed.ID {
		t.Fatalf("claim picked %+v, want the queued turn %s", claimed.Tasks, failed.ID)
	}
	startClaimedRun(t, q, failed.ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+failed.ID+"/fail",
		`{"failure_reason":"agent_error","error":"project root_path does not exist on this runtime: /tmp/nontica-e2e-cwd"}`)
	requireStatus(t, rec, http.StatusOK)
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	// The response is oldest-first (the DESC-filled buffer is reversed), so
	// the failed turn is the LAST entry, with no rows after the older turns.
	if out.Truncated || len(out.Tasks) != 3 || out.Tasks[2].TaskID != failed.ID || out.Tasks[2].Status != "failed" {
		t.Fatalf("replay after failed turn = %+v", out)
	}
	if len(out.Tasks[2].Messages) != 0 || out.Tasks[2].Prompt != "会失败的一轮" {
		t.Fatalf("failed turn must carry prompt and no rows: %+v", out.Tasks[2])
	}
	if out.Tasks[2].FailureReason != "agent_error" || !strings.Contains(out.Tasks[2].Error, "root_path does not exist") {
		t.Fatalf("failed turn must carry failure_reason and error: %+v", out.Tasks[2])
	}
	// Older turns still lead with their transcript and a prompt of their own.
	if out.Tasks[0].TaskID != first.ID || len(out.Tasks[0].Messages) != 3 || out.Tasks[0].Prompt != "一" {
		t.Fatalf("older turns before failed one = %+v", out.Tasks[0])
	}

	// Truncation: the limit is a package variable; shrink it for these checks.
	t.Run("truncated", func(t *testing.T) {
		restore := conversationReplayLimit
		conversationReplayLimit = 2
		t.Cleanup(func() { conversationReplayLimit = restore })
		// Default request fills the window from the LATEST turn: the whole
		// second task (2 rows), the first task is cut entirely. The newest
		// turn being inside the window is the whole point of the fix. The
		// row-less failed turn rides along above the window (oldest-first
		// output puts it last) and costs nothing against the cap.
		rec := getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[conversationMessagesResponse](t, rec)
		if !out.Truncated || out.NextAfter != second.ID+":1" || len(out.Tasks) != 2 || out.Tasks[0].TaskID != second.ID || out.Tasks[1].TaskID != failed.ID {
			t.Fatalf("truncated replay = %+v", out)
		}
		if msgs := out.Tasks[0].Messages; len(msgs) != 2 || msgs[0].Seq != 1 || msgs[1].Seq != 2 {
			t.Fatalf("tail window = %+v", msgs)
		}
		// Continue older-wards in a loop exactly like the clients do: every
		// page carries at most limit rows, the walk ends with truncated=false,
		// and the concatenated pages hold every row old→new exactly once.
		var pages []conversationTaskMessages
		after := ""
		for {
			rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages"+map[bool]string{true: "?after=" + after, false: ""}[after != ""])
			requireStatus(t, rec, http.StatusOK)
			out = decodeBody[conversationMessagesResponse](t, rec)
			pages = append(pages, out.Tasks...)
			if !out.Truncated {
				if out.NextAfter != "" {
					t.Fatalf("final page still carries next_after: %+v", out)
				}
				break
			}
			if out.NextAfter == "" {
				t.Fatalf("truncated without cursor: %+v", out)
			}
			after = out.NextAfter
		}
		// limit 2, 5 rows → exactly 3 row pages (2+2+1). The middle page proves a
		// task can be split across pages at its own boundary: the walk returns
		// the older task's newest rows first, then its oldest row. The row-less
		// failed turn shows up in the first page only (later pages start below
		// it), so the first page holds [second, failed] and the 4th entry
		// overall is the row-less turn.
		if len(pages) != 4 {
			t.Fatalf("continued pages = %d, want 4 (3 row pages + the row-less turn)", len(pages))
		}
		if pages[1].TaskID != failed.ID || len(pages[1].Messages) != 0 {
			t.Fatalf("tail page carries the row-less failed turn = %+v", pages[1])
		}
		if pages[0].TaskID != second.ID || len(pages[0].Messages) != 2 {
			t.Fatalf("tail page = %+v", pages[0])
		}
		if pages[2].TaskID != first.ID || len(pages[2].Messages) != 2 ||
			pages[2].Messages[0].Seq != 2 || pages[2].Messages[1].Seq != 3 {
			t.Fatalf("middle page = %+v", pages[2])
		}
		if pages[3].TaskID != first.ID || len(pages[3].Messages) != 1 || pages[3].Messages[0].Seq != 1 {
			t.Fatalf("oldest page = %+v", pages[3])
		}
	})

	t.Run("full-size window", func(t *testing.T) {
		// The real limit: seed >5000 rows in ONE turn of its own conversation
		// and confirm the default request answers with exactly the last 5000
		// (the window spans this turn's seq 1..5000), truncated=true, cursor
		// at seq 1; the continuation brings the remaining rows and
		// truncated=false. Proves the cap math and cursor at production
		// scale, not only at the shrunken limit. (Own conversation: any other
		// turn in it would join the same window above this turn's rows.)
		big := newConversation(t, router, env, "big")
		rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+big.ID+"/messages", `{"prompt":"大会话"}`)
		requireStatus(t, rec, http.StatusCreated)
		bigTurn := decodeBody[taskResponse](t, rec)
		finishTurn(t, q, router, env, bigTurn.ID)
		ctx := context.Background()
		id, err := uuid.Parse(bigTurn.ID)
		if err != nil {
			t.Fatalf("parse task id: %v", err)
		}
		total := conversationReplayLimit + 20
		ids := make([]pgtype.UUID, total)
		for i := range ids {
			ids[i] = pgtype.UUID{Bytes: uuid.New(), Valid: true}
		}
		bigSeqs := make([]int32, total)
		for i := range bigSeqs {
			bigSeqs[i] = int32(i + 1)
		}
		contents := make([]string, total)
		types := make([]string, total)
		for i := range types {
			types[i] = "text"
		}
		if _, err := q.CreateTaskMessages(ctx, db.CreateTaskMessagesParams{
			TaskID:   pgtype.UUID{Bytes: id, Valid: true},
			Ids:      ids,
			Seqs:     bigSeqs,
			Types:    types,
			Contents: contents,
		}); err != nil {
			t.Fatalf("seed big transcript: %v", err)
		}

		rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+big.ID+"/messages")
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[conversationMessagesResponse](t, rec)
		if !out.Truncated || out.NextAfter != bigTurn.ID+":21" || len(out.Tasks) != 1 || len(out.Tasks[0].Messages) != conversationReplayLimit {
			t.Fatalf("full-size tail = truncated %v next %q tasks %d rows %d", out.Truncated, out.NextAfter, len(out.Tasks), len(out.Tasks[0].Messages))
		}
		// Wire order within the task stays seq ascending: the window holds the
		// LAST 5000 rows of this turn, i.e. seq 21..5020, cursor at its top.
		if out.Tasks[0].Messages[0].Seq != 21 || out.Tasks[0].Messages[conversationReplayLimit-1].Seq != int32(total) {
			t.Fatalf("window edges = %d..%d", out.Tasks[0].Messages[0].Seq, out.Tasks[0].Messages[conversationReplayLimit-1].Seq)
		}
		rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+big.ID+"/messages?after="+out.NextAfter)
		requireStatus(t, rec, http.StatusOK)
		out = decodeBody[conversationMessagesResponse](t, rec)
		if out.Truncated || out.NextAfter != "" || len(out.Tasks) != 1 || len(out.Tasks[0].Messages) != total-conversationReplayLimit {
			t.Fatalf("full-size continuation = truncated %v rows %d", out.Truncated, len(out.Tasks[0].Messages))
		}
	})

	t.Run("truncated exact fit", func(t *testing.T) {
		// 5 total rows, limit 5: the window holds everything and the
		// overfetch-one probe (6th row request) comes back empty — no
		// off-by-one truncation at the exact boundary.
		restore := conversationReplayLimit
		conversationReplayLimit = 5
		t.Cleanup(func() { conversationReplayLimit = restore })
		rec := getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[conversationMessagesResponse](t, rec)
		if out.Truncated || out.NextAfter != "" || len(out.Tasks) != 3 ||
			len(out.Tasks[0].Messages) != 3 || len(out.Tasks[1].Messages) != 2 || len(out.Tasks[2].Messages) != 0 {
			t.Fatalf("exact-fit replay = %+v", out)
		}
	})

	t.Run("truncated single task", func(t *testing.T) {
		// One turn with 5 rows, limit 4: the window is seq 2..5 (the newest
		// rows), next_after points at the earliest DELIVERED row (seq 2); the
		// continuation returns only seq 1 and truncated=false.
		only := newConversation(t, router, env, "single")
		rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+only.ID+"/messages", `{"prompt":"独轮"}`)
		requireStatus(t, rec, http.StatusCreated)
		turn := decodeBody[taskResponse](t, rec)
		finishTurn(t, q, router, env, turn.ID)
		seedTranscript(t, q, turn.ID, "a", "b", "c", "d", "e")

		restore := conversationReplayLimit
		conversationReplayLimit = 4
		t.Cleanup(func() { conversationReplayLimit = restore })
		rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+only.ID+"/messages")
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[conversationMessagesResponse](t, rec)
		if !out.Truncated || out.NextAfter != turn.ID+":2" || len(out.Tasks) != 1 || len(out.Tasks[0].Messages) != 4 {
			t.Fatalf("single-task truncation = %+v", out)
		}
		for i, m := range out.Tasks[0].Messages {
			if m.Seq != int32(i+2) {
				t.Fatalf("tail window seq[%d] = %d, want %d", i, m.Seq, i+2)
			}
		}
		rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+only.ID+"/messages?after="+out.NextAfter)
		requireStatus(t, rec, http.StatusOK)
		out = decodeBody[conversationMessagesResponse](t, rec)
		if out.Truncated || out.NextAfter != "" || len(out.Tasks) != 1 || len(out.Tasks[0].Messages) != 1 || out.Tasks[0].Messages[0].Seq != 1 {
			t.Fatalf("single-task continuation = %+v", out)
		}
	})
}

// TestConversationIsolation pins AC7: the conversation's task is hidden from
// GET /tasks and the snapshot task list unless include_conversations is set; an agent
// with unarchived conversations cannot be deleted; a conversation of another
// workspace is unreachable through its routes.
func TestConversationIsolation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	// A deletable (non-system) agent owns the conversation so the delete guard
	// below is exercised on the real path.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"x"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)

	// Hidden from the task list…
	rec = getJSON(t, router, wsPrefix(env)+"/tasks")
	requireStatus(t, rec, http.StatusOK)
	listed := decodeBody[struct {
		Tasks []taskResponse `json:"tasks"`
	}](t, rec)
	if len(listed.Tasks) != 0 {
		t.Fatalf("conversation turn visible in task list: %+v", listed.Tasks)
	}
	// …but included with the flag.
	rec = getJSON(t, router, wsPrefix(env)+"/tasks?include_conversations=1")
	requireStatus(t, rec, http.StatusOK)
	listed = decodeBody[struct {
		Tasks []taskResponse `json:"tasks"`
	}](t, rec)
	if len(listed.Tasks) != 1 || listed.Tasks[0].ID != task.ID {
		t.Fatalf("include_conversations list = %+v", listed.Tasks)
	}
	// Only the reconnect channel carries active turns.
	h := &Handler{DB: db.New(pool), Cfg: config.Config{RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}}
	snap, err := h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var frame struct {
		Payload protocol.UISnapshotPayload `json:"payload"`
	}
	if err := json.Unmarshal(snap, &frame); err != nil {
		t.Fatal(err)
	}
	if len(frame.Payload.Tasks) != 0 || len(frame.Payload.ActiveTurns) != 1 ||
		!strings.Contains(string(frame.Payload.ActiveTurns[0]), task.ID) {
		t.Fatalf("conversation turn leaked into the task list or missing from active_turns: %s", snap)
	}

	// DeleteAgent guard: unarchived conversation → 409.
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/"+conv.AgentID, "")
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "archive them first") {
		t.Fatalf("body = %s", body)
	}
	// Still busy: archive refused.
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusConflict)

	// Terminal turn → the conversation can be archived; once archived the
	// agent guard no longer blocks the delete.
	finishTurn(t, q, router, env, task.ID)
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/"+conv.AgentID, "")
	requireStatus(t, rec, http.StatusNoContent)
}

// TestClaimCarriesConversationID pins the daemon side of AC4: a claimed
// conversation turn carries conversation_id so the daemon can pick the
// conversation-level session path.
func TestClaimCarriesConversationID(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	// Bind the conversation to env.Agent, which is bound to the seeded
	// runtime, so the claim is eligible without waiting for heartbeats.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"x"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)

	claimed := claimOne(t, router, seededDaemonID(context.Background(), t, q, env.RuntimeID), env.RuntimeID)

	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != task.ID || claimed.Tasks[0].ConversationID != conv.ID {
		t.Fatalf("claimed = %+v", claimed.Tasks)
	}
	// buildClaimedTasks alone is deterministic: empty for a plain task.
	plain, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID: env.Agent.ID, Source: "api", Prompt: "p", Cwd: env.Project.RootPath,
		ProjectID: env.Project.ID, WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create plain task: %v", err)
	}
	h := &Handler{DB: db.New(pool)}
	got, err := h.buildClaimedTasks(context.Background(), []db.Task{plain})
	if err != nil {
		t.Fatalf("buildClaimedTasks: %v", err)
	}
	if got[0].ConversationID != "" {
		t.Fatalf("plain task conversation_id = %q", got[0].ConversationID)
	}
}

// TestClaimCarriesAgentFollowupSuggestions pins R1d: the claimed turn
// carries the agent's switch as read at claim time. The agent starts with
// the default (off), a PATCH flips it on, and the next claimed turn says so.
func TestClaimCarriesAgentFollowupSuggestions(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	rec := postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)

	// Switch off (the column default): the claim carries false. The turn is
	// then driven to completion so the conversation's one-active-task guard
	// lets the second message through.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"first"}`)
	requireStatus(t, rec, http.StatusCreated)
	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 {
		t.Fatalf("first claim returned %d tasks, want 1", len(claimed.Tasks))
	}
	if claimed.Tasks[0].AgentFollowupSuggestions {
		t.Fatal("claimed turn has agent_followup_suggestions = true, want false before the switch is on")
	}
	startClaimedRun(t, q, claimed.Tasks[0].ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+claimed.Tasks[0].ID+"/complete", `{"output":"ok"}`)
	requireStatus(t, rec, http.StatusOK)

	// Turn the switch on through the human API, then send the next turn.
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/agents/"+uuidString(env.Agent.ID), `{"followup_suggestions":true}`)
	requireStatus(t, rec, http.StatusOK)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"second"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)

	claimed = claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != task.ID {
		t.Fatalf("second claim = %+v, want task %s", claimed.Tasks, task.ID)
	}
	if !claimed.Tasks[0].AgentFollowupSuggestions {
		t.Fatal("claimed turn has agent_followup_suggestions = false, want true after the PATCH")
	}
}

// TestProjectlessTriggerSemantics pins the 010 trigger contract: a
// project-less conversation may only take project-less tasks, a project-bound
// conversation only tasks of its own project, and the mixed pairs are
// rejected by the DB itself.
func TestProjectlessTriggerSemantics(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()

	convNone, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: env.WS.ID,
		AgentID:     env.Agent.ID,
		Title:       "project-less",
	})
	if err != nil {
		t.Fatalf("create project-less conversation: %v", err)
	}
	convProj, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: env.WS.ID,
		ProjectID:   env.Project.ID,
		AgentID:     env.Agent.ID,
		Title:       "project-bound",
	})
	if err != nil {
		t.Fatalf("create project-bound conversation: %v", err)
	}

	task := func(projectID pgtype.UUID, conversationID pgtype.UUID) error {
		_, err := q.CreateTask(ctx, db.CreateTaskParams{
			AgentID:        env.Agent.ID,
			Source:         "api",
			Prompt:         "trigger probe",
			Cwd:            "/tmp/nontica-trigger-probe",
			ProjectID:      projectID,
			WorkspaceID:    env.WS.ID,
			ConversationID: conversationID,
		})
		return err
	}

	// (a) both NULL, (b) both set to the same project: pass.
	if err := task(pgtype.UUID{}, convNone.ID); err != nil {
		t.Fatalf("project-less task in project-less conversation should pass: %v", err)
	}
	if err := task(env.Project.ID, convProj.ID); err != nil {
		t.Fatalf("project task in its own conversation should pass: %v", err)
	}
	// (c) mixed pairs: rejected by assert_task_conversation_project.
	for name, pair := range map[string][2]pgtype.UUID{
		"project-less task in project-bound conversation": {pgtype.UUID{}, convProj.ID},
		"project task in project-less conversation":       {env.Project.ID, convNone.ID},
	} {
		err := task(pair[0], pair[1])
		if err == nil || !strings.Contains(err.Error(), "task conversation_id does not belong to task project_id") {
			t.Fatalf("%s: expected trigger error, got %v", name, err)
		}
	}
}

// TestCreateConversationProjectless pins AC2/R3: without project_id the
// conversation is created in the workspace (project_id null), the agent is
// the workspace agent (the project-default level is skipped), and the
// malformed / unknown / foreign project ids keep their 400 / 404 / 404.
func TestCreateConversationProjectless(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	for name, body := range map[string]string{
		"absent": `{"title":"workspace chat"}`,
		"null":   `{"project_id":null,"title":"workspace chat"}`,
		"empty":  `{"project_id":"","title":"workspace chat"}`,
	} {
		rec := postJSON(t, router, wsPrefix(env)+"/conversations", body)
		requireStatus(t, rec, http.StatusCreated)
		conv := decodeBody[conversationResponse](t, rec)
		if conv.ProjectID != nil || conv.WorkspaceID != uuidString(env.WS.ID) || conv.Title != "workspace chat" {
			t.Fatalf("%s: conv = %+v", name, conv)
		}
		if conv.AgentID == "" {
			t.Fatalf("%s: agent_id empty", name)
		}
	}
	// Every spelling resolved the same agent: the workspace agent (lazily
	// created), because there is no project to carry a default.
	nino, err := q.GetAgentBySystemKey(context.Background(), db.GetAgentBySystemKeyParams{
		WorkspaceID: env.WS.ID,
		SystemKey:   pgtype.Text{String: NinoSystemKey, Valid: true},
	})
	if err != nil {
		t.Fatalf("nino: %v", err)
	}
	rec := getJSON(t, router, wsPrefix(env)+"/conversations")
	requireStatus(t, rec, http.StatusOK)
	listed := decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec).Conversations
	if len(listed) != 3 {
		t.Fatalf("listed %d, want 3", len(listed))
	}
	for _, c := range listed {
		if c.ProjectID != nil || c.AgentID != uuidString(nino.ID) {
			t.Fatalf("listed conv = %+v, want project-less with nino %s", c, uuidString(nino.ID))
		}
	}
	// A project filter never matches a project-less conversation.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations?project_id="+uuidString(env.Project.ID))
	requireStatus(t, rec, http.StatusOK)
	if n := len(decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec).Conversations); n != 0 {
		t.Fatalf("project filter listed %d project-less rows", n)
	}
	// Malformed project_id → 400; unknown → 404 (unchanged).
	rec = postJSON(t, router, wsPrefix(env)+"/conversations", `{"project_id":"nope"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"project_id":%q}`, uuid.NewString()))
	requireStatus(t, rec, http.StatusNotFound)
}

// mustWorkspaceCwd derives the expected workspace cwd for tests, failing
// fast when the workspaces root itself cannot be derived.
func mustWorkspaceCwd(t *testing.T, id pgtype.UUID) string {
	t.Helper()
	cwd, err := workspaceCwd(id)
	if err != nil {
		t.Fatalf("workspaceCwd: %v", err)
	}
	return cwd
}

// TestWorkspaceCwdNoHome pins the no-home behavior: without HOME and without
// NONTICA_WORKSPACES_ROOT the derivation fails (ErrNoHomeDir) instead of
// silently returning a relative path the daemon would reject; the override
// env still wins when set.
func TestWorkspaceCwdNoHome(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USER", "") // os.UserHomeDir on darwin consults USER too
	t.Setenv(workspacesRootEnv, "")

	if _, err := workspaceCwd(pgtype.UUID{}); !errors.Is(err, ErrNoHomeDir) {
		t.Fatalf("err = %v, want ErrNoHomeDir", err)
	}

	t.Setenv(workspacesRootEnv, "/srv/nontica/ws")
	id := parseUUIDMust(t, "00000000-0000-0000-0000-000000000001")
	cwd, err := workspaceCwd(id)
	if err != nil {
		t.Fatalf("workspaceCwd with override: %v", err)
	}
	if want := "/srv/nontica/ws/00000000-0000-0000-0000-000000000001"; cwd != want {
		t.Fatalf("cwd = %q, want %q", cwd, want)
	}
}

// TestSendMessageProjectlessNoHome pins the 503: a project-less turn must not
// be queued with a cwd that exists nowhere when the server cannot derive the
// workspaces root (no HOME, no NONTICA_WORKSPACES_ROOT). The conversation
// itself stays usable once an override is configured.
func TestSendMessageProjectlessNoHome(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	conv := newProjectlessConversation(t, router, env, "no project")

	t.Setenv("HOME", "")
	t.Setenv("USER", "")
	t.Setenv(workspacesRootEnv, "")

	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusServiceUnavailable)

	// No task row was created for the rejected turn.
	tasks, err := q.ListTasks(context.Background(), db.ListTasksParams{
		WorkspaceID:       env.WS.ID,
		HideConversations: pgtype.Bool{Valid: false},
	})
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	for _, task := range tasks {
		if uuidString(task.ConversationID) == conv.ID {
			t.Fatalf("task %s was created for the rejected turn", task.ID)
		}
	}
}

// TestSendMessageProjectlessCwd pins AC3: a turn of a project-less
// conversation is a task with project_id NULL whose cwd is the workspace
// directory the server derives — not a project root.
func TestSendMessageProjectlessCwd(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	rec := postJSON(t, router, wsPrefix(env)+"/conversations", `{"title":"no project"}`)
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)

	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	if task.ProjectID != nil {
		t.Fatalf("task project_id = %v, want null", task.ProjectID)
	}
	wantCwd := mustWorkspaceCwd(t, env.WS.ID)
	if task.Cwd != wantCwd {
		t.Fatalf("task cwd = %q, want workspace dir %q", task.Cwd, wantCwd)
	}
	row, err := q.GetTask(context.Background(), parseUUIDMust(t, task.ID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if row.ProjectID.Valid || row.Cwd != wantCwd {
		t.Fatalf("row = project %v cwd %q", row.ProjectID, row.Cwd)
	}
}

// TestClaimProjectlessTurnCarriesCwdOnly pins §2.6 of the design: a turn
// without a project is claimed with the cwd the server derived (the
// workspace directory) and with no project instruction / context files — the
// daemon must never be handed a half-filled project for such a task.
func TestClaimProjectlessTurnCarriesCwdOnly(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)

	conv := newProjectlessConversation(t, router, env, "claim me")
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusCreated)

	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 {
		t.Fatalf("claimed %d tasks, want 1", len(claimed.Tasks))
	}
	got := claimed.Tasks[0]
	if got.ProjectID != "" {
		t.Fatalf("project_id = %q, want empty (omitempty) for a project-less turn", got.ProjectID)
	}
	if got.Cwd != mustWorkspaceCwd(t, env.WS.ID) {
		t.Fatalf("cwd = %q, want %q", got.Cwd, mustWorkspaceCwd(t, env.WS.ID))
	}
	if got.ConversationID != conv.ID {
		t.Fatalf("conversation_id = %q, want %q", got.ConversationID, conv.ID)
	}
	if got.ProjectInstruction != "" || len(got.ProjectContextFiles) != 0 {
		t.Fatalf("project fields must stay empty: %q / %+v", got.ProjectInstruction, got.ProjectContextFiles)
	}
}

// TestConversationRestoreAndList pins the restore endpoint (no lock, no
// active-task guard — the mirror of archive without its FOR UPDATE) and the
// archived tri-state of ListConversations, whose UNSET default stays
// active-only exactly like the pre-013 behaviour.
func TestConversationRestoreAndList(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	conv := newConversation(t, router, env, "restore me")
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusNoContent)

	// Restore → 200 with archived=false, a moved updated_at and one
	// ui:conversation frame.
	before := len(notifier.conversations)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/restore", "")
	requireStatus(t, rec, http.StatusOK)
	restored := decodeBody[conversationResponse](t, rec)
	if restored.Archived {
		t.Fatalf("restored archived = true")
	}
	waitFor(func() bool { return len(notifier.conversations) > before })
	if got := notifier.conversations[len(notifier.conversations)-1]; got.ID != restored.ID || got.Archived {
		t.Fatalf("restore push = %+v", got)
	}

	// Restoring again (now an active row) → 404 like a missing conversation.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/restore", "")
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "conversation not found") {
		t.Fatalf("body = %s", body)
	}
	// Unknown id → 404 as well.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+uuid.NewString()+"/restore", "")
	requireStatus(t, rec, http.StatusNotFound)

	// Re-archive and list: archived=1 → only the archived rows, newest
	// archived first; unset → only active rows (regression: the sidebar
	// default must not change). Two conversations are archived with a
	// measurable archived_at gap so the DESC order is observable.
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+conv.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	// Backdate the first archive, then archive a second conversation now:
	// archived_at(conv) < archived_at(second).
	ctx := context.Background()
	convID, err := parseUUID(conv.ID)
	if err != nil {
		t.Fatalf("parse conversation id: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE conversation SET archived_at = now() - interval '1 minute' WHERE id = $1`,
		convID); err != nil {
		t.Fatalf("backdate archived_at: %v", err)
	}
	second := newConversation(t, router, env, "second archived")
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/conversations/"+second.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	other := newConversation(t, router, env, "still active")

	rec = getJSON(t, router, wsPrefix(env)+"/conversations?archived=1")
	requireStatus(t, rec, http.StatusOK)
	list := decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec)
	// Newest archived first: "second" was archived last, so it leads.
	if len(list.Conversations) != 2 ||
		list.Conversations[0].ID != second.ID || !list.Conversations[0].Archived ||
		list.Conversations[1].ID != conv.ID || !list.Conversations[1].Archived {
		t.Fatalf("archived=1 → %+v", list.Conversations)
	}

	rec = getJSON(t, router, wsPrefix(env)+"/conversations")
	requireStatus(t, rec, http.StatusOK)
	list = decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, rec)
	if len(list.Conversations) != 1 || list.Conversations[0].ID != other.ID || list.Conversations[0].Archived {
		t.Fatalf("default list → %+v, want active only", list.Conversations)
	}
	_ = q
}

// TestCreateConversationAgentProject pins the conversation-side project
// derivation (12-08-agent-project-binding, AC5–AC9): a bound agent brings
// its project into a project-less request, an explicit matching project is
// accepted, a conflicting one is 400 without leaving a row, and the derived
// conversation's turns run in the project root like any project conversation.
func TestCreateConversationAgentProject(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	agentsPath := wsPrefix(env) + "/agents"

	// A second project of the same workspace to conflict with.
	second, err := q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  env.WS.ID,
		Name:         "proj-conflict-" + uuidString(env.WS.ID)[:8],
		RootPath:     env.Project.RootPath + "-conflict",
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create second project: %v", err)
	}

	// Create the agent bound to env's project through the API.
	rec := postJSON(t, router, agentsPath,
		fmt.Sprintf(`{"name":"conv-bound-agent","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	bound := decodeBody[agentResponse](t, rec)
	agentID := bound.ID

	// AC5: {agent_id} alone derives the project.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"agent_id":%q}`, agentID))
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)
	if conv.ProjectID == nil || *conv.ProjectID != uuidString(env.Project.ID) || conv.AgentID != agentID {
		t.Fatalf("derived conv = project %v agent %s", conv.ProjectID, conv.AgentID)
	}

	// AC6: explicit and matching → accepted, same project.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"agent_id":%q,"project_id":%q}`, agentID, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	conv = decodeBody[conversationResponse](t, rec)
	if conv.ProjectID == nil || *conv.ProjectID != uuidString(env.Project.ID) || conv.AgentID != agentID {
		t.Fatalf("explicit-matching conv = project %v agent %s", conv.ProjectID, conv.AgentID)
	}

	// AC7: explicit conflict → 400, no conversation row left behind.
	before, err := q.ListConversations(ctx, db.ListConversationsParams{
		WorkspaceID: env.WS.ID,
		Lim:         conversationListMax,
	})
	if err != nil {
		t.Fatalf("list conversations: %v", err)
	}
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"agent_id":%q,"project_id":%q}`, agentID, uuidString(second.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "agent belongs to another project") {
		t.Fatalf("body = %s", body)
	}
	after, err := q.ListConversations(ctx, db.ListConversationsParams{
		WorkspaceID: env.WS.ID,
		Lim:         conversationListMax,
	})
	if err != nil {
		t.Fatalf("list conversations: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("rejected create left %d → %d rows", len(before), len(after))
	}

	// Derivation only follows an EXPLICIT agent: {project_id} without
	// agent_id in a project-less request would be contradictory anyway, and
	// an unbound agent + explicit project keeps the plain path (AC8 covered
	// by the regression suite). Here: an unbound agent without project_id
	// stays workspace-level.
	rec = postJSON(t, router, agentsPath, `{"name":"conv-unbound-agent"}`)
	requireStatus(t, rec, http.StatusCreated)
	unbound := decodeBody[agentResponse](t, rec)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations",
		fmt.Sprintf(`{"agent_id":%q}`, unbound.ID))
	requireStatus(t, rec, http.StatusCreated)
	conv = decodeBody[conversationResponse](t, rec)
	if conv.ProjectID != nil {
		t.Fatalf("unbound agent derived project %v, want null", conv.ProjectID)
	}

	// AC9: the derived conversation's turn is a task with the project's
	// root_path as cwd and the project's id — claim it like a runtime would.
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations", fmt.Sprintf(`{"agent_id":%q,"title":"derived"}`, agentID))
	requireStatus(t, rec, http.StatusCreated)
	derived := decodeBody[conversationResponse](t, rec)
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+derived.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusCreated)
	turn := decodeBody[taskResponse](t, rec)
	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	var claimedTask *protocol.ClaimedTask
	for i := range claimed.Tasks {
		if claimed.Tasks[i].ID == turn.ID {
			claimedTask = &claimed.Tasks[i]
		}
	}
	if claimedTask == nil {
		t.Fatalf("turn %s was not claimed", turn.ID)
	}
	if claimedTask.Cwd != env.Project.RootPath {
		t.Fatalf("cwd = %q, want %q", claimedTask.Cwd, env.Project.RootPath)
	}
	if claimedTask.ProjectID != uuidString(env.Project.ID) {
		t.Fatalf("project_id = %q, want %q", claimedTask.ProjectID, uuidString(env.Project.ID))
	}
	// And the column agrees.
	row, err := q.GetTask(ctx, parseUUIDMust(t, turn.ID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if !row.ProjectID.Valid || uuidString(row.ProjectID) != uuidString(env.Project.ID) || row.Cwd != env.Project.RootPath {
		t.Fatalf("row = project %v cwd %q", row.ProjectID, row.Cwd)
	}
}

// TestConversationTitleState pins the 12-11 title state machine end to end:
// the first send stores the first-line fallback as 'pending', a model report
// replaces it ('auto'), a human rename owns the title ('user') and any later
// report is refused — so a generated title can never overwrite a human one.
func TestConversationTitleState(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)
	conv := newConversation(t, router, env, "")
	convID := pgtype.UUID{Bytes: uuid.MustParse(conv.ID), Valid: true}

	// A conversation created without a title starts as 'user' until its first
	// message arrives.
	row, err := q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.TitleState != "user" {
		t.Fatalf("title_state before any message = %q, want user", row.TitleState)
	}

	// First message: fallback title stored immediately, state flipped.
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好\n第二行"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	row, err = q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.Title != "你好" || row.TitleState != "pending" {
		t.Fatalf("after first send: title=%q state=%q, want 你好/pending", row.Title, row.TitleState)
	}

	// Malformed reports are 400 and change nothing.
	for _, body := range []string{
		`{"title":"   "}`,
		fmt.Sprintf(`{"title":%q}`, strings.Repeat("长", conversationAutoTitleRunes+1)),
	} {
		rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/conversation_title", body)
		requireStatus(t, rec, http.StatusBadRequest)
	}
	row, err = q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.Title != "你好" || row.TitleState != "pending" {
		t.Fatalf("rejected report changed the row: title=%q state=%q", row.Title, row.TitleState)
	}

	// A valid report replaces the fallback, marks the row 'auto' and pushes it.
	rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/conversation_title", `{"title":"模型生成的标题"}`)
	requireStatus(t, rec, http.StatusOK)
	reported := decodeBody[protocol.ReportConversationTitleResponse](t, rec)
	if reported.ConversationID != conv.ID || reported.Title != "模型生成的标题" {
		t.Fatalf("report response = %+v", reported)
	}
	row, err = q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.Title != "模型生成的标题" || row.TitleState != "auto" {
		t.Fatalf("after report: title=%q state=%q, want 模型生成的标题/auto", row.Title, row.TitleState)
	}
	if last := notifier.conversations[len(notifier.conversations)-1]; last.Title != "模型生成的标题" {
		t.Fatalf("pushed conversation title = %q", last.Title)
	}

	// A second report is refused: the row is no longer pending.
	rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/conversation_title", `{"title":"再来一次"}`)
	requireStatus(t, rec, http.StatusConflict)

	// A human rename owns the title from then on.
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/conversations/"+conv.ID, `{"title":"人工标题"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.Title != "人工标题" || row.TitleState != "user" {
		t.Fatalf("after rename: title=%q state=%q, want 人工标题/user", row.Title, row.TitleState)
	}

	// Rename-before-report: a fresh conversation goes pending, the user renames
	// it, and the late report must not overwrite.
	// (The report carries the second conversation's own first task id.)
	conv2 := newConversation(t, router, env, "")
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv2.ID+"/messages", `{"prompt":"第二个会话"}`)
	requireStatus(t, rec, http.StatusCreated)
	task2 := decodeBody[taskResponse](t, rec)
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/conversations/"+conv2.ID, `{"title":"用户抢先改名"}`)
	requireStatus(t, rec, http.StatusOK)
	rec = postJSON(t, router, "/api/daemon/tasks/"+task2.ID+"/conversation_title", `{"title":"迟到模型标题"}`)
	requireStatus(t, rec, http.StatusConflict)
	row2, err := q.GetConversation(ctx, pgtype.UUID{Bytes: uuid.MustParse(conv2.ID), Valid: true})
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row2.Title != "用户抢先改名" || row2.TitleState != "user" {
		t.Fatalf("late report overwrote the human title: title=%q state=%q", row2.Title, row2.TitleState)
	}

	// A conversation created WITH a title keeps it: the first send never flips
	// it to pending and the report is refused.
	conv3 := newConversation(t, router, env, "创建时标题")
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv3.ID+"/messages", `{"prompt":"第三个会话"}`)
	requireStatus(t, rec, http.StatusCreated)
	task3 := decodeBody[taskResponse](t, rec)
	row3, err := q.GetConversation(ctx, pgtype.UUID{Bytes: uuid.MustParse(conv3.ID), Valid: true})
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row3.Title != "创建时标题" || row3.TitleState != "user" {
		t.Fatalf("created-with-title row: title=%q state=%q", row3.Title, row3.TitleState)
	}
	rec = postJSON(t, router, "/api/daemon/tasks/"+task3.ID+"/conversation_title", `{"title":"不该出现"}`)
	requireStatus(t, rec, http.StatusConflict)

	// A non-conversation task is refused.
	plain, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: env.Agent.ID, Source: "api", Prompt: "p", Cwd: env.Project.RootPath,
		ProjectID: env.Project.ID, WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create plain task: %v", err)
	}
	rec = postJSON(t, router, "/api/daemon/tasks/"+uuidString(plain.ID)+"/conversation_title", `{"title":"标题"}`)
	requireStatus(t, rec, http.StatusConflict)
}

// TestClaimCarriesToolModel pins 12-11 §3.2: only the FIRST turn of a pending
// conversation in a workspace with a configured tool model carries
// tool_model + conversation_needs_title, and an unconfigured workspace never
// carries them at all.
func TestClaimCarriesToolModel(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	const selector = "fake/tiny-model"

	rec := requestJSON(t, router, http.MethodPatch, wsPrefix(env), fmt.Sprintf(`{"tool_model":%q}`, selector))
	requireStatus(t, rec, http.StatusOK)

	conv := newConversation(t, router, env, "")
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"first"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)

	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != task.ID {
		t.Fatalf("first claim = %+v, want task %s", claimed.Tasks, task.ID)
	}
	if claimed.Tasks[0].ToolModel != selector {
		t.Fatalf("tool_model = %q, want %q", claimed.Tasks[0].ToolModel, selector)
	}
	if !claimed.Tasks[0].ConversationNeedsTitle {
		t.Fatal("first turn of a pending conversation must carry conversation_needs_title")
	}
	startClaimedRun(t, q, task.ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/complete", `{"output":"ok"}`)
	requireStatus(t, rec, http.StatusOK)

	// Second turn: the title is still pending (nothing reported) but this is
	// no longer the first task, so neither field is carried.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"second"}`)
	requireStatus(t, rec, http.StatusCreated)
	second := decodeBody[taskResponse](t, rec)
	claimed = claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != second.ID {
		t.Fatalf("second claim = %+v, want task %s", claimed.Tasks, second.ID)
	}
	if claimed.Tasks[0].ToolModel != "" || claimed.Tasks[0].ConversationNeedsTitle {
		t.Fatalf("second turn carried title fields: tool_model=%q needs_title=%v",
			claimed.Tasks[0].ToolModel, claimed.Tasks[0].ConversationNeedsTitle)
	}
	startClaimedRun(t, q, second.ID)
	rec = postJSON(t, router, "/api/daemon/tasks/"+second.ID+"/complete", `{"output":"ok"}`)
	requireStatus(t, rec, http.StatusOK)

	// Clearing the workspace's tool model stops the fields entirely.
	rec = requestJSON(t, router, http.MethodPatch, wsPrefix(env), `{"tool_model":""}`)
	requireStatus(t, rec, http.StatusOK)
	conv2 := newConversation(t, router, env, "")
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv2.ID+"/messages", `{"prompt":"third"}`)
	requireStatus(t, rec, http.StatusCreated)
	third := decodeBody[taskResponse](t, rec)
	claimed = claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != third.ID {
		t.Fatalf("third claim = %+v, want task %s", claimed.Tasks, third.ID)
	}
	if claimed.Tasks[0].ToolModel != "" || claimed.Tasks[0].ConversationNeedsTitle {
		t.Fatalf("unconfigured workspace carried title fields: tool_model=%q needs_title=%v",
			claimed.Tasks[0].ToolModel, claimed.Tasks[0].ConversationNeedsTitle)
	}
}

// TestConversationTitleReportOnlyFromFirstTurn pins the server-side defence:
// only the conversation's earliest task may report a title. The claim is the
// primary gate; this one keeps a retry child / hand-rolled request out too.
func TestConversationTitleReportOnlyFromFirstTurn(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	conv := newConversation(t, router, env, "")

	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"首轮"}`)
	requireStatus(t, rec, http.StatusCreated)
	first := decodeBody[taskResponse](t, rec)
	finishTurn(t, q, router, env, first.ID)

	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"第二轮"}`)
	requireStatus(t, rec, http.StatusCreated)
	second := decodeBody[taskResponse](t, rec)

	rec = postJSON(t, router, "/api/daemon/tasks/"+second.ID+"/conversation_title", `{"title":"不该接受"}`)
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "first turn") {
		t.Fatalf("body = %s", body)
	}
	row, err := q.GetConversation(ctx, pgtype.UUID{Bytes: uuid.MustParse(conv.ID), Valid: true})
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.TitleState != "pending" || row.Title != "首轮" {
		t.Fatalf("a second-turn report changed the row: title=%q state=%q", row.Title, row.TitleState)
	}
}

// TestConversationTitleConvergesAfterFirstTurnFails pins the pending→user
// convergence (review 12-11): a first turn that ends without completing can
// never produce a model title, so the row must stop advertising one. The
// first-line fallback stays the visible title.
func TestConversationTitleConvergesAfterFirstTurnFails(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	conv := newConversation(t, router, env, "")
	convID := pgtype.UUID{Bytes: uuid.MustParse(conv.ID), Valid: true}

	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"首轮"}`)
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, task.ID)

	rec = postJSON(t, router, "/api/daemon/tasks/"+task.ID+"/fail", `{"error":"boom","failure_reason":"agent_error"}`)
	requireStatus(t, rec, http.StatusOK)

	row, err := q.GetConversation(ctx, convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if row.TitleState != "user" {
		t.Fatalf("failed first turn left title_state = %q, want user", row.TitleState)
	}
	if row.Title != "首轮" {
		t.Fatalf("convergence must keep the fallback title, got %q", row.Title)
	}
}

// TestSendMessageCarriesContextFiles pins the conversation send route's
// attachment support (12-13-conversation-attachments R1): the turn stores the
// files with their kind, the response stays the metadata-only view, and the
// daemon claim carries the content so the run can materialise it. A bad
// attachment is rejected before the conversation row is locked, so the next
// send is not a phantom 409.
func TestSendMessageCarriesContextFiles(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	conv := newConversation(t, router, env, "")

	img := base64.StdEncoding.EncodeToString(pngBytes(64))
	body := fmt.Sprintf(`{"prompt":"看看这张图","context_files":[`+
		`{"path":"shot.png","content_base64":%q,"kind":"image"},`+
		`{"path":"notes.md","content_base64":"aGVsbG8="}]}`, img)
	rec := postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", body)
	requireStatus(t, rec, http.StatusCreated)
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("send response leaks content_base64: %s", raw)
	}
	task := decodeBody[taskResponse](t, rec)
	if len(task.ContextFiles) != 2 {
		t.Fatalf("context_files = %+v", task.ContextFiles)
	}
	if got := task.ContextFiles[0]; got.Path != "shot.png" || got.Kind != "image" || got.Size != 64 {
		t.Fatalf("image view = %+v, want {shot.png 64 image}", got)
	}
	if got := task.ContextFiles[1]; got.Path != "notes.md" || got.Kind != "" {
		t.Fatalf("file view = %+v, want {notes.md 5 }", got)
	}
	// The prompt itself is untouched: attachments never leak into task.prompt.
	if task.Prompt != "看看这张图" {
		t.Fatalf("prompt = %q", task.Prompt)
	}

	// The claim hands the daemon path + content + kind.
	claimed := claimOne(t, router, seededDaemonID(context.Background(), t, q, env.RuntimeID), env.RuntimeID)
	if len(claimed.Tasks) != 1 || len(claimed.Tasks[0].ContextFiles) != 2 {
		t.Fatalf("claimed = %+v", claimed.Tasks)
	}
	if got := claimed.Tasks[0].ContextFiles[0]; got.Kind != "image" || got.ContentBase64 != img {
		t.Fatalf("claimed image = %+v", got)
	}

	finishTurn(t, q, router, env, task.ID)

	// The replay DTO carries the same content-free view plus cwd (since
	// 12-13-conversation-attachments D9/D10): conversation tasks are not in the
	// WS snapshot, so this is where a historical turn's bubble gets its
	// attachments and the directory to read thumbnails from.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
	requireStatus(t, rec, http.StatusOK)
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("replay leaks content_base64: %s", raw)
	}
	replay := decodeBody[conversationMessagesResponse](t, rec)
	if len(replay.Tasks) != 1 {
		t.Fatalf("replay tasks = %d, want 1", len(replay.Tasks))
	}
	turn := replay.Tasks[0]
	if turn.Cwd == "" {
		t.Fatalf("replay turn cwd is empty")
	}
	if len(turn.ContextFiles) != 2 || turn.ContextFiles[0].Path != "shot.png" || turn.ContextFiles[0].Kind != "image" || turn.ContextFiles[0].Size != 64 {
		t.Fatalf("replay context_files = %+v", turn.ContextFiles)
	}

	// A rejected attachment must not leave the conversation busy.
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages",
		`{"prompt":"x","context_files":[{"path":"a.txt","content_base64":"YQ==","kind":"gif"}]}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if got := rec.Body.String(); !strings.Contains(got, "kind") {
		t.Fatalf("invalid kind body = %s", got)
	}
	// An over-cap image is rejected too (the body limit is no longer 1 MiB).
	tooBig := base64.StdEncoding.EncodeToString(pngBytes(maxContextImageBytes + 1))
	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages",
		fmt.Sprintf(`{"prompt":"x","context_files":[{"path":"big.png","content_base64":%q,"kind":"image"}]}`, tooBig))
	requireStatus(t, rec, http.StatusBadRequest)

	rec = postJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"plain"}`)
	requireStatus(t, rec, http.StatusCreated)
}
