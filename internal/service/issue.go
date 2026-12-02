// Issue status machine (11-28-issue-layer).
//
// An issue's status is derived from its runs, never set by the run endpoint
// directly. The system transitions are:
//
//	open → in_progress       a run under the issue is claimed (dispatched)
//	in_progress → in_review  every run is terminal and the latest terminal run
//	                         completed
//	in_progress → (stays)    the latest terminal run failed or was cancelled:
//	                         the human decides whether to run again or edit
//
// in_review → done, in_review → open, done → open and in_progress → open
// (re-queue with no active run, since 12-02-idle-auto-run) are human
// transitions (PATCH /api/issues/{id}); any other named transition is
// rejected (409).
//
// The two advance functions take a *db.Queries bound to the caller's transaction
// so the issue row changes atomically with the task row that caused it.
package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// Issue statuses, in lifecycle order.
const (
	IssueStatusOpen       = "open"
	IssueStatusInProgress = "in_progress"
	IssueStatusInReview   = "in_review"
	IssueStatusDone       = "done"
)

// humanIssueTransitions is the whitelist for PATCH status changes.
var humanIssueTransitions = map[string]map[string]bool{
	IssueStatusInReview:   {IssueStatusDone: true, IssueStatusOpen: true},
	IssueStatusDone:       {IssueStatusOpen: true},
	IssueStatusInProgress: {IssueStatusOpen: true},
}

// ErrInvalidIssueTransition rejects a status change the human API may not make.
var ErrInvalidIssueTransition = errors.New("issue status transition is not allowed")

// CanTransitionIssue reports whether the human API may move an issue from
// one status to another.
func CanTransitionIssue(from, to string) bool {
	return humanIssueTransitions[from] != nil && humanIssueTransitions[from][to]
}

// advanceIssueOnStart moves an issue from open to in_progress when a run under
// it is claimed. It must be called inside the claim transaction.
func advanceIssueOnStart(q *db.Queries, ctx context.Context, issueID pgtype.UUID) error {
	if !issueID.Valid {
		return nil
	}
	if _, err := q.UpdateIssueStatusIfCurrent(ctx, db.UpdateIssueStatusIfCurrentParams{
		NewStatus:     IssueStatusInProgress,
		ID:            issueID,
		CurrentStatus: IssueStatusOpen,
	}); err != nil {
		return fmt.Errorf("advance issue on start: %w", err)
	}
	return nil
}

// advanceIssueOnTerminal applies the terminal rule to the issue a finished run
// belongs to: with no active run left, the latest terminal run decides between
// in_review (completed) and staying put (failed / cancelled). It must be called
// inside the transaction that moved the task to its terminal state.
func advanceIssueOnTerminal(q *db.Queries, ctx context.Context, issueID pgtype.UUID) error {
	if !issueID.Valid {
		return nil
	}
	active, err := q.CountActiveRuns(ctx, issueID)
	if err != nil {
		return fmt.Errorf("count active runs: %w", err)
	}
	if active > 0 {
		return nil
	}
	latest, err := q.LatestTerminalRun(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("latest terminal run: %w", err)
	}
	if latest != "completed" {
		return nil
	}
	if _, err := q.UpdateIssueStatusIfCurrent(ctx, db.UpdateIssueStatusIfCurrentParams{
		NewStatus:     IssueStatusInReview,
		ID:            issueID,
		CurrentStatus: IssueStatusInProgress,
	}); err != nil {
		return fmt.Errorf("advance issue on terminal: %w", err)
	}
	return nil
}

// AdvanceIssueForTask is the out-of-transaction entry point for task
// transitions that are single statements (complete, cancel, orphan recovery,
// the sweeper). It opens its own transaction so the issue UPDATE is still
// atomic with respect to concurrent runs finishing under the same issue.
func (s *Service) AdvanceIssueForTask(ctx context.Context, task db.Task) error {
	if !task.IssueID.Valid {
		return nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin issue advance transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	q := db.New(tx)
	if err := advanceIssueOnTerminal(q, ctx, task.IssueID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
