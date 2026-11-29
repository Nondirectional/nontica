package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// TestCreateTaskDerivesFromProject pins AC4: project_id required, cwd is the
// project's root_path, workspace_id the project's own, and the response
// carries both ownership ids. A request carrying cwd is 400 (R10/design §0).
func TestCreateTaskDerivesFromProject(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	// cwd key → 400 with the derivation message.
	rec := postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"p","project_id":%q,"cwd":"/tmp"}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "cwd is derived from project") {
		t.Fatalf("body = %s", body)
	}

	// Missing project_id → 400.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks", `{"prompt":"p"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "project_id is required") {
		t.Fatalf("body = %s", body)
	}

	// Unknown project → 404.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"p","project_id":%q}`, uuid.NewString()))
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "project not found") {
		t.Fatalf("body = %s", body)
	}

	// A project of ANOTHER workspace → 404 (no leak).
	other := seedEnv(t, q, 4, 4)
	rec = postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"p","project_id":%q}`, uuidString(other.Project.ID)))
	requireStatus(t, rec, http.StatusNotFound)

	// Happy path.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"derived","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.Cwd != env.Project.RootPath {
		t.Fatalf("cwd = %q, want root_path %q", created.Cwd, env.Project.RootPath)
	}
	if created.ProjectID == nil || *created.ProjectID != uuidString(env.Project.ID) || created.WorkspaceID != uuidString(env.WS.ID) {
		t.Fatalf("project/workspace = %v/%s", created.ProjectID, created.WorkspaceID)
	}
	// Agent priority 3: the workspace agent (Nino lazy-created).
	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	if created.AgentID != ninoID {
		t.Fatalf("agent = %s, want the workspace nino %s", created.AgentID, ninoID)
	}

	// The pushed frame carries the same workspace routing.
	waitFor(func() bool { return notifier.taskCalls() > 0 })
	if got := notifier.taskWorkspaces[0]; got != uuidString(env.WS.ID) {
		t.Fatalf("task push routed to workspace %q, want %q", got, uuidString(env.WS.ID))
	}
}

// TestCreateTaskAgentPriority pins design §2.3: explicit agent_id wins; then
// project.default_agent_id; then the workspace's Nino. A cross-workspace
// agent_id is 400.
func TestCreateTaskAgentPriority(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)
	other := seedEnv(t, q, 4, 4)

	// Priority 1: explicit agent in the workspace.
	rec := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"p","project_id":%q,"agent_id":%q}`,
		uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.AgentID != uuidString(env.Agent.ID) {
		t.Fatalf("explicit agent ignored: %s", created.AgentID)
	}

	// Cross-workspace explicit agent → 400.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"p","project_id":%q,"agent_id":%q}`,
		uuidString(env.Project.ID), uuidString(other.Agent.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "agent belongs to another workspace") {
		t.Fatalf("body = %s", body)
	}

	// Priority 2: the project's default agent.
	if _, err := q.UpdateProject(ctx, db.UpdateProjectParams{
		ID:             env.Project.ID,
		DefaultAgentID: env.Agent.ID,
	}); err != nil {
		t.Fatalf("set default: %v", err)
	}
	rec = postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"p","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created = decodeBody[taskResponse](t, rec)
	if created.AgentID != uuidString(env.Agent.ID) {
		t.Fatalf("project default ignored: %s", created.AgentID)
	}

	// Priority 2b: the project default was deleted → falls back to Nino.
	if _, err := q.ClearDefaultAgent(ctx, db.ClearDefaultAgentParams{
		AgentID:     env.Agent.ID,
		WorkspaceID: env.WS.ID,
	}); err != nil {
		t.Fatalf("clear default: %v", err)
	}
	if err := q.DeleteAgent(ctx, env.Agent.ID); err != nil {
		t.Fatalf("delete agent: %v", err)
	}
	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	rec = postJSON(t, router, wsPrefix(env)+"/tasks",
		fmt.Sprintf(`{"prompt":"p","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created = decodeBody[taskResponse](t, rec)
	if created.AgentID != ninoID {
		t.Fatalf("missing project default must fall back to nino: got %s, want %s", created.AgentID, ninoID)
	}
}

// TestTaskIsolationAcrossWorkspaces pins AC7 at the HTTP layer: workspace B's
// task / issue / agent ids are 404 under workspace A's routes, and A's lists
// never contain B's rows.
func TestTaskIsolationAcrossWorkspaces(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	envA := seedEnv(t, q, 4, 4)
	envB := seedEnv(t, q, 4, 4)

	seed := func(env testEnv) string {
		task, err := q.CreateTask(ctx, db.CreateTaskParams{
			AgentID:     env.Agent.ID,
			Source:      "api",
			Prompt:      "iso",
			Cwd:         env.Project.RootPath,
			ProjectID:   env.Project.ID,
			WorkspaceID: env.WS.ID,
		})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		return uuidString(task.ID)
	}
	taskA, taskB := seed(envA), seed(envB)

	// B's task is invisible under A.
	rec := getJSON(t, router, wsPrefix(envA)+"/tasks/"+taskB)
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "task not found") {
		t.Fatalf("body = %s", body)
	}
	// A's task is visible under A.
	rec = getJSON(t, router, wsPrefix(envA)+"/tasks/"+taskA)
	requireStatus(t, rec, http.StatusOK)

	// Lists are scoped.
	rec = getJSON(t, router, wsPrefix(envA)+"/tasks")
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Tasks []taskResponse `json:"tasks"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, task := range list.Tasks {
		if task.WorkspaceID != uuidString(envA.WS.ID) {
			t.Fatalf("task %s from workspace %s leaked into A's list", task.ID, task.WorkspaceID)
		}
	}

	// Cancel B's task via A → 404, B's row untouched.
	rec = postJSON(t, router, wsPrefix(envA)+"/tasks/"+taskB+"/cancel", "")
	requireStatus(t, rec, http.StatusNotFound)
	row, err := q.GetTask(ctx, pgtype.UUID{Bytes: uuid.MustParse(taskB), Valid: true})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.Status != "queued" {
		t.Fatalf("cross-workspace cancel mutated the row: %q", row.Status)
	}
}
