package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	db "nontica/pkg/db/generated"
)

func TestValidateAgentModel(t *testing.T) {
	models := []protocol.RuntimeModel{
		{ID: "a", Provider: "p"},
		{ID: "b", Provider: "q"},
	}
	raw, err := json.Marshal(models)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		runtime db.AgentRuntime
		model   string
		wantErr bool
	}{
		{name: "empty model is always allowed", runtime: db.AgentRuntime{Models: raw}, model: ""},
		{name: "nil models column is skipped", runtime: db.AgentRuntime{Models: nil}, model: "anything"},
		{name: "empty models column is skipped", runtime: db.AgentRuntime{Models: []byte("[]")}, model: "anything"},
		{name: "invalid models column is skipped", runtime: db.AgentRuntime{Models: []byte("not json")}, model: "anything"},
		{name: "matching selector", runtime: db.AgentRuntime{Models: raw}, model: "p/a"},
		{name: "matching selector second provider", runtime: db.AgentRuntime{Models: raw}, model: "q/b"},
		{name: "bare id without provider is rejected", runtime: db.AgentRuntime{Models: raw}, model: "a", wantErr: true},
		{name: "wrong provider is rejected", runtime: db.AgentRuntime{Models: raw}, model: "q/a", wantErr: true},
		{name: "unknown model is rejected", runtime: db.AgentRuntime{Models: raw}, model: "p/z", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAgentModel(tt.runtime, tt.model)
			if tt.wantErr {
				if err == nil || err.Error() != "model must be one of the runtime's available models" {
					t.Fatalf("err = %v, want model-must-be-one-of error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestUpdateAgentParams(t *testing.T) {
	tests := []struct {
		name    string
		req     updateAgentRequest
		want    db.UpdateAgentParams
		wantErr bool
	}{
		{
			name: "empty body touches nothing",
			req:  updateAgentRequest{},
			want: db.UpdateAgentParams{},
		},
		{
			name: "nil fields leave columns unchanged",
			req: updateAgentRequest{
				Name:        nil,
				Model:       nil,
				Instruction: nil,
			},
			want: db.UpdateAgentParams{},
		},
		{
			name: "empty string raises the clear flags instead of writing ''",
			req: updateAgentRequest{
				Model:         strPtr(""),
				Instruction:   strPtr(""),
				ThinkingLevel: strPtr(""),
			},
			want: db.UpdateAgentParams{
				ClearModel:         true,
				ClearInstruction:   true,
				ClearThinkingLevel: true,
			},
		},
		{
			name: "non-empty values update fields",
			req: updateAgentRequest{
				Name:        strPtr("  codewriter  "),
				Model:       strPtr("anthropic/claude-sonnet"),
				Instruction: strPtr("Always answer in Chinese."),
			},
			want: db.UpdateAgentParams{
				Name:        pgtype.Text{String: "codewriter", Valid: true},
				Model:       pgtype.Text{String: "anthropic/claude-sonnet", Valid: true},
				Instruction: pgtype.Text{String: "Always answer in Chinese.", Valid: true},
			},
		},
		{
			name:    "blank name is rejected",
			req:     updateAgentRequest{Name: strPtr("   ")},
			wantErr: true,
		},
		{
			name:    "zero max_concurrent_tasks is rejected",
			req:     updateAgentRequest{MaxConcurrentTasks: int32Ptr(0)},
			wantErr: true,
		},
		{
			name:    "negative max_concurrent_tasks is rejected",
			req:     updateAgentRequest{MaxConcurrentTasks: int32Ptr(-3)},
			wantErr: true,
		},
		{
			name: "valid max_concurrent_tasks is set",
			req:  updateAgentRequest{MaxConcurrentTasks: int32Ptr(4)},
			want: db.UpdateAgentParams{
				MaxConcurrentTasks: pgtype.Int4{Int32: 4, Valid: true},
			},
		},
		{
			name: "empty runtime_id raises unset_runtime instead of writing NULL through COALESCE",
			req:  updateAgentRequest{RuntimeID: strPtr("")},
			want: db.UpdateAgentParams{UnsetRuntime: true},
		},
		{
			name:    "malformed runtime_id is rejected",
			req:     updateAgentRequest{RuntimeID: strPtr("not-a-uuid")},
			wantErr: true,
		},
		{
			name: "present skills key replaces the whole list, trimmed",
			req:  updateAgentRequest{Skills: &[]string{"/skills/a", " /skills/b "}},
			want: db.UpdateAgentParams{
				SetSkills: true,
				Skills:    []byte(`["/skills/a","/skills/b"]`),
			},
		},
		{
			name: "present empty skills array clears the list",
			req:  updateAgentRequest{Skills: &[]string{}},
			want: db.UpdateAgentParams{SetSkills: true, Skills: []byte(`[]`)},
		},
		{
			name:    "relative skill path is rejected",
			req:     updateAgentRequest{Skills: &[]string{"skills/a"}},
			wantErr: true,
		},
		{
			name: "present mcp array is validated and stored",
			req: updateAgentRequest{MCPServers: &[]protocol.MCPServerConfig{
				{Name: "fs", Command: "npx", Args: []string{"-y", "srv"}, Env: map[string]string{"K": "V"}},
			}},
			want: db.UpdateAgentParams{
				SetMcp: true,
				Mcp:    []byte(`[{"name":"fs","command":"npx","args":["-y","srv"],"env":{"K":"V"}}]`),
			},
		},
		{
			name: "mcp entry with neither command nor url is rejected",
			req: updateAgentRequest{MCPServers: &[]protocol.MCPServerConfig{
				{Name: "x"},
			}},
			wantErr: true,
		},
		{
			name: "duplicate mcp server names are rejected",
			req: updateAgentRequest{MCPServers: &[]protocol.MCPServerConfig{
				{Name: "a", Command: "x"}, {Name: "a", URL: "https://example.com/mcp"},
			}},
			wantErr: true,
		},
		{
			name: "mcp_enabled is passed through",
			req:  updateAgentRequest{MCPEnabled: &mcpEnabledTrue},
			want: db.UpdateAgentParams{McpEnabled: pgtype.Bool{Bool: true, Valid: true}},
		},
		{
			name: "mcp_inherit_pi is passed through",
			req:  updateAgentRequest{MCPInheritPi: &mcpEnabledTrue},
			want: db.UpdateAgentParams{McpInheritPi: pgtype.Bool{Bool: true, Valid: true}},
		},
		{
			name: "extensions_inherit_pi is passed through",
			req:  updateAgentRequest{ExtensionsInheritPi: &mcpEnabledTrue},
			want: db.UpdateAgentParams{ExtensionsInheritPi: pgtype.Bool{Bool: true, Valid: true}},
		},
		{
			name: "followup_suggestions is passed through",
			req:  updateAgentRequest{FollowupSuggestions: &mcpEnabledTrue},
			want: db.UpdateAgentParams{FollowupSuggestions: pgtype.Bool{Bool: true, Valid: true}},
		},
		{
			name: "absent skills / mcp keys leave the columns unchanged",
			req:  updateAgentRequest{Name: strPtr("renamed")},
			want: db.UpdateAgentParams{Name: pgtype.Text{String: "renamed", Valid: true}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := updateAgentParams(tt.req)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("updateAgentParams(%+v) succeeded, want error", tt.req)
				}
				return
			}
			if err != nil {
				t.Fatalf("updateAgentParams(%+v): %v", tt.req, err)
			}
			// UpdateAgentParams carries []byte JSONB columns, so it is not
			// comparable with ==; compare by value.
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("updateAgentParams(%+v) = %+v, want %+v", tt.req, got, tt.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func int32Ptr(i int32) *int32 { return &i }

var mcpEnabledTrue = true

// TestAgentExtensionsInheritPiAPI pins the extensions_inherit_pi contract end
// to end: the create body defaults it to false and echoes true when set, the
// PATCH flips it, an omitted PATCH key keeps the stored value, and an
// explicit false clears it — the same pointer rule as mcp_inherit_pi.
// DB-backed like the rest of the handler suite; it skips without DATABASE_URL.
func TestAgentExtensionsInheritPiAPI(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	agentsPath := wsPrefix(env) + "/agents"

	// Create without the key: default false.
	rec := postJSON(t, router, agentsPath, `{"name":"ext-inherit-default"}`)
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[agentResponse](t, rec)
	if created.ExtensionsInheritPi {
		t.Fatal("created agent has extensions_inherit_pi = true, want default false")
	}

	// Create with the key: echoed true.
	rec = postJSON(t, router, agentsPath, `{"name":"ext-inherit-on","extensions_inherit_pi":true}`)
	requireStatus(t, rec, http.StatusCreated)
	created = decodeBody[agentResponse](t, rec)
	if !created.ExtensionsInheritPi {
		t.Fatal("create echo extensions_inherit_pi = false, want true")
	}
	path := agentsPath + "/" + created.ID

	// PATCH false clears it.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"extensions_inherit_pi":false}`)
	requireStatus(t, rec, http.StatusOK)
	updated := decodeBody[agentResponse](t, rec)
	if updated.ExtensionsInheritPi {
		t.Fatal("PATCH false left extensions_inherit_pi = true")
	}

	// PATCH true flips it back on.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"extensions_inherit_pi":true}`)
	requireStatus(t, rec, http.StatusOK)
	updated = decodeBody[agentResponse](t, rec)
	if !updated.ExtensionsInheritPi {
		t.Fatal("PATCH true left extensions_inherit_pi = false")
	}

	// PATCH omitting the key keeps the stored value.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"ext-inherit-renamed"}`)
	requireStatus(t, rec, http.StatusOK)
	updated = decodeBody[agentResponse](t, rec)
	if !updated.ExtensionsInheritPi {
		t.Fatal("PATCH without the key dropped extensions_inherit_pi")
	}
	if updated.Name != "ext-inherit-renamed" {
		t.Fatalf("name = %q, want ext-inherit-renamed", updated.Name)
	}
}

// TestAgentFollowupSuggestionsAPI pins the followup_suggestions contract end
// to end, the same pointer rule as extensions_inherit_pi: the create body
// defaults it to false and echoes true when set, the PATCH flips it, an
// omitted PATCH key keeps the stored value, an explicit false clears it.
// DB-backed like the rest of the handler suite; it skips without DATABASE_URL.
func TestAgentFollowupSuggestionsAPI(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 1, 1)
	agentsPath := wsPrefix(env) + "/agents"

	// Create without the key: default false.
	rec := postJSON(t, router, agentsPath, `{"name":"followup-default"}`)
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[agentResponse](t, rec)
	if created.FollowupSuggestions {
		t.Fatal("created agent has followup_suggestions = true, want default false")
	}

	// Create with the key: echoed true.
	rec = postJSON(t, router, agentsPath, `{"name":"followup-on","followup_suggestions":true}`)
	requireStatus(t, rec, http.StatusCreated)
	created = decodeBody[agentResponse](t, rec)
	if !created.FollowupSuggestions {
		t.Fatal("create echo followup_suggestions = false, want true")
	}
	path := agentsPath + "/" + created.ID

	// PATCH false clears it.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"followup_suggestions":false}`)
	requireStatus(t, rec, http.StatusOK)
	updated := decodeBody[agentResponse](t, rec)
	if updated.FollowupSuggestions {
		t.Fatal("PATCH false left followup_suggestions = true")
	}

	// PATCH true flips it back on.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"followup_suggestions":true}`)
	requireStatus(t, rec, http.StatusOK)
	updated = decodeBody[agentResponse](t, rec)
	if !updated.FollowupSuggestions {
		t.Fatal("PATCH true left followup_suggestions = false")
	}

	// PATCH omitting the key keeps the stored value.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"followup-renamed"}`)
	requireStatus(t, rec, http.StatusOK)
	updated = decodeBody[agentResponse](t, rec)
	if !updated.FollowupSuggestions {
		t.Fatal("PATCH without the key dropped followup_suggestions")
	}
	if updated.Name != "followup-renamed" {
		t.Fatalf("name = %q, want followup-renamed", updated.Name)
	}
}

// TestAgentProjectBinding pins the agent.project_id API contract end to end
// (12-08-agent-project-binding, AC2 / AC3): create with a binding echoes and
// stores it, foreign / unknown / malformed ids are rejected without an
// existence leak, PATCH rebinds / unbinds / leaves alone by the three-state
// rule — the unbind assertion reads the COLUMN, not just the 200 (the
// COALESCE chain once silently swallowed `""`; a status-only test would
// have passed that bug, see database-guidelines §Partial update).
func TestAgentProjectBinding(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	env := seedEnv(t, q, 4, 4)
	ctx := context.Background()
	agentsPath := wsPrefix(env) + "/agents"

	// A second project in the same workspace (root_path must differ — 008's
	// UNIQUE (workspace_id, root_path)).
	second, err := q.CreateProject(ctx, db.CreateProjectParams{
		WorkspaceID:  env.WS.ID,
		Name:         "proj-second-" + uuidString(env.WS.ID)[:8],
		RootPath:     env.Project.RootPath + "-second",
		Instruction:  "",
		ContextFiles: []byte("[]"),
	})
	if err != nil {
		t.Fatalf("create second project: %v", err)
	}

	// Create with a binding: 201, the response echoes project_id and the
	// COLUMN carries it.
	rec := postJSON(t, router, agentsPath,
		fmt.Sprintf(`{"name":"bound-agent","project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusCreated)
	created := decodeBody[agentResponse](t, rec)
	if created.ProjectID == nil || *created.ProjectID != uuidString(env.Project.ID) {
		t.Fatalf("created project_id = %v, want %s", created.ProjectID, uuidString(env.Project.ID))
	}
	row, err := q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !row.ProjectID.Valid || uuidString(row.ProjectID) != uuidString(env.Project.ID) {
		t.Fatalf("column project_id = %v, want %s", row.ProjectID, uuidString(env.Project.ID))
	}

	// Create with an unknown UUID → 400 project not found.
	rec = postJSON(t, router, agentsPath, `{"name":"x","project_id":"`+uuid.NewString()+`"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "project not found") {
		t.Fatalf("body = %s", body)
	}
	// Create with another workspace's project → the same 400 (no leak).
	other := seedEnv(t, q, 4, 4)
	rec = postJSON(t, router, agentsPath,
		fmt.Sprintf(`{"name":"y","project_id":%q}`, uuidString(other.Project.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "project not found") {
		t.Fatalf("body = %s", body)
	}
	// Malformed → 400.
	rec = postJSON(t, router, agentsPath, `{"name":"z","project_id":"not-a-uuid"}`)
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "project_id must be a UUID") {
		t.Fatalf("body = %s", body)
	}

	// PATCH rebind to the second project: 200 and the COLUMN moves.
	path := agentsPath + "/" + created.ID
	rec = requestJSON(t, router, http.MethodPatch, path,
		fmt.Sprintf(`{"project_id":%q}`, uuidString(second.ID)))
	requireStatus(t, rec, http.StatusOK)
	updated := decodeBody[agentResponse](t, rec)
	if updated.ProjectID == nil || *updated.ProjectID != uuidString(second.ID) {
		t.Fatalf("rebind project_id = %v, want %s", updated.ProjectID, uuidString(second.ID))
	}
	row, err = q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !row.ProjectID.Valid || uuidString(row.ProjectID) != uuidString(second.ID) {
		t.Fatalf("column after rebind = %v, want %s", row.ProjectID, uuidString(second.ID))
	}

	// PATCH {"project_id":""} unbinds: the COLUMN is NULL afterwards — the
	// exact assertion the COALESCE bug defeated.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"project_id":""}`)
	requireStatus(t, rec, http.StatusOK)
	if updated = decodeBody[agentResponse](t, rec); updated.ProjectID != nil {
		t.Fatalf("unbind project_id = %v, want omitted", updated.ProjectID)
	}
	row, err = q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.ProjectID.Valid {
		t.Fatalf("column after unbind = %v, want NULL (the COALESCE must not swallow \"\")", row.ProjectID)
	}

	// PATCH {} (key absent) leaves the column alone.
	rec = requestJSON(t, router, http.MethodPatch, path, `{"name":"bound-agent-renamed"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.ProjectID.Valid {
		t.Fatalf("absent key changed the column to %v, want still NULL", row.ProjectID)
	}
	if row.Name != "bound-agent-renamed" {
		t.Fatalf("name = %q, want bound-agent-renamed", row.Name)
	}

	// A PATCH that clears several keys at once must clear ALL of them. The
	// params builder used to `return` from the runtime_id "" branch, which
	// silently dropped a project_id "" sent in the same body (the early
	// return was harmless until project_id became the last branch). Bind the
	// agent to the seeded runtime first so the unbind is observable.
	rec = requestJSON(t, router, http.MethodPatch, path,
		fmt.Sprintf(`{"project_id":%q,"runtime_id":%q}`, uuidString(env.Project.ID), uuidString(env.RuntimeID)))
	requireStatus(t, rec, http.StatusOK)
	rec = requestJSON(t, router, http.MethodPatch, path, `{"runtime_id":"","project_id":""}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if row.ProjectID.Valid || row.RuntimeID.Valid {
		t.Fatalf("combined unbind: project_id=%v runtime_id=%v, want both NULL", row.ProjectID, row.RuntimeID)
	}

	// JSON null on project_id decodes to a nil pointer = "key absent" =
	// unchanged. Rebind, send null, and assert the column survived; "" is the
	// only spelling that unbinds (PRD R2.2 / design §3.2 as built).
	rec = requestJSON(t, router, http.MethodPatch, path,
		fmt.Sprintf(`{"project_id":%q}`, uuidString(second.ID)))
	requireStatus(t, rec, http.StatusOK)
	rec = requestJSON(t, router, http.MethodPatch, path, `{"project_id":null,"name":"bound-agent-null"}`)
	requireStatus(t, rec, http.StatusOK)
	row, err = q.GetAgent(ctx, parseUUIDMust(t, created.ID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !row.ProjectID.Valid || uuidString(row.ProjectID) != uuidString(second.ID) {
		t.Fatalf("null project_id unbound the column to %v, want still %s", row.ProjectID, uuidString(second.ID))
	}
	if row.Name != "bound-agent-null" {
		t.Fatalf("null project_id dropped the sibling name change: %q", row.Name)
	}

	// PATCH a non-empty project_id on the workspace agent → 400, and its
	// column stays NULL. Nino is lazily created, so bootstrap it first.
	rec = postJSON(t, router, agentsPath+"/nino", "")
	requireStatus(t, rec, http.StatusCreated)
	nino, err := q.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{
		WorkspaceID: env.WS.ID,
		SystemKey:   pgtype.Text{String: NinoSystemKey, Valid: true},
	})
	if err != nil {
		t.Fatalf("nino: %v", err)
	}
	rec = requestJSON(t, router, http.MethodPatch, agentsPath+"/"+uuidString(nino.ID),
		fmt.Sprintf(`{"project_id":%q}`, uuidString(env.Project.ID)))
	requireStatus(t, rec, http.StatusBadRequest)
	if body := rec.Body.String(); !strings.Contains(body, "the workspace agent cannot be bound to a project") {
		t.Fatalf("body = %s", body)
	}
	nino, err = q.GetAgent(ctx, nino.ID)
	if err != nil {
		t.Fatalf("get nino: %v", err)
	}
	if nino.ProjectID.Valid {
		t.Fatalf("nino column = %v, want NULL", nino.ProjectID)
	}
}
