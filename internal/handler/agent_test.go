package handler

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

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
			if got != tt.want {
				t.Fatalf("updateAgentParams(%+v) = %+v, want %+v", tt.req, got, tt.want)
			}
		})
	}
}

func strPtr(s string) *string { return &s }

func int32Ptr(i int32) *int32 { return &i }
