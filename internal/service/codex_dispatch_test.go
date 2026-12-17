package service

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	db "nontica/pkg/db/generated"
)

func seedCodexDispatchFixture(t *testing.T, q *db.Queries) *providerFixture {
	t.Helper()
	fixture := seedProviderFixture(t, q, "codex", 4, 4)
	if err := q.UpdateRuntimeModels(context.Background(), db.UpdateRuntimeModelsParams{
		ID:     fixture.runtime.ID,
		Models: []byte(`[{"id":"gpt-test","provider":"openai"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func seedCodexDispatchTask(t *testing.T, q *db.Queries, fixture *providerFixture, source, prompt string) db.Task {
	t.Helper()
	task, err := q.CreateTask(context.Background(), db.CreateTaskParams{
		AgentID:     fixture.agent.ID,
		Source:      source,
		Priority:    0,
		Prompt:      prompt,
		Cwd:         "/tmp/nontica-codex-dispatch-test",
		Model:       nullableString("gpt-test"),
		WorkspaceID: fixture.wsID,
		ProjectID:   fixture.projectID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func claimCodexDispatchTask(t *testing.T, q *db.Queries, fixture *providerFixture, task db.Task) db.Task {
	t.Helper()
	claimed, err := q.ClaimNextTask(context.Background(), db.ClaimNextTaskParams{
		RuntimeID: fixture.runtime.ID,
		StaleSecs: 150,
	})
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != task.ID {
		t.Fatalf("claimed %s, want %s", uuidString(claimed.ID), uuidString(task.ID))
	}
	if _, startErr := q.StartTaskForClaim(context.Background(), db.StartTaskForClaimParams{
		ID:           claimed.ID,
		RuntimeID:    fixture.runtime.ID,
		DispatchedAt: claimed.DispatchedAt,
	}); startErr != nil {
		t.Fatal(startErr)
	}
	current, err := q.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func supplementStatus(t *testing.T, pool *pgxpool.Pool, id pgtype.UUID) string {
	t.Helper()
	var status string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM task_supplement WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestClaimNextTaskCodexIndependentSourcesOnly(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	cases := []struct {
		name         string
		source       string
		conversation bool
		issue        bool
		wantClaimed  bool
	}{
		{name: "api independent", source: "api", wantClaimed: true},
		{name: "cli independent", source: "cli", wantClaimed: true},
		{name: "auto waits", source: "auto", wantClaimed: false},
		{name: "conversation waits", source: "api", conversation: true, wantClaimed: false},
		{name: "issue waits", source: "api", issue: true, wantClaimed: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := seedCodexDispatchFixture(t, q)
			task := seedCodexDispatchTask(t, q, fixture, tc.source, tc.name)
			if tc.conversation {
				conv, err := q.CreateConversation(ctx, db.CreateConversationParams{
					WorkspaceID: fixture.wsID,
					ProjectID:   fixture.projectID,
					AgentID:     fixture.agent.ID,
					Title:       "",
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE task SET conversation_id = $1 WHERE id = $2`, conv.ID, task.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.issue {
				issue, err := q.CreateIssue(ctx, db.CreateIssueParams{
					WorkspaceID:  fixture.wsID,
					ProjectID:    fixture.projectID,
					Title:        "codex dispatch",
					Description:  "first comment",
					Status:       "open",
					Cwd:          "/tmp/nontica-codex-dispatch-test",
					ContextFiles: []byte("[]"),
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE task SET issue_id = $1 WHERE id = $2`, issue.ID, task.ID); err != nil {
					t.Fatal(err)
				}
			}

			claimed, err := svc.ClaimTasksForRuntimes(ctx, []string{uuidString(fixture.runtime.ID)}, 5, 150)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantClaimed {
				if len(claimed) != 1 || claimed[0].ID != task.ID {
					t.Fatalf("claimed %v, want only %s", codexClaimIDs(claimed), uuidString(task.ID))
				}
				return
			}
			if len(claimed) != 0 {
				t.Fatalf("claimed %v, want no tasks", codexClaimIDs(claimed))
			}
		})
	}
}

func codexClaimIDs(tasks []db.Task) []string {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, uuidString(task.ID))
	}
	return ids
}

func TestPiSupplementClaimKeepsDeliveredSemantics(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	fixture := seedProviderFixture(t, q, "pi", 4, 4)
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     fixture.agent.ID,
		Source:      "api",
		Prompt:      "pi supplement flow",
		Cwd:         "/tmp/nontica-pi-supplement-test",
		WorkspaceID: fixture.wsID,
		ProjectID:   fixture.projectID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, statusErr := pool.Exec(ctx, `UPDATE task SET status = 'running' WHERE id = $1`, task.ID); statusErr != nil {
		t.Fatal(statusErr)
	}
	supplement, err := q.CreateSupplement(ctx, db.CreateSupplementParams{
		TaskID:  task.ID,
		Message: "pi steer",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := q.ClaimPendingSupplements(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Status != "delivered" || !claimed[0].DeliveredAt.Valid {
		t.Fatalf("pi claim = %+v, want immediately delivered with a timestamp", claimed)
	}
	acked, err := q.AckSupplement(ctx, db.AckSupplementParams{Status: "rejected", ID: supplement.ID})
	if err != nil {
		t.Fatal(err)
	}
	if acked.Status != "rejected" {
		t.Fatalf("pi ack status = %q, want rejected to overwrite delivered", acked.Status)
	}
	repeat, err := q.ClaimPendingSupplements(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repeat) != 0 {
		t.Fatalf("pi repeated claim = %+v, want none", repeat)
	}
}

func TestCodexSupplementClaimWaitsForAck(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	task := seedCodexDispatchTask(t, q, fixture, "api", "codex supplement flow")
	claimCodexDispatchTask(t, q, fixture, task)
	supplement, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{
		TaskID:  task.ID,
		Message: "also check the edge case",
	})
	if err != nil {
		t.Fatal(err)
	}

	firstClaim, err := q.ClaimPendingSupplements(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(firstClaim) != 1 || firstClaim[0].ID != supplement.ID {
		t.Fatalf("first codex claim = %+v, want one supplement", firstClaim)
	}
	if firstClaim[0].Status != "pending" || !firstClaim[0].DeliveredAt.Valid {
		t.Fatalf("claimed codex supplement status=%q delivered_at.valid=%t, want pending with a claim marker",
			firstClaim[0].Status, firstClaim[0].DeliveredAt.Valid)
	}
	secondClaim, err := q.ClaimPendingSupplements(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondClaim) != 0 {
		t.Fatalf("second codex claim returned %+v, want none", secondClaim)
	}
	acked, err := q.AckSupplement(ctx, db.AckSupplementParams{Status: "delivered", ID: supplement.ID})
	if err != nil {
		t.Fatal(err)
	}
	if acked.Status != "delivered" || !acked.DeliveredAt.Valid {
		t.Fatalf("acked codex supplement status=%q delivered_at.valid=%t, want delivered with a timestamp",
			acked.Status, acked.DeliveredAt.Valid)
	}
	if _, lateErr := q.AckSupplement(ctx, db.AckSupplementParams{Status: "rejected", ID: supplement.ID}); !errors.Is(lateErr, pgx.ErrNoRows) {
		t.Fatalf("second codex ack error = %v, want pgx.ErrNoRows", lateErr)
	}
}

func TestCodexCompleteRejectsUnconfirmedSupplement(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	task := seedCodexDispatchTask(t, q, fixture, "api", "complete with unconfirmed steer")
	claimCodexDispatchTask(t, q, fixture, task)
	supplement, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimErr := q.ClaimPendingSupplements(ctx, task.ID); claimErr != nil {
		t.Fatal(claimErr)
	}
	if _, _, err := svc.CompleteIssueRun(ctx, task.ID, CompleteIssueRunInput{}); err != nil {
		t.Fatal(err)
	}
	if status := supplementStatus(t, pool, supplement.ID); status != "rejected" {
		t.Fatalf("supplement status after complete = %q, want rejected", status)
	}
	if _, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "late"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("late codex create after complete error = %v, want pgx.ErrNoRows", err)
	}
	if _, err := q.AckSupplement(ctx, db.AckSupplementParams{Status: "delivered", ID: supplement.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("late codex ack after complete error = %v, want pgx.ErrNoRows", err)
	}
}

func TestCodexFailRejectsUnconfirmedSupplement(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	task := seedCodexDispatchTask(t, q, fixture, "api", "fail with unconfirmed steer")
	claimCodexDispatchTask(t, q, fixture, task)
	supplement, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ClaimPendingSupplements(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := svc.FailTaskWithRetry(ctx, task.ID, FailTaskInput{Error: "boom"}); err != nil {
		t.Fatal(err)
	}
	if status := supplementStatus(t, pool, supplement.ID); status != "rejected" {
		t.Fatalf("supplement status after fail = %q, want rejected", status)
	}
	if _, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "late"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("late codex create after fail error = %v, want pgx.ErrNoRows", err)
	}
}

func TestCodexRecoveryRejectsUnconfirmedSupplement(t *testing.T) {
	pool := newTestPool(t)
	q := db.New(pool)
	svc := New(pool)
	ctx := context.Background()

	fixture := seedCodexDispatchFixture(t, q)
	task := seedCodexDispatchTask(t, q, fixture, "api", "recovery with unconfirmed steer")
	claimCodexDispatchTask(t, q, fixture, task)
	supplement, err := q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "steer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimErr := q.ClaimPendingSupplements(ctx, task.ID); claimErr != nil {
		t.Fatal(claimErr)
	}
	if _, statusErr := pool.Exec(ctx,
		`UPDATE task SET status = 'failed', completed_at = now(), failure_reason = 'unknown'
		 WHERE id = $1`, task.ID); statusErr != nil {
		t.Fatal(statusErr)
	}
	failed, err := q.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := svc.RetryFailedTask(ctx, failed); err != nil || retry != nil {
		t.Fatalf("RetryFailedTask = %v, %v; want nil, nil for a non-retryable failure", retry, err)
	}
	if status := supplementStatus(t, pool, supplement.ID); status != "rejected" {
		t.Fatalf("supplement status after recovery = %q, want rejected", status)
	}
	if _, err := q.AckSupplement(ctx, db.AckSupplementParams{Status: "delivered", ID: supplement.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("late codex ack after recovery error = %v, want pgx.ErrNoRows", err)
	}
}
