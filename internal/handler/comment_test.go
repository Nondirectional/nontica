package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// claimPendingSupplements drains the daemon's supplement poll for a run.
func claimPendingSupplements(t *testing.T, router http.Handler, taskID string) []protocol.Supplement {
	t.Helper()
	rec := postJSON(t, router, "/api/daemon/tasks/"+taskID+"/supplements/claim", "")
	requireStatus(t, rec, http.StatusOK)
	return decodeBody[protocol.SupplementsResponse](t, rec).Supplements
}

// commentOn posts one member comment and returns the decoded response.
func commentOn(t *testing.T, router http.Handler, env testEnv, issueID pgtype.UUID, body string) commentResponse {
	t.Helper()
	rec := postJSON(t, router, issueCommentPath(env, issueID), fmt.Sprintf(`{"body":%q}`, body))
	requireStatus(t, rec, http.StatusCreated)
	return decodeBody[commentResponse](t, rec)
}

// TestCommentDispatchSteersRunningRun pins AC2: a comment that arrives while
// the same agent's run is running becomes a supplement the daemon's poll
// reads; no second run is queued.
func TestCommentDispatchSteersRunningRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "steer")

	first := commentOn(t, router, env, issue.ID, "start")
	if first.Dispatch != "queued" {
		t.Fatalf("first dispatch = %q", first.Dispatch)
	}
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, first.Run.ID)

	second := commentOn(t, router, env, issue.ID, "and also handle the edge case")
	if second.Dispatch != "steered" {
		t.Fatalf("second dispatch = %q, want steered", second.Dispatch)
	}
	if second.Run == nil || second.Run.ID != first.Run.ID {
		t.Fatalf("steered comment must point at the running run, got %+v", second.Run)
	}
	if second.TriggerTaskID == nil || *second.TriggerTaskID != first.Run.ID {
		t.Fatalf("steered comment trigger_task_id = %v", second.TriggerTaskID)
	}
	supplements := claimPendingSupplements(t, router, first.Run.ID)
	if len(supplements) != 1 || supplements[0].Message != "and also handle the edge case" {
		t.Fatalf("supplements = %+v", supplements)
	}
	runs, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs after steer = %d, want 1", len(runs))
	}
	notifier.mu.Lock()
	hints := len(notifier.supplementHints)
	notifier.mu.Unlock()
	if hints == 0 {
		t.Fatalf("steering must wake the daemon (NotifyTaskSupplement)")
	}
}

// TestCommentDispatchDispatchedRunStartsNewRun pins the 12-03 review rule:
// while the claimed run is still `dispatched` (pi not up, no supplement poll
// yet) a comment does not coalesce and does not steer — it queues a new run
// that the (issue, agent) serialisation holds back until the first one ends.
func TestCommentDispatchDispatchedRunStartsNewRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "dispatched")

	first := commentOn(t, router, env, issue.ID, "start")
	claimOne(t, router, daemonID, env.RuntimeID) // dispatched, not started

	second := commentOn(t, router, env, issue.ID, "follow-up")
	if second.Dispatch != "queued" || second.Run == nil || second.Run.ID == first.Run.ID {
		t.Fatalf("second dispatch = %q run=%v, want a NEW queued run", second.Dispatch, second.Run)
	}
	// The serialisation guard: the next claim on the same runtime must not
	// hand out the second run while the first is dispatched.
	next := claimOne(t, router, daemonID, env.RuntimeID)
	for _, task := range next.Tasks {
		if task.ID == second.Run.ID {
			t.Fatalf("claim handed out the sibling run while another run of the same (issue, agent) is active")
		}
	}
	supplements := claimPendingSupplements(t, router, first.Run.ID)
	if len(supplements) != 0 {
		t.Fatalf("a dispatched run must receive no steer, got %+v", supplements)
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInProgress {
		t.Fatalf("issue status = %q, want in_progress", got)
	}
}

// TestCommentDispatchCoalescesQueuedRun pins AC1 end to end: two comments for
// the same agent while the first run is still queued produce ONE run whose
// prompt carries both bodies in the design §2.2 merge format, the second
// comment's dispatch is "coalesced" and both comments point at that run; the
// third comment, after a different agent's run is the only queued one, starts
// a new run for its own agent.
func TestCommentDispatchCoalescesQueuedRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	issue := seedIssueFor(t, q, env, env.Agent.ID, "coalesce")
	other, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID:        env.WS.ID,
		Name:               "other-agent",
		Provider:           "pi",
		RuntimeID:          env.RuntimeID,
		MaxConcurrentTasks: 4,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}

	first := commentOn(t, router, env, issue.ID, "first")
	if first.Dispatch != "queued" || first.Run == nil {
		t.Fatalf("first dispatch = %q, want queued with a run", first.Dispatch)
	}
	second := commentOn(t, router, env, issue.ID, "second")
	if second.Dispatch != "coalesced" || second.Run == nil || second.Run.ID != first.Run.ID {
		t.Fatalf("second dispatch = %q run = %v, want coalesced into %s", second.Dispatch, second.Run, first.Run.ID)
	}
	runs, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs under issue = %d, want 1", len(runs))
	}
	if prompt := runs[0].Prompt; !strings.HasPrefix(prompt, "first\n\n---\n[追加评论 ") || !strings.HasSuffix(prompt, "]\nsecond") {
		t.Fatalf("coalesced prompt = %q", prompt)
	}
	if len(runs[0].CoalescedCommentIds) != 1 || uuidString(runs[0].CoalescedCommentIds[0]) != second.ID {
		t.Fatalf("coalesced_comment_ids = %v", runs[0].CoalescedCommentIds)
	}
	if uuidString(runs[0].TriggerCommentID) != first.ID {
		t.Fatalf("trigger_comment_id = %v, want the first comment", runs[0].TriggerCommentID)
	}
	// Timeline: both member comments point at the same run.
	comments := listIssueComments(t, router, env, issue.ID)
	if len(comments) != 2 {
		t.Fatalf("comments = %d, want 2", len(comments))
	}
	for _, c := range comments {
		if c.TriggerTaskID == nil || *c.TriggerTaskID != first.Run.ID {
			t.Fatalf("comment %s trigger_task_id = %v, want %s", c.ID, c.TriggerTaskID, first.Run.ID)
		}
	}
	// A different agent's comment is never folded into this run.
	rec := postJSON(t, router, issueCommentPath(env, issue.ID), fmt.Sprintf(`{"body":"other","agent_id":%q}`, uuidString(other.ID)))
	requireStatus(t, rec, http.StatusCreated)
	third := decodeBody[commentResponse](t, rec)
	if third.Dispatch != "queued" || third.Run == nil || third.Run.ID == first.Run.ID || third.Run.AgentID != uuidString(other.ID) {
		t.Fatalf("other-agent dispatch = %q run = %v", third.Dispatch, third.Run)
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
		t.Fatalf("issue status = %q, want open while runs are queued", got)
	}
}

// TestCommentNoteAndNotifyFalse pins R2.3: a `/note` prefix or notify=false
// keeps the comment on the timeline with dispatch=none and queues nothing.
func TestCommentNoteAndNotifyFalse(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "notes")

	rec := postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"/note just a remark"}`)
	requireStatus(t, rec, http.StatusCreated)
	noted := decodeBody[commentResponse](t, rec)
	if noted.Dispatch != "none" || noted.Run != nil {
		t.Fatalf("/note dispatch = %q run=%v", noted.Dispatch, noted.Run)
	}
	if noted.Body != "just a remark" {
		t.Fatalf("/note body = %q, want the prefix stripped", noted.Body)
	}
	if noted.AuthorType != "member" || noted.Type != "comment" {
		t.Fatalf("/note author/type = %s/%s", noted.AuthorType, noted.Type)
	}

	rec = postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"silent","notify":false}`)
	requireStatus(t, rec, http.StatusCreated)
	silent := decodeBody[commentResponse](t, rec)
	if silent.Dispatch != "none" || silent.Run != nil {
		t.Fatalf("notify=false dispatch = %q", silent.Dispatch)
	}
	// `/noteful` is an ordinary word, not the prefix.
	rec = postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"/noteful"}`)
	requireStatus(t, rec, http.StatusCreated)
	if got := decodeBody[commentResponse](t, rec).Dispatch; got != "queued" {
		t.Fatalf("/noteful dispatch = %q, want queued", got)
	}

	runs, err := q.ListTasksByIssue(context.Background(), issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want exactly the /noteful one", len(runs))
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
		t.Fatalf("a queued run must not advance the issue, got %q", got)
	}
}

// TestCommentDifferentAgentsRunInParallel pins AC3's second half: a second
// agent's comment on the same issue queues its own run and both are claimed
// together, while the same agent's runs stay serial (R2.4).
func TestCommentDifferentAgentsRunInParallel(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	other, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID:        env.WS.ID,
		Name:               "other-agent",
		Provider:           "pi",
		RuntimeID:          env.RuntimeID,
		MaxConcurrentTasks: 4,
	})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	issue := seedIssueFor(t, q, env, env.Agent.ID, "parallel")

	a := commentOn(t, router, env, issue.ID, "for the default agent")
	if a.Dispatch != "queued" {
		t.Fatalf("default-agent comment dispatch = %q", a.Dispatch)
	}
	// Address the second comment explicitly to the other agent.
	rec := postJSON(t, router, issueCommentPath(env, issue.ID),
		fmt.Sprintf(`{"body":"for the other agent","agent_id":%q}`, uuidString(other.ID)))
	requireStatus(t, rec, http.StatusCreated)
	other2 := decodeBody[commentResponse](t, rec)
	if other2.Dispatch != "queued" || other2.Run == nil || other2.Run.AgentID != uuidString(other.ID) {
		t.Fatalf("other-agent comment = %+v", other2)
	}

	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	ids := map[string]bool{}
	for _, task := range claimed.Tasks {
		ids[task.ID] = true
	}
	if !ids[other2.Run.ID] {
		t.Fatalf("the other agent's run was not claimable in parallel: %+v", claimed.Tasks)
	}
}

// TestCommentForeignAgentRejected pins the 400 on an agent that belongs to
// another workspace; the comment is not created.
func TestCommentForeignAgentRejected(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "foreign")

	rec := postJSON(t, router, issueCommentPath(env, issue.ID),
		fmt.Sprintf(`{"body":"hi","agent_id":%q}`, uuid.NewString()))
	requireStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"hi","parent_id":"nope"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	rec = postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"   "}`)
	requireStatus(t, rec, http.StatusBadRequest)

	comments := listIssueComments(t, router, env, issue.ID)
	if len(comments) != 0 {
		t.Fatalf("rejected comments must not land, got %+v", comments)
	}
}

// TestCommentSessionRefHandedToClaim pins R2.5 / AC5's server half: a run
// that completes with a session_file stores it on the issue keyed by agent,
// and the next claim for the same (issue, agent) carries issue_session_path.
func TestCommentSessionRefHandedToClaim(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "session")

	first := commentOn(t, router, env, issue.ID, "remember me")
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, first.Run.ID)
	rec := postJSON(t, router, "/api/daemon/tasks/"+first.Run.ID+"/complete",
		`{"output":"done","session_file":"/home/u/.nontica/pi-sessions/issue-x.jsonl"}`)
	requireStatus(t, rec, http.StatusOK)

	ref, err := q.GetIssueSessionRef(ctx, issue.ID)
	if err != nil {
		t.Fatalf("session ref: %v", err)
	}
	if got := sessionRefLookup(ref, uuidString(env.Agent.ID)); got != "issue-x.jsonl" {
		t.Fatalf("session_ref[%s] = %q, want issue-x.jsonl (base name only)", uuidString(env.Agent.ID), got)
	}

	second := commentOn(t, router, env, issue.ID, "again")
	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	var found *protocol.ClaimedTask
	for i := range claimed.Tasks {
		if claimed.Tasks[i].ID == second.Run.ID {
			found = &claimed.Tasks[i]
		}
	}
	if found == nil {
		t.Fatalf("second run not claimed: %+v", claimed.Tasks)
	}
	if found.IssueSessionPath != "issue-x.jsonl" {
		t.Fatalf("claimed issue_session_path = %q", found.IssueSessionPath)
	}
	if found.IssueID != uuidString(issue.ID) {
		t.Fatalf("claimed issue_id = %q", found.IssueID)
	}
}

// TestCommentRetryChildrenEachGetTerminalComment pins R4.2: a retryable
// failure writes a run_error comment for the parent ("将重试 #2") and the
// retry child, when it completes, writes its own run_result comment; both
// hang off the same triggering member comment.
func TestCommentRetryChildrenEachGetTerminalComment(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "retry")

	trigger := commentOn(t, router, env, issue.ID, "try hard")
	parent := trigger.Run
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, parent.ID)
	rec := postJSON(t, router, "/api/daemon/tasks/"+parent.ID+"/fail",
		`{"error":"socket closed","failure_reason":"timeout","session_id":"s","work_dir":"/tmp","session_file":"p.jsonl"}`)
	requireStatus(t, rec, http.StatusOK)

	runs, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs after retryable failure = %d, want parent + child", len(runs))
	}
	var child db.Task
	for _, r := range runs {
		if uuidString(r.ID) != parent.ID {
			child = r
		}
	}
	if child.Attempt != 2 || !child.TriggerCommentID.Valid || uuidString(child.TriggerCommentID) != trigger.ID {
		t.Fatalf("retry child = attempt %d trigger %v", child.Attempt, child.TriggerCommentID)
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInProgress {
		t.Fatalf("issue with a queued retry child = %q, want in_progress", got)
	}

	// Child runs to completion.
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, uuidString(child.ID))
	rec = postJSON(t, router, "/api/daemon/tasks/"+uuidString(child.ID)+"/complete",
		`{"output":"child done","session_file":"c.jsonl"}`)
	requireStatus(t, rec, http.StatusOK)
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInReview {
		t.Fatalf("issue after child completed = %q, want in_review", got)
	}

	comments := listIssueComments(t, router, env, issue.ID)
	bySource := map[string]commentResponse{}
	for _, c := range comments {
		if c.SourceTaskID != nil {
			bySource[*c.SourceTaskID] = c
		}
	}
	parentComment, ok := bySource[parent.ID]
	if !ok || parentComment.Type != service.CommentTypeRunError || parentComment.AuthorType != service.CommentAuthorSystem {
		t.Fatalf("parent terminal comment = %+v", parentComment)
	}
	if !strings.Contains(parentComment.Body, "socket closed") || !strings.Contains(parentComment.Body, "将重试 #2") {
		t.Fatalf("parent run_error body = %q", parentComment.Body)
	}
	childComment, ok := bySource[uuidString(child.ID)]
	if !ok || childComment.Type != service.CommentTypeRunResult || childComment.AuthorType != service.CommentAuthorAgent || childComment.Body != "child done" {
		t.Fatalf("child terminal comment = %+v", childComment)
	}
	for _, c := range []commentResponse{parentComment, childComment} {
		if c.ParentID == nil || *c.ParentID != trigger.ID {
			t.Fatalf("terminal comment %s must hang off the trigger comment, parent=%v", c.ID, c.ParentID)
		}
	}
}

// TestCommentOnInReviewIssueRestarts pins design §2.3: once a run completed
// the issue sits in in_review; a new comment queues a run and the claim
// moves the issue back to in_progress (a status_change comment records it).
func TestCommentOnInReviewIssueRestarts(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "review")

	runIssueTask(t, env, q, router, issue.ID, env.RuntimeID, daemonID, "completed")
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInReview {
		t.Fatalf("after completion = %q, want in_review", got)
	}
	second := commentOn(t, router, env, issue.ID, "one more thing")
	if second.Dispatch != "queued" {
		t.Fatalf("dispatch on in_review issue = %q", second.Dispatch)
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInReview {
		t.Fatalf("queued run must not move in_review, got %q", got)
	}
	claimOne(t, router, daemonID, env.RuntimeID)
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInProgress {
		t.Fatalf("claim on in_review = %q, want in_progress", got)
	}
	var sawRestart bool
	for _, c := range listIssueComments(t, router, env, issue.ID) {
		if c.Type == service.CommentTypeStatusChange && strings.Contains(c.Body, "in_review → in_progress") {
			sawRestart = true
		}
	}
	if !sawRestart {
		t.Fatalf("no status_change comment for in_review → in_progress")
	}
}

// TestCommentDuringQueuedAutoRunStartsNewRun pins R2.1.1: a comment posted
// while an unattended auto run is queued never folds into it.
func TestCommentDuringQueuedAutoRunStartsNewRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedAutoRunEnv(t, q, 2)
	ctx := context.Background()
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "unattended")

	autoTask, err := h.EnqueueAutoRun(ctx, env.WS, issue)
	if err != nil {
		t.Fatalf("enqueue auto run: %v", err)
	}
	comment := commentOn(t, router, env, issue.ID, "actually, wait")
	if comment.Dispatch != "queued" || comment.Run == nil || comment.Run.ID == uuidString(autoTask.ID) {
		t.Fatalf("comment during auto run = %q run=%v, want a separate queued run", comment.Dispatch, comment.Run)
	}
	runs, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want auto + manual", len(runs))
	}
	for _, r := range runs {
		if r.Source == "auto" && len(r.CoalescedCommentIds) != 0 {
			t.Fatalf("auto run absorbed comment %v", r.CoalescedCommentIds)
		}
	}
}

// TestCommentDuringRunningAutoRunStartsNewRun pins the design §2.2 rule that
// an unattended auto run is skipped in EVERY state: a comment posted while
// the auto run is already running is not steered into it (the agent was told
// nobody can answer) but queues its own run behind the serialisation guard.
func TestCommentDuringRunningAutoRunStartsNewRun(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedAutoRunEnv(t, q, 2)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "unattended-running")

	autoTask, err := h.EnqueueAutoRun(ctx, env.WS, issue)
	if err != nil {
		t.Fatalf("enqueue auto run: %v", err)
	}
	claimOne(t, router, daemonID, env.RuntimeID)
	startClaimedRun(t, q, uuidString(autoTask.ID))
	notifier.supplementHints = nil

	comment := commentOn(t, router, env, issue.ID, "human here, please also do X")
	if comment.Dispatch != "queued" || comment.Run == nil || comment.Run.ID == uuidString(autoTask.ID) {
		t.Fatalf("comment during running auto run = %q run=%v, want a separate queued run", comment.Dispatch, comment.Run)
	}
	if got := claimPendingSupplements(t, router, uuidString(autoTask.ID)); len(got) != 0 {
		t.Fatalf("auto run must not be steered, got supplements %+v", got)
	}
	if len(notifier.supplementHints) != 0 {
		t.Fatalf("NotifyTaskSupplement must not fire for an auto run, got %v", notifier.supplementHints)
	}
	runs, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want auto + manual", len(runs))
	}
}
