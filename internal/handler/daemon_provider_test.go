package handler

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// Exercise the wire boundary with one daemon ID throughout. In particular an
// older build can still see both rows after a downgrade.
func TestDaemonProviderNegotiation(t *testing.T) {
	h, q, _ := newUIHandler(t, newTestPool(t), &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := t.Context()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)
	r := chi.NewRouter()
	r.Post("/register", h.DaemonRegister)
	r.Post("/heartbeat", h.DaemonHeartbeat)
	r.Post("/claim", h.ClaimTasks)
	caps := []string{protocol.CapabilityCodex}
	codex := protocol.DaemonRegisterRuntime{Provider: protocol.ProviderCodex, Capabilities: caps}
	legacy := protocol.DaemonRegisterRuntime{}
	for _, bad := range [][]protocol.DaemonRegisterRuntime{
		{{Provider: "unknown"}}, {{Provider: protocol.ProviderCodex}}, {legacy, {Provider: "pi"}}, {codex, {Provider: "bad"}},
	} {
		rec := postBody(t, r, "/register", protocol.DaemonRegisterRequest{DaemonID: daemonID, Runtimes: bad})
		requireStatus(t, rec, http.StatusBadRequest)
	}
	rows, err := q.ListRuntimesByDaemon(ctx, daemonID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("invalid batch partially registered: %v %v", rows, err)
	}
	rec := postBody(t, r, "/register", protocol.DaemonRegisterRequest{DaemonID: daemonID, Runtimes: []protocol.DaemonRegisterRuntime{legacy, codex}})
	requireStatus(t, rec, http.StatusOK)
	rr := decodeBody[protocol.DaemonRegisterResponse](t, rec).Runtimes
	if len(rr) != 2 || rr[0].ID != uuidString(env.RuntimeID) || rr[0].Provider != "pi" || rr[1].Provider != "codex" || rr[0].ID == rr[1].ID {
		t.Fatalf("registration: %+v", rr)
	}
	cid, err := parseUUID(rr[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Name: "codex", Provider: "codex", RuntimeID: cid, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	task, err := q.CreateTask(ctx, db.CreateTaskParams{WorkspaceID: env.WS.ID, ProjectID: env.Project.ID, AgentID: agent.ID, Source: "api", Prompt: "hello", Cwd: env.Project.RootPath})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(capabilities []string) []protocol.ClaimedTask {
		t.Helper()
		got := postBody(t, r, "/claim", protocol.ClaimTasksRequest{DaemonID: daemonID, RuntimeIDs: []string{rr[1].ID}, MaxTasks: 1, Capabilities: capabilities})
		requireStatus(t, got, http.StatusOK)
		return decodeBody[protocol.ClaimTasksResponse](t, got).Tasks
	}
	beat := func(changed bool, models ...protocol.RuntimeModel) {
		t.Helper()
		got := postBody(t, r, "/heartbeat", protocol.DaemonHeartbeatRequestPayload{RuntimeID: rr[1].ID, Models: models, ModelsChanged: changed})
		requireStatus(t, got, http.StatusOK)
	}
	model := protocol.RuntimeModel{ID: "codex-test", Provider: "openai"}
	beat(false, model)
	h.Cfg.DaemonToken = "test-daemon"
	for _, human := range []string{"", h.Cfg.DaemonToken} {
		h.Cfg.HumanToken = human
		if got := claim(caps); len(got) != 0 {
			t.Fatal("unverified human identity allowed a Codex claim")
		}
	}
	h.Cfg.HumanToken = "test-user"
	if got := claim(nil); len(got) != 0 {
		t.Fatalf("old daemon claimed Codex: %v", got)
	}
	beat(true)
	if got := claim(caps); len(got) != 0 {
		t.Fatalf("cleared catalog accepted a claim: %v", got)
	}
	beat(false, model)
	beat(false)
	got := claim(caps)
	if len(got) != 1 || got[0].ID != uuidString(task.ID) || got[0].Provider != "codex" || got[0].AgentMCPInheritPi || got[0].AgentExtensionsInheritPi {
		t.Fatalf("wrong task or Pi-only flags leaked: %+v", got)
	}
}

func TestCodexClaimKeepsValidatedModelAfterAgentEdit(t *testing.T) {
	for _, initial := range []string{"model-a", ""} {
		t.Run("initial-"+initial, func(t *testing.T) {
			h, q, _ := newUIHandler(t, newTestPool(t), &fakeNotifier{})
			env := seedEnv(t, q, 1, 1)
			ctx := t.Context()
			rt := seedRuntimeForProvider(t, q, protocol.ProviderCodex, []byte(`[{"id":"model-a"}]`))
			a, err := q.CreateAgent(ctx, db.CreateAgentParams{
				WorkspaceID: env.WS.ID, Name: "edit-during-claim", Provider: protocol.ProviderCodex,
				Model: pgtype.Text{String: initial, Valid: initial != ""}, MaxConcurrentTasks: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			task, err := q.CreateTask(ctx, db.CreateTaskParams{
				WorkspaceID: env.WS.ID, ProjectID: env.Project.ID, AgentID: a.ID, Source: "api", Prompt: "test", Cwd: env.Project.RootPath,
			})
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := h.Svc.ClaimTasksForRuntimes(ctx, []string{uuidString(rt.ID)}, 1, 150)
			if err != nil || len(claimed) != 1 || claimed[0].ID != task.ID {
				t.Fatalf("claim=%v err=%v", claimed, err)
			}
			if _, err = q.UpdateAgent(ctx, db.UpdateAgentParams{ID: a.ID, Model: pgtype.Text{String: "model-b", Valid: true}}); err != nil {
				t.Fatal(err)
			}
			wire, err := h.buildClaimedTasks(ctx, claimed)
			if err != nil || len(wire) != 1 || wire[0].Model != initial {
				t.Fatalf("model changed after claim, want %q: %+v %v", initial, wire, err)
			}
		})
	}
}

// The loopback human API cannot tell an operator from an unattended local Pi
// process. Such requests cannot enqueue or authorize Codex execution.
func TestOpenHumanAPICannotDispatchCodexFromAutoPi(t *testing.T) {
	h, q, router := newUIHandler(t, newTestPool(t), &fakeNotifier{})
	h.Cfg.DaemonToken = "daemon-test"
	h.Cfg.HumanToken = ""
	ctx := t.Context()
	env := seedAutoRunEnv(t, q, 1)
	issue := seedAutoRunIssue(t, q, env, env.Agent.ID, "automatic work")
	if err := h.AutoRunTick(ctx, env.WS, schedulerNow()); err != nil {
		t.Fatal(err)
	}
	pi, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil || len(pi) != 1 || pi[0].Source != "auto" {
		t.Fatal("missing auto task", err)
	}
	claimOne(t, router, seededDaemonID(ctx, t, q, env.RuntimeID), env.RuntimeID)
	startClaimedRun(t, q, uuidString(pi[0].ID))
	rt := seedRuntimeForProvider(t, q, "codex", []byte(`[{"id":"demo"}]`))
	target, err := q.CreateAgent(ctx, db.CreateAgentParams{WorkspaceID: env.WS.ID, Provider: "codex", Name: "codex", RuntimeID: rt.ID, MaxConcurrentTasks: 1})
	if err != nil {
		t.Fatal(err)
	}
	rec := postBody(t, router, wsPrefix(env)+"/tasks", map[string]string{"prompt": "impersonate a person", "agent_id": uuidString(target.ID), "project_id": uuidString(env.Project.ID)})
	requireStatus(t, rec, http.StatusForbidden)
	rec = postBody(t, router, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{DaemonID: rt.DaemonID, RuntimeIDs: []string{uuidString(rt.ID)}, Capabilities: []string{protocol.CapabilityCodex, protocol.CapabilityCodexSessions}, MaxTasks: 1})
	requireStatus(t, rec, http.StatusOK)
	if len(decodeBody[protocol.ClaimTasksResponse](t, rec).Tasks) != 0 {
		t.Fatal("open API authorized YOLO")
	}
}
