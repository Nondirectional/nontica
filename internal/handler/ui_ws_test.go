package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// fakeNotifier records every Notifier call so assertions can inspect what the
// handlers pushed.
type fakeNotifier struct {
	mu           sync.Mutex
	tasks        []taskResponse
	messageCalls []struct {
		taskID string
		msgs   []messageResponse
	}
	runtimes      []runtimeResponse
	agents        []agentResponse
	deletedAgents []string
	issues        []issueResponse
	deletedIssues []string
}

func (f *fakeNotifier) NotifyTaskAvailable(string, string)  {}
func (f *fakeNotifier) NotifyTaskCancelled(string, string)  {}
func (f *fakeNotifier) NotifyTaskSupplement(string, string) {}
func (f *fakeNotifier) NotifyTaskUpserted(task taskResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, task)
}
func (f *fakeNotifier) NotifyTaskMessages(taskID string, msgs []messageResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messageCalls = append(f.messageCalls, struct {
		taskID string
		msgs   []messageResponse
	}{taskID, msgs})
}
func (f *fakeNotifier) NotifyRuntimeUpserted(rt runtimeResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runtimes = append(f.runtimes, rt)
}
func (f *fakeNotifier) NotifyAgentUpserted(a agentResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agents = append(f.agents, a)
}
func (f *fakeNotifier) NotifyAgentDeleted(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedAgents = append(f.deletedAgents, id)
}
func (f *fakeNotifier) NotifyIssueUpserted(issue issueResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issues = append(f.issues, issue)
}
func (f *fakeNotifier) NotifyIssueDeleted(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedIssues = append(f.deletedIssues, id)
}

func (f *fakeNotifier) taskCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.tasks)
}

func (f *fakeNotifier) messageCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messageCalls)
}

// newTestPool connects to DATABASE_URL or skips the test. The schema must
// already be migrated (make migrate).
func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("DATABASE_URL not set; set it to a migrated Postgres to run handler tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("cannot ping database: %v", err)
	}
	return pool
}

// testDSN reads the test database URL. TEST_DATABASE_URL wins so a developer
// can point the suite at a scratch database without touching DATABASE_URL.
func testDSN() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return os.Getenv("DATABASE_URL")
}

// seedAgentRuntime creates one agent bound to one online runtime, namespaced
// by a unique daemon id so parallel runs never share rows.
func seedAgentRuntime(t *testing.T, q *db.Queries, agentCap, runtimeCap int32) (agentID, runtimeID pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	daemonID := "test-" + t.Name() + "-" + time.Now().Format("150405.000000000")
	runtime, err := q.UpsertAgentRuntime(ctx, db.UpsertAgentRuntimeParams{
		DaemonID:           daemonID,
		Provider:           "pi",
		DeviceName:         pgtype.Text{String: "test", Valid: true},
		CliVersion:         pgtype.Text{String: "test", Valid: true},
		MaxConcurrentTasks: runtimeCap,
	})
	if err != nil {
		t.Fatalf("upsert runtime: %v", err)
	}
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		Name:               "test-agent-" + daemonID,
		Provider:           "pi",
		RuntimeID:          runtime.ID,
		MaxConcurrentTasks: agentCap,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	return agent.ID, runtime.ID
}

// newUIHandler builds a Handler around the pool with the fake notifier
// injected through the exported field (New wires a noop, which would hide the
// calls under test), plus a chi router mounting only the endpoints the tests
// exercise — the same paths cmd/server registers.
func newUIHandler(t *testing.T, pool *pgxpool.Pool, notifier *fakeNotifier) (*Handler, *db.Queries, http.Handler) {
	t.Helper()
	cfg := config.Config{RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}
	h := &Handler{
		DB:       db.New(pool),
		Svc:      service.New(pool),
		Cfg:      cfg,
		Notifier: notifier,
	}
	r := chi.NewRouter()
	r.Post("/api/agents", h.CreateAgent)
	r.Post("/api/agents/nino", h.BootstrapNino)
	r.Patch("/api/agents/{id}", h.UpdateAgent)
	r.Delete("/api/agents/{id}", h.DeleteAgent)
	r.Get("/api/agents", h.ListAgents)
	r.Post("/api/tasks", h.CreateTask)
	r.Get("/api/tasks/{id}", h.GetTask)
	r.Post("/api/tasks/{id}/cancel", h.CancelTask)
	r.Get("/api/tasks", h.ListTasks)
	r.Post("/api/issues", h.CreateIssue)
	r.Get("/api/issues", h.ListIssues)
	r.Get("/api/issues/{id}", h.GetIssue)
	r.Patch("/api/issues/{id}", h.UpdateIssue)
	r.Delete("/api/issues/{id}", h.DeleteIssue)
	r.Post("/api/issues/{id}/runs", h.CreateIssueRun)
	r.Post("/api/daemon/tasks/{id}/complete", h.CompleteTask)
	r.Post("/api/daemon/tasks/{id}/cancel-ack", h.AckTaskCancelled)
	r.Post("/api/daemon/tasks/claim", h.ClaimTasks)
	r.Post("/api/daemon/tasks/{id}/messages", h.ReportTaskMessages)
	r.Post("/api/daemon/tasks/{id}/fail", h.FailTask)
	return h, db.New(pool), r
}

// postJSON issues a JSON POST against the test router so chi URL params
// resolve exactly like they do behind cmd/server.
func postJSON(t *testing.T, router http.Handler, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	return requestJSON(t, router, http.MethodPost, path, body)
}

// requestJSON issues a JSON request with an arbitrary method (PATCH has no
// convenience wrapper in net/http, so the verb is spelled out).
func requestJSON(t *testing.T, router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response (%d): %v — body: %s", rec.Code, err, rec.Body.String())
	}
	return out
}

func requireStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d — body: %s", rec.Code, want, rec.Body.String())
	}
}

// waitFor polls until cond turns true or the deadline passes.
func waitFor(cond func() bool) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !cond() {
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCreateTaskNotifiesTaskUpserted(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 4, 4)

	rec := postJSON(t, router, "/api/tasks", fmt.Sprintf(
		`{"prompt":"ui push test","cwd":"/tmp","agent_id":%q}`, uuidString(agentID)))
	requireStatus(t, rec, http.StatusCreated)

	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode created task: %v", err)
	}

	waitFor(func() bool { return notifier.taskCalls() > 0 })
	if got := notifier.taskCalls(); got != 1 {
		t.Fatalf("NotifyTaskUpserted calls = %d, want 1", got)
	}
	notifier.mu.Lock()
	pushed := notifier.tasks[0]
	notifier.mu.Unlock()
	if pushed.ID != created.ID {
		t.Fatalf("pushed task id = %q, want %q", pushed.ID, created.ID)
	}
	if pushed.Status != "queued" {
		t.Fatalf("pushed task status = %q, want queued", pushed.Status)
	}
}

// TestReportTaskMessagesIdempotentBroadcast: the same batch replayed with the
// same idempotency keys inserts nothing the second time, so the UI notifier
// fires exactly once and the response reports created=0 on the replay.
func TestReportTaskMessagesIdempotentBroadcast(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: agentID,
		Source:  "api",
		Prompt:  "msg idempotency test",
		Cwd:     "/tmp",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	path := "/api/daemon/tasks/" + uuidString(task.ID) + "/messages"
	batch := `{"messages":[
		{"idempotency_key":"k1","seq":1,"type":"text","content":"hello"},
		{"idempotency_key":"k2","seq":2,"type":"tool_use","tool":"bash","call_id":"c1","input":{"cmd":"ls"}}
	]}`

	rec := postJSON(t, router, path, batch)
	requireStatus(t, rec, http.StatusOK)
	first := decodeBody[protocol.ReportTaskMessagesResponse](t, rec)
	if first.Created != 2 {
		t.Fatalf("first created = %d, want 2", first.Created)
	}

	// The push happens before writeJSON, but poll briefly anyway so a
	// scheduling hiccup cannot flake the count assertion.
	waitFor(func() bool { return notifier.messageCallCount() > 0 })
	if got := notifier.messageCallCount(); got != 1 {
		t.Fatalf("NotifyTaskMessages calls after first report = %d, want 1", got)
	}

	rec = postJSON(t, router, path, batch)
	requireStatus(t, rec, http.StatusOK)
	replay := decodeBody[protocol.ReportTaskMessagesResponse](t, rec)
	if replay.Created != 0 {
		t.Fatalf("replay created = %d, want 0", replay.Created)
	}
	if got := notifier.messageCallCount(); got != 1 {
		t.Fatalf("NotifyTaskMessages calls after replay = %d, want 1 (replay must not re-broadcast)", got)
	}
	notifier.mu.Lock()
	pushed := notifier.messageCalls[0]
	notifier.mu.Unlock()
	if pushed.taskID != uuidString(task.ID) {
		t.Fatalf("pushed task_id = %q, want %q", pushed.taskID, uuidString(task.ID))
	}
	if len(pushed.msgs) != 2 {
		t.Fatalf("pushed message count = %d, want 2", len(pushed.msgs))
	}
}

// TestFailTaskNotifiesParentAndRetry: a retryable failure with attempts left
// notifies twice — the failed parent and the queued retry child. The task is
// created through the HTTP handler (max_attempts defaults to 2 > attempt 1),
// claimed, started, then failed with a whitelist reason.
func TestFailTaskNotifiesParentAndRetry(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: agentID,
		Source:  "api",
		Prompt:  "fail retry push test",
		Cwd:     "/tmp",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	// Move the task to dispatched with a claim generation, then start it —
	// StartTaskForClaim only transitions dispatched → running.
	if _, execErr := pool.Exec(ctx,
		`UPDATE task SET status = 'dispatched', runtime_id = $1, dispatched_at = now() WHERE id = $2`,
		runtimeID, task.ID); execErr != nil {
		t.Fatalf("dispatch task: %v", execErr)
	}
	task, err = q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if _, err := q.StartTaskForClaim(ctx, db.StartTaskForClaimParams{
		ID:           task.ID,
		RuntimeID:    runtimeID,
		DispatchedAt: task.DispatchedAt,
	}); err != nil {
		t.Fatalf("start task: %v", err)
	}

	rec := postJSON(t, router,
		"/api/daemon/tasks/"+uuidString(task.ID)+"/fail",
		`{"error":"boom","failure_reason":"timeout"}`)
	requireStatus(t, rec, http.StatusOK)

	waitFor(func() bool { return notifier.taskCalls() >= 2 })
	if got := notifier.taskCalls(); got != 2 {
		t.Fatalf("NotifyTaskUpserted calls = %d, want 2 (failed parent + queued retry)", got)
	}
	notifier.mu.Lock()
	parent, child := notifier.tasks[0], notifier.tasks[1]
	notifier.mu.Unlock()
	if parent.ID != uuidString(task.ID) || parent.Status != "failed" {
		t.Fatalf("first push = %s/%s, want %s/failed", parent.ID, parent.Status, uuidString(task.ID))
	}
	if child.ParentTaskID == nil || *child.ParentTaskID != uuidString(task.ID) {
		t.Fatalf("second push parent_task_id = %v, want %q", child.ParentTaskID, uuidString(task.ID))
	}
	if child.Status != "queued" {
		t.Fatalf("retry child status = %q, want queued", child.Status)
	}
}

func TestCancelQueuedTaskNotifiesCancelled(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: agentID,
		Source:  "api",
		Prompt:  "cancel push test",
		Cwd:     "/tmp",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	rec := postJSON(t, router, "/api/tasks/"+uuidString(task.ID)+"/cancel", "")
	requireStatus(t, rec, http.StatusOK)
	var cancelled taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&cancelled); err != nil {
		t.Fatalf("decode cancel response: %v", err)
	}
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancel response status = %q, want cancelled", cancelled.Status)
	}

	waitFor(func() bool { return notifier.taskCalls() > 0 })
	if got := notifier.taskCalls(); got != 1 {
		t.Fatalf("NotifyTaskUpserted calls = %d, want 1", got)
	}
	notifier.mu.Lock()
	pushed := notifier.tasks[0]
	notifier.mu.Unlock()
	if pushed.ID != uuidString(task.ID) || pushed.Status != "cancelled" {
		t.Fatalf("pushed task = %s/%s, want %s/cancelled", pushed.ID, pushed.Status, uuidString(task.ID))
	}
}

func TestCreateAgentNotifiesAgentUpserted(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, _, router := newUIHandler(t, pool, notifier)

	rec := postJSON(t, router, "/api/agents",
		`{"name":"ui-push-agent","max_concurrent_tasks":1}`)
	requireStatus(t, rec, http.StatusCreated)

	waitFor(func() bool { return len(notifier.agents) > 0 })
	if len(notifier.agents) != 1 {
		t.Fatalf("NotifyAgentUpserted calls = %d, want 1", len(notifier.agents))
	}
	if notifier.agents[0].Name != "ui-push-agent" {
		t.Fatalf("pushed agent name = %q, want ui-push-agent", notifier.agents[0].Name)
	}
}

// TestUpdateAgentNotifiesAgentUpserted pins the PATCH contract end to end:
// only the fields in the body change, the empty string clears, the push
// carries the same payload GET would return, and the DB row agrees.
func TestUpdateAgentNotifiesAgentUpserted(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, runtimeID := seedAgentRuntime(t, q, 2, 4)

	ctx := context.Background()
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{
		ID:          agentID,
		Model:       pgtype.Text{String: "old-model", Valid: true},
		Instruction: pgtype.Text{String: "old instruction", Valid: true},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	path := "/api/agents/" + uuidString(agentID)

	// 1. An empty object leaves every column as it is and still broadcasts.
	rec := requestJSON(t, router, http.MethodPatch, path, `{}`)
	requireStatus(t, rec, http.StatusOK)
	row, err := q.GetAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.Model.String != "old-model" || row.Instruction.String != "old instruction" || row.RuntimeID != runtimeID {
		t.Fatalf("empty PATCH changed the row: model=%q instruction=%q runtime=%s",
			row.Model.String, row.Instruction.String, uuidString(row.RuntimeID))
	}
	if len(notifier.agents) != 1 {
		t.Fatalf("NotifyAgentUpserted calls after empty PATCH = %d, want 1", len(notifier.agents))
	}

	// 2. A real update: new instruction, same model. The pushed payload must
	// match what the row now holds.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"instruction":"new instruction"}`)
	requireStatus(t, rec, http.StatusOK)
	body := decodeBody[agentResponse](t, rec)
	if body.Instruction == nil || *body.Instruction != "new instruction" {
		t.Fatalf("response instruction = %v, want "+"new instruction", body.Instruction)
	}
	if body.Model == nil || *body.Model != "old-model" {
		t.Fatalf("response model = %v, want old-model (absent from the PATCH)", body.Model)
	}
	if len(notifier.agents) != 2 {
		t.Fatalf("NotifyAgentUpserted calls = %d, want 2", len(notifier.agents))
	}
	pushed := notifier.agents[1]
	if pushed.Instruction == nil || *pushed.Instruction != "new instruction" || pushed.ID != body.ID {
		t.Fatalf("pushed payload %+v differs from the response %+v", pushed, body)
	}

	// 3. Clearing the instruction with "" must yield NULL, not ''.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"instruction":""}`)
	requireStatus(t, rec, http.StatusOK)
	body = decodeBody[agentResponse](t, rec)
	if body.Instruction != nil {
		t.Fatalf("cleared instruction still in response: %q", *body.Instruction)
	}
	row, err = q.GetAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.Instruction.Valid {
		t.Fatalf("instruction column = %q after clearing, want NULL", row.Instruction.String)
	}

	// 4. Unbinding the runtime: the regression this pins is the COALESCE
	// chain swallowing the NULL, so assert the column, not just the status.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"runtime_id":"","model":""}`)
	requireStatus(t, rec, http.StatusOK)
	body = decodeBody[agentResponse](t, rec)
	if body.RuntimeID != nil || body.Model != nil {
		t.Fatalf("unbind response still bound: runtime_id=%v model=%v", body.RuntimeID, body.Model)
	}
	row, err = q.GetAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.RuntimeID.Valid {
		t.Fatalf("runtime_id column = %s after unbind, want NULL", uuidString(row.RuntimeID))
	}
	if row.Model.Valid {
		t.Fatalf("model column = %q after clearing, want NULL", row.Model.String)
	}
	if len(notifier.agents) != 4 {
		t.Fatalf("NotifyAgentUpserted calls = %d, want 4", len(notifier.agents))
	}
}

func TestUpdateAgentRejectsBadInput(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 2, 4)

	tests := []struct {
		name string
		id   string
		body string
		want int
	}{
		{"unknown agent", uuid.NewString(), `{"name":"x"}`, http.StatusNotFound},
		{"malformed id", "not-a-uuid", `{}`, http.StatusBadRequest},
		{"blank name", uuidString(agentID), `{"name":"  "}`, http.StatusBadRequest},
		{"zero max_concurrent_tasks", uuidString(agentID), `{"max_concurrent_tasks":0}`, http.StatusBadRequest},
		{"malformed runtime_id", uuidString(agentID), `{"runtime_id":"nope"}`, http.StatusBadRequest},
		{"unknown runtime_id", uuidString(agentID), `{"runtime_id":"` + uuid.NewString() + `"}`, http.StatusBadRequest},
		{"invalid JSON", uuidString(agentID), `{`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := requestJSON(t, router, http.MethodPatch, "/api/agents/"+tt.id, tt.body)
			requireStatus(t, rec, tt.want)
		})
	}
	if len(notifier.agents) != 0 {
		t.Fatalf("NotifyAgentUpserted called %d times on rejected PATCHes, want 0", len(notifier.agents))
	}
}

// TestBuildSnapshotShape pins the first frame every UI connection receives:
// a ui:snapshot envelope whose payload carries tasks, runtimes, and agents.
func TestBuildSnapshotShape(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 4, 4)
	if _, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID: agentID,
		Source:  "api",
		Prompt:  "snapshot test",
		Cwd:     "/tmp",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	frame, err := h.buildSnapshot(context.Background())
	if err != nil {
		t.Fatalf("buildSnapshot: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("unmarshal snapshot frame: %v", err)
	}
	if msg.Type != protocol.EventUISnapshot {
		t.Fatalf("snapshot type = %q, want %q", msg.Type, protocol.EventUISnapshot)
	}
	var payload protocol.UISnapshotPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal snapshot payload: %v", err)
	}
	if len(payload.Tasks) < 1 {
		t.Fatal("snapshot payload tasks is empty, want at least the seeded task")
	}
	if payload.Runtimes == nil || payload.Agents == nil {
		t.Fatal("snapshot payload runtimes/agents must be non-nil arrays")
	}
}

func TestHandleUISubscribeValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	agentID, _ := seedAgentRuntime(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: agentID,
		Source:  "api",
		Prompt:  "subscribe test",
		Cwd:     "/tmp",
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	for seq := 1; seq <= 3; seq++ {
		content := fmt.Sprintf(
			`{"messages":[{"idempotency_key":"s%d","seq":%d,"type":"text","content":"m%d"}]}`,
			seq, seq, seq)
		rec := postJSON(t, router,
			"/api/daemon/tasks/"+uuidString(task.ID)+"/messages", content)
		requireStatus(t, rec, http.StatusOK)
		seeded := decodeBody[protocol.ReportTaskMessagesResponse](t, rec)
		if seeded.Created != 1 {
			t.Fatalf("seed seq=%d created = %d, want 1 — body: %s", seq, seeded.Created, rec.Body.String())
		}
	}

	if _, subErr := h.handleUISubscribe(ctx, "not-a-uuid", 1); subErr == nil {
		t.Fatal("expected an error for a non-UUID task id")
	}
	if _, subErr := h.handleUISubscribe(ctx, uuidString(task.ID), -1); !errors.Is(subErr, ErrInvalidAfterSeq) {
		t.Fatalf("after_seq=-1 err = %v, want ErrInvalidAfterSeq", subErr)
	}

	rows, err := h.handleUISubscribe(ctx, uuidString(task.ID), 1)
	if err != nil {
		t.Fatalf("handleUISubscribe: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows after after_seq=1: len = %d, want 2", len(rows))
	}
	prev := int32(1)
	for i, raw := range rows {
		var row struct {
			Seq int32 `json:"seq"`
		}
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatalf("unmarshal row %d: %v", i, err)
		}
		if row.Seq <= prev {
			t.Fatalf("rows not ascending by seq: %d then %d", prev, row.Seq)
		}
		prev = row.Seq
	}
}

// A failed attempt still burned tokens: FailTask must persist the reported
// usage into result (and nothing else), while a fail without usage leaves the
// column untouched.
func TestFailTaskPersistsUsage(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)
	ctx := context.Background()

	running := func(t *testing.T, prompt string) db.Task {
		t.Helper()
		task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: prompt, Cwd: "/tmp"})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		if _, execErr := pool.Exec(ctx,
			`UPDATE task SET status = 'dispatched', runtime_id = $1, dispatched_at = now() WHERE id = $2`,
			runtimeID, task.ID); execErr != nil {
			t.Fatalf("dispatch task: %v", execErr)
		}
		task, err = q.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if _, err := q.StartTaskForClaim(ctx, db.StartTaskForClaimParams{
			ID: task.ID, RuntimeID: runtimeID, DispatchedAt: task.DispatchedAt,
		}); err != nil {
			t.Fatalf("start task: %v", err)
		}
		return task
	}

	// 1. Fail with usage → result.usage persisted.
	task := running(t, "fail with usage")
	rec := postJSON(t, router,
		"/api/daemon/tasks/"+uuidString(task.ID)+"/fail",
		`{"error":"rate limited","failure_reason":"provider_quota","session_id":"sess-1","work_dir":"/repo","usage":[{"model":"m1","input":10,"output":2,"cache_read":3,"cache_write":0}]}`)
	requireStatus(t, rec, http.StatusOK)
	got, getErr := q.GetTask(ctx, task.ID)
	if getErr != nil {
		t.Fatalf("get task: %v", getErr)
	}
	if len(got.Result) == 0 {
		t.Fatal("result is empty, want usage JSON")
	}
	var result struct {
		Output    *string `json:"output"`
		SessionID string  `json:"session_id"`
		WorkDir   string  `json:"work_dir"`
		Usage     []struct {
			Model  string `json:"model"`
			Input  int64  `json:"input"`
			Output int64  `json:"output"`
		} `json:"usage"`
	}
	if unmarshalErr := json.Unmarshal(got.Result, &result); unmarshalErr != nil {
		t.Fatalf("decode result %s: %v", got.Result, unmarshalErr)
	}
	if result.Output != nil {
		t.Fatalf("result.output = %q, want absent on a failure", *result.Output)
	}
	if result.SessionID != "sess-1" || result.WorkDir != "/repo" {
		t.Fatalf("result session/work_dir = %q/%q", result.SessionID, result.WorkDir)
	}
	if len(result.Usage) != 1 || result.Usage[0].Model != "m1" || result.Usage[0].Input != 10 || result.Usage[0].Output != 2 {
		t.Fatalf("result.usage = %+v", result.Usage)
	}

	// 2. Fail without usage → result stays NULL (not "{}" or "null").
	task2 := running(t, "fail without usage")
	rec = postJSON(t, router,
		"/api/daemon/tasks/"+uuidString(task2.ID)+"/fail",
		`{"error":"boom","failure_reason":"agent_error"}`)
	requireStatus(t, rec, http.StatusOK)
	got, getErr = q.GetTask(ctx, task2.ID)
	if getErr != nil {
		t.Fatalf("get task2: %v", getErr)
	}
	if len(got.Result) != 0 {
		t.Fatalf("result = %s, want NULL when no usage was reported", got.Result)
	}
}
