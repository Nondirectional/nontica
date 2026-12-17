package service

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

var (
	ErrStaleSession    = errors.New("stale execution session or claim")
	ErrSessionBusy     = errors.New("session has active tasks")
	ErrSessionProvider = errors.New("only Codex sessions can be restarted")
)

type RestartedSession struct {
	db.ExecutionSession
	ContextResetAt pgtype.Timestamptz
}

// RestartCodexSession serializes against task creation and first claim. An
// explicit generation prevents a stale browser from resetting a newer thread.
func (s *Service) RestartCodexSession(ctx context.Context, id pgtype.UUID, generation int64) (RestartedSession, error) {
	var updated RestartedSession
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.LockSessionConversation(ctx, id); err != nil {
			return err
		}
		if err := q.LockSessionIssue(ctx, id); err != nil {
			return err
		}
		current, err := q.LockExecutionSession(ctx, id)
		if err != nil {
			return err
		}
		if current.Provider != "codex" {
			return ErrSessionProvider
		}
		if current.Generation != generation {
			return ErrStaleSession
		}
		active, err := q.SessionHasActiveTask(ctx, id)
		if err != nil {
			return err
		}
		if active {
			return ErrSessionBusy
		}
		// A timestamped null sample supersedes stale WS/REST samples even
		// for clients that were offline at the generation change.
		if current.ConversationID.Valid {
			sample, sampleErr := q.UpdateConversationContextUsage(ctx, db.UpdateConversationContextUsageParams{ID: current.ConversationID})
			if sampleErr != nil {
				return sampleErr
			}
			updated.ContextResetAt = sample.ContextSampledAt
		} else {
			sample, sampleErr := q.UpsertIssueContextUsage(ctx, db.UpsertIssueContextUsageParams{IssueID: current.IssueID, AgentID: current.AgentID})
			if sampleErr != nil {
				return sampleErr
			}
			updated.ContextResetAt = sample.ContextSampledAt
		}
		updated.ExecutionSession, err = q.RestartCodexSession(ctx, db.RestartCodexSessionParams{ID: id, Generation: generation})
		return err
	})
	return updated, err
}

type CodexCheckpoint struct {
	TaskID, RuntimeID pgtype.UUID
	DispatchedAt      time.Time
	Generation        int64
	ThreadID, State   string
	TerminalReplay    bool
}

// CheckpointCodexThread serializes against terminal transitions. The daemon
// must have the submission intent acknowledged before writing turn/start.
// A reply lost in transit can be replayed without regressing the state.
func (s *Service) CheckpointCodexThread(ctx context.Context, c CodexCheckpoint) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		task, err := q.LockTaskForCheckpoint(ctx, c.TaskID)
		if err != nil {
			return err
		}
		if task.Provider != "codex" || !task.ExecutionSessionID.Valid || task.RuntimeID != c.RuntimeID ||
			!task.DispatchedAt.Valid || !task.DispatchedAt.Time.Equal(c.DispatchedAt) || task.SessionGeneration != c.Generation {
			return ErrStaleSession
		}
		owner, err := q.LockExecutionSession(ctx, task.ExecutionSessionID)
		// Outbox deliveries can follow recovery. A newer claim (even within
		// this generation) owns the thread now, so acknowledge old terminal
		// replays without writing their reference over it.
		terminal := task.Status == "completed" || task.Status == "failed" || task.Status == "cancelled"
		if c.TerminalReplay && terminal && (errors.Is(err, pgx.ErrNoRows) || (err == nil && owner.LastTaskID != task.ID)) {
			return nil
		}
		if err != nil {
			return err
		}
		if owner.Generation != c.Generation || owner.RuntimeID != c.RuntimeID || owner.Provider != task.Provider || owner.LastTaskID != task.ID {
			return ErrStaleSession
		}
		// An acknowledged submission authorizes turn/start, including on a
		// replay after an HTTP timeout. Never renew it after cancellation or
		// recovery. A terminal confirmation may still be replayed harmlessly.
		if (c.State == "submitted" || c.State == "candidate") && (task.Status != "running" || task.CancelRequestedAt.Valid) {
			return ErrStaleSession
		}
		same := owner.ThreadID.Valid && owner.ThreadID.String == c.ThreadID
		if same && owner.ThreadState == c.State && (c.State != "submitted" || task.CodexSubmitted) {
			return nil
		}
		if task.Status != "running" {
			if !c.TerminalReplay || !terminal {
				return ErrStaleSession
			}
			// Recovery may have won the race before the daemon reconnected.
			// Other terminal transitions already handled their checkpoint.
			if task.Status != "failed" || (task.FailureReason.String != "runtime_recovery" && task.FailureReason.String != "runtime_offline") {
				return nil
			}
		}
		// Only a never-submitted candidate may be replaced automatically.
		allowed := false
		switch c.State {
		case "candidate":
			allowed = owner.ThreadState == "fresh" || owner.ThreadState == "candidate"
		case "submitted":
			allowed = same && !task.CodexSubmitted && (owner.ThreadState == "candidate" || owner.ThreadState == "confirmed")
		case "confirmed", "lost":
			allowed = same && (owner.ThreadState == "submitted" || owner.ThreadState == "confirmed")
		}
		if !allowed {
			return ErrStaleSession
		}
		if c.State == "submitted" {
			if err = q.MarkCodexSubmitted(ctx, task.ID); err != nil {
				return err
			}
		}
		_, err = q.CheckpointCodexSession(ctx, db.CheckpointCodexSessionParams{
			ID: owner.ID, Generation: c.Generation, RuntimeID: c.RuntimeID, ThreadID: pgtype.Text{String: c.ThreadID, Valid: true}, ThreadState: c.State,
		})
		return err
	})
}
