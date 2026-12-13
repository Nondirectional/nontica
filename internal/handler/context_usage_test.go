package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/uiws"
	db "nontica/pkg/db/generated"
)

// TestReportTaskContextUsageConversationTurn pins the conversation half of
// 12-13-context-usage-ring: the daemon's sample lands on the conversation row,
// the conversation DTO carries it (first paint), and exactly one
// ui:context_usage frame is pushed for the owning workspace.
func TestReportTaskContextUsageConversationTurn(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	conv := newConversation(t, router, env, "圆环")
	rec := postJSON(t, router, wsPath(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusCreated)
	turn := decodeBody[taskResponse](t, rec)

	rec = postJSON(t, router, "/api/daemon/tasks/"+turn.ID+"/context_usage",
		`{"tokens":60000,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)
	if got := decodeBody[protocol.ReportContextUsageResponse](t, rec); !got.Stored {
		t.Fatal("a conversation turn's sample must be stored")
	}

	ctx := context.Background()
	row, err := q.GetConversation(ctx, uuidValue(conv.ID))
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if !row.ContextTokens.Valid || row.ContextTokens.Int64 != 60000 {
		t.Fatalf("context_tokens = %+v, want 60000", row.ContextTokens)
	}
	if !row.ContextWindow.Valid || row.ContextWindow.Int64 != 200000 {
		t.Fatalf("context_window = %+v, want 200000", row.ContextWindow)
	}
	if !row.ContextSampledAt.Valid {
		t.Fatal("context_sampled_at is NULL after a sample")
	}

	// The list DTO carries the sample, so a client that only ever fetched the
	// list still paints a real ring.
	rec = getJSON(t, router, wsPath(env)+"/conversations")
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Conversations []conversationResponse `json:"conversations"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	var found *conversationResponse
	for i := range list.Conversations {
		if list.Conversations[i].ID == conv.ID {
			found = &list.Conversations[i]
			break
		}
	}
	if found == nil {
		t.Fatal("conversation missing from the list")
	}
	if found.ContextUsage == nil || found.ContextUsage.Tokens == nil || *found.ContextUsage.Tokens != 60000 ||
		found.ContextUsage.ContextWindow == nil || *found.ContextUsage.ContextWindow != 200000 ||
		found.ContextUsage.SampledAt == "" {
		t.Fatalf("list context_usage = %+v, want tokens/window/sampled_at", found.ContextUsage)
	}

	pushes := notifier.contextUsageCallsSnapshot()
	if len(pushes) != 1 {
		t.Fatalf("context usage pushes = %d, want 1", len(pushes))
	}
	push := pushes[0]
	if push.workspaceID != conv.WorkspaceID {
		t.Fatalf("pushed workspace = %q, want %q", push.workspaceID, conv.WorkspaceID)
	}
	if push.payload.ConversationID != conv.ID || push.payload.IssueID != "" || push.payload.AgentID != conv.AgentID {
		t.Fatalf("pushed payload = %+v", push.payload)
	}
	if push.payload.TaskID != turn.ID {
		t.Fatalf("pushed task_id = %q, want %q", push.payload.TaskID, turn.ID)
	}
	if push.payload.Tokens == nil || *push.payload.Tokens != 60000 || push.payload.SampledAt == "" {
		t.Fatalf("pushed sample = %+v", push.payload)
	}
}

// TestReportTaskContextUsageIssueRun pins the issue half: an issue's pi
// session is per agent, so the sample keyed by (issue, agent) is what the
// issue detail DTO hands back and what the frame names.
func TestReportTaskContextUsageIssueRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	rec := postJSON(t, router, wsPath(env)+"/issues", fmt.Sprintf(
		`{"title":"圆环 issue","project_id":%q,"default_agent_id":%q}`,
		uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	issue := decodeBody[issueResponse](t, rec)

	task, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Priority:    1,
		Prompt:      "跑一次",
		Cwd:         env.Project.RootPath,
		IssueID:     uuidValue(issue.ID),
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create issue run: %v", err)
	}

	rec = postJSON(t, router, "/api/daemon/tasks/"+uuidString(task.ID)+"/context_usage",
		`{"tokens":120000,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)

	// Second sample for the same pair upserts instead of inserting a duplicate.
	rec = postJSON(t, router, "/api/daemon/tasks/"+uuidString(task.ID)+"/context_usage",
		`{"tokens":150000,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)

	rows, err := q.ListIssueContextUsage(context.Background(), uuidValue(issue.ID))
	if err != nil {
		t.Fatalf("list issue context usage: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want exactly one per (issue, agent)", len(rows))
	}
	if !rows[0].ContextTokens.Valid || rows[0].ContextTokens.Int64 != 150000 {
		t.Fatalf("stored tokens = %+v, want the newer 150000", rows[0].ContextTokens)
	}

	// The detail DTO carries every agent's sample.
	rec = getJSON(t, router, wsPath(env)+"/issues/"+issue.ID)
	requireStatus(t, rec, http.StatusOK)
	var detail struct {
		ContextUsage []issueContextUsageSample `json:"context_usage"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatalf("decode issue detail: %v", err)
	}
	if len(detail.ContextUsage) != 1 || detail.ContextUsage[0].AgentID != uuidString(env.Agent.ID) {
		t.Fatalf("detail context_usage = %+v", detail.ContextUsage)
	}
	if detail.ContextUsage[0].Tokens == nil || *detail.ContextUsage[0].Tokens != 150000 {
		t.Fatalf("detail sample = %+v, want 150000", detail.ContextUsage[0])
	}

	pushes := notifier.contextUsageCallsSnapshot()
	if len(pushes) != 2 {
		t.Fatalf("context usage pushes = %d, want 2 (one per sample)", len(pushes))
	}
	for _, push := range pushes {
		if push.payload.IssueID != issue.ID || push.payload.AgentID != uuidString(env.Agent.ID) || push.payload.ConversationID != "" {
			t.Fatalf("pushed payload = %+v", push.payload)
		}
	}
}

// TestReportTaskContextUsageCompactionNulls pins the null-under-compaction
// rule: pi reports tokens/percent as null right after compaction, and that
// sample must overwrite the stored one — keeping the pre-compaction number
// would render a context size that no longer exists.
func TestReportTaskContextUsageCompactionNulls(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	conv := newConversation(t, router, env, "压缩")
	rec := postJSON(t, router, wsPath(env)+"/conversations/"+conv.ID+"/messages", `{"prompt":"你好"}`)
	requireStatus(t, rec, http.StatusCreated)
	turn := decodeBody[taskResponse](t, rec)
	convID := uuidValue(conv.ID)

	rec = postJSON(t, router, "/api/daemon/tasks/"+turn.ID+"/context_usage", `{"tokens":190000,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)
	before, err := q.GetConversation(context.Background(), convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}

	rec = postJSON(t, router, "/api/daemon/tasks/"+turn.ID+"/context_usage", `{"tokens":null,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)
	after, err := q.GetConversation(context.Background(), convID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if after.ContextTokens.Valid {
		t.Fatalf("context_tokens = %+v, want NULL after a post-compaction sample", after.ContextTokens)
	}
	if !after.ContextSampledAt.Valid || !after.ContextSampledAt.Time.After(before.ContextSampledAt.Time) {
		t.Fatalf("sampled_at did not advance: before=%+v after=%+v", before.ContextSampledAt, after.ContextSampledAt)
	}
	if pushes := notifier.contextUsageCallsSnapshot(); len(pushes) != 2 {
		t.Fatalf("pushes = %d, want 2", len(pushes))
	} else if pushes[1].payload.Tokens != nil {
		t.Fatalf("null sample pushed as %+v", pushes[1].payload.Tokens)
	}

	// The DTO still carries the sample (with null tokens) so the ring can show
	// its placeholder instead of hiding the gauge entirely.
	rec = getJSON(t, router, wsPath(env)+"/conversations/"+conv.ID)
	requireStatus(t, rec, http.StatusOK)
	detail := decodeBody[conversationResponse](t, rec)
	if detail.ContextUsage == nil || detail.ContextUsage.Tokens != nil || detail.ContextUsage.SampledAt == "" {
		t.Fatalf("detail context_usage = %+v, want a sample with null tokens", detail.ContextUsage)
	}
}

// TestReportTaskContextUsagePlainTaskAndBadBody pins the two edges: a plain
// task has no composer to paint (accepted, dropped, nothing pushed), and a
// negative counter is a bad request that changes nothing.
func TestReportTaskContextUsagePlainTaskAndBadBody(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	task, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Priority:    1,
		Prompt:      "普通任务",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	taskID := uuidString(task.ID)

	rec := postJSON(t, router, "/api/daemon/tasks/"+taskID+"/context_usage", `{"tokens":1000,"context_window":200000}`)
	requireStatus(t, rec, http.StatusOK)
	if got := decodeBody[protocol.ReportContextUsageResponse](t, rec); got.Stored {
		t.Fatal("a plain task must report stored=false")
	}
	if pushes := notifier.contextUsageCallsSnapshot(); len(pushes) != 0 {
		t.Fatalf("pushes = %d, want 0 for a plain task", len(pushes))
	}

	rec = postJSON(t, router, "/api/daemon/tasks/"+taskID+"/context_usage", `{"tokens":-1,"context_window":200000}`)
	requireStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(t, router, "/api/daemon/tasks/"+taskID+"/context_usage", `{"tokens":1,"context_window":-5}`)
	requireStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(t, router, "/api/daemon/tasks/"+uuid.NewString()+"/context_usage", `{"tokens":1,"context_window":200000}`)
	requireStatus(t, rec, http.StatusNotFound)
}

// uuidValue parses a string id the API returned into the pgx parameter type.
func uuidValue(id string) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.MustParse(id), Valid: true}
}

// TestNotifyContextUsageFrameShape pins the ui:context_usage wire shape end to
// end: HubNotifier wraps the sample in protocol.UIContextUsagePayload (the
// envelope shared/protocol.ts mirrors), so a client subscribed to the
// workspace receives it. A bare DTO would leave payload.conversation_id
// undefined on the desktop and the ring would never move.
func TestNotifyContextUsageFrameShape(t *testing.T) {
	hub := uiws.NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	hub.SetSnapshotFunc(func(_ context.Context, _ string) ([]byte, error) {
		return json.Marshal(protocol.Message{
			Type:    protocol.EventUISnapshot,
			Payload: mustMarshalRaw(protocol.UISnapshotPayload{WorkspaceID: "ws-a"}),
		})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(uiws.WithWorkspaceID(r.Context(), "ws-a"))
		hub.HandleWebSocket(w, r)
	}))
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	deadline := time.Now().Add(3 * time.Second)
	for hub.ClientCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if hub.ClientCount() != 1 {
		t.Fatalf("client count = %d, want 1", hub.ClientCount())
	}

	tokens, window := int64(60000), int64(200000)
	notifier := NewHubNotifier(nil, hub)
	notifier.NotifyContextUsage("ws-a", protocol.UIContextUsagePayload{
		WorkspaceID:    "ws-a",
		ConversationID: "conv-1",
		AgentID:        "agent-1",
		TaskID:         "task-1",
		Tokens:         &tokens,
		ContextWindow:  &window,
		SampledAt:      "2026-12-13T10:00:00Z",
	})

	msg := mustReadWsFrame(t, conn)
	if msg.Type == protocol.EventUISnapshot {
		msg = mustReadWsFrame(t, conn)
	}
	if msg.Type != protocol.EventUIContextUsage {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUIContextUsage)
	}
	var payload protocol.UIContextUsagePayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload %s: %v", msg.Payload, err)
	}
	if payload.WorkspaceID != "ws-a" || payload.ConversationID != "conv-1" || payload.AgentID != "agent-1" {
		t.Fatalf("payload = %+v", payload)
	}
	if payload.Tokens == nil || *payload.Tokens != 60000 || payload.ContextWindow == nil || *payload.ContextWindow != 200000 {
		t.Fatalf("payload sample = %+v", payload)
	}
	if payload.SampledAt != "2026-12-13T10:00:00Z" {
		t.Fatalf("sampled_at = %q", payload.SampledAt)
	}
}
