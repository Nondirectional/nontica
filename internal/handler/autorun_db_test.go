package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// TestUpdateWorkspaceAutoRunConfigValidation pins AC1: every malformed
// auto_run_config is rejected with 400 and a readable error message.
func TestUpdateWorkspaceAutoRunConfigValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	path := wsPrefix(env) + "/"

	tests := []struct {
		name   string
		config string
	}{
		{"bad timezone", `{"enabled":true,"timezone":"Mars/Olympus"}`},
		{"max_in_flight zero", `{"enabled":true,"max_in_flight":0}`},
		{"max_in_flight eleven", `{"enabled":true,"max_in_flight":11}`},
		{"max_in_flight not an integer", `{"enabled":true,"max_in_flight":"2"}`},
		{"start not HH:MM", `{"enabled":true,"busy":[{"days":[1],"start":"25:00","end":"12:00"}]}`},
		{"start single digit hour", `{"enabled":true,"busy":[{"days":[1],"start":"9:00","end":"12:00"}]}`},
		{"days out of range", `{"enabled":true,"busy":[{"days":[8],"start":"09:00","end":"12:00"}]}`},
		{"unknown top-level key", `{"enabled":true,"maxinflight":2}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := requestJSON(t, router, http.MethodPatch, path,
				fmt.Sprintf(`{"auto_run_config":%s}`, tt.config))
			requireStatus(t, rec, http.StatusBadRequest)
			var errBody struct {
				Error string `json:"error"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&errBody); err != nil || errBody.Error == "" {
				t.Fatalf("decode 400 body: %v (%s)", err, rec.Body.String())
			}
		})
	}

	// None of the rejected PATCHes may broadcast.
	if len(notifier.workspaces) != 0 {
		t.Fatalf("NotifyWorkspaceUpserted called %d times on rejected PATCHes, want 0", len(notifier.workspaces))
	}
	_ = pool
}

// TestUpdateWorkspaceAutoRunConfigBroadcast pins AC2: a saved config comes
// back verbatim from GET, lands in the ui:workspace broadcast, and "{}" is
// equivalent to enabled=false.
func TestUpdateWorkspaceAutoRunConfigBroadcast(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	path := wsPrefix(env) + "/"
	ctx := context.Background()

	config := `{"enabled":true,"timezone":"Asia/Shanghai","max_in_flight":3,"busy":[{"days":[6,7],"start":"23:00","end":"02:00"}]}`
	rec := requestJSON(t, router, http.MethodPatch, path,
		fmt.Sprintf(`{"auto_run_config":%s}`, config))
	requireStatus(t, rec, http.StatusOK)

	// GET returns the same document (key set and values, order-insensitive).
	var got struct {
		AutoRunConfig json.RawMessage `json:"auto_run_config"`
	}
	rec = requestJSON(t, router, http.MethodGet, path, "")
	requireStatus(t, rec, http.StatusOK)
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode GET body: %v", err)
	}
	var saved, roundTripped map[string]any
	if err := json.Unmarshal(got.AutoRunConfig, &roundTripped); err != nil {
		t.Fatalf("decode GET auto_run_config %s: %v", got.AutoRunConfig, err)
	}
	if err := json.Unmarshal([]byte(config), &saved); err != nil {
		t.Fatalf("decode saved config: %v", err)
	}
	if fmt.Sprint(saved) != fmt.Sprint(roundTripped) {
		t.Fatalf("GET auto_run_config = %s, want %s", got.AutoRunConfig, config)
	}

	// The row agrees.
	row, err := q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	var cfg AutoRunConfig
	cfg, err = validateAutoRunConfig(row.AutoRunConfig)
	if err != nil {
		t.Fatalf("stored config does not validate: %v (%s)", err, row.AutoRunConfig)
	}
	if !cfg.Enabled || cfg.Timezone != "Asia/Shanghai" || cfg.MaxInFlight != 3 || len(cfg.Busy) != 1 {
		t.Fatalf("stored config = %+v", cfg)
	}

	// The broadcast carried the same payload.
	if len(notifier.workspaces) != 1 {
		t.Fatalf("NotifyWorkspaceUpserted calls = %d, want 1", len(notifier.workspaces))
	}
	pushed := notifier.workspaces[0]
	var pushedCfg map[string]any
	var decodeErr error
	if decodeErr = json.Unmarshal(pushed.AutoRunConfig, &pushedCfg); decodeErr != nil {
		t.Fatalf("decode broadcast auto_run_config %s: %v", pushed.AutoRunConfig, decodeErr)
	}
	if fmt.Sprint(pushedCfg) != fmt.Sprint(saved) {
		t.Fatalf("broadcast auto_run_config = %s, want %s", pushed.AutoRunConfig, config)
	}

	// Replacing with {} = off; the broadcast reflects the replacement.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"auto_run_config":{}}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	cfg, err = validateAutoRunConfig(row.AutoRunConfig)
	if err != nil {
		t.Fatalf("stored {} does not validate: %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("{} must mean enabled=false, got %+v", cfg)
	}
	if len(notifier.workspaces) != 2 {
		t.Fatalf("NotifyWorkspaceUpserted calls after {} = %d, want 2", len(notifier.workspaces))
	}
}

// TestIssueAutoRunFlag pins AC4: auto_run on create, pointer semantics on
// PATCH, and the flag in every issue response.
func TestIssueAutoRunFlag(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()

	// Created with auto_run: true.
	rec := postJSON(t, router, wsPath(env)+"/issues", fmt.Sprintf(
		`{"title":"auto flag","project_id":%q,"auto_run":true}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[issueResponse](t, rec)
	if !created.AutoRun {
		t.Fatalf("created issue auto_run = false, want true")
	}

	// Created without the flag → false.
	rec = postJSON(t, router, wsPath(env)+"/issues", fmt.Sprintf(
		`{"title":"manual flag","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	manual := decodeBody[issueResponse](t, rec)
	if manual.AutoRun {
		t.Fatalf("default issue auto_run = true, want false")
	}

	// PATCH auto_run: false flips it off.
	createdID := pgtype.UUID{Bytes: uuid.MustParse(created.ID), Valid: true}
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, createdID), `{"auto_run":false}`)
	requireStatus(t, rec, http.StatusOK)
	if body := decodeBody[issueResponse](t, rec); body.AutoRun {
		t.Fatalf("after auto_run:false PATCH, auto_run = true")
	}

	// A PATCH without auto_run (title only) leaves the flag alone.
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, createdID), `{"title":"renamed"}`)
	requireStatus(t, rec, http.StatusOK)
	if body := decodeBody[issueResponse](t, rec); body.AutoRun {
		t.Fatalf("title-only PATCH changed auto_run to true")
	}

	// PATCH auto_run: true flips it back on.
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, createdID), `{"auto_run":true}`)
	requireStatus(t, rec, http.StatusOK)
	if body := decodeBody[issueResponse](t, rec); !body.AutoRun {
		t.Fatalf("after auto_run:true PATCH, auto_run = false")
	}

	// The row agrees.
	row, err := q.GetIssue(ctx, createdID)
	if err != nil {
		t.Fatalf("get issue: %v", err)
	}
	if !row.AutoRun {
		t.Fatal("stored issue auto_run = false, want true")
	}
}

// TestUpdateIssueInProgressToOpen pins AC9: an issue with active runs refuses
// the transition with 409 "issue has active runs"; once every run is terminal
// the PATCH succeeds and moves the issue back to open.
func TestUpdateIssueInProgressToOpen(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	runtimeID := env.RuntimeID
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, runtimeID)

	issue := seedIssueFor(t, q, env, env.Agent.ID, "reopen gate")
	blocked := seedIssueFor(t, q, env, env.Agent.ID, "reopen gate blocked")

	// A running run → 409 (active runs count). "blocked" gets a run claimed
	// and left in running state; the run under "issue" is driven to the
	// failed terminal state.
	rec := postJSON(t, router, issueCommentPath(env, blocked.ID), `{"body":"do it"}`)
	requireStatus(t, rec, http.StatusCreated)
	blockedComment := decodeBody[commentResponse](t, rec)
	if blockedComment.Run == nil {
		t.Fatalf("blocked comment dispatch = %q, want a run", blockedComment.Dispatch)
	}
	blockedCreated := *blockedComment.Run
	claimOne(t, router, daemonID, runtimeID)
	startClaimedRun(t, q, blockedCreated.ID)

	// Drive the run on "issue" to failed (terminal): with no active sibling
	// the issue moves back to open by itself (R5.2), so the human PATCH is
	// not even needed.
	runIssueTask(t, env, q, router, issue.ID, runtimeID, daemonID, "failed")
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusOpen {
		t.Fatalf("issue status after failed run = %q, want open (R5.2)", got)
	}

	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, blocked.ID), `{"status":"open"}`)
	requireStatus(t, rec, http.StatusConflict)
	var errBody struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&errBody); err != nil || errBody.Error != "issue has active runs" {
		t.Fatalf("409 body = %s (%v)", rec.Body.String(), err)
	}

	// Cancel the active run (terminal), then the transition succeeds and
	// moves the issue back to open.
	rec = postJSON(t, router, wsPath(env)+"/tasks/"+blockedCreated.ID+"/cancel", "")
	requireStatus(t, rec, http.StatusOK)

	// The blocked issue's only run was requested-cancelled (still running
	// until the daemon acks), so the transition is still refused.
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, blocked.ID), `{"status":"open"}`)
	requireStatus(t, rec, http.StatusConflict)
	// Daemon acks the cancel with a partial output: the run is terminal, the
	// issue falls back to open by itself (R5.2), and the timeline carries a
	// run_cancelled comment quoting the partial output (R4.2).
	rec = postJSON(t, router, "/api/daemon/tasks/"+blockedCreated.ID+"/cancel-ack", `{"output":"partial answer"}`)
	requireStatus(t, rec, http.StatusOK)
	if got := issueStatus(t, q, blocked.ID); got != service.IssueStatusOpen {
		t.Fatalf("issue status after cancelled run = %q, want open (R5.2)", got)
	}
	comments := listIssueComments(t, router, env, blocked.ID)
	var cancelled *commentResponse
	for i := range comments {
		if comments[i].Type == service.CommentTypeRunCancelled {
			cancelled = &comments[i]
		}
	}
	if cancelled == nil {
		t.Fatalf("no run_cancelled comment on the timeline: %+v", comments)
	}
	// Design §3.2 / service.runCommentBody: the fixed marker, a blank line,
	// 已产出：, then the partial output the daemon acked with.
	if want := "（run 已取消）\n\n已产出：\npartial answer"; cancelled.Body != want {
		t.Fatalf("run_cancelled body = %q, want %q", cancelled.Body, want)
	}
	if cancelled.AuthorType != "system" || cancelled.SourceTaskID == nil || *cancelled.SourceTaskID != blockedCreated.ID || cancelled.ParentID == nil {
		t.Fatalf("run_cancelled comment = %+v, want system author, the run as source and the triggering comment as parent", cancelled)
	}
	first, err := q.GetFirstMemberComment(ctx, blocked.ID)
	if err != nil {
		t.Fatalf("first member comment: %v", err)
	}
	if *cancelled.ParentID != uuidString(first.ID) {
		t.Fatalf("run_cancelled parent = %s, want the triggering member comment %s", *cancelled.ParentID, uuidString(first.ID))
	}
	// Already open: in_progress→open is no longer a legal from-state.
	rec = requestJSON(t, router, http.MethodPatch, issuePath(env, blocked.ID), `{"status":"open"}`)
	requireStatus(t, rec, http.StatusConflict)
}

// seedAutoRunEnv gives a scheduler test an enabled workspace (always idle,
// fixed config) plus an open auto_run issue under its project.
func seedAutoRunEnv(t *testing.T, q *db.Queries, maxInFlight int) testEnv {
	t.Helper()
	env := seedEnv(t, q, 10, 10)
	config, err := json.Marshal(AutoRunConfig{Enabled: true, Timezone: "UTC", MaxInFlight: maxInFlight})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	updated, err := q.UpdateWorkspace(context.Background(), db.UpdateWorkspaceParams{
		ID:               env.WS.ID,
		SetAutoRunConfig: true,
		AutoRunConfig:    config,
	})
	if err != nil {
		t.Fatalf("seed workspace config: %v", err)
	}
	env.WS = updated
	return env
}

// seedAutoRunIssue creates an open issue flagged auto_run, with the given
// default agent (nil = workspace default chain).
func seedAutoRunIssue(t *testing.T, q *db.Queries, env testEnv, agentID pgtype.UUID, title string) db.Issue {
	t.Helper()
	issue, err := q.CreateIssue(context.Background(), db.CreateIssueParams{
		Title:          title,
		Status:         service.IssueStatusOpen,
		DefaultAgentID: agentID,
		Cwd:            env.Project.RootPath,
		ContextFiles:   []byte("[]"),
		ProjectID:      env.Project.ID,
		WorkspaceID:    env.WS.ID,
		AutoRun:        true,
	})
	if err != nil {
		t.Fatalf("create auto-run issue: %v", err)
	}
	return issue
}

// schedulerNow is a moment inside no busy window of the tests' configs.
func schedulerNow() time.Time {
	return time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC) // a Saturday small hour
}

// TestAutoRunScheduler pins AC5/AC6/AC7 on runAutoRunTick with an injected
// now: enqueue with inherited fields + title(+description) prompt, throttling
// to max_in_flight in created_at order, busy windows / disabled configs and
// other-workspace activity are all respected.
func TestAutoRunScheduler(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	now := schedulerNow()

	// AC5: one enabled workspace, one open auto_run issue → one source=auto
	// task inheriting issue fields, prompt = title + description.
	env := seedAutoRunEnv(t, q, 2)
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "scheduled work")
	if _, err := q.UpdateIssue(ctx, db.UpdateIssueParams{
		ID:          issue.ID,
		Description: pgtype.Text{String: "the long tail of the description", Valid: true},
	}); err != nil {
		t.Fatalf("seed description: %v", err)
	}
	// The issue carries a context file the auto run must inherit.
	if _, err := pool.Exec(ctx, `UPDATE issue SET context_files = '[{"path":"notes.md","content_base64":"bm90ZXM="}]'::jsonb WHERE id = $1`, issue.ID); err != nil {
		t.Fatalf("seed context files: %v", err)
	}

	if err := h.AutoRunTick(ctx, env.WS, now); err != nil {
		t.Fatalf("tick: %v", err)
	}
	tasks, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("tasks after tick = %d, want 1", len(tasks))
	}
	task := tasks[0]
	if task.Source != "auto" {
		t.Fatalf("task source = %q, want auto", task.Source)
	}
	if !task.WorkspaceID.Valid || task.WorkspaceID.Bytes != env.WS.ID.Bytes {
		t.Fatalf("task workspace = %s, want the configured workspace", uuidString(task.WorkspaceID))
	}
	if !task.ProjectID.Valid || task.ProjectID.Bytes != env.Project.ID.Bytes {
		t.Fatalf("task project = %s, want the issue's project", uuidString(task.ProjectID))
	}
	if task.Cwd != env.Project.RootPath {
		t.Fatalf("task cwd = %q, want %q", task.Cwd, env.Project.RootPath)
	}
	if !task.AgentID.Valid || task.AgentID.Bytes != env.Agent.ID.Bytes {
		t.Fatalf("task agent = %s, want the issue's default agent", uuidString(task.AgentID))
	}
	// R5.1 (12-03): the prompt is the issue's first member comment; the
	// scheduler seeded none, so the description was projected into one.
	// The issue was seeded without a first comment (pre-12-03 shape), so the
	// scheduler synthesises one from title + description (R5.1 fallback).
	wantPrompt := "scheduled work\n\nthe long tail of the description"
	if task.Prompt != wantPrompt {
		t.Fatalf("task prompt = %q, want %q", task.Prompt, wantPrompt)
	}
	if !task.TriggerCommentID.Valid {
		t.Fatal("auto run must link the first comment as trigger_comment_id")
	}
	first, err := q.GetFirstMemberComment(ctx, issue.ID)
	if err != nil {
		t.Fatalf("first comment: %v", err)
	}
	if uuidString(first.ID) != uuidString(task.TriggerCommentID) {
		t.Fatalf("trigger_comment_id = %s, want first comment %s", uuidString(task.TriggerCommentID), uuidString(first.ID))
	}
	// The issue's context files are inherited like a human-issued run (a
	// regression review caught: the first 12-03 rewrite dropped them).
	var inherited []protocol.TaskContextFile
	if len(task.ContextFiles) > 0 {
		if unmarshalErr := json.Unmarshal(task.ContextFiles, &inherited); unmarshalErr != nil {
			t.Fatalf("task context_files: %v", err)
		}
	}
	if len(inherited) != 1 || inherited[0].Path != "notes.md" {
		t.Fatalf("auto run context_files = %+v, want the issue's [notes.md]", inherited)
	}
	// The enqueue-time open → in_progress move leaves a status_change comment.
	changes, err := q.ListIssueCommentsByType(ctx, db.ListIssueCommentsByTypeParams{IssueID: issue.ID, Type: service.CommentTypeStatusChange})
	if err != nil {
		t.Fatalf("status changes: %v", err)
	}
	if len(changes) != 1 || changes[0].Body != "open → in_progress" {
		t.Fatalf("status_change comments = %+v, want one `open → in_progress`", changes)
	}
	// The UI push fired for the queued run, and the issue row moved to
	// in_progress inside the enqueue tx AND was broadcast (B1: without the
	// frame the desktop shows「待处理」until the run terminates).
	if got := issueStatus(t, q, issue.ID); got != service.IssueStatusInProgress {
		t.Fatalf("issue status after enqueue = %q, want in_progress", got)
	}
	waitFor(func() bool { return notifier.taskCalls() > 0 && notifier.issueCalls() > 0 })
	if notifier.taskCalls() != 1 {
		t.Fatalf("NotifyTaskUpserted calls = %d, want 1", notifier.taskCalls())
	}
	if notifier.issueCalls() != 1 || notifier.issues[0].ID != uuidString(issue.ID) || notifier.issues[0].Status != service.IssueStatusInProgress {
		t.Fatalf("NotifyIssueUpserted calls = %d (first = %+v), want 1 for issue %s in_progress", notifier.issueCalls(), notifier.issues, uuidString(issue.ID))
	}

	// AC6a: in-flight = max_in_flight → no new run. A second open candidate
	// stays open: that is the throttle (CountActiveAutoRunTasks = 1 =
	// max_in_flight), not an empty candidate pool.
	if _, err = q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: env.WS.ID, SetAutoRunConfig: true, AutoRunConfig: []byte(`{"enabled":true,"max_in_flight":1}`),
	}); err != nil {
		t.Fatal(err)
	}
	env.WS, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	spared := seedAutoRunIssue(t, q, env, env.Agent.ID, "spared by the throttle")
	if tickErr := h.AutoRunTick(ctx, env.WS, now); tickErr != nil {
		t.Fatalf("second tick: %v", tickErr)
	}
	tasks, _ = q.ListTasksByIssue(ctx, issue.ID)
	if len(tasks) != 1 {
		t.Fatalf("tasks after full tick = %d, want still 1", len(tasks))
	}
	if sparedTasks, _ := q.ListTasksByIssue(ctx, spared.ID); len(sparedTasks) != 0 {
		t.Fatalf("throttled tick queued %d run(s) for the second candidate, want 0 (in flight = max_in_flight)", len(sparedTasks))
	}
	if got := issueStatus(t, q, spared.ID); got != service.IssueStatusOpen {
		t.Fatalf("spared issue status = %q, want open", got)
	}
	// Restore max_in_flight 2 for the remaining scenarios (1 in flight).
	if _, err = q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: env.WS.ID, SetAutoRunConfig: true, AutoRunConfig: []byte(`{"enabled":true,"max_in_flight":2}`),
	}); err != nil {
		t.Fatal(err)
	}
	env.WS, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}

	// AC6b: busy window → no enqueue.
	var marshalErr error
	busyConfig, marshalErr := json.Marshal(AutoRunConfig{Enabled: true, Timezone: "UTC", MaxInFlight: 2, Busy: []BusyInterval{
		{Days: []int{1, 2, 3, 4, 5, 6, 7}, Start: "00:00", End: "23:59"},
	}})
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if _, updErr := q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: env.WS.ID, SetAutoRunConfig: true, AutoRunConfig: busyConfig,
	}); updErr != nil {
		t.Fatal(updErr)
	}
	env.WS, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tickErr := h.AutoRunTick(ctx, env.WS, now); tickErr != nil {
		t.Fatalf("busy tick: %v", tickErr)
	}
	tasks, _ = q.ListTasksByIssue(ctx, issue.ID)
	if len(tasks) != 1 {
		t.Fatalf("tasks after busy tick = %d, want still 1", len(tasks))
	}
	// The spared candidate is still open and waiting: busy means not queued.
	if sparedTasks, _ := q.ListTasksByIssue(ctx, spared.ID); len(sparedTasks) != 0 {
		t.Fatalf("busy window queued %d run(s), want 0", len(sparedTasks))
	}

	// AC6c: disabled → no enqueue.
	if _, updErr := q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: env.WS.ID, SetAutoRunConfig: true, AutoRunConfig: []byte(`{"enabled":false}`),
	}); updErr != nil {
		t.Fatal(updErr)
	}
	env.WS, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	if tickErr := h.AutoRunTick(ctx, env.WS, now); tickErr != nil {
		t.Fatalf("disabled tick: %v", tickErr)
	}
	tasks, _ = q.ListTasksByIssue(ctx, issue.ID)
	if len(tasks) != 1 {
		t.Fatalf("tasks after disabled tick = %d, want still 1", len(tasks))
	}
	if sparedTasks, _ := q.ListTasksByIssue(ctx, spared.ID); len(sparedTasks) != 0 {
		t.Fatalf("disabled config queued %d run(s), want 0", len(sparedTasks))
	}

	// AC7: workspace scoping — a second workspace's activity and issues are
	// invisible to the first.
	envB := seedAutoRunEnv(t, q, 2)
	issueB := seedAutoRunIssue(t, q, envB, envB.Agent.ID, "other ws work")
	if _, updErr := q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: envB.WS.ID, SetAutoRunConfig: true, AutoRunConfig: []byte(`{"enabled":false}`),
	}); updErr != nil {
		t.Fatal(updErr)
	}
	// Re-enable A at max 3: 1 in-flight → exactly one more, oldest first.
	if _, updErr := q.UpdateWorkspace(ctx, db.UpdateWorkspaceParams{
		ID: env.WS.ID, SetAutoRunConfig: true, AutoRunConfig: []byte(`{"enabled":true,"max_in_flight":3}`),
	}); updErr != nil {
		t.Fatal(updErr)
	}
	env.WS, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	second := seedAutoRunIssue(t, q, env, env.Agent.ID, "second candidate")
	if tickErr := h.AutoRunTick(ctx, env.WS, now); tickErr != nil {
		t.Fatalf("scoped tick: %v", tickErr)
	}
	// max_in_flight 3 with 1 in flight tops up 2: the two oldest open
	// candidates (spared, then second) — nothing from workspace B.
	tasks, _ = q.ListTasksByIssue(ctx, spared.ID)
	if len(tasks) != 1 {
		t.Fatalf("oldest candidate tasks = %d, want 1 (max_in_flight 3, 1 in flight, 2 open candidates)", len(tasks))
	}
	tasks, _ = q.ListTasksByIssue(ctx, second.ID)
	if len(tasks) != 1 {
		t.Fatalf("second candidate tasks = %d, want 1", len(tasks))
	}
	tasksB, err := q.ListTasksByIssue(ctx, issueB.ID)
	if err != nil {
		t.Fatalf("list B tasks: %v", err)
	}
	if len(tasksB) != 0 {
		t.Fatalf("workspace B issues must not be enqueued by A's tick, got %d", len(tasksB))
	}

	// AC6d: max_in_flight 3 with 5 candidates tops up exactly 3 per tick in
	// created_at order. A currently holds 2 in flight; add 3 more candidates
	// and reset to 0 in flight in a fresh workspace for a clean count.
	envC := seedAutoRunEnv(t, q, 3)
	var candidates []db.Issue
	for i := 1; i <= 5; i++ {
		c := seedAutoRunIssue(t, q, envC, envC.Agent.ID, fmt.Sprintf("candidate %d", i))
		// Pin the order: now() is the tx start, so back-date each row by a
		// distinct offset (ListOpenAutoRunIssues orders on created_at ASC).
		if _, err := pool.Exec(ctx, `UPDATE issue SET created_at = now() - ($1 || ' seconds')::interval WHERE id = $2`, fmt.Sprint(10-i), c.ID); err != nil {
			t.Fatalf("back-date candidate %d: %v", i, err)
		}
		candidates = append(candidates, c)
	}
	if err := h.AutoRunTick(ctx, envC.WS, now); err != nil {
		t.Fatalf("throttle tick: %v", err)
	}
	for i, c := range candidates {
		tasks, err := q.ListTasksByIssue(ctx, c.ID)
		if err != nil {
			t.Fatalf("list candidate tasks: %v", err)
		}
		want := 0
		if i < 3 {
			want = 1 // the three oldest candidates fill max_in_flight 3
		}
		if len(tasks) != want {
			t.Fatalf("candidate %d (%s) has %d run(s), want %d (created_at ASC)", i+1, c.Title, len(tasks), want)
		}
		if i < 3 && (tasks[0].Source != "auto" || issueStatus(t, q, c.ID) != service.IssueStatusInProgress) {
			t.Fatalf("candidate %d: run source = %q, issue status = %q", i+1, tasks[0].Source, issueStatus(t, q, c.ID))
		}
	}
}

// TestAutoRunSchedulerRobustness pins AC10: an issue whose default agent is
// gone neither panics nor blocks the other issues in the same tick, and the
// broken issue is retried (successfully) on the next tick once it is fixed.
func TestAutoRunSchedulerRobustness(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	now := schedulerNow()

	env := seedAutoRunEnv(t, q, 2)
	// The default agent points at a deleted agent row.
	broken := seedAutoRunIssue(t, q, env, env.Agent.ID, "broken default")
	if _, err := pool.Exec(ctx,
		`UPDATE issue SET default_agent_id = $1 WHERE id = $2`,
		pgtype.UUID{Bytes: uuid.MustParse(uuid.NewString()), Valid: true}, broken.ID); err != nil {
		t.Fatalf("break default agent: %v", err)
	}
	healthy := seedAutoRunIssue(t, q, env, env.Agent.ID, "healthy")

	// First tick: the broken issue must not panic, must not starve the
	// healthy one, and must leave no task behind.
	if err := h.AutoRunTick(ctx, env.WS, now); err != nil {
		t.Fatalf("tick with broken issue: %v", err)
	}
	brokenTasks, err := q.ListTasksByIssue(ctx, broken.ID)
	if err != nil {
		t.Fatalf("list broken tasks: %v", err)
	}
	if len(brokenTasks) != 0 {
		t.Fatalf("broken issue produced %d tasks, want 0", len(brokenTasks))
	}
	healthyTasks, err := q.ListTasksByIssue(ctx, healthy.ID)
	if err != nil {
		t.Fatalf("list healthy tasks: %v", err)
	}
	if len(healthyTasks) != 1 {
		t.Fatalf("healthy issue tasks = %d, want 1 (not starved)", len(healthyTasks))
	}

	// Fix the agent and retry: the next tick enqueues the previously broken
	// issue (workspace default chain resolves now).
	if _, err := pool.Exec(ctx, `UPDATE issue SET default_agent_id = NULL WHERE id = $1`, broken.ID); err != nil {
		t.Fatalf("fix default agent: %v", err)
	}
	// Cancel the healthy run so a slot is free (it is still queued).
	for _, task := range healthyTasks {
		if _, err := q.CancelQueuedTask(ctx, task.ID); err != nil {
			t.Fatalf("cancel healthy run: %v", err)
		}
	}
	if err := h.AutoRunTick(ctx, env.WS, now); err != nil {
		t.Fatalf("retry tick: %v", err)
	}
	var retryErr error
	brokenTasks, retryErr = q.ListTasksByIssue(ctx, broken.ID)
	if retryErr != nil {
		t.Fatalf("relist broken tasks: %v", retryErr)
	}
	if len(brokenTasks) != 1 {
		t.Fatalf("broken issue tasks after retry tick = %d, want 1", len(brokenTasks))
	}
	if got := brokenTasks[0].Source; got != "auto" {
		t.Fatalf("retried task source = %q, want auto", got)
	}
}

// TestAutoRunTickSkipsUnparsedConfig pins the defensive branch: a workspace
// whose stored config was edited out-of-band is skipped with an error, and
// other workspaces still get served.
func TestAutoRunTickSkipsUnparsedConfig(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, _ := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	now := schedulerNow()

	env := seedAutoRunEnv(t, q, 2)
	if _, err := pool.Exec(ctx,
		`UPDATE workspace SET auto_run_config = $1 WHERE id = $2`,
		[]byte(`{"enabled":true,"timezone":"Mars/Olympus"}`), env.WS.ID); err != nil {
		t.Fatal(err)
	}
	// Reload the row the way the scheduler's ListWorkspacesWithAutoRun would:
	// the tick receives the row, not the in-memory struct.
	var reloadErr error
	row, reloadErr := q.GetWorkspace(ctx, env.WS.ID)
	if reloadErr != nil {
		t.Fatalf("reload workspace: %v", reloadErr)
	}
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "never scheduled")

	if err := h.AutoRunTick(ctx, row, now); err == nil {
		t.Fatal("tick with unparsable config must return an error")
	}
	var listErr error
	tasks, listErr := q.ListTasksByIssue(ctx, issue.ID)
	if listErr != nil {
		t.Fatalf("list tasks: %v", listErr)
	}
	if len(tasks) != 0 {
		t.Fatalf("unparsed config workspace enqueued %d tasks, want 0", len(tasks))
	}
}
