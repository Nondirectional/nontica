package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// TestWorkspaceCRUD covers the whole lifecycle (R1–R3): create (409 on a
// duplicate name), get, patch, list, and delete.
func TestWorkspaceCRUD(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	name := "crud-ws-" + time.Now().Format("150405.000000000")

	// Create.
	rec := postJSON(t, router, "/api/workspaces", fmt.Sprintf(`{"name":%q}`, name))
	requireStatus(t, rec, http.StatusCreated)
	var created workspaceResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.Name != name {
		t.Fatalf("name = %q", created.Name)
	}
	if created.ID == "" || created.CreatedAt == "" {
		t.Fatalf("response incomplete: %+v", created)
	}

	// Trimmed empty name → 400.
	rec = postJSON(t, router, "/api/workspaces", `{"name":"   "}`)
	requireStatus(t, rec, http.StatusBadRequest)

	// Duplicate name → 409.
	rec = postJSON(t, router, "/api/workspaces", fmt.Sprintf(`{"name":%q}`, name))
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "workspace name already exists") {
		t.Fatalf("body = %s", body)
	}

	// GET via the scoped route (requireWorkspace resolves the row).
	path := "/api/workspaces/" + created.ID
	rec = getJSON(t, router, path)
	requireStatus(t, rec, http.StatusOK)

	// Unknown / malformed workspace ids.
	rec = getJSON(t, router, "/api/workspaces/"+uuid.NewString())
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "workspace not found") {
		t.Fatalf("body = %s", body)
	}
	rec = getJSON(t, router, "/api/workspaces/not-a-uuid")
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "invalid workspace id") {
		t.Fatalf("body = %s", body)
	}

	// PATCH renames; empty string is 400.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"renamed-ws"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err := q.GetWorkspace(ctx, pgtype.UUID{Bytes: uuid.MustParse(created.ID), Valid: true})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.Name != "renamed-ws" {
		t.Fatalf("rename not applied: %q", row.Name)
	}
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"  "}`)
	requireStatus(t, rec, http.StatusBadRequest)

	// List contains the workspace.
	rec = getJSON(t, router, "/api/workspaces")
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Workspaces []workspaceResponse `json:"workspaces"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	found := false
	for _, ws := range list.Workspaces {
		if ws.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created workspace missing from the list")
	}

	// DELETE.
	rec = requestJSON(t, router, http.MethodDelete, path, "")
	requireStatus(t, rec, http.StatusNoContent)
	if _, err := q.GetWorkspace(ctx, row.ID); !strings.Contains(errText(err), "no rows") {
		t.Fatalf("workspace row survived delete: %v", err)
	}
	if len(notifier.deletedWorkspaces) != 1 || notifier.deletedWorkspaces[0] != created.ID {
		t.Fatalf("workspace_deleted pushes = %v, want [%s]", notifier.deletedWorkspaces, created.ID)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestDeleteWorkspaceGuards pins the delete rules (R3/W9): active tasks 409,
// cascade removes every descendant row including task_message and
// task_supplement.
func TestDeleteWorkspaceGuards(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)

	// Active (queued) task blocks the delete.
	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "p",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env), "")
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "workspace has active tasks") {
		t.Fatalf("body = %s", body)
	}
	if _, err := q.GetWorkspace(ctx, env.WS.ID); err != nil {
		t.Fatalf("workspace must survive a refused delete: %v", err)
	}

	// Cancel the task (terminal), then delete: everything cascades.
	if _, err := q.CancelQueuedTask(ctx, task.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := q.CreateTaskMessages(ctx, db.CreateTaskMessagesParams{
		TaskID:            task.ID,
		Ids:               []pgtype.UUID{{Bytes: uuid.New(), Valid: true}},
		Seqs:              []int32{1},
		Types:             []string{"text"},
		Tools:             []string{""},
		CallIds:           []string{""},
		Contents:          []string{"hello"},
		Inputs:            []string{""},
		Outputs:           []string{""},
		OutputTruncations: []string{""},
	}); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if _, err := q.CreateSupplement(ctx, db.CreateSupplementParams{TaskID: task.ID, Message: "steer"}); err != nil {
		t.Fatalf("seed supplement: %v", err)
	}

	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env), "")
	requireStatus(t, rec, http.StatusNoContent)

	// Every descendant row must be gone (AC2).
	var tasks, msgs, supplements, issues, agents, projects, runtimes int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task WHERE workspace_id = $1`, env.WS.ID).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM task_message m LEFT JOIN task t ON t.id = m.task_id WHERE t.id IS NULL OR t.workspace_id = $1`,
		env.WS.ID).Scan(&msgs); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM task_supplement s LEFT JOIN task t ON t.id = s.task_id WHERE t.id IS NULL OR t.workspace_id = $1`,
		env.WS.ID).Scan(&supplements); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE workspace_id = $1`, env.WS.ID).Scan(&issues); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent WHERE workspace_id = $1`, env.WS.ID).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM project WHERE workspace_id = $1`, env.WS.ID).Scan(&projects); err != nil {
		t.Fatal(err)
	}
	if tasks != 0 || issues != 0 || agents != 0 || projects != 0 {
		t.Fatalf("cascade left rows: tasks=%d issues=%d agents=%d projects=%d", tasks, issues, agents, projects)
	}
	// The message / supplement counts above are global leftovers including
	// rows of other tests' live tasks; assert our task's rows specifically.
	var mineMsgs, mineSupp int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_message WHERE task_id = $1`, task.ID).Scan(&mineMsgs); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_supplement WHERE task_id = $1`, task.ID).Scan(&mineSupp); err != nil {
		t.Fatal(err)
	}
	if mineMsgs != 0 || mineSupp != 0 {
		t.Fatalf("task_message/task_supplement survived the cascade: %d/%d", mineMsgs, mineSupp)
	}
	_ = runtimes
	if len(notifier.deletedWorkspaces) == 0 {
		t.Fatal("no workspace_deleted push after the cascade delete")
	}
}

// TestWorkspaceDeleteMissingTaskCascadeIsRefusedWhileRunning: dispatched and
// running tasks block too (the 409 guard counts all three non-terminal
// statuses).
func TestWorkspaceDeleteRefusedWhileRunning(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)

	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID:     env.Agent.ID,
		Source:      "api",
		Prompt:      "p",
		Cwd:         env.Project.RootPath,
		ProjectID:   env.Project.ID,
		WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE task SET status = 'dispatched', runtime_id = $1, dispatched_at = now() WHERE id = $2`,
		env.RuntimeID, task.ID); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env), "")
	requireStatus(t, rec, http.StatusConflict)
	if _, err := q.GetWorkspace(ctx, env.WS.ID); err != nil {
		t.Fatalf("workspace must survive: %v", err)
	}
}

var _ = pgx.ErrNoRows // imported for the survival assertions above

// TestWorkspaceToolModel pins the workspace utility-model PATCH contract
// (12-11 §3.1): a `provider/id` selector is stored and echoed, "" clears the
// column, a malformed selector is 400 without touching the row, and one body
// may carry name + auto_run_config + tool_model together (a clear branch must
// never short-circuit the params builder — database-guidelines §Partial
// update, second shape of the bug).
func TestWorkspaceToolModel(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)
	path := wsPrefix(env)
	rename := "tool-model-ws-" + time.Now().Format("150405.000000000")
	const selector = "anthropic/claude-haiku-4-5"

	// Set, together with a rename and an auto-run config in the same body.
	rec := requestJSON(t, router, http.MethodPatch, path, fmt.Sprintf(
		`{"name":%q,"tool_model":%q,"auto_run_config":{"enabled":true,"timezone":"Asia/Shanghai","max_in_flight":2,"busy":[]}}`,
		rename, selector))
	requireStatus(t, rec, http.StatusOK)
	var patched workspaceResponse
	if err := json.NewDecoder(rec.Body).Decode(&patched); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if patched.ToolModel != selector {
		t.Fatalf("tool_model = %q, want %q", patched.ToolModel, selector)
	}
	if patched.Name != rename {
		t.Fatalf("name = %q, want %q", patched.Name, rename)
	}
	if len(patched.AutoRunConfig) == 0 || string(patched.AutoRunConfig) == "{}" {
		t.Fatalf("auto_run_config not stored: %s", patched.AutoRunConfig)
	}
	row, err := q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	if !row.ToolModel.Valid || row.ToolModel.String != selector {
		t.Fatalf("column tool_model = %+v", row.ToolModel)
	}
	if row.Name != rename {
		t.Fatalf("column name = %q", row.Name)
	}
	if len(notifier.workspaces) != 1 || notifier.workspaces[0].ToolModel != selector {
		t.Fatalf("workspace pushes = %+v", notifier.workspaces)
	}

	// Malformed selectors: 400 and the column keeps its value.
	for _, body := range []string{
		`{"tool_model":"no-selector"}`,
		`{"tool_model":"provider/with space"}`,
		`{"tool_model":"/missing-provider"}`,
		`{"tool_model":"missing-id/"}`,
		fmt.Sprintf(`{"tool_model":%q}`, "p/"+strings.Repeat("x", 200)),
	} {
		rec = requestJSON(t, router, http.MethodPatch, path, body)
		requireStatus(t, rec, http.StatusBadRequest)
	}
	row, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	if !row.ToolModel.Valid || row.ToolModel.String != selector {
		t.Fatalf("rejected PATCH changed tool_model: %+v", row.ToolModel)
	}
	if len(notifier.workspaces) != 1 {
		t.Fatalf("rejected PATCHes pushed %d workspace frames, want 1", len(notifier.workspaces))
	}

	// Only the FIRST separator is structural: model ids may contain '/'.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"tool_model":"openrouter/anthropic/claude-haiku-4-5"}`)
	requireStatus(t, rec, http.StatusOK)

	// "" clears the column and the response omits the key (omitempty).
	rec = requestJSON(t, router, http.MethodPatch, path, `{"tool_model":""}`)
	requireStatus(t, rec, http.StatusOK)
	if body := rec.Body.String(); strings.Contains(body, `"tool_model"`) {
		t.Fatalf("cleared workspace still echoes tool_model: %s", body)
	}
	row, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	if row.ToolModel.Valid {
		t.Fatalf("tool_model not cleared: %+v", row.ToolModel)
	}

	// An absent key keeps the column: re-set, then PATCH only the name.
	rec = requestJSON(t, router, http.MethodPatch, path, fmt.Sprintf(`{"tool_model":%q}`, selector))
	requireStatus(t, rec, http.StatusOK)
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"renamed-again"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	if !row.ToolModel.Valid || row.ToolModel.String != selector {
		t.Fatalf("absent key cleared tool_model: %+v", row.ToolModel)
	}

	// An explicit JSON null decodes to nil = "key absent" = keep the column
	// (workspace.go updateWorkspaceRequest: document the three-state rule).
	rec = requestJSON(t, router, http.MethodPatch, path, `{"tool_model":null}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetWorkspace(ctx, env.WS.ID)
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	if !row.ToolModel.Valid || row.ToolModel.String != selector {
		t.Fatalf("JSON null cleared tool_model: %+v", row.ToolModel)
	}
}
