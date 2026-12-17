// Run comments (12-03-issue-as-thread): the timeline projection of terminal
// task rows. Every path that moves an issue run to a terminal state appends
// one comment per task: completed → run_result, failed → run_error,
// cancelled → run_cancelled. The unique index on (source_task_id) for those
// three types makes the append idempotent: a replayed terminal report or a
// second caller finds the row already there and inserts nothing.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// Comment author / type / dispatch vocabularies (migration 015 CHECKs).
const (
	CommentAuthorMember = "member"
	CommentAuthorAgent  = "agent"
	CommentAuthorSystem = "system"

	CommentTypeComment      = "comment"
	CommentTypeStatusChange = "status_change"
	CommentTypeRunResult    = "run_result"
	CommentTypeRunError     = "run_error"
	CommentTypeRunCancelled = "run_cancelled"

	CommentDispatchNone      = "none"
	CommentDispatchQueued    = "queued"
	CommentDispatchSteered   = "steered"
	CommentDispatchCoalesced = "coalesced"
)

// ErrTaskNotFound is returned by the transactional run helpers when the task
// row does not exist at all (as opposed to existing but being terminal).
var ErrTaskNotFound = errors.New("task not found")

// isUniqueViolation reports whether err is a PostgreSQL unique-violation
// (the unique index issue_comment_one_result_per_task raises 23505).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "23505"
}

// runCommentKind maps a terminal task status to its comment type.
func runCommentKind(status string) (string, bool) {
	switch status {
	case "completed":
		return CommentTypeRunResult, true
	case "failed":
		return CommentTypeRunError, true
	case "cancelled":
		return CommentTypeRunCancelled, true
	}
	return "", false
}

// runCommentBody builds the comment body for a terminal run.
//
//	completed:  the task's result.output, or a placeholder when the run
//	            produced no text (an agent that only called tools).
//	failed:     "错误: <error>\n原因: <failure_reason>" plus an optional retry
//	            hint.
//	cancelled:  "（run 已取消）" plus any partial output the daemon reported.
func runCommentBody(task db.Task, retryHint string) string {
	kind, _ := runCommentKind(task.Status)
	switch kind {
	case CommentTypeRunResult:
		if output := taskResultOutput(task.Result); output != "" {
			return output
		}
		return "（run " + shortID(task.ID) + " 完成，无文本输出）"
	case CommentTypeRunError:
		body := "错误: " + orDefault(task.Error, "未知错误") + "\n原因: " + orDefault(task.FailureReason, "未知")
		if retryHint != "" {
			body += "\n" + retryHint
		}
		return body
	case CommentTypeRunCancelled:
		body := "（run 已取消）"
		if output := taskResultOutput(task.Result); output != "" {
			body += "\n\n已产出：\n" + output
		}
		return body
	}
	return ""
}

// taskResultOutput extracts result.output from the task's result JSON.
func taskResultOutput(result []byte) string {
	if len(result) == 0 {
		return ""
	}
	var parsed struct {
		Output string `json:"output"`
	}
	if err := json.Unmarshal(result, &parsed); err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Output)
}

// orDefault returns trimmed s, or fallback when s is empty.
func orDefault(s pgtype.Text, fallback string) string {
	v := strings.TrimSpace(s.String)
	if v == "" {
		return fallback
	}
	return v
}

// uuidString renders a UUID as the canonical 36-char form, "" when invalid.
func uuidString(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}

// shortID renders the first 8 hex chars of a UUID for human-facing text.
func shortID(id pgtype.UUID) string {
	s := uuidString(id)
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// insertRunComment appends the terminal comment for task inside the caller's
// transaction. It returns the inserted row and whether a row was inserted;
// a duplicate (replay, second caller) returns (zero, false, nil).
func insertRunComment(q *db.Queries, ctx context.Context, task db.Task, retryHint string) (db.IssueComment, bool, error) {
	kind, ok := runCommentKind(task.Status)
	if !ok || !task.IssueID.Valid {
		return db.IssueComment{}, false, nil
	}
	comment, err := q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
		IssueID:      task.IssueID,
		AuthorType:   commentAuthor(kind),
		Type:         kind,
		Body:         runCommentBody(task, retryHint),
		AgentID:      task.AgentID,
		SourceTaskID: task.ID,
		ParentID:     task.TriggerCommentID,
		Dispatch:     CommentDispatchNone,
	})
	if isUniqueViolation(err) {
		return db.IssueComment{}, false, nil
	}
	if err != nil {
		return db.IssueComment{}, false, fmt.Errorf("insert run comment: %w", err)
	}
	return comment, true, nil
}

// commentAuthor picks the timeline author for a run comment.
func commentAuthor(kind string) string {
	if kind == CommentTypeRunResult {
		return CommentAuthorAgent
	}
	return CommentAuthorSystem
}

// CompleteIssueRun is the transactional completion of an issue run: the task
// CAS to completed, the run_result comment, the session_ref entry and the
// issue terminal rule, all in one commit. Non-issue tasks (conversation turns
// and plain tasks) take the plain CompleteTask path; callers pass them here
// too and the comment / session_ref parts are skipped.
//
// A replay (task already terminal) returns the current row with
// transitioned=false and no error, so the daemon API answers 200 idempotently.
func (s *Service) CompleteIssueRun(ctx context.Context, taskID pgtype.UUID, req CompleteIssueRunInput) (db.Task, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return db.Task{}, false, fmt.Errorf("begin complete issue run transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	q := db.New(tx)
	if err = q.LockTaskIssue(ctx, taskID); err != nil {
		return db.Task{}, false, fmt.Errorf("lock issue for completion: %w", err)
	}
	task, err := q.CompleteTask(ctx, db.CompleteTaskParams{
		ID:        taskID,
		Result:    req.Result,
		SessionID: req.SessionID,
		WorkDir:   req.WorkDir,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		current, getErr := q.GetTask(ctx, taskID)
		if errors.Is(getErr, pgx.ErrNoRows) {
			return db.Task{}, false, ErrTaskNotFound
		}
		if getErr != nil {
			return db.Task{}, false, fmt.Errorf("load task after complete miss: %w", getErr)
		}
		return current, false, nil
	}
	if err != nil {
		return db.Task{}, false, fmt.Errorf("complete task: %w", err)
	}
	if task.IssueID.Valid {
		if _, _, err := insertRunComment(q, ctx, task, ""); err != nil {
			return db.Task{}, false, err
		}
		if task.Provider == "pi" && req.SessionFile != "" {
			if err := setIssueSessionRef(q, ctx, task.IssueID, task.AgentID, req.SessionFile); err != nil {
				return db.Task{}, false, err
			}
		}
	}
	if err := advanceIssueOnTerminal(q, ctx, task.IssueID); err != nil {
		return db.Task{}, false, err
	}
	if err := rejectUnconfirmedCodexSupplements(ctx, q, task.ID, task.Provider); err != nil {
		return db.Task{}, false, fmt.Errorf("reject pending codex supplements: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return db.Task{}, false, fmt.Errorf("commit complete issue run transaction: %w", err)
	}
	return task, true, nil
}

// CompleteIssueRunInput is what the handler passes to CompleteIssueRun.
type CompleteIssueRunInput struct {
	Result      []byte
	SessionID   string
	SessionFile string
	WorkDir     string
}

// setIssueSessionRef records the session file an agent used on an issue.
// SessionFileName is the only shape the server stores in issue.session_ref:
// the base name of a pi session file. The daemon already sends filepath.Base;
// this is the single trust boundary so an older daemon cannot slip a path
// segment into the map the next claim hands back to sessionPathFor.
func SessionFileName(raw string) (string, bool) {
	name := filepath.Base(strings.TrimSpace(raw))
	if name == "" || name == "." || name == ".." {
		return "", false
	}
	return name, true
}

func setIssueSessionRef(q *db.Queries, ctx context.Context, issueID, agentID pgtype.UUID, filename string) error {
	name, ok := SessionFileName(filename)
	if !ok {
		return nil
	}
	rows, err := q.SetIssueSessionRef(ctx, db.SetIssueSessionRefParams{
		IssueID:  issueID,
		AgentID:  uuidString(agentID),
		Filename: name,
	})
	if err != nil {
		return fmt.Errorf("set issue session ref: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("set issue session ref: issue not found")
	}
	return nil
}

// rejectUnconfirmedCodexSupplements clears supplements that were claimed but
// never acknowledged once a run reaches a terminal state. Codex keeps a
// claimed steer at status='pending' until the daemon acks it; the row is still
// pending when the run completes or fails, so the terminal path must reject
// it. Pi claims go straight to delivered and are untouched here.
func rejectUnconfirmedCodexSupplements(ctx context.Context, q *db.Queries, taskID pgtype.UUID, provider string) error {
	if provider != "codex" {
		return nil
	}
	_, err := q.RejectPendingSupplementsForTask(ctx, taskID)
	return err
}

// AppendRunComment is the out-of-transaction form of insertRunComment for
// terminal paths that are a single statement (cancel-ack, queued cancel,
// sweeper, orphan recovery). It returns the inserted row and whether a row
// was inserted; a duplicate (the complete / fail path already wrote it, or a
// replayed report) returns (zero, false, nil).
func AppendRunComment(ctx context.Context, q *db.Queries, task db.Task, retryHint string) (db.IssueComment, bool, error) {
	return insertRunComment(q, ctx, task, retryHint)
}

// SetIssueSessionRefFor records the session file of one agent on an issue
// outside a transaction (the cancel-ack path).
func SetIssueSessionRefFor(ctx context.Context, q *db.Queries, issueID, agentID pgtype.UUID, filename string) error {
	return setIssueSessionRef(q, ctx, issueID, agentID, filename)
}
