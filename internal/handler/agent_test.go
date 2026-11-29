package handler

import (
	"encoding/json"
	"reflect"
	"testing"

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
