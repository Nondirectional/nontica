package runtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"nontica/internal/protocol"
)

const (
	mgmtActionCreateProject = "create_project"
	mgmtActionListProjects  = "list_projects"
	mgmtActionUpdateProject = "update_project"
	mgmtActionDeleteProject = "delete_project"
	mgmtActionCreateAgent   = "create_agent"
	mgmtActionListAgents    = "list_agents"
	mgmtActionUpdateAgent   = "update_agent"
	mgmtActionDeleteAgent   = "delete_agent"

	mgmtExpectedActions = "create_project, list_projects, update_project, delete_project, create_agent, list_agents, update_agent, delete_agent, list_issues, update_issue or get_task"
)

var mgmtForbiddenAgentKeys = []string{
	"mcp",
	"mcp_enabled",
	"mcp_inherit_pi",
	"extensions_inherit_pi",
	"skills",
	"runtime_id",
}

type mgmtProject struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RootPath string `json:"root_path"`
}

type mgmtProjectList struct {
	Projects []mgmtProject `json:"projects"`
}

type mgmtAgent struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Model              string `json:"model"`
	ThinkingLevel      string `json:"thinking_level"`
	MaxConcurrentTasks int    `json:"max_concurrent_tasks"`
	ProjectID          string `json:"project_id"`
	SystemKey          string `json:"system_key"`
}

type mgmtAgentList struct {
	Agents []mgmtAgent `json:"agents"`
}

// Management implements the project and agent actions of nontica_api.
func Management(ctx context.Context, scope Scope, action string, input map[string]any, api CallAPI) (string, error) {
	if input == nil {
		input = map[string]any{}
	}
	action = strings.TrimSpace(action)
	switch action {
	case mgmtActionCreateProject:
		return mgmtCreateProject(ctx, scope, input, api)
	case mgmtActionListProjects:
		return mgmtListProjects(ctx, scope, api)
	case mgmtActionUpdateProject:
		return mgmtUpdateProject(ctx, input, api)
	case mgmtActionDeleteProject:
		return mgmtDeleteProject(ctx, scope, input, api)
	case mgmtActionCreateAgent:
		return mgmtCreateAgent(ctx, scope, input, api)
	case mgmtActionListAgents:
		return mgmtListAgents(ctx, scope, api)
	case mgmtActionUpdateAgent:
		return mgmtUpdateAgent(ctx, input, api)
	case mgmtActionDeleteAgent:
		return mgmtDeleteAgent(ctx, scope, input, api)
	default:
		return "", fmt.Errorf("unknown action %q: expected %s", action, mgmtExpectedActions)
	}
}

func mgmtCreateProject(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateCreateProject(input); err != nil {
		return "", err
	}
	body := map[string]any{
		"name":             strings.TrimSpace(mgmtStringOrEmpty(input["name"])),
		"root_path":        strings.TrimSpace(mgmtStringOrEmpty(input["root_path"])),
		"instruction":      mgmtStringOrEmpty(input["instruction"]),
		"default_agent_id": scope.AgentID,
	}
	raw, err := api(ctx, "POST", "/projects", body)
	if err != nil {
		return "", err
	}
	var project mgmtProject
	if err = mgmtDecodeResponse(raw, &project); err != nil {
		return "", err
	}
	return "Created project " + project.ID + " (\"" + project.Name + "\", root " + project.RootPath +
		") in this workspace. See it in the Projects page; a new conversation under it starts on that directory.", nil
}

func mgmtListProjects(ctx context.Context, scope Scope, api CallAPI) (string, error) {
	raw, err := api(ctx, "GET", "/projects", nil)
	if err != nil {
		return "", err
	}
	var list mgmtProjectList
	if err = mgmtDecodeResponse(raw, &list); err != nil {
		return "", err
	}
	if len(list.Projects) == 0 {
		return "No projects in this workspace yet.", nil
	}
	lines := make([]string, 0, len(list.Projects))
	for _, project := range list.Projects {
		line := project.ID + " — " + project.Name + " — " + project.RootPath
		if project.ID == scope.ProjectID {
			line += " (current)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func mgmtUpdateProject(ctx context.Context, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateUpdateProject(input); err != nil {
		return "", err
	}
	displayID := strings.TrimSpace(mgmtStringOrEmpty(input["project_id"]))
	body := make(map[string]any, 3)
	if value, exists := input["name"]; exists && value != nil {
		name := strings.TrimSpace(mgmtStringOrEmpty(value))
		if name == "" {
			return "", errors.New("name must not be empty")
		}
		body["name"] = name
	}
	if value, exists := input["root_path"]; exists && value != nil {
		rootPath := strings.TrimSpace(mgmtStringOrEmpty(value))
		if rootPath == "" {
			return "", errors.New("root_path must not be empty")
		}
		body["root_path"] = rootPath
	}
	if value, exists := input["instruction"]; exists && value != nil {
		body["instruction"] = mgmtStringOrEmpty(value)
	}
	if len(body) == 0 {
		return "", errors.New("nothing to update: pass name, root_path or instruction")
	}
	pathID, err := mgmtCanonicalUUID(displayID, "project_id must be a UUID")
	if err != nil {
		return "", err
	}
	raw, err := api(ctx, "PATCH", "/projects/"+pathID, body)
	if err != nil {
		return "", err
	}
	var project mgmtProject
	if err = mgmtDecodeResponse(raw, &project); err != nil {
		return "", err
	}
	text := "Updated project " + project.ID + " (\"" + project.Name + "\", root " + project.RootPath + ")"
	if instruction, ok := body["instruction"].(string); ok {
		if strings.TrimSpace(instruction) == "" {
			text += "; instruction cleared"
		} else {
			text += "; instruction updated"
		}
	}
	return text + ".", nil
}

func mgmtDeleteProject(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateDeleteProject(input); err != nil {
		return "", err
	}
	if err := mgmtRequireHumanConfirm(mgmtActionDeleteProject, scope, input); err != nil {
		return "", err
	}
	displayID := strings.TrimSpace(mgmtStringOrEmpty(input["project_id"]))
	pathID, err := mgmtCanonicalUUID(displayID, "project_id must be a UUID")
	if err != nil {
		return "", err
	}
	if _, err = api(ctx, "DELETE", "/projects/"+pathID, nil); err != nil {
		return "", err
	}
	return "Deleted project " + displayID + ".", nil
}

func mgmtCreateAgent(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateCreateAgent(input); err != nil {
		return "", err
	}
	body, err := mgmtAgentBodyFromInput(mgmtActionCreateAgent, input)
	if err != nil {
		return "", err
	}
	boundProject := strings.TrimSpace(mgmtStringOrEmpty(input["project_id"]))
	if boundProject == "" {
		boundProject = scope.ProjectID
	}
	if boundProject != "" {
		body["project_id"] = boundProject
	} else {
		delete(body, "project_id")
	}
	raw, err := api(ctx, "POST", "/agents", body)
	if err != nil {
		return "", err
	}
	var agent mgmtAgent
	if err = mgmtDecodeResponse(raw, &agent); err != nil {
		return "", err
	}
	binding := " (workspace-level)"
	if agent.ProjectID != "" {
		binding = " (project " + agent.ProjectID + ")"
	}
	return "Created agent " + agent.ID + " — " + agent.Name + binding + ". Adjust it with update_agent.", nil
}

func mgmtListAgents(ctx context.Context, scope Scope, api CallAPI) (string, error) {
	raw, err := api(ctx, "GET", "/agents", nil)
	if err != nil {
		return "", err
	}
	var list mgmtAgentList
	if err = mgmtDecodeResponse(raw, &list); err != nil {
		return "", err
	}
	if len(list.Agents) == 0 {
		return "No agents in this workspace.", nil
	}
	// The old Pi extension cached project names for the whole session. Each MCP
	// call is stateless here, so the lookup refreshes per non-empty list_agents
	// and degrades to raw project ids when it fails.
	projectNames := mgmtFetchProjectNames(ctx, api)
	lines := make([]string, 0, len(list.Agents))
	for _, agent := range list.Agents {
		model := agent.Model
		if model == "" {
			model = "(default)"
		}
		thinking := agent.ThinkingLevel
		if thinking == "" {
			thinking = "(default)"
		}
		line := agent.ID + " — " + agent.Name +
			" — model=" + model +
			" thinking=" + thinking +
			" max=" + strconv.Itoa(agent.MaxConcurrentTasks)
		if agent.ProjectID != "" {
			projectName := projectNames[agent.ProjectID]
			if projectName == "" {
				projectName = agent.ProjectID
			}
			line += " — project " + projectName
		}
		if agent.SystemKey != "" {
			line += " (workspace agent)"
		}
		if agent.ID == scope.AgentID {
			line += " (current)"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

func mgmtFetchProjectNames(ctx context.Context, api CallAPI) map[string]string {
	names := make(map[string]string)
	raw, err := api(ctx, "GET", "/projects", nil)
	if err != nil {
		return names
	}
	var list mgmtProjectList
	if err = mgmtDecodeResponse(raw, &list); err != nil {
		return names
	}
	for _, project := range list.Projects {
		names[project.ID] = project.Name
	}
	return names
}

func mgmtUpdateAgent(ctx context.Context, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateUpdateAgent(input); err != nil {
		return "", err
	}
	body, err := mgmtAgentBodyFromInput(mgmtActionUpdateAgent, input)
	if err != nil {
		return "", err
	}
	if len(body) == 0 {
		return "", errors.New("nothing to update: pass name, model, thinking_level, instruction, max_concurrent_tasks, followup_suggestions or project_id")
	}
	displayID := strings.TrimSpace(mgmtStringOrEmpty(input["agent_id"]))
	pathID, err := mgmtCanonicalUUID(displayID, "agent_id must be a UUID")
	if err != nil {
		return "", err
	}
	if _, err = api(ctx, "PATCH", "/agents/"+pathID, body); err != nil {
		return "", err
	}
	text := "Updated agent " + displayID
	if _, ok := body["name"]; ok {
		text += "; name updated"
	}
	if model, ok := body["model"].(string); ok {
		if model == "" {
			text += "; model cleared"
		} else {
			text += "; model updated"
		}
	}
	if thinking, ok := body["thinking_level"].(string); ok {
		if thinking == "" {
			text += "; thinking_level cleared"
		} else {
			text += "; thinking_level updated"
		}
	}
	if instruction, ok := body["instruction"].(string); ok {
		if instruction == "" {
			text += "; instruction cleared"
		} else {
			text += "; instruction updated"
		}
	}
	if maxTasks, ok := body["max_concurrent_tasks"].(int); ok {
		text += "; max_concurrent_tasks=" + strconv.Itoa(maxTasks)
	}
	if followup, ok := body["followup_suggestions"].(bool); ok {
		text += "; followup_suggestions=" + strconv.FormatBool(followup)
	}
	if projectID, ok := body["project_id"].(string); ok {
		if projectID == "" {
			text += "; project unbound"
		} else {
			text += "; project " + projectID
		}
	}
	return text + ".", nil
}

func mgmtDeleteAgent(ctx context.Context, scope Scope, input map[string]any, api CallAPI) (string, error) {
	if err := mgmtValidateDeleteAgent(input); err != nil {
		return "", err
	}
	if err := mgmtRequireHumanConfirm(mgmtActionDeleteAgent, scope, input); err != nil {
		return "", err
	}
	displayID := strings.TrimSpace(mgmtStringOrEmpty(input["agent_id"]))
	pathID, err := mgmtCanonicalUUID(displayID, "agent_id must be a UUID")
	if err != nil {
		return "", err
	}
	if _, err = api(ctx, "DELETE", "/agents/"+pathID, nil); err != nil {
		return "", err
	}
	return "Deleted agent " + displayID + ".", nil
}

func mgmtValidateCreateProject(input map[string]any) error {
	if !mgmtHasText(input, "name") || !mgmtHasText(input, "root_path") {
		return errors.New("create_project requires: name (string), root_path (string)")
	}
	if !mgmtIsStringOrNull(input, "instruction") {
		return errors.New("create_project: instruction must be a string")
	}
	return nil
}

func mgmtValidateUpdateProject(input map[string]any) error {
	if !mgmtHasText(input, "project_id") {
		return errors.New("update_project requires: project_id (string)")
	}
	if !mgmtIsStringOrNull(input, "name") ||
		!mgmtIsStringOrNull(input, "root_path") ||
		!mgmtIsStringOrNull(input, "instruction") {
		return errors.New("update_project: name, root_path and instruction must be strings")
	}
	return nil
}

func mgmtValidateDeleteProject(input map[string]any) error {
	if !mgmtHasText(input, "project_id") {
		return errors.New("delete_project requires: project_id (string)")
	}
	return nil
}

func mgmtValidateCreateAgent(input map[string]any) error {
	if !mgmtHasText(input, "name") {
		return errors.New("create_agent requires: name (string)")
	}
	if !mgmtIsStringOrNull(input, "model") ||
		!mgmtIsStringOrNull(input, "thinking_level") ||
		!mgmtIsStringOrNull(input, "instruction") {
		return errors.New("create_agent: model, thinking_level and instruction must be strings")
	}
	if !mgmtIsStringOrNull(input, "project_id") {
		return errors.New("create_agent: project_id must be a string")
	}
	if !mgmtIsStringOrNull(input, "provider") {
		return errors.New("create_agent: provider must be a string")
	}
	if !mgmtIsIntegerOrNull(input, "max_concurrent_tasks", 1) {
		return errors.New("create_agent: max_concurrent_tasks must be an integer >= 1")
	}
	if !mgmtIsBooleanOrNull(input, "followup_suggestions") {
		return errors.New("create_agent: followup_suggestions must be a boolean")
	}
	return nil
}

func mgmtValidateUpdateAgent(input map[string]any) error {
	if !mgmtHasText(input, "agent_id") {
		return errors.New("update_agent requires: agent_id (string)")
	}
	if !mgmtIsStringOrNull(input, "name") ||
		!mgmtIsStringOrNull(input, "model") ||
		!mgmtIsStringOrNull(input, "thinking_level") ||
		!mgmtIsStringOrNull(input, "instruction") {
		return errors.New("update_agent: name, model, thinking_level and instruction must be strings")
	}
	if !mgmtIsStringOrNull(input, "project_id") {
		return errors.New("update_agent: project_id must be a string")
	}
	if !mgmtIsIntegerOrNull(input, "max_concurrent_tasks", 1) {
		return errors.New("update_agent: max_concurrent_tasks must be an integer >= 1")
	}
	if !mgmtIsBooleanOrNull(input, "followup_suggestions") {
		return errors.New("update_agent: followup_suggestions must be a boolean")
	}
	return nil
}

func mgmtValidateDeleteAgent(input map[string]any) error {
	if !mgmtHasText(input, "agent_id") {
		return errors.New("delete_agent requires: agent_id (string)")
	}
	return nil
}

func mgmtRequireHumanConfirm(action string, scope Scope, input map[string]any) error {
	if scope.Source != "api" && scope.Source != "cli" {
		return fmt.Errorf("%s requires a human api or cli source", action)
	}
	confirmed, ok := input["confirm"].(bool)
	if !ok || !confirmed {
		return fmt.Errorf("%s requires confirm: true after the user confirms", action)
	}
	return nil
}

// mgmtAgentBodyFromInput is the single whitelist gate for create_agent and
// update_agent. Trust switches, skills and runtime binding are refused rather
// than silently dropped, and update_agent cannot change the engine.
func mgmtAgentBodyFromInput(action string, input map[string]any) (map[string]any, error) {
	for _, key := range mgmtForbiddenAgentKeys {
		if _, exists := input[key]; exists {
			return nil, fmt.Errorf("%s: %s is not settable through this tool", action, key)
		}
	}
	if action == mgmtActionUpdateAgent {
		if _, exists := input["provider"]; exists {
			return nil, errors.New("update_agent: provider is not settable through this tool")
		}
	}
	body := make(map[string]any, 8)
	if value, exists := input["name"]; exists && value != nil {
		body["name"] = mgmtStringOrEmpty(value)
	}
	if value, exists := input["model"]; exists && value != nil {
		body["model"] = mgmtStringOrEmpty(value)
	}
	if value, exists := input["project_id"]; exists && value != nil {
		body["project_id"] = mgmtStringOrEmpty(value)
	}
	if value, exists := input["thinking_level"]; exists && value != nil {
		body["thinking_level"] = mgmtStringOrEmpty(value)
	}
	if value, exists := input["instruction"]; exists && value != nil {
		body["instruction"] = mgmtStringOrEmpty(value)
	}
	if value, exists := input["max_concurrent_tasks"]; exists && value != nil {
		count, ok := mgmtIntegerFromInput(value)
		if !ok {
			return nil, errors.New(action + ": max_concurrent_tasks must be an integer >= 1")
		}
		body["max_concurrent_tasks"] = count
	}
	if value, exists := input["followup_suggestions"]; exists && value != nil {
		enabled, ok := value.(bool)
		if !ok {
			return nil, errors.New(action + ": followup_suggestions must be a boolean")
		}
		body["followup_suggestions"] = enabled
	}
	if action == mgmtActionCreateAgent {
		if value, exists := input["provider"]; exists && value != nil {
			provider := mgmtStringOrEmpty(value)
			if provider != "" {
				if !protocol.ValidProvider(provider) {
					return nil, fmt.Errorf("provider must be one of %s, %s", protocol.ProviderPi, protocol.ProviderCodex)
				}
				body["provider"] = provider
			}
		}
	}
	if thinking, ok := body["thinking_level"].(string); ok && thinking != "" && !mgmtValidThinkingLevel(thinking) {
		return nil, errors.New(`thinking_level must be one of off, minimal, low, medium, high, xhigh (or "" to clear)`)
	}
	return body, nil
}

func mgmtHasText(input map[string]any, key string) bool {
	value, ok := input[key].(string)
	return ok && strings.TrimSpace(value) != ""
}

func mgmtIsStringOrNull(input map[string]any, key string) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	_, ok := value.(string)
	return ok
}

func mgmtIsBooleanOrNull(input map[string]any, key string) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	_, ok := value.(bool)
	return ok
}

func mgmtIsIntegerOrNull(input map[string]any, key string, min int) bool {
	value, exists := input[key]
	if !exists || value == nil {
		return true
	}
	number, ok := mgmtIntegerFromInput(value)
	return ok && number >= min
}

func mgmtIntegerFromInput(value any) (int, bool) {
	number, ok := mgmtNumberFromInput(value)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
		return 0, false
	}
	const maxSafeInteger = 1<<53 - 1
	if number < -maxSafeInteger || number > maxSafeInteger {
		return 0, false
	}
	converted := int64(number)
	if int64(int(converted)) != converted {
		return 0, false
	}
	return int(converted), true
}

func mgmtNumberFromInput(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int8:
		return float64(typed), true
	case int16:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint8:
		return float64(typed), true
	case uint16:
		return float64(typed), true
	case uint32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	case json.Number:
		number, err := strconv.ParseFloat(string(typed), 64)
		if err != nil {
			return 0, false
		}
		return number, true
	case string:
		return mgmtParseNumberString(typed)
	default:
		return 0, false
	}
}

func mgmtParseNumberString(raw string) (float64, bool) {
	text := strings.TrimSpace(raw)
	if text == "" || strings.Contains(text, "_") {
		return 0, false
	}
	lower := strings.ToLower(text)
	for _, prefixed := range []struct {
		prefix string
		base   int
	}{
		{prefix: "0x", base: 16},
		{prefix: "0b", base: 2},
		{prefix: "0o", base: 8},
	} {
		if strings.HasPrefix(lower, prefixed.prefix) {
			number, err := strconv.ParseUint(text[2:], prefixed.base, 64)
			if err != nil {
				return 0, false
			}
			return float64(number), true
		}
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

func mgmtValidThinkingLevel(level string) bool {
	switch level {
	case "off", "minimal", "low", "medium", "high", "xhigh":
		return true
	default:
		return false
	}
}

func mgmtCanonicalUUID(raw, message string) (string, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New(message)
	}
	return parsed.String(), nil
}

func mgmtDecodeResponse(raw json.RawMessage, dst any) error {
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode nontica response: %w", err)
	}
	return nil
}

func mgmtStringOrEmpty(value any) string {
	text, _ := value.(string)
	return text
}
