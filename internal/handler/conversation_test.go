package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/config"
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

// TestConversationMessagesReplay pins AC5: tasks in creation order, each
// one's messages in seq order, cursor = <task_id>:<seq>, truncation with
// next_after.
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

	// Cursor inside the first task: only its tail + the second task.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+first.ID+":1")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if len(out.Tasks) != 2 || len(out.Tasks[0].Messages) != 2 || out.Tasks[0].Messages[0].Seq != 2 {
		t.Fatalf("cursor replay = %+v", out)
	}
	if len(out.Tasks[1].Messages) != 2 {
		t.Fatalf("cursor replay second task = %+v", out.Tasks[1])
	}
	// Cursor at the end of the first task: only the second task.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after="+first.ID+":3")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[conversationMessagesResponse](t, rec)
	if len(out.Tasks) != 1 || out.Tasks[0].TaskID != second.ID {
		t.Fatalf("end-of-task cursor = %+v", out.Tasks)
	}
	// Malformed cursor → 400.
	rec = getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages?after=garbage")
	requireStatus(t, rec, http.StatusBadRequest)

	// Truncation: the limit is a package constant; shrink it for this check.
	t.Run("truncated", func(t *testing.T) {
		restore := conversationReplayLimit
		conversationReplayLimit = 2
		t.Cleanup(func() { conversationReplayLimit = restore })
		rec := getJSON(t, router, wsPrefix(env)+"/conversations/"+conv.ID+"/messages")
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[conversationMessagesResponse](t, rec)
		if !out.Truncated || out.NextAfter != first.ID+":2" || len(out.Tasks) != 1 || len(out.Tasks[0].Messages) != 2 {
			t.Fatalf("truncated replay = %+v", out)
		}
	})
}

// TestConversationIsolation pins AC7: the conversation's task is hidden from
// GET /tasks and the snapshot unless include_conversations is set; an agent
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
	// Snapshot excludes it too.
	h := &Handler{DB: db.New(pool), Cfg: config.Config{RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}}
	snap, err := h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if strings.Contains(string(snap), task.ID) {
		t.Fatal("conversation turn present in snapshot")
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
