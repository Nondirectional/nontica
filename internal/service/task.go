// Package service holds transactional business logic that does not belong in an
// HTTP handler: the claim loop and terminal-state transitions with retries.
//
// Derived from Multica (https://github.com/multica-ai/multica),
// internal/service/task.go.
package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	db "nontica/pkg/db/generated"
)

// Service wraps the query layer with multi-statement transactions.
type Service struct {
	Pool *pgxpool.Pool
	DB   *db.Queries
}

// New builds a Service from a connection pool.
func New(pool *pgxpool.Pool) *Service {
	return &Service{Pool: pool, DB: db.New(pool)}
}

// retryableFailureReasons is the whitelist for automatic retry, per design.md
// §3. Everything else is a real failure of the work, not of the environment.
var retryableFailureReasons = map[string]struct{}{
	"runtime_offline":  {},
	"runtime_recovery": {},
	"timeout":          {},
	"provider_network": {},
}

// ClaimTasksForRuntimes claims up to maxTasks queued tasks across runtimeIDs.
//
// Each runtime is claimed in its own transaction:
//  1. LockRuntimeClaimCapacity — advisory lock, serializes claims on the runtime
//     and keeps the capacity reads below honest.
//  2. CountActiveTasksByRuntime — runtime-level cap check.
//  3. ClaimNextTask — atomic claim with agent- and runtime-level cap predicates,
//     FOR UPDATE SKIP LOCKED inside.
//
// Partial success is intentional: claims returned together with an error are
// already committed. Dropping them would leave tasks in 'dispatched' that no
// daemon knows about, and the HTTP claim path has no way to recover them.
func (s *Service) ClaimTasksForRuntimes(
	ctx context.Context,
	runtimeIDs []string,
	maxTasks int,
	staleSecs float64,
) ([]db.Task, error) {
	if maxTasks <= 0 {
		return nil, nil
	}

	var claimed []db.Task
	for _, runtimeID := range runtimeIDs {
		remaining := maxTasks - len(claimed)
		if remaining <= 0 {
			break
		}
		tasks, err := s.claimForRuntime(ctx, runtimeID, remaining, staleSecs)
		claimed = append(claimed, tasks...)
		if err != nil {
			return claimed, err
		}
	}
	return claimed, nil
}

func (s *Service) claimForRuntime(
	ctx context.Context,
	runtimeID string,
	limit int,
	staleSecs float64,
) ([]db.Task, error) {
	id, err := parseUUID(runtimeID)
	if err != nil {
		return nil, err
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	q := db.New(tx)
	if lockErr := q.LockRuntimeClaimCapacity(ctx, id); lockErr != nil {
		return nil, fmt.Errorf("lock runtime claim capacity: %w", lockErr)
	}

	runtime, err := q.GetAgentRuntime(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load runtime: %w", err)
	}

	var claimed []db.Task
	for len(claimed) < limit {
		active, err := q.CountActiveTasksByRuntime(ctx, id)
		if err != nil {
			return claimed, commitPartial(ctx, tx, claimed, fmt.Errorf("count active tasks: %w", err))
		}
		if active >= int64(runtime.MaxConcurrentTasks) {
			break
		}

		task, err := q.ClaimNextTask(ctx, db.ClaimNextTaskParams{
			RuntimeID: id,
			StaleSecs: staleSecs,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			break
		}
		if err != nil {
			return claimed, commitPartial(ctx, tx, claimed, fmt.Errorf("claim next task: %w", err))
		}
		claimed = append(claimed, task)
	}

	// Issues move open → in_progress in the same transaction as the claim.
	for i := range claimed {
		if err := advanceIssueOnStart(q, ctx, claimed[i].IssueID); err != nil {
			return nil, fmt.Errorf("commit claim: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		// The claim was not committed, so returning the rows would tell the
		// daemon to run tasks the database still considers queued.
		return nil, fmt.Errorf("commit claim: %w", err)
	}
	return claimed, nil
}

// commitPartial commits claims that are already durable when a later statement
// in the same transaction fails.
func commitPartial(ctx context.Context, tx pgx.Tx, claimed []db.Task, cause error) error {
	if len(claimed) == 0 {
		return cause
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.Join(cause, fmt.Errorf("commit partial claim: %w", err))
	}
	return cause
}

// FailTaskInput is the daemon-reported failure payload.
type FailTaskInput struct {
	Error         string
	FailureReason string
	SessionID     string
	WorkDir       string
	// Result is the failed attempt's result JSONB (usage only); nil leaves the
	// column untouched.
	Result []byte
	// SessionFile is the pi session file the failed attempt actually wrote
	// (base name); recorded on the issue for the next run of the same agent.
	SessionFile string
}

// FailTaskWithRetry fails a task and, when the failure reason is retryable and
// attempts remain, enqueues a child task in the same transaction.
//
// transitioned is false when the task was already terminal: the daemon's report
// is then an idempotent replay, not an error. retry is the newly queued child,
// if one was created (the caller wakes runtimes for it).
func (s *Service) FailTaskWithRetry(
	ctx context.Context,
	id pgtype.UUID,
	in FailTaskInput,
) (task db.Task, transitioned bool, retry *db.Task, err error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return db.Task{}, false, nil, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	q := db.New(tx)
	task, err = q.FailTask(ctx, db.FailTaskParams{
		Error:         pgtype.Text{String: in.Error, Valid: in.Error != ""},
		FailureReason: in.FailureReason,
		SessionID:     in.SessionID,
		WorkDir:       in.WorkDir,
		Result:        in.Result,
		ID:            id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		current, getErr := q.GetTask(ctx, id)
		if getErr != nil {
			return db.Task{}, false, nil, getErr
		}
		return current, false, nil, nil
	}
	if err != nil {
		return db.Task{}, false, nil, err
	}

	if _, retryable := retryableFailureReasons[task.FailureReason.String]; retryable &&
		task.FailureReason.Valid && task.Attempt < task.MaxAttempts &&
		!task.CancelRequestedAt.Valid {
		child, createErr := q.CreateRetryTask(ctx, task.ID)
		if createErr != nil {
			return db.Task{}, false, nil, fmt.Errorf("create retry task: %w", createErr)
		}
		retry = &child
	}

	// The run_error comment names the retry child, so it is written after the
	// child exists and before the issue rule runs; the unique index makes a
	// second append (the handler's fallback) a no-op.
	if task.IssueID.Valid {
		hint := ""
		if retry != nil {
			hint = fmt.Sprintf("（将重试 #%d）", retry.Attempt)
		}
		if _, _, err := insertRunComment(q, ctx, task, hint); err != nil {
			return db.Task{}, false, nil, err
		}
		if in.SessionFile != "" {
			if err := setIssueSessionRef(q, ctx, task.IssueID, task.AgentID, in.SessionFile); err != nil {
				return db.Task{}, false, nil, err
			}
		}
	}

	if err := advanceIssueOnTerminal(q, ctx, task.IssueID); err != nil {
		return db.Task{}, false, nil, err
	}
	if err := rejectUnconfirmedCodexSupplements(ctx, q, task.ID, task.Provider); err != nil {
		return db.Task{}, false, nil, fmt.Errorf("reject pending codex supplements: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return db.Task{}, false, nil, fmt.Errorf("commit fail transition: %w", err)
	}
	return task, true, retry, nil
}

// RetryFailedTask enqueues a retry child for a task that a background path (the
// offline-runtime sweeper) has already failed. It applies the same
// retryable-reason whitelist and attempt budget as FailTaskWithRetry; a nil
// child means no retry is due.
//
// CreateRetryTask is a single INSERT ... SELECT, so the parent row is read and
// the child inserted atomically without an explicit transaction.
func (s *Service) RetryFailedTask(ctx context.Context, task db.Task) (*db.Task, error) {
	// Sweeper / recovery paths have already moved the parent to failed before
	// reaching here. Clear unconfirmed Codex steers before the retry whitelist
	// so a non-retryable failure still leaves no pending supplement behind.
	if err := rejectUnconfirmedCodexSupplements(ctx, s.DB, task.ID, task.Provider); err != nil {
		return nil, fmt.Errorf("reject pending codex supplements: %w", err)
	}
	if _, retryable := retryableFailureReasons[task.FailureReason.String]; !retryable ||
		!task.FailureReason.Valid || task.Attempt >= task.MaxAttempts ||
		task.CancelRequestedAt.Valid {
		return nil, nil
	}
	child, err := s.DB.CreateRetryTask(ctx, task.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The parent disappeared between the sweep and this insert.
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("create retry task: %w", err)
	}
	return &child, nil
}

func parseUUID(s string) (pgtype.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("invalid uuid %q: %w", s, err)
	}
	return pgtype.UUID{Bytes: id, Valid: true}, nil
}
