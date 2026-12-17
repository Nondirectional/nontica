package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/uiws"
	db "nontica/pkg/db/generated"
)

// reportCommandsBody renders one daemon report. The daemon id is what proves
// the runtime belongs to the reporter (the bearer token is server-wide).
func reportCommandsBody(daemonID, runtimeID, agentID, projectID, cwd, commands, piVersion string) string {
	project := ""
	if projectID != "" {
		project = fmt.Sprintf(`,"project_id":%q`, projectID)
	}
	version := ""
	if piVersion != "" {
		version = fmt.Sprintf(`,"pi_version":%q`, piVersion)
	}
	return fmt.Sprintf(
		`{"daemon_id":%q,"request_id":"req-1","runtime_id":%q,"agent_id":%q,"cwd":%q%s,"commands":%s%s}`,
		daemonID, runtimeID, agentID, cwd, project, commands, version)
}

// runtimeDaemonID reads the daemon id that registered the seeded runtime.
func runtimeDaemonID(t *testing.T, q *db.Queries, runtimeID pgtype.UUID) string {
	t.Helper()
	rt, err := q.GetAgentRuntime(context.Background(), runtimeID)
	if err != nil {
		t.Fatalf("get runtime: %v", err)
	}
	return rt.DaemonID
}

// commandsPath is the workspace-scoped commands route of env.
func commandsPath(env testEnv, agentID, projectID string) string {
	path := wsPath(env) + "/commands?agent_id=" + agentID
	if projectID != "" {
		path += "&project_id=" + projectID
	}
	return path
}

// TestRuntimeCommandsRoundTrip pins the storage contract of
// 12-13-composer-slash-commands: a daemon report lands in runtime_commands, the
// GET replays exactly those commands, a second report overwrites the same key
// (fetched_at moves forward), and a workspace-level row (no project) never
// overwrites the project row — the two are separate cache entries.
func TestRuntimeCommandsRoundTrip(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)

	daemonID := runtimeDaemonID(t, q, env.RuntimeID)
	runtimeID := uuidString(env.RuntimeID)
	agentID := uuidString(env.Agent.ID)
	projectID := uuidString(env.Project.ID)

	first := `[{"name":"review","description":"审查改动","source":"prompt","path":"/home/u/.pi/agent/prompts/review.md","scope":"user","origin":"top-level"}]`
	rec := postJSON(t, router, "/api/daemon/runtime-commands",
		reportCommandsBody(daemonID, runtimeID, agentID, projectID, env.Project.RootPath, first, "1.6.1"))
	requireStatus(t, rec, http.StatusNoContent)

	// The report pushed exactly one ui:commands frame for the agent's
	// workspace, carrying the stored stamp (not the daemon's clock).
	pushes := notifier.commandPushesSnapshot()
	if len(pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(pushes))
	}
	if pushes[0].workspaceID != uuidString(env.WS.ID) {
		t.Fatalf("push workspace = %q, want %q", pushes[0].workspaceID, uuidString(env.WS.ID))
	}
	if pushes[0].payload.FetchedAt == "" || pushes[0].payload.RuntimeID != runtimeID {
		t.Fatalf("push payload = %+v", pushes[0].payload)
	}

	rec = getJSON(t, router, commandsPath(env, agentID, projectID))
	requireStatus(t, rec, http.StatusOK)
	got := decodeBody[commandCatalogResponse](t, rec)
	if len(got.Commands) != 1 || got.Commands[0].Name != "review" || got.Commands[0].Scope != "user" {
		t.Fatalf("commands = %+v", got.Commands)
	}
	if got.RuntimeID != runtimeID || got.PiVersion != "1.6.1" || got.Cwd != env.Project.RootPath {
		t.Fatalf("catalog = %+v", got)
	}
	firstFetchedAt, err := time.Parse(time.RFC3339Nano, got.FetchedAt)
	if err != nil {
		t.Fatalf("fetched_at %q is not RFC3339Nano: %v", got.FetchedAt, err)
	}

	// A second report for the same key overwrites it (one row, newest wins).
	second := `[{"name":"deploy","source":"skill","path":"/repo/.pi/skills/deploy","scope":"project","origin":"top-level"}]`
	rec = postJSON(t, router, "/api/daemon/runtime-commands",
		reportCommandsBody(daemonID, runtimeID, agentID, projectID, env.Project.RootPath, second, ""))
	requireStatus(t, rec, http.StatusNoContent)

	rec = getJSON(t, router, commandsPath(env, agentID, projectID))
	requireStatus(t, rec, http.StatusOK)
	got = decodeBody[commandCatalogResponse](t, rec)
	if len(got.Commands) != 1 || got.Commands[0].Name != "deploy" {
		t.Fatalf("commands after overwrite = %+v", got.Commands)
	}
	if got.PiVersion != "" {
		t.Fatalf("pi_version = %q, want it cleared by the newer report", got.PiVersion)
	}
	secondFetchedAt, err := time.Parse(time.RFC3339Nano, got.FetchedAt)
	if err != nil {
		t.Fatalf("fetched_at %q is not RFC3339Nano: %v", got.FetchedAt, err)
	}
	if secondFetchedAt.Before(firstFetchedAt) {
		t.Fatalf("fetched_at moved backwards: %v → %v", firstFetchedAt, secondFetchedAt)
	}

	// Workspace-level (no project) is its own row: it must neither read nor
	// destroy the project catalog.
	workspaceLevel := `[{"name":"note","source":"prompt","path":"/ws/prompts/note.md","scope":"user","origin":"top-level"}]`
	rec = postJSON(t, router, "/api/daemon/runtime-commands",
		reportCommandsBody(daemonID, runtimeID, agentID, "", "/tmp/workspace-cwd", workspaceLevel, ""))
	requireStatus(t, rec, http.StatusNoContent)

	rec = getJSON(t, router, commandsPath(env, agentID, ""))
	requireStatus(t, rec, http.StatusOK)
	noProject := decodeBody[commandCatalogResponse](t, rec)
	if len(noProject.Commands) != 1 || noProject.Commands[0].Name != "note" || noProject.Cwd != "/tmp/workspace-cwd" {
		t.Fatalf("workspace-level catalog = %+v", noProject)
	}
	rec = getJSON(t, router, commandsPath(env, agentID, projectID))
	requireStatus(t, rec, http.StatusOK)
	if stillProject := decodeBody[commandCatalogResponse](t, rec); stillProject.Commands[0].Name != "deploy" {
		t.Fatalf("the workspace-level report overwrote the project row: %+v", stillProject.Commands)
	}

	// The NULL-project key must collapse too: UNIQUE NULLS NOT DISTINCT is the
	// only reason a second workspace-level report rewrites the row instead of
	// piling up one row per probe.
	newerWorkspaceLevel := `[{"name":"note2","source":"prompt","path":"/ws/prompts/note2.md","scope":"user","origin":"top-level"}]`
	rec = postJSON(t, router, "/api/daemon/runtime-commands",
		reportCommandsBody(daemonID, runtimeID, agentID, "", "/tmp/workspace-cwd", newerWorkspaceLevel, ""))
	requireStatus(t, rec, http.StatusNoContent)

	ctx := context.Background()
	var projectRows, workspaceRows int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM runtime_commands WHERE runtime_id=$1 AND agent_id=$2 AND project_id=$3`,
		env.RuntimeID, env.Agent.ID, env.Project.ID).Scan(&projectRows); err != nil {
		t.Fatalf("count project rows: %v", err)
	}
	if projectRows != 1 {
		t.Fatalf("project rows = %d, want the repeated reports collapsed into 1", projectRows)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM runtime_commands WHERE agent_id=$1 AND project_id IS NULL`,
		env.Agent.ID).Scan(&workspaceRows); err != nil {
		t.Fatalf("count workspace-level rows: %v", err)
	}
	if workspaceRows != 1 {
		t.Fatalf("workspace-level rows = %d, want the NULL project key collapsed into 1", workspaceRows)
	}
	rec = getJSON(t, router, commandsPath(env, agentID, ""))
	requireStatus(t, rec, http.StatusOK)
	if latest := decodeBody[commandCatalogResponse](t, rec); len(latest.Commands) != 1 || latest.Commands[0].Name != "note2" {
		t.Fatalf("workspace-level catalog = %+v, want the newest probe", latest.Commands)
	}

	// Every report pushed a frame (the overwrites re-broadcast included).
	if pushes = notifier.commandPushesSnapshot(); len(pushes) != 4 {
		t.Fatalf("pushes = %d, want 4", len(pushes))
	}
}

// TestReportRuntimeCommandsRejectsForeignRuntime pins the ownership check: the
// static daemon token is server-wide, so only the daemon that registered a
// runtime may report for it — and a foreign runtime is 404, never 403.
func TestReportRuntimeCommandsRejectsForeignRuntime(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	other := seedEnv(t, q, 1, 1)

	foreignDaemonID := runtimeDaemonID(t, q, env.RuntimeID)
	rec := postJSON(t, router, "/api/daemon/runtime-commands", reportCommandsBody(
		foreignDaemonID, uuidString(other.RuntimeID), uuidString(other.Agent.ID), "", "/tmp/x", `[]`, ""))
	requireStatus(t, rec, http.StatusNotFound)

	ownDaemonID := runtimeDaemonID(t, q, other.RuntimeID)
	rec = postJSON(t, router, "/api/daemon/runtime-commands", reportCommandsBody(
		ownDaemonID, uuid.NewString(), uuidString(other.Agent.ID), "", "/tmp/x", `[]`, ""))
	requireStatus(t, rec, http.StatusNotFound)

	// A project from another workspace is a 404 as well: storing it would put a
	// row in this agent's key space that no GET of this workspace can read.
	rec = postJSON(t, router, "/api/daemon/runtime-commands", reportCommandsBody(
		ownDaemonID, uuidString(other.RuntimeID), uuidString(other.Agent.ID),
		uuidString(env.Project.ID), "/tmp/x", `[]`, ""))
	requireStatus(t, rec, http.StatusNotFound)

	if pushes := notifier.commandPushesSnapshot(); len(pushes) != 0 {
		t.Fatalf("a rejected report must not broadcast, got %d frames", len(pushes))
	}
}

// TestReportRuntimeCommandsValidation covers the 400s and the "empty list is a
// real answer" rule.
func TestReportRuntimeCommandsValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	daemonID := runtimeDaemonID(t, q, env.RuntimeID)
	runtimeID := uuidString(env.RuntimeID)
	agentID := uuidString(env.Agent.ID)

	cases := []struct {
		name string
		body string
	}{
		{"missing daemon id", fmt.Sprintf(`{"runtime_id":%q,"agent_id":%q,"cwd":"/tmp","commands":[]}`, runtimeID, agentID)},
		{"missing runtime id", fmt.Sprintf(`{"daemon_id":%q,"agent_id":%q,"cwd":"/tmp","commands":[]}`, daemonID, agentID)},
		{"missing agent id", fmt.Sprintf(`{"daemon_id":%q,"runtime_id":%q,"cwd":"/tmp","commands":[]}`, daemonID, runtimeID)},
		{"missing cwd", fmt.Sprintf(`{"daemon_id":%q,"runtime_id":%q,"agent_id":%q,"commands":[]}`, daemonID, runtimeID, agentID)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postJSON(t, router, "/api/daemon/runtime-commands", tc.body)
			requireStatus(t, rec, http.StatusBadRequest)
		})
	}

	// A nil commands list is stored as [] — the column and the desktop both
	// expect an array, never JSON null.
	rec := postJSON(t, router, "/api/daemon/runtime-commands",
		fmt.Sprintf(`{"daemon_id":%q,"runtime_id":%q,"agent_id":%q,"cwd":"/tmp","project_id":%q}`,
			daemonID, runtimeID, agentID, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusNoContent)
	rec = getJSON(t, router, commandsPath(env, agentID, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusOK)
	if body := strings.TrimSpace(rec.Body.String()); strings.Contains(body, `"commands":null`) {
		t.Fatalf("commands must never be null on the wire: %s", body)
	}
}

// TestListCommandsValidation pins the read-side contract: agent_id is
// mandatory, a foreign agent is 404 (no existence leak) and a never-probed pair
// answers JSON null (not an empty catalog).
func TestListCommandsValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	other := seedEnv(t, q, 1, 1)

	rec := getJSON(t, router, wsPath(env)+"/commands")
	requireStatus(t, rec, http.StatusBadRequest)

	rec = getJSON(t, router, wsPath(env)+"/commands?agent_id="+uuidString(other.Agent.ID))
	requireStatus(t, rec, http.StatusNotFound)

	rec = getJSON(t, router, commandsPath(env, uuidString(env.Agent.ID), ""))
	requireStatus(t, rec, http.StatusOK)
	var neverProbed *commandCatalogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &neverProbed); err != nil {
		t.Fatalf("decode null body: %v", err)
	}
	if neverProbed != nil {
		t.Fatalf("a never-probed pair must answer null, got %+v", neverProbed)
	}
}

// TestRefreshCommandsDispatches pins the target selection of POST
// …/commands/refresh: an online bound runtime gets a directed request with the
// project root as cwd, an unbound agent falls back to a broadcast (empty
// runtime id) whose cwd is the workspace directory, and the response is 202
// with a correlation id.
func TestRefreshCommandsDispatches(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	ctx := context.Background()

	agentID := uuidString(env.Agent.ID)
	projectID := uuidString(env.Project.ID)
	rec := postJSON(t, router, wsPath(env)+"/commands/refresh",
		fmt.Sprintf(`{"agent_id":%q,"project_id":%q}`, agentID, projectID))
	requireStatus(t, rec, http.StatusAccepted)
	directed := decodeBody[refreshCommandsResponse](t, rec)
	if directed.RequestID == "" || directed.Dispatched != 1 {
		t.Fatalf("refresh response = %+v, want one directed dispatch and a request id", directed)
	}

	requests := notifier.commandRequestsSnapshot()
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	req := requests[0]
	if req.runtimeID != uuidString(env.RuntimeID) || req.payload.RuntimeID != uuidString(env.RuntimeID) {
		t.Fatalf("refresh must target the agent's online runtime, got %q / %q", req.runtimeID, req.payload.RuntimeID)
	}
	if req.payload.RequestID != directed.RequestID {
		t.Fatalf("payload request id %q != response %q", req.payload.RequestID, directed.RequestID)
	}
	if req.payload.AgentID != agentID || req.payload.ProjectID != projectID || req.payload.Cwd != env.Project.RootPath {
		t.Fatalf("payload = %+v", req.payload)
	}
	// The agent configuration travels as a snapshot: skills / MCP switches must
	// not be re-read by the daemon, and an empty list stays `[]` (not null).
	if req.payload.Agent.Skills == nil {
		t.Fatal("skills must be an empty array, never null")
	}

	// An unbound agent cannot be targeted: the request is broadcast and cwd is
	// the workspace directory (the cwd a project-less conversation runs in).
	unbound, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID:        env.WS.ID,
		Name:               "unbound-" + uuid.NewString(),
		Provider:           "pi",
		MaxConcurrentTasks: 1,
	})
	if err != nil {
		t.Fatalf("create unbound agent: %v", err)
	}
	rec = postJSON(t, router, wsPath(env)+"/commands/refresh",
		fmt.Sprintf(`{"agent_id":%q}`, uuidString(unbound.ID)))
	requireStatus(t, rec, http.StatusAccepted)
	broadcast := decodeBody[refreshCommandsResponse](t, rec)
	if broadcast.Dispatched < 1 {
		t.Fatalf("dispatched = %d, want at least one online runtime", broadcast.Dispatched)
	}
	requests = notifier.commandRequestsSnapshot()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	if requests[1].runtimeID != "" || requests[1].payload.RuntimeID != "" {
		t.Fatalf("an unbound agent must broadcast, got runtime %q", requests[1].runtimeID)
	}
	if !strings.HasSuffix(requests[1].payload.Cwd, uuidString(env.WS.ID)) {
		t.Fatalf("workspace-level cwd = %q, want it under the workspace directory", requests[1].payload.Cwd)
	}
	if requests[1].payload.ProjectID != "" {
		t.Fatalf("project_id = %q, want empty for a project-less refresh", requests[1].payload.ProjectID)
	}

	// Validation: cross-workspace agent and a foreign project are 404, a
	// missing agent id is 400.
	other := seedEnv(t, q, 1, 1)
	rec = postJSON(t, router, wsPath(env)+"/commands/refresh",
		fmt.Sprintf(`{"agent_id":%q}`, uuidString(other.Agent.ID)))
	requireStatus(t, rec, http.StatusNotFound)
	rec = postJSON(t, router, wsPath(env)+"/commands/refresh",
		fmt.Sprintf(`{"agent_id":%q,"project_id":%q}`, agentID, uuidString(other.Project.ID)))
	requireStatus(t, rec, http.StatusNotFound)
	rec = postJSON(t, router, wsPath(env)+"/commands/refresh", `{}`)
	requireStatus(t, rec, http.StatusBadRequest)
}

// TestNotifyCommandsFrameShape is the wire-envelope test every ui:* frame needs
// (cross-layer guide §Mistake 0): a real hub, real wire bytes. The desktop
// mirrors protocol.UICommandsPayload field by field, so a bare DTO or a renamed
// key here would silently leave the composer's menu empty.
func TestNotifyCommandsFrameShape(t *testing.T) {
	hub := uiws.NewHub(slog.New(slog.NewTextHandler(io.Discard, nil)))
	hub.SetSnapshotFunc(func(_ context.Context, _ string) ([]byte, error) {
		return json.Marshal(protocol.Message{
			Type:    protocol.EventUISnapshot,
			Payload: mustMarshalRaw(protocol.UISnapshotPayload{WorkspaceID: "ws-a"}),
		})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(uiws.WithWorkspaceID(r.Context(), "ws-a"))
		hub.HandleWebSocket(w, r)
	}))
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	deadline := time.Now().Add(3 * time.Second)
	for hub.ClientCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if hub.ClientCount() != 1 {
		t.Fatalf("client count = %d, want 1", hub.ClientCount())
	}

	notifier := NewHubNotifier(nil, hub)
	notifier.NotifyCommands("ws-a", protocol.UICommandsPayload{
		Provider:    protocol.ProviderPi,
		WorkspaceID: "ws-a",
		AgentID:     "agent-1",
		RuntimeID:   "runtime-1",
		Cwd:         "/repo",
		Commands: []protocol.CommandInfo{{
			Name: "review", Description: "审查改动", Source: "prompt",
			Path: "/home/u/.pi/agent/prompts/review.md", Scope: "user", Origin: "top-level",
		}},
		FetchedAt: "2026-12-13T10:00:00Z",
	})

	msg := mustReadWsFrame(t, conn)
	if msg.Type == protocol.EventUISnapshot {
		msg = mustReadWsFrame(t, conn)
	}
	if msg.Type != protocol.EventUICommands {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUICommands)
	}

	// Decode into a generic map first: the keys themselves are the contract
	// (omitempty on project_id / pi_version is part of it).
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(msg.Payload, &keys); err != nil {
		t.Fatalf("unmarshal payload keys %s: %v", msg.Payload, err)
	}
	for _, want := range []string{"provider", "workspace_id", "agent_id", "runtime_id", "cwd", "commands", "fetched_at"} {
		if _, ok := keys[want]; !ok {
			t.Fatalf("payload is missing %q: %s", want, msg.Payload)
		}
	}
	for _, absent := range []string{"project_id", "pi_version"} {
		if _, ok := keys[absent]; ok {
			t.Fatalf("empty %q must be omitted: %s", absent, msg.Payload)
		}
	}

	var payload protocol.UICommandsPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload %s: %v", msg.Payload, err)
	}
	if payload.Provider != protocol.ProviderPi || payload.WorkspaceID != "ws-a" || payload.AgentID != "agent-1" || payload.RuntimeID != "runtime-1" || payload.Cwd != "/repo" {
		t.Fatalf("payload = %+v", payload)
	}
	if len(payload.Commands) != 1 || payload.Commands[0].Name != "review" || payload.Commands[0].Description != "审查改动" {
		t.Fatalf("commands = %+v", payload.Commands)
	}
	if payload.FetchedAt != "2026-12-13T10:00:00Z" {
		t.Fatalf("fetched_at = %q", payload.FetchedAt)
	}
}

func TestCommandsRejectCrossEngineCatalogs(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	codex, err := q.CreateAgent(t.Context(), db.CreateAgentParams{
		WorkspaceID: env.WS.ID, Name: "codex-" + uuid.NewString(), Provider: protocol.ProviderCodex, MaxConcurrentTasks: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := postJSON(t, router, wsPath(env)+"/commands/refresh", fmt.Sprintf(`{"agent_id":%q,"project_id":%q}`, uuidString(codex.ID), uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusAccepted)
	if decodeBody[refreshCommandsResponse](t, rec).Dispatched != 0 || len(notifier.commandRequestsSnapshot()) != 0 {
		t.Fatal("Codex agent triggered a Pi command probe")
	}
	rt := seedRuntimeForProvider(t, q, protocol.ProviderCodex, nil)
	for _, body := range []string{
		reportCommandsBody(rt.DaemonID, uuidString(rt.ID), uuidString(env.Agent.ID), "", "/p", "[]", ""),
		reportCommandsBody(runtimeDaemonID(t, q, env.RuntimeID), uuidString(env.RuntimeID), uuidString(codex.ID), "", "/p", "[]", ""),
	} {
		requireStatus(t, postJSON(t, router, "/api/daemon/runtime-commands", body), http.StatusBadRequest)
	}
}
