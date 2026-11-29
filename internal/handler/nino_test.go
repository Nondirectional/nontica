package handler

import (
	"context"
	"errors"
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

// mkUserAgentParams creates params for an ordinary (no system_key) agent.
func mkUserAgentParams(name string) db.CreateAgentParams {
	return db.CreateAgentParams{Name: name, Provider: "pi", MaxConcurrentTasks: 1}
}

// resetNinoForTest restores the shared workspace-agent row to the server
// constants when the test finishes.
//
// The handler suite runs against one migrated database and system_key is
// globally unique, so every test that touches "Nino" touches the same row.
// Tests may rename or re-instruct it; without this cleanup that state would
// leak into the next test (and into the developer's running instance).
// The row itself is kept: deleting it would orphan tasks that reference it.
func resetNinoForTest(t *testing.T, q *db.Queries) {
	t.Helper()
	row, err := q.GetAgentBySystemKey(context.Background(), ninoKeyForTest())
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

// bootstrapNinoOnce POSTs /api/agents/nino and returns (status, agent id).
func bootstrapNinoOnce(t *testing.T, router http.Handler) (int, string) {
	t.Helper()
	rec := postJSON(t, router, "/api/agents/nino", "")
	out := decodeBody[struct {
		ID string `json:"id"`
	}](t, rec)
	return rec.Code, out.ID
}

// removeNinoForTest deletes the workspace-agent row so a test can observe
// its creation from scratch. Only rows without tasks can go: a task still
// referencing the agent would otherwise never be claimed (ClaimNextTask's
// EXISTS needs the agent row).
func removeNinoForTest(t *testing.T, q *db.Queries) {
	t.Helper()
	ctx := context.Background()
	row, err := q.GetAgentBySystemKey(ctx, ninoKeyForTest())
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

	// The row is shared with the rest of the suite; start from empty so the
	// 201 branch is really exercised.
	removeNinoForTest(t, q)

	code1, id1 := bootstrapNinoOnce(t, router)
	if code1 != http.StatusCreated {
		t.Fatalf("first bootstrap status = %d, want 201", code1)
	}
	code2, id2 := bootstrapNinoOnce(t, router)
	if code2 != http.StatusOK {
		t.Fatalf("second bootstrap status = %d, want 200", code2)
	}
	if id1 == "" || id1 != id2 {
		t.Fatalf("bootstrap ids differ: %q vs %q", id1, id2)
	}

	row, err := q.GetAgentBySystemKey(context.Background(), ninoKeyForTest())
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
}

// TestCreateTaskWithoutAgentFallsToNino: a task created without agent_id is
// assigned to the workspace agent, which the server materialises from the
// constants on first use (AC1).
func TestCreateTaskWithoutAgentFallsToNino(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)

	// Start from a pristine row so the constants are what gets compared.
	removeNinoForTest(t, q)

	rec := postJSON(t, router, "/api/tasks", `{"prompt":"nino fallback","cwd":"/tmp"}`)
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

	_, ninoID := bootstrapNinoOnce(t, router)
	if task.AgentID != ninoID {
		t.Fatalf("task agent_id = %q, want workspace agent %q", task.AgentID, ninoID)
	}

	row, err := q.GetAgentBySystemKey(context.Background(), ninoKeyForTest())
	if err != nil {
		t.Fatalf("get agent by system key: %v", err)
	}
	if row.Name != NinoName || !row.Instruction.Valid || row.Instruction.String != NinoInstruction {
		t.Fatalf("workspace agent = %s / %q, want constants", row.Name, row.Instruction.String)
	}
}

// TestListAgentsPutsNinoFirst: the workspace agent sorts before every user
// agent regardless of created_at (AC5).
func TestListAgentsPutsNinoFirst(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()

	_, ninoID := bootstrapNinoOnce(t, router)
	// Two user agents created after Nino, with names that sort before it.
	for _, name := range []string{"aaa-agent", "zzz-agent"} {
		if _, err := q.CreateAgent(ctx, mkUserAgentParams(name)); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	rec := requestJSON(t, router, http.MethodGet, "/api/agents", "")
	requireStatus(t, rec, http.StatusOK)
	out := decodeBody[struct {
		Agents []struct {
			ID        string `json:"id"`
			SystemKey string `json:"system_key"`
		} `json:"agents"`
	}](t, rec)
	if len(out.Agents) < 3 {
		t.Fatalf("agents = %d rows, want at least 3", len(out.Agents))
	}
	if out.Agents[0].ID != ninoID || out.Agents[0].SystemKey != NinoSystemKey {
		t.Fatalf("first agent = %s (key %q), want workspace agent %s", out.Agents[0].ID, out.Agents[0].SystemKey, ninoID)
	}
	for _, a := range out.Agents[1:] {
		if a.SystemKey == NinoSystemKey {
			t.Fatal("second nino row in list; partial unique index broken")
		}
	}
}

// TestNinoGuards pins the workspace-agent protections (AC4): no delete, no
// rename, but instruction edits are allowed.
func TestNinoGuards(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)

	_, ninoID := bootstrapNinoOnce(t, router)
	// The sub-tests below edit the shared row; put it back afterwards.
	resetNinoForTest(t, q)

	t.Run("delete is refused", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/"+ninoID, "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "workspace agent cannot be deleted") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("rename is refused", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodPatch, "/api/agents/"+ninoID, `{"name":"x"}`)
		requireStatus(t, rec, http.StatusBadRequest)
		if body := rec.Body.String(); !strings.Contains(body, "cannot be renamed") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("same-name patch is a no-op 200", func(t *testing.T) {
		current, err := q.GetAgentBySystemKey(context.Background(), ninoKeyForTest())
		if err != nil {
			t.Fatalf("load workspace agent: %v", err)
		}
		rec := requestJSON(t, router, http.MethodPatch, "/api/agents/"+ninoID, `{"name":`+strconv.Quote(current.Name)+`}`)
		requireStatus(t, rec, http.StatusOK)
	})

	t.Run("instruction edit is allowed", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodPatch, "/api/agents/"+ninoID, `{"instruction":"y"}`)
		requireStatus(t, rec, http.StatusOK)
		out := decodeBody[struct {
			Instruction *string `json:"instruction"`
		}](t, rec)
		if out.Instruction == nil || *out.Instruction != "y" {
			t.Fatalf("instruction = %v, want \"y\"", out.Instruction)
		}
	})
}
