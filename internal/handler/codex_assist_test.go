package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func TestCodexToolModelIsolation(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 2, 2)
	seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"native"}]`))
	patch := func(body string, status int) workspaceResponse {
		t.Helper()
		rec := requestJSON(t, router, http.MethodPatch, wsPrefix(env), body)
		requireStatus(t, rec, status)
		if status != 200 {
			return workspaceResponse{}
		}
		return decodeBody[workspaceResponse](t, rec)
	}
	patch(`{"tool_model":"p/m","codex_tool_model":" native "}`, 200)
	patch(`{"codex_tool_model":"p/m","tool_model":""}`, 400)
	patch(`{"codex_tool_model":"bad model"}`, 400)
	got := patch(`{"codex_tool_model":null}`, 200)
	if got.ToolModel != "p/m" || got.CodexToolModel != "native" {
		t.Fatalf("unexpected update %+v", got)
	}
	if got = patch(`{"codex_tool_model":""}`, 200); got.ToolModel != "p/m" || got.CodexToolModel != "" {
		t.Fatalf("cross-engine clear %+v", got)
	}
	if got = patch(`{"tool_model":"","codex_tool_model":"native"}`, 200); got.ToolModel != "" || got.CodexToolModel != "native" {
		t.Fatalf("reverse clear %+v", got)
	}
}

func TestCodexCatalogAndSkillDispatch(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ws := wsPrefix(env)
	ctx := t.Context()
	const models = `[{"id":"demo","default":true},{"id":"other"}]`
	rt := seedRuntimeForProvider(t, q, "codex", []byte(models))
	other := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"other"},{"id":"only-b"}]`))
	a, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "engine", MaxConcurrentTasks: 3, FollowupSuggestions: true})
	if err != nil {
		t.Fatal(err)
	}
	agentID, projectID, rid := uuidString(a.ID), uuidString(env.Project.ID), uuidString(rt.ID)
	requireStatus(t, requestJSON(t, router, http.MethodPatch, ws, `{"tool_model":"pi/model","codex_tool_model":"demo"}`), 200)
	rec := postBody(t, router, ws+"/conversations", map[string]string{"agent_id": agentID, "project_id": projectID})
	requireStatus(t, rec, 201)
	cid := decodeBody[conversationResponse](t, rec).ID
	target := refreshCommandsRequest{AgentID: agentID, ProjectID: projectID, Provider: "codex", RuntimeID: rid, ConversationID: cid}
	refresh := func() string {
		t.Helper()
		result := postBody(t, router, ws+"/commands/refresh", target)
		requireStatus(t, result, 202)
		body := decodeBody[refreshCommandsResponse](t, result)
		if body.Dispatched != 1 {
			t.Fatalf("dispatch %+v", body)
		}
		requests := notifier.commandRequestsSnapshot()
		p := requests[len(requests)-1].payload
		if p.Provider != "codex" || p.RuntimeID != rid || p.AgentID != agentID || p.WorkspaceID != uuidString(env.WS.ID) || p.Cwd != env.Project.RootPath || p.RequestID != body.RequestID {
			t.Fatalf("wrong route %+v", p)
		}
		return body.RequestID
	}
	catalog := commandsPath(env, agentID, projectID) + "&provider=codex&conversation_id=" + cid + "&runtime_id="
	stale, latest := refresh(), refresh()
	get := func(id string) *commandCatalogResponse {
		t.Helper()
		result := getJSON(t, router, catalog+id)
		requireStatus(t, result, 200)
		return decodeBody[*commandCatalogResponse](t, result)
	}
	if get(rid) != nil {
		t.Fatal("probe reservation became an empty catalog")
	}
	cmd := protocol.CommandInfo{Name: "review", Path: "/skills/review/SKILL.md", Scope: "repo", Source: "skill", Origin: "codex"}
	report := protocol.ReportRuntimeCommandsRequest{Provider: "codex", WorkspaceID: uuidString(env.WS.ID), RequestID: stale, DaemonID: rt.DaemonID, RuntimeID: rid, AgentID: agentID, ProjectID: projectID, Cwd: env.Project.RootPath, Commands: []protocol.CommandInfo{cmd}}
	submit := func(status int) {
		t.Helper()
		requireStatus(t, postBody(t, router, "/api/daemon/runtime-commands", report), status)
	}
	submit(409)
	report.RequestID = latest
	report.Cwd = "/wrong"
	submit(409)
	report.Cwd = env.Project.RootPath
	report.Commands[0].Origin = "pi"
	submit(400)
	report.Commands[0].Origin = "codex"
	submit(204)
	submit(409)
	if got := get(rid); got == nil || got.Provider != "codex" || len(got.Commands) != 1 || got.Commands[0] != cmd {
		t.Fatalf("catalog %+v", got)
	}
	if get(uuidString(other.ID)) != nil {
		t.Fatal("foreign machine saw catalog")
	}
	pushes := notifier.commandPushesSnapshot()
	if len(pushes) != 1 || pushes[0].payload.Provider != "codex" {
		t.Fatalf("expected one codex frame, got %+v", pushes)
	}
	skill := protocol.CodexSkill{Name: cmd.Name, Path: cmd.Path, RuntimeID: rid}
	send := func(s protocol.CodexSkill, want int) {
		t.Helper()
		requireStatus(t, postBody(t, router, ws+"/conversations/"+cid+"/messages", map[string]any{"prompt": "check", "codex_skill": s}), want)
	}
	bad := skill
	bad.Path = "/arbitrary"
	send(bad, 409)
	bad = skill
	bad.RuntimeID = uuidString(other.ID)
	send(bad, 409)
	send(skill, 201)
	claim := func(machine db.AgentRuntime, support bool) []protocol.ClaimedTask {
		t.Helper()
		caps := []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}
		if support {
			caps = append(caps, protocol.CapabilityCodexSkills)
		}
		result := postBody(t, router, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{DaemonID: machine.DaemonID, RuntimeIDs: []string{uuidString(machine.ID)}, Capabilities: caps, MaxTasks: 1})
		requireStatus(t, result, 200)
		return decodeBody[protocol.ClaimTasksResponse](t, result).Tasks
	}
	if len(claim(rt, false)) != 0 || len(claim(other, true)) != 0 {
		t.Fatal("skill escaped its capability or runtime")
	}
	tasks := claim(rt, true)
	if len(tasks) != 1 || tasks[0].CodexSkill == nil || *tasks[0].CodexSkill != skill || !tasks[0].ConversationNeedsTitle || tasks[0].ToolModel != "demo" || !tasks[0].AgentFollowupSuggestions {
		t.Fatalf("incorrect skill or helper routing %+v", tasks)
	}
	requireStatus(t, requestJSON(t, router, http.MethodPatch, ws+"/conversations/"+cid, `{"title":"我的标题"}`), 200)
	requireStatus(t, postJSON(t, router, "/api/daemon/tasks/"+tasks[0].ID+"/conversation_title", `{"title":"model"}`), 409)

	issue := seedIssueFor(t, q, env, a.ID, "test")
	comments := ws + "/issues/" + uuidString(issue.ID) + "/comments"
	add := func(body string, want int) {
		t.Helper()
		requireStatus(t, postBody(t, router, comments, map[string]any{"body": body, "codex_skill": skill}), want)
	}
	add("/note save", 400)
	// A restart can race a new comment between failing the original run
	// and enqueuing its retry. Both skill turns share the same bound owner.
	add("before restart", 201)
	first := claim(rt, true)
	if len(first) != 1 || first[0].CodexSkill == nil {
		t.Fatalf("pre-recovery claim %+v", first)
	}
	failed, err := q.FailActiveTasksForRuntime(ctx, rt.ID)
	if err != nil {
		t.Fatal(err)
	}
	add("during recovery", 201)
	var retry *db.Task
	for _, parent := range failed {
		if uuidString(parent.ID) == first[0].ID {
			retry, err = h.Svc.RetryFailedTask(ctx, parent)
		}
	}
	if err != nil || retry == nil {
		t.Fatalf("retry missing %+v: %v", retry, err)
	}
	for i := range 2 {
		batch := claim(rt, true)
		if len(batch) != 1 || batch[0].CodexSkill == nil || *batch[0].CodexSkill != skill || (batch[0].ID == uuidString(retry.ID)) != (i == 1) {
			t.Fatalf("recovery claim %d: %+v", i, batch)
		}
		if _, err = q.FailActiveTasksForRuntime(ctx, rt.ID); err != nil {
			t.Fatal(err)
		}
	}
	// An automatic orphan can release its slot just before a human queues
	// a skill. The bound owner must be able to drain both, skill first.
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{"enabled":true}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	issue = seedAutoRunIssue(t, q, env, a.ID, "automatic recovery")
	comments = ws + "/issues/" + uuidString(issue.ID) + "/comments"
	parent, err := h.EnqueueAutoRun(ctx, env.WS, issue)
	if err != nil {
		t.Fatal(err)
	}
	owner := autoRuntimeFixture{daemonID: rt.DaemonID, runtimeID: rt.ID, runtime: rt}
	requireAutoClaim(t, claimAutoTask(t, router, owner, autoCapabilities(true)), uuidString(parent.ID), owner)
	failed, err = q.FailActiveTasksForRuntime(ctx, rt.ID)
	if err != nil || len(failed) != 1 || failed[0].ID != parent.ID {
		t.Fatalf("automatic recovery: %+v, %v", failed, err)
	}
	add("human skill during automatic recovery", 201)
	retry, err = h.Svc.RetryFailedTask(ctx, failed[0])
	if err != nil || retry == nil {
		t.Fatalf("missing automatic retry: %+v, %v", retry, err)
	}
	if batch := claim(rt, true); len(batch) != 1 || batch[0].CodexSkill == nil || batch[0].Source != "api" {
		t.Fatalf("automatic retry blocked a skill: %+v", batch)
	}
	if _, err = q.FailActiveTasksForRuntime(ctx, rt.ID); err != nil {
		t.Fatal(err)
	}
	requireAutoClaim(t, claimAutoTask(t, router, owner, autoCapabilities(true)), uuidString(retry.ID), owner)
	if _, err = q.FailActiveTasksForRuntime(ctx, rt.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=false WHERE id=$1`, rt.ID); err != nil {
		t.Fatal(err)
	}
	// Check initial ownership separately on a fresh, unbound issue.
	issue = seedIssueFor(t, q, env, a.ID, "unbound")
	comments = ws + "/issues/" + uuidString(issue.ID) + "/comments"
	add("inspect", 201)
	add("must not coalesce", 409)
	// A queued skill on a pre-auto machine must not reserve a workspace
	// slot on the strength of a second, incompatible owner's capabilities.
	if _, err = pool.Exec(ctx, `UPDATE agent_runtime SET codex_auto=true WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE issue SET auto_run=true WHERE id=$1`, issue.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `UPDATE workspace SET auto_run_config='{"enabled":true}' WHERE id=$1`, env.WS.ID); err != nil {
		t.Fatal(err)
	}
	if _, autoErr := h.EnqueueAutoRun(ctx, env.WS, issue); autoErr == nil {
		t.Fatal("queued skill allowed auto admission")
	}
	if n, countErr := q.CountActiveAutoRunTasks(ctx, env.WS.ID); countErr != nil || n != 0 {
		t.Fatalf("skill blocked budget %d %v", n, countErr)
	}
	// Reject an override supported only on B while the queued skill pins A.
	requireStatus(t, postBody(t, router, comments, map[string]string{"body": "wrong machine", "model": "only-b"}), 400)
	// B can run the second model, but must not claim that ordinary task
	// before A has bound this session through the native skill.
	requireStatus(t, postBody(t, router, comments, map[string]string{"body": "later", "model": "other"}), 201)
	if len(claim(other, true)) != 0 {
		t.Fatal("later ordinary task stole the skill session")
	}
	got := claim(rt, true)
	if len(got) != 1 || got[0].CodexSkill == nil || *got[0].CodexSkill != skill || got[0].ConversationNeedsTitle {
		t.Fatalf("issue claim %+v", got)
	}
	report.RequestID = refresh()
	report.Commands = nil
	submit(204)
	if row := get(rid); row == nil || row.Commands == nil || len(row.Commands) > 0 {
		t.Fatalf("empty result did not clear: %+v", row)
	}
	// Move the project. The old issue continues to run in its frozen cwd,
	// while conversation and new issue requests must use the new project root.
	now := env.Project.RootPath + "-new"
	if _, err = pool.Exec(ctx, "UPDATE project SET root_path=$1 WHERE id=$2", now, env.Project.ID); err != nil {
		t.Fatal(err)
	}
	target.ConversationID = ""
	target.IssueID = uuidString(issue.ID)
	report.RequestID = refresh()
	report.Commands = []protocol.CommandInfo{cmd}
	submit(204)
	issueURL := commandsPath(env, agentID, projectID) + "&provider=codex&runtime_id=" + rid + "&issue_id=" + target.IssueID
	res := getJSON(t, router, issueURL)
	requireStatus(t, res, 200)
	if current := decodeBody[commandCatalogResponse](t, res); current.Cwd != issue.Cwd || len(current.Commands) != 1 {
		t.Fatalf("historical cwd %+v", current)
	}
	if get(rid) != nil {
		t.Fatal("conversation picked up old issue cwd")
	}
	env.Project.RootPath = now
	fresh := seedIssueFor(t, q, env, a.ID, "moved")
	target.IssueID = uuidString(fresh.ID)
	report.RequestID = refresh()
	report.Cwd = now
	submit(204)
	if current := get(rid); current == nil || current.Cwd != now {
		t.Fatalf("new cwd %+v", current)
	}
	requireStatus(t, postBody(t, router, ws+"/issues/"+target.IssueID+"/comments", map[string]any{"body": "new", "codex_skill": skill}), 201)
}

func TestCommandScopeFollowsExistingSession(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 2, 2)
	ws := wsPrefix(env)
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	rec := postJSON(t, router, ws+"/agents/nino", "{}")
	requireStatus(t, rec, 201)
	var agent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	// A legacy Pi reporter knows the request ID but has no provider field.
	piConv := postBody(t, router, ws+"/conversations", map[string]string{"agent_id": agent.ID, "project_id": uuidString(env.Project.ID)})
	requireStatus(t, piConv, 201)
	oldID := decodeBody[conversationResponse](t, piConv).ID
	requireStatus(t, requestJSON(t, router, http.MethodPatch, ws+"/agents/"+agent.ID, fmt.Sprintf(`{"provider":"codex","runtime_id":%q}`, uuidString(rt.ID))), 200)
	legacyTarget := refreshCommandsRequest{AgentID: agent.ID, ProjectID: uuidString(env.Project.ID), RuntimeID: uuidString(env.RuntimeID), ConversationID: oldID, Provider: "pi"}
	refresh := postBody(t, router, ws+"/commands/refresh", legacyTarget)
	requireStatus(t, refresh, 202)
	legacy := protocol.ReportRuntimeCommandsRequest{RequestID: decodeBody[refreshCommandsResponse](t, refresh).RequestID, AgentID: agent.ID, ProjectID: legacyTarget.ProjectID, Cwd: env.Project.RootPath, DaemonID: runtimeDaemonID(t, q, env.RuntimeID), RuntimeID: legacyTarget.RuntimeID}
	requireStatus(t, postBody(t, router, "/api/daemon/runtime-commands", legacy), 204)
	legacy.RequestID = "stale"
	requireStatus(t, postBody(t, router, "/api/daemon/runtime-commands", legacy), 400)
	rec = postBody(t, router, ws+"/conversations", map[string]string{"agent_id": agent.ID})
	requireStatus(t, rec, 201)
	conv := decodeBody[conversationResponse](t, rec)
	requireStatus(t, requestJSON(t, router, http.MethodPatch, ws+"/agents/"+agent.ID, `{"provider":"pi"}`), 200)
	req := refreshCommandsRequest{AgentID: agent.ID, ConversationID: conv.ID, Provider: "codex"}
	rec = postBody(t, router, ws+"/commands/refresh", req)
	requireStatus(t, rec, 202)
	if decodeBody[refreshCommandsResponse](t, rec).Dispatched != 1 {
		t.Fatal("historical Codex session not targeted")
	}
	req.RuntimeID = uuidString(env.RuntimeID)
	requireStatus(t, postBody(t, router, ws+"/commands/refresh", req), 409)
	req.RuntimeID = ""
	req.ConversationID = ""
	requireStatus(t, postBody(t, router, ws+"/commands/refresh", req), 409)
}
