package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// newTerminalTask creates one task and drives it to completed through the
// daemon endpoints, mirroring what a real runtime reports.
func newTerminalTask(t *testing.T, q *db.Queries, router http.Handler, env testEnv, prompt string) taskResponse {
	t.Helper()
	rec := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":%q,"project_id":%q}`, prompt, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)
	finishTurn(t, q, router, env, task.ID)
	return task
}

// TestTaskArchiveAndRestore covers the DELETE /tasks/{id} lifecycle: only
// terminal tasks archive, the archive idempotently replays 204 without a
// second push, restore answers the unarchived row, and a never-archived
// restore is a 404.
func TestTaskArchiveAndRestore(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	// Archive a terminal task → 204 + exactly one ui:task frame with
	// archived=true and a set archived_at.
	task := newTerminalTask(t, q, router, env, "archive me")
	before := notifier.taskCalls()
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+task.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	waitFor(func() bool { return notifier.taskCalls() > before })
	archived := notifier.tasks[len(notifier.tasks)-1]
	if !archived.Archived || archived.ArchivedAt == nil {
		t.Fatalf("pushed task archived=%v archived_at=%v, want true/set", archived.Archived, archived.ArchivedAt)
	}

	// Archiving a running task → 409 with the exact message and no push.
	running := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"still running","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, running, http.StatusCreated)
	runTask := decodeBody[taskResponse](t, running)
	claimOne(t, router, seededDaemonID(context.Background(), t, q, env.RuntimeID), env.RuntimeID)
	startClaimedRun(t, q, runTask.ID)
	before = notifier.taskCalls()
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+runTask.ID, "")
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "task is not terminal; cancel it first") {
		t.Fatalf("body = %s", body)
	}
	if notifier.taskCalls() != before {
		t.Fatalf("409 archive pushed %d extra frames", notifier.taskCalls()-before)
	}

	// Archiving twice → second 204 (idempotent), no second ui:task frame.
	before = notifier.taskCalls()
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+task.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	if notifier.taskCalls() != before {
		t.Fatalf("idempotent archive pushed %d extra frames", notifier.taskCalls()-before)
	}

	// Restore → 200 with archived=false and one more frame.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks/"+task.ID+"/restore", "")
	requireStatus(t, rec, http.StatusOK)
	restored := decodeBody[taskResponse](t, rec)
	if restored.Archived || restored.ArchivedAt != nil {
		t.Fatalf("restored archived=%v archived_at=%v, want false/unset", restored.Archived, restored.ArchivedAt)
	}
	if got := notifier.tasks[len(notifier.tasks)-1]; got.ID != restored.ID || got.Archived {
		t.Fatalf("restore push = %+v", got)
	}

	// Restoring a never-archived task → 404.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks/"+runTask.ID+"/restore", "")
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "task not found") {
		t.Fatalf("body = %s", body)
	}
	// A missing task archives as 404 too.
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+uuid.NewString(), "")
	requireStatus(t, rec, http.StatusNotFound)
}

// TestArchiveTaskSQLStatusPredicate pins the UPDATE's status backstop: a
// non-terminal row that slips past the handler's pre-check (a status change
// racing the archive) matches zero rows in the query instead of being
// archived. The handler turns that ErrNoRows into the same 409.
func TestArchiveTaskSQLStatusPredicate(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	rec := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"still queued","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	task := decodeBody[taskResponse](t, rec)

	// Direct call: the UPDATE itself refuses a queued row (ErrNoRows), so
	// the guard does not depend on the handler's check-then-update window.
	id, err := parseUUID(task.ID)
	if err != nil {
		t.Fatalf("parse task id: %v", err)
	}
	if _, err := q.ArchiveTask(context.Background(), id); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("ArchiveTask(queued) err = %v, want pgx.ErrNoRows", err)
	}
	if _, err := q.GetTask(context.Background(), id); err != nil {
		t.Fatalf("queued task vanished: %v", err)
	}
	_ = pool
}

func TestListTasksArchivedFilter(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	keep := newTerminalTask(t, q, router, env, "keep visible")
	archived := newTerminalTask(t, q, router, env, "archive me too")
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+archived.ID, "")
	requireStatus(t, rec, http.StatusNoContent)

	var out struct {
		Tasks []taskResponse `json:"tasks"`
	}
	// archived=1 → only archived rows, newest archived first. Archive the
	// second task as well so the archived_at DESC order is observable
	// ("keep visible" was archived last, so it leads).
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+keep.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	rec = getJSON(t, router, wsPrefix(env)+"/tasks?archived=1")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[struct {
		Tasks []taskResponse `json:"tasks"`
	}](t, rec)
	if len(out.Tasks) != 2 || out.Tasks[0].ID != keep.ID || !out.Tasks[0].Archived || out.Tasks[1].ID != archived.ID {
		t.Fatalf("archived=1 → %+v", out.Tasks)
	}

	// No param → everything (active + archived rows), the CLI-compatible default.
	rec = getJSON(t, router, wsPrefix(env)+"/tasks")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[struct {
		Tasks []taskResponse `json:"tasks"`
	}](t, rec)
	if len(out.Tasks) != 2 {
		t.Fatalf("default list → %d rows, want 2 (archived stays listed)", len(out.Tasks))
	}

	// archived=0 → active rows only. Restore "keep visible" so exactly one
	// un-archived row remains.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks/"+keep.ID+"/restore", "")
	requireStatus(t, rec, http.StatusOK)
	rec = getJSON(t, router, wsPrefix(env)+"/tasks?archived=0")
	requireStatus(t, rec, http.StatusOK)
	out = decodeBody[struct {
		Tasks []taskResponse `json:"tasks"`
	}](t, rec)
	if len(out.Tasks) != 1 || out.Tasks[0].ID != keep.ID || out.Tasks[0].Archived {
		t.Fatalf("archived=0 → %+v", out.Tasks)
	}

	// A value that is neither 1/true nor 0/false → 400.
	rec = getJSON(t, router, wsPrefix(env)+"/tasks?archived=maybe")
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "archived must be 1 or 0") {
		t.Fatalf("body = %s", body)
	}
	_ = q
}

// TestSnapshotExcludesArchivedTasks pins PRD D4: the snapshot's task map
// carries active rows only; an archived task disappears from the snapshot
// while the workspace it belongs to still answers for it over REST.
func TestSnapshotExcludesArchivedTasks(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)

	task := newTerminalTask(t, q, router, env, "snapshot visibility")
	frame, err := h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
	if err != nil {
		t.Fatalf("buildSnapshot: %v", err)
	}
	var msg protocol.Message
	if err = json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("unmarshal snapshot frame: %v", err)
	}
	var payload protocol.UISnapshotPayload
	if err = json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal snapshot payload: %v", err)
	}
	if len(payload.Tasks) != 1 {
		t.Fatalf("active snapshot tasks = %d, want 1", len(payload.Tasks))
	}

	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/tasks/"+task.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	frame, err = h.buildSnapshot(context.Background(), uuidString(env.WS.ID))
	if err != nil {
		t.Fatalf("buildSnapshot after archive: %v", err)
	}
	if err = json.Unmarshal(frame, &msg); err != nil {
		t.Fatalf("unmarshal snapshot frame: %v", err)
	}
	if err = json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal snapshot payload: %v", err)
	}
	for _, raw := range payload.Tasks {
		var view taskResponse
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatalf("unmarshal snapshot task: %v", err)
		}
		if view.Archived {
			t.Fatalf("snapshot carries archived task %s", view.ID)
		}
	}
	if len(payload.Tasks) != 0 {
		t.Fatalf("snapshot after archive = %d tasks, want 0", len(payload.Tasks))
	}
	_ = q
}
