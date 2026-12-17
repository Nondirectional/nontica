package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

// configureNino patches the workspace agent's engine settings while keeping
// its provider, so the DB trigger does not fire and no config is remembered.
func configureNino(t *testing.T, router http.Handler, wsID, agentID, body string) {
	t.Helper()
	rec := requestJSON(t, router, http.MethodPatch,
		"/api/workspaces/"+wsID+"/agents/"+agentID, body)
	requireStatus(t, rec, http.StatusOK)
}

func ninoRow(t *testing.T, q *db.Queries, id string) db.Agent {
	t.Helper()
	row, err := q.GetAgent(context.Background(), parseUUIDMust(t, id))
	if err != nil {
		t.Fatalf("load nino row: %v", err)
	}
	return row
}

func assertEngineSettings(t *testing.T, row db.Agent, provider, model, thinking string, hasRuntime bool, runtimeID string) {
	t.Helper()
	if row.Provider != provider {
		t.Fatalf("provider = %q, want %q", row.Provider, provider)
	}
	if model == "" {
		if row.Model.Valid {
			t.Fatalf("model = %q, want cleared", row.Model.String)
		}
	} else if !row.Model.Valid || row.Model.String != model {
		t.Fatalf("model = %+v, want %q", row.Model, model)
	}
	if thinking == "" {
		if row.ThinkingLevel.Valid {
			t.Fatalf("thinking_level = %q, want cleared", row.ThinkingLevel.String)
		}
	} else if !row.ThinkingLevel.Valid || row.ThinkingLevel.String != thinking {
		t.Fatalf("thinking_level = %+v, want %q", row.ThinkingLevel, thinking)
	}
	if !hasRuntime {
		if row.RuntimeID.Valid {
			t.Fatalf("runtime_id = %s, want cleared", uuidString(row.RuntimeID))
		}
		return
	}
	if !row.RuntimeID.Valid || uuidString(row.RuntimeID) != runtimeID {
		t.Fatalf("runtime_id = %s, want %s", uuidString(row.RuntimeID), runtimeID)
	}
}

func assertEngineSettingsView(t *testing.T, view agentResponse, provider, model, thinking string, hasRuntime bool, runtimeID string) {
	t.Helper()
	if view.Provider != provider {
		t.Fatalf("provider = %q, want %q", view.Provider, provider)
	}
	if model == "" {
		if view.Model != nil {
			t.Fatalf("model = %q, want cleared", *view.Model)
		}
	} else if view.Model == nil || *view.Model != model {
		t.Fatalf("model = %v, want %q", view.Model, model)
	}
	if thinking == "" {
		if view.ThinkingLevel != nil {
			t.Fatalf("thinking_level = %q, want cleared", *view.ThinkingLevel)
		}
	} else if view.ThinkingLevel == nil || *view.ThinkingLevel != thinking {
		t.Fatalf("thinking_level = %v, want %q", view.ThinkingLevel, thinking)
	}
	if !hasRuntime {
		if view.RuntimeID != nil {
			t.Fatalf("runtime_id = %s, want cleared", *view.RuntimeID)
		}
		return
	}
	if view.RuntimeID == nil || *view.RuntimeID != runtimeID {
		t.Fatalf("runtime_id = %v, want %s", view.RuntimeID, runtimeID)
	}
}

// TestNinoEngineSwitchRestoresPerEngineSettings walks pi -> codex -> pi ->
// codex. The DB trigger remembers the outgoing engine's settings; omitted
// model/thinking/runtime fields must come from the target engine's saved
// config and never leak from the engine being left.
func TestNinoEngineSwitchRestoresPerEngineSettings(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	wsID := uuidString(env.WS.ID)
	ctx := context.Background()

	piRuntime := seedRuntimeForProvider(t, q, protocol.ProviderPi,
		[]byte(`[{"id":"claude","provider":"anthropic"}]`))
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex,
		[]byte(`[{"id":"gpt-x","provider":"openai"}]`))
	piID := uuidString(piRuntime.ID)
	codexID := uuidString(codexRuntime.ID)

	code, ninoID := bootstrapNinoForWS(t, router, wsID)
	if code != http.StatusCreated {
		t.Fatalf("bootstrap nino status = %d, want 201", code)
	}
	patchPath := "/api/workspaces/" + wsID + "/agents/" + ninoID

	// A fresh workspace's Nino starts on Pi with no settings. Configure it
	// before the first switch so the trigger has something to remember.
	configureNino(t, router, wsID, ninoID, `{"model":"anthropic/claude","thinking_level":"high","runtime_id":"`+piID+`"}`)
	before := ninoRow(t, q, ninoID)
	assertEngineSettings(t, before, protocol.ProviderPi, "anthropic/claude", "high", true, piID)

	rec := requestJSON(t, router, http.MethodPatch, patchPath, `{"provider":"codex"}`)
	requireStatus(t, rec, http.StatusOK)
	assertEngineSettingsView(t, decodeBody[agentResponse](t, rec), protocol.ProviderCodex, "", "", false, "")
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderCodex, "", "", false, "")

	// The outgoing Pi config must be saved, while the new Codex engine has
	// no config yet — so nothing is borrowed from Pi.
	savedPi, err := q.GetEngineConfig(ctx, db.GetEngineConfigParams{AgentID: parseUUIDMust(t, ninoID), Provider: protocol.ProviderPi})
	if err != nil {
		t.Fatalf("saved pi config: %v", err)
	}
	if !savedPi.Model.Valid || savedPi.Model.String != "anthropic/claude" ||
		!savedPi.ThinkingLevel.Valid || savedPi.ThinkingLevel.String != "high" ||
		!savedPi.RuntimeID.Valid || uuidString(savedPi.RuntimeID) != piID {
		t.Fatalf("saved pi config = %+v", savedPi)
	}
	if _, err := q.GetEngineConfig(ctx, db.GetEngineConfigParams{AgentID: parseUUIDMust(t, ninoID), Provider: protocol.ProviderCodex}); err != pgx.ErrNoRows {
		t.Fatalf("codex config before first configuration = %v, want ErrNoRows", err)
	}

	configureNino(t, router, wsID, ninoID, `{"model":"gpt-x","thinking_level":"medium","runtime_id":"`+codexID+`"}`)
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderCodex, "gpt-x", "medium", true, codexID)

	// Switching back restores the Pi settings verbatim; a Codex selector or
	// runtime binding must not survive the switch.
	rec = requestJSON(t, router, http.MethodPatch, patchPath, `{"provider":"pi"}`)
	requireStatus(t, rec, http.StatusOK)
	assertEngineSettingsView(t, decodeBody[agentResponse](t, rec), protocol.ProviderPi, "anthropic/claude", "high", true, piID)
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderPi, "anthropic/claude", "high", true, piID)

	// A second switch to Codex restores the saved Codex settings, proving
	// both engines keep independent configuration across the round trip.
	rec = requestJSON(t, router, http.MethodPatch, patchPath, `{"provider":"codex"}`)
	requireStatus(t, rec, http.StatusOK)
	assertEngineSettingsView(t, decodeBody[agentResponse](t, rec), protocol.ProviderCodex, "gpt-x", "medium", true, codexID)
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderCodex, "gpt-x", "medium", true, codexID)
}

// TestNinoSwitchExplicitFieldsOverrideSavedConfig: fields the caller does
// send on a switch take precedence over the restored target-engine config.
func TestNinoSwitchExplicitFieldsOverrideSavedConfig(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	wsID := uuidString(env.WS.ID)
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex,
		[]byte(`[{"id":"gpt-x","provider":"openai"}]`))
	codexID := uuidString(codexRuntime.ID)

	code, ninoID := bootstrapNinoForWS(t, router, wsID)
	if code != http.StatusCreated {
		t.Fatalf("bootstrap nino status = %d, want 201", code)
	}
	patchPath := "/api/workspaces/" + wsID + "/agents/" + ninoID

	rec := requestJSON(t, router, http.MethodPatch, patchPath,
		`{"provider":"codex","model":"gpt-x","runtime_id":"`+codexID+`"}`)
	requireStatus(t, rec, http.StatusOK)
	assertEngineSettingsView(t, decodeBody[agentResponse](t, rec), protocol.ProviderCodex, "gpt-x", "", true, codexID)
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderCodex, "gpt-x", "", true, codexID)
}

// TestNinoSwitchRejectsWrongEngineBinding: a switch with a runtime of the
// wrong provider, or a model selector of the outgoing engine, is rejected
// and leaves the agent on its original engine.
func TestNinoSwitchRejectsWrongEngineBinding(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	wsID := uuidString(env.WS.ID)
	piRuntime := seedRuntimeForProvider(t, q, protocol.ProviderPi,
		[]byte(`[{"id":"claude","provider":"anthropic"}]`))
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex,
		[]byte(`[{"id":"gpt-x","provider":"openai"}]`))
	piID := uuidString(piRuntime.ID)
	codexID := uuidString(codexRuntime.ID)

	code, ninoID := bootstrapNinoForWS(t, router, wsID)
	if code != http.StatusCreated {
		t.Fatalf("bootstrap nino status = %d, want 201", code)
	}
	patchPath := "/api/workspaces/" + wsID + "/agents/" + ninoID
	configureNino(t, router, wsID, ninoID, `{"model":"anthropic/claude","runtime_id":"`+piID+`"}`)

	rec := requestJSON(t, router, http.MethodPatch, patchPath,
		`{"provider":"codex","runtime_id":"`+piID+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "runtime belongs to another provider") {
		t.Fatalf("wrong-provider runtime body = %s", body)
	}
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderPi, "anthropic/claude", "", true, piID)

	rec = requestJSON(t, router, http.MethodPatch, patchPath,
		`{"provider":"codex","model":"anthropic/claude","runtime_id":"`+codexID+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "model must be one of the runtime's available models") {
		t.Fatalf("wrong-engine model body = %s", body)
	}
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderPi, "anthropic/claude", "", true, piID)

	rec = requestJSON(t, router, http.MethodPatch, patchPath, `{"provider":"gemini"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "unknown provider") {
		t.Fatalf("unknown provider body = %s", body)
	}
	assertEngineSettings(t, ninoRow(t, q, ninoID), protocol.ProviderPi, "anthropic/claude", "", true, piID)
}

// TestOrdinaryAgentCannotSwitchEngine keeps the pre-existing immutability
// rule for user agents while Nino is allowed to switch.
func TestOrdinaryAgentCannotSwitchEngine(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	env := seedEnv(t, q, 1, 1)
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex,
		[]byte(`[{"id":"gpt-x","provider":"openai"}]`))
	codexID := uuidString(codexRuntime.ID)
	agentID := uuidString(env.Agent.ID)
	patchPath := wsPrefix(env) + "/agents/" + agentID

	rec := requestJSON(t, router, http.MethodPatch, patchPath,
		`{"provider":"codex","runtime_id":"`+codexID+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "provider cannot be changed after creation") {
		t.Fatalf("ordinary agent switch body = %s", body)
	}
	row := ninoRow(t, q, agentID)
	if row.Provider != protocol.ProviderPi || row.SystemKey.Valid {
		t.Fatalf("ordinary agent changed = provider=%q system_key=%+v", row.Provider, row.SystemKey)
	}
}

// TestNinoSwitchIsWorkspaceScoped: switching another workspace's Nino
// through this workspace's route is a 404 with no change to either row.
func TestNinoSwitchIsWorkspaceScoped(t *testing.T) {
	pool := newTestPool(t)
	_, q, router := newUIHandler(t, pool, &fakeNotifier{})
	envA := seedEnv(t, q, 1, 1)
	envB := seedEnv(t, q, 1, 1)
	codexRuntime := seedRuntimeForProvider(t, q, protocol.ProviderCodex,
		[]byte(`[{"id":"gpt-x","provider":"openai"}]`))
	codexID := uuidString(codexRuntime.ID)

	codeA, ninoA := bootstrapNinoForWS(t, router, uuidString(envA.WS.ID))
	codeB, ninoB := bootstrapNinoForWS(t, router, uuidString(envB.WS.ID))
	if codeA != http.StatusCreated || codeB != http.StatusCreated {
		t.Fatalf("bootstrap statuses = %d / %d, want 201 / 201", codeA, codeB)
	}

	rec := requestJSON(t, router, http.MethodPatch,
		"/api/workspaces/"+uuidString(envB.WS.ID)+"/agents/"+ninoA, `{"provider":"codex"}`)
	requireStatus(t, rec, http.StatusNotFound)
	if body := rec.Body.String(); !strings.Contains(body, "agent not found") {
		t.Fatalf("cross-workspace switch body = %s", body)
	}
	assertEngineSettings(t, ninoRow(t, q, ninoA), protocol.ProviderPi, "", "", false, "")
	assertEngineSettings(t, ninoRow(t, q, ninoB), protocol.ProviderPi, "", "", false, "")

	rec = requestJSON(t, router, http.MethodPatch,
		"/api/workspaces/"+uuidString(envA.WS.ID)+"/agents/"+ninoA,
		`{"provider":"codex","runtime_id":"`+codexID+`"}`)
	requireStatus(t, rec, http.StatusOK)
	assertEngineSettings(t, ninoRow(t, q, ninoA), protocol.ProviderCodex, "", "", true, codexID)
	assertEngineSettings(t, ninoRow(t, q, ninoB), protocol.ProviderPi, "", "", false, "")
}
