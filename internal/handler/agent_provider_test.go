package handler

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func seedRuntimeForProvider(t *testing.T, q *db.Queries, provider string, models []byte) db.AgentRuntime {
	t.Helper()
	daemonID := "provider-test-" + provider + "-" + uuid.NewString()
	runtime, err := q.UpsertAgentRuntime(context.Background(), db.UpsertAgentRuntimeParams{
		DaemonID:           daemonID,
		Provider:           provider,
		MaxConcurrentTasks: 4,
	})
	if err != nil {
		t.Fatalf("seed %s runtime: %v", provider, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = q.DeleteAgentRuntime(cleanupCtx, daemonID)
	})
	if models != nil {
		err = q.UpdateRuntimeModels(context.Background(), db.UpdateRuntimeModelsParams{
			ID:     runtime.ID,
			Models: models,
		})
		if err != nil {
			t.Fatalf("seed %s models: %v", provider, err)
		}
	}
	return runtime
}

func TestAgentProviderCreateValidation(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := context.Background()
	agentsPath := wsPrefix(env) + "/agents"
	models := []byte(`[{"id":"gpt-x","provider":"openai"}]`)
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex, models)
	piRuntime := seedRuntimeForProvider(t, q, protocol.ProviderPi, []byte(`[{"id":"m","provider":"anthropic"}]`))

	rec := postJSON(t, router, agentsPath, `{"name":"unknown-provider","provider":"gemini"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "unknown provider") {
		t.Fatalf("unknown provider body = %s", body)
	}

	rec = postJSON(t, router, agentsPath, fmt.Sprintf(
		`{"name":"wrong-runtime","provider":"codex","runtime_id":%q}`, uuidString(piRuntime.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "runtime belongs to another provider") {
		t.Fatalf("wrong runtime body = %s", body)
	}

	rec = postJSON(t, router, agentsPath, fmt.Sprintf(
		`{"name":"wrong-model","provider":"codex","runtime_id":%q,"model":"openai/gpt-x"}`, uuidString(codexRuntime.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "model must be one of the runtime's available models") {
		t.Fatalf("qualified Codex model body = %s", body)
	}

	rec = postJSON(t, router, agentsPath, fmt.Sprintf(
		`{"name":"codex-agent","provider":"codex","runtime_id":%q,"model":"gpt-x"}`, uuidString(codexRuntime.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[agentResponse](t, rec)
	if created.Provider != protocol.ProviderCodex || created.Model == nil || *created.Model != "gpt-x" {
		t.Fatalf("created agent = %+v, want codex with bare model id", created)
	}
	row, err := q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if row.Provider != protocol.ProviderCodex {
		t.Fatalf("stored provider = %q, want codex", row.Provider)
	}

	rec = postJSON(t, router, agentsPath, `{"name":"legacy-agent"}`)
	requireStatus(t, rec, http.StatusCreated)
	legacy := decodeBody[agentResponse](t, rec)
	if legacy.Provider != protocol.ProviderPi {
		t.Fatalf("legacy create provider = %q, want pi", legacy.Provider)
	}
}

func TestAgentProviderPatchIsImmutable(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	ctx := context.Background()
	agentsPath := wsPrefix(env) + "/agents"
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex, []byte(`[{"id":"gpt-x","provider":"openai"}]`))

	rec := postJSON(t, router, agentsPath, fmt.Sprintf(
		`{"name":"fixed-agent","provider":"codex","runtime_id":%q,"model":"gpt-x"}`, uuidString(codexRuntime.ID)))
	requireStatus(t, rec, http.StatusCreated)
	agent := decodeBody[agentResponse](t, rec)
	path := agentsPath + "/" + agent.ID

	for _, provider := range []string{protocol.ProviderPi, "gemini"} {
		rec = requestJSON(t, router, http.MethodPatch, path, fmt.Sprintf(`{"provider":%q}`, provider))
		requireStatus(t, rec, http.StatusBadRequest)
		if body := rec.Body.String(); !strings.Contains(body, "provider cannot be changed after creation") {
			t.Fatalf("PATCH provider %q body = %s", provider, body)
		}
	}

	rec = requestJSON(t, router, http.MethodPatch, path, `{"provider":"codex","name":"renamed"}`)
	requireStatus(t, rec, http.StatusOK)
	updated := decodeBody[agentResponse](t, rec)
	if updated.Provider != protocol.ProviderCodex || updated.Name != "renamed" {
		t.Fatalf("same-provider PATCH changed agent = %+v", updated)
	}

	piRuntime := seedRuntimeForProvider(t, q, protocol.ProviderPi, nil)
	rec = requestJSON(t, router, http.MethodPatch, path, fmt.Sprintf(`{"runtime_id":%q}`, uuidString(piRuntime.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "runtime belongs to another provider") {
		t.Fatalf("wrong PATCH runtime body = %s", body)
	}

	row, err := q.GetAgent(ctx, parseUUIDMust(t, agent.ID))
	if err != nil {
		t.Fatal(err)
	}
	if row.Provider != protocol.ProviderCodex || row.Model.String != "gpt-x" || !row.Model.Valid {
		t.Fatalf("stored agent after rejected PATCHes = provider=%s model=%+v", row.Provider, row.Model)
	}
}

func TestValidateAgentModelByRuntimeProvider(t *testing.T) {
	models := []byte(`[{"id":"gpt-x","provider":"openai"}]`)
	codex := db.AgentRuntime{Provider: protocol.ProviderCodex, Models: models}
	pi := db.AgentRuntime{Provider: protocol.ProviderPi, Models: models}

	if err := validateAgentModel(codex, "gpt-x"); err != nil {
		t.Fatalf("Codex bare id rejected: %v", err)
	}
	if err := validateAgentModel(codex, "openai/gpt-x"); err == nil {
		t.Fatal("Codex qualified selector was accepted")
	}
	if err := validateAgentModel(pi, "openai/gpt-x"); err != nil {
		t.Fatalf("Pi qualified selector rejected: %v", err)
	}
	if err := validateAgentModel(pi, "gpt-x"); err == nil {
		t.Fatal("Pi bare id was accepted")
	}
	if err := validateAgentModel(db.AgentRuntime{Provider: protocol.ProviderPi}, "anything"); err != nil {
		t.Fatalf("missing model list must stay permissive: %v", err)
	}
}
