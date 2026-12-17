package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

type providerFixture struct {
	wsID      pgtype.UUID
	projectID pgtype.UUID
	daemonID  string
	provider  string
	runtime   db.AgentRuntime
	agent     db.Agent
}

func seedProviderFixture(t *testing.T, q *db.Queries, provider string, runtimeCap, agentCap int32) *providerFixture {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().Format("150405.000000000") + "-" + uuid.NewString()[:8]
	daemonID := "test-provider-" + provider + "-" + stamp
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
		Name:         "project-" + daemonID,
		RootPath:     "/tmp/nontica-provider-test-" + stamp,
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	runtime, err := q.UpsertAgentRuntime(ctx, db.UpsertAgentRuntimeParams{
		DaemonID:           daemonID,
		Provider:           provider,
		DeviceName:         pgtype.Text{String: "test", Valid: true},
		CliVersion:         pgtype.Text{String: "test", Valid: true},
		MaxConcurrentTasks: runtimeCap,
	})
	if err != nil {
		t.Fatalf("upsert runtime: %v", err)
	}
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID:        ws.ID,
		ProjectID:          project.ID,
		Name:               "agent-" + daemonID,
		Provider:           provider,
		RuntimeID:          runtime.ID,
		MaxConcurrentTasks: agentCap,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	return &providerFixture{
		wsID:      ws.ID,
		projectID: project.ID,
		daemonID:  daemonID,
		provider:  provider,
		runtime:   runtime,
		agent:     agent,
	}
}

func (f *providerFixture) seedTask(t *testing.T, q *db.Queries, model string) db.Task {
	t.Helper()
	task, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID:     f.agent.ID,
		Source:      "api",
		Priority:    0,
		Prompt:      "provider routing test",
		Cwd:         "/tmp/nontica-provider-test",
		Model:       nullableString(model),
		WorkspaceID: f.wsID,
		ProjectID:   f.projectID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	return task
}

func nullableString(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}

func claimIDs(tasks []db.Task) []string {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, uuidString(task.ID))
	}
	return ids
}

func TestCreateTaskSnapshotsAgentProvider(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	for _, provider := range []string{"pi", "codex"} {
		t.Run(provider, func(t *testing.T) {
			fixture := seedProviderFixture(t, q, provider, 4, 4)
			task := fixture.seedTask(t, q, "")
			if task.Provider != provider {
				t.Fatalf("task provider = %q, want agent provider %q", task.Provider, provider)
			}

			agent, err := q.GetAgent(ctx, fixture.agent.ID)
			if err != nil {
				t.Fatal(err)
			}
			if agent.Provider != provider {
				t.Fatalf("agent provider changed to %q", agent.Provider)
			}
		})
	}
}

func TestClaimNextTaskRejectsWrongProvider(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	pi := seedProviderFixture(t, q, "pi", 4, 4)
	codex := seedProviderFixture(t, q, "codex", 4, 4)
	if _, err := pool.Exec(ctx,
		`UPDATE agent_runtime SET models = '[{"id":"gpt-test","provider":"openai"}]'::jsonb WHERE id = $1`,
		codex.runtime.ID); err != nil {
		t.Fatal(err)
	}
	piTask := pi.seedTask(t, q, "")
	codexTask := codex.seedTask(t, q, "")

	cases := []struct {
		name       string
		runtimeID  pgtype.UUID
		agentID    pgtype.UUID
		wrongTask  pgtype.UUID
		rightTask  pgtype.UUID
		wrongAgent pgtype.UUID
	}{
		{
			name:       "pi runtime ignores codex task",
			runtimeID:  pi.runtime.ID,
			agentID:    pi.agent.ID,
			wrongTask:  codexTask.ID,
			rightTask:  piTask.ID,
			wrongAgent: codex.agent.ID,
		},
		{
			name:       "codex runtime ignores pi task",
			runtimeID:  codex.runtime.ID,
			agentID:    codex.agent.ID,
			wrongTask:  piTask.ID,
			rightTask:  codexTask.ID,
			wrongAgent: pi.agent.ID,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()

			if _, err = tx.Exec(ctx, `UPDATE agent SET runtime_id = NULL WHERE id IN ($1, $2)`,
				tc.agentID, tc.wrongAgent); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx,
				`UPDATE task SET priority = 100 WHERE id = $1`, tc.wrongTask); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx,
				`UPDATE task SET priority = 0 WHERE id = $1`, tc.rightTask); err != nil {
				t.Fatal(err)
			}

			qtx := db.New(tx)
			if err = qtx.LockRuntimeClaimCapacity(ctx, tc.runtimeID); err != nil {
				t.Fatal(err)
			}
			claimed, err := qtx.ClaimNextTask(ctx, db.ClaimNextTaskParams{
				RuntimeID: tc.runtimeID,
				StaleSecs: 150,
			})
			if err != nil {
				t.Fatal(err)
			}
			if claimed.ID != tc.rightTask {
				t.Fatalf("claimed task %s, want %s", uuidString(claimed.ID), uuidString(tc.rightTask))
			}
		})
	}
}

func TestCreateTaskFreezesCodexEffectiveModel(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	cases := []struct {
		name       string
		agentModel string
		taskModel  string
		wantModel  string
	}{
		{name: "defaults to agent model", agentModel: "agent-default", wantModel: "agent-default"},
		{name: "explicit model wins", agentModel: "agent-default", taskModel: "task-explicit", wantModel: "task-explicit"},
		{name: "both empty stay null", wantModel: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := seedProviderFixture(t, q, "codex", 4, 4)
			if _, err := pool.Exec(ctx, `UPDATE agent SET model = $1 WHERE id = $2`,
				nullableString(tc.agentModel), fixture.agent.ID); err != nil {
				t.Fatal(err)
			}
			task := fixture.seedTask(t, q, tc.taskModel)
			if task.Model.String != tc.wantModel || task.Model.Valid != (tc.wantModel != "") {
				t.Fatalf("task model = %q (valid=%v), want %q", task.Model.String, task.Model.Valid, tc.wantModel)
			}
		})
	}
}

func TestClaimCodexUsesTaskModelAfterAgentChange(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedProviderFixture(t, q, "codex", 4, 4)
	if _, err := pool.Exec(ctx, `UPDATE agent SET model = 'old-model' WHERE id = $1`, fixture.agent.ID); err != nil {
		t.Fatal(err)
	}
	task := fixture.seedTask(t, q, "")
	if _, err := pool.Exec(ctx, `UPDATE agent SET model = 'new-model' WHERE id = $1`, fixture.agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE agent_runtime SET models = '[{"id":"old-model","provider":"openai"}]'::jsonb WHERE id = $1`,
		fixture.runtime.ID); err != nil {
		t.Fatal(err)
	}
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != task.ID || claimed[0].Model.String != "old-model" {
		t.Fatalf("claimed %+v, want queued task with frozen old-model", claimed)
	}
}

func TestCreateTaskDoesNotFreezePiModel(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	fixture := seedProviderFixture(t, q, "pi", 4, 4)
	if _, err := pool.Exec(ctx, `UPDATE agent SET model = 'agent/default' WHERE id = $1`, fixture.agent.ID); err != nil {
		t.Fatal(err)
	}
	task := fixture.seedTask(t, q, "openai/%")
	if task.Model.String != "openai/%" {
		t.Fatalf("pi task model = %q, want the caller's glob verbatim", task.Model.String)
	}
}

func TestClaimNextTaskCodexModelRules(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()
	models := `[{"id":"gpt-test","provider":"openai"},{"id":"codex-mini","provider":"openai"}]`

	cases := []struct {
		name        string
		models      []byte
		model       string
		wantClaimed bool
	}{
		{name: "no reported models", models: []byte(`[]`), model: "", wantClaimed: false},
		{name: "bare id match", models: []byte(models), model: "gpt-test", wantClaimed: true},
		{name: "unknown bare id", models: []byte(models), model: "missing", wantClaimed: false},
		{name: "legacy selector rejected", models: []byte(models), model: "openai/gpt-test", wantClaimed: false},
		{name: "no requested model uses catalog", models: []byte(models), model: "", wantClaimed: true},
		{name: "only blank reported id", models: []byte(`[{"id":"  ","provider":"openai"}]`), model: "", wantClaimed: false},
		{name: "blank id with valid id", models: []byte(`[{"id":"  ","provider":"openai"},{"id":"gpt-test","provider":"openai"}]`), model: "gpt-test", wantClaimed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := seedProviderFixture(t, q, "codex", 4, 4)
			if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET models = $1::jsonb WHERE id = $2`,
				tc.models, fixture.runtime.ID); err != nil {
				t.Fatal(err)
			}
			task := fixture.seedTask(t, q, tc.model)
			claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantClaimed && (len(claimed) != 1 || claimed[0].ID != task.ID) {
				t.Fatalf("claimed %v, want the queued codex task", claimIDs(claimed))
			}
			if !tc.wantClaimed && len(claimed) != 0 {
				t.Fatalf("claimed %v, want no tasks", claimIDs(claimed))
			}
		})
	}
}

func TestClaimNextTaskDoesNotFilterPiByModel(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	cases := []struct {
		name        string
		models      []byte
		model       string
		wantClaimed bool
	}{
		{name: "empty catalog keeps task eligible", models: []byte(`[]`), model: "some/future-model", wantClaimed: true},
		{name: "known selector", models: []byte(`[{"id":"gpt-test","provider":"openai"}]`), model: "openai/gpt-test", wantClaimed: true},
		{name: "model glob passes through", models: []byte(`[{"id":"gpt-test","provider":"openai"}]`), model: "openai/%", wantClaimed: true},
		{name: "unmatched selector passes through", models: []byte(`[{"id":"gpt-test","provider":"openai"}]`), model: "other/model", wantClaimed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := seedProviderFixture(t, q, "pi", 4, 4)
			if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET models = $1::jsonb WHERE id = $2`,
				tc.models, fixture.runtime.ID); err != nil {
				t.Fatal(err)
			}
			task := fixture.seedTask(t, q, tc.model)
			claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantClaimed && (len(claimed) != 1 || claimed[0].ID != task.ID) {
				t.Fatalf("claimed %v, want the queued pi task", claimIDs(claimed))
			}
			if !tc.wantClaimed && len(claimed) != 0 {
				t.Fatalf("claimed %v, want no tasks", claimIDs(claimed))
			}
		})
	}
}

func TestClaimNextTaskCodexRejectsAutoSource(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedProviderFixture(t, q, "codex", 4, 4)
	task := fixture.seedTask(t, q, "gpt-test")
	if _, err := pool.Exec(ctx, `UPDATE task SET source = 'auto' WHERE id = $1`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE agent_runtime SET models = '[{"id":"gpt-test","provider":"openai"}]'::jsonb WHERE id = $1`,
		fixture.runtime.ID); err != nil {
		t.Fatal(err)
	}
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 0 {
		t.Fatalf("claimed %v, want no auto-source codex task", claimIDs(claimed))
	}
}

func TestClaimNextTaskUnboundPiUsesAgentModel(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedProviderFixture(t, q, "pi", 4, 4)
	if _, err := pool.Exec(ctx,
		`UPDATE agent SET runtime_id = NULL, model = 'openai/gpt-test' WHERE id = $1`,
		fixture.agent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE agent_runtime SET models = '[{"id":"gpt-test","provider":"openai"}]'::jsonb WHERE id = $1`,
		fixture.runtime.ID); err != nil {
		t.Fatal(err)
	}
	task := fixture.seedTask(t, q, "")
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != task.ID {
		t.Fatalf("claimed %v, want the unbound agent's queued task", claimIDs(claimed))
	}
}

func TestClaimNextTaskCodexNeedsEmptyCatalogOnReregister(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()
	fixture := seedProviderFixture(t, q, "codex", 4, 4)
	task := fixture.seedTask(t, q, "gpt-test")

	var err error
	if err = q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{
		ID:     fixture.runtime.ID,
		Models: []byte(`[{"id":"gpt-test","provider":"openai"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = q.UpsertAgentRuntime(ctx, db.UpsertAgentRuntimeParams{
		DaemonID:           fixture.daemonID,
		Provider:           "codex",
		MaxConcurrentTasks: 4,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetAgentRuntime(ctx, fixture.runtime.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(row.Models) != "[]" {
		t.Fatalf("reregistered codex models = %s, want []", row.Models)
	}
	claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 0 {
		t.Fatalf("claimed %v before codex model re-report", claimIDs(claimed))
	}
	if err = q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{
		ID:     fixture.runtime.ID,
		Models: []byte(`[{"id":"gpt-test","provider":"openai"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	claimed, err = svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].ID != task.ID {
		t.Fatalf("claimed %v after codex model re-report, want the queued task", claimIDs(claimed))
	}
}

func TestConcurrentClaimsDoNotCrossProviders(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	fixtures := []*providerFixture{
		seedProviderFixture(t, q, "pi", 8, 8),
		seedProviderFixture(t, q, "codex", 8, 8),
	}
	for _, fixture := range fixtures {
		fixture.seedTask(t, q, "")
		if _, err := pool.Exec(ctx,
			`UPDATE agent_runtime SET models = '[{"id":"gpt-test","provider":"openai"}]'::jsonb WHERE id = $1`,
			fixture.runtime.ID); err != nil {
			t.Fatal(err)
		}
	}

	const claimers = 12
	var wg sync.WaitGroup
	var claimed atomic.Int32
	errs := make([]error, claimers)
	for i := range claimers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			requestCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			ids := []string{
				uuidString(fixtures[i%len(fixtures)].runtime.ID),
				uuidString(fixtures[(i+1)%len(fixtures)].runtime.ID),
			}
			tasks, err := New(pool).ClaimTasksForRuntimes(requestCtx, ids, 10, 150)
			errs[i] = err
			claimed.Add(int32(len(tasks)))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claimer %d: %v", i, err)
		}
	}
	if claimed.Load() != 2 {
		t.Fatalf("concurrent claims total = %d, want 2", claimed.Load())
	}
	for _, fixture := range fixtures {
		dispatched, err := q.ListTasks(ctx, db.ListTasksParams{
			WorkspaceID: fixture.wsID,
			Status:      pgtype.Text{String: "dispatched", Valid: true},
			Lim:         10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(dispatched) != 1 || dispatched[0].Provider != fixture.provider ||
			dispatched[0].RuntimeID != fixture.runtime.ID {
			t.Fatalf("%s dispatched rows = %+v, want one row on its own runtime", fixture.provider, dispatched)
		}
	}
}

func TestRetryInheritsTaskProvider(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	for _, provider := range []string{"pi", "codex"} {
		t.Run(provider, func(t *testing.T) {
			fixture := seedProviderFixture(t, q, provider, 4, 4)
			if provider == "codex" {
				if _, err := pool.Exec(ctx,
					`UPDATE agent_runtime SET models = '[{"id":"gpt-test","provider":"openai"}]'::jsonb WHERE id = $1`,
					fixture.runtime.ID); err != nil {
					t.Fatal(err)
				}
			}
			parent := fixture.seedTask(t, q, "")
			claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
			if err != nil {
				t.Fatal(err)
			}
			if len(claimed) != 1 || claimed[0].ID != parent.ID {
				t.Fatalf("claimed %v, want the parent task", claimIDs(claimed))
			}
			if _, err = q.FailTask(ctx, db.FailTaskParams{
				ID:            parent.ID,
				FailureReason: "timeout",
			}); err != nil {
				t.Fatal(err)
			}
			failed, err := q.GetTask(ctx, parent.ID)
			if err != nil {
				t.Fatal(err)
			}
			retry, err := svc.RetryFailedTask(ctx, failed)
			if err != nil {
				t.Fatal(err)
			}
			if retry == nil {
				t.Fatal("retryable failure produced no child")
			}
			if retry.Provider != provider {
				t.Fatalf("retry provider = %q, want %q", retry.Provider, provider)
			}
			if retry.RuntimeID.Valid {
				t.Fatal("retry inherited a runtime binding")
			}
		})
	}
}
