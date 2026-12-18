package handler

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// Exercise the actual scheduler, claim and MCP scope. No request is allowed
// to assert that it originated with a human or to pick a different agent.
func TestCodexAutoDelegation(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	ctx := t.Context()
	env := seedAutoRunEnv(t, q, 2)
	agent := seedAutoRunAgent(t, q, env, "codex", "automatic")
	rt, err := q.GetAgentRuntime(ctx, agent.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	source := seedAutoRunIssue(t, q, env, agent.ID, "source")
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true, models='[{"id":"model"}]' WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	h.Cfg.HumanToken = ""
	if _, err = h.EnqueueAutoRun(ctx, env.WS, source); err == nil {
		t.Fatal("open credentials accepted")
	}
	h.Cfg.HumanToken = runMCPTestHumanAuth
	if err = h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
		t.Fatal(err)
	}
	claim := postBody(t, router, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{
		DaemonID: rt.DaemonID, RuntimeIDs: []string{uuidString(rt.ID)}, MaxTasks: 1,
		Capabilities: []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions, protocol.CapabilityCodexAuto},
	})
	requireStatus(t, claim, 200)
	rows := decodeBody[protocol.ClaimTasksResponse](t, claim).Tasks
	if len(rows) != 1 || rows[0].Source != "auto" || !rows[0].RunMCP || rows[0].IssueID != uuidString(source.ID) {
		t.Fatalf("unexpected claim %+v", rows)
	}
	run := rows[0]
	startClaimedRun(t, q, run.ID)
	fx := &runMCPFixture{pool: pool, h: h, q: q, env: env, human: router, mcp: runMCPRouter(h, true), taskID: run.ID,
		identity: protocol.RunMCPRequest{DaemonID: rt.DaemonID, RuntimeID: run.RuntimeID, DispatchedAt: run.DispatchedAt, SessionGeneration: run.SessionGeneration}}
	if tools := fx.listTools(t); len(tools) != 2 || tools[0].Name != "nontica_api" || tools[1].Name != "nontica_run_issue" {
		t.Fatalf("tools=%v", tools)
	}
	fx.toolError(t, "nontica_api", map[string]any{"action": "update_issue", "issue_id": run.IssueID, "auto_run": false}, "read-only")
	requireStatus(t, postJSON(t, router, wsPrefix(env)+"/tasks/"+run.ID+"/steer", `{"message":"steer"}`), 409)
	if c := commentOn(t, router, env, source.ID, "human"); c.Dispatch != "queued" || c.Run == nil || c.Run.Source != "api" {
		t.Fatalf("human joined automated run %+v", c)
	}
	const tool = "nontica_run_issue"
	args := func(issue db.Issue) map[string]any {
		return map[string]any{"issue_id": uuidString(issue.ID), "prompt": "continue"}
	}
	off := seedIssueFor(t, q, env, agent.ID, "not opted in")
	fx.toolError(t, tool, args(off), "opted")
	wrong := seedAutoRunIssue(t, q, env, env.Agent.ID, "Pi")
	fx.toolError(t, tool, args(wrong), "default agent")
	noDefault := seedAutoRunIssue(t, q, env, pgtype.UUID{}, "no default")
	fx.toolError(t, tool, args(noDefault), "default agent")
	if _, lookupErr := q.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{WorkspaceID: env.WS.ID, SystemKey: pgtype.Text{String: NinoSystemKey, Valid: true}}); !errors.Is(lookupErr, pgx.ErrNoRows) {
		t.Fatalf("rejected delegation bootstrapped Nino: %v", lookupErr)
	}
	busy := seedAutoRunIssue(t, q, env, agent.ID, "queued human")
	human := commentOn(t, router, env, busy.ID, "manual only")
	fx.toolError(t, tool, args(busy), "active run")
	if human.Run == nil {
		t.Fatal("no manual task")
	}
	manualID, err := parseUUID(human.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if manual, readErr := q.GetTask(ctx, manualID); readErr != nil || manual.Prompt != "manual only" || len(manual.CoalescedCommentIds) != 0 {
		t.Fatalf("merged: %v %v", manual, readErr)
	}
	// Even the same Agent can own an older Pi session after a Nino switch.
	legacy := seedAutoRunIssue(t, q, env, agent.ID, "legacy Pi session")
	if _, err = pool.Exec(ctx, `INSERT INTO execution_session(workspace_id,issue_id,agent_id,provider) VALUES($1,$2,$3,'pi')`, env.WS.ID, legacy.ID, agent.ID); err != nil {
		t.Fatal(err)
	}
	fx.toolError(t, tool, args(legacy), "Codex target")
	if leftover, readErr := q.ListTasksByIssue(ctx, legacy.ID); readErr != nil || len(leftover) != 0 {
		t.Fatalf("cross-engine task committed: %+v %v", leftover, readErr)
	}
	target := seedAutoRunIssue(t, q, env, agent.ID, "target")
	forged := args(target)
	forged["source"] = "api"
	fx.toolError(t, tool, forged, "unsupported tool argument")
	note := args(target)
	note["prompt"] = "/note test"
	fx.toolError(t, tool, note, "unattended")
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET models='[]' WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	fx.toolError(t, tool, args(target), "codex-auto-v1")
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET models='[{"id":"model"}]' WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	fx.toolError(t, tool, args(target), "disabled")
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config=$2 WHERE id=$1`, env.WS.ID, env.WS.AutoRunConfig); err != nil {
		t.Fatal(err)
	}
	result := fx.mustCall(t, tool, args(target))
	fx.toolError(t, tool, args(target), "open")
	extra := seedAutoRunIssue(t, q, env, agent.ID, "extra")
	fx.toolError(t, tool, args(extra), "budget")
	children, err := q.ListTasksByIssue(ctx, target.ID)
	if err != nil || len(children) != 1 || children[0].Source != "auto" || children[0].Provider != "codex" || !strings.Contains(result, uuidString(children[0].ID)) {
		t.Fatalf("child: %+v %v %s", children, err, result)
	}
	comments := listIssueComments(t, router, env, target.ID)
	if len(comments) != 2 || comments[1].Type != service.CommentTypeStatusChange || comments[0].AuthorType != "agent" || comments[0].SourceTaskID == nil || *comments[0].SourceTaskID != run.ID || comments[0].Dispatch != "queued" {
		t.Fatalf("wrong attribution: %+v", comments)
	}
	if n, countErr := q.CountActiveAutoRunTasks(ctx, env.WS.ID); countErr != nil || n != 2 {
		t.Fatalf("budget %d %v", n, countErr)
	}
	// After a failed delegation, even an explicit opt-in with a Pi
	// default must not replay the delegated prompt as the description.
	if _, err = pool.Exec(ctx, `UPDATE task SET status='dispatched',runtime_id=$2,dispatched_at=now() WHERE id=$1`, children[0].ID, rt.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = h.Svc.FailTaskWithRetry(ctx, children[0].ID, service.FailTaskInput{FailureReason: "agent_error"}); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE issue SET auto_run=(id=$1),default_agent_id=$2 WHERE workspace_id=$3`, target.ID, env.Agent.ID, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	if err = h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
		t.Fatal(err)
	}
	after, err := q.ListTasksByIssue(ctx, target.ID)
	if err != nil || len(after) != 2 {
		t.Fatalf("re-enabled target: %+v %v", after, err)
	}
	for _, row := range after {
		if row.ID != children[0].ID && (row.Provider != "pi" || row.Prompt != "target") {
			t.Fatalf("delegated input crossed engines: %+v", row)
		}
	}
}

func TestAutoAdmissionSerializesAcrossIssues(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	env := seedAutoRunEnv(t, q, 1)
	ctx := t.Context()
	issues := []db.Issue{seedAutoRunIssue(t, q, env, env.Agent.ID, "A"), seedAutoRunIssue(t, q, env, env.Agent.ID, "B")}
	var wg sync.WaitGroup
	errs := make(chan error, len(issues))
	for _, issue := range issues {
		wg.Go(func() { _, err := h.EnqueueAutoRun(ctx, env.WS, issue); errs <- err })
	}
	wg.Wait()
	close(errs)
	var denied int
	for err := range errs {
		if errors.Is(err, service.ErrAutoBudget) {
			denied++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if n, err := q.CountActiveAutoRunTasks(ctx, env.WS.ID); err != nil || n != 1 || denied != 1 {
		t.Fatalf("count=%d denied=%d err=%v", n, denied, err)
	}
}

// A swept parent is already terminal when RetryFailedTask is called. A
// concurrent admission may have consumed its old slot in the meantime.
func TestAutoOrphanRetryRechecksBudget(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	env := seedAutoRunEnv(t, q, 1)
	ctx := t.Context()
	agent := seedAutoRunAgent(t, q, env, "codex", "auto-retry")
	if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true,models='[{"id":"first"}]' WHERE id=$1`, agent.RuntimeID); err != nil {
		t.Fatal(err)
	}
	first := seedAutoRunIssue(t, q, env, agent.ID, "first")
	next := seedAutoRunIssue(t, q, env, env.Agent.ID, "next")
	parent, err := h.EnqueueAutoRun(ctx, env.WS, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE task SET status='failed',failure_reason='runtime_recovery',max_attempts=3 WHERE id=$1`, parent.ID); err != nil {
		t.Fatal(err)
	}
	failed, err := q.GetTask(ctx, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.EnqueueAutoRun(ctx, env.WS, next)
	if err != nil {
		t.Fatal(err)
	}
	retry := func(want bool) {
		t.Helper()
		child, retryErr := h.Svc.RetryFailedTask(ctx, failed)
		if retryErr != nil || (child != nil) != want || child != nil && (child.Source != "auto" || child.Provider != "codex" || child.ParentTaskID != failed.ID) {
			t.Fatalf("retry %+v err=%v want=%v", child, retryErr, want)
		}
	}
	retry(false)
	if _, err = q.CancelQueuedTask(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	retry(false)
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{"enabled":true}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	retry(true)
	retry(false)
}

func TestAutoWindowCheckedAfterBudgetLock(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	env := seedAutoRunEnv(t, q, 1)
	ctx := t.Context()
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "window")
	if _, err := pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{"enabled":true,"busy":[{"days":[6],"start":"09:00","end":"18:00"}]}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = db.New(tx).LockAutoRunBudget(ctx, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	busy := make(chan struct{})
	clock := func() time.Time {
		select {
		case <-busy:
			return schedulerNow().Add(6 * time.Hour)
		default:
			return schedulerNow()
		}
	}
	outcome := make(chan error, 1)
	go func() { _, e := h.enqueueIssueRun(ctx, env.WS, issue, clock); outcome <- e }()
	// The scheduler must have the Issue locked before we advance the clock.
	for deadline := time.Now().Add(3 * time.Second); ; {
		if _, lockErr := q.TryLockClaimIssue(ctx, issue.ID); errors.Is(lockErr, pgx.ErrNoRows) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("admission did not wait for budget")
		}
		time.Sleep(time.Millisecond)
	}
	close(busy)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-outcome; !errors.Is(err, service.ErrAutoWindow) {
		t.Fatalf("admission after busy window: %v", err)
	}
}

func TestCodexAutoStopsAfterTerminal(t *testing.T) {
	for _, mode := range []string{"cancel", "exhausted", "disabled", "disabled-orphan"} {
		t.Run(mode, func(t *testing.T) {
			pool := newTestPool(t)
			h, q, router := newUIHandler(t, pool, &fakeNotifier{})
			env := seedAutoRunEnv(t, q, 1)
			ctx := t.Context()
			a := seedAutoRunAgent(t, q, env, "codex", "auto")
			if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true,models='[{"id":"first"}]' WHERE id=$1`, a.RuntimeID); err != nil {
				t.Fatal(err)
			}
			issue := seedAutoRunIssue(t, q, env, a.ID, "stop")
			task, err := h.EnqueueAutoRun(ctx, env.WS, issue)
			if err != nil {
				t.Fatal(err)
			}
			claims, err := h.Svc.ClaimTasksWithCapabilities(ctx, []string{uuidString(a.RuntimeID)}, 1, 150, true, false, true)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claim %v %v", claims, err)
			}
			id := uuidString(task.ID)
			startClaimedRun(t, q, id)
			switch mode {
			case "exhausted":
				if _, err = pool.Exec(ctx, `UPDATE task SET max_attempts=attempt WHERE id=$1`, task.ID); err != nil {
					t.Fatal(err)
				}
			case "disabled", "disabled-orphan":
				requireStatus(t, requestJSON(t, router, "PATCH", issuePath(env, issue.ID), `{"auto_run":false}`), 200)
			}
			switch mode {
			case "cancel":
				requireStatus(t, postJSON(t, router, wsPrefix(env)+"/tasks/"+id+"/cancel", ""), 200)
				requireStatus(t, postJSON(t, router, "/api/daemon/tasks/"+id+"/cancel-ack", "{}"), 200)
			case "disabled-orphan":
				failed, failErr := q.FailActiveTasksForRuntime(ctx, a.RuntimeID)
				if failErr != nil || len(failed) != 1 {
					t.Fatal(failErr)
				}
				if child, retryErr := h.Svc.RetryFailedTask(ctx, failed[0]); retryErr != nil || child != nil {
					t.Fatalf("revoked retry %+v %v", child, retryErr)
				}
				h.AdvanceIssuesForTasks(ctx, failed)
			default:
				_, changed, retry, failErr := h.Svc.FailTaskWithRetry(ctx, task.ID, service.FailTaskInput{FailureReason: "runtime_recovery"})
				if failErr != nil || !changed || retry != nil {
					t.Fatalf("unexpected retry: %+v %v", retry, failErr)
				}
			}
			for range 2 {
				if err = h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
					t.Fatal(err)
				}
			}
			current, err := q.GetIssue(ctx, issue.ID)
			if err != nil || current.AutoRun || current.Status != "open" {
				t.Fatalf("terminal: %+v %v", current, err)
			}
			if rows, readErr := q.ListTasksByIssue(ctx, issue.ID); readErr != nil || len(rows) != 1 {
				t.Fatalf("automatic replay %v %v", rows, readErr)
			}
		})
	}
}

func TestCodexQueuedAutoOwnsFirstClaimBeforeManualComment(t *testing.T) {
	pool := newTestPool(t)
	h, q, human := newUIHandler(t, pool, &fakeNotifier{})
	router := newAutoRecoveryRouter(h)
	env := seedAutoRunEnv(t, q, 1)
	ctx := t.Context()
	legacy := seedAutoRuntime(t, q, router, "manual-only", autoCapabilities(false))
	modern := seedAutoRuntime(t, q, router, "auto", autoCapabilities(true))
	for _, rt := range []autoRuntimeFixture{legacy, modern} {
		reportAutoModels(t, router, rt.runtimeID, "auto-model")
	}
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Provider: protocol.ProviderCodex, Name: "unbound", MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedAutoRunIssue(t, q, env, agent.ID, "first automatic task")
	auto, err := h.EnqueueAutoRun(ctx, env.WS, issue)
	if err != nil {
		t.Fatal(err)
	}
	comment := commentOn(t, human, env, issue.ID, "later manual comment")
	if comment.Run == nil || comment.Run.Source != "api" {
		t.Fatalf("manual comment was not queued separately: %+v", comment)
	}
	if got := claimAutoTask(t, router, legacy, autoCapabilities(false)); len(got) != 0 {
		t.Fatalf("manual-only runtime took the session: %+v", got)
	}
	run := requireAutoClaim(t, claimAutoTask(t, router, modern, autoCapabilities(true)), uuidString(auto.ID), modern)
	startClaimedRun(t, q, run.ID)
	for _, state := range []string{"candidate", "submitted", "confirmed"} {
		checkpointAutoThread(t, router, run, state, "auto-first")
	}
	requireStatus(t, postJSON(t, router, "/api/daemon/tasks/"+run.ID+"/complete", `{"output":"done"}`), 200)
	if count, countErr := q.CountActiveAutoRunTasks(ctx, env.WS.ID); countErr != nil || count != 0 {
		t.Fatalf("automatic budget not released: %d, %v", count, countErr)
	}
	if got := claimAutoTask(t, router, legacy, autoCapabilities(false)); len(got) != 0 {
		t.Fatalf("manual-only runtime took the bound session: %+v", got)
	}
	if got := claimAutoTask(t, router, modern, autoCapabilities(true)); len(got) != 1 || got[0].ID != comment.Run.ID || got[0].Source != "api" {
		t.Fatalf("manual comment did not follow original owner: %+v", got)
	}
}
