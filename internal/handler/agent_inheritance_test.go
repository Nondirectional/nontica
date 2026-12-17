package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// TestAgentInheritanceLegacyDataAndOldClient pins the fixed effective values
// across the read APIs, daemon claim and command refresh. The seeded row keeps
// its historical mcp JSONB and closed switches: they must stay in the column
// but never reappear on a wire payload.
func TestAgentInheritanceLegacyDataAndOldClient(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	h, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	ctx := context.Background()
	seeded, err := q.UpdateAgent(ctx, db.UpdateAgentParams{
		ID:                  env.Agent.ID,
		Skills:              []byte(`["/skills/keep"]`),
		SetSkills:           true,
		Mcp:                 []byte(`[{"name":"legacy","command":"npx","env":{"SECRET":"do-not-send"}}]`),
		SetMcp:              true,
		McpEnabled:          pgtype.Bool{Bool: false, Valid: true},
		McpInheritPi:        pgtype.Bool{Bool: false, Valid: true},
		ExtensionsInheritPi: pgtype.Bool{Bool: false, Valid: true},
		FollowupSuggestions: pgtype.Bool{Bool: true, Valid: true},
	})
	if err != nil {
		t.Fatalf("seed legacy agent: %v", err)
	}

	rec := requestJSON(t, router, http.MethodGet, wsPrefix(env)+"/agents", "")
	requireStatus(t, rec, http.StatusOK)
	var list struct {
		Agents []agentResponse `json:"agents"`
	}
	err = json.NewDecoder(rec.Body).Decode(&list)
	if err != nil {
		t.Fatalf("decode agent list: %v", err)
	}
	listed := false
	for _, agent := range list.Agents {
		if agent.ID != uuidString(env.Agent.ID) {
			continue
		}
		listed = true
		assertFixedMCPResponse(t, agent)
		if !reflect.DeepEqual(agent.Skills, []string{"/skills/keep"}) || !agent.FollowupSuggestions {
			t.Fatalf("other settings = %+v, want skills and followups preserved", agent)
		}
	}
	if !listed {
		t.Fatal("seeded agent missing from list response")
	}

	// An old client sends all four keys on PATCH. They are ignored, while
	// skills and followup_suggestions still update normally.
	path := wsPrefix(env) + "/agents/" + uuidString(env.Agent.ID)
	rec = requestJSON(t, router, http.MethodPatch, path, `{
		"skills":["/skills/new"],
		"followup_suggestions":false,
		"mcp":[{"name":"new","command":"node","env":{"TOKEN":"secret"}}],
		"mcp_enabled":false,
		"mcp_inherit_pi":false,
		"extensions_inherit_pi":false
	}`)
	requireStatus(t, rec, http.StatusOK)
	updated := decodeBody[agentResponse](t, rec)
	assertFixedMCPResponse(t, updated)
	if len(notifier.agents) != 1 {
		t.Fatalf("agent pushes = %d, want 1", len(notifier.agents))
	}
	assertFixedMCPResponse(t, notifier.agents[0])
	if !reflect.DeepEqual(updated.Skills, []string{"/skills/new"}) || updated.FollowupSuggestions {
		t.Fatalf("other settings = %+v, want skills updated and followups off", updated)
	}
	row, err := q.GetAgent(ctx, env.Agent.ID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !bytes.Equal(row.Mcp, seeded.Mcp) || row.McpEnabled || row.McpInheritPi || row.ExtensionsInheritPi {
		t.Fatalf("PATCH changed legacy columns: mcp=%s enabled=%v mcp_inherit=%v ext_inherit=%v",
			row.Mcp, row.McpEnabled, row.McpInheritPi, row.ExtensionsInheritPi)
	}

	task, err := q.CreateTask(ctx, db.CreateTaskParams{
		AgentID: env.Agent.ID, Source: "api", Prompt: "inspect", Cwd: env.Project.RootPath,
		ProjectID: env.Project.ID, WorkspaceID: env.WS.ID,
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	claimed, err := h.buildClaimedTasks(ctx, []db.Task{task})
	if err != nil {
		t.Fatalf("buildClaimedTasks: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed = %d tasks, want 1", len(claimed))
	}
	assertFixedMCPClaim(t, claimed[0])
	if !reflect.DeepEqual(claimed[0].AgentSkills, []string{"/skills/new"}) || claimed[0].AgentFollowupSuggestions {
		t.Fatalf("claimed other settings = %+v, want skills updated and followups off", claimed[0])
	}

	rec = postJSON(t, router, wsPath(env)+"/commands/refresh",
		`{"agent_id":"`+uuidString(env.Agent.ID)+`","project_id":"`+uuidString(env.Project.ID)+`"}`)
	requireStatus(t, rec, http.StatusAccepted)
	requests := notifier.commandRequestsSnapshot()
	if len(requests) != 1 {
		t.Fatalf("command requests = %d, want 1", len(requests))
	}
	assertFixedMCPCommandSnapshot(t, requests[0].payload.Agent)
	if !reflect.DeepEqual(requests[0].payload.Agent.Skills, []string{"/skills/new"}) {
		t.Fatalf("refresh skills = %#v", requests[0].payload.Agent.Skills)
	}

	serialized, err := json.Marshal(claimed[0])
	if err != nil {
		t.Fatalf("marshal claim: %v", err)
	}
	if bytes := string(serialized); strings.Contains(bytes, "do-not-send") || strings.Contains(bytes, "legacy") {
		t.Fatalf("legacy MCP data leaked into claim: %s", bytes)
	}
}

// TestAgentInheritanceCreationDefaults checks that ordinary creation and Nino
// persist the fixed values so later direct database readers get the same
// answer as the HTTP projection, even before any new middleware runs.
func TestAgentInheritanceCreationDefaults(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	ctx := context.Background()

	rec := postJSON(t, router, wsPrefix(env)+"/agents", `{
		"name":"new-agent",
		"mcp":[{"name":"ignored","command":"sh"}],
		"mcp_enabled":false,
		"mcp_inherit_pi":false,
		"extensions_inherit_pi":false,
		"followup_suggestions":true
	}`)
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[agentResponse](t, rec)
	assertFixedMCPResponse(t, created)
	if !created.FollowupSuggestions {
		t.Fatal("creation lost followup_suggestions")
	}
	createdRow, err := q.GetAgent(ctx, mustParseUUID(t, created.ID))
	if err != nil {
		t.Fatalf("get created agent: %v", err)
	}
	assertFixedMCPRow(t, createdRow)

	rec = postJSON(t, router, wsPrefix(env)+"/agents/nino", "")
	requireStatus(t, rec, http.StatusCreated)
	nino := decodeBody[agentResponse](t, rec)
	assertFixedMCPResponse(t, nino)
	ninoRow, err := q.GetAgentBySystemKey(ctx, ninoLookupParams(env.WS.ID))
	if err != nil {
		t.Fatalf("get Nino: %v", err)
	}
	assertFixedMCPRow(t, ninoRow)

	// An existing Nino with legacy values is still projected as fixed on every
	// read, without rewriting its stored row.
	if _, err := q.UpdateAgent(ctx, db.UpdateAgentParams{
		ID:                  ninoRow.ID,
		Mcp:                 []byte(`[{"name":"legacy"}]`),
		SetMcp:              true,
		McpEnabled:          pgtype.Bool{Bool: false, Valid: true},
		McpInheritPi:        pgtype.Bool{Bool: false, Valid: true},
		ExtensionsInheritPi: pgtype.Bool{Bool: false, Valid: true},
	}); err != nil {
		t.Fatalf("seed legacy Nino: %v", err)
	}
	rec = postJSON(t, router, wsPrefix(env)+"/agents/nino", "")
	requireStatus(t, rec, http.StatusOK)
	assertFixedMCPResponse(t, decodeBody[agentResponse](t, rec))
}

func assertFixedMCPRow(t *testing.T, agent db.Agent) {
	t.Helper()
	if string(agent.Mcp) != "[]" || !agent.McpEnabled || !agent.McpInheritPi || !agent.ExtensionsInheritPi {
		t.Fatalf("stored MCP config = %s, %v, %v, %v, want [] and three true",
			agent.Mcp, agent.McpEnabled, agent.McpInheritPi, agent.ExtensionsInheritPi)
	}
}

func mustParseUUID(t *testing.T, raw string) pgtype.UUID {
	t.Helper()
	return pgtype.UUID{Bytes: uuid.MustParse(raw), Valid: true}
}
