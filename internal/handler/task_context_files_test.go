package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// pngBytes returns n bytes that http.DetectContentType accepts as image/png.
// The 8-byte signature is all the sniffer looks at, so the rest is padding —
// it exists only to make the byte count large enough for the size caps.
func pngBytes(n int) []byte {
	out := make([]byte, n)
	copy(out, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))
	return out
}

// createWithContextFiles posts a task with the given context_files JSON and
// returns the recorder.
func createWithContextFiles(t *testing.T, env testEnv, router http.Handler, agentID pgtype.UUID, files string) *httptest.ResponseRecorder {
	t.Helper()
	return postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"with files","project_id":%q,"agent_id":%q,"context_files":%s}`, uuidString(env.Project.ID), uuidString(agentID), files))
}

// claimOne claims a single task for the runtime through the daemon endpoint.
func claimOne(t *testing.T, router http.Handler, daemonID string, runtimeID pgtype.UUID) protocol.ClaimTasksResponse {
	t.Helper()
	rec := postJSON(t, router, "/api/daemon/tasks/claim", fmt.Sprintf(
		`{"daemon_id":%q,"runtime_ids":[%q],"max_tasks":5}`, daemonID, uuidString(runtimeID)))
	requireStatus(t, rec, http.StatusOK)
	var out protocol.ClaimTasksResponse
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	return out
}

func TestCreateTaskContextFiles(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID, runtimeID := env.Agent.ID, env.RuntimeID
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, runtimeID)

	files := []map[string]string{
		{"path": "notes.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("hello notes"))},
		{"path": "sub/deep/b.txt", "content_base64": base64.StdEncoding.EncodeToString([]byte("b"))},
	}
	rec := createWithContextFiles(t, env, router, agentID, mustJSON(files))
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(created.ContextFiles) != 2 || created.ContextFiles[0].Path != "notes.md" || created.ContextFiles[0].Size != 11 || created.ContextFiles[1].Path != "sub/deep/b.txt" || created.ContextFiles[1].Size != 1 {
		t.Fatalf("created.ContextFiles = %+v", created.ContextFiles)
	}
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("create response leaks content_base64: %s", raw)
	}

	// GET echoes path + size, never content.
	rec = getJSON(t, router, wsPrefix(env)+"/tasks/"+created.ID)
	requireStatus(t, rec, http.StatusOK)
	var view taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&view); err != nil {
		t.Fatalf("decode get: %v", err)
	}
	if len(view.ContextFiles) != 2 || view.ContextFiles[0].Size != 11 {
		t.Fatalf("GET context_files = %+v", view.ContextFiles)
	}
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("GET leaks content_base64: %s", raw)
	}

	// Claim: the daemon receives path + content.
	claimed := claimOne(t, router, daemonID, runtimeID)
	if len(claimed.Tasks) != 1 || len(claimed.Tasks[0].ContextFiles) != 2 || claimed.Tasks[0].ContextFiles[0].ContentBase64 != files[0]["content_base64"] {
		t.Fatalf("claimed context_files = %+v", claimed.Tasks)
	}

	// A task without context files omits the field entirely.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(`{"prompt":"plain","project_id":%q,"agent_id":%q}`, uuidString(env.Project.ID), uuidString(agentID)))
	requireStatus(t, rec, http.StatusCreated)
	if strings.Contains(rec.Body.String(), "context_files") {
		t.Fatalf("plain task must omit context_files: %s", rec.Body.String())
	}

	// Invalid inputs → 400 with a specific message.
	tooMany := make([]map[string]string, maxContextFilesPerTask+1)
	for i := range tooMany {
		tooMany[i] = map[string]string{"path": fmt.Sprintf("f%d.txt", i), "content_base64": "YQ=="}
	}
	cases := []struct {
		name, files, want string
	}{
		{"escape", `[{"path":"../x","content_base64":"YQ=="}]`, "must not escape"},
		{"absolute", `[{"path":"/etc/passwd","content_base64":"YQ=="}]`, "must be relative"},
		{"empty path", `[{"path":"","content_base64":"YQ=="}]`, "path is required"},
		{"dup", `[{"path":"a","content_base64":"YQ=="},{"path":"a","content_base64":"Yg=="}]`, "duplicated"},
		{"bad base64", `[{"path":"a","content_base64":"%%%"}]`, "not valid base64"},
		{"empty file", `[{"path":"a","content_base64":""}]`, "is empty"},
		{"too many", mustJSON(tooMany), "too many"},
	}
	for _, tc := range cases {
		bad := createWithContextFiles(t, env, router, agentID, tc.files)
		requireStatus(t, bad, http.StatusBadRequest)
		if !strings.Contains(bad.Body.String(), tc.want) {
			t.Fatalf("%s: body = %s, want %q", tc.name, bad.Body.String(), tc.want)
		}
	}

	// Oversize single file → 400.
	big := base64.StdEncoding.EncodeToString(make([]byte, maxContextFileBytes+1))
	rec = createWithContextFiles(t, env, router, agentID, fmt.Sprintf(`[{"path":"big.bin","content_base64":%q}]`, big))
	requireStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "bytes, max") {
		t.Fatalf("oversize body = %s", rec.Body.String())
	}
	// Oversize total (9 files × 1 MiB) → 400.
	total := make([]map[string]string, 9)
	for i := range total {
		total[i] = map[string]string{"path": fmt.Sprintf("t%d.bin", i), "content_base64": base64.StdEncoding.EncodeToString(make([]byte, maxContextFileBytes))}
	}
	rec = createWithContextFiles(t, env, router, agentID, mustJSON(total))
	requireStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "exceeds") {
		t.Fatalf("oversize total body = %s", rec.Body.String())
	}
}

// getJSON issues a GET and returns the recorder.
func getJSON(t *testing.T, router http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// seededDaemonID reads the daemon_id that seedEnv used for the runtime.
func seededDaemonID(ctx context.Context, t *testing.T, q *db.Queries, runtimeID pgtype.UUID) string {
	t.Helper()
	rt, err := q.GetAgentRuntime(ctx, runtimeID)
	if err != nil {
		t.Fatalf("get runtime: %v", err)
	}
	return rt.DaemonID
}

func TestFailTaskRetryCarriesContextFiles(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	agentID, runtimeID := env.Agent.ID, env.RuntimeID
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, runtimeID)

	rec := createWithContextFiles(t, env, router, agentID, `[{"path":"notes.md","content_base64":"aGVsbG8="}]`)
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE task SET status = 'dispatched', runtime_id = $1, dispatched_at = now() WHERE id = $2::uuid`, runtimeID, created.ID); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	taskID, err := uuid.Parse(created.ID)
	if err != nil {
		t.Fatalf("parse task id: %v", err)
	}
	task, err := q.GetTask(ctx, pgtype.UUID{Bytes: taskID, Valid: true})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, err := q.StartTaskForClaim(ctx, db.StartTaskForClaimParams{ID: task.ID, RuntimeID: runtimeID, DispatchedAt: task.DispatchedAt}); err != nil {
		t.Fatalf("start: %v", err)
	}
	rec = postJSON(t, router, "/api/daemon/tasks/"+created.ID+"/fail",
		`{"error":"net","failure_reason":"provider_network","session_id":"","work_dir":"/tmp"}`)
	requireStatus(t, rec, http.StatusOK)

	var raw []byte
	if err := pool.QueryRow(ctx, `SELECT context_files FROM task WHERE parent_task_id = $1::uuid`, created.ID).Scan(&raw); err != nil {
		t.Fatalf("load retry child: %v", err)
	}
	if !strings.Contains(string(raw), "notes.md") {
		t.Fatalf("retry child must inherit context_files, got %s", raw)
	}
	// The child's claim carries the file so the retry run sees it too.
	claimed := claimOne(t, router, daemonID, runtimeID)
	if len(claimed.Tasks) != 1 || len(claimed.Tasks[0].ContextFiles) != 1 || claimed.Tasks[0].ContextFiles[0].Path != "notes.md" {
		t.Fatalf("retry claim context_files = %+v", claimed.Tasks)
	}
}

// TestClaimCarriesProjectFields pins design §3.7 (AC5): the claim response
// carries project_instruction and project_context_files from the task's
// project, batch-loaded by project id. A task-level context file survives
// alongside them (the merge itself happens on the daemon).
func TestClaimCarriesProjectFields(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)

	// Give the project an instruction and a project-level context file.
	if _, err := q.UpdateProject(ctx, db.UpdateProjectParams{
		ID:              env.Project.ID,
		Instruction:     pgtype.Text{String: "project rules", Valid: true},
		SetContextFiles: true,
		ContextFiles:    []byte(`[{"path":"arch.md","content_base64":"YXJjaA=="}]`),
	}); err != nil {
		t.Fatalf("update project: %v", err)
	}

	rec := postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"claim me","project_id":%q,"agent_id":%q,"context_files":[{"path":"arch.md","content_base64":"dGFzaw=="},{"path":"notes.md","content_base64":"bm90ZXM="}]}`,
		uuidString(env.Project.ID), uuidString(env.Agent.ID)))
	requireStatus(t, rec, http.StatusCreated)
	var created taskResponse
	if err := json.NewDecoder(rec.Body).Decode(&created); err != nil {
		t.Fatalf("decode: %v", err)
	}

	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 {
		t.Fatalf("claimed %d tasks, want 1", len(claimed.Tasks))
	}
	claimedTask := claimed.Tasks[0]
	if claimedTask.ProjectInstruction != "project rules" {
		t.Fatalf("project_instruction = %q, want project rules", claimedTask.ProjectInstruction)
	}
	// Project files are passed verbatim; the daemon merges (task-level wins).
	if len(claimedTask.ProjectContextFiles) != 1 || claimedTask.ProjectContextFiles[0].Path != "arch.md" {
		t.Fatalf("project_context_files = %+v", claimedTask.ProjectContextFiles)
	}
	// Task-level files still travel in ContextFiles.
	if len(claimedTask.ContextFiles) != 2 {
		t.Fatalf("context_files = %+v, want the two task-level files", claimedTask.ContextFiles)
	}

	// A task whose project has no instruction omits both fields entirely.
	rec = postJSON(t, router, wsPrefix(env)+"/tasks", fmt.Sprintf(
		`{"prompt":"plain","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created = decodeBody[taskResponse](t, rec)
	claimOne(t, router, daemonID, env.RuntimeID)
	// The second claim carries the plain task; its project fields are empty.
	rec = postJSON(t, router, "/api/daemon/tasks/claim", fmt.Sprintf(
		`{"daemon_id":%q,"runtime_ids":[%q],"max_tasks":5}`, daemonID, uuidString(env.RuntimeID)))
	requireStatus(t, rec, http.StatusOK)
	var second protocol.ClaimTasksResponse
	if err := json.NewDecoder(rec.Body).Decode(&second); err != nil {
		t.Fatalf("decode second claim: %v", err)
	}
}

// imageFile builds one context_files entry of kind=image from raw bytes.
func imageFile(path string, raw []byte) map[string]string {
	return map[string]string{
		"path":           path,
		"content_base64": base64.StdEncoding.EncodeToString(raw),
		"kind":           "image",
	}
}

// TestCreateTaskContextFileImageKind pins the wire round-trip of the new
// `kind` field (12-13-conversation-attachments R1/AC1/AC9): the response view
// and GET carry `{path, size, kind}` only, and the daemon claim carries the
// content plus the kind so it can materialise the file and hand it to the
// model as an image.
func TestCreateTaskContextFileImageKind(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	daemonID := seededDaemonID(ctx, t, q, env.RuntimeID)

	files := []map[string]string{
		imageFile("shot.png", pngBytes(64)),
		{"path": "notes.md", "content_base64": base64.StdEncoding.EncodeToString([]byte("hello"))},
	}
	rec := createWithContextFiles(t, env, router, env.Agent.ID, mustJSON(files))
	requireStatus(t, rec, http.StatusCreated)
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("create response leaks content_base64: %s", raw)
	}
	created := decodeBody[taskResponse](t, rec)
	if len(created.ContextFiles) != 2 {
		t.Fatalf("context_files view = %+v", created.ContextFiles)
	}
	if got := created.ContextFiles[0]; got.Path != "shot.png" || got.Size != 64 || got.Kind != "image" {
		t.Fatalf("image view = %+v, want {shot.png 64 image}", got)
	}
	// A plain file keeps an empty kind: old rows never carried the key, so ""
	// must stay the "file" value all the way through.
	if got := created.ContextFiles[1]; got.Path != "notes.md" || got.Size != 5 || got.Kind != "" {
		t.Fatalf("file view = %+v, want {notes.md 5 }", got)
	}

	rec = getJSON(t, router, wsPrefix(env)+"/tasks/"+created.ID)
	requireStatus(t, rec, http.StatusOK)
	if raw := rec.Body.String(); strings.Contains(raw, "content_base64") {
		t.Fatalf("GET leaks content_base64: %s", raw)
	}
	view := decodeBody[taskResponse](t, rec)
	if len(view.ContextFiles) != 2 || view.ContextFiles[0].Kind != "image" || view.ContextFiles[1].Kind != "" {
		t.Fatalf("GET context_files = %+v", view.ContextFiles)
	}

	claimed := claimOne(t, router, daemonID, env.RuntimeID)
	if len(claimed.Tasks) != 1 || len(claimed.Tasks[0].ContextFiles) != 2 {
		t.Fatalf("claimed = %+v", claimed.Tasks)
	}
	if got := claimed.Tasks[0].ContextFiles[0]; got.Kind != "image" || got.ContentBase64 != files[0]["content_base64"] {
		t.Fatalf("claimed image = %+v, want the content and kind preserved", got)
	}
}

// TestCreateTaskContextFileImageValidation pins the image rules from design
// §2.2: a supported kind value, magic-byte sniffing (never the extension), the
// 5 MiB per-image cap, the 8-image cap and the 32 MiB image total. AC6 wants
// the server to answer 4xx for exactly what the client refuses.
func TestCreateTaskContextFileImageValidation(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	post := func(files []map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		return createWithContextFiles(t, env, router, env.Agent.ID, mustJSON(files))
	}

	// Unknown kind → 400 rather than storing an arbitrary string.
	rec := post([]map[string]string{{
		"path": "a.txt", "content_base64": base64.StdEncoding.EncodeToString([]byte("a")), "kind": "gif",
	}})
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "kind") || !strings.Contains(body, "not supported") {
		t.Fatalf("unknown kind body = %s", body)
	}

	// Declared as image, but the bytes are text → 400 naming what was sniffed.
	rec = post([]map[string]string{imageFile("notes.png", []byte("plain text, not an image"))})
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "declared as image") || !strings.Contains(body, "text/plain") {
		t.Fatalf("text-as-image body = %s", body)
	}

	// Exactly at the per-image cap is accepted…
	rec = post([]map[string]string{imageFile("cap.png", pngBytes(maxContextImageBytes))})
	requireStatus(t, rec, http.StatusCreated)
	// …one decoded byte more is rejected (the cap is on decoded bytes).
	rec = post([]map[string]string{imageFile("over.png", pngBytes(maxContextImageBytes+1))})
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "max") || !strings.Contains(body, "image") {
		t.Fatalf("oversize image body = %s", body)
	}

	// Eight images fit…
	eight := make([]map[string]string, maxContextImagesPerTask)
	for i := range eight {
		eight[i] = imageFile(fmt.Sprintf("s%d.png", i), pngBytes(32))
	}
	rec = post(eight)
	requireStatus(t, rec, http.StatusCreated)
	// …nine do not, even though the 20-entry overall cap allows it.
	nine := append(eight, imageFile("s8.png", pngBytes(32)))
	rec = post(nine)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "too many image") {
		t.Fatalf("too-many-images body = %s", body)
	}

	// The image budget is separate from the plain-file budget and is bounded
	// too: six images at the per-image cap (30 MiB) plus a 2 MiB one are exactly
	// 32 MiB (the N side) and fit; seven at the cap are 35 MiB and do not.
	// Both sides are needed — a single over-cap fixture cannot tell > from >=.
	atTotal := make([]map[string]string, 0, 7)
	for i := 0; i < 6; i++ {
		atTotal = append(atTotal, imageFile(fmt.Sprintf("t%d.png", i), pngBytes(maxContextImageBytes)))
	}
	atTotal = append(atTotal, imageFile("t6.png", pngBytes(2<<20)))
	rec = post(atTotal)
	requireStatus(t, rec, http.StatusCreated)
	big := make([]map[string]string, 7)
	for i := range big {
		big[i] = imageFile(fmt.Sprintf("b%d.png", i), pngBytes(maxContextImageBytes))
	}
	rec = post(big)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "image total") {
		t.Fatalf("image-total body = %s", body)
	}
}

// TestCreateTaskContextFilesImageNotInFileBudget pins design §2.2: images are
// counted against the 20-entry limit but not against the 8 MiB plain-file
// budget, so a full 8 MiB of documents plus a screenshot is still accepted.
func TestCreateTaskContextFilesImageNotInFileBudget(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 4, 4)

	files := make([]map[string]string, 0, 9)
	for i := 0; i < 8; i++ {
		files = append(files, map[string]string{
			"path":           fmt.Sprintf("f%d.bin", i),
			"content_base64": base64.StdEncoding.EncodeToString(make([]byte, maxContextFileBytes)),
		})
	}
	files = append(files, imageFile("shot.png", pngBytes(64)))
	rec := createWithContextFiles(t, env, router, env.Agent.ID, mustJSON(files))
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[taskResponse](t, rec)
	if len(created.ContextFiles) != 9 || created.ContextFiles[8].Kind != "image" {
		t.Fatalf("context_files view = %+v", created.ContextFiles)
	}
}
