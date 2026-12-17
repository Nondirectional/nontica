package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func TestClientEngineSelection(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 2, 2)
	ws := wsPrefix(env)
	ctx := t.Context()
	const catalog = `[{"id":"same","default":true,"thinking_levels":["high"]},{"id":"basic","thinking_levels":[]}]`
	rt := seedRuntimeForProvider(t, q, "codex", []byte(catalog))
	seedRuntimeForProvider(t, q, "pi", []byte(`[{"id":"same","provider":"vendor"}]`))
	create := func(model, level string, want int, msg string) {
		t.Helper()
		rec := postBody(t, router, ws+"/agents", map[string]string{"name": "a", "provider": "codex", "model": model, "thinking_level": level})
		requireStatus(t, rec, want)
		if !strings.Contains(rec.Body.String(), msg) {
			t.Fatalf("missing %q in %s", msg, rec.Body.String())
		}
	}
	create("vendor/same", "", 400, modelError)
	create("same", "bad", 400, "thinking_level must")
	create("same", "low", 400, levelError)
	create("", "low", 400, levelError)
	create("basic", "high", 400, levelError)
	create("same", "high", 201, "codex")
	create("", "", 201, "codex")

	_, id := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	agentPath := ws + "/agents/" + id
	requireStatus(t, patchBody(t, router, agentPath, map[string]string{"provider": "codex", "model": "same", "runtime_id": uuidString(rt.ID), "thinking_level": "high"}), 200)
	requireStatus(t, patchBody(t, router, agentPath, map[string]string{"thinking_level": "low"}), 400)
	requireStatus(t, patchBody(t, router, agentPath, map[string]string{"model": "basic"}), 400)
	legacy := patchBody(t, router, agentPath, map[string]string{"instruction": "keep"})
	requireStatus(t, legacy, 200)
	if decodeBody[agentResponse](t, legacy).Provider != "codex" {
		t.Fatal("legacy PATCH reset engine")
	}

	rec := postBody(t, router, ws+"/conversations", map[string]string{"agent_id": id, "project_id": uuidString(env.Project.ID)})
	requireStatus(t, rec, 201)
	conv := decodeBody[conversationResponse](t, rec)
	path := ws + "/conversations/" + conv.ID
	requireStatus(t, patchBody(t, router, agentPath, map[string]string{"provider": "pi"}), 200)
	list := decodeBody[struct {
		Conversations []conversationResponse `json:"conversations"`
	}](t, getJSON(t, router, ws+"/conversations"))
	if conv.Provider != "codex" || len(list.Conversations) != 1 || list.Conversations[0].Provider != "codex" || decodeBody[conversationResponse](t, getJSON(t, router, path)).Provider != "codex" {
		t.Fatal("conversation followed the new Nino engine")
	}
	for _, body := range []string{`{"prompt":"bad","thinking_level":"low"}`, `{"prompt":"bad","model":"basic"}`, `{"prompt":"bad","model":"vendor/same"}`} {
		requireStatus(t, postJSON(t, router, path+"/messages", body), 400)
	}
	// Earlier versions persisted the original case and whitespace. Inherit
	// that exact value through the session, status query and claim SQL.
	if _, err := pool.Exec(ctx, `UPDATE execution_session SET thinking_level='　 HIGH ' WHERE conversation_id=$1`, conv.ID); err != nil {
		t.Fatal(err)
	}
	rec = postJSON(t, router, path+"/messages", `{"prompt":"ok"}`)
	requireStatus(t, rec, 201)
	task := decodeBody[taskResponse](t, rec)
	if task.Provider != "codex" || task.TargetRuntimeID == nil || *task.TargetRuntimeID != uuidString(rt.ID) {
		t.Fatalf("wrong frozen task %+v", task)
	}
	replay := decodeBody[conversationMessagesResponse](t, getJSON(t, router, path+"/messages"))
	if len(replay.Tasks) != 1 || replay.Tasks[0].Provider != "codex" {
		t.Fatalf("wrong replay %+v", replay)
	}

	snap, err := h.buildSnapshot(ctx, uuidString(env.WS.ID))
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Payload struct {
			Active   []taskResponse    `json:"active_turns"`
			Runtimes []runtimeResponse `json:"runtimes"`
		} `json:"payload"`
	}
	if err = json.Unmarshal(snap, &frame); err != nil || len(frame.Payload.Active) != 1 || frame.Payload.Active[0].Provider != "codex" {
		t.Fatalf("snapshot %v %s", err, snap)
	}
	found := false
	for _, r := range frame.Payload.Runtimes {
		if r.ID == uuidString(rt.ID) {
			found = len(r.Models) == 2 && r.Models[0].Default && r.Models[1].ThinkingLevels != nil && len(*r.Models[1].ThinkingLevels) == 0
		}
	}
	if !found {
		t.Fatal("snapshot lost default or explicit empty thinking levels")
	}
	claim := func() int {
		req := protocol.ClaimTasksRequest{DaemonID: rt.DaemonID, RuntimeIDs: []string{uuidString(rt.ID)}, Capabilities: []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}, MaxTasks: 1}
		res := postBody(t, router, "/api/daemon/tasks/claim", req)
		requireStatus(t, res, http.StatusOK)
		return len(decodeBody[protocol.ClaimTasksResponse](t, res).Tasks)
	}
	for _, step := range []struct {
		models, reason string
		count          int
	}{{"[]", "models_unavailable", 0}, {`[{"id":"same","thinking_levels":["low"]}]`, "thinking_level_unavailable", 0}, {catalog, "", 1}} {
		if err = q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{ID: rt.ID, Models: []byte(step.models)}); err != nil {
			t.Fatal(err)
		}
		s := decodeBody[executionSessionResponse](t, getJSON(t, router, path+"/session"))
		if s.BlockedReason != step.reason || claim() != step.count {
			t.Fatalf("catalog %s status %+v want %+v", step.models, s, step)
		}
	}
}

func TestInvalidOverrideRollsBackIssueAndTask(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"same","thinking_levels":["high"]}]`))
	agent, err := q.CreateAgent(t.Context(), db.CreateAgentParams{WorkspaceID: env.WS.ID, Name: "test", Provider: "codex", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, agent.ID, "validation")
	for _, entry := range []struct{ path, body string }{
		{issueCommentPath(env, issue.ID), `{"body":"bad","model":"same","thinking_level":"low"}`},
		{wsPrefix(env) + "/tasks", fmt.Sprintf(`{"agent_id":%q,"project_id":%q,"prompt":"bad","model":"same","thinking_level":"low"}`, uuidString(agent.ID), uuidString(env.Project.ID))},
	} {
		rec := postJSON(t, router, entry.path, entry.body)
		requireStatus(t, rec, 400)
		if !strings.Contains(rec.Body.String(), levelError) {
			t.Fatalf("%s %s", entry.path, rec.Body.String())
		}
	}
	var count int
	if err = pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM task WHERE agent_id=$1)+(SELECT count(*) FROM issue_comment WHERE issue_id=$2)+(SELECT count(*) FROM execution_session WHERE issue_id=$2)`, agent.ID, issue.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid request leaked %d rows: %v", count, err)
	}
}

func TestCoalescedOverrideChecksCurrentCatalog(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := t.Context()
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"same","thinking_levels":["high"]}]`))
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Name: "coder", Provider: "codex", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, agent.ID, "queued")
	path := issueCommentPath(env, issue.ID)
	post := func(body string, want int) {
		t.Helper()
		requireStatus(t, postBody(t, router, path, map[string]string{"body": body, "model": "same", "thinking_level": "high"}), want)
	}
	post("first", 201)
	if err = q.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{ID: rt.ID, Models: []byte(`[{"id":"same","thinking_levels":["low"]}]`)}); err != nil {
		t.Fatal(err)
	}
	post("invalid addition", 400)
	var comments, ids int
	var prompt string
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM issue_comment WHERE issue_id=$1),coalesce(cardinality(coalesced_comment_ids),0),prompt FROM task WHERE issue_id=$1`, issue.ID).Scan(&comments, &ids, &prompt)
	if err != nil || comments != 1 || ids != 0 || strings.Contains(prompt, "invalid addition") {
		t.Fatalf("coalesced despite rejection: %d %d %s %v", comments, ids, prompt, err)
	}
}

func TestPiThinkingPatchWithStaleModel(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	rt := seedRuntimeForProvider(t, q, "pi", []byte(`[{"provider":"p","id":"a"}]`))
	path := wsPrefix(env) + "/agents"
	rec := postBody(t, router, path, map[string]string{"name": "bound", "model": "p/a", "runtime_id": uuidString(rt.ID)})
	requireStatus(t, rec, 201)
	path += "/" + decodeBody[agentResponse](t, rec).ID
	if err := q.UpdateRuntimeModels(t.Context(), db.UpdateRuntimeModelsParams{ID: rt.ID, Models: []byte(`[{"provider":"p","id":"b"}]`)}); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, patchBody(t, router, path, map[string]string{"thinking_level": "high"}), 200)
	requireStatus(t, patchBody(t, router, path, map[string]string{"thinking_level": "bad"}), 400)
	requireStatus(t, patchBody(t, router, path, map[string]string{"model": "p/a"}), 400)
}

func TestActiveSnapshotSkipsAttachmentPayloads(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 2, 2)
	ws := wsPrefix(env)
	_, id := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	for range 3 {
		rec := postBody(t, router, ws+"/conversations", map[string]string{"agent_id": id, "project_id": uuidString(env.Project.ID)})
		requireStatus(t, rec, 201)
		path := ws + "/conversations/" + decodeBody[conversationResponse](t, rec).ID + "/messages"
		requireStatus(t, postJSON(t, router, path, `{"prompt":"snapshot"}`), 201)
	}
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `UPDATE task SET context_files=jsonb_build_array(jsonb_build_object('path','large.png','content_base64',repeat('a',4194304),'kind','image')) WHERE workspace_id=$1 AND conversation_id IS NOT NULL`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 3)
	for range cap(results) {
		go func() {
			snap, err := h.buildSnapshot(ctx, uuidString(env.WS.ID))
			var frame struct {
				Payload struct {
					Active []taskResponse `json:"active_turns"`
				} `json:"payload"`
			}
			if err == nil {
				err = json.Unmarshal(snap, &frame)
			}
			if err == nil && (len(frame.Payload.Active) != 3 || strings.Contains(string(snap), "large.png")) {
				err = fmt.Errorf("unexpected snapshot %d turns, %d bytes", len(frame.Payload.Active), len(snap))
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func TestCoalescedOverrideAfterSiblingClaim(t *testing.T) {
	pool := newTestPool(t)
	h, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := t.Context()
	first := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"same","thinking_levels":["low"]}]`))
	seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"same","thinking_levels":["high"]}]`))
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Name: "two-devices", Provider: "codex", MaxConcurrentTasks: 2})
	if err != nil {
		t.Fatal(err)
	}
	issue := seedIssueFor(t, q, env, a.ID, "unbound")
	post := func(body, level string, want int) string {
		t.Helper()
		rec := postBody(t, router, issueCommentPath(env, issue.ID), map[string]string{"body": body, "model": "same", "thinking_level": level})
		requireStatus(t, rec, want)
		if want != 201 {
			return ""
		}
		run := decodeBody[commentResponse](t, rec).Run
		if run == nil || run.TargetRuntimeID != nil || run.ThinkingLevel == nil || *run.ThinkingLevel != normalizeLevel(level) {
			t.Fatalf("unexpected task %+v", run)
		}
		return run.ID
	}
	low := post("first", "\u3000LOW\u00a0", 201)
	high := post("second", "high", 201)
	req := protocol.ClaimTasksRequest{DaemonID: first.DaemonID, RuntimeIDs: []string{uuidString(first.ID)}, Capabilities: []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}, MaxTasks: 1}
	rec := postBody(t, router, "/api/daemon/tasks/claim", req)
	requireStatus(t, rec, 200)
	if tasks := decodeBody[protocol.ClaimTasksResponse](t, rec).Tasks; len(tasks) != 1 || tasks[0].ID != low {
		t.Fatalf("claim %+v", tasks)
	}
	var before int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM issue_comment WHERE issue_id=$1`, issue.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	post("do not merge", "high", 400)
	var count, ids int
	var prompt string
	if err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM issue_comment WHERE issue_id=$1),coalesce(cardinality(coalesced_comment_ids),0),prompt FROM task WHERE id=$2`, issue.ID, high).Scan(&count, &ids, &prompt); err != nil || count != before || ids != 0 || strings.Contains(prompt, "do not merge") {
		t.Fatalf("invalid merge %d %d %s %v", count, ids, prompt, err)
	}
	first.LastSeenAt.Valid = false
	if view := h.runtimeView(first); view.Status != "offline" || view.BlockedReason != "runtime_offline" {
		t.Fatalf("stale runtime: %+v", view)
	}
}
