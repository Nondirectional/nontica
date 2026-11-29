package service

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	db "nontica/pkg/db/generated"
)

// newTestPool connects to DATABASE_URL or skips the test. The schema must
// already be migrated (make migrate).
func newTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("DATABASE_URL not set; set it to a migrated Postgres to run claim tests")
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

// seedAgentRuntime creates one workspace, one agent bound to one online
// runtime, and one project under the workspace, with the given caps. Returns
// the workspace / agent / runtime / project ids. Everything is namespaced by
// a unique daemon id so parallel runs never share rows. agent.workspace_id
// and task.project_id / workspace_id are NOT NULL since migration 008, so
// every seed must create the ownership tree first.
func seedAgentRuntime(t *testing.T, q *db.Queries, agentCap, runtimeCap int32) (agentID, runtimeID pgtype.UUID) {
	_, agentID, runtimeID, _ = seedTree(t, q, agentCap, runtimeCap)
	return agentID, runtimeID
}

// seedTree is seedAgentRuntime plus the workspace and project ids the task
// seeds need. The root_path is a scratch path: existence is not a DB concern.
func seedTree(t *testing.T, q *db.Queries, agentCap, runtimeCap int32) (wsID, agentID, runtimeID, projectID pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().Format("150405.000000000")
	daemonID := "test-" + t.Name() + "-" + stamp
	ws, err := q.CreateWorkspace(ctx, "ws-"+daemonID)
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	t.Cleanup(func() {
		_ = q.DeleteAgentRuntime(context.Background(), daemonID)
		_ = q.DeleteWorkspace(context.Background(), ws.ID)
	})
	project, err := q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  ws.ID,
		Name:         "proj-" + stamp,
		RootPath:     "/tmp/nontica-svc-test-" + stamp,
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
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
	return ws.ID, agent.ID, runtime.ID, project.ID
}

func seedTask(t *testing.T, q *db.Queries, agentID pgtype.UUID, priority int32) db.Task {
	t.Helper()
	ctx := context.Background()
	// The task must belong to the same workspace as the agent (NOT NULL
	// columns + consistency trigger since 008). A per-task project keeps the
	// (workspace_id, root_path) unique index happy without callers having to
	// thread the tree through.
	agent, err := q.GetAgent(ctx, agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	project, err := q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  agent.WorkspaceID,
		Name:         "proj-task-" + time.Now().Format("150405.000000000") + "-" + agent.Name,
		RootPath:     "/tmp/nontica-svc-task-" + uuid.NewString(),
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     agentID,
		Source:      "api",
		Priority:    priority,
		Prompt:      "test prompt",
		Cwd:         project.RootPath,
		ProjectID:   project.ID,
		WorkspaceID: agent.WorkspaceID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return task
}

// seedTaskBackdated creates a seeded task and then rewinds its created_at so
// it is strictly older than any task seeded afterwards. ClaimNextTask orders
// by (priority DESC, created_at ASC, id ASC); same-microsecond created_at
// ties make the "oldest queued task wins" assertions in
// TestClaimTasksForRuntimes_RespectsAgentCap flaky, so the backdating makes
// the intended order deterministic. Set age to 0 to skip the rewind.
func seedTaskBackdated(t *testing.T, pool *pgxpool.Pool, q *db.Queries, agentID pgtype.UUID, priority int32, age time.Duration) db.Task {
	t.Helper()
	task := seedTask(t, q, agentID, priority)
	if age <= 0 {
		return task
	}
	_, err := pool.Exec(context.Background(),
		`UPDATE task SET created_at = now() - make_interval(secs => $1::double precision) WHERE id = $2`,
		age.Seconds(), task.ID)
	if err != nil {
		t.Fatalf("backdate task: %v", err)
	}
	got, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("reload task: %v", err)
	}
	return got
}

// TestClaimTasksForRuntimes_Concurrent is the double-claim guard: one queued
// task, two concurrent claimers, exactly one walks away with it. The advisory
// lock plus FOR UPDATE SKIP LOCKED are what make this hold; if either is
// removed the second claimer either blocks forever or claims the same row.
func TestClaimTasksForRuntimes_Concurrent(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	agentID, runtimeID := seedAgentRuntime(t, q, 1, 4)
	_ = seedTask(t, q, agentID, 0)

	const claimers = 2
	var got atomic.Int32
	var wg sync.WaitGroup
	errs := make([]error, claimers)
	for i := range claimers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			tasks, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtimeID)}, 1, 150)
			errs[i] = err
			got.Add(int32(len(tasks)))
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("claimer %d: %v", i, err)
		}
	}
	if got.Load() != 1 {
		t.Fatalf("claimed %d tasks across %d claimers, want exactly 1", got.Load(), claimers)
	}

	ctx := context.Background()
	agent, err := q.GetAgent(ctx, agentID)
	if err != nil {
		t.Fatal(err)
	}
	dispatched, err := q.ListTasks(ctx, db.ListTasksParams{
		WorkspaceID: agent.WorkspaceID,
		Status:      pgtype.Text{String: "dispatched", Valid: true},
		Lim:         10,
		Off:         0,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Only this test's task can be dispatched by its runtime, but other tests
	// in the same database may leave their own rows behind.
	var mine int
	for _, task := range dispatched {
		if task.AgentID == agentID {
			mine++
		}
	}
	if mine != 1 {
		t.Fatalf("dispatched rows for this agent = %d, want 1", mine)
	}
}

// TestClaimTasksForRuntimes_RespectsAgentCap verifies the agent-level cap: with
// max_concurrent_tasks=1 a second queued task must stay queued while the first
// is dispatched, and become claimable once the first completes.
func TestClaimTasksForRuntimes_RespectsAgentCap(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	agentID, runtimeID := seedAgentRuntime(t, q, 1, 4)
	// The first task is backdated so it sorts strictly before the second one:
	// ClaimNextTask orders by created_at ASC and same-microsecond ties made
	// "claimed task is not the oldest queued one" flaky.
	first := seedTaskBackdated(t, pool, q, agentID, 0, 30*time.Second)
	second := seedTask(t, q, agentID, 0)

	ctx := context.Background()
	tasks, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtimeID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("first claim returned %d tasks, want 1 (agent cap)", len(tasks))
	}
	if tasks[0].ID != first.ID {
		t.Fatalf("claimed task is not the oldest queued one")
	}

	// Move the first task to running, then complete it so the agent slot frees up.
	if _, startErr := q.StartTaskForClaim(ctx, db.StartTaskForClaimParams{
		ID:           first.ID,
		RuntimeID:    runtimeID,
		DispatchedAt: tasks[0].DispatchedAt,
	}); startErr != nil {
		t.Fatal(startErr)
	}
	if _, completeErr := q.CompleteTask(ctx, db.CompleteTaskParams{
		ID:        first.ID,
		SessionID: "s",
		WorkDir:   "/tmp",
	}); completeErr != nil {
		t.Fatal(completeErr)
	}
	tasks, err = svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtimeID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != second.ID {
		t.Fatalf("second claim returned %+v, want the remaining queued task", tasks)
	}
}

// TestClaimTasksForRuntimes_OfflineRuntimeGetsNothing: once the runtime is
// marked offline the claim predicate must reject every task, even though the
// queue is non-empty. This is what keeps a dead daemon from being handed work.
func TestClaimTasksForRuntimes_OfflineRuntimeGetsNothing(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)
	seedTask(t, q, agentID, 0)

	if _, err := pool.Exec(context.Background(),
		`UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, runtimeID); err != nil {
		t.Fatal(err)
	}
	tasks, err := svc.ClaimTasksForRuntimes(context.Background(), []string{uuidString(runtimeID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("offline runtime claimed %d tasks, want 0", len(tasks))
	}
}

// TestClaimTasksForRuntimes_StaleRuntimeGetsNothing: last_seen_at older than
// the freshness window is treated like offline even if status still says
// online (the sweeper has not run yet).
func TestClaimTasksForRuntimes_StaleRuntimeGetsNothing(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)
	seedTask(t, q, agentID, 0)

	if _, err := pool.Exec(context.Background(),
		`UPDATE agent_runtime SET last_seen_at = now() - interval '10 minutes' WHERE id = $1`, runtimeID); err != nil {
		t.Fatal(err)
	}
	tasks, err := svc.ClaimTasksForRuntimes(context.Background(), []string{uuidString(runtimeID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Fatalf("stale runtime claimed %d tasks, want 0", len(tasks))
	}
}

// TestClaimTasksForRuntimes_RuntimeCapAcrossAgents: the runtime cap counts
// dispatched+running across all agents on that runtime, not per agent.
func TestClaimTasksForRuntimes_RuntimeCapAcrossAgents(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	daemonID := "test-" + t.Name() + "-" + time.Now().Format("150405.000000000")
	runtime, err := q.UpsertAgentRuntime(ctx, db.UpsertAgentRuntimeParams{
		DaemonID:           daemonID,
		Provider:           "pi",
		MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	ws, wsErr := q.CreateWorkspace(ctx, "ws-"+daemonID)
	if wsErr != nil {
		t.Fatal(wsErr)
	}
	t.Cleanup(func() {
		_ = q.DeleteAgentRuntime(context.Background(), daemonID)
		_ = q.DeleteWorkspace(context.Background(), ws.ID)
	})
	var agentIDs []pgtype.UUID
	for range 3 {
		agent, agentErr := q.CreateAgent(ctx, db.CreateAgentParams{
			WorkspaceID:        ws.ID,
			Name:               "a-" + daemonID,
			Provider:           "pi",
			RuntimeID:          runtime.ID,
			MaxConcurrentTasks: 1,
		})
		if agentErr != nil {
			t.Fatal(agentErr)
		}
		agentIDs = append(agentIDs, agent.ID)
	}
	for _, id := range agentIDs {
		seedTask(t, q, id, 0)
	}

	tasks, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtime.ID)}, 10, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("runtime cap 2 but claimed %d tasks, want 2", len(tasks))
	}
}

// testDSN reads the test database URL. TEST_DATABASE_URL wins so a developer
// can point the suite at a scratch database without touching DATABASE_URL.
func testDSN() string {
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return os.Getenv("DATABASE_URL")
}

func uuidString(id pgtype.UUID) string {
	return uuid.UUID(id.Bytes).String()
}

// TestReclaimStaleActiveTasks is the orphan-recovery safety net: a task stuck
// in 'dispatched' past the start window is only reclaimed once its runtime is
// offline (or its heartbeat is stale). A healthy runtime must keep the task
// untouched no matter how old the claim is.
func TestReclaimStaleActiveTasks(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)
	seedTask(t, q, agentID, 0)
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtimeID)}, 1, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed %d tasks, want 1", len(claimed))
	}
	taskID := claimed[0].ID

	// The claim response was lost: the task is still dispatched ten minutes on.
	if _, execErr := pool.Exec(ctx,
		`UPDATE task SET dispatched_at = now() - interval '10 minutes' WHERE id = $1`, taskID); execErr != nil {
		t.Fatal(execErr)
	}

	params := db.ReclaimStaleActiveTasksParams{
		DispatchedStaleSecs: 300,
		RunningStaleSecs:    150,
		StaleSecs:           150,
		MaxPerTick:          500,
	}

	// Healthy runtime: the task's own heartbeat is fresh, so it must survive.
	reclaimed, err := q.ReclaimStaleActiveTasks(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range reclaimed {
		if task.ID == taskID {
			t.Fatalf("reclaimed a task of a healthy runtime")
		}
	}

	// Dead runtime: the same row is now orphaned and must be failed as
	// runtime_offline so the retry path can pick it up.
	if _, execErr := pool.Exec(ctx,
		`UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, runtimeID); execErr != nil {
		t.Fatal(execErr)
	}
	reclaimed, err = q.ReclaimStaleActiveTasks(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	var found *db.Task
	for i := range reclaimed {
		if reclaimed[i].ID == taskID {
			found = &reclaimed[i]
		}
	}
	if found == nil {
		t.Fatalf("stale task was not reclaimed: %+v", reclaimed)
	}
	if found.Status != "failed" {
		t.Fatalf("reclaimed task status = %q, want failed", found.Status)
	}
	if found.FailureReason.String != "runtime_offline" {
		t.Fatalf("reclaimed task failure_reason = %q, want runtime_offline", found.FailureReason.String)
	}

	// A reclaimed run is retryable: the sweeper expects a child to be queued.
	child, err := svc.RetryFailedTask(ctx, *found)
	if err != nil {
		t.Fatal(err)
	}
	if child == nil {
		t.Fatal("no retry queued for a runtime_offline failure")
	}
	if child.Attempt != 2 {
		t.Fatalf("retry attempt = %d, want 2", child.Attempt)
	}
}

// TestFailActiveTasksForRuntime covers the daemon restart path: whatever a
// previous daemon process left in flight on its runtime is failed as
// runtime_recovery and retried, because nothing else can still be running it.
func TestFailActiveTasksForRuntime(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	agentID, runtimeID := seedAgentRuntime(t, q, 4, 4)
	seedTask(t, q, agentID, 0)
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(runtimeID)}, 1, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed %d tasks, want 1", len(claimed))
	}
	taskID := claimed[0].ID

	failed, err := q.FailActiveTasksForRuntime(ctx, runtimeID)
	if err != nil {
		t.Fatal(err)
	}
	var found *db.Task
	for i := range failed {
		if failed[i].ID == taskID {
			found = &failed[i]
		}
	}
	if found == nil {
		t.Fatalf("active task was not failed by runtime recovery: %+v", failed)
	}
	if found.Status != "failed" || found.FailureReason.String != "runtime_recovery" {
		t.Fatalf("recovered task = status %q reason %q, want failed/runtime_recovery",
			found.Status, found.FailureReason.String)
	}

	child, err := svc.RetryFailedTask(ctx, *found)
	if err != nil {
		t.Fatal(err)
	}
	if child == nil {
		t.Fatal("no retry queued for a runtime_recovery failure")
	}

	// A cancelled task must never produce a retry child.
	if _, execErr := pool.Exec(ctx,
		`UPDATE task SET cancel_requested_at = now(), status = 'failed', failure_reason = 'runtime_recovery' WHERE id = $1`,
		child.ID); execErr != nil {
		t.Fatal(execErr)
	}
	cancelled, err := q.GetTask(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := svc.RetryFailedTask(ctx, cancelled)
	if err != nil {
		t.Fatal(err)
	}
	if retry != nil {
		t.Fatalf("cancelled task queued a retry %s", uuidString(retry.ID))
	}
}

// TestCreateRetryTaskCarriesProject pins the retry-child derivation (AC1):
// the child copies project_id / workspace_id / cwd from the parent, so a
// retry reruns in the same project directory for the same workspace.
func TestCreateRetryTaskCarriesProject(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	_, agentID, _, projectID := seedTree(t, q, 4, 4)
	project, err := q.GetProject(ctx, projectID)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     agentID,
		Source:      "api",
		Prompt:      "retry carries project",
		Cwd:         project.RootPath,
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Make the parent a retryable failure.
	if _, errExec := pool.Exec(ctx,
		`UPDATE task SET status = 'failed', completed_at = now(), error = 'boom', failure_reason = 'timeout'
		 WHERE id = $1`, parent.ID); errExec != nil {
		t.Fatal(errExec)
	}
	failed, err := q.GetTask(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}

	child, err := svc.RetryFailedTask(ctx, failed)
	if err != nil {
		t.Fatal(err)
	}
	if child == nil {
		t.Fatal("no retry child queued for a timeout failure")
	}
	if child.ProjectID != parent.ProjectID || child.WorkspaceID != parent.WorkspaceID {
		t.Fatalf("retry child project/workspace = %s/%s, want %s/%s",
			uuidString(child.ProjectID), uuidString(child.WorkspaceID),
			uuidString(parent.ProjectID), uuidString(parent.WorkspaceID))
	}
	if child.Cwd != parent.Cwd {
		t.Fatalf("retry child cwd = %q, want %q", child.Cwd, parent.Cwd)
	}
}
