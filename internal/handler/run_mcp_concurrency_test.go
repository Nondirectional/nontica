package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func TestCredentialDowngradeBlocksExistingCodexInput(t *testing.T) {
	h, q, router := newUIHandler(t, newTestPool(t), &fakeNotifier{})
	env := seedEnv(t, q, 2, 2)
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	ctx := t.Context()
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "codex", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, a.ID, "running")
	first := commentOn(t, router, env, issue.ID, "start")
	tasks, err := h.Svc.ClaimTasksWithSessions(ctx, []string{uuidString(rt.ID)}, 1, 150, true)
	if err != nil || len(tasks) != 1 || first.Run == nil || first.Run.ID != uuidString(tasks[0].ID) {
		t.Fatal("expected Codex claim", err)
	}
	path := "/api/daemon/tasks/" + first.Run.ID
	h.Cfg.HumanToken = ""
	requireStatus(t, postBody(t, router, path+"/start", protocol.StartTaskRequest{RuntimeID: uuidString(rt.ID), DispatchedAt: timestamp(tasks[0].DispatchedAt)}), http.StatusForbidden)
	h.Cfg.HumanToken = "human"
	startClaimedRun(t, q, first.Run.ID)
	steer := wsPrefix(env) + "/tasks/" + first.Run.ID + "/steer"
	requireStatus(t, postJSON(t, router, steer, `{"message":"authorized"}`), http.StatusAccepted)
	h.Cfg.HumanToken = ""
	requireStatus(t, postJSON(t, router, steer, `{"message":"bypass"}`), http.StatusForbidden)
	requireStatus(t, postJSON(t, router, issueCommentPath(env, issue.ID), `{"body":"bypass comment"}`), http.StatusForbidden)
	requireStatus(t, postJSON(t, router, path+"/supplements/claim", "{}"), http.StatusForbidden)
	h.Cfg.HumanToken = "human"
	rec := postJSON(t, router, path+"/supplements/claim", "{}")
	requireStatus(t, rec, http.StatusOK)
	items := decodeBody[protocol.SupplementsResponse](t, rec).Supplements
	if len(items) != 1 || items[0].Message != "authorized" {
		t.Fatalf("unexpected pending supplements %+v", items)
	}
}

func TestRunMCPReciprocalDispatch(t *testing.T) {
	fx := newRunMCPFixture(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	second := seedIssueFor(t, fx.q, fx.env, fx.env.Agent.ID, "peer")
	first := commentOn(t, fx.human, fx.env, second.ID, "start")
	claimed := claimOne(t, fx.human, fx.daemonID, fx.env.RuntimeID)
	if len(claimed.Tasks) != 1 || first.Run == nil || claimed.Tasks[0].ID != first.Run.ID {
		t.Fatal("missing second claim")
	}
	startClaimedRun(t, fx.q, first.Run.ID)
	tx, err := fx.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var pid int
	if err = tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "SELECT id FROM task WHERE id IN ($1,$2) FOR NO KEY UPDATE", fx.taskID, first.Run.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 2)
	for i, src := range []protocol.ClaimedTask{fx.claimed, claimed.Tasks[0]} {
		target := []string{uuidString(second.ID), uuidString(fx.issueID)}[i]
		req := fx.requestWith("tools/call", map[string]any{"name": "nontica_run_issue", "arguments": map[string]string{"issue_id": target, "prompt": "cross"}})
		req.DispatchedAt = src.DispatchedAt
		req.SessionGeneration = src.SessionGeneration
		payload, marshalErr := json.Marshal(req)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("/api/daemon/tasks/%s/mcp", src.ID), strings.NewReader(string(payload)))
		request.Header.Set("Authorization", "Bearer "+fx.h.Cfg.DaemonToken)
		go func() { rec := httptest.NewRecorder(); fx.mcp.ServeHTTP(rec, request); done <- rec }()
	}
	// Both transactions are waiting, one on our task lock and the other on
	// the ordered Issue locks. With inverted ordering both would wait on us.
	for {
		var n int
		err = fx.pool.QueryRow(ctx, `WITH blocked AS (SELECT pid FROM pg_stat_activity WHERE $1::int=ANY(pg_blocking_pids(pid)))
 SELECT count(*) FROM pg_stat_activity a WHERE pid IN (SELECT pid FROM blocked)
 OR EXISTS (SELECT 1 FROM blocked b WHERE b.pid=ANY(pg_blocking_pids(a.pid)))`, pid).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case rec := <-done:
			requireStatus(t, rec, http.StatusOK)
			if !strings.Contains(rec.Body.String(), "folded into the running run") {
				t.Fatal(rec.Body.String())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
