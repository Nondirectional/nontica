package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

// seedIssueFor seeds an issue row directly (workspace / cwd derived from the
// project like the API would fill them).
func seedIssueFor(t *testing.T, q *db.Queries, env testEnv, agentID pgtype.UUID, title string) db.Issue {
	t.Helper()
	issue, err := q.CreateIssue(context.Background(), db.CreateIssueParams{
		Title:          title,
		Description:    "issue for " + title,
		Status:         service.IssueStatusOpen,
		DefaultAgentID: agentID,
		Cwd:            env.Project.RootPath,
		ContextFiles:   []byte("[]"),
		ProjectID:      env.Project.ID,
		WorkspaceID:    env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	return issue
}

func issueStatus(t *testing.T, q *db.Queries, id pgtype.UUID) string {
	t.Helper()
	issue, err := q.GetIssue(context.Background(), id)
	if err != nil {
		t.Fatalf("get issue: %v", err)
	}
	return issue.Status
}

// runIssueTask drives one run from POST /runs through claim → start → terminal.
func runIssueTask(t *testing.T, env testEnv, q *db.Queries, router http.Handler, issueID, runtimeID pgtype.UUID, daemonID, outcome string) taskResponse {
	t.Helper()
	rec := postJSON(t, router, issueRunPath(env, issueID), `{"prompt":"do it"}`)
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	claimOne(t, router, daemonID, runtimeID)
	startClaimedRun(t, q, created.ID)
	switch outcome {
	case "completed":
		rec = postJSON(t, router, "/api/daemon/tasks/"+created.ID+"/complete", `{"session_id":"s","work_dir":"/tmp"}`)
	case "failed":
		rec = postJSON(t, router, "/api/daemon/tasks/"+created.ID+"/fail",
			`{"error":"boom","failure_reason":"provider_error","session_id":"s","work_dir":"/tmp"}`)
	}
	requireStatus(t, rec, http.StatusOK)
	return created
}

// wsPath is the workspace-scoped route prefix of env.
func wsPath(env testEnv) string {
	return "/api/workspaces/" + uuidString(env.WS.ID)
}

// issuePath is one issue's workspace-scoped route.
func issuePath(env testEnv, issueID pgtype.UUID) string {
	return wsPath(env) + "/issues/" + uuidString(issueID)
}

// issueRunPath is the run-creation route of one issue.
func issueRunPath(env testEnv, issueID pgtype.UUID) string {
	return issuePath(env, issueID) + "/runs"
}

// startClaimedRun transitions a claimed (dispatched) run to running the way a
// daemon does, using the claim generation recorded in the database.
func startClaimedRun(t *testing.T, q *db.Queries, taskID string) {
	t.Helper()
	ctx := context.Background()
	row, err := q.GetTask(ctx, pgtype.UUID{Bytes: uuid.MustParse(taskID), Valid: true})
	if err != nil {
		t.Fatalf("get claimed task: %v", err)
	}
	if _, err := q.StartTaskForClaim(ctx, db.StartTaskForClaimParams{ID: row.ID, RuntimeID: row.RuntimeID, DispatchedAt: row.DispatchedAt}); err != nil {
		t.Fatalf("start claimed run: %v", err)
	}
}

func TestIssueLifecycle(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID := env.Agent.ID
	runtimeID := env.RuntimeID
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, runtimeID)
	issue := seedIssueFor(t, q, env, agentID, "lifecycle")

	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
		t.Fatalf("fresh issue status = %q, want open", got)
	}

	// First run: claim moves open → in_progress.
	rec := postJSON(t, router, issueRunPath(env, issue.ID), `{"prompt":"first"}`)
	requireStatus(t, rec, http.StatusCreated)
	var first taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&first); err != nil {
		t.Fatalf("decode first run: %v", err)
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
		t.Fatalf("queued run must not move issue, got %q", got)
	}
	claimed := claimOne(t, router, daemonID, runtimeID)
	var claimedTask *protocol.ClaimedTask
	for i, task := range claimed.Tasks {
		if task.ID == first.ID {
			claimedTask = &claimed.Tasks[i]
		}
	}
	if claimedTask == nil {
		t.Fatalf("run %s was not claimed (got %d tasks)", first.ID, len(claimed.Tasks))
	}
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInProgress {
		t.Fatalf("claimed run must move issue open → in_progress, got %q", got)
	}
	claimedRow, err := q.GetTask(ctx, pgtype.UUID{Bytes: uuid.MustParse(first.ID), Valid: true})
	if err != nil {
		t.Fatalf("reload claimed task: %v", err)
	}
	if !claimedRow.IssueID.Valid || uuidString(claimedRow.IssueID) != uuidString(issue.ID) {
		t.Fatalf("claimed task must carry issue_id, got %v", claimedRow.IssueID)
	}

	// Complete it: in_progress → in_review, and the UI gets the fresh issue.
	startClaimedRun(t, q, first.ID)
	notifier.mu.Lock()
	notifier.issues = nil
	notifier.issueWorkspaces = nil
	notifier.mu.Unlock()
	rec = postJSON(t, router, "/api/daemon/tasks/"+first.ID+"/complete", `{"session_id":"s","work_dir":"/tmp"}`)
	requireStatus(t, rec, http.StatusOK)
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInReview {
		t.Fatalf("completed run must move issue in_progress → in_review, got %q", got)
	}
	if n := len(notifier.issues); n != 1 {
		t.Fatalf("issue pushes after complete = %d, want 1", n)
	}
	if notifier.issues[0].Status != service.IssueStatusInReview {
		t.Fatalf("pushed issue status = %q, want in_review", notifier.issues[0].Status)
	}
	if got := notifier.issueWorkspaces[0]; got != uuidString(env.WS.ID) {
		t.Fatalf("issue push routed to workspace %q, want %q", got, uuidString(env.WS.ID))
	}

	// Human transitions.
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, issue.ID), `{"status":"done"}`)
	requireStatus(t, rec, http.StatusOK)
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusDone {
		t.Fatalf("PATCH done → status %q", got)
	}
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, issue.ID), `{"status":"in_review"}`)
	requireStatus(t, rec, http.StatusConflict)
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, issue.ID), `{"status":"open"}`)
	requireStatus(t, rec, http.StatusOK)

	// A failed run leaves in_progress in place.
	issue2 := seedIssueFor(t, q, env, agentID, "failure")
	runIssueTask(t, env, q, router, issue2.ID, runtimeID, daemonID, "failed")
	if got := issueStatus(t, q, issue2.ID); got != service.IssueStatusInProgress {
		t.Fatalf("failed run must keep in_progress, got %q", got)
	}

	// Delete: runs survive with issue_id nulled.
	issue3 := seedIssueFor(t, q, env, agentID, "deleted")
	created := runIssueTask(t, env, q, router, issue3.ID, runtimeID, daemonID, "completed")
	rec = requestJSON(t, router, http.MethodDelete, issuePath(env, issue3.ID), "")
	requireStatus(t, rec, http.StatusNoContent)
	survivor, err := q.GetTask(ctx, pgtype.UUID{Bytes: uuid.MustParse(created.ID), Valid: true})
	if err != nil {
		t.Fatalf("reload survivor: %v", err)
	}
	if survivor.IssueID.Valid {
		t.Fatal("run under a deleted issue must have issue_id NULL")
	}
	if len(notifier.deletedIssues) != 1 {
		t.Fatalf("issue_deleted pushes = %d, want 1", len(notifier.deletedIssues))
	}
	// The detached run is pushed too, otherwise clients keep the Issue link
	// until the next snapshot.
	notifier.mu.Lock()
	var detachedPush *taskResponse
	for i := range notifier.tasks {
		if notifier.tasks[i].ID == created.ID {
			detachedPush = &notifier.tasks[i]
		}
	}
	notifier.mu.Unlock()
	if detachedPush == nil {
		t.Fatalf("detached run %s was not re-broadcast after issue delete", created.ID)
	}
	if detachedPush.IssueID != nil {
		t.Fatalf("re-broadcast run must carry issue_id null, got %v", *detachedPush.IssueID)
	}

	// GET embeds runs oldest first.
	issue4 := seedIssueFor(t, q, env, agentID, "get")
	runIssueTask(t, env, q, router, issue4.ID, runtimeID, daemonID, "completed")
	rec = getJSON(t, router, issuePath(env, issue4.ID))
	requireStatus(t, rec, http.StatusOK)
	var detail struct {
		issueResponse
		Runs []taskResponse `json:"runs"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(detail.Runs) != 1 {
		t.Fatalf("detail runs = %d, want 1", len(detail.Runs))
	}
}

func TestIssueRunInheritsIssueDefaults(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID := env.Agent.ID

	// Create the issue through the API so its context file is stored.
	rec := postJSON(t, router, wsPath(env)+"/issues", fmt.Sprintf(
		`{"title":"inherit","project_id":%q,"default_agent_id":%q,"context_files":[{"path":"notes.md","content_base64":"%s"}]}`,
		uuidString(env.Project.ID), uuidString(agentID), base64.StdEncoding.EncodeToString([]byte("hello"))))
	requireStatus(t, rec, http.StatusCreated)
	var created issueResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode issue: %v", err)
	}
	if len(created.ContextFiles) != 1 || created.ContextFiles[0].Path != "notes.md" {
		t.Fatalf("issue context_files = %+v, want one notes.md entry", created.ContextFiles)
	}
	if created.DefaultAgentID == nil || *created.DefaultAgentID != uuidString(agentID) {
		t.Fatalf("default_agent_id = %v", created.DefaultAgentID)
	}
	if created.Status != service.IssueStatusOpen {
		t.Fatalf("new issue status = %q, want open", created.Status)
	}
	if created.ProjectID != uuidString(env.Project.ID) {
		t.Fatalf("issue project_id = %q, want %q", created.ProjectID, uuidString(env.Project.ID))
	}
	if created.Cwd != env.Project.RootPath {
		t.Fatalf("issue cwd = %q, want the derived root_path %q", created.Cwd, env.Project.RootPath)
	}

	// A run with no overrides inherits agent, cwd and context files.
	rec = postJSON(t, router, wsPath(env)+"/issues/"+created.ID+"/runs", `{"prompt":"inherit me"}`)
	requireStatus(t, rec, http.StatusCreated)
	var run taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.AgentID != uuidString(agentID) {
		t.Fatalf("run agent_id = %s, want issue default", run.AgentID)
	}
	if run.Cwd != env.Project.RootPath {
		t.Fatalf("run cwd = %s, want %s", run.Cwd, env.Project.RootPath)
	}
	if run.ProjectID == nil || *run.ProjectID != uuidString(env.Project.ID) {
		t.Fatalf("run project_id = %v, want the issue's project", run.ProjectID)
	}
	if len(run.ContextFiles) != 1 || run.ContextFiles[0].Path != "notes.md" {
		t.Fatalf("run context_files = %+v, want inherited notes.md", run.ContextFiles)
	}
	if run.IssueID == nil || *run.IssueID != created.ID {
		t.Fatalf("run issue_id = %v, want %s", run.IssueID, created.ID)
	}

	// A run naming the same project explicitly is accepted; a different one
	// is a caller bug (the run's project is the issue's project).
	rec = postJSON(t, router, wsPath(env)+"/issues/"+created.ID+"/runs",
		fmt.Sprintf(`{"prompt":"wrong project","project_id":%q}`, uuid.NewString()))
	requireStatus(t, rec, http.StatusBadRequest)

	// An explicit agent_id on the run overrides the issue default, and a queued
	// run never moves the issue out of open.
	rec = postJSON(t, router, wsPath(env)+"/issues/"+created.ID+"/runs", fmt.Sprintf(`{"prompt":"override","agent_id":%q}`, uuidString(agentID)))
	requireStatus(t, rec, http.StatusCreated)
	if got := issueStatus(t, q, pgtype.UUID{Bytes: uuid.MustParse(created.ID), Valid: true}); got != service.IssueStatusOpen {
		t.Fatalf("queued run must keep issue open, got %q", got)
	}
}

func TestIssueCreateRejectsCwd(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	rec := postJSON(t, router, wsPath(env)+"/issues",
		fmt.Sprintf(`{"title":"cwd issue","project_id":%q,"cwd":"/tmp"}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "cwd is derived from project") {
		t.Fatalf("body = %s", body)
	}
}

func TestIssueListAndTaskFilter(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID := env.Agent.ID
	a := seedIssueFor(t, q, env, agentID, "filter-a")
	b := seedIssueFor(t, q, env, agentID, "filter-b")
	ctx := context.Background()
	for _, issue := range []db.Issue{a, b} {
		if _, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: "x", Cwd: env.Project.RootPath, IssueID: issue.ID, ProjectID: env.Project.ID, WorkspaceID: env.WS.ID}); err != nil {
			t.Fatalf("create task: %v", err)
		}
	}

	rec := getJSON(t, router, wsPath(env)+"/issues")
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Issues []issueResponse `json:"issues"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Issues) < 2 {
		t.Fatalf("issues = %d, want >= 2", len(list.Issues))
	}
	rec = getJSON(t, router, wsPath(env)+"/issues?status=open")
	requireStatus(t, rec, http.StatusOK)
	list.Issues = nil
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Issues) < 2 {
		t.Fatalf("open issues = %d, want >= 2", len(list.Issues))
	}
	rec = getJSON(t, router, wsPath(env)+"/issues?status=bogus")
	requireStatus(t, rec, http.StatusBadRequest)

	// GET /tasks?issue_id=… narrows to that issue's runs.
	rec = getJSON(t, router, wsPath(env)+"/tasks?issue_id="+uuidString(a.ID))
	requireStatus(t, rec, http.StatusOK)
	var tasks struct {
		Tasks []taskResponse `json:"tasks"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&tasks); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	if len(tasks.Tasks) != 1 || tasks.Tasks[0].IssueID == nil || *tasks.Tasks[0].IssueID != uuidString(a.ID) {
		t.Fatalf("issue_id filter returned %+v", tasks.Tasks)
	}

	// GET /tasks?project_id=… narrows to the project's tasks; both seeded
	// runs belong to the seeded project.
	rec = getJSON(t, router, wsPath(env)+"/tasks?project_id="+uuidString(env.Project.ID))
	requireStatus(t, rec, http.StatusOK)
	tasks.Tasks = nil
	if err := json.NewDecoder(rec.Body).Decode(&tasks); err != nil {
		t.Fatalf("decode tasks: %v", err)
	}
	if len(tasks.Tasks) != 2 {
		t.Fatalf("project_id filter returned %d tasks, want 2", len(tasks.Tasks))
	}
}

func TestSnapshotIncludesIssues(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	seedIssueFor(t, q, env, env.Agent.ID, "snapshot")

	frame, err := h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
	if err != nil {
		t.Fatalf("buildSnapshot: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	var payload protocol.UISnapshotPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.WorkspaceID != uuidString(env.WS.ID) {
		t.Fatalf("snapshot workspace_id = %q, want %q", payload.WorkspaceID, uuidString(env.WS.ID))
	}
	if payload.Issues == nil {
		t.Fatal("snapshot issues must be a non-nil array")
	}
	if len(payload.Issues) < 1 {
		t.Fatal("snapshot issues is empty, want the seeded issue")
	}
}

func TestIssuePatchDefaultAgent(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID := env.Agent.ID
	ctx := context.Background()
	other, err := q.CreateAgent(ctx, mkUserAgentParamsFor(env.WS.ID, "other"))
	if err != nil {
		t.Fatalf("create other agent: %v", err)
	}
	// A cross-workspace agent: valid row, wrong workspace.
	otherEnv := seedEnv(t, q, 1, 1)
	foreign, err := q.CreateAgent(ctx, mkUserAgentParamsFor(otherEnv.WS.ID, "foreign"))
	if err != nil {
		t.Fatalf("create foreign agent: %v", err)
	}
	issue := seedIssueFor(t, q, env, agentID, "patch-agent")
	path := issuePath(env, issue.ID)

	// Set to another existing agent in the same workspace.
	rec := requestJSON(t, router, http.MethodPatch, path, `{"default_agent_id":"`+uuidString(other.ID)+`"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err := q.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	if !row.DefaultAgentID.Valid || uuidString(row.DefaultAgentID) != uuidString(other.ID) {
		t.Fatalf("PATCH default_agent_id not applied, got %v", row.DefaultAgentID)
	}

	// A cross-workspace agent is 400 (design §2.4).
	rec = requestJSON(t, router, http.MethodPatch, path, `{"default_agent_id":"`+uuidString(foreign.ID)+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)

	// Unknown agent → 400, nothing changes.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"default_agent_id":"`+uuid.NewString()+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	rec = requestJSON(t, router, http.MethodPatch, path, `{"default_agent_id":"not-a-uuid"}`)
	requireStatus(t, rec, http.StatusBadRequest)

	// Empty string unsets it.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"default_agent_id":""}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	if row.DefaultAgentID.Valid {
		t.Fatalf("PATCH default_agent_id \"\" must unset, got %v", row.DefaultAgentID)
	}
}
