package runtools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type catalogSchemaProperty struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Enum        []string `json:"enum,omitempty"`
}

type catalogInputSchema struct {
	Type       string                           `json:"type"`
	Properties map[string]catalogSchemaProperty `json:"properties"`
	Required   []string                         `json:"required"`
}

var legacyAPIActions = []string{
	"create_project",
	"list_projects",
	"update_project",
	"delete_project",
	"create_agent",
	"list_agents",
	"update_agent",
	"delete_agent",
	"list_issues",
	"update_issue",
	"get_task",
}

var legacyAPIProperties = map[string]catalogSchemaProperty{
	"action": {
		Type:        "string",
		Description: "The management operation to run.",
		Enum:        legacyAPIActions,
	},
	"name": {
		Type:        "string",
		Description: "create_project / update_project: project name. create_agent / update_agent: agent name.",
	},
	"root_path": {
		Type:        "string",
		Description: "create_project / update_project: absolute path of the project directory on this machine.",
	},
	"instruction": {
		Type:        "string",
		Description: "create_project / update_project: project instruction appended after the agent instruction on every task; an empty string clears it on update. create_agent / update_agent: agent instruction; an empty string on update clears it.",
	},
	"project_id": {
		Type:        "string",
		Description: "update_project / delete_project: project id (UUID) from a list_projects call. list_issues: only issues of this project (defaults to the current project). create_agent: bind the new agent to this project (defaults to the current conversation's project; a workspace-level conversation leaves it unbound). update_agent: rebind to this project id; an empty string unbinds.",
	},
	"agent_id": {
		Type:        "string",
		Description: "update_agent / delete_agent: agent id (UUID) from a list_agents call.",
	},
	"task_id": {
		Type:        "string",
		Description: "get_task: task id (UUID), e.g. the run id returned by nontica_run_issue.",
	},
	"issue_id": {
		Type:        "string",
		Description: "update_issue: issue id (UUID) from a list_issues call.",
	},
	"status": {
		Type:        "string",
		Description: "list_issues: one of open / in_progress / in_review / done / cancelled. update_issue: the new status; only moves the server allows (e.g. in_review → done or open, done → open, open → cancelled) succeed.",
	},
	"title": {
		Type:        "string",
		Description: "update_issue: new issue title.",
	},
	"description": {
		Type:        "string",
		Description: "update_issue: new issue description; an empty string clears it.",
	},
	"default_agent_id": {
		Type:        "string",
		Description: "update_issue: agent id (UUID) that runs this issue by default; an empty string unsets it.",
	},
	"auto_run": {
		Type:        "boolean",
		Description: "update_issue: turn idle auto-run for this issue on (true) or off (false).",
	},
	"model": {
		Type:        "string",
		Description: "create_agent / update_agent: agent model selector; an empty string on update clears it.",
	},
	"thinking_level": {
		Type:        "string",
		Description: "create_agent / update_agent: one of off / minimal / low / medium / high / xhigh; an empty string on update clears it.",
	},
	"max_concurrent_tasks": {
		Type:        "integer",
		Description: "create_agent / update_agent: how many runs this agent may execute at once (≥ 1).",
	},
	"followup_suggestions": {
		Type:        "boolean",
		Description: "create_agent / update_agent: whether the agent proposes follow-up suggestions after a run.",
	},
	"limit": {
		Type:        "integer",
		Description: "list_issues: page size (server caps at 500).",
	},
	"offset": {
		Type:        "integer",
		Description: "list_issues: offset.",
	},
}

const (
	legacyRunIssueDescription    = "Progress an existing issue (any issue of this workspace) by leaving a comment on it: the server folds the comment into the issue's queued or running run, or dispatches a new run when none is active. Use it when the user asks to run, start or kick off an issue mentioned in the chat, or to nudge an already-running one with new instructions. Calling it on the issue THIS run belongs to is refused — reply in your final message instead."
	legacyCreateIssueDescription = "File a new issue in the current project (same workspace, same project). Use it when the user asks to track, file or remember something as an issue, or when you discover work that should be scheduled separately. The new issue inherits the current agent as its default agent, so later runs on it start on the same agent."
)

func decodeCatalogSchema(t *testing.T, tool Tool) catalogInputSchema {
	t.Helper()
	var schema catalogInputSchema
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("decode %s inputSchema: %v\n%s", tool.Name, err, tool.InputSchema)
	}
	if schema.Type != "object" {
		t.Fatalf("%s inputSchema type = %q, want object", tool.Name, schema.Type)
	}
	return schema
}

func catalogToolMap(t *testing.T, tools []Tool) map[string]Tool {
	t.Helper()
	byName := make(map[string]Tool, len(tools))
	for _, tool := range tools {
		if _, exists := byName[tool.Name]; exists {
			t.Fatalf("duplicate tool %q in %v", tool.Name, catalogToolNames(tools))
		}
		byName[tool.Name] = tool
	}
	return byName
}

func catalogToolNames(tools []Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestCatalogMatchesFrozenCompatibilityContract(t *testing.T) {
	scope := Scope{
		WorkspaceID:    "ws-1",
		ProjectID:      "pr-1",
		AgentID:        "ag-1",
		TaskID:         "task-1",
		ConversationID: "conv-1",
		IssueID:        "issue-1",
		Source:         "cli",
	}
	tools := Catalog(scope)
	if got, want := catalogToolNames(tools), []string{"nontica_run_issue", "nontica_api", "nontica_create_issue"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool names = %v, want %v", got, want)
	}
	byName := catalogToolMap(t, tools)

	runIssue := byName["nontica_run_issue"]
	if runIssue.Description != legacyRunIssueDescription {
		t.Fatalf("nontica_run_issue description changed:\n got %q\nwant %q", runIssue.Description, legacyRunIssueDescription)
	}
	runIssueSchema := decodeCatalogSchema(t, runIssue)
	if want := []string{"issue_id"}; !reflect.DeepEqual(runIssueSchema.Required, want) {
		t.Fatalf("nontica_run_issue required = %v, want %v", runIssueSchema.Required, want)
	}
	if len(runIssueSchema.Properties) != 2 {
		t.Fatalf("nontica_run_issue properties = %v, want issue_id and prompt", runIssueSchema.Properties)
	}
	if got, want := runIssueSchema.Properties["issue_id"], (catalogSchemaProperty{
		Type:        "string",
		Description: "Issue id (UUID).",
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("nontica_run_issue issue_id = %+v, want %+v", got, want)
	}
	if got, want := runIssueSchema.Properties["prompt"], (catalogSchemaProperty{
		Type:        "string",
		Description: "Optional prompt for the run; defaults to the issue title and description.",
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("nontica_run_issue prompt = %+v, want %+v", got, want)
	}

	api := byName["nontica_api"]
	apiSchema := decodeCatalogSchema(t, api)
	if want := []string{"action"}; !reflect.DeepEqual(apiSchema.Required, want) {
		t.Fatalf("nontica_api required = %v, want %v", apiSchema.Required, want)
	}
	if got := apiSchema.Properties["action"].Enum; !reflect.DeepEqual(got, legacyAPIActions) {
		t.Fatalf("nontica_api action enum = %v, want %v", got, legacyAPIActions)
	}
	for name, want := range legacyAPIProperties {
		got, exists := apiSchema.Properties[name]
		if !exists {
			t.Fatalf("nontica_api is missing legacy property %q", name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("nontica_api property %q = %+v, want %+v", name, got, want)
		}
	}
	if len(apiSchema.Properties) != len(legacyAPIProperties)+2 {
		t.Fatalf("nontica_api properties = %d, want legacy %d plus provider and confirm", len(apiSchema.Properties), len(legacyAPIProperties))
	}
	if got := apiSchema.Properties["provider"]; got.Type != "string" || !reflect.DeepEqual(got.Enum, []string{"pi", "codex"}) || !strings.Contains(got.Description, "create_agent") {
		t.Fatalf("nontica_api provider property = %+v", got)
	}
	if got := apiSchema.Properties["confirm"]; got.Type != "boolean" || !strings.Contains(got.Description, "confirm") || !strings.Contains(got.Description, "true") {
		t.Fatalf("nontica_api confirm property = %+v", got)
	}
	for _, phrase := range []string{
		"delete_project",
		"delete_agent",
		"confirm: true",
		"after asking the user to confirm first",
		"provider (pi or codex",
		"an empty instruction clears it",
		"an empty model / thinking_level / instruction clears it",
		"an empty project_id unbinds",
	} {
		if !strings.Contains(api.Description, phrase) {
			t.Fatalf("nontica_api description is missing %q:\n%s", phrase, api.Description)
		}
	}

	createIssue := byName["nontica_create_issue"]
	if createIssue.Description != legacyCreateIssueDescription {
		t.Fatalf("nontica_create_issue description changed:\n got %q\nwant %q", createIssue.Description, legacyCreateIssueDescription)
	}
	createIssueSchema := decodeCatalogSchema(t, createIssue)
	if want := []string{"title"}; !reflect.DeepEqual(createIssueSchema.Required, want) {
		t.Fatalf("nontica_create_issue required = %v, want %v", createIssueSchema.Required, want)
	}
	if len(createIssueSchema.Properties) != 2 {
		t.Fatalf("nontica_create_issue properties = %v, want title and description", createIssueSchema.Properties)
	}
	if got, want := createIssueSchema.Properties["title"], (catalogSchemaProperty{
		Type:        "string",
		Description: "Issue title; keep it short and actionable.",
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("nontica_create_issue title = %+v, want %+v", got, want)
	}
	if got, want := createIssueSchema.Properties["description"], (catalogSchemaProperty{
		Type:        "string",
		Description: "Markdown description. The tool appends a source line naming where this issue was born (the conversation, or this run's task).",
	}); !reflect.DeepEqual(got, want) {
		t.Fatalf("nontica_create_issue description = %+v, want %+v", got, want)
	}
}

func TestCatalogScopeVisibility(t *testing.T) {
	t.Run("workspace conversation omits create_issue", func(t *testing.T) {
		tools := Catalog(Scope{WorkspaceID: "ws-1", Source: "cli"})
		if got, want := catalogToolNames(tools), []string{"nontica_run_issue", "nontica_api"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("tool names = %v, want %v", got, want)
		}
	})

	t.Run("project conversation includes create_issue", func(t *testing.T) {
		tools := Catalog(Scope{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "cli"})
		if got, want := catalogToolNames(tools), []string{"nontica_run_issue", "nontica_api", "nontica_create_issue"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("tool names = %v, want %v", got, want)
		}
	})

	for name, projectID := range map[string]string{
		"auto with project":    "pr-1",
		"auto without project": "",
	} {
		t.Run(name, func(t *testing.T) {
			tools := Catalog(Scope{WorkspaceID: "ws-1", ProjectID: projectID, Source: "auto"})
			if got, want := catalogToolNames(tools), []string{"nontica_api"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("tool names = %v, want %v", got, want)
			}
			api := tools[0]
			if !strings.Contains(strings.ToLower(api.Description), "read-only") ||
				!strings.Contains(api.Description, "cannot create, update, delete, dispatch, or otherwise modify") {
				t.Fatalf("auto nontica_api description is not clearly read-only:\n%s", api.Description)
			}
			schema := decodeCatalogSchema(t, api)
			wantActions := []string{"list_agents", "list_projects", "list_issues", "get_task"}
			if got := schema.Properties["action"].Enum; !reflect.DeepEqual(got, wantActions) {
				t.Fatalf("auto action enum = %v, want %v", got, wantActions)
			}
			if want := []string{"action"}; !reflect.DeepEqual(schema.Required, want) {
				t.Fatalf("auto required = %v, want %v", schema.Required, want)
			}
			if !strings.Contains(strings.ToLower(schema.Properties["action"].Description), "read-only") {
				t.Fatalf("auto action description = %q, want read-only", schema.Properties["action"].Description)
			}
			for _, key := range []string{"action", "project_id", "status", "limit", "offset", "task_id"} {
				if _, exists := schema.Properties[key]; !exists {
					t.Fatalf("auto nontica_api is missing read-only parameter %q", key)
				}
			}
		})
	}
}

func TestDedupeToolsKeepsFirstUniqueDefinition(t *testing.T) {
	first := Tool{
		Name:        "nontica_api",
		Description: "first",
		InputSchema: json.RawMessage(`{"type":"object","description":"first"}`),
	}
	duplicate := Tool{
		Name:        "nontica_api",
		Description: "duplicate",
		InputSchema: json.RawMessage(`{"type":"object","description":"duplicate"}`),
	}
	other := Tool{
		Name:        "nontica_run_issue",
		Description: "other",
		InputSchema: json.RawMessage(`{"type":"object","description":"other"}`),
	}

	got := dedupeTools([]Tool{first, duplicate, other})
	if names := catalogToolNames(got); !reflect.DeepEqual(names, []string{"nontica_api", "nontica_run_issue"}) {
		t.Fatalf("deduped names = %v", names)
	}
	if got[0].Description != "first" {
		t.Fatalf("dedupe kept %q, want the first definition", got[0].Description)
	}
	first.InputSchema[0] = 'x'
	if !json.Valid(got[0].InputSchema) {
		t.Fatal("dedupeTools must clone input schemas")
	}

	for _, scope := range []Scope{
		{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "cli"},
		{WorkspaceID: "ws-1", Source: "cli"},
		{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "auto"},
	} {
		seen := make(map[string]struct{})
		for _, tool := range Catalog(scope) {
			if _, duplicateName := seen[tool.Name]; duplicateName {
				t.Fatalf("Catalog(%+v) returned duplicate tool %q", scope, tool.Name)
			}
			seen[tool.Name] = struct{}{}
		}
	}
}

func TestCatalogReturnsIndependentValues(t *testing.T) {
	scope := Scope{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "cli"}
	first := Catalog(scope)
	original := cloneTool(first[0])
	first[0].Name = "mutated"
	first[0].Description = "mutated"
	first[0].InputSchema[0] = 'x'
	first[0] = Tool{}

	second := Catalog(scope)
	if len(second) != 3 {
		t.Fatalf("second Catalog returned %d tools, want 3", len(second))
	}
	if second[0].Name != original.Name || second[0].Description != original.Description ||
		!reflect.DeepEqual(second[0].InputSchema, original.InputSchema) {
		t.Fatalf("Catalog returned shared mutable data:\n got %+v\nwant %+v", second[0], original)
	}
	if !json.Valid(second[0].InputSchema) {
		t.Fatalf("Catalog schema is invalid after caller mutation: %s", second[0].InputSchema)
	}
}

func TestCatalogConcurrentUse(t *testing.T) {
	scopes := []Scope{
		{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "cli"},
		{WorkspaceID: "ws-1", Source: "cli"},
		{WorkspaceID: "ws-1", ProjectID: "pr-1", Source: "auto"},
		{WorkspaceID: "ws-1", Source: "auto"},
	}
	const workers = 24
	const iterations = 30

	errors := make(chan error, workers)
	var waitGroup sync.WaitGroup
	waitGroup.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(workerID int) {
			defer waitGroup.Done()
			for iteration := 0; iteration < iterations; iteration++ {
				scope := scopes[(workerID+iteration)%len(scopes)]
				tools := Catalog(scope)
				if err := validateConcurrentCatalog(scope, tools); err != nil {
					errors <- fmt.Errorf("worker %d iteration %d: %w", workerID, iteration, err)
					return
				}
				for index := range tools {
					tools[index].InputSchema = append(json.RawMessage(nil), tools[index].InputSchema...)
					if len(tools[index].InputSchema) > 0 {
						tools[index].InputSchema[0] = 'x'
					}
				}
			}
		}(worker)
	}
	waitGroup.Wait()
	close(errors)
	for err := range errors {
		t.Fatal(err)
	}
}

func validateConcurrentCatalog(scope Scope, tools []Tool) error {
	seen := make(map[string]struct{}, len(tools))
	for _, tool := range tools {
		if _, duplicate := seen[tool.Name]; duplicate {
			return fmt.Errorf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = struct{}{}
		if !json.Valid(tool.InputSchema) {
			return fmt.Errorf("%s has invalid schema %q", tool.Name, tool.InputSchema)
		}
	}
	if strings.EqualFold(strings.TrimSpace(scope.Source), "auto") {
		if len(tools) != 1 || tools[0].Name != "nontica_api" {
			return fmt.Errorf("auto tools = %v, want only nontica_api", catalogToolNames(tools))
		}
		var schema catalogInputSchema
		if err := json.Unmarshal(tools[0].InputSchema, &schema); err != nil {
			return err
		}
		want := []string{"list_agents", "list_projects", "list_issues", "get_task"}
		if !reflect.DeepEqual(schema.Properties["action"].Enum, want) {
			return fmt.Errorf("auto enum = %v, want %v", schema.Properties["action"].Enum, want)
		}
		return nil
	}
	if scope.ProjectID == "" && len(tools) != 2 {
		return fmt.Errorf("projectless tools = %v, want 2", catalogToolNames(tools))
	}
	if scope.ProjectID != "" && len(tools) != 3 {
		return fmt.Errorf("project tools = %v, want 3", catalogToolNames(tools))
	}
	return nil
}
