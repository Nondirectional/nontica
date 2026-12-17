package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	appmw "nontica/internal/middleware"
	"nontica/internal/protocol"
	"nontica/internal/runtools"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

const (
	// Synthetic values used only inside the isolated handler tests.
	runMCPTestHumanAuth  = "unit-human-auth"
	runMCPTestDaemonAuth = "unit-daemon-auth"
)

type runMCPFixture struct {
	pool           *pgxpool.Pool
	h              *Handler
	q              *db.Queries
	human          http.Handler
	mcp            http.Handler
	env            testEnv
	daemonID       string
	conversationID string
	issueID        pgtype.UUID
	taskID         string
	claimed        protocol.ClaimedTask
	identity       protocol.RunMCPRequest
}

func runMCPRouter(h *Handler, authenticated bool) http.Handler {
	r := chi.NewRouter()
	r.Route("/api/daemon", func(r chi.Router) {
		if authenticated {
			r.Use(appmw.DaemonAuth(h.Cfg.DaemonToken))
		}
		r.Post("/tasks/{id}/mcp", h.RunMCP)
	})
	return r
}

func runMCPHTTP(t *testing.T, router http.Handler, taskID, bearer string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func newRunMCPFixture(t *testing.T, issueRun bool) *runMCPFixture {
	t.Helper()
	pool := newTestPool(t)
	h, q, human := newUIHandler(t, pool, &fakeNotifier{})
	h.Cfg.HumanToken = runMCPTestHumanAuth
	h.Cfg.DaemonToken = runMCPTestDaemonAuth
	env := seedEnv(t, q, 4, 4)
	ctx := t.Context()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)

	fx := &runMCPFixture{
		pool:     pool,
		h:        h,
		q:        q,
		human:    human,
		mcp:      runMCPRouter(h, true),
		env:      env,
		daemonID: daemonID,
	}

	var taskID string
	if issueRun {
		fx.issueID = seedIssueFor(t, q, env, env.Agent.ID, "RunMCP source issue").ID
		rec := postJSON(t, human, issueCommentPath(env, fx.issueID), `{"body":"start the issue run"}`)
		requireStatus(t, rec, http.StatusCreated)
		comment := decodeBody[commentResponse](t, rec)
		if comment.Run == nil {
			t.Fatalf("issue comment did not create a run: %+v", comment)
		}
		taskID = comment.Run.ID
	} else {
		rec := postJSON(t, human, wsPrefix(env)+"/conversations", fmt.Sprintf(
			`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(env.Agent.ID)))
		requireStatus(t, rec, http.StatusCreated)
		conversation := decodeBody[conversationResponse](t, rec)
		fx.conversationID = conversation.ID
		rec = postJSON(t, human, wsPrefix(env)+"/conversations/"+conversation.ID+"/messages", `{"prompt":"start the conversation run"}`)
		requireStatus(t, rec, http.StatusCreated)
		task := decodeBody[taskResponse](t, rec)
		taskID = task.ID
	}

	claimed := claimOne(t, human, daemonID, env.RuntimeID)
	var claimedRun *protocol.ClaimedTask
	for i := range claimed.Tasks {
		if claimed.Tasks[i].ID == taskID {
			claimedRun = &claimed.Tasks[i]
			break
		}
	}
	if claimedRun == nil {
		t.Fatalf("claim did not return task %s (got %d tasks)", taskID, len(claimed.Tasks))
	}
	if !claimedRun.RunMCP || claimedRun.SessionGeneration <= 0 {
		t.Fatalf("claimed task is not RunMCP-capable: %+v", *claimedRun)
	}
	startClaimedRun(t, q, taskID)

	fx.taskID = taskID
	fx.claimed = *claimedRun
	fx.identity = protocol.RunMCPRequest{
		DaemonID:          daemonID,
		RuntimeID:         claimedRun.RuntimeID,
		DispatchedAt:      claimedRun.DispatchedAt,
		SessionGeneration: claimedRun.SessionGeneration,
	}
	return fx
}

func (fx *runMCPFixture) send(t *testing.T, req protocol.RunMCPRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal RunMCP request: %v", err)
	}
	return runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, body)
}

func (fx *runMCPFixture) requestWith(method string, params any) protocol.RunMCPRequest {
	raw, err := json.Marshal(params)
	if err != nil {
		panic(err)
	}
	req := fx.identity
	req.Method = method
	req.Params = raw
	return req
}

func (fx *runMCPFixture) listTools(t *testing.T) []runtools.Tool {
	t.Helper()
	req := fx.requestWith("tools/list", map[string]any{})
	rec := fx.send(t, req)
	requireStatus(t, rec, http.StatusOK)
	var out struct {
		Tools []runtools.Tool `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode tools/list: %v (body %s)", err, rec.Body.String())
	}
	return out.Tools
}

func (fx *runMCPFixture) call(t *testing.T, name string, args map[string]any) (string, bool) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	params := map[string]any{"name": name, "arguments": args}
	rec := fx.send(t, fx.requestWith("tools/call", params))
	requireStatus(t, rec, http.StatusOK)
	var result runtools.Result
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode tools/call: %v (body %s)", err, rec.Body.String())
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("unexpected MCP result shape: %+v", result)
	}
	return result.Content[0].Text, result.IsError
}

func (fx *runMCPFixture) mustCall(t *testing.T, name string, args map[string]any) string {
	t.Helper()
	text, isError := fx.call(t, name, args)
	if isError {
		t.Fatalf("%s(%v) unexpectedly failed: %s", name, args, text)
	}
	return text
}

func (fx *runMCPFixture) toolError(t *testing.T, name string, args map[string]any, want string) string {
	t.Helper()
	text, isError := fx.call(t, name, args)
	if !isError {
		t.Fatalf("%s(%v) unexpectedly succeeded: %s", name, args, text)
	}
	if want != "" && !strings.Contains(text, want) {
		t.Fatalf("%s error = %q, want it to contain %q", name, text, want)
	}
	return text
}

func (fx *runMCPFixture) api(t *testing.T, action string, args map[string]any) (string, bool) {
	t.Helper()
	input := make(map[string]any, len(args)+1)
	for k, v := range args {
		input[k] = v
	}
	input["action"] = action
	return fx.call(t, "nontica_api", input)
}

func (fx *runMCPFixture) mustAPI(t *testing.T, action string, args map[string]any) string {
	t.Helper()
	text, isError := fx.api(t, action, args)
	if isError {
		t.Fatalf("nontica_api %s(%v) unexpectedly failed: %s", action, args, text)
	}
	return text
}

func (fx *runMCPFixture) apiError(t *testing.T, action string, args map[string]any, want string) string {
	t.Helper()
	text, isError := fx.api(t, action, args)
	if !isError {
		t.Fatalf("nontica_api %s(%v) unexpectedly succeeded: %s", action, args, text)
	}
	if want != "" && !strings.Contains(text, want) {
		t.Fatalf("nontica_api %s error = %q, want it to contain %q", action, text, want)
	}
	return text
}

func runMCPFindProject(t *testing.T, q *db.Queries, workspaceID pgtype.UUID, name string) db.Project {
	t.Helper()
	projects, err := q.ListProjects(t.Context(), workspaceID)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	for _, project := range projects {
		if project.Name == name {
			return project
		}
	}
	t.Fatalf("project %q not found in workspace %s", name, uuidString(workspaceID))
	return db.Project{}
}

func runMCPFindIssue(t *testing.T, q *db.Queries, workspaceID pgtype.UUID, title string) db.Issue {
	t.Helper()
	issues, err := q.ListIssues(t.Context(), db.ListIssuesParams{
		WorkspaceID: workspaceID,
		Lim:         100,
	})
	if err != nil {
		t.Fatalf("list issues: %v", err)
	}
	for _, issue := range issues {
		if issue.Title == title {
			return issue
		}
	}
	t.Fatalf("issue %q not found in workspace %s", title, uuidString(workspaceID))
	return db.Issue{}
}

func runMCPFindAgent(t *testing.T, q *db.Queries, workspaceID pgtype.UUID, name string) db.Agent {
	t.Helper()
	agents, err := q.ListAgents(t.Context(), workspaceID)
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	for _, agent := range agents {
		if agent.Name == name {
			return agent
		}
	}
	t.Fatalf("agent %q not found in workspace %s", name, uuidString(workspaceID))
	return db.Agent{}
}

func runMCPCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	return n
}

func TestRunMCPAuthenticationIdentityAndRequestValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
	}{
		{name: "tokens missing"},
		{name: "human token missing", cfg: config.Config{DaemonToken: "daemon-only"}},
		{name: "daemon token missing", cfg: config.Config{HumanToken: "human-only"}},
		{name: "tokens equal", cfg: config.Config{HumanToken: "same", DaemonToken: "same"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{Cfg: tc.cfg}
			body := []byte(`{"daemon_id":"x","runtime_id":"00000000-0000-4000-8000-000000000001","dispatched_at":"2026-01-01T00:00:00Z","session_generation":1,"method":"tools/list","params":{}}`)
			rec := runMCPHTTP(t, runMCPRouter(h, false), uuid.NewString(), "", body)
			requireStatus(t, rec, http.StatusForbidden)
			if !strings.Contains(rec.Body.String(), "separate human and daemon credentials") {
				t.Fatalf("disabled RunMCP body = %s", rec.Body.String())
			}
		})
	}

	fx := newRunMCPFixture(t, false)
	t.Run("bearer isolation", func(t *testing.T) {
		listBody, err := json.Marshal(func() protocol.RunMCPRequest {
			req := fx.identity
			req.Method = "tools/list"
			req.Params = json.RawMessage(`{}`)
			return req
		}())
		if err != nil {
			t.Fatal(err)
		}
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, "", listBody), http.StatusUnauthorized)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, "wrong-daemon-token", listBody), http.StatusUnauthorized)
		// A human bearer is not a daemon credential even if both configurations
		// are enabled.
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, runMCPTestHumanAuth, listBody), http.StatusUnauthorized)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, listBody), http.StatusOK)
	})

	t.Run("route and request validation", func(t *testing.T) {
		valid := fx.requestWith("tools/list", map[string]any{})
		validBody, err := json.Marshal(valid)
		if err != nil {
			t.Fatal(err)
		}
		requireStatus(t, runMCPHTTP(t, fx.mcp, "not-a-uuid", fx.h.Cfg.DaemonToken, validBody), http.StatusBadRequest)

		var withUnknown map[string]any
		if err := json.Unmarshal(validBody, &withUnknown); err != nil {
			t.Fatal(err)
		}
		withUnknown["workspace_id"] = uuidString(fx.env.WS.ID)
		unknownBody, _ := json.Marshal(withUnknown)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, unknownBody), http.StatusBadRequest)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, append(append([]byte(nil), validBody...), []byte(` {}`)...)), http.StatusBadRequest)

		bad := valid
		bad.RuntimeID = "not-a-uuid"
		body, _ := json.Marshal(bad)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, body), http.StatusBadRequest)

		bad = valid
		bad.DaemonID = ""
		body, _ = json.Marshal(bad)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, body), http.StatusBadRequest)

		bad = valid
		bad.SessionGeneration = 0
		body, _ = json.Marshal(bad)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, body), http.StatusBadRequest)

		bad = valid
		bad.DispatchedAt = "2026-01-01T00:00:00.000000001Z"
		body, _ = json.Marshal(bad)
		requireStatus(t, runMCPHTTP(t, fx.mcp, fx.taskID, fx.h.Cfg.DaemonToken, body), http.StatusBadRequest)
	})

	t.Run("identity mismatch", func(t *testing.T) {
		other := seedEnv(t, fx.q, 4, 4)
		otherDaemon := seededDaemonID(t.Context(), t, fx.q, other.RuntimeID)
		baseTime, err := time.Parse(time.RFC3339Nano, fx.identity.DispatchedAt)
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name   string
			mutate func(*protocol.RunMCPRequest)
			taskID string
		}{
			{name: "wrong daemon", mutate: func(r *protocol.RunMCPRequest) { r.DaemonID = otherDaemon }},
			{name: "wrong runtime", mutate: func(r *protocol.RunMCPRequest) { r.RuntimeID = uuidString(other.RuntimeID) }},
			{name: "wrong dispatch generation", mutate: func(r *protocol.RunMCPRequest) {
				r.DispatchedAt = baseTime.Add(time.Microsecond).Format(time.RFC3339Nano)
			}},
			{name: "wrong session generation", mutate: func(r *protocol.RunMCPRequest) { r.SessionGeneration++ }},
			{name: "wrong task", mutate: func(*protocol.RunMCPRequest) {}, taskID: uuid.NewString()},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := fx.requestWith("tools/list", map[string]any{})
				tc.mutate(&req)
				taskID := fx.taskID
				if tc.taskID != "" {
					taskID = tc.taskID
				}
				body, _ := json.Marshal(req)
				rec := runMCPHTTP(t, fx.mcp, taskID, fx.h.Cfg.DaemonToken, body)
				requireStatus(t, rec, http.StatusForbidden)
				if !strings.Contains(rec.Body.String(), "run authorization expired or invalid") {
					t.Fatalf("body = %s", rec.Body.String())
				}
			})
		}
	})

	t.Run("unsupported method", func(t *testing.T) {
		req := fx.requestWith("tools/delete_everything", map[string]any{})
		rec := fx.send(t, req)
		requireStatus(t, rec, http.StatusBadRequest)
	})
}

func TestRunMCPIssueToolsSourcesAndCommentMerge(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()

	tools := fx.listTools(t)
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"nontica_run_issue", "nontica_api", "nontica_create_issue"} {
		if !names[want] {
			t.Fatalf("tools/list omitted %s: %+v", want, tools)
		}
	}
	if len(tools) != 3 {
		t.Fatalf("tools/list returned %d tools, want 3", len(tools))
	}

	createdText := fx.mustCall(t, "nontica_create_issue", map[string]any{
		"title":       "tool issue",
		"description": "original description",
	})
	issue := runMCPFindIssue(t, fx.q, fx.env.WS.ID, "tool issue")
	wantDescription := "original description\n\n来源：对话 " + fx.conversationID
	if issue.Description != wantDescription {
		t.Fatalf("created issue description = %q, want %q", issue.Description, wantDescription)
	}
	if uuidString(issue.ProjectID) != uuidString(fx.env.Project.ID) ||
		uuidString(issue.DefaultAgentID) != uuidString(fx.env.Agent.ID) ||
		issue.Cwd != fx.env.Project.RootPath || issue.WorkspaceID != fx.env.WS.ID {
		t.Fatalf("created issue scope = %+v", issue)
	}
	issueID := uuidString(issue.ID)
	if !strings.Contains(createdText, "Created issue "+issueID+" (project "+uuidString(fx.env.Project.ID)+")") {
		t.Fatalf("create issue response = %q", createdText)
	}

	comments, err := fx.q.ListIssueComments(ctx, db.ListIssueCommentsParams{IssueID: issue.ID, Lim: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].Body != wantDescription ||
		uuidString(comments[0].SourceTaskID) != fx.taskID ||
		comments[0].Dispatch != service.CommentDispatchNone {
		t.Fatalf("issue description comment = %+v", comments)
	}

	listText := fx.mustCall(t, "nontica_api", map[string]any{
		"action":     "list_issues",
		"status":     "open",
		"limit":      10,
		"offset":     0,
		"project_id": uuidString(issue.ProjectID),
	})
	if !strings.Contains(listText, issueID+" — [open] tool issue — auto_run=off") {
		t.Fatalf("list_issues after create = %q", listText)
	}

	// Run once without a prompt: the default prompt uses the issue title and
	// strips the tool source marker from the stored description.
	runText := fx.mustCall(t, "nontica_run_issue", map[string]any{"issue_id": issueID})
	runs, err := fx.q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs after first run_issue = %d, want 1", len(runs))
	}
	targetRun := runs[0]
	targetRunID := uuidString(targetRun.ID)
	defaultPrompt := "Run issue " + issueID + ": tool issue\n\noriginal description"
	if targetRun.Prompt != defaultPrompt {
		t.Fatalf("default run prompt = %q, want %q", targetRun.Prompt, defaultPrompt)
	}
	if targetRun.Source != "api" || uuidString(targetRun.IssueID) != issueID {
		t.Fatalf("run source/issue = %q/%s", targetRun.Source, uuidString(targetRun.IssueID))
	}
	wantRunText := "Started run " + targetRunID + " on issue " + issueID + ". Poll it with nontica_api get_task."
	if runText != wantRunText {
		t.Fatalf("run_issue response = %q, want %q", runText, wantRunText)
	}

	// A second call while the run is queued coalesces into the same task.
	coalesceText := fx.mustCall(t, "nontica_run_issue", map[string]any{
		"issue_id": issueID,
		"prompt":   "second instruction",
	})
	wantCoalesce := "Comment folded into the queued run " + targetRunID + " on issue " + issueID + "."
	if coalesceText != wantCoalesce {
		t.Fatalf("coalesced response = %q, want %q", coalesceText, wantCoalesce)
	}
	runs, err = fx.q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || !strings.HasPrefix(runs[0].Prompt, defaultPrompt+"\n\n---\n[追加评论 ") ||
		!strings.HasSuffix(runs[0].Prompt, "]\nsecond instruction") {
		t.Fatalf("coalesced prompt = %q", runs[0].Prompt)
	}
	if len(runs[0].CoalescedCommentIds) != 1 {
		t.Fatalf("coalesced comment ids = %v, want one", runs[0].CoalescedCommentIds)
	}

	claimed := claimOne(t, fx.human, fx.daemonID, fx.env.RuntimeID)
	var targetClaim *protocol.ClaimedTask
	for i := range claimed.Tasks {
		if claimed.Tasks[i].ID == targetRunID {
			targetClaim = &claimed.Tasks[i]
			break
		}
	}
	if targetClaim == nil {
		t.Fatalf("second claim did not return queued issue run %s: %+v", targetRunID, claimed.Tasks)
	}
	startClaimedRun(t, fx.q, targetRunID)

	// A third call while the run is running becomes a supplement and points
	// the comment at the same run.
	steerText := fx.mustCall(t, "nontica_run_issue", map[string]any{
		"issue_id": issueID,
		"prompt":   "third instruction",
	})
	wantSteer := "Comment folded into the running run " + targetRunID + " on issue " + issueID + ". Poll it with nontica_api get_task."
	if steerText != wantSteer {
		t.Fatalf("steered response = %q, want %q", steerText, wantSteer)
	}
	supplements, err := fx.q.ClaimPendingSupplements(ctx, targetRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(supplements) != 1 || supplements[0].Message != "third instruction" {
		t.Fatalf("pending supplements = %+v", supplements)
	}

	// Every issue/comment created through this run carries the calling task as
	// source_task_id. This includes the initial issue description and all
	// three run_issue comments.
	bySource, err := fx.q.ListIssueCommentsByTask(ctx, pgtype.UUID{Bytes: uuid.MustParse(fx.taskID), Valid: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(bySource) != 4 {
		t.Fatalf("comments attributed to calling task = %d, want 4: %+v", len(bySource), bySource)
	}
	dispatches := []string{}
	for _, c := range bySource {
		dispatches = append(dispatches, c.Dispatch)
	}
	if got := strings.Join(dispatches, ","); got != "none,queued,coalesced,steered" {
		t.Fatalf("tool comment dispatches = %q", got)
	}

	// Complete the run with a long output to exercise get_task through the
	// real handler and its row rendering/truncation path.
	longOutput := strings.Repeat("z", 4005)
	result, _ := json.Marshal(map[string]any{"output": longOutput})
	if _, completeErr := fx.q.CompleteTask(ctx, db.CompleteTaskParams{ID: targetRun.ID, Result: result, SessionID: "s", WorkDir: "/tmp"}); completeErr != nil {
		t.Fatalf("complete target run: %v", completeErr)
	}
	taskText := fx.mustCall(t, "nontica_api", map[string]any{"action": "get_task", "task_id": targetRunID})
	if !strings.Contains(taskText, "task "+targetRunID+" — completed — source=api — agent="+uuidString(fx.env.Agent.ID)+" — issue="+issueID) {
		t.Fatalf("get_task header = %q", taskText)
	}
	if !strings.Contains(taskText, "output:\n"+strings.Repeat("z", 4000)) ||
		!strings.Contains(taskText, "[output truncated: 4005 chars total; the full report is in the task's run_result comment on the issue]") {
		t.Fatalf("get_task output was not truncated at 4000 chars: %q", taskText)
	}

	// Update every mutable issue field and verify the handler persisted it.
	updateText := fx.mustCall(t, "nontica_api", map[string]any{
		"action":           "update_issue",
		"issue_id":         issueID,
		"title":            "updated issue",
		"description":      "edited description",
		"status":           "cancelled",
		"default_agent_id": "",
		"auto_run":         true,
	})
	if !strings.Contains(updateText, "Updated issue "+issueID) {
		t.Fatalf("update_issue response = %q", updateText)
	}
	updated, err := fx.q.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "updated issue" || updated.Description != "edited description" ||
		updated.Status != service.IssueStatusCancelled || !updated.AutoRun || updated.DefaultAgentID.Valid {
		t.Fatalf("updated issue = %+v", updated)
	}
	first, err := fx.q.GetFirstMemberComment(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.Body != "edited description" || uuidString(first.SourceTaskID) != fx.taskID {
		t.Fatalf("first comment after description update = %+v", first)
	}
	fx.mustAPI(t, "update_issue", map[string]any{"issue_id": issueID, "status": "open"})
	listed := fx.mustAPI(t, "list_issues", map[string]any{"status": "open", "limit": 10, "offset": 0})
	if !strings.Contains(listed, issueID+" — [open] updated issue — auto_run=on") {
		t.Fatalf("list_issues after update = %q", listed)
	}
}

func TestRunMCPUpdateIssueCreatesFirstCommentWithSourceTask(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()
	issue, err := fx.q.CreateIssue(ctx, db.CreateIssueParams{
		Title:        "empty issue",
		Description:  "",
		Status:       service.IssueStatusOpen,
		Cwd:          fx.env.Project.RootPath,
		ContextFiles: []byte(`[]`),
		ProjectID:    fx.env.Project.ID,
		WorkspaceID:  fx.env.WS.ID,
	})
	if err != nil {
		t.Fatalf("seed empty issue: %v", err)
	}
	if comment, noFirstErr := fx.q.GetFirstMemberComment(ctx, issue.ID); noFirstErr == nil {
		t.Fatalf("empty issue unexpectedly has a first comment: %+v", comment)
	}

	fx.mustAPI(t, "update_issue", map[string]any{
		"issue_id":    uuidString(issue.ID),
		"description": "first description from tool",
	})

	updated, err := fx.q.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Description != "first description from tool" {
		t.Fatalf("updated description = %q", updated.Description)
	}
	first, err := fx.q.GetFirstMemberComment(ctx, issue.ID)
	if err != nil {
		t.Fatalf("load inserted first comment: %v", err)
	}
	if first.Body != "first description from tool" ||
		first.AuthorType != service.CommentAuthorMember ||
		first.Type != service.CommentTypeComment ||
		first.Dispatch != service.CommentDispatchNone ||
		uuidString(first.SourceTaskID) != fx.taskID {
		t.Fatalf("first comment = %+v, want member comment with source task %s", first, fx.taskID)
	}
	comments, err := fx.q.ListIssueComments(ctx, db.ListIssueCommentsParams{IssueID: issue.ID, Lim: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || uuidString(comments[0].SourceTaskID) != fx.taskID {
		t.Fatalf("issue comments = %+v, want one attributed comment", comments)
	}
}

func TestRunMCPIssueRunSelfGuardCanonicalUUIDAndOrigin(t *testing.T) {
	fx := newRunMCPFixture(t, true)
	issueID := uuidString(fx.issueID)

	// Uppercase UUIDs are valid inputs, but the self guard compares canonical
	// UUIDs and therefore still rejects dispatching the calling issue.
	text := fx.toolError(t, "nontica_run_issue", map[string]any{
		"issue_id": strings.ToUpper(issueID),
		"prompt":   "must not dispatch",
	}, "this run belongs to that issue; reply in your final message instead")
	if !strings.Contains(text, "reply in your final message") {
		t.Fatalf("self guard text = %q", text)
	}
	runs, err := fx.q.ListTasksByIssue(t.Context(), fx.issueID)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("self-dispatched run count = %d, want only the caller", len(runs))
	}
	comments, err := fx.q.ListIssueComments(t.Context(), db.ListIssueCommentsParams{IssueID: fx.issueID, Lim: 20})
	if err != nil {
		t.Fatal(err)
	}
	memberComments := 0
	for _, comment := range comments {
		if comment.Body == "must not dispatch" {
			t.Fatalf("self-dispatch added the forbidden comment: %+v", comment)
		}
		if comment.AuthorType == service.CommentAuthorMember {
			memberComments++
		}
	}
	if memberComments != 1 {
		t.Fatalf("self-dispatch changed member comments from 1 to %d: %+v", memberComments, comments)
	}

	// An issue-derived run records its task id, not a conversation id, in the
	// source trailer and comment attribution.
	createdText := fx.mustCall(t, "nontica_create_issue", map[string]any{
		"title":       "issue-run child",
		"description": "from an issue run",
	})
	child := runMCPFindIssue(t, fx.q, fx.env.WS.ID, "issue-run child")
	wantDescription := "from an issue run\n\n来源：run " + fx.taskID
	if child.Description != wantDescription || !strings.Contains(createdText, uuidString(child.ID)) {
		t.Fatalf("issue-run child description = %q, response = %q", child.Description, createdText)
	}
	childComments, err := fx.q.ListIssueComments(t.Context(), db.ListIssueCommentsParams{IssueID: child.ID, Lim: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(childComments) != 1 || uuidString(childComments[0].SourceTaskID) != fx.taskID {
		t.Fatalf("issue-run child comments = %+v", childComments)
	}
}

func TestRunMCPManagementDeleteConfirmationAndCascade(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()

	projectsText := fx.mustAPI(t, "list_projects", nil)
	if !strings.Contains(projectsText, uuidString(fx.env.Project.ID)+" — ") ||
		!strings.Contains(projectsText, "(current)") {
		t.Fatalf("initial list_projects = %q", projectsText)
	}

	projectRoot := filepath.Join(t.TempDir(), "tool-project")
	fx.mustAPI(t, "create_project", map[string]any{
		"name":        "tool-project",
		"root_path":   projectRoot,
		"instruction": "base instruction",
	})
	project := runMCPFindProject(t, fx.q, fx.env.WS.ID, "tool-project")
	projectID := uuidString(project.ID)
	if project.RootPath != projectRoot || project.Instruction != "base instruction" {
		t.Fatalf("created project = %+v", project)
	}

	updatedRoot := filepath.Join(t.TempDir(), "tool-project-updated")
	fx.mustAPI(t, "update_project", map[string]any{
		"project_id":  projectID,
		"name":        "tool-project-renamed",
		"root_path":   updatedRoot,
		"instruction": "changed instruction",
	})
	project, err := fx.q.GetProject(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if project.Name != "tool-project-renamed" || project.RootPath != updatedRoot || project.Instruction != "changed instruction" {
		t.Fatalf("updated project = %+v", project)
	}
	projectsText = fx.mustAPI(t, "list_projects", nil)
	if !strings.Contains(projectsText, projectID+" — tool-project-renamed — "+updatedRoot) {
		t.Fatalf("list_projects after update = %q", projectsText)
	}

	fx.mustAPI(t, "create_agent", map[string]any{
		"name":                 "tool-agent",
		"model":                "test-model",
		"thinking_level":       "high",
		"instruction":          "follow the rules",
		"max_concurrent_tasks": 2,
		"followup_suggestions": true,
		"project_id":           projectID,
	})
	agent := runMCPFindAgent(t, fx.q, fx.env.WS.ID, "tool-agent")
	agentID := uuidString(agent.ID)
	if agent.Provider != "pi" || !agent.Model.Valid || agent.Model.String != "test-model" ||
		agent.ThinkingLevel.String != "high" || agent.MaxConcurrentTasks != 2 ||
		!agent.FollowupSuggestions || uuidString(agent.ProjectID) != projectID {
		t.Fatalf("created agent = %+v", agent)
	}
	agentsText := fx.mustAPI(t, "list_agents", nil)
	if !strings.Contains(agentsText, agentID+" — tool-agent — model=test-model thinking=high max=2 — project tool-project-renamed") {
		t.Fatalf("list_agents = %q", agentsText)
	}

	fx.mustAPI(t, "update_agent", map[string]any{
		"agent_id":             agentID,
		"name":                 "tool-agent-renamed",
		"model":                "",
		"thinking_level":       "low",
		"instruction":          "",
		"max_concurrent_tasks": 3,
		"followup_suggestions": false,
		"project_id":           "",
	})
	agent, err = fx.q.GetAgent(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if agent.Name != "tool-agent-renamed" || agent.Model.Valid || agent.ThinkingLevel.String != "low" ||
		agent.MaxConcurrentTasks != 3 || agent.FollowupSuggestions || agent.ProjectID.Valid {
		t.Fatalf("updated agent = %+v", agent)
	}

	// Deleting an agent requires explicit confirmation, refuses while it owns
	// active work, and clears project.default_agent_id only when the delete
	// succeeds.
	if _, updateErr := fx.q.UpdateProject(ctx, db.UpdateProjectParams{
		ID:             project.ID,
		DefaultAgentID: agent.ID,
	}); updateErr != nil {
		t.Fatalf("set default agent: %v", updateErr)
	}
	blockingTask, err := fx.q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     agent.ID,
		Source:      "api",
		Prompt:      "blocks agent delete",
		Cwd:         updatedRoot,
		ProjectID:   project.ID,
		WorkspaceID: fx.env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create blocking task: %v", err)
	}
	fx.apiError(t, "delete_agent", map[string]any{"agent_id": agentID}, "requires confirm: true after the user confirms")
	fx.apiError(t, "delete_agent", map[string]any{"agent_id": agentID, "confirm": false}, "requires confirm: true after the user confirms")
	fx.apiError(t, "delete_agent", map[string]any{"agent_id": agentID, "confirm": true}, "active task(s)")
	if _, agentErr := fx.q.GetAgent(ctx, agent.ID); agentErr != nil {
		t.Fatalf("agent disappeared after refused delete: %v", agentErr)
	}
	if _, cancelErr := fx.q.CancelQueuedTask(ctx, blockingTask.ID); cancelErr != nil {
		t.Fatalf("cancel blocking task: %v", cancelErr)
	}
	deleteAgentText := fx.mustAPI(t, "delete_agent", map[string]any{"agent_id": agentID, "confirm": true})
	if !strings.Contains(deleteAgentText, "Deleted agent "+agentID) {
		t.Fatalf("delete_agent response = %q", deleteAgentText)
	}
	if _, deletedAgentErr := fx.q.GetAgent(ctx, agent.ID); deletedAgentErr == nil {
		t.Fatal("deleted agent still exists")
	}
	project, err = fx.q.GetProject(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if project.DefaultAgentID.Valid {
		t.Fatalf("project default agent after delete = %s, want NULL", uuidString(project.DefaultAgentID))
	}

	// Prepare a bound agent, issue, terminal task and transcript under the
	// project. Deleting the project must require confirmation and cascade all
	// of them while leaving the agent row unbound.
	fx.mustAPI(t, "create_agent", map[string]any{
		"name":       "cascade-agent",
		"project_id": projectID,
	})
	cascadeAgent := runMCPFindAgent(t, fx.q, fx.env.WS.ID, "cascade-agent")
	cascadeIssue, err := fx.q.CreateIssue(ctx, db.CreateIssueParams{
		Title:        "cascade issue",
		Description:  "cascade me",
		Status:       service.IssueStatusOpen,
		Cwd:          updatedRoot,
		ContextFiles: []byte(`[]`),
		ProjectID:    project.ID,
		WorkspaceID:  fx.env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create cascade issue: %v", err)
	}
	if _, commentErr := fx.q.InsertIssueComment(ctx, db.InsertIssueCommentParams{
		IssueID:    cascadeIssue.ID,
		AuthorType: service.CommentAuthorMember,
		Type:       service.CommentTypeComment,
		Body:       "cascade comment",
		Dispatch:   service.CommentDispatchNone,
	}); commentErr != nil {
		t.Fatalf("create cascade comment: %v", commentErr)
	}
	cascadeTask, err := fx.q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     cascadeAgent.ID,
		Source:      "api",
		Prompt:      "cascade task",
		Cwd:         updatedRoot,
		ProjectID:   project.ID,
		WorkspaceID: fx.env.WS.ID,
		IssueID:     cascadeIssue.ID,
	})
	if err != nil {
		t.Fatalf("create cascade task: %v", err)
	}
	if _, cancelTaskErr := fx.q.CancelQueuedTask(ctx, cascadeTask.ID); cancelTaskErr != nil {
		t.Fatalf("cancel cascade task: %v", cancelTaskErr)
	}
	if _, messageErr := fx.q.CreateTaskMessages(ctx, db.CreateTaskMessagesParams{
		TaskID:            cascadeTask.ID,
		Ids:               []pgtype.UUID{{Bytes: uuid.New(), Valid: true}},
		Seqs:              []int32{1},
		Types:             []string{"text"},
		Tools:             []string{""},
		CallIds:           []string{""},
		Contents:          []string{"transcript before cascade"},
		Inputs:            []string{""},
		Outputs:           []string{""},
		OutputTruncations: []string{""},
	}); messageErr != nil {
		t.Fatalf("seed cascade transcript: %v", messageErr)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM task_message WHERE task_id = $1`, cascadeTask.ID); got != 1 {
		t.Fatalf("seeded transcript count = %d, want 1", got)
	}

	fx.apiError(t, "delete_project", map[string]any{"project_id": projectID}, "requires confirm: true after the user confirms")
	fx.apiError(t, "delete_project", map[string]any{"project_id": projectID, "confirm": false}, "requires confirm: true after the user confirms")
	if _, missingProjectErr := fx.q.GetProject(ctx, project.ID); missingProjectErr != nil {
		t.Fatalf("project disappeared without confirmation: %v", missingProjectErr)
	}

	// A CLI-origin task is human-authorised too and may confirm deletion.
	if _, sourceErr := fx.pool.Exec(ctx, `UPDATE task SET source = 'cli' WHERE id = $1`, fx.taskID); sourceErr != nil {
		t.Fatalf("switch caller to cli source: %v", sourceErr)
	}
	deleteProjectText := fx.mustAPI(t, "delete_project", map[string]any{"project_id": projectID, "confirm": true})
	if !strings.Contains(deleteProjectText, "Deleted project "+projectID) {
		t.Fatalf("delete_project response = %q", deleteProjectText)
	}
	if _, remainingProjectErr := fx.q.GetProject(ctx, project.ID); remainingProjectErr == nil {
		t.Fatal("deleted project still exists")
	}
	for label, query := range map[string]string{
		"tasks":          `SELECT count(*) FROM task WHERE project_id = $1`,
		"issues":         `SELECT count(*) FROM issue WHERE project_id = $1`,
		"task_messages":  `SELECT count(*) FROM task_message WHERE task_id = $1`,
		"issue_comments": `SELECT count(*) FROM issue_comment WHERE issue_id = $1`,
	} {
		arg := project.ID
		switch label {
		case "task_messages":
			arg = cascadeTask.ID
		case "issue_comments":
			arg = cascadeIssue.ID
		}
		if got := runMCPCount(t, fx.pool, query, arg); got != 0 {
			t.Fatalf("%s survived project cascade: %d", label, got)
		}
	}
	cascadeAgent, err = fx.q.GetAgent(ctx, cascadeAgent.ID)
	if err != nil {
		t.Fatalf("project-bound agent should survive project delete: %v", err)
	}
	if cascadeAgent.ProjectID.Valid {
		t.Fatalf("cascade agent project_id = %s after project delete", uuidString(cascadeAgent.ProjectID))
	}
}

func TestRunMCPDeleteProjectRechecksAuthorizationDuringTransaction(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()
	victim, err := fx.q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  fx.env.WS.ID,
		Name:         "locked project",
		RootPath:     filepath.Join(t.TempDir(), "locked-project"),
		ContextFiles: []byte(`[]`),
	})
	if err != nil {
		t.Fatalf("create locked project: %v", err)
	}
	victimIssue, err := fx.q.CreateIssue(ctx, db.CreateIssueParams{
		Title:        "locked project issue",
		Description:  "must survive the rejected delete",
		Status:       service.IssueStatusOpen,
		Cwd:          victim.RootPath,
		ContextFiles: []byte(`[]`),
		ProjectID:    victim.ID,
		WorkspaceID:  fx.env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create locked project issue: %v", err)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM task WHERE project_id = $1 AND status IN ('queued','dispatched','running')`, victim.ID); got != 0 {
		t.Fatalf("locked project active tasks = %d, want 0", got)
	}

	lockTx, err := fx.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin project lock transaction: %v", err)
	}
	defer func() { _ = lockTx.Rollback(context.Background()) }()
	var lockPID int
	if pidErr := lockTx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&lockPID); pidErr != nil {
		t.Fatalf("load lock transaction pid: %v", pidErr)
	}
	var lockedID pgtype.UUID
	if lockErr := lockTx.QueryRow(ctx, `SELECT id FROM project WHERE id = $1 FOR UPDATE`, victim.ID).Scan(&lockedID); lockErr != nil {
		t.Fatalf("lock victim project: %v", lockErr)
	}

	req := fx.requestWith("tools/call", map[string]any{
		"name": "nontica_api",
		"arguments": map[string]any{
			"action":     "delete_project",
			"project_id": uuidString(victim.ID),
			"confirm":    true,
		},
	})
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal delete request: %v", err)
	}
	callCtx, cancelCall := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelCall()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		httpReq := httptest.NewRequest(http.MethodPost, "/api/daemon/tasks/"+fx.taskID+"/mcp", bytes.NewReader(payload)).WithContext(callCtx)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+fx.h.Cfg.DaemonToken)
		rec := httptest.NewRecorder()
		fx.mcp.ServeHTTP(rec, httpReq)
		done <- rec
	}()

	waitDeadline := time.Now().Add(5 * time.Second)
	for {
		var blocked bool
		if pollErr := fx.pool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE $1::int = ANY(pg_blocking_pids(pid))
		)`, lockPID).Scan(&blocked); pollErr != nil {
			t.Fatalf("inspect pg_blocking_pids: %v", pollErr)
		}
		if blocked {
			break
		}
		if time.Now().After(waitDeadline) {
			t.Fatalf("delete_project did not block on the locked project row (pid %d)", lockPID)
		}
		select {
		case rec := <-done:
			t.Fatalf("delete_project returned before blocking on project lock: status=%d body=%s", rec.Code, rec.Body.String())
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancelTx, err := fx.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin cancellation transaction: %v", err)
	}
	tag, err := cancelTx.Exec(ctx, `UPDATE task SET cancel_requested_at = now() WHERE id = $1 AND cancel_requested_at IS NULL`, fx.taskID)
	if err != nil {
		_ = cancelTx.Rollback(ctx)
		t.Fatalf("request source task cancellation: %v", err)
	}
	if tag.RowsAffected() != 1 {
		_ = cancelTx.Rollback(ctx)
		t.Fatalf("source task cancellation rows affected = %d, want 1", tag.RowsAffected())
	}
	if commitCancelErr := cancelTx.Commit(ctx); commitCancelErr != nil {
		t.Fatalf("commit source task cancellation: %v", commitCancelErr)
	}
	if releaseErr := lockTx.Rollback(ctx); releaseErr != nil {
		t.Fatalf("release project lock: %v", releaseErr)
	}

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("delete_project did not return after the project lock was released")
	}
	requireStatus(t, rec, http.StatusOK)
	var result runtools.Result
	if decodeErr := json.Unmarshal(rec.Body.Bytes(), &result); decodeErr != nil {
		t.Fatalf("decode delete_project result: %v (body %s)", decodeErr, rec.Body.String())
	}
	if !result.IsError || len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("delete_project after cancellation = %+v, want a tool error", result)
	}
	if strings.TrimSpace(result.Content[0].Text) == "" {
		t.Fatal("delete_project rejection had an empty error message")
	}
	if _, projectErr := fx.q.GetProject(ctx, victim.ID); projectErr != nil {
		t.Fatalf("project was deleted after source cancellation: %v", projectErr)
	}
	if _, issueErr := fx.q.GetIssue(ctx, victimIssue.ID); issueErr != nil {
		t.Fatalf("project issue was cascaded after rejected delete: %v", issueErr)
	}
}

func TestRunMCPAutoSourceIsReadOnly(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()
	issue := seedIssueFor(t, fx.q, fx.env, fx.env.Agent.ID, "auto read issue")

	if _, err := fx.pool.Exec(ctx, `UPDATE task SET source = 'auto' WHERE id = $1`, fx.taskID); err != nil {
		t.Fatalf("mark caller auto: %v", err)
	}

	tools := fx.listTools(t)
	if len(tools) != 1 || tools[0].Name != "nontica_api" {
		t.Fatalf("auto tools/list = %+v, want only nontica_api", tools)
	}
	var schema struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tools[0].InputSchema, &schema); err != nil {
		t.Fatalf("decode auto schema: %v", err)
	}
	if got := strings.Join(schema.Properties["action"].Enum, ","); got != "list_agents,list_projects,list_issues,get_task" {
		t.Fatalf("auto action enum = %q", got)
	}

	if text := fx.mustAPI(t, "list_projects", nil); !strings.Contains(text, uuidString(fx.env.Project.ID)) {
		t.Fatalf("auto list_projects = %q", text)
	}
	if text := fx.mustAPI(t, "list_agents", nil); !strings.Contains(text, uuidString(fx.env.Agent.ID)) {
		t.Fatalf("auto list_agents = %q", text)
	}
	if text := fx.mustAPI(t, "list_issues", nil); !strings.Contains(text, uuidString(issue.ID)) {
		t.Fatalf("auto list_issues = %q", text)
	}
	if text := fx.mustAPI(t, "get_task", map[string]any{"task_id": fx.taskID}); !strings.Contains(text, "— running — source=auto") {
		t.Fatalf("auto get_task = %q", text)
	}

	const readOnly = "unattended runs have read-only access and cannot delegate or modify work"
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{name: "nontica_create_issue", args: map[string]any{"title": "forbidden"}},
		{name: "nontica_run_issue", args: map[string]any{"issue_id": uuidString(issue.ID)}},
		{name: "nontica_api", args: map[string]any{"action": "create_project", "name": "forbidden", "root_path": "/tmp/forbidden"}},
		{name: "nontica_api", args: map[string]any{"action": "update_project", "project_id": uuidString(fx.env.Project.ID), "name": "forbidden"}},
		{name: "nontica_api", args: map[string]any{"action": "delete_project", "project_id": uuidString(fx.env.Project.ID), "confirm": true}},
		{name: "nontica_api", args: map[string]any{"action": "create_agent", "name": "forbidden"}},
		{name: "nontica_api", args: map[string]any{"action": "update_agent", "agent_id": uuidString(fx.env.Agent.ID), "name": "forbidden"}},
		{name: "nontica_api", args: map[string]any{"action": "delete_agent", "agent_id": uuidString(fx.env.Agent.ID), "confirm": true}},
		{name: "nontica_api", args: map[string]any{"action": "update_issue", "issue_id": uuidString(issue.ID), "title": "forbidden"}},
	} {
		fx.toolError(t, call.name, call.args, readOnly)
	}

	// Even with a read-only action, an auto run cannot inject a human source
	// or a foreign workspace through tool arguments.
	for _, forged := range []string{"source", "workspace_id", "token", "authorization"} {
		fx.toolError(t, "nontica_api", map[string]any{
			"action": "get_task", "task_id": fx.taskID, forged: "forged",
		}, "unsupported tool argument: "+forged)
	}

	gotIssue, err := fx.q.GetIssue(ctx, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotIssue.Title != "auto read issue" {
		t.Fatalf("auto run modified issue title to %q", gotIssue.Title)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM task WHERE issue_id = $1`, issue.ID); got != 0 {
		t.Fatalf("auto run dispatched %d issue task(s)", got)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM project WHERE workspace_id = $1`, fx.env.WS.ID); got != 1 {
		t.Fatalf("auto run changed project count to %d", got)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM agent WHERE workspace_id = $1`, fx.env.WS.ID); got != 1 {
		t.Fatalf("auto run changed agent count to %d", got)
	}
}

func TestRunMCPWorkspaceBoundaryAndCrossProjectContract(t *testing.T) {
	fx := newRunMCPFixture(t, false)
	ctx := t.Context()
	foreign := seedEnv(t, fx.q, 4, 4)
	foreignIssue := seedIssueFor(t, fx.q, foreign, foreign.Agent.ID, "foreign secret issue")
	foreignTask, err := fx.q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     foreign.Agent.ID,
		Source:      "api",
		Prompt:      "foreign secret prompt",
		Cwd:         foreign.Project.RootPath,
		ProjectID:   foreign.Project.ID,
		WorkspaceID: foreign.WS.ID,
		IssueID:     foreignIssue.ID,
	})
	if err != nil {
		t.Fatalf("seed foreign task: %v", err)
	}

	// Another project in the same workspace remains a legal cross-project
	// target, matching the existing workspace-scoped contract.
	secondProject, err := fx.q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  fx.env.WS.ID,
		Name:         "second-own-project",
		RootPath:     filepath.Join(t.TempDir(), "second-own-project"),
		ContextFiles: []byte(`[]`),
	})
	if err != nil {
		t.Fatalf("create second own project: %v", err)
	}
	secondIssue, err := fx.q.CreateIssue(ctx, db.CreateIssueParams{
		Title:        "second own issue",
		Description:  "same workspace, another project",
		Status:       service.IssueStatusOpen,
		Cwd:          secondProject.RootPath,
		ContextFiles: []byte(`[]`),
		ProjectID:    secondProject.ID,
		WorkspaceID:  fx.env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create second own issue: %v", err)
	}
	listed := fx.mustAPI(t, "list_issues", map[string]any{"project_id": uuidString(secondProject.ID)})
	if !strings.Contains(listed, uuidString(secondIssue.ID)+" — [open] second own issue") {
		t.Fatalf("same-workspace cross-project list_issues = %q", listed)
	}
	updatedSecond := fx.mustAPI(t, "update_project", map[string]any{
		"project_id": uuidString(secondProject.ID),
		"name":       "second-own-project-renamed",
	})
	if !strings.Contains(updatedSecond, "Updated project "+uuidString(secondProject.ID)) {
		t.Fatalf("same-workspace cross-project update_project = %q", updatedSecond)
	}

	projectsText := fx.mustAPI(t, "list_projects", nil)
	if strings.Contains(projectsText, uuidString(foreign.Project.ID)) ||
		strings.Contains(projectsText, uuidString(foreign.WS.ID)) {
		t.Fatalf("foreign project leaked into list_projects: %q", projectsText)
	}
	agentsText := fx.mustAPI(t, "list_agents", nil)
	if strings.Contains(agentsText, uuidString(foreign.Agent.ID)) {
		t.Fatalf("foreign agent leaked into list_agents: %q", agentsText)
	}
	foreignList := fx.mustAPI(t, "list_issues", map[string]any{"project_id": uuidString(foreign.Project.ID)})
	if !strings.Contains(foreignList, "No issues in this project.") ||
		strings.Contains(foreignList, uuidString(foreignIssue.ID)) ||
		strings.Contains(foreignList, foreignIssue.Title) {
		t.Fatalf("foreign project filter leaked or did not stay scoped: %q", foreignList)
	}

	fx.toolError(t, "nontica_api", map[string]any{
		"action": "update_issue", "issue_id": uuidString(foreignIssue.ID), "title": "pwned",
	}, "nontica server returned 404")
	fx.toolError(t, "nontica_run_issue", map[string]any{
		"issue_id": uuidString(foreignIssue.ID),
	}, "nontica server returned 404")
	fx.toolError(t, "nontica_api", map[string]any{
		"action": "get_task", "task_id": uuidString(foreignTask.ID),
	}, "nontica server returned 404")
	fx.apiError(t, "update_project", map[string]any{
		"project_id": uuidString(foreign.Project.ID), "name": "pwned",
	}, "nontica server returned 404")
	fx.apiError(t, "delete_project", map[string]any{
		"project_id": uuidString(foreign.Project.ID), "confirm": true,
	}, "nontica server returned 404")
	fx.apiError(t, "update_agent", map[string]any{
		"agent_id": uuidString(foreign.Agent.ID), "name": "pwned",
	}, "nontica server returned 404")
	fx.apiError(t, "delete_agent", map[string]any{
		"agent_id": uuidString(foreign.Agent.ID), "confirm": true,
	}, "nontica server returned 404")
	fx.apiError(t, "create_agent", map[string]any{
		"name": "foreign-bound", "project_id": uuidString(foreign.Project.ID),
	}, "project not found")

	// Tool arguments cannot override workspace, project (for create_issue),
	// source, or bearer material.
	for _, forged := range []string{"source", "workspace_id", "token", "authorization"} {
		fx.toolError(t, "nontica_api", map[string]any{
			"action": "list_projects", forged: "forged",
		}, "unsupported tool argument: "+forged)
	}
	fx.toolError(t, "nontica_create_issue", map[string]any{
		"title": "forged project", "project_id": uuidString(foreign.Project.ID),
	}, "unsupported tool argument: project_id")
	fx.toolError(t, "nontica_run_issue", map[string]any{
		"issue_id": uuidString(secondIssue.ID), "workspace_id": uuidString(foreign.WS.ID),
	}, "unsupported tool argument: workspace_id")

	// Non-canonical path ids are rejected before router dispatch.
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{name: "nontica_run_issue", args: map[string]any{"issue_id": "../escape"}, want: "issue_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "update_issue", "issue_id": "bad", "title": "x"}, want: "issue_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "get_task", "task_id": "bad"}, want: "task_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "update_project", "project_id": "bad", "name": "x"}, want: "project_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "delete_project", "project_id": "bad", "confirm": true}, want: "project_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "update_agent", "agent_id": "bad", "name": "x"}, want: "agent_id must be a UUID"},
		{name: "nontica_api", args: map[string]any{"action": "delete_agent", "agent_id": "bad", "confirm": true}, want: "agent_id must be a UUID"},
	} {
		fx.toolError(t, tc.name, tc.args, tc.want)
	}

	// All foreign rows remain intact and the second project's runnable issue
	// was not dispatched by the forged run_issue attempt.
	gotForeignIssue, err := fx.q.GetIssue(ctx, foreignIssue.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotForeignIssue.Title != foreignIssue.Title {
		t.Fatalf("foreign issue was modified: %q", gotForeignIssue.Title)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM task WHERE issue_id = $1`, foreignIssue.ID); got != 1 {
		t.Fatalf("foreign issue task count = %d, want the seeded task only", got)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM issue_comment WHERE issue_id = $1`, foreignIssue.ID); got != 0 {
		t.Fatalf("foreign issue received %d comment(s)", got)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM agent WHERE workspace_id = $1`, foreign.WS.ID); got != 1 {
		t.Fatalf("foreign workspace agent count = %d, want 1", got)
	}
	if got := runMCPCount(t, fx.pool, `SELECT count(*) FROM task WHERE issue_id = $1`, secondIssue.ID); got != 0 {
		t.Fatalf("forged run_issue dispatched %d task(s)", got)
	}
}

func TestRunMCPAuthorizationExpiryAndSessionInvalidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate string
	}{
		{name: "runtime stale", mutate: `UPDATE agent_runtime SET last_seen_at = now() - interval '1000 seconds' WHERE id = $1`},
		{name: "runtime offline", mutate: `UPDATE agent_runtime SET status = 'offline' WHERE id = $1`},
		{name: "cancel requested", mutate: `UPDATE task SET cancel_requested_at = now() WHERE id = $1`},
		{name: "task terminal", mutate: `UPDATE task SET status = 'completed', completed_at = now() WHERE id = $1`},
		{name: "session generation changed", mutate: `UPDATE execution_session SET generation = generation + 1 WHERE id = (SELECT execution_session_id FROM task WHERE id = $1)`},
		{name: "session last task changed", mutate: `UPDATE execution_session SET last_task_id = gen_random_uuid() WHERE id = (SELECT execution_session_id FROM task WHERE id = $1)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRunMCPFixture(t, false)
			// Prove the run works immediately before the live claim changes.
			if text := fx.mustAPI(t, "list_projects", nil); !strings.Contains(text, uuidString(fx.env.Project.ID)) {
				t.Fatalf("precondition read failed: %q", text)
			}
			arg := fx.taskID
			if tc.name == "runtime stale" || tc.name == "runtime offline" {
				arg = uuidString(fx.env.RuntimeID)
			}
			if _, err := fx.pool.Exec(t.Context(), tc.mutate, arg); err != nil {
				t.Fatalf("apply invalidation: %v", err)
			}
			rec := fx.send(t, fx.requestWith("tools/call", map[string]any{
				"name":      "nontica_api",
				"arguments": map[string]any{"action": "update_project", "project_id": uuidString(fx.env.Project.ID), "name": "must-not-write"},
			}))
			requireStatus(t, rec, http.StatusForbidden)
			if !strings.Contains(rec.Body.String(), "run authorization expired or invalid") {
				t.Fatalf("expired authorization body = %s", rec.Body.String())
			}
			project, err := fx.q.GetProject(t.Context(), fx.env.Project.ID)
			if err != nil {
				t.Fatal(err)
			}
			if project.Name == "must-not-write" {
				t.Fatal("expired authorization allowed a mutation")
			}
		})
	}

	t.Run("source downgrade is re-read from the database", func(t *testing.T) {
		fx := newRunMCPFixture(t, false)
		if _, err := fx.pool.Exec(t.Context(), `UPDATE task SET source = 'auto' WHERE id = $1`, fx.taskID); err != nil {
			t.Fatal(err)
		}
		fx.apiError(t, "update_project", map[string]any{
			"project_id": uuidString(fx.env.Project.ID), "name": "must-not-write",
		}, "unattended runs have read-only access")
		project, err := fx.q.GetProject(t.Context(), fx.env.Project.ID)
		if err != nil {
			t.Fatal(err)
		}
		if project.Name == "must-not-write" {
			t.Fatal("source downgrade allowed a human mutation")
		}
	})

	t.Run("non-GET tool API rechecks live scope before dispatch", func(t *testing.T) {
		fx := newRunMCPFixture(t, false)
		runtimeID, err := parseUUID(fx.identity.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		dispatchedAt, err := time.Parse(time.RFC3339Nano, fx.identity.DispatchedAt)
		if err != nil {
			t.Fatal(err)
		}
		identity := db.GetRunMCPScopeParams{
			TaskID:            pgtype.UUID{Bytes: uuid.MustParse(fx.taskID), Valid: true},
			RuntimeID:         runtimeID,
			DispatchedAt:      pgtype.Timestamptz{Time: dispatchedAt, Valid: true},
			SessionGeneration: fx.identity.SessionGeneration,
			DaemonID:          fx.identity.DaemonID,
			StaleSecs:         fx.h.Cfg.RuntimeStaleSeconds,
		}
		owner, err := fx.h.DB.GetRunMCPScope(t.Context(), identity)
		if err != nil {
			t.Fatalf("load live owner: %v", err)
		}
		api := fx.h.workspaceToolAPI(identity, owner)
		if _, readErr := api(t.Context(), http.MethodGet, "/projects", nil); readErr != nil {
			t.Fatalf("initial workspace API read: %v", readErr)
		}
		if _, cancelErr := fx.pool.Exec(t.Context(), `UPDATE task SET cancel_requested_at = now() WHERE id = $1`, fx.taskID); cancelErr != nil {
			t.Fatalf("request cancellation: %v", cancelErr)
		}
		_, err = api(t.Context(), http.MethodPatch, "/projects/"+uuidString(fx.env.Project.ID), map[string]any{"name": "must-not-write"})
		if err == nil || !strings.Contains(err.Error(), "run authorization expired") {
			t.Fatalf("mutation after cancellation error = %v", err)
		}
		project, err := fx.q.GetProject(t.Context(), fx.env.Project.ID)
		if err != nil {
			t.Fatal(err)
		}
		if project.Name == "must-not-write" {
			t.Fatal("workspaceToolAPI allowed mutation after the run was cancelled")
		}
	})
}
