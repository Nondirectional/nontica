package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// ninoKeyForTest builds the pgtype.Text for the workspace agent's system_key.
func ninoKeyForTest() pgtype.Text {
	return pgtype.Text{String: NinoSystemKey, Valid: true}
}

// ninoLookupParams is the workspace-scoped GetAgentBySystemKey params.
func ninoLookupParams(workspaceID pgtype.UUID) db.GetAgentBySystemKeyParams {
	return db.GetAgentBySystemKeyParams{
		WorkspaceID: workspaceID,
		SystemKey:   ninoKeyForTest(),
	}
}

// mkUserAgentParams creates params for an ordinary (no system_key) agent.
func mkUserAgentParams(name string) db.CreateAgentParams {
	return db.CreateAgentParams{Name: name, Provider: "pi", MaxConcurrentTasks: 1}
}

// mkUserAgentParamsFor creates params for an ordinary agent in one workspace.
func mkUserAgentParamsFor(workspaceID pgtype.UUID, name string) db.CreateAgentParams {
	p := mkUserAgentParams(name)
	p.WorkspaceID = workspaceID
	return p
}

// resetNinoForTest restores the workspace agent of env to the server
// constants when the test finishes.
//
// Tests may rename or re-instruct the shared rows; without this cleanup that
// state would leak into the next test (and into the developer's running
// instance). The row itself is kept: deleting it would orphan tasks that
// reference it.
func resetNinoForTest(t *testing.T, q *db.Queries, workspaceID pgtype.UUID) {
	t.Helper()
	row, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(workspaceID))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("load workspace agent: %v", err)
		}
		return
	}
	t.Cleanup(func() {
		resetCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := q.UpdateAgent(resetCtx, db.UpdateAgentParams{
			ID:          row.ID,
			Name:        pgtype.Text{String: NinoName, Valid: true},
			Instruction: pgtype.Text{String: NinoInstruction, Valid: true},
		}); err != nil {
			t.Errorf("restore workspace agent: %v", err)
		}
	})
}

// bootstrapNinoForWS POSTs the workspace's nino endpoint and returns
// (status, agent id).
func bootstrapNinoForWS(t *testing.T, router http.Handler, workspaceID string) (int, string) {
	t.Helper()
	rec := postJSON(t, router, "/api/workspaces/"+workspaceID+"/agents/nino", "")
	out := decodeBody[struct {
		ID string `json:"id"`
	}](t, rec)
	return rec.Code, out.ID
}

// removeNinoForTest deletes the workspace-agent row of one workspace so a
// test can observe its creation from scratch. Only rows without tasks can go:
// a task still referencing the agent would otherwise never be claimed
// (ClaimNextTask's EXISTS needs the agent row).
func removeNinoForTest(t *testing.T, q *db.Queries, workspaceID pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	row, err := q.GetAgentBySystemKey(ctx, ninoLookupParams(workspaceID))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("load workspace agent: %v", err)
		}
		return
	}
	n, err := q.CountActiveTasksByAgent(ctx, row.ID)
	if err != nil {
		t.Fatalf("count active tasks: %v", err)
	}
	if n > 0 {
		t.Skipf("workspace agent has %d active task(s); cannot observe its creation", n)
	}
	if err := q.DeleteAgent(ctx, row.ID); err != nil {
		t.Fatalf("delete workspace agent: %v", err)
	}
}

// TestBootstrapNinoIdempotent: the first POST creates the workspace agent
// (201, exactly one ui:agent push), the second finds it (200, no extra
// push), and both return the same row.
func TestBootstrapNinoIdempotent(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	wsID := uuidString(env.WS.ID)

	// The row is shared with the rest of the suite; start from empty so the
	// 201 branch is really exercised.
	removeNinoForTest(t, q, env.WS.ID)

	code1, id1 := bootstrapNinoForWS(t, router, wsID)
	if code1 != http.StatusCreated {
		t.Fatalf("first bootstrap status = %d, want 201", code1)
	}
	code2, id2 := bootstrapNinoForWS(t, router, wsID)
	if code2 != http.StatusOK {
		t.Fatalf("second bootstrap status = %d, want 200", code2)
	}
	if id1 == "" || id1 != id2 {
		t.Fatalf("bootstrap ids differ: %q vs %q", id1, id2)
	}

	row, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(env.WS.ID))
	if err != nil {
		t.Fatalf("get agent by system key: %v", err)
	}
	if row.Name != NinoName {
		t.Fatalf("name = %q, want %q", row.Name, NinoName)
	}
	if !row.Instruction.Valid || row.Instruction.String != NinoInstruction {
		t.Fatalf("instruction mismatch: %q", row.Instruction.String)
	}
	if len(notifier.agents) != 1 {
		t.Fatalf("NotifyAgentUpserted calls = %d, want 1", len(notifier.agents))
	}
	if got := notifier.agents[0].SystemKey; got != NinoSystemKey {
		t.Fatalf("pushed system_key = %q, want %q", got, NinoSystemKey)
	}
	if got := notifier.agentWorkspaces[0]; got != wsID {
		t.Fatalf("pushed workspace_id = %q, want %q", got, wsID)
	}
}

// TestNinoPerWorkspace: two workspaces each lazy-create their own Nino; the
// (workspace_id, system_key) partial unique index allows both (AC6). The
// top-level /api/agents/nino route is gone — the unscoped path is 404.
func TestNinoPerWorkspace(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	envA := seedEnv(t, q, 1, 1)
	envB := seedEnv(t, q, 1, 1)
	removeNinoForTest(t, q, envA.WS.ID)
	removeNinoForTest(t, q, envB.WS.ID)

	_, ninoA := bootstrapNinoForWS(t, router, uuidString(envA.WS.ID))
	_, ninoB := bootstrapNinoForWS(t, router, uuidString(envB.WS.ID))
	if ninoA == "" || ninoB == "" || ninoA == ninoB {
		t.Fatalf("workspace ninos must be distinct rows: %q vs %q", ninoA, ninoB)
	}
	rowA, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(envA.WS.ID))
	if err != nil {
		t.Fatalf("nino A: %v", err)
	}
	rowB, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(envB.WS.ID))
	if err != nil {
		t.Fatalf("nino B: %v", err)
	}
	if uuidString(rowA.WorkspaceID) != uuidString(envA.WS.ID) || uuidString(rowB.WorkspaceID) != uuidString(envB.WS.ID) {
		t.Fatalf("nino rows are not scoped to their workspaces: %s / %s", rowA.WorkspaceID, rowB.WorkspaceID)
	}

	// Deleting workspace B cascades its Nino; A's Nino survives.
	rec := requestJSON(t, router, http.MethodDelete, "/api/workspaces/"+uuidString(envB.WS.ID), "")
	requireStatus(t, rec, http.StatusNoContent)
	if _, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(envB.WS.ID)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("nino B must be cascade-deleted, got %v", err)
	}
	if _, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(envA.WS.ID)); err != nil {
		t.Fatalf("nino A must survive: %v", err)
	}
}

// TestCreateTaskWithoutAgentFallsToNino: a task created without agent_id and
// without a project default is assigned to the workspace's Nino, which the
// server materialises from the constants on first use.
func TestCreateTaskWithoutAgentFallsToNino(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	wsPath := "/api/workspaces/" + uuidString(env.WS.ID)

	// Start from a pristine row so the constants are what gets compared.
	removeNinoForTest(t, q, env.WS.ID)

	rec := postJSON(t, router, wsPath+"/tasks", fmt.Sprintf(`{"prompt":"nino fallback","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[struct {
		ID      string `json:"id"`
		AgentID string `json:"agent_id"`
	}](t, rec)
	// The task lands in the real queue; a developer daemon would pick it up
	// and run pi on it. Cancel while it is still queued (a claimed task is
	// left alone on purpose: that one is already someone else's process).
	taskID, err := parseUUID(task.ID)
	if err != nil {
		t.Fatalf("parse task id: %v", err)
	}
	t.Cleanup(func() {
		cancelCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, cancelErr := q.CancelQueuedTask(cancelCtx, taskID); cancelErr != nil && !errors.Is(cancelErr, pgx.ErrNoRows) {
			t.Errorf("cancel queued task: %v", cancelErr)
		}
	})

	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	if task.AgentID != ninoID {
		t.Fatalf("task agent_id = %q, want workspace agent %q", task.AgentID, ninoID)
	}

	row, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(env.WS.ID))
	if err != nil {
		t.Fatalf("get agent by system key: %v", err)
	}
	if row.Name != NinoName || !row.Instruction.Valid || row.Instruction.String != NinoInstruction {
		t.Fatalf("workspace agent = %s / %q, want constants", row.Name, row.Instruction.String)
	}
}

// TestListAgentsPutsNinoFirst: the workspace agent sorts before every user
// agent regardless of created_at, and the list only contains the workspace's
// rows (AC5/AC7).
func TestListAgentsPutsNinoFirst(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	envOther := seedEnv(t, q, 1, 1)
	ctx := context.Background()

	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	// Two user agents created after Nino, with names that sort before it.
	for _, name := range []string{"aaa-agent", "zzz-agent"} {
		if _, err := q.CreateAgent(ctx, mkUserAgentParamsFor(env.WS.ID, name)); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	// An agent in another workspace must not appear.
	if _, err := q.CreateAgent(ctx, mkUserAgentParamsFor(envOther.WS.ID, "other-ws-agent")); err != nil {
		t.Fatalf("create other-ws agent: %v", err)
	}

	rec := requestJSON(t, router, http.MethodGet, "/api/workspaces/"+uuidString(env.WS.ID)+"/agents", "")
	requireStatus(t, rec, http.StatusOK)
	out := decodeBody[struct {
		Agents []struct {
			ID          string `json:"id"`
			SystemKey   string `json:"system_key"`
			WorkspaceID string `json:"workspace_id"`
		} `json:"agents"`
	}](t, rec)
	if len(out.Agents) < 3 {
		t.Fatalf("agents = %d rows, want at least 3", len(out.Agents))
	}
	if out.Agents[0].ID != ninoID || out.Agents[0].SystemKey != NinoSystemKey {
		t.Fatalf("first agent = %s (key %q), want workspace agent %s", out.Agents[0].ID, out.Agents[0].SystemKey, ninoID)
	}
	for _, a := range out.Agents {
		if a.WorkspaceID != uuidString(env.WS.ID) {
			t.Fatalf("agent %s leaked from another workspace (%s)", a.ID, a.WorkspaceID)
		}
		if a.ID == ninoID && a.SystemKey != NinoSystemKey {
			t.Fatal("duplicate nino row in list; partial unique index broken")
		}
	}
}

// TestNinoGuards pins the workspace-agent protections (AC4): no delete, no
// rename, but instruction edits are allowed.
func TestNinoGuards(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	agentPath := "/api/workspaces/" + uuidString(env.WS.ID) + "/agents"

	_, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
	// The sub-tests below edit the shared row; put it back afterwards.
	resetNinoForTest(t, q, env.WS.ID)

	t.Run("delete is refused", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, agentPath+"/"+ninoID, "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "workspace agent cannot be deleted") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("rename is refused", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodPatch, agentPath+"/"+ninoID, `{"name":"x"}`)
		requireStatus(t, rec, http.StatusBadRequest)
		if body := rec.Body.String(); !strings.Contains(body, "cannot be renamed") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("same-name patch is a no-op 200", func(t *testing.T) {
		current, err := q.GetAgentBySystemKey(context.Background(), ninoLookupParams(env.WS.ID))
		if err != nil {
			t.Fatalf("load workspace agent: %v", err)
		}
		rec := requestJSON(t, router, http.MethodPatch, agentPath+"/"+ninoID, `{"name":`+strconv.Quote(current.Name)+`}`)
		requireStatus(t, rec, http.StatusOK)
	})

	t.Run("instruction edit is allowed", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodPatch, agentPath+"/"+ninoID, `{"instruction":"y"}`)
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[struct {
			Instruction *string `json:"instruction"`
		}](t, rec)
		if out.Instruction == nil || *out.Instruction != "y" {
			t.Fatalf("instruction = %v, want \"y\"", out.Instruction)
		}
	})
}
