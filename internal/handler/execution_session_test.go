package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

func TestCodexSessionCheckpointsAndManualRestart(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ws := wsPrefix(env)
	ctx := t.Context()
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "test", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, router, ws+"/conversations", fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(a.ID)))
	requireStatus(t, rec, http.StatusCreated)
	conv := decodeBody[conversationResponse](t, rec)
	route := ws + "/conversations/" + conv.ID
	status := func() executionSessionResponse {
		t.Helper()
		got := getJSON(t, router, route+"/session")
		requireStatus(t, got, 200)
		if strings.Contains(got.Body.String(), "thread_id") {
			t.Fatal("opaque thread identifier leaked")
		}
		return decodeBody[executionSessionResponse](t, got)
	}
	if s := status(); s.Provider != "codex" || s.State != "fresh" || s.Generation != 1 || s.RuntimeID != nil {
		t.Fatalf("new session %+v", s)
	}
	foreign := seedEnv(t, q, 1, 1)
	requireStatus(t, getJSON(t, router, wsPrefix(foreign)+"/conversations/"+conv.ID+"/session"), 404)
	send := func() taskResponse {
		t.Helper()
		got := postJSON(t, router, route+"/messages", `{"prompt":"go"}`)
		requireStatus(t, got, 201)
		return decodeBody[taskResponse](t, got)
	}
	claim := func(sessions bool) []protocol.ClaimedTask {
		t.Helper()
		caps := []string{protocol.CapabilityCodex}
		if sessions {
			caps = append(caps, protocol.CapabilityCodexSessions)
		}
		got := postBody(t, router, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{DaemonID: rt.DaemonID, RuntimeIDs: []string{uuidString(rt.ID)}, Capabilities: caps, MaxTasks: 1})
		requireStatus(t, got, 200)
		return decodeBody[protocol.ClaimTasksResponse](t, got).Tasks
	}
	restart := func(generation int, want int) {
		t.Helper()
		got := postJSON(t, router, route+"/session/restart", fmt.Sprintf(`{"generation":%d}`, generation))
		requireStatus(t, got, want)
	}
	first := send()
	if first.Provider != "codex" || first.SessionGeneration != 1 || len(claim(false)) != 0 {
		t.Fatal("legacy daemon was offered a persistent task")
	}
	restart(1, 409)
	runs := claim(true)
	if len(runs) != 1 || runs[0].ID != first.ID || runs[0].CodexThreadState != "fresh" {
		t.Fatalf("claim %+v", runs)
	}
	startClaimedRun(t, q, first.ID)
	path := "/api/daemon/tasks/" + first.ID
	req := protocol.CodexThreadRequest{RuntimeID: runs[0].RuntimeID, DispatchedAt: runs[0].DispatchedAt, SessionGeneration: 1, ThreadID: "thread-a"}
	checkpoint := func(state string, want int) {
		t.Helper()
		req.State = state
		requireStatus(t, postBody(t, router, path+"/codex-thread", req), want)
	}
	checkpoint("confirmed", 409)
	req.SessionGeneration = 2
	checkpoint("candidate", 409)
	req.SessionGeneration = 1
	req.DispatchedAt = "2026-01-01T00:00:00Z"
	checkpoint("candidate", 409)
	req.DispatchedAt = runs[0].DispatchedAt
	req.ThreadID = "../session.jsonl"
	checkpoint("candidate", 400)
	req.ThreadID = "thread-a"
	checkpoint("candidate", 204)
	checkpoint("submitted", 204)
	checkpoint("submitted", 204)
	checkpoint("candidate", 409)
	checkpoint("confirmed", 204)
	checkpoint("submitted", 409)
	firstID, err := parseUUID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The daemon might die here, before recording the terminal result.
	if _, err = q.CreateRetryTask(ctx, firstID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("replayed submitted input: %v", err)
	}
	requireStatus(t, postJSON(t, router, path+"/context_usage", `{"tokens":10,"context_window":20}`), 200)
	restart(1, 409)
	for range 2 {
		requireStatus(t, postJSON(t, router, path+"/complete", `{"output":"first answer"}`), 200)
	}
	checkpoint("confirmed", 204)
	checkpoint("lost", 409)
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET status='offline' WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	second := send()
	if s := status(); s.BlockedReason != "original_runtime_offline" || s.RuntimeID == nil || *s.RuntimeID != uuidString(rt.ID) || len(claim(true)) != 0 {
		t.Fatalf("offline %+v", s)
	}
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET status='online',last_seen_at=now() WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	runs = claim(true)
	if len(runs) != 1 || runs[0].ID != second.ID || runs[0].CodexThreadID != "thread-a" || runs[0].CodexThreadState != "confirmed" {
		t.Fatalf("resume %+v", runs)
	}
	startClaimedRun(t, q, second.ID)
	path = "/api/daemon/tasks/" + second.ID
	req.DispatchedAt = runs[0].DispatchedAt
	// The direct lost report never reached the server. The durable terminal
	// payload carries its checkpoint on the first try and every replay.
	failure := protocol.TaskFailRequest{Error: "history gone", FailureReason: "session_unrecoverable", CodexThread: &req}
	req.State = "submitted"
	requireStatus(t, postBody(t, router, path+"/fail", failure), 400)
	req.State = "lost"
	req.SessionGeneration = 2
	requireStatus(t, postBody(t, router, path+"/fail", failure), 409)
	req.SessionGeneration = 1
	for range 2 {
		requireStatus(t, postBody(t, router, path+"/fail", failure), 200)
	}
	if s := status(); s.BlockedReason != "session_unrecoverable" {
		t.Fatalf("missing history %+v", s)
	}
	requireStatus(t, postJSON(t, router, route+"/messages", `{"prompt":"blocked"}`), 409)
	restart(1, 200)
	restart(1, 409)
	checkpoint("lost", 409)
	requireStatus(t, postBody(t, router, path+"/fail", failure), 200)
	if s := status(); s.Generation != 2 || s.RuntimeID != nil || s.State != "fresh" {
		t.Fatalf("restart %+v", s)
	}
	cid, err := parseUUID(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	late := postJSON(t, router, path+"/context_usage", `{"tokens":20,"context_window":20}`)
	requireStatus(t, late, 200)
	if decodeBody[protocol.ReportContextUsageResponse](t, late).Stored {
		t.Fatal("accepted usage from prior generation")
	}
	row, err := q.GetConversation(ctx, cid)
	if err != nil || row.ContextTokens.Valid || row.ContextWindow.Valid || !row.ContextSampledAt.Valid {
		t.Fatalf("stale context after restart: %v %v", row.ContextTokens, err)
	}
	history, err := q.ListConversationTasks(ctx, cid)
	if err != nil || len(history) != 2 || !strings.Contains(string(history[0].Result), "first answer") {
		t.Fatalf("history lost (%d) %v", len(history), err)
	}
	third := send()
	if third.SessionGeneration != 2 {
		t.Fatalf("new turn %+v", third)
	}
}

func TestCodexIssueSessionAndAutoAfterSwitch(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := t.Context()
	nino, _, err := h.ensureNino(ctx, env.WS.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE agent SET provider='codex' WHERE id=$1`, nino.ID); err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, nino.ID, "issue")
	task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: nino.ID, WorkspaceID: env.WS.ID, ProjectID: env.Project.ID, IssueID: issue.ID, Source: "api", Prompt: "test", Cwd: env.Project.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	path := wsPrefix(env) + "/issues/" + uuidString(issue.ID) + "/sessions/" + uuidString(nino.ID)
	requireStatus(t, getJSON(t, router, path), 200)
	requireStatus(t, postJSON(t, router, path+"/restart", `{"generation":1}`), 409)
	if _, err = pool.Exec(ctx, `UPDATE agent SET provider='pi' WHERE id=$1`, nino.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = q.CancelQueuedTask(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE issue SET auto_run=true WHERE id=$1`, issue.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{"enabled":true}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	autoRT := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"first"}]`))
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true WHERE id=$1`, autoRT.ID); err != nil {
		t.Fatal(err)
	}
	resumed, autoErr := h.EnqueueAutoRun(ctx, env.WS, issue)
	if autoErr != nil || resumed.Provider != "codex" || resumed.Source != "auto" || resumed.ExecutionSessionID != task.ExecutionSessionID {
		t.Fatalf("automatic task crossed providers: %+v %v", resumed, autoErr)
	}
	if _, err = q.CancelQueuedTask(ctx, resumed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO issue_context_usage(issue_id,agent_id,context_tokens,context_window) VALUES($1,$2,7200,8000),($1,$3,100,200)`, issue.ID, nino.ID, env.Agent.ID); err != nil {
		t.Fatal(err)
	}
	restart := postJSON(t, router, path+"/restart", `{"generation":1}`)
	requireStatus(t, restart, 200)
	stamp := decodeBody[executionSessionResponse](t, restart).ContextResetAt
	samples, err := q.ListIssueContextUsage(ctx, issue.ID)
	if err != nil || len(samples) != 2 || stamp == "" {
		t.Fatalf("missing reset: %s %v %v", stamp, samples, err)
	}
	for _, u := range samples {
		if u.AgentID == nino.ID {
			if timestamp(u.ContextSampledAt) != stamp || u.ContextTokens.Valid || u.ContextWindow.Valid {
				t.Fatalf("stale usage: %+v", u)
			}
		} else if u.ContextTokens.Int64 != 100 {
			t.Fatal("another session was reset")
		}
	}
	s := decodeBody[executionSessionResponse](t, getJSON(t, router, path))
	if s.Provider != "codex" || s.Generation != 2 {
		t.Fatalf("wrong issue owner %+v", s)
	}
}

func TestIssueCommentExplicitModelRequiresCompatibleRun(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	issue := seedIssueFor(t, q, env, env.Agent.ID, "distinct models")
	post := func(model string) commentResponse {
		got := postJSON(t, router, issueCommentPath(env, issue.ID), fmt.Sprintf(`{"body":"next","model":%q}`, model))
		requireStatus(t, got, 201)
		return decodeBody[commentResponse](t, got)
	}
	first, second, again := post("vendor/one"), post("vendor/two"), post("vendor/two")
	if first.Run == nil || second.Run == nil || again.Run == nil || first.Run.ID == second.Run.ID || again.Run.ID != second.Run.ID || again.Dispatch != "coalesced" {
		t.Fatal("joined a run with a different model")
	}
}

func TestLostIssueSessionBlocksCoalescing(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	ctx := t.Context()
	env := seedEnv(t, q, 1, 1)
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "test", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, a.ID, "lost")
	path := issueCommentPath(env, issue.ID)
	queued := commentOn(t, router, env, issue.ID, "pending")
	if queued.Run == nil {
		t.Fatal("missing run")
	}
	id := parseUUIDMust(t, queued.Run.ID)
	if _, err = pool.Exec(ctx, `UPDATE execution_session SET thread_state='lost', thread_id='old',runtime_id=$1 WHERE issue_id=$2`, rt.ID, issue.ID); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, router, path, `{"body":"cannot join"}`)
	requireStatus(t, rec, http.StatusConflict)
	task, err := q.GetTask(ctx, id)
	if err != nil || strings.Contains(task.Prompt, "cannot join") || !strings.Contains(rec.Body.String(), "session_unrecoverable") {
		t.Fatalf("lost session accepted a comment: %v %s", err, task.Prompt)
	}
}

func TestSessionBlockedReasonUsesQueuedOverride(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := t.Context()
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"available"}]`))
	for _, tc := range []struct{ model, override, want string }{{"available", "missing", "model_unavailable"}, {"missing", "available", ""}} {
		a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: tc.model, RuntimeID: rt.ID, MaxConcurrentTasks: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, `UPDATE agent SET model=$1 WHERE id=$2`, tc.model, a.ID); err != nil {
			t.Fatal(err)
		}
		rec := postJSON(t, router, wsPrefix(env)+"/conversations", fmt.Sprintf(`{"project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(a.ID)))
		requireStatus(t, rec, http.StatusCreated)
		path := wsPrefix(env) + "/conversations/" + decodeBody[conversationResponse](t, rec).ID
		// An explicit override has to exist at enqueue. The catalog can
		// subsequently shrink while the turn waits on the original machine.
		setCatalog := func(raw string) {
			t.Helper()
			if updateErr := q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{ID: rt.ID, Models: []byte(raw)}); updateErr != nil {
				t.Fatal(updateErr)
			}
		}
		setCatalog(`[{"id":"available"},{"id":"missing"}]`)
		requireStatus(t, postJSON(t, router, path+"/messages", fmt.Sprintf(`{"prompt":"next","model":%q}`, tc.override)), 201)
		setCatalog(`[{"id":"available"}]`)
		s := decodeBody[executionSessionResponse](t, getJSON(t, router, path+"/session"))
		if s.BlockedReason != tc.want || s.Model == nil || *s.Model != tc.model {
			t.Fatalf("override %s got %+v", tc.override, s)
		}
	}
}

// Block a claimant and then a first context sample behind a real comment
// transaction. Neither may hold a child lock while waiting for the parent.
func TestIssueCommentSerializesClaimAndFirstSample(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	env := seedEnv(t, q, 1, 1)
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "test", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, a.ID, "concurrent comments")
	first := commentOn(t, router, env, issue.ID, "first")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	locked := db.New(tx)
	if _, err = locked.GetIssueForUpdate(ctx, db.GetIssueForUpdateParams{ID: issue.ID, WorkspaceID: env.WS.ID}); err != nil {
		t.Fatal(err)
	}
	claim := func() []db.Task {
		got, claimErr := h.Svc.ClaimTasksWithSessions(ctx, []string{uuidString(rt.ID)}, 1, 150, true)
		if claimErr != nil {
			t.Fatal(claimErr)
		}
		return got
	}
	if len(claim()) != 0 {
		t.Fatal("claimed through a locked issue")
	}
	active, err := locked.ListActiveRunsByIssueAgent(ctx, db.ListActiveRunsByIssueAgentParams{IssueID: issue.ID, AgentID: a.ID})
	if err != nil || len(active) != 1 || active[0].Status != "queued" {
		t.Fatalf("claim did not roll back: %v %v", active, err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/daemon/tasks/"+first.Run.ID+"/context_usage", strings.NewReader(`{"tokens":8,"context_window":900}`))
		router.ServeHTTP(rec, req)
		done <- rec
	}()
	for {
		var waiting bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case rec := <-done:
			t.Fatalf("sample did not wait: %s", rec.Body)
		case <-time.After(time.Millisecond * 5):
		}
	}
	comment, err := locked.InsertIssueComment(ctx, db.InsertIssueCommentParams{IssueID: issue.ID, AuthorType: service.CommentAuthorMember, Type: service.CommentTypeComment, Body: "other", Dispatch: service.CommentDispatchNone})
	if err != nil {
		t.Fatal(err)
	}
	_, next, err := h.dispatchComment(ctx, locked, env.WS, issue, comment, createCommentRequest{Body: "other", Model: "other"})
	if err != nil || next == nil || next.ID == active[0].ID {
		t.Fatalf("new turn: %v %v", next, err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	rec := <-done
	requireStatus(t, rec, 200)
	if !decodeBody[protocol.ReportContextUsageResponse](t, rec).Stored {
		t.Fatal("sample lost")
	}
	if got := claim(); len(got) != 1 || got[0].ID != active[0].ID {
		t.Fatal("failed to claim after commit")
	}
}

func TestRestartWaitsForIssueBeforeFirstResetSample(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	env := seedEnv(t, q, 1, 1)
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "test", MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, a.ID, "restart vs comment")
	first := commentOn(t, router, env, issue.ID, "first")
	if _, err = q.CancelQueuedTask(ctx, parseUUIDMust(t, first.Run.ID)); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	locked := db.New(tx)
	if _, err = locked.GetIssueForUpdate(ctx, db.GetIssueForUpdateParams{ID: issue.ID, WorkspaceID: env.WS.ID}); err != nil {
		t.Fatal(err)
	}
	path := wsPrefix(env) + "/issues/" + uuidString(issue.ID) + "/sessions/" + uuidString(a.ID) + "/restart"
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"generation":1}`))
		router.ServeHTTP(rec, req)
		done <- rec
	}()
	for {
		var waiting bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case rec := <-done:
			t.Fatalf("did not wait for comment: %d", rec.Code)
		case <-time.After(5 * time.Millisecond):
		}
	}
	comment, err := locked.InsertIssueComment(ctx, db.InsertIssueCommentParams{IssueID: issue.ID, AuthorType: service.CommentAuthorMember, Type: service.CommentTypeComment, Body: "next", Dispatch: service.CommentDispatchNone})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = h.dispatchComment(ctx, locked, env.WS, issue, comment, createCommentRequest{Body: "next"}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, <-done, http.StatusConflict)
}
