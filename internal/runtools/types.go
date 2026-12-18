// Package runtools defines nontica's shared model-facing tools. Scope is
// supplied exclusively by the server after verifying a running task.
package runtools

import (
	"context"
	"encoding/json"
)

type Scope struct {
	// AutoDelegate is derived from live server authority, never tool arguments.
	AutoDelegate                                                             bool
	WorkspaceID, ProjectID, AgentID, TaskID, ConversationID, IssueID, Source string
}

// CallAPI invokes an allowed workspace operation with validated input.
// The path is relative to the authenticated workspace.
type CallAPI func(ctx context.Context, method, path string, body map[string]any) (json.RawMessage, error)
