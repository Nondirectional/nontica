package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// newDaemonHandler builds a Handler with the real daemon endpoints mounted,
// the same paths cmd/server registers, for heartbeat tests.
func newDaemonHandler(t *testing.T, pool *pgxpool.Pool, notifier Notifier) (*Handler, http.Handler, string) {
	cfg := config.Config{RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}
	h := &Handler{DB: db.New(pool), Svc: service.New(pool), Cfg: cfg, Notifier: notifier}
	env := seedEnv(t, h.DB, 4, 4)
	agentsPath := "/api/workspaces/" + uuidString(env.WS.ID) + "/agents"
	r := chi.NewRouter()
	r.Post("/api/daemon/heartbeat", h.DaemonHeartbeat)
	r.Route("/api/workspaces/{workspace_id}", func(r chi.Router) {
		r.Use(h.RequireWorkspace)
		r.Post("/agents", h.CreateAgent)
		r.Patch("/agents/{id}", h.UpdateAgent)
	})
	return h, r, agentsPath
}

// seedRuntime inserts one online runtime owned by a unique daemon id so
// parallel runs never share rows.
func seedRuntime(t *testing.T, q *db.Queries) db.AgentRuntime {
	t.Helper()
	daemonID := "test-" + t.Name() + "-" + time.Now().Format("150405.000000000")
	t.Cleanup(func() { _ = q.DeleteAgentRuntime(context.Background(), daemonID) })
	runtime, err := q.UpsertAgentRuntime(context.Background(), db.UpsertAgentRuntimeParams{
		DaemonID:           daemonID,
		Provider:           "pi",
		DeviceName:         pgtype.Text{String: "test", Valid: true},
		CliVersion:         pgtype.Text{String: "test", Valid: true},
		MaxConcurrentTasks: 1,
	})
	if err != nil {
		t.Fatalf("upsert runtime: %v", err)
	}
	return runtime
}

// postBody marshals body and issues a POST through the shared requestJSON.
func postBody(t *testing.T, router http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return requestJSON(t, router, http.MethodPost, path, mustJSON(body))
}

// patchBody marshals body and issues a PATCH through the shared requestJSON.
func patchBody(t *testing.T, router http.Handler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return requestJSON(t, router, http.MethodPatch, path, mustJSON(body))
}

func TestDaemonHeartbeatUpdatesModels(t *testing.T) {
	pool := newTestPool(t)
	h, router, _ := newDaemonHandler(t, pool, noopNotifier{})
	q := h.DB
	runtime := seedRuntime(t, q)

	// Fresh runtime: the column defaults to [] and the API exposes [].
	row, err := q.GetAgentRuntime(context.Background(), runtime.ID)
	if err != nil {
		t.Fatal(err)
	}
	if models := decodeRuntimeModels(row.Models); len(models) != 0 || models == nil {
		t.Fatalf("fresh runtime models = %#v, want empty non-nil slice", models)
	}
	if resp := newRuntimeResponse(row); resp.Models == nil || len(resp.Models) != 0 {
		t.Fatalf("fresh runtime response models = %#v, want []", resp.Models)
	}

	models := []protocol.RuntimeModel{
		{ID: "b", Provider: "p", Name: "Model B", Reasoning: true, ContextWindow: 200000, MaxTokens: 32000, Input: []string{"text", "image"}},
		{ID: "a", Provider: "p", Name: "Model A"},
	}
	rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuidString(runtime.ID),
		Models:    models,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat status = %d, body %s", rec.Code, rec.Body.String())
	}

	row, err = q.GetAgentRuntime(context.Background(), runtime.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeRuntimeModels(row.Models)
	if len(got) != 2 {
		t.Fatalf("stored models = %#v, want 2", got)
	}
	// Round-trip preserves every field.
	if got[0].ID != "b" || got[0].Name != "Model B" || !got[0].Reasoning || got[0].ContextWindow != 200000 || got[0].MaxTokens != 32000 || len(got[0].Input) != 2 {
		t.Fatalf("round-trip lost fields: %+v", got[0])
	}
	resp := newRuntimeResponse(row)
	if len(resp.Models) != 2 || resp.Models[0].Selector() != "p/b" || resp.Models[1].Selector() != "p/a" {
		t.Fatalf("response models = %+v", resp.Models)
	}

	// A heartbeat without models must leave the stored list alone.
	rec = postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuidString(runtime.ID),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("plain heartbeat status = %d, body %s", rec.Code, rec.Body.String())
	}
	after, err := q.GetAgentRuntime(context.Background(), runtime.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after.Models, row.Models) {
		t.Fatalf("models changed on plain heartbeat: %s -> %s", row.Models, after.Models)
	}
}

func TestDaemonHeartbeatModelsAlwaysInJSON(t *testing.T) {
	// The runtime API payload always carries "models", even when empty.
	raw, err := json.Marshal(newRuntimeResponse(db.AgentRuntime{}))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["models"]; !ok {
		t.Fatalf("models key missing from %s", raw)
	}
	if string(m["models"]) != "[]" {
		t.Fatalf("models = %s, want []", m["models"])
	}
}

func TestDaemonHeartbeatGoneDoesNotUpdateModels(t *testing.T) {
	pool := newTestPool(t)
	_, router, _ := newDaemonHandler(t, pool, noopNotifier{})

	rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuid.NewString(),
		Models:    []protocol.RuntimeModel{{ID: "a", Provider: "p"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var ack protocol.DaemonHeartbeatAckPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
		t.Fatal(err)
	}
	if !ack.RuntimeGone {
		t.Fatalf("expected runtime gone ack, got %+v", ack)
	}
}

func TestCreateAgentRejectsUnknownModel(t *testing.T) {
	pool := newTestPool(t)
	h, router, wsPathAgents := newDaemonHandler(t, pool, noopNotifier{})
	runtime := seedRuntime(t, h.DB)
	if err := h.DB.UpdateRuntimeModels(context.Background(), db.UpdateRuntimeModelsParams{
		Models: []byte(`[{"id":"a","provider":"p"}]`),
		ID:     runtime.ID,
	}); err != nil {
		t.Fatal(err)
	}

	body := map[string]any{"name": "ag", "runtime_id": uuidString(runtime.ID), "model": "p/zzz"}
	rec := postBody(t, router, wsPathAgents, body)
	if rec.Code != http.StatusBadRequest || !bytes.Contains(rec.Body.Bytes(), []byte("model must be one of the runtime's available models")) {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}

	body["model"] = "p/a"
	rec = postBody(t, router, wsPathAgents, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid model status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Empty model is allowed even with a populated list.
	body["model"] = ""
	rec = postBody(t, router, wsPathAgents, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("empty model status = %d, body %s", rec.Code, rec.Body.String())
	}
}

func TestUpdateAgentValidatesEffectiveModel(t *testing.T) {
	pool := newTestPool(t)
	h, router, wsPathAgents := newDaemonHandler(t, pool, noopNotifier{})
	runtimeA := seedRuntime(t, h.DB)
	if err := h.DB.UpdateRuntimeModels(context.Background(), db.UpdateRuntimeModelsParams{
		Models: []byte(`[{"id":"a","provider":"p"}]`),
		ID:     runtimeA.ID,
	}); err != nil {
		t.Fatal(err)
	}
	runtimeB := seedRuntime(t, h.DB)
	if err := h.DB.UpdateRuntimeModels(context.Background(), db.UpdateRuntimeModelsParams{
		Models: []byte(`[{"id":"b","provider":"p"}]`),
		ID:     runtimeB.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Agent on runtimeA with model p/a (valid).
	created := postBody(t, router, wsPathAgents, map[string]any{
		"name": "ag", "runtime_id": uuidString(runtimeA.ID), "model": "p/a",
	})
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body %s", created.Code, created.Body.String())
	}
	var createdResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdResp); err != nil {
		t.Fatal(err)
	}
	patchPath := wsPathAgents + "/" + createdResp.ID

	// Only the runtime changes -> effective model is the current p/a, which
	// runtimeB does not offer.
	rec := patchBody(t, router, patchPath, map[string]any{"runtime_id": uuidString(runtimeB.ID)})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("runtime move with stale model: status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Runtime and model change together -> valid.
	rec = patchBody(t, router, patchPath, map[string]any{"runtime_id": uuidString(runtimeB.ID), "model": "p/b"})
	if rec.Code != http.StatusOK {
		t.Fatalf("runtime+model move: status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Only the model changes to something runtimeB lacks -> rejected.
	rec = patchBody(t, router, patchPath, map[string]any{"model": "p/a"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("stale model on current runtime: status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Unrelated field only -> no validation, still OK even though p/a is not
	// in runtimeB's list (nothing about the model/runtime pair changed).
	rec = patchBody(t, router, patchPath, map[string]any{"instruction": "x"})
	if rec.Code != http.StatusOK {
		t.Fatalf("unrelated patch: status = %d, body %s", rec.Code, rec.Body.String())
	}

	// Unbinding the runtime clears the runtime, so no model check applies.
	rec = patchBody(t, router, patchPath, map[string]any{"runtime_id": ""})
	if rec.Code != http.StatusOK {
		t.Fatalf("unbind runtime: status = %d, body %s", rec.Code, rec.Body.String())
	}
}

func TestDaemonHeartbeatModelsPushesImmediately(t *testing.T) {
	// The models write bypasses the heartbeat throttle: the first heartbeat
	// after registration normally lands inside the throttle window, and the
	// UI must not wait up to runtimeHeartbeatPushInterval for the list.
	pool := newTestPool(t)
	h, router, _ := newDaemonHandler(t, pool, noopNotifier{})
	runtime := seedRuntime(t, h.DB)

	// Mark the runtime as recently pushed (status online), as registration does.
	h.notifyRuntimeHeartbeat(db.AgentRuntime{ID: runtime.ID, Status: "online"})
	if h.runtimePush[runtime.ID].at.IsZero() {
		t.Fatal("throttle state not recorded")
	}

	pushes := 0
	h.Notifier = countingRuntimeNotifier{count: &pushes}
	rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuidString(runtime.ID),
		Models:    []protocol.RuntimeModel{{ID: "a", Provider: "p"}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat status = %d, body %s", rec.Code, rec.Body.String())
	}
	if pushes != 1 {
		t.Fatalf("models heartbeat pushed %d frames, want exactly 1 (throttle must not delay it)", pushes)
	}
	// The forced push refreshed the throttle timestamp.
	if time.Since(h.runtimePush[runtime.ID].at) > time.Second {
		t.Fatal("forced push did not reset the throttle timestamp")
	}
	// A plain heartbeat right after is throttled.
	rec = postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
		RuntimeID: uuidString(runtime.ID),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("plain heartbeat status = %d", rec.Code)
	}
	if pushes != 1 {
		t.Fatalf("plain heartbeat within the throttle window pushed %d frames, want 1 total", pushes)
	}
}

type countingRuntimeNotifier struct {
	noopNotifier
	count *int
}

func (n countingRuntimeNotifier) NotifyRuntimeUpserted(rt runtimeResponse) { *n.count++ }
