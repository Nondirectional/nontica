package service

import (
	"context"
	"testing"
	"time"

	db "nontica/pkg/db/generated"
)

func TestCodexSubmissionReplayRequiresLiveClaim(t *testing.T) {
	for _, reason := range []string{"cancel", "recovery"} {
		t.Run(reason, func(t *testing.T) {
			svc := New(newTestPool(t))
			ctx, q := t.Context(), svc.DB
			f := seedCodexDispatchFixture(t, q)
			task := seedSessionTask(t, q, f, seedSessionIssue(t, q, f), "once")
			claimed := claimSession(t, svc, []string{uuidString(f.runtime.ID)}, true)
			if len(claimed) != 1 || claimed[0].ID != task.ID {
				t.Fatal("missing claim")
			}
			startSessionTask(t, q, claimed[0], f.runtime.ID)
			report := CodexCheckpoint{TaskID: task.ID, RuntimeID: f.runtime.ID, DispatchedAt: claimed[0].DispatchedAt.Time, Generation: task.SessionGeneration, ThreadID: "once"}
			for _, state := range []string{"candidate", "submitted"} {
				report.State = state
				if err := svc.CheckpointCodexThread(ctx, report); err != nil {
					t.Fatal(err)
				}
			}
			if reason == "cancel" {
				if _, err := q.RequestTaskCancel(ctx, task.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				failed, err := q.FailActiveTasksForRuntime(ctx, f.runtime.ID)
				if err != nil || len(failed) != 1 {
					t.Fatalf("recovery %v %v", failed, err)
				}
				if retry, retryErr := svc.RetryFailedTask(ctx, failed[0]); retryErr != nil || retry != nil {
					t.Fatalf("unexpected retry %v %v", retry, retryErr)
				}
			}
			if err := svc.CheckpointCodexThread(ctx, report); err != ErrStaleSession {
				t.Fatalf("renewed permission after %s: %v", reason, err)
			}
			if reason == "recovery" {
				report.State, report.TerminalReplay = "confirmed", true
				if err := svc.CheckpointCodexThread(ctx, report); err != nil {
					t.Fatal(err)
				}
				s, err := q.GetExecutionSession(ctx, task.ExecutionSessionID)
				if err != nil || s.ThreadState != "confirmed" {
					t.Fatalf("missed replay %v %v", s, err)
				}
				next := seedSessionTask(t, q, f, db.Issue{ID: task.IssueID}, "new")
				again := claimSession(t, svc, []string{uuidString(f.runtime.ID)}, true)
				if len(again) != 1 || again[0].ID != next.ID {
					t.Fatal("next claim unavailable")
				}
				report.State = "lost"
				if err = svc.CheckpointCodexThread(ctx, report); err != nil {
					t.Fatal(err)
				}
				s, err = q.GetExecutionSession(ctx, task.ExecutionSessionID)
				if err != nil || s.ThreadState != "confirmed" {
					t.Fatalf("overwrote new claim %v %v", s, err)
				}
			}
		})
	}
}

// Hold the first lock of comment dispatch. Wait for an actual blocked
// terminal transaction, then take the task lock and insert the steer. A
// task-first terminal path would deadlock at this point.
func TestIssueSteerAndTerminalLockOrder(t *testing.T) {
	for _, terminal := range []string{"completed", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			svc := New(newTestPool(t))
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			f := seedCodexDispatchFixture(t, svc.DB)
			issue := seedSessionIssue(t, svc.DB, f)
			task := seedSessionTask(t, svc.DB, f, issue, "test")
			claimed := claimSession(t, svc, []string{uuidString(f.runtime.ID)}, true)
			if len(claimed) != 1 || claimed[0].ID != task.ID {
				t.Fatal("missing claim")
			}
			startSessionTask(t, svc.DB, claimed[0], f.runtime.ID)
			tx, err := svc.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			q := db.New(tx)
			if _, err = q.GetIssueForUpdate(ctx, db.GetIssueForUpdateParams{ID: issue.ID, WorkspaceID: f.wsID}); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if terminal == "completed" {
					_, _, e := svc.CompleteIssueRun(ctx, task.ID, CompleteIssueRunInput{Result: []byte(`{"output":"ok"}`)})
					done <- e
				} else {
					_, _, _, e := svc.FailTaskWithRetry(ctx, task.ID, FailTaskInput{Error: "stopped"})
					done <- e
				}
			}()
			for {
				var waiting bool
				err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting)
				if err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				select {
				case e := <-done:
					t.Fatalf("terminal did not wait: %v", e)
				case <-time.After(5 * time.Millisecond):
				}
			}
			if _, err = q.CreateCodexSupplement(ctx, db.CreateCodexSupplementParams{TaskID: task.ID, Message: "steer"}); err != nil {
				t.Fatal(err)
			}
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err = <-done; err != nil {
				t.Fatal(err)
			}
			var status, supplement string
			var comments int
			err = svc.Pool.QueryRow(ctx, `SELECT t.status,s.status,(SELECT count(*) FROM issue_comment WHERE source_task_id=t.id)
			 FROM task t JOIN task_supplement s ON t.id=s.task_id WHERE t.id=$1`, task.ID).Scan(&status, &supplement, &comments)
			if err != nil || status != terminal || comments != 1 || supplement != "rejected" {
				t.Fatalf("status=%s comments=%d supplement=%s err=%v", status, comments, supplement, err)
			}
		})
	}
}
