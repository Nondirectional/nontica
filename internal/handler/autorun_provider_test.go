package handler

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

func seedAutoRunAgent(t *testing.T, q *db.Queries, env testEnv, provider, name string) db.Agent {
	t.Helper()
	runtime := seedRuntimeForProvider(t, q, provider, nil)
	agent, err := q.CreateAgent(context.Background(), db.CreateAgentParams{
		WorkspaceID:        env.WS.ID,
		Name:               name,
		Provider:           provider,
		RuntimeID:          runtime.ID,
		MaxConcurrentTasks: 2,
	})
	if err != nil {
		t.Fatalf("seed %s agent: %v", provider, err)
	}
	return agent
}

// TestAutoRunSkipsCodexWithoutSpendingBudget covers pre-P7 registrations. The scheduler
// keeps unsupported Codex issues open and uses the whole budget for eligible Pi issues.
// The skip happens in enqueueIssueRun by rolling back all writes after
// checking the frozen session and target.
func TestAutoRunSkipsCodexWithoutSpendingBudget(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	ctx := context.Background()

	env := seedAutoRunEnv(t, q, 1)
	codexAgent := seedAutoRunAgent(t, q, env, protocol.ProviderCodex, "auto-codex")
	piAgent := seedAutoRunAgent(t, q, env, protocol.ProviderPi, "auto-pi")

	codexIssue := seedAutoRunIssue(t, q, env, codexAgent.ID, "legacy runtime lacks unattended capability")
	piIssue := seedAutoRunIssue(t, q, env, piAgent.ID, "pi may run now")
	// The scheduler reads issue rows from ListOpenAutoRunIssues; use the row
	// it will actually see, not the INSERT return value, when pinning order.
	listed, err := q.ListOpenAutoRunIssues(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range listed {
		if listed[i].ID.Bytes == codexIssue.ID.Bytes {
			codexIssue = listed[i]
		}
		if listed[i].ID.Bytes == piIssue.ID.Bytes {
			piIssue = listed[i]
		}
	}
	resolved, err := h.resolveAgentForTaskCtx(ctx, env.WS.ID, uuidString(codexIssue.DefaultAgentID), nil)
	if err != nil {
		t.Fatalf("resolve Codex issue agent: %v", err)
	}
	if resolved.Provider != protocol.ProviderCodex {
		t.Fatalf("resolved provider = %q, want codex", resolved.Provider)
	}
	// Candidate ordering puts Codex first: a fixed implementation that spent
	// the slot before discovering the provider would starve Pi.
	if _, err = pool.Exec(ctx,
		`UPDATE issue SET created_at = now() - interval '1 hour' WHERE id = $1`, codexIssue.ID); err != nil {
		t.Fatal(err)
	}

	if err = h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
		t.Fatalf("tick: %v", err)
	}

	codexTasks, err := q.ListTasksByIssue(ctx, codexIssue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(codexTasks) != 0 {
		t.Fatalf("Codex issue queued %d auto tasks, want 0", len(codexTasks))
	}
	piTasks, err := q.ListTasksByIssue(ctx, piIssue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(piTasks) != 1 || piTasks[0].Source != taskSourceAuto {
		t.Fatalf("Pi issue queued %+v, want exactly one auto task", piTasks)
	}
	if piTasks[0].Provider != protocol.ProviderPi {
		t.Fatalf("queued task provider = %q, want pi", piTasks[0].Provider)
	}
	if got := issueStatus(t, q, codexIssue.ID); got != service.IssueStatusOpen {
		t.Fatalf("skipped Codex issue status = %q, want open", got)
	}
	var commentCount int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM issue_comment WHERE issue_id = $1`, codexIssue.ID).Scan(&commentCount); err != nil {
		t.Fatal(err)
	}
	if commentCount != 0 {
		t.Fatalf("skipped Codex issue wrote %d comments, want 0", commentCount)
	}
	active, err := q.CountActiveAutoRunTasks(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Fatalf("active auto tasks = %d, want 1 (the Pi run only)", active)
	}
}

// TestAutoRunProjectDefaultCodexSkipsWithoutFirstComment pins the review
// finding: when Codex comes from the project default rather than the issue,
// the single transaction must still roll back the synthetic first
// member comment. A skipped issue leaves no comment, task or budget use.
func TestAutoRunProjectDefaultCodexSkipsWithoutFirstComment(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	ctx := context.Background()
	env := seedAutoRunEnv(t, q, 1)

	codexAgent := seedAutoRunAgent(t, q, env, protocol.ProviderCodex, "project-default-codex")
	piAgent := seedAutoRunAgent(t, q, env, protocol.ProviderPi, "other-pi")
	if _, err := q.UpdateProject(ctx, db.UpdateProjectParams{
		ID:             env.Project.ID,
		DefaultAgentID: codexAgent.ID,
	}); err != nil {
		t.Fatalf("set project default: %v", err)
	}

	codexIssue := seedAutoRunIssue(t, q, env, pgtype.UUID{}, "project default codex")
	piIssue := seedAutoRunIssue(t, q, env, piAgent.ID, "explicit pi still runs")

	if err := h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
		t.Fatalf("tick: %v", err)
	}

	for _, issue := range []db.Issue{codexIssue, piIssue} {
		var memberCommentCount int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM issue_comment WHERE issue_id = $1 AND author_type = 'member'`, issue.ID,
		).Scan(&memberCommentCount); err != nil {
			t.Fatal(err)
		}
		tasks, err := q.ListTasksByIssue(ctx, issue.ID)
		if err != nil {
			t.Fatal(err)
		}
		if issue.ID.Bytes == codexIssue.ID.Bytes {
			if memberCommentCount != 0 || len(tasks) != 0 {
				t.Fatalf("project-default Codex issue wrote %d member comments and %d tasks, want 0/0", memberCommentCount, len(tasks))
			}
			if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
				t.Fatalf("skipped issue status = %q, want open", got)
			}
			continue
		}
		if memberCommentCount != 1 || len(tasks) != 1 {
			t.Fatalf("Pi issue wrote %d member comments and %d tasks, want 1/1", memberCommentCount, len(tasks))
		}
		if !tasks[0].TriggerCommentID.Valid {
			t.Fatal("Pi task lost its trigger comment link")
		}
	}
}

// TestAutoRunFallbackPiStillEnqueues pins the default/fallback edge: an issue
// with no usable explicit agent resolves to the workspace agent, which stays
// Pi and must keep scheduling even while explicit Codex issues are skipped.
func TestAutoRunFallbackPiStillEnqueues(t *testing.T) {
	pool := newTestPool(t)
	h, q, _ := newUIHandler(t, pool, &fakeNotifier{})
	ctx := context.Background()
	env := seedAutoRunEnv(t, q, 1)

	issue := seedAutoRunIssue(t, q, env, pgtype.UUID{}, "fallback to Nino")
	if err := h.AutoRunTick(ctx, env.WS, time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("tick: %v", err)
	}
	tasks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Provider != protocol.ProviderPi {
		t.Fatalf("fallback tasks = %+v, want exactly one Pi task", tasks)
	}
}
