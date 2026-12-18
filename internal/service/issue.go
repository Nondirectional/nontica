// Issue status machine (11-28-issue-layer, 12-03-issue-as-thread).
//
// An issue's status is derived from its runs, never set by the run endpoint
// directly. The system transitions are:
//
//	open|in_review → in_progress  a run under the issue is claimed (dispatched)
//	in_progress → in_review       every run is terminal and the latest terminal
//	                                run completed
//	in_progress → open            every run is terminal and the latest terminal
//	                                run failed or was cancelled (R5.2: the
//	                                human decides whether to run again)
//
// in_review → done, in_review → open, done → open and in_progress → open
// (re-queue with no active run, since 12-02-idle-auto-run) are human
// transitions (PATCH /api/issues/{id}); open|in_progress|in_review →
// cancelled and cancelled → open (reopen, since 12-04) join them — the
// cancel targets refuse 409 while the issue has an active run (the human
// cancels the runs first). Any other named transition is rejected (409).
//
// Every system transition that lands also appends a status_change comment to
// the issue timeline, in the same transaction as the status UPDATE.
//
// The advance functions take a *db.Queries bound to the caller's transaction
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

// Issue statuses, in lifecycle order; cancelled (12-04) is the
// human-cancelled terminal outside the linear lifecycle.
const (
	IssueStatusOpen       = "open"
	IssueStatusInProgress = "in_progress"
	IssueStatusInReview   = "in_review"
	IssueStatusDone       = "done"
	IssueStatusCancelled  = "cancelled"
)

// humanIssueTransitions is the whitelist for PATCH status changes.
var humanIssueTransitions = map[string]map[string]bool{
	IssueStatusInReview:   {IssueStatusDone: true, IssueStatusOpen: true, IssueStatusCancelled: true},
	IssueStatusDone:       {IssueStatusOpen: true},
	IssueStatusInProgress: {IssueStatusOpen: true, IssueStatusCancelled: true},
	IssueStatusOpen:       {IssueStatusCancelled: true},
	IssueStatusCancelled:  {IssueStatusOpen: true},
}

// ErrInvalidIssueTransition rejects a status change the human API may not make.
var ErrInvalidIssueTransition = errors.New("issue status transition is not allowed")

// CanTransitionIssue reports whether the human API may move an issue from
// one status to another.
func CanTransitionIssue(from, to string) bool {
	return humanIssueTransitions[from] != nil && humanIssueTransitions[from][to]
}

// advanceIssueOnStart moves an issue from open (or in_review, where a
// follow-up comment puts it back to work) to in_progress when a run under it
// is claimed. It must be called inside the claim transaction. The CAS makes
// the transition a no-op when the issue already moved on.
func advanceIssueOnStart(q *db.Queries, ctx context.Context, issueID pgtype.UUID) error {
	if !issueID.Valid {
		return nil
	}
	for _, from := range []string{IssueStatusOpen, IssueStatusInReview} {
		moved, err := transitionIssueStatus(q, ctx, issueID, from, IssueStatusInProgress)
		if err != nil {
			return err
		}
		if moved {
			return nil
		}
	}
	return nil
}

// advanceIssueOnTerminal applies the terminal rule to the issue a finished run
// belongs to: with no active run left, the latest terminal run decides between
// in_review (completed), open (failed / cancelled while in_progress) and
// staying put. in_review and done never revert on a failed run. It must be
// called inside the transaction that moved the task to its terminal state.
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
	switch latest {
	case "completed":
		if _, err := transitionIssueStatus(q, ctx, issueID, IssueStatusInProgress, IssueStatusInReview); err != nil {
			return err
		}
	case "failed", "cancelled":
		if _, err := transitionIssueStatus(q, ctx, issueID, IssueStatusInProgress, IssueStatusOpen); err != nil {
			return err
		}
	}
	return nil
}

// transitionIssueStatus is the compare-and-set every system transition goes
// through: UPDATE … WHERE status = from, then a status_change comment when a
// row moved. The returned bool reports whether the issue changed.
// TransitionIssueStatus is the exported form of transitionIssueStatus for
// handlers that already hold the tx-bound queries (the idle auto-run enqueue).
func TransitionIssueStatus(q *db.Queries, ctx context.Context, issueID pgtype.UUID, from, to string) (bool, error) {
	return transitionIssueStatus(q, ctx, issueID, from, to)
}

func transitionIssueStatus(q *db.Queries, ctx context.Context, issueID pgtype.UUID, from, to string) (bool, error) {
	rows, err := q.UpdateIssueStatusIfCurrent(ctx, db.UpdateIssueStatusIfCurrentParams{
		NewStatus:     to,
		ID:            issueID,
		CurrentStatus: from,
	})
	if err != nil {
		return false, fmt.Errorf("advance issue %s → %s: %w", from, to, err)
	}
	if rows == 0 {
		return false, nil
	}
	if _, err := q.InsertIssueStatusChange(ctx, db.InsertIssueStatusChangeParams{
		IssueID: issueID,
		Body:    from + " → " + to,
	}); err != nil {
		return false, fmt.Errorf("insert status change comment: %w", err)
	}
	return true, nil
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
	if err := pauseExhaustedAutoRun(ctx, q, task); err != nil {
		return err
	}
	if err := advanceIssueOnTerminal(q, ctx, task.IssueID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// AdvanceIssueForTx runs the terminal rule inside a caller-owned transaction.
// Callers that already moved the task row in tx use this instead of
// AdvanceIssueForTask so the issue UPDATE and the task UPDATE commit together.
func AdvanceIssueForTx(q *db.Queries, ctx context.Context, issueID pgtype.UUID) error {
	return advanceIssueOnTerminal(q, ctx, issueID)
}

// A terminal automatic Codex failure reopens the Issue for the operator.
// Remove its opt-in so a later tick cannot silently reset the attempt count,
// resubmit an uncertain turn, or undo cancellation.
func pauseExhaustedAutoRun(ctx context.Context, q *db.Queries, t db.Task) error {
	if t.IssueID.Valid && t.Provider == "codex" && t.Source == "auto" && (t.Status == "failed" || t.Status == "cancelled") {
		return q.PauseExhaustedAutoRun(ctx, t.ID)
	}
	return nil
}
