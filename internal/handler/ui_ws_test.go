package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/protocol"
	"nontica/internal/service"
	"nontica/internal/uiws"
	db "nontica/pkg/db/generated"
)

// fakeNotifier records every Notifier call so assertions can inspect what the
// handlers pushed. Entity frames are keyed by the workspace they were routed
// to (since 11-29-workspace-project).
type fakeNotifier struct {
	mu sync.Mutex
	// seq is a monotonic frame counter recorded next to agent / project
	// frames so a test can assert the cross-type ORDER (agent re-broadcasts
	// must precede ui:project_deleted, 12-08) — the typed slices alone lose it.
	seq            int
	tasks          []taskResponse
	taskWorkspaces []string
	messageCalls   []struct {
		taskID string
		msgs   []messageResponse
	}
	runtimes               []runtimeResponse
	agents                 []agentResponse
	agentWorkspaces        []string
	agentSeqs              []int
	deletedAgents          []string
	deletedAgentWorkspaces []string
	issues                 []issueResponse
	issueWorkspaces        []string
	deletedIssues          []string
	workspaces             []workspaceResponse
	deletedWorkspaces      []string
	projects               []projectResponse
	deletedProjects        []string
	deletedProjectSeqs     []int
	conversations          []conversationResponse
	followupCalls          []followupCall
	comments               []commentCall
	contextUsages          []contextUsageCall
	commandRequests        []commandRequestCall
	commandPushes          []commandPushCall
	supplementHints        []string
}

// commandRequestCall records one RequestCommands push (12-13-composer-slash-
// commands): the runtime the request was routed to ("" = broadcast) and the
// agent snapshot that travelled with it.
type commandRequestCall struct {
	runtimeID string
	payload   protocol.DaemonRequestCommandsPayload
}

// commandPushCall records one NotifyCommands frame: the routing workspace and
// the catalog payload.
type commandPushCall struct {
	workspaceID string
	payload     protocol.UICommandsPayload
}

// contextUsageCall records one NotifyContextUsage push
// (12-13-context-usage-ring): the routing workspace and the sample frame.
type contextUsageCall struct {
	workspaceID string
	payload     protocol.UIContextUsagePayload
}

// commentCall records one NotifyIssueComment push (12-03-issue-as-thread).
type commentCall struct {
	workspaceID string
	issueID     string
	comment     commentResponse
}

// followupCall records one NotifyFollowupSuggestions call: the routing
// workspace, the turn and the list pushed (12-01-chat-followup-suggestions).
type followupCall struct {
	workspaceID string
	taskID      string
	suggestions []protocol.FollowupSuggestion
}

func (f *fakeNotifier) NotifyTaskAvailable(string, string) {}
func (f *fakeNotifier) NotifyTaskCancelled(string, string) {}
func (f *fakeNotifier) NotifyTaskSupplement(_ string, taskID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.supplementHints = append(f.supplementHints, taskID)
}
func (f *fakeNotifier) NotifyTaskUpserted(workspaceID string, task taskResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taskWorkspaces = append(f.taskWorkspaces, workspaceID)
	f.tasks = append(f.tasks, task)
}
func (f *fakeNotifier) NotifyTaskMessages(workspaceID, taskID string, msgs []messageResponse) {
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
func (f *fakeNotifier) NotifyAgentUpserted(workspaceID string, a agentResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.agentWorkspaces = append(f.agentWorkspaces, workspaceID)
	f.agentSeqs = append(f.agentSeqs, f.seq)
	f.agents = append(f.agents, a)
}
func (f *fakeNotifier) NotifyAgentDeleted(workspaceID, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedAgentWorkspaces = append(f.deletedAgentWorkspaces, workspaceID)
	f.deletedAgents = append(f.deletedAgents, id)
}
func (f *fakeNotifier) NotifyIssueUpserted(workspaceID string, issue issueResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issueWorkspaces = append(f.issueWorkspaces, workspaceID)
	f.issues = append(f.issues, issue)
}
func (f *fakeNotifier) issueCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.issues)
}
func (f *fakeNotifier) NotifyIssueDeleted(workspaceID, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedIssues = append(f.deletedIssues, id)
}
func (f *fakeNotifier) RequestCommands(runtimeID string, payload protocol.DaemonRequestCommandsPayload) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commandRequests = append(f.commandRequests, commandRequestCall{runtimeID: runtimeID, payload: payload})
}

func (f *fakeNotifier) NotifyCommands(workspaceID string, payload protocol.UICommandsPayload) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commandPushes = append(f.commandPushes, commandPushCall{workspaceID: workspaceID, payload: payload})
}

func (f *fakeNotifier) commandRequestsSnapshot() []commandRequestCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]commandRequestCall(nil), f.commandRequests...)
}

func (f *fakeNotifier) commandPushesSnapshot() []commandPushCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]commandPushCall(nil), f.commandPushes...)
}

func (f *fakeNotifier) NotifyWorkspaceUpserted(ws workspaceResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaces = append(f.workspaces, ws)
}
func (f *fakeNotifier) NotifyWorkspaceDeleted(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletedWorkspaces = append(f.deletedWorkspaces, id)
}
func (f *fakeNotifier) NotifyProjectUpserted(p projectResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.projects = append(f.projects, p)
}
func (f *fakeNotifier) NotifyProjectDeleted(id, workspaceID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.deletedProjectSeqs = append(f.deletedProjectSeqs, f.seq)
	f.deletedProjects = append(f.deletedProjects, id)
}
func (f *fakeNotifier) NotifyConversationUpserted(_ string, c conversationResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.conversations = append(f.conversations, c)
}
func (f *fakeNotifier) NotifyFollowupSuggestions(workspaceID, taskID string, suggestions []protocol.FollowupSuggestion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.followupCalls = append(f.followupCalls, followupCall{workspaceID, taskID, suggestions})
}

func (f *fakeNotifier) NotifyContextUsage(workspaceID string, payload protocol.UIContextUsagePayload) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.contextUsages = append(f.contextUsages, contextUsageCall{workspaceID, payload})
}

// contextUsageCallsSnapshot returns the recorded NotifyContextUsage pushes.
func (f *fakeNotifier) contextUsageCallsSnapshot() []contextUsageCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contextUsageCall(nil), f.contextUsages...)
}

func (f *fakeNotifier) NotifyIssueComment(workspaceID, issueID string, comment commentResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments = append(f.comments, commentCall{workspaceID, issueID, comment})
}

// followupCallsSnapshot returns the recorded NotifyFollowupSuggestions calls.
func (f *fakeNotifier) followupCallsSnapshot() []followupCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]followupCall(nil), f.followupCalls...)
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

// testEnv bundles one isolated workspace / runtime / agent / project so tests
// never share rows (the seed ids are unique per test + timestamp).
type testEnv struct {
	WS        db.Workspace
	RuntimeID pgtype.UUID
	Agent     db.Agent
	Project   db.Project
}

// seedEnv seeds the full ownership tree: workspace → agent (+runtime) and
// workspace → project (root_path is a unique scratch directory under /tmp;
// existence is deliberately not required).
func seedEnv(t *testing.T, q *db.Queries, agentCap, runtimeCap int32) testEnv {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().Format("150405.000000000")
	daemonID := "test-" + t.Name() + "-" + stamp

	ws, err := q.CreateWorkspace(ctx, "ws-"+daemonID)
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	// Deleting the workspace cascades to its agents / projects / tasks /
	// issues / transcripts, so the shared dev database does not accumulate
	// one row tree per test run. agent_runtime has no FK to workspace, so the
	// seeded runtime is removed explicitly through DeleteAgentRuntime.
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = q.DeleteAgentRuntime(cctx, daemonID)
		_ = q.DeleteWorkspace(cctx, ws.ID)
	})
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
		WorkspaceID:        ws.ID,
		Name:               "test-agent-" + daemonID,
		Provider:           "pi",
		RuntimeID:          runtime.ID,
		MaxConcurrentTasks: agentCap,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	project, err := q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  ws.ID,
		Name:         "proj-" + stamp,
		RootPath:     fmt.Sprintf("/tmp/nontica-test-%s", stamp),
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return testEnv{WS: db.Workspace{
		ID:        ws.ID,
		Name:      ws.Name,
		CreatedAt: ws.CreatedAt,
		UpdatedAt: ws.UpdatedAt,
	}, RuntimeID: runtime.ID, Agent: db.Agent{
		ID:                 agent.ID,
		Name:               agent.Name,
		RuntimeID:          agent.RuntimeID,
		MaxConcurrentTasks: agent.MaxConcurrentTasks,
		WorkspaceID:        agent.WorkspaceID,
	}, Project: db.Project{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
		Name:        project.Name,
		RootPath:    project.RootPath,
	}}
}

// newUIHandler builds a Handler around the pool with the fake notifier
// injected through the exported field (New wires a noop, which would hide the
// calls under test), plus a chi router mounting the workspace-scoped human
// routes and the daemon endpoints the tests exercise — the same paths
// cmd/server registers.
func newUIHandler(t *testing.T, pool *pgxpool.Pool, notifier *fakeNotifier) (*Handler, *db.Queries, http.Handler) {
	t.Helper()
	cfg := config.Config{HumanToken: "test-human", DaemonToken: "test-daemon", RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}
	h := &Handler{
		DB:       db.New(pool),
		Svc:      service.New(pool),
		Cfg:      cfg,
		Notifier: notifier,
	}
	r := chi.NewRouter()
	r.Get("/api/workspaces", h.ListWorkspaces)
	r.Post("/api/workspaces", h.CreateWorkspace)
	r.Route("/api/workspaces/{workspace_id}", func(r chi.Router) {
		r.Use(h.RequireWorkspace)
		r.Get("/", h.GetWorkspaceHandler)
		r.Patch("/", h.UpdateWorkspace)
		r.Delete("/", h.DeleteWorkspace)
		r.Get("/projects", h.ListProjects)
		r.Post("/projects", h.CreateProject)
		r.Get("/projects/{id}", h.GetProjectHandler)
		r.Patch("/projects/{id}", h.UpdateProject)
		r.Delete("/projects/{id}", h.DeleteProject)
		r.Post("/agents", h.CreateAgent)
		r.Post("/agents/nino", h.BootstrapNino)
		r.Patch("/agents/{id}", h.UpdateAgent)
		r.Delete("/agents/{id}", h.DeleteAgent)
		r.Get("/agents", h.ListAgents)
		r.Get("/runtimes", h.ListRuntimes)
		r.Post("/tasks", h.CreateTask)
		r.Get("/tasks", h.ListTasks)
		r.Get("/tasks/{id}", h.GetTask)
		r.Delete("/tasks/{id}", h.ArchiveTask)
		r.Post("/tasks/{id}/restore", h.RestoreTask)
		r.Get("/tasks/{id}/messages", h.ListTaskMessages)
		r.Post("/tasks/{id}/cancel", h.CancelTask)
		r.Post("/tasks/{id}/steer", h.SteerTask)
		r.Post("/issues", h.CreateIssue)
		r.Get("/issues", h.ListIssues)
		r.Get("/issues/{id}", h.GetIssue)
		r.Patch("/issues/{id}", h.UpdateIssue)
		r.Delete("/issues/{id}", h.DeleteIssue)
		r.Post("/issues/{id}/runs", h.CreateIssueRun)
		r.Post("/issues/{id}/comments", h.CreateComment)
		r.Get("/issues/{id}/comments", h.ListIssueComments)
		r.Post("/conversations", h.CreateConversation)
		r.Get("/conversations", h.ListConversations)
		r.Get("/conversations/{id}", h.GetConversation)
		r.Patch("/conversations/{id}", h.UpdateConversation)
		r.Delete("/conversations/{id}", h.ArchiveConversation)
		r.Post("/conversations/{id}/restore", h.RestoreConversation)
		r.Get("/conversations/{id}/session", h.GetExecutionSession)
		r.Post("/conversations/{id}/session/restart", h.RestartExecutionSession)
		r.Get("/issues/{id}/sessions/{agent_id}", h.GetExecutionSession)
		r.Post("/issues/{id}/sessions/{agent_id}/restart", h.RestartExecutionSession)
		r.Post("/conversations/{id}/messages", h.SendMessage)
		r.Get("/conversations/{id}/messages", h.ConversationMessages)
		r.Get("/commands", h.ListCommands)
		r.Post("/commands/refresh", h.RefreshCommands)
	})
	r.Post("/api/daemon/tasks/{id}/codex-thread", h.CheckpointCodexThread)
	r.Post("/api/daemon/tasks/{id}/start", h.StartTask)
	r.Post("/api/daemon/tasks/{id}/complete", h.CompleteTask)
	r.Get("/api/daemon/tasks/{id}/followup_context", h.FollowupContext)
	r.Post("/api/daemon/tasks/{id}/followup_suggestions", h.ReportFollowupSuggestions)
	r.Post("/api/daemon/tasks/{id}/conversation_title", h.ReportConversationTitle)
	r.Post("/api/daemon/tasks/{id}/context_usage", h.ReportTaskContextUsage)
	r.Post("/api/daemon/runtime-commands", h.ReportRuntimeCommands)
	r.Post("/api/daemon/tasks/{id}/cancel-ack", h.AckTaskCancelled)
	r.Post("/api/daemon/tasks/{id}/supplements/claim", h.ClaimTaskSupplements)
	r.Post("/api/daemon/tasks/claim", h.ClaimTasks)
	r.Post("/api/daemon/tasks/{id}/messages", h.ReportTaskMessages)
	r.Post("/api/daemon/tasks/{id}/fail", h.FailTask)
	return h, db.New(pool), r
}

// wsPrefix is the workspace-scoped route prefix of env.
func wsPrefix(env testEnv) string {
	return "/api/workspaces/" + uuidString(env.WS.ID)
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
	env := seedEnv(t, q, 4, 4)

	rec := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"ui push test","project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(env.Agent.ID)))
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
	env := seedEnv(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "msg idempotency test",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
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
	env := seedEnv(t, q, 4, 4)
	runtimeID := env.RuntimeID

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "fail retry push test",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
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
	env := seedEnv(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "cancel push test",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	rec := postJSON(t, router, wsPrefix(env)+"/tasks/"+uuidString(task.ID)+"/cancel", "")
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
	_, q, router := newUIHandler(t, pool, notifier)

	env := seedEnv(t, q, 1, 1)
	rec := postJSON(t, router, wsPrefix(env)+"/agents",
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
	env := seedEnv(t, q, 2, 4)
	agentID, runtimeID := env.Agent.ID, env.RuntimeID

	ctx := context.Background()
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{
		ID:          agentID,
		Model:       pgtype.Text{String: "old-model", Valid: true},
		Instruction: pgtype.Text{String: "old instruction", Valid: true},
	}); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	path := wsPrefix(env) + "/agents/" + uuidString(agentID)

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
	env := seedEnv(t, q, 2, 4)
	agentID := env.Agent.ID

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
			rec := requestJSON(t, router, http.MethodPatch, wsPrefix(env)+"/agents/"+tt.id, tt.body)
			requireStatus(t, rec, tt.want)
		})
	}
	if len(notifier.agents) != 0 {
		t.Fatalf("NotifyAgentUpserted called %d times on rejected PATCHes, want 0", len(notifier.agents))
	}
}

// TestBuildSnapshotShape pins the first frame every UI connection receives:
// a ui:snapshot envelope whose payload carries the workspace id, tasks,
// runtimes, agents, issues, projects.
func TestBuildSnapshotShape(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	if _, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "snapshot test",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	frame, err := h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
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
	if payload.WorkspaceID != uuidString(env.WS.ID) {
		t.Fatalf("snapshot workspace_id = %q, want %q", payload.WorkspaceID, uuidString(env.WS.ID))
	}
	if len(payload.Tasks) != 1 {
		t.Fatalf("snapshot payload tasks = %d rows, want exactly the seeded task (workspace-scoped)", len(payload.Tasks))
	}
	if payload.Runtimes == nil || payload.Agents == nil || payload.Projects == nil {
		t.Fatal("snapshot payload runtimes/agents/projects must be non-nil arrays")
	}
	if len(payload.Agents) != 1 || len(payload.Projects) != 1 {
		t.Fatalf("snapshot agents/projects = %d/%d, want 1/1 (workspace-scoped)", len(payload.Agents), len(payload.Projects))
	}
}

func TestHandleUISubscribeValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	ctx := context.Background()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "subscribe test",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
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
	wid := uuidString(env.WS.ID)

	if _, subErr := h.handleUISubscribe(ctx, wid, "not-a-uuid", 1); subErr == nil {
		t.Fatal("expected an error for a non-UUID task id")
	}
	if _, subErr := h.handleUISubscribe(ctx, wid, uuidString(task.ID), -1); !errors.Is(subErr, ErrInvalidAfterSeq) {
		t.Fatalf("after_seq=-1 err = %v, want ErrInvalidAfterSeq", subErr)
	}

	rows, err := h.handleUISubscribe(ctx, wid, uuidString(task.ID), 1)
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
	env := seedEnv(t, q, 4, 4)
	agentID, runtimeID := env.Agent.ID, env.RuntimeID
	ctx := context.Background()

	running := func(t *testing.T, prompt string) db.Task {
		t.Helper()
		task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: prompt, Cwd: env.Project.RootPath, ProjectID: env.Project.ID, WorkspaceID: env.WS.ID})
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

// TestNotifyConversationUpsertedFrameShape pins the ui:conversation wire
// shape end to end: HubNotifier wraps the row in protocol.UIConversationPayload
// ({"conversation": {...}}) exactly like ui:workspace / ui:project, and a
// client subscribed to the conversation's workspace receives the frame. An
// unwrapped payload silently breaks the desktop — its ws client reads
// payload.conversation, gets undefined, and the new row never lands in the
// store: the sidebar shows nothing until a manual refresh (12-08 bug).
func TestNotifyConversationUpsertedFrameShape(t *testing.T) {
	pool := newTestPool(t)

	// A real hub behind an httptest server, one client subscribed to the
	// workspace via WithWorkspaceID — same harness shape as the uiws tests,
	// but driving HubNotifier so the assertion covers the wire bytes it emits.
	hub := uiws.NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	hub.SetSnapshotFunc(func(_ context.Context, _ string) ([]byte, error) {
		return json.Marshal(protocol.Message{
			Type:    protocol.EventUISnapshot,
			Payload: mustMarshalRaw(protocol.UISnapshotPayload{WorkspaceID: "ws-a"}),
		})
	})
	var upgraded atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(uiws.WithWorkspaceID(r.Context(), "ws-a"))
		upgraded.Store(hub.HandleWebSocket(w, r))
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

	// The path under test: a committed conversation row reaching the hub.
	notifier := NewHubNotifier(nil, hub)
	notifier.NotifyConversationUpserted("ws-a", conversationResponse{
		ID:          "conv-1",
		Provider:    "codex",
		WorkspaceID: "ws-a",
		AgentID:     "agent-1",
		Title:       "新建对话",
		CreatedAt:   "2025-12-08T00:00:00Z",
		UpdatedAt:   "2025-12-08T00:00:00Z",
	})

	msg := mustReadWsFrame(t, conn)
	// Skip the leading snapshot; the conversation frame follows it.
	if msg.Type == protocol.EventUISnapshot {
		msg = mustReadWsFrame(t, conn)
	}
	if msg.Type != protocol.EventUIConversation {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUIConversation)
	}
	// The desktop reads payload.conversation — the envelope the wire
	// contract (shared/protocol.ts UIConversationPayload) requires.
	var payload protocol.UIConversationPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload %s: %v", msg.Payload, err)
	}
	var row conversationResponse
	if err := json.Unmarshal(payload.Conversation, &row); err != nil {
		t.Fatalf("unmarshal conversation row %s: %v", payload.Conversation, err)
	}
	if row.Provider != "codex" || row.ID != "conv-1" || row.WorkspaceID != "ws-a" || row.Title != "新建对话" {
		t.Fatalf("conversation row = %+v", row)
	}
	_ = pool
}

// TestNotifyFollowupSuggestionsFrameShape pins the ui:followup_suggestions
// wire shape (12-01-chat-followup-suggestions): HubNotifier wraps the list in
// protocol.UIFollowupSuggestionsPayload ({"task_id", "followup_suggestions":
// [{"label", "prompt"}]}) and only the turn's workspace receives it. An
// unwrapped or differently-keyed payload silently breaks the desktop store,
// which reads payload.task_id and payload.followup_suggestions.
func TestNotifyFollowupSuggestionsFrameShape(t *testing.T) {
	hub := uiws.NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	hub.SetSnapshotFunc(func(_ context.Context, _ string) ([]byte, error) {
		return json.Marshal(protocol.Message{
			Type:    protocol.EventUISnapshot,
			Payload: mustMarshalRaw(protocol.UISnapshotPayload{WorkspaceID: "ws-a"}),
		})
	})
	var upgraded atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(uiws.WithWorkspaceID(r.Context(), "ws-a"))
		upgraded.Store(hub.HandleWebSocket(w, r))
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

	// The path under test: a stored list reaching the hub for its workspace.
	notifier := NewHubNotifier(nil, hub)
	notifier.NotifyFollowupSuggestions("ws-a", "task-1", []protocol.FollowupSuggestion{
		{Label: "为什么", Prompt: "为什么选这个方案？"},
		{Label: "风险", Prompt: "这个方案有哪些风险？"},
	})

	msg := mustReadWsFrame(t, conn)
	if msg.Type == protocol.EventUISnapshot {
		msg = mustReadWsFrame(t, conn)
	}
	if msg.Type != protocol.EventUIFollowupSuggestions {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUIFollowupSuggestions)
	}
	// Decode the wire bytes twice: once typed (what Go consumers use) and
	// once generic, to pin the key names the desktop store reads.
	var payload protocol.UIFollowupSuggestionsPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload %s: %v", msg.Payload, err)
	}
	if payload.TaskID != "task-1" || len(payload.FollowupSuggestions) != 2 {
		t.Fatalf("payload = %+v", payload)
	}
	if payload.FollowupSuggestions[0].Label != "为什么" || payload.FollowupSuggestions[0].Prompt != "为什么选这个方案？" {
		t.Fatalf("suggestion[0] = %+v", payload.FollowupSuggestions[0])
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(msg.Payload, &generic); err != nil {
		t.Fatalf("unmarshal generic payload %s: %v", msg.Payload, err)
	}
	if _, ok := generic["task_id"]; !ok {
		t.Fatalf("payload lacks task_id: %s", msg.Payload)
	}
	var list []map[string]string
	if err := json.Unmarshal(generic["followup_suggestions"], &list); err != nil || len(list) != 2 {
		t.Fatalf("followup_suggestions is not an array of objects: %s (%v)", generic["followup_suggestions"], err)
	}
	if list[1]["label"] != "风险" || list[1]["prompt"] != "这个方案有哪些风险？" {
		t.Fatalf("suggestion[1] = %+v", list[1])
	}
}

// mustReadWsFrame reads and decodes one data frame from a test websocket.
func mustReadWsFrame(t *testing.T, conn *websocket.Conn) protocol.Message {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal frame %s: %v", raw, err)
	}
	return msg
}
