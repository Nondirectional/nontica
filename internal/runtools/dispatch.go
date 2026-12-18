package runtools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type Result struct {
	Content []TextContent `json:"content"`
	IsError bool          `json:"isError"`
}

func result(text string, failed bool) Result {
	return Result{Content: []TextContent{{Type: "text", Text: text}}, IsError: failed}
}

// Call is the only model-facing dispatch boundary. Errors belong in the MCP
// tool result, including refusal of a self-dispatch or an unconfirmed delete.
func Call(ctx context.Context, scope Scope, params json.RawMessage, api CallAPI) Result {
	var call struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(params, &call); err != nil || call.Name == "" {
		return result("invalid tool name or arguments", true)
	}
	input := call.Arguments
	action := ""
	switch call.Name {
	case "nontica_api":
		raw, _ := input["action"].(string)
		action = strings.TrimSpace(raw)
	case "nontica_create_issue":
		if scope.ProjectID == "" {
			return result("nontica_create_issue requires a project", true)
		}
		action = call.Name
	case "nontica_run_issue":
		action = call.Name
	default:
		return result("unknown nontica tool", true)
	}
	switch scope.Source {
	case "api", "cli":
	case "auto":
		switch action {
		case "list_agents", "list_projects", "list_issues", "get_task":
		case issueActionRun:
			if !scope.AutoDelegate {
				return result("unattended runs have read-only access and cannot delegate or modify work", true)
			}
		default:
			return result("unattended runs have read-only access and cannot delegate or modify work", true)
		}
	default:
		return result("unsupported run source", true)
	}
	// Reject forged identity fields and unknown arguments even when a client
	// skips JSON Schema validation. Management retains its specific errors.
	for key, v := range input {
		if (action == "create_agent" || action == "update_agent") && slices.Contains(mgmtForbiddenAgentKeys, key) {
			continue
		}
		if action == "update_issue" && key == "cwd" {
			continue
		}
		if _, ok := toolArguments[call.Name][key]; !ok {
			return result("unsupported tool argument: "+key, true)
		}
		// API actions validate their own fields. In particular, legacy Pi
		// callers may pass numeric strings for pagination and concurrency.
		if call.Name != "nontica_api" {
			if _, ok := v.(string); !ok {
				return result(key+" must be a string", true)
			}
		}

	}
	if action == "nontica_create_issue" && !mgmtHasText(input, "title") {
		return result("title is required", true)
	}
	var text string
	var err error
	switch action {
	case "nontica_run_issue", "nontica_create_issue":
		if call.Name != action {
			return result("unknown nontica_api action", true)
		}
		text, err = Issues(ctx, scope, action, input, api)
	case "list_issues", "get_task", "update_issue":
		text, err = Issues(ctx, scope, action, input, api)
	case "list_agents", "list_projects", "create_project", "update_project", "delete_project", "create_agent", "update_agent", "delete_agent":
		text, err = Management(ctx, scope, action, input, api)
	default:
		return result(fmt.Sprintf("unknown action %q: expected %s", action, mgmtExpectedActions), true)
	}
	if err != nil {
		return result(err.Error(), true)
	}
	return result(text, false)
}

var toolArguments = func() map[string]map[string]json.RawMessage {
	out := make(map[string]map[string]json.RawMessage)
	for _, tool := range frozen.tools {
		var schema struct{ Properties map[string]json.RawMessage }
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			panic(err)
		}
		out[tool.Name] = schema.Properties
	}
	return out
}()
