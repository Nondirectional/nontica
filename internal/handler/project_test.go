package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// TestProjectCRUD covers R6–R9: create with validation, duplicate root_path
// 409, cross-workspace default agent 400, patch (including set/clear
// semantics), get scoped to the workspace, list, delete guard + cascade.
func TestProjectCRUD(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 4, 4)
	other := seedEnv(t, q, 4, 4)
	projectsPath := wsPrefix(env) + "/projects"

	// Create: relative root_path → 400.
	rec := postJSON(t, router, projectsPath, `{"name":"rel","root_path":"relative/path"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "root_path must be an absolute path") {
		t.Fatalf("body = %s", body)
	}

	// Create: empty root_path → 400.
	rec = postJSON(t, router, projectsPath, `{"name":"empty","root_path":"  "}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "root_path is required") {
		t.Fatalf("body = %s", body)
	}

	// Create: nonexistent directory is fine (W6 — no existence check).
	rootPath := "/tmp/nontica-proj-test-" + uuid.NewString()
	rec = postJSON(t, router, projectsPath, fmt.Sprintf(
		`{"name":"proj","root_path":%q,"default_agent_id":%q,"instruction":"be brief","context_files":[{"path":"a.md","content_base64":%q}]}`,
		rootPath, uuidString(env.Agent.ID), base64.StdEncoding.EncodeToString([]byte("hello"))))
	requireStatus(t, rec, http.StatusCreated)
	var created projectResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.RootPath != rootPath || created.Instruction != "be brief" {
		t.Fatalf("created = %+v", created)
	}
	if created.DefaultAgentID == nil || *created.DefaultAgentID != uuidString(env.Agent.ID) {
		t.Fatalf("default_agent_id = %v", created.DefaultAgentID)
	}
	if len(created.ContextFiles) != 1 || created.ContextFiles[0].Path != "a.md" || created.ContextFiles[0].Size != 5 {
		t.Fatalf("context_files view = %+v (must never carry content)", created.ContextFiles)
	}
	if strings.Contains(rec.Body.String(), "content_base64") {
		t.Fatal("create response leaks content_base64")
	}

	// Trailing slash is normalised away (a different name, same result).
	rec = postJSON(t, router, projectsPath, fmt.Sprintf(`{"name":"slashy","root_path":%q}`, "/tmp/nontica-slash-test/"))
	requireStatus(t, rec, http.StatusCreated)
	var slashy projectResponse
	if err := json.NewDecoder(rec.Body).Decode(&slashy); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if slashy.RootPath != "/tmp/nontica-slash-test" {
		t.Fatalf("trailing slash not normalised: %q", slashy.RootPath)
	}

	// Duplicate root_path (same workspace) → 409.
	rec = postJSON(t, router, projectsPath, fmt.Sprintf(`{"name":"dup","root_path":%q}`, rootPath))
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "project root_path already exists") {
		t.Fatalf("body = %s", body)
	}

	// Same root_path in ANOTHER workspace is fine (uniqueness is per ws).
	rec = postJSON(t, router, wsPrefix(other)+"/projects", fmt.Sprintf(`{"name":"dup-other-ws","root_path":%q}`, rootPath))
	requireStatus(t, rec, http.StatusCreated)

	// Cross-workspace default agent → 400.
	rec = postJSON(t, router, projectsPath, fmt.Sprintf(
		`{"name":"xws","root_path":"/tmp/x-%s","default_agent_id":%q}`, uuid.NewString(), uuidString(other.Agent.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "default agent belongs to another workspace") {
		t.Fatalf("body = %s", body)
	}

	// GET scoped: the other workspace's project is 404.
	rec = getJSON(t, router, projectsPath+"/"+created.ID)
	requireStatus(t, rec, http.StatusOK)
	rec = getJSON(t, router, wsPrefix(other)+"/projects/"+created.ID)
	requireStatus(t, rec, http.StatusNotFound)

	// PATCH: rename, clear instruction ("" → ''), replace context files, and
	// clear the default agent.
	path := projectsPath + "/" + created.ID
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"proj2","instruction":"","context_files":[]}`)
	requireStatus(t, rec, http.StatusOK)
	var patched projectResponse
	if err := json.NewDecoder(rec.Body).Decode(&patched); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if patched.Name != "proj2" || patched.Instruction != "" || len(patched.ContextFiles) != 0 {
		t.Fatalf("patched = %+v", patched)
	}
	row, err := q.GetProject(ctx, pgtype.UUID{Bytes: uuid.MustParse(created.ID), Valid: true})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.Instruction != "" || string(row.ContextFiles) != "[]" {
		t.Fatalf("row after patch: instruction=%q files=%s", row.Instruction, row.ContextFiles)
	}

	// PATCH with an absent field leaves everything alone (COALESCE rule).
	rec = requestJSON(t, router, http.MethodPatch, path, `{}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetProject(ctx, row.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.Name != "proj2" {
		t.Fatalf("empty patch changed the name: %q", row.Name)
	}

	// PATCH bad root_path → 400.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"root_path":"nope"}`)
	requireStatus(t, rec, http.StatusBadRequest)

	// PATCH duplicate root_path → 409.
	rec = requestJSON(t, router, http.MethodPatch, path, fmt.Sprintf(`{"root_path":%q}`, env.Project.RootPath))
	requireStatus(t, rec, http.StatusConflict)

	// List contains the workspace's projects, not the other workspace's.
	rec = getJSON(t, router, projectsPath)
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Projects []projectResponse `json:"projects"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	seenCreated, seenForeign := false, false
	for _, p := range list.Projects {
		if p.ID == created.ID {
			seenCreated = true
		}
		if p.WorkspaceID != uuidString(env.WS.ID) {
			seenForeign = true
		}
	}
	if !seenCreated || seenForeign {
		t.Fatalf("list wrong: created=%v foreign=%v", seenCreated, seenForeign)
	}

	// Delete the plain project: no tasks → 204, global project_deleted push.
	rec = requestJSON(t, router, http.MethodDelete, projectsPath+"/"+slashy.ID, "")
	requireStatus(t, rec, http.StatusNoContent)
	if len(notifier.projects) == 0 {
		t.Fatal("no ui:project push on create/patch")
	}
	if len(notifier.deletedProjects) == 0 || notifier.deletedProjects[0] != slashy.ID {
		t.Fatalf("project_deleted pushes = %v", notifier.deletedProjects)
	}
}

// TestDeleteProjectCascade: active tasks 409; with only terminal tasks the
// delete cascades to the project's tasks, issues, messages and supplements.
func TestDeleteProjectCascade(t *testing.T) {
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
	issue, err := q.CreateIssue(ctx, db.CreateIssueParams{
		Title:        "cascade issue",
		Status:       "open",
		Cwd:          env.Project.RootPath,
		ContextFiles: []byte("[]"),
		ProjectID:    env.Project.ID,
		WorkspaceID:  env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create issue: %v", err)
	}
	_ = issue

	// Active task → 409.
	rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/projects/"+uuidString(env.Project.ID), "")
	requireStatus(t, rec, http.StatusConflict)
	if body := rec.Body.String(); !strings.Contains(body, "project has active tasks") {
		t.Fatalf("body = %s", body)
	}

	// Terminal task → cascade.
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
	rec = requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/projects/"+uuidString(env.Project.ID), "")
	requireStatus(t, rec, http.StatusNoContent)

	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task WHERE project_id = $1`, env.Project.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("tasks survived the project cascade: %d", n)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE project_id = $1`, env.Project.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("issues survived the project cascade: %d", n)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_message WHERE task_id = $1`, task.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("task_message survived the project cascade: %d", n)
	}
	if len(notifier.deletedProjects) != 1 || notifier.deletedProjects[0] != uuidString(env.Project.ID) {
		t.Fatalf("project_deleted pushes = %v", notifier.deletedProjects)
	}
}

// TestProjectContextFileValidation reuses the task-level caps (R8: ≤ 20 files,
// 1 MiB each, 8 MiB total — the same validateContextFiles).
func TestProjectContextFileValidation(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	projectsPath := wsPrefix(env) + "/projects"

	// Absolute path inside the attachment list → 400 (same rule as tasks).
	rec := postJSON(t, router, projectsPath, fmt.Sprintf(
		`{"name":"bad-files","root_path":"/tmp/x-%s","context_files":[{"path":"/etc/passwd","content_base64":"YQ=="}]}`,
		uuid.NewString()))
	requireStatus(t, rec, http.StatusBadRequest)

	// Too many files → 400.
	files := make([]map[string]string, maxContextFilesPerTask+1)
	for i := range files {
		files[i] = map[string]string{"path": fmt.Sprintf("f%d.txt", i), "content_base64": "YQ=="}
	}
	rec = postJSON(t, router, projectsPath, fmt.Sprintf(
		`{"name":"many-files","root_path":"/tmp/x-%s","context_files":%s}`, uuid.NewString(), mustJSON(files)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "too many context_files") {
		t.Fatalf("body = %s", body)
	}
}
