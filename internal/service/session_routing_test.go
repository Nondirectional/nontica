package service

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

const sessionTestModel = "gpt-test"

func sessionTestModels() []byte {
	return []byte(`[{"id":"gpt-test","provider":"openai"}]`)
}

func seedSessionRuntime(t *testing.T, q *db.Queries, provider string) db.AgentRuntime {
	t.Helper()
	ctx := context.Background()
	daemonID := "test-session-" + provider + "-" + uuid.NewString()
	runtime, err := q.UpsertAgentRuntime(ctx, db.UpsertAgentRuntimeParams{
		DaemonID: daemonID, Provider: provider,
		DeviceName: nullableString("session-test"), CliVersion: nullableString("test"),
		MaxConcurrentTasks: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.DeleteAgentRuntime(context.Background(), daemonID) })
	if provider == "codex" {
		if err := q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{ID: runtime.ID, Models: sessionTestModels()}); err != nil {
			t.Fatal(err)
		}
	}
	return runtime
}

func seedSessionIssue(t *testing.T, q *db.Queries, fixture *providerFixture) db.Issue {
	t.Helper()
	issue, err := q.CreateIssue(context.Background(), db.CreateIssueParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID,
		Title: "session routing", Description: "first comment", Status: "open",
		Cwd: "/tmp/nontica-session-routing-test", ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

func seedSessionTask(t *testing.T, q *db.Queries, fixture *providerFixture, issue db.Issue, prompt string) db.Task {
	t.Helper()
	task, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID: fixture.agent.ID, Source: "api", Priority: 0, Prompt: prompt,
		Cwd: "/tmp/nontica-session-routing-test", Model: nullableString(sessionTestModel),
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, IssueID: issue.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func startSessionTask(t *testing.T, q *db.Queries, task db.Task, runtimeID pgtype.UUID) {
	t.Helper()
	if _, err := q.StartTaskForClaim(context.Background(), db.StartTaskForClaimParams{
		ID: task.ID, RuntimeID: runtimeID, DispatchedAt: task.DispatchedAt,
	}); err != nil {
		t.Fatal(err)
	}
}

func completeSessionTask(t *testing.T, q *db.Queries, taskID pgtype.UUID) {
	t.Helper()
	if _, err := q.CompleteTask(context.Background(), db.CompleteTaskParams{ID: taskID}); err != nil {
		t.Fatal(err)
	}
}

func claimSession(t *testing.T, svc *Service, runtimeIDs []string, allow bool) []db.Task {
	t.Helper()
	tasks, err := svc.ClaimTasksWithSessions(context.Background(), runtimeIDs, 10, 150, allow)
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func TestCodexSessionBindsFirstRuntimeAndResumesThere(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{UnsetRuntime: true, ID: fixture.agent.ID}); err != nil {
		t.Fatal(err)
	}
	other := seedSessionRuntime(t, q, "codex")
	issue := seedSessionIssue(t, q, fixture)
	first := seedSessionTask(t, q, fixture, issue, "first turn")
	second := seedSessionTask(t, q, fixture, issue, "second turn")

	if !first.ExecutionSessionID.Valid || first.ExecutionSessionID != second.ExecutionSessionID {
		t.Fatalf("session ids %s / %s, want the same persistent session", uuidString(first.ExecutionSessionID), uuidString(second.ExecutionSessionID))
	}
	if first.TargetRuntimeID.Valid || second.TargetRuntimeID.Valid {
		t.Fatal("an unbound agent must not freeze a target runtime before the first claim")
	}

	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 1 || claimed[0].ID != first.ID {
		t.Fatalf("first claim = %v, want only %s", claimIDs(claimed), uuidString(first.ID))
	}
	session, err := q.GetExecutionSession(ctx, first.ExecutionSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !session.RuntimeID.Valid || session.RuntimeID != fixture.runtime.ID {
		t.Fatalf("bound runtime = %s, want the claiming runtime %s", uuidString(session.RuntimeID), uuidString(fixture.runtime.ID))
	}

	startSessionTask(t, q, claimed[0], fixture.runtime.ID)
	completeSessionTask(t, q, first.ID)

	if otherClaim := claimSession(t, svc, []string{uuidString(other.ID)}, true); len(otherClaim) != 0 {
		t.Fatalf("other machine claimed %v after the session was pinned to the original runtime", claimIDs(otherClaim))
	}
	resumed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(resumed) != 1 || resumed[0].ID != second.ID {
		t.Fatalf("same-machine resume = %v, want only %s", claimIDs(resumed), uuidString(second.ID))
	}
}

func TestCodexSessionStaysQueuedWhenOriginalRuntimeOffline(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	other := seedSessionRuntime(t, q, "codex")
	issue := seedSessionIssue(t, q, fixture)
	task := seedSessionTask(t, q, fixture, issue, "offline original")
	if !task.TargetRuntimeID.Valid || task.TargetRuntimeID != fixture.runtime.ID {
		t.Fatalf("target runtime = %s, want the agent's bound runtime", uuidString(task.TargetRuntimeID))
	}

	if claimed := claimSession(t, svc, []string{uuidString(other.ID)}, true); len(claimed) != 0 {
		t.Fatalf("other machine claimed a session bound to the original runtime: %v", claimIDs(claimed))
	}
	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 1 {
		t.Fatalf("original runtime claimed %v, want one task", claimIDs(claimed))
	}
	startSessionTask(t, q, claimed[0], fixture.runtime.ID)
	completeSessionTask(t, q, task.ID)

	// A retry of the same session must not migrate to another machine while the
	// original is offline, and must not silently consume a retry attempt.
	retry, err := q.CreateRetryTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !retry.ExecutionSessionID.Valid || retry.ExecutionSessionID != task.ExecutionSessionID {
		t.Fatal("retry lost its execution session")
	}
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, fixture.runtime.ID); err != nil {
		t.Fatal(err)
	}
	if offlineClaim := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true); len(offlineClaim) != 0 {
		t.Fatalf("offline original runtime claimed %v", claimIDs(offlineClaim))
	}
	if otherClaim := claimSession(t, svc, []string{uuidString(other.ID)}, true); len(otherClaim) != 0 {
		t.Fatalf("other machine claimed the offline original's retry: %v", claimIDs(otherClaim))
	}
	current, err := q.GetTask(ctx, retry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.Status != "queued" || current.Attempt != retry.Attempt {
		t.Fatalf("retry status=%q attempt=%d, want queued/%d", current.Status, current.Attempt, retry.Attempt)
	}
}

func TestIssueAgentSessionsDoNotCrossThreads(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	secondAgent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID,
		Name: "session-agent-" + uuid.NewString(), Provider: "codex",
		RuntimeID: fixture.runtime.ID, MaxConcurrentTasks: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherFixture := *fixture
	otherFixture.agent = secondAgent

	issue := seedSessionIssue(t, q, fixture)
	left := seedSessionTask(t, q, fixture, issue, "agent one")
	right := seedSessionTask(t, q, &otherFixture, issue, "agent two")
	if !left.ExecutionSessionID.Valid || !right.ExecutionSessionID.Valid || left.ExecutionSessionID == right.ExecutionSessionID {
		t.Fatalf("same issue different agents must own different sessions: %s / %s",
			uuidString(left.ExecutionSessionID), uuidString(right.ExecutionSessionID))
	}
	leftSession, err := q.GetIssueAgentSession(ctx, db.GetIssueAgentSessionParams{
		WorkspaceID: fixture.wsID, IssueID: issue.ID, AgentID: fixture.agent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	rightSession, err := q.GetIssueAgentSession(ctx, db.GetIssueAgentSessionParams{
		WorkspaceID: fixture.wsID, IssueID: issue.ID, AgentID: secondAgent.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if leftSession.ID != left.ExecutionSessionID || rightSession.ID != right.ExecutionSessionID {
		t.Fatal("session lookup by (issue, agent) returned the wrong session")
	}

	if _, err = pool.Exec(ctx, `UPDATE execution_session SET thread_state = 'confirmed', thread_id = $1 WHERE id = $2`,
		"thread-agent-one", leftSession.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE execution_session SET thread_state = 'confirmed', thread_id = $1 WHERE id = $2`,
		"thread-agent-two", rightSession.ID); err != nil {
		t.Fatal(err)
	}
	leftSession, err = q.GetExecutionSession(ctx, leftSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	rightSession, err = q.GetExecutionSession(ctx, rightSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if leftSession.ThreadID.String != "thread-agent-one" || rightSession.ThreadID.String != "thread-agent-two" {
		t.Fatalf("threads crossed: %q / %q", leftSession.ThreadID.String, rightSession.ThreadID.String)
	}

	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 2 {
		t.Fatalf("two agents on one issue should run in parallel, claimed %v", claimIDs(claimed))
	}
}

func TestConcurrentFirstClaimPinsOneMachine(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{UnsetRuntime: true, ID: fixture.agent.ID}); err != nil {
		t.Fatal(err)
	}
	other := seedSessionRuntime(t, q, "codex")
	issue := seedSessionIssue(t, q, fixture)
	first := seedSessionTask(t, q, fixture, issue, "race one")
	second := seedSessionTask(t, q, fixture, issue, "race two")
	if first.ExecutionSessionID != second.ExecutionSessionID {
		t.Fatal("race tasks must share one session")
	}

	runtimes := []string{uuidString(fixture.runtime.ID), uuidString(other.ID)}
	var wg sync.WaitGroup
	results := make([][]db.Task, len(runtimes))
	errs := make([]error, len(runtimes))
	for i := range runtimes {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errs[index] = svc.ClaimTasksWithSessions(ctx, []string{runtimes[index]}, 10, 150, true)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claim on %s failed: %v", runtimes[i], err)
		}
	}

	total := 0
	seen := make(map[pgtype.UUID]bool)
	for _, tasks := range results {
		for _, task := range tasks {
			total++
			if seen[task.ID] {
				t.Fatalf("task %s claimed twice", uuidString(task.ID))
			}
			seen[task.ID] = true
		}
	}
	if total != 1 {
		t.Fatalf("concurrent first claim dispatched %d tasks, want 1 (session serialisation)", total)
	}
	session, err := q.GetExecutionSession(ctx, first.ExecutionSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !session.RuntimeID.Valid {
		t.Fatal("the winning claim must pin the session's runtime")
	}
	if session.RuntimeID != fixture.runtime.ID && session.RuntimeID != other.ID {
		t.Fatalf("session pinned to %s, want one of the claiming runtimes", uuidString(session.RuntimeID))
	}
}

func TestConcurrentConversationClaimPinsOneMachine(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{UnsetRuntime: true, ID: fixture.agent.ID}); err != nil {
		t.Fatal(err)
	}
	other := seedSessionRuntime(t, q, "codex")
	conversation, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, AgentID: fixture.agent.ID, Title: "race",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: fixture.agent.ID, Source: "api", Prompt: "conversation race one",
		Cwd: "/tmp/nontica-session-routing-test", WorkspaceID: fixture.wsID,
		ProjectID: fixture.projectID, ConversationID: conversation.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: fixture.agent.ID, Source: "api", Prompt: "conversation race two",
		Cwd: "/tmp/nontica-session-routing-test", WorkspaceID: fixture.wsID,
		ProjectID: fixture.projectID, ConversationID: conversation.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.ExecutionSessionID != second.ExecutionSessionID {
		t.Fatal("conversation turns must share one session")
	}

	runtimes := []string{uuidString(fixture.runtime.ID), uuidString(other.ID)}
	var wg sync.WaitGroup
	results := make([][]db.Task, len(runtimes))
	errs := make([]error, len(runtimes))
	for i := range runtimes {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errs[index] = svc.ClaimTasksWithSessions(ctx, []string{runtimes[index]}, 10, 150, true)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("claim on %s failed: %v", runtimes[i], err)
		}
	}

	total := 0
	seen := make(map[pgtype.UUID]bool)
	for _, tasks := range results {
		for _, task := range tasks {
			total++
			if seen[task.ID] {
				t.Fatalf("task %s claimed twice", uuidString(task.ID))
			}
			seen[task.ID] = true
		}
	}
	if total != 1 {
		t.Fatalf("conversation concurrent claim dispatched %d turns, want 1", total)
	}
	session, err := q.GetExecutionSession(ctx, first.ExecutionSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !session.RuntimeID.Valid {
		t.Fatal("the winning conversation claim must pin the session runtime")
	}
}

func TestCodexRetryKeepsSessionAndEngineSnapshot(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	other := seedSessionRuntime(t, q, "codex")
	issue := seedSessionIssue(t, q, fixture)
	task := seedSessionTask(t, q, fixture, issue, "retry me")
	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 1 {
		t.Fatalf("claim = %v, want one task", claimIDs(claimed))
	}
	startSessionTask(t, q, claimed[0], fixture.runtime.ID)
	failed, transitioned, retry, err := svc.FailTaskWithRetry(ctx, task.ID, FailTaskInput{
		Error: "machine went away", FailureReason: "runtime_offline",
	})
	if err != nil || !transitioned || retry == nil {
		t.Fatalf("FailTaskWithRetry = %v, %t, %v, %v; want a retry child", failed, transitioned, retry, err)
	}
	if retry.ExecutionSessionID != task.ExecutionSessionID || retry.SessionGeneration != task.SessionGeneration {
		t.Fatal("retry must copy the session identity and generation")
	}
	if retry.Provider != "codex" || retry.Model != task.Model {
		t.Fatalf("retry snapshot provider=%q model=%s, want codex/%s", retry.Provider, modelString(retry.Model), modelString(task.Model))
	}
	if otherClaim := claimSession(t, svc, []string{uuidString(other.ID)}, true); len(otherClaim) != 0 {
		t.Fatalf("retry migrated to another machine: %v", claimIDs(otherClaim))
	}
	retried := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(retried) != 1 || retried[0].ID != retry.ID {
		t.Fatalf("retry on original machine = %v, want %s", claimIDs(retried), uuidString(retry.ID))
	}
}

func modelString(value pgtype.Text) string {
	if !value.Valid {
		return "<null>"
	}
	return value.String
}

func TestNinoSwitchKeepsOldSessionEngineAndModel(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	piRuntime := seedSessionRuntime(t, q, "pi")
	nino, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID,
		Name: "nino-" + uuid.NewString(), Provider: "codex",
		Model: nullableString(sessionTestModel), RuntimeID: fixture.runtime.ID,
		MaxConcurrentTasks: 4, SystemKey: nullableString("nino"),
	})
	if err != nil {
		t.Fatal(err)
	}

	oldConversation, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, AgentID: nino.ID, Title: "before switch",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldSession, err := q.GetConversationSession(ctx, db.GetConversationSessionParams{
		ConversationID: oldConversation.ID, WorkspaceID: fixture.wsID,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldTask, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: nino.ID, Source: "api", Prompt: "before switch", Cwd: "/tmp/nontica-session-routing-test",
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, ConversationID: oldConversation.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if oldSession.Provider != "codex" || modelString(oldSession.Model) != sessionTestModel {
		t.Fatalf("old session provider=%q model=%s, want codex/%s", oldSession.Provider, modelString(oldSession.Model), sessionTestModel)
	}
	if oldTask.Provider != "codex" || !oldTask.TargetRuntimeID.Valid || oldTask.TargetRuntimeID != fixture.runtime.ID {
		t.Fatalf("old task provider=%q target=%s, want codex/%s", oldTask.Provider, uuidString(oldTask.TargetRuntimeID), uuidString(fixture.runtime.ID))
	}

	// Switching Nino's engine changes only the default for new sessions; the
	// old engine's model and binding are remembered per (agent, provider).
	if _, err = q.UpdateAgent(ctx, db.UpdateAgentParams{
		Provider: nullableString("pi"), RuntimeID: piRuntime.ID,
		Model: nullableString("pi-model"), ID: nino.ID,
	}); err != nil {
		t.Fatal(err)
	}
	codexConfig, err := q.GetEngineConfig(ctx, db.GetEngineConfigParams{AgentID: nino.ID, Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if modelString(codexConfig.Model) != sessionTestModel || !codexConfig.RuntimeID.Valid || codexConfig.RuntimeID != fixture.runtime.ID {
		t.Fatalf("remembered codex config model=%s runtime=%s, want %s/%s",
			modelString(codexConfig.Model), uuidString(codexConfig.RuntimeID), sessionTestModel, uuidString(fixture.runtime.ID))
	}

	newConversation, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, AgentID: nino.ID, Title: "after switch",
	})
	if err != nil {
		t.Fatal(err)
	}
	newSession, err := q.GetConversationSession(ctx, db.GetConversationSessionParams{
		ConversationID: newConversation.ID, WorkspaceID: fixture.wsID,
	})
	if err != nil {
		t.Fatal(err)
	}
	newTask, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: nino.ID, Source: "api", Prompt: "after switch", Cwd: "/tmp/nontica-session-routing-test",
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, ConversationID: newConversation.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if newSession.Provider != "pi" || modelString(newSession.Model) != "pi-model" {
		t.Fatalf("new session provider=%q model=%s, want pi/pi-model", newSession.Provider, modelString(newSession.Model))
	}
	if !newSession.BoundRuntimeID.Valid || newSession.BoundRuntimeID != piRuntime.ID {
		t.Fatalf("new session binding = %s, want the pi runtime", uuidString(newSession.BoundRuntimeID))
	}
	if newTask.Provider != "pi" || !newTask.TargetRuntimeID.Valid || newTask.TargetRuntimeID != piRuntime.ID {
		t.Fatalf("new task provider=%q target=%s, want pi/%s", newTask.Provider, uuidString(newTask.TargetRuntimeID), uuidString(piRuntime.ID))
	}

	stillOld, err := q.GetExecutionSession(ctx, oldSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stillOld.Provider != "codex" || modelString(stillOld.Model) != sessionTestModel ||
		!stillOld.BoundRuntimeID.Valid || stillOld.BoundRuntimeID != fixture.runtime.ID {
		t.Fatalf("old session drifted after switch: %+v", stillOld)
	}

	// Switching back must not pull the pi model or binding into codex sessions.
	if _, err = q.UpdateAgent(ctx, db.UpdateAgentParams{
		Provider: nullableString("codex"), RuntimeID: fixture.runtime.ID,
		Model: nullableString(sessionTestModel), ID: nino.ID,
	}); err != nil {
		t.Fatal(err)
	}
	piConfig, err := q.GetEngineConfig(ctx, db.GetEngineConfigParams{AgentID: nino.ID, Provider: "pi"})
	if err != nil {
		t.Fatal(err)
	}
	if modelString(piConfig.Model) != "pi-model" || !piConfig.RuntimeID.Valid || piConfig.RuntimeID != piRuntime.ID {
		t.Fatalf("remembered pi config model=%s runtime=%s, want pi-model/%s",
			modelString(piConfig.Model), uuidString(piConfig.RuntimeID), uuidString(piRuntime.ID))
	}
	backConversation, err := q.CreateConversation(ctx, db.CreateConversationParams{
		WorkspaceID: fixture.wsID, ProjectID: fixture.projectID, AgentID: nino.ID, Title: "switched back",
	})
	if err != nil {
		t.Fatal(err)
	}
	backSession, err := q.GetConversationSession(ctx, db.GetConversationSessionParams{
		ConversationID: backConversation.ID, WorkspaceID: fixture.wsID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if backSession.Provider != "codex" || modelString(backSession.Model) != sessionTestModel ||
		!backSession.BoundRuntimeID.Valid || backSession.BoundRuntimeID != fixture.runtime.ID {
		t.Fatalf("switched-back session provider=%q model=%s binding=%s, want codex/%s/%s",
			backSession.Provider, modelString(backSession.Model), uuidString(backSession.BoundRuntimeID),
			sessionTestModel, uuidString(fixture.runtime.ID))
	}
}

func TestCodexStaleGenerationCannotOverwriteThread(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	issue := seedSessionIssue(t, q, fixture)
	task := seedSessionTask(t, q, fixture, issue, "checkpoint me")
	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 1 {
		t.Fatalf("claim = %v, want one task", claimIDs(claimed))
	}
	startSessionTask(t, q, claimed[0], fixture.runtime.ID)

	base := CodexCheckpoint{
		TaskID: task.ID, RuntimeID: fixture.runtime.ID, DispatchedAt: claimed[0].DispatchedAt.Time,
		Generation: task.SessionGeneration, ThreadID: "thread-current",
	}
	// The candidate is stored before turn/start, then the same thread id is
	// confirmed as submitted. Replaying either report is a no-op.
	candidate := base
	candidate.State = "candidate"
	if err := svc.CheckpointCodexThread(ctx, candidate); err != nil {
		t.Fatal(err)
	}
	submitted := base
	submitted.State = "submitted"
	if err := svc.CheckpointCodexThread(ctx, submitted); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckpointCodexThread(ctx, submitted); err != nil {
		t.Fatalf("replaying the current checkpoint must be idempotent, got %v", err)
	}
	// A late candidate report must not roll the state back to candidate.
	if err := svc.CheckpointCodexThread(ctx, candidate); err == nil {
		t.Fatal("a late candidate checkpoint must not regress a submitted thread")
	}
	// A report naming a different thread cannot overwrite the confirmed one.
	foreign := submitted
	foreign.ThreadID = "thread-other"
	if err := svc.CheckpointCodexThread(ctx, foreign); err == nil {
		t.Fatal("a checkpoint with a different thread id must be rejected")
	}
	session, err := q.GetExecutionSession(ctx, task.ExecutionSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if session.ThreadID.String != "thread-current" || session.ThreadState != "submitted" {
		t.Fatalf("thread = %q state = %q, want thread-current/submitted", session.ThreadID.String, session.ThreadState)
	}

	// A report from an earlier claim generation cannot write a newer thread.
	stale := submitted
	stale.Generation = task.SessionGeneration + 1
	if err = svc.CheckpointCodexThread(ctx, stale); err == nil {
		t.Fatal("a stale generation must be rejected")
	}
	session, err = q.GetExecutionSession(ctx, task.ExecutionSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if session.ThreadID.String != "thread-current" || session.ThreadState != "submitted" {
		t.Fatalf("stale checkpoint overwrote the thread: %q/%q", session.ThreadID.String, session.ThreadState)
	}
}

func TestCodexRestartRejectsActiveSessionAndStaleGeneration(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	issue := seedSessionIssue(t, q, fixture)
	task := seedSessionTask(t, q, fixture, issue, "restart guards")
	claimed := claimSession(t, svc, []string{uuidString(fixture.runtime.ID)}, true)
	if len(claimed) != 1 {
		t.Fatalf("claim = %v, want one task", claimIDs(claimed))
	}
	startSessionTask(t, q, claimed[0], fixture.runtime.ID)

	if _, err := svc.RestartCodexSession(ctx, task.ExecutionSessionID, task.SessionGeneration); err != ErrSessionBusy {
		t.Fatalf("restart with an active task = %v, want ErrSessionBusy", err)
	}
	completeSessionTask(t, q, task.ID)

	if _, err := svc.RestartCodexSession(ctx, task.ExecutionSessionID, task.SessionGeneration+1); err != ErrStaleSession {
		t.Fatalf("restart with a stale generation = %v, want ErrStaleSession", err)
	}
	restarted, err := svc.RestartCodexSession(ctx, task.ExecutionSessionID, task.SessionGeneration)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Generation != task.SessionGeneration+1 || restarted.RuntimeID.Valid ||
		restarted.ThreadID.Valid || restarted.ThreadState != "fresh" {
		t.Fatalf("restarted session = %+v, want a new generation with no runtime or thread", restarted)
	}
	oldTask, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if oldTask.SessionGeneration != task.SessionGeneration {
		t.Fatalf("old task generation changed to %d", oldTask.SessionGeneration)
	}
}
