package runtools

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

// Tool is one MCP tool discovery entry. InputSchema is JSON Schema.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type autoAPIContract struct {
	Tool              string   `json:"tool"`
	Description       string   `json:"description"`
	ActionDescription string   `json:"action_description"`
	Actions           []string `json:"actions"`
}

type contractFile struct {
	Tools   []Tool          `json:"tools"`
	AutoAPI autoAPIContract `json:"auto_api"`
}

type frozenContract struct {
	tools       []Tool
	autoAPITool Tool
}

//go:embed tools.json
var contractJSON []byte

var frozen = mustFreezeContract(contractJSON)

// Catalog returns the MCP tool definitions visible to one verified run scope.
// Every call returns fresh slices so concurrent callers cannot mutate shared
// contract data.
func Catalog(scope Scope) []Tool {
	if strings.EqualFold(strings.TrimSpace(scope.Source), "auto") {
		tools := []Tool{cloneTool(frozen.autoAPITool)}
		if scope.AutoDelegate {
			run, _ := findTool(frozen.tools, issueActionRun)
			run.Description = "Queue a separate unattended run for an open Issue opted into automatic work in this project, with the same agent and sandbox. Requires an idle window and available budget. Cannot join an active run."
			tools = append(tools, cloneTool(run))
		}
		return tools
	}

	hasProject := strings.TrimSpace(scope.ProjectID) != ""
	tools := make([]Tool, 0, len(frozen.tools))
	for _, tool := range frozen.tools {
		if tool.Name == "nontica_create_issue" && !hasProject {
			continue
		}
		tools = append(tools, cloneTool(tool))
	}
	return tools
}

func mustFreezeContract(data []byte) frozenContract {
	var file contractFile
	if err := json.Unmarshal(data, &file); err != nil {
		panic("runtools: invalid tools.json: " + err.Error())
	}

	tools := dedupeTools(file.Tools)
	for _, name := range []string{"nontica_run_issue", "nontica_api", "nontica_create_issue"} {
		if _, found := findTool(tools, name); !found {
			panic("runtools: tools.json is missing " + name)
		}
	}
	for _, tool := range tools {
		if tool.Name == "" || tool.Description == "" {
			panic("runtools: tools.json contains a tool without a name or description")
		}
		if len(tool.InputSchema) == 0 || !json.Valid(tool.InputSchema) {
			panic(fmt.Sprintf("runtools: %s has an invalid inputSchema", tool.Name))
		}
	}

	apiTool, found := findTool(tools, file.AutoAPI.Tool)
	if !found {
		panic("runtools: tools.json auto_api references a missing tool")
	}
	if file.AutoAPI.Description == "" || file.AutoAPI.ActionDescription == "" || len(file.AutoAPI.Actions) == 0 {
		panic("runtools: tools.json auto_api is incomplete")
	}
	autoAPITool, err := makeAutoAPITool(apiTool, file.AutoAPI)
	if err != nil {
		panic("runtools: " + err.Error())
	}
	return frozenContract{tools: tools, autoAPITool: autoAPITool}
}

func dedupeTools(tools []Tool) []Tool {
	seen := make(map[string]struct{}, len(tools))
	unique := make([]Tool, 0, len(tools))
	for _, tool := range tools {
		if _, exists := seen[tool.Name]; exists {
			continue
		}
		seen[tool.Name] = struct{}{}
		unique = append(unique, cloneTool(tool))
	}
	return unique
}

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

func makeAutoAPITool(apiTool Tool, auto autoAPIContract) (Tool, error) {
	var schema map[string]any
	if err := json.Unmarshal(apiTool.InputSchema, &schema); err != nil {
		return Tool{}, fmt.Errorf("decode %s inputSchema: %w", apiTool.Name, err)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		return Tool{}, fmt.Errorf("%s inputSchema has no properties object", apiTool.Name)
	}
	action, ok := properties["action"].(map[string]any)
	if !ok {
		return Tool{}, fmt.Errorf("%s inputSchema has no action property", apiTool.Name)
	}
	fullEnum, ok := action["enum"].([]any)
	if !ok {
		return Tool{}, fmt.Errorf("%s inputSchema action has no enum", apiTool.Name)
	}

	allowed := make(map[string]struct{}, len(fullEnum))
	for _, value := range fullEnum {
		name, isString := value.(string)
		if !isString || name == "" {
			return Tool{}, fmt.Errorf("%s inputSchema action enum contains an invalid value", apiTool.Name)
		}
		if _, duplicate := allowed[name]; duplicate {
			return Tool{}, fmt.Errorf("%s inputSchema action enum repeats %q", apiTool.Name, name)
		}
		allowed[name] = struct{}{}
	}

	autoActions := make([]any, 0, len(auto.Actions))
	seen := make(map[string]struct{}, len(auto.Actions))
	for _, name := range auto.Actions {
		if name == "" {
			return Tool{}, fmt.Errorf("auto_api contains an empty action")
		}
		if _, duplicate := seen[name]; duplicate {
			return Tool{}, fmt.Errorf("auto_api action %q is duplicated", name)
		}
		if _, permitted := allowed[name]; !permitted {
			return Tool{}, fmt.Errorf("auto_api action %q is not in %s", name, apiTool.Name)
		}
		seen[name] = struct{}{}
		autoActions = append(autoActions, name)
	}

	action["enum"] = autoActions
	action["description"] = auto.ActionDescription
	encoded, err := json.Marshal(schema)
	if err != nil {
		return Tool{}, fmt.Errorf("encode %s auto inputSchema: %w", apiTool.Name, err)
	}
	apiTool.Description = auto.Description
	apiTool.InputSchema = encoded
	return cloneTool(apiTool), nil
}

func cloneTool(tool Tool) Tool {
	tool.InputSchema = append(json.RawMessage(nil), tool.InputSchema...)
	return tool
}
