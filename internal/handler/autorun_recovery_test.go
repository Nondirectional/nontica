package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

type autoRuntimeFixture struct {
	daemonID  string
	runtimeID pgtype.UUID
	runtime   db.AgentRuntime
}

func seedAutoRuntime(t *testing.T, q *db.Queries, router http.Handler, name string, capabilities []string) autoRuntimeFixture {
	t.Helper()
	ctx := t.Context()
	daemonID := "auto-recovery-" + name + "-" + uuid.NewString()
	runtimes := []protocol.DaemonRegisterRuntime{{
		Provider:           protocol.ProviderCodex,
		Capabilities:       capabilities,
		MaxConcurrentTasks: 1,
	}}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = q.DeleteAgentRuntime(cleanupCtx, daemonID)
	})
	register := postBody(t, router, "/api/daemon/register", protocol.DaemonRegisterRequest{DaemonID: daemonID, Runtimes: runtimes})
	requireStatus(t, register, http.StatusOK)
	registered := decodeBody[protocol.DaemonRegisterResponse](t, register)
	if len(registered.Runtimes) != 1 || registered.Runtimes[0].Provider != protocol.ProviderCodex {
		t.Fatalf("register %s: %+v", name, registered.Runtimes)
	}
	id, err := parseUUID(registered.Runtimes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	row, err := q.GetAgentRuntime(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.CodexAuto != (len(capabilities) > 0 && containsCapability(capabilities, protocol.CapabilityCodexAuto)) {
		t.Fatalf("register %s codex_auto = %v, want %v", name, row.CodexAuto, len(capabilities) > 0)
	}
	return autoRuntimeFixture{daemonID: daemonID, runtimeID: id, runtime: row}
}

func containsCapability(capabilities []string, want string) bool {
	for _, capability := range capabilities {
		if capability == want {
			return true
		}
	}
	return false
}

func autoCapabilities(withAuto bool) []string {
	caps := []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}
	if withAuto {
		caps = append(caps, protocol.CapabilityCodexAuto)
	}
	return caps
}

func claimAutoTask(t *testing.T, router http.Handler, fixture autoRuntimeFixture, capabilities []string) []protocol.ClaimedTask {
	t.Helper()
	rec := postBody(t, router, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{
		DaemonID:     fixture.daemonID,
		RuntimeIDs:   []string{uuidString(fixture.runtimeID)},
		Capabilities: capabilities,
		MaxTasks:     1,
	})
	requireStatus(t, rec, http.StatusOK)
	return decodeBody[protocol.ClaimTasksResponse](t, rec).Tasks
}

func newAutoRecoveryRouter(h *Handler) http.Handler {
	router := chi.NewRouter()
	router.Post("/api/daemon/register", h.DaemonRegister)
	router.Post("/api/daemon/heartbeat", h.DaemonHeartbeat)
	router.Post("/api/daemon/tasks/claim", h.ClaimTasks)
	router.Post("/api/daemon/tasks/{id}/start", h.StartTask)
	router.Post("/api/daemon/tasks/{id}/codex-thread", h.CheckpointCodexThread)
	router.Post("/api/daemon/tasks/{id}/complete", h.CompleteTask)
	router.Post("/api/daemon/tasks/{id}/fail", h.FailTask)
	router.Post("/api/daemon/runtimes/{runtime_id}/recover-orphans", h.RecoverRuntimeOrphans)
	return router
}

func reportAutoModels(t *testing.T, router http.Handler, runtimeID pgtype.UUID, model string) {
	t.Helper()
	models := []protocol.RuntimeModel{{ID: model, Provider: "openai", Default: true}}
	rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuidString(runtimeID), Models: models, ModelsChanged: true,
	})
	requireStatus(t, rec, http.StatusOK)
}

func requireAutoClaim(t *testing.T, tasks []protocol.ClaimedTask, wantID string, fixture autoRuntimeFixture) protocol.ClaimedTask {
	t.Helper()
	if len(tasks) != 1 || tasks[0].ID != wantID {
		t.Fatalf("claim = %+v, want exactly task %s", tasks, wantID)
	}
	got := tasks[0]
	if got.Source != "auto" || got.Provider != protocol.ProviderCodex || got.IssueID == "" || got.ConversationID != "" ||
		got.RuntimeID != uuidString(fixture.runtimeID) || !got.RunMCP || got.CodexSkill != nil {
		t.Fatalf("auto claim lost its constraints: %+v", got)
	}
	return got
}

func manualAutoTask(t *testing.T, q *db.Queries, env testEnv, issue db.Issue, agentID pgtype.UUID) db.Task {
	t.Helper()
	ctx := t.Context()
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:      agentID,
		WorkspaceID:  env.WS.ID,
		ProjectID:    env.Project.ID,
		IssueID:      issue.ID,
		Source:       "auto",
		Prompt:       "unattended codex work",
		Cwd:          env.Project.RootPath,
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("seed auto task: %v", err)
	}
	if task.Source != "auto" || task.Provider != protocol.ProviderCodex || task.IssueID != issue.ID || task.ConversationID.Valid {
		t.Fatalf("frozen auto task = %+v", task)
	}
	return task
}

func checkpointAutoThread(t *testing.T, router http.Handler, claimed protocol.ClaimedTask, state, threadID string) protocol.CodexThreadRequest {
	t.Helper()
	req := protocol.CodexThreadRequest{
		RuntimeID:         claimed.RuntimeID,
		DispatchedAt:      claimed.DispatchedAt,
		SessionGeneration: claimed.SessionGeneration,
		ThreadID:          threadID,
		State:             state,
	}
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/codex-thread", req), http.StatusNoContent)
	return req
}

func TestCodexAutoClaimRequiresRegistrationAndClaimCapabilities(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 2)
	ctx := t.Context()

	legacyRuntime := seedAutoRuntime(t, q, router, "legacy", autoCapabilities(false))
	reportAutoModels(t, router, legacyRuntime.runtimeID, "auto-model")
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "auto-agent",
		RuntimeID: pgtype.UUID{}, MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "auto capabilities")
	task := manualAutoTask(t, q, env, issue, agent.ID)
	legacy := legacyRuntime

	if got := claimAutoTask(t, router, legacy, autoCapabilities(true)); len(got) != 0 {
		t.Fatalf("legacy registration without codex_auto claimed auto task: %+v", got)
	}

	register := postBody(t, router, "/api/daemon/register", protocol.DaemonRegisterRequest{
		DaemonID: legacy.daemonID,
		Runtimes: []protocol.DaemonRegisterRuntime{{
			Provider: protocol.ProviderCodex, Capabilities: autoCapabilities(true), MaxConcurrentTasks: 1,
		}},
	})
	requireStatus(t, register, http.StatusOK)
	registered := decodeBody[protocol.DaemonRegisterResponse](t, register)
	if len(registered.Runtimes) != 1 || registered.Runtimes[0].ID != uuidString(legacy.runtimeID) {
		t.Fatalf("re-registration changed the runtime: %+v", registered.Runtimes)
	}
	row, err := q.GetAgentRuntime(ctx, legacy.runtimeID)
	if err != nil || !row.CodexAuto {
		t.Fatalf("registered codex_auto = %v, err = %v", row.CodexAuto, err)
	}
	reportAutoModels(t, router, legacy.runtimeID, "auto-model")

	if got := claimAutoTask(t, router, legacy, []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}); len(got) != 0 {
		t.Fatalf("claim without codex-auto-v1 claimed auto task: %+v", got)
	}
	if got := claimAutoTask(t, router, legacy, []string{protocol.CapabilityCodex, protocol.CapabilityCodexAuto}); len(got) != 0 {
		t.Fatalf("claim without codex-sessions-v1 claimed auto task: %+v", got)
	}
	if got := claimAutoTask(t, router, legacy, []string{protocol.CapabilityCodexAuto, protocol.CapabilityCodexSessions}); len(got) != 0 {
		t.Fatalf("claim without codex-app-server-v1 claimed auto task: %+v", got)
	}
	claimed := requireAutoClaim(t, claimAutoTask(t, router, legacy, autoCapabilities(true)), uuidString(task.ID), legacy)
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/start", protocol.StartTaskRequest{
		RuntimeID: claimed.RuntimeID, DispatchedAt: claimed.DispatchedAt,
	}), http.StatusOK)
	checkpointAutoThread(t, router, claimed, "candidate", "thread-auto-cap")
	checkpointAutoThread(t, router, claimed, "submitted", "thread-auto-cap")
	checkpointAutoThread(t, router, claimed, "confirmed", "thread-auto-cap")
	requireStatus(t, postJSON(t, router, "/api/daemon/tasks/"+claimed.ID+"/complete", `{"output":"done"}`), http.StatusOK)

	if h.Cfg.HumanToken == "" || h.Cfg.DaemonToken == "" {
		t.Fatal("test handler must require separate human and daemon credentials")
	}
}

func TestCodexAutoOfflineOriginalWaitsAndSurvivesRestart(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 2)
	ctx := t.Context()
	original := seedAutoRuntime(t, q, router, "original", autoCapabilities(true))
	reportAutoModels(t, router, original.runtimeID, "auto-model")
	second := seedAutoRuntime(t, q, router, "second", autoCapabilities(true))
	reportAutoModels(t, router, second.runtimeID, "auto-model")
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "offline-agent",
		RuntimeID: original.runtimeID, MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "offline original")
	first := manualAutoTask(t, q, env, issue, agent.ID)
	claimed := requireAutoClaim(t, claimAutoTask(t, router, original, autoCapabilities(true)), uuidString(first.ID), original)
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/start", protocol.StartTaskRequest{
		RuntimeID: claimed.RuntimeID, DispatchedAt: claimed.DispatchedAt,
	}), http.StatusOK)
	thread := checkpointAutoThread(t, router, claimed, "candidate", "thread-offline")

	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, original.runtimeID); err != nil {
		t.Fatal(err)
	}
	reconnected := seedAutoRuntime(t, q, router, "reconnected", autoCapabilities(true))
	reportAutoModels(t, router, reconnected.runtimeID, "auto-model")
	requireStatus(t, postBody(t, router, "/api/daemon/runtimes/"+uuidString(original.runtimeID)+"/recover-orphans",
		protocol.RecoverOrphansRequest{DaemonID: original.daemonID}), http.StatusOK)
	firstRow, err := q.GetTask(ctx, first.ID)
	if err != nil || firstRow.Status != "failed" || firstRow.FailureReason.String != "runtime_recovery" {
		t.Fatalf("orphan recovery = %q/%q, err %v", firstRow.Status, firstRow.FailureReason.String, err)
	}
	retryTasks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(retryTasks) != 2 {
		t.Fatalf("retry children = %+v, err %v", retryTasks, err)
	}
	var retry db.Task
	for _, row := range retryTasks {
		if row.ParentTaskID.Valid {
			retry = row
		}
	}
	if retry.ID == (pgtype.UUID{}) || retry.Source != "auto" || retry.Provider != protocol.ProviderCodex || retry.Attempt != 2 {
		t.Fatalf("retry did not preserve auto constraints: %+v", retry)
	}
	if retry.TargetRuntimeID != original.runtimeID {
		t.Fatalf("retry target runtime = %s, want original %s", uuidString(retry.TargetRuntimeID), uuidString(original.runtimeID))
	}
	// This turn died at candidate, before submission, so replay is safe.
	// TestCodexAutoSubmittedTurnCannotBeRetried covers the submitted case.
	if got := claimAutoTask(t, router, second, autoCapabilities(true)); len(got) != 0 {
		t.Fatalf("second machine claimed while the original was offline: %+v", got)
	}
	if got := claimAutoTask(t, router, reconnected, autoCapabilities(true)); len(got) != 0 {
		t.Fatalf("a fresh daemon with a new runtime id claimed a bound session: %+v", got)
	}

	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET status='online', last_seen_at=now() WHERE id=$1`, original.runtimeID); err != nil {
		t.Fatal(err)
	}
	resumed := requireAutoClaim(t, claimAutoTask(t, router, original, autoCapabilities(true)), uuidString(retry.ID), original)
	if resumed.CodexThreadID != thread.ThreadID || resumed.CodexThreadState != "candidate" || resumed.SessionGeneration != claimed.SessionGeneration {
		t.Fatalf("original-machine resume = %+v, want candidate %s", resumed, thread.ThreadID)
	}
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+resumed.ID+"/start", protocol.StartTaskRequest{
		RuntimeID: resumed.RuntimeID, DispatchedAt: resumed.DispatchedAt,
	}), http.StatusOK)
	checkpointAutoThread(t, router, resumed, "submitted", thread.ThreadID)
	terminal := checkpointAutoThread(t, router, resumed, "confirmed", thread.ThreadID)
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+resumed.ID+"/complete", protocol.TaskCompleteRequest{
		Output: "done", CodexThread: &terminal,
	}), http.StatusOK)
	for range 2 {
		requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+resumed.ID+"/complete", protocol.TaskCompleteRequest{
			Output: "replayed", CodexThread: &terminal,
		}), http.StatusOK)
	}
	completed, err := q.GetTask(ctx, retry.ID)
	if err != nil || completed.Status != "completed" || !containsAutoResult(completed.Result, "done") {
		t.Fatalf("terminal replay changed the result: %+v, err %v", completed, err)
	}
	if got := claimAutoTask(t, router, original, autoCapabilities(true)); len(got) != 0 {
		t.Fatalf("completed retry was claimed again: %+v", got)
	}
}

func containsAutoResult(raw []byte, want string) bool {
	var result protocol.TaskResult
	if json.Unmarshal(raw, &result) != nil {
		return false
	}
	return result.Output == want
}

// A daemon can crash after its submission was acknowledged but before the
// terminal report. That input may already have executed, so neither the
// orphan-recovery path nor a direct retry may replay it. The sibling control
// task shows the same runtime and catalogue would still claim fresh work.
func TestCodexAutoSubmittedTurnCannotBeRetried(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 2)
	ctx := t.Context()
	fixture := seedAutoRuntime(t, q, router, "submitted", autoCapabilities(true))
	reportAutoModels(t, router, fixture.runtimeID, "auto-model")
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "submitted-agent",
		RuntimeID: fixture.runtimeID, MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "submitted turn")
	submitted := manualAutoTask(t, q, env, issue, agent.ID)
	claimed := requireAutoClaim(t, claimAutoTask(t, router, fixture, autoCapabilities(true)), uuidString(submitted.ID), fixture)
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/start", protocol.StartTaskRequest{
		RuntimeID: claimed.RuntimeID, DispatchedAt: claimed.DispatchedAt,
	}), http.StatusOK)
	checkpointAutoThread(t, router, claimed, "candidate", "thread-submitted")
	checkpointAutoThread(t, router, claimed, "submitted", "thread-submitted")

	requireStatus(t, postBody(t, router, "/api/daemon/runtimes/"+uuidString(fixture.runtimeID)+"/recover-orphans",
		protocol.RecoverOrphansRequest{DaemonID: fixture.daemonID}), http.StatusOK)
	recovered, err := q.GetTask(ctx, submitted.ID)
	if err != nil || recovered.Status != "failed" || recovered.FailureReason.String != "runtime_recovery" {
		t.Fatalf("recovery = %q/%q, err %v", recovered.Status, recovered.FailureReason.String, err)
	}
	if !recovered.CodexSubmitted {
		t.Fatal("test did not acknowledge submission")
	}
	var threadState string
	err = pool.QueryRow(ctx, `SELECT thread_state FROM execution_session WHERE id=$1`, recovered.ExecutionSessionID).Scan(&threadState)
	if err != nil || threadState != "submitted" {
		t.Fatalf("session state = %q, want submitted (err %v)", threadState, err)
	}
	_, err = q.CreateRetryTask(ctx, submitted.ID)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("submitted input was replayed: %v", err)
	}
	tasks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(tasks) != 1 || tasks[0].ID != submitted.ID {
		t.Fatalf("recovery queued a retry for submitted input: %+v, err %v", tasks, err)
	}
	for range 2 {
		err = h.AutoRunTick(ctx, env.WS, schedulerNow())
		if err != nil {
			t.Fatalf("auto-run tick: %v", err)
		}
	}
	afterTicks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(afterTicks) != 1 || afterTicks[0].ID != submitted.ID {
		t.Fatalf("tick resubmitted the failed auto issue: %+v, err %v", afterTicks, err)
	}
	currentIssue, err := q.GetIssue(ctx, issue.ID)
	if err != nil || currentIssue.AutoRun {
		t.Fatalf("failed auto issue stayed opted in: %+v, err %v", currentIssue, err)
	}

	controlIssue := seedAutoRunIssue(t, q, env, agent.ID, "submitted control")
	control := manualAutoTask(t, q, env, controlIssue, agent.ID)
	controlClaim := requireAutoClaim(t, claimAutoTask(t, router, fixture, autoCapabilities(true)), uuidString(control.ID), fixture)
	if controlClaim.CodexThreadID != "" || controlClaim.CodexThreadState != "fresh" {
		t.Fatalf("control claim was bound to the submitted thread: %+v", controlClaim)
	}
}

func TestCodexAutoClaimPreservesFrozenPolicyOnRetry(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 2)
	ctx := t.Context()
	fixture := seedAutoRuntime(t, q, router, "retry", autoCapabilities(true))
	reportAutoModels(t, router, fixture.runtimeID, "auto-model")
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "retry-agent",
		RuntimeID: fixture.runtimeID, Model: pgtype.Text{String: "auto-model", Valid: true}, MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "retry policy")
	first := manualAutoTask(t, q, env, issue, agent.ID)
	if _, err = q.UpdateAgent(ctx, db.UpdateAgentParams{ID: agent.ID, Model: pgtype.Text{String: "manual-model", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE agent SET runtime_id=NULL WHERE id=$1`, agent.ID); err != nil {
		t.Fatal(err)
	}
	claimed := requireAutoClaim(t, claimAutoTask(t, router, fixture, autoCapabilities(true)), uuidString(first.ID), fixture)
	if claimed.Model != "auto-model" {
		t.Fatalf("auto claim model = %q, want frozen auto-model", claimed.Model)
	}
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/start", protocol.StartTaskRequest{
		RuntimeID: claimed.RuntimeID, DispatchedAt: claimed.DispatchedAt,
	}), http.StatusOK)
	requireStatus(t, postBody(t, router, "/api/daemon/tasks/"+claimed.ID+"/fail", protocol.TaskFailRequest{
		Error: "temporary network failure", FailureReason: "provider_network",
	}), http.StatusOK)
	tasks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("retry tasks = %+v, err %v", tasks, err)
	}
	var retry db.Task
	for _, row := range tasks {
		if row.ParentTaskID.Valid {
			retry = row
		}
	}
	if retry.Source != "auto" || retry.Provider != protocol.ProviderCodex || retry.Model.String != "auto-model" ||
		retry.TargetRuntimeID != fixture.runtimeID || retry.Attempt != first.Attempt+1 {
		t.Fatalf("retry lost the frozen policy: %+v", retry)
	}
	retried := requireAutoClaim(t, claimAutoTask(t, router, fixture, autoCapabilities(true)), uuidString(retry.ID), fixture)
	if retried.Model != "auto-model" || retried.Source != "auto" {
		t.Fatalf("retried claim = %+v, want frozen auto snapshot", retried)
	}
}

func TestCodexAutoDowngradeCannotClaim(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 2)
	ctx := t.Context()
	fixture := seedAutoRuntime(t, q, router, "downgrade", autoCapabilities(true))
	reportAutoModels(t, router, fixture.runtimeID, "auto-model")
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "downgrade-agent",
		RuntimeID: fixture.runtimeID, MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "downgrade")
	task := manualAutoTask(t, q, env, issue, agent.ID)

	requireStatus(t, postBody(t, router, "/api/daemon/register", protocol.DaemonRegisterRequest{
		DaemonID: fixture.daemonID,
		Runtimes: []protocol.DaemonRegisterRuntime{{
			Provider: protocol.ProviderCodex, Capabilities: autoCapabilities(false), MaxConcurrentTasks: 1,
		}},
	}), http.StatusOK)
	reportAutoModels(t, router, fixture.runtimeID, "auto-model")
	row, err := q.GetAgentRuntime(ctx, fixture.runtimeID)
	if err != nil || row.CodexAuto {
		t.Fatalf("downgraded registration kept codex_auto = %v, err %v", row.CodexAuto, err)
	}
	if got := claimAutoTask(t, router, fixture, autoCapabilities(true)); len(got) != 0 {
		t.Fatalf("downgraded runtime claimed auto task despite claiming the capability: %+v", got)
	}
	current, err := q.GetTask(ctx, task.ID)
	if err != nil || current.Status != "queued" {
		t.Fatalf("rejected claim changed the task: %+v, err %v", current, err)
	}
}
