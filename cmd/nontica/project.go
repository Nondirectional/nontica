package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// projectView mirrors the server's project DTO.
type projectView struct {
	ID             string                `json:"id"`
	WorkspaceID    string                `json:"workspace_id"`
	Name           string                `json:"name"`
	RootPath       string                `json:"root_path"`
	DefaultAgentID *string               `json:"default_agent_id"`
	Instruction    string                `json:"instruction"`
	ContextFiles   []taskContextFileView `json:"context_files"`
	CreatedAt      string                `json:"created_at"`
	UpdatedAt      string                `json:"updated_at"`
}

func newProjectCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "project",
		Short: "Manage projects (a code directory with default agent / instruction / context files)",
	}
	cmd.AddCommand(newProjectListCmd(), newProjectCreateCmd(), newProjectUpdateCmd(), newProjectDeleteCmd(), newProjectGetCmd())
	return cmd
}

func listProjects(ctx context.Context, client *apiClient, workspaceID string) ([]projectView, error) {
	var out struct {
		Projects []projectView `json:"projects"`
	}
	if err := client.get(ctx, "/api/workspaces/"+workspaceID+"/projects", &out); err != nil {
		return nil, err
	}
	return out.Projects, nil
}

func agentNameFor(ctx context.Context, client *apiClient, workspaceID, agentID string) string {
	if agentID == "" {
		return "-"
	}
	var out struct {
		Agents []agentView `json:"agents"`
	}
	if err := client.get(ctx, "/api/workspaces/"+workspaceID+"/agents", &out); err != nil {
		return shortID(&agentID)
	}
	for _, a := range out.Agents {
		if a.ID == agentID {
			return a.Name
		}
	}
	return shortID(&agentID)
}

func printProjectTable(ctx context.Context, client *apiClient, workspaceID string, projects []projectView) {
	fmt.Printf("%-36s %-20s %-16s %-10s %s\n", "ID", "NAME", "AGENT", "CTX", "ROOT PATH")
	for _, p := range projects {
		agent := "-"
		if p.DefaultAgentID != nil {
			agent = agentNameFor(ctx, client, workspaceID, *p.DefaultAgentID)
		}
		fmt.Printf("%-36s %-20s %-16s %-10d %s\n", p.ID, truncate(p.Name, 20), truncate(agent, 16), len(p.ContextFiles), p.RootPath)
	}
}

func newProjectListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the workspace's projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			projects, err := listProjects(cmd.Context(), client, ws.ID)
			if err != nil {
				return err
			}
			if len(projects) == 0 {
				fmt.Println("no projects")
				return nil
			}
			printProjectTable(cmd.Context(), client, ws.ID, projects)
			return nil
		},
	}
}

func newProjectGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id|name|root_path>",
		Short: "Show one project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			p, err := resolveProjectRef(cmd.Context(), client, ws, args[0])
			if err != nil {
				return err
			}
			fmt.Printf("id:       %s\n", p.ID)
			fmt.Printf("name:     %s\n", p.Name)
			fmt.Printf("root:     %s\n", p.RootPath)
			fmt.Printf("agent:    %s\n", agentNameFor(cmd.Context(), client, ws.ID, valueOr(p.DefaultAgentID, "")))
			if len(p.ContextFiles) > 0 {
				fmt.Printf("context:  %d file(s)\n", len(p.ContextFiles))
				for _, f := range p.ContextFiles {
					fmt.Printf("          %s (%s)\n", f.Path, humanBytes(f.Size))
				}
			}
			fmt.Printf("created:  %s\nupdated:  %s\n", p.CreatedAt, p.UpdatedAt)
			if p.Instruction != "" {
				fmt.Printf("instruction:\n%s\n", p.Instruction)
			}
			return nil
		},
	}
}

// projectUpdateFlags carries the raw flag values; buildProjectUpdateBody uses
// flags.Changed so an unset flag leaves the stored value untouched.
type projectUpdateFlags struct {
	name            string
	rootPath        string
	defaultAgent    string
	instruction     string
	instructionFile string
	contextPaths    []string
	clearContext    bool
}

var errNoProjectUpdateFields = errors.New("至少指定一个要修改的字段")

func buildProjectUpdateBody(fs *pflag.FlagSet, f projectUpdateFlags) (map[string]any, error) {
	body := map[string]any{}
	if fs.Changed("name") {
		body["name"] = f.name
	}
	if fs.Changed("root-path") {
		abs := normalizeRootPath(f.rootPath)
		if abs == "" {
			return nil, errors.New("--root-path must be an absolute path")
		}
		body["root_path"] = abs
	}
	if fs.Changed("default-agent") {
		body["default_agent_id"] = f.defaultAgent // "" clears
	}
	if fs.Changed("instruction") || fs.Changed("instruction-file") {
		resolved, err := resolveAgentInstruction(f.instruction, f.instructionFile)
		if err != nil {
			return nil, err
		}
		body["instruction"] = resolved
	}
	if fs.Changed("context") || f.clearContext {
		if f.clearContext && len(f.contextPaths) > 0 {
			return nil, errors.New("--context 与 --clear-context 不能同时使用")
		}
		// The caller fills context_files: --context is relative to the effective
		// root_path (new when --root-path is given, otherwise the stored one).
		body["context_files"] = []map[string]string{}
	}
	if len(body) == 0 {
		return nil, errNoProjectUpdateFields
	}
	return body, nil
}

// normalizeRootPath applies the CLI-side form of the server's root_path rule:
// absolute, cleaned, no trailing separator. Existence is NOT checked (W6: the
// directory may live on another machine).
func normalizeRootPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		return ""
	}
	return strings.TrimRight(filepath.Clean(p), "/\\")
}

func newProjectCreateCmd() *cobra.Command {
	var name, rootPath, defaultAgent, instruction, instructionFile string
	var contextPaths []string

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a project in a workspace",
		Long: `Create a project in a workspace.

--root-path must be an absolute path on the runtime that will run the tasks;
its existence is not checked here or by the server (the daemon fails the task
with a clear message when the directory is missing).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			name = strings.TrimSpace(name)
			if name == "" {
				return errors.New("--name is required")
			}
			root := normalizeRootPath(rootPath)
			if root == "" {
				return errors.New("--root-path must be an absolute path")
			}
			resolved, err := resolveAgentInstruction(instruction, instructionFile)
			if err != nil {
				return err
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			body := map[string]any{"name": name, "root_path": root}
			if defaultAgent != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, defaultAgent)
				if err != nil {
					return err
				}
				body["default_agent_id"] = agentID
			}
			if resolved != "" {
				body["instruction"] = resolved
			}
			if len(contextPaths) > 0 {
				files, err := readContextFiles(root, contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			var p projectView
			if err := client.post(cmd.Context(), "/api/workspaces/"+ws.ID+"/projects", body, &p); err != nil {
				return err
			}
			fmt.Printf("project %s created (%s) → %s\n", p.Name, p.ID, p.RootPath)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "project name (required)")
	cmd.Flags().StringVar(&rootPath, "root-path", "", "absolute path of the code directory on the runtime (required)")
	cmd.Flags().StringVar(&defaultAgent, "default-agent", "", "default agent name or id for tasks created without one")
	cmd.Flags().StringVar(&instruction, "instruction", "", "project instruction (appended after the agent instruction)")
	cmd.Flags().StringVar(&instructionFile, "instruction-file", "", "read the instruction from a file")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "context file attached to every task of the project, relative to --root-path (repeatable)")
	return cmd
}

func newProjectUpdateCmd() *cobra.Command {
	var flags projectUpdateFlags

	cmd := &cobra.Command{
		Use:   "update <id|name|root_path>",
		Short: "Update a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			p, err := resolveProjectRef(cmd.Context(), client, ws, args[0])
			if err != nil {
				return err
			}
			body, err := buildProjectUpdateBody(cmd.Flags(), flags)
			if err != nil {
				return err
			}
			// --context is relative to the effective root_path: the new one when
			// --root-path is also given, otherwise the stored one.
			if _, ok := body["context_files"]; ok && len(flags.contextPaths) > 0 {
				base, _ := body["root_path"].(string)
				if base == "" {
					base = p.RootPath
				}
				files, err := readContextFiles(base, flags.contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			if id, ok := body["default_agent_id"]; ok && id != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, id.(string))
				if err != nil {
					return err
				}
				body["default_agent_id"] = agentID
			}
			var updated projectView
			if err := client.patch(cmd.Context(), "/api/workspaces/"+ws.ID+"/projects/"+p.ID, body, &updated); err != nil {
				return err
			}
			fmt.Printf("project %s updated (%s)\n", updated.Name, updated.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&flags.name, "name", "", "new name")
	cmd.Flags().StringVar(&flags.rootPath, "root-path", "", "new absolute root path")
	cmd.Flags().StringVar(&flags.defaultAgent, "default-agent", "", "default agent name or id (\"\" clears)")
	cmd.Flags().StringVar(&flags.instruction, "instruction", "", "project instruction (\"\" clears)")
	cmd.Flags().StringVar(&flags.instructionFile, "instruction-file", "", "read the instruction from a file")
	cmd.Flags().StringArrayVar(&flags.contextPaths, "context", nil, "replace the project's context files with these paths, relative to the effective --root-path (repeatable)")
	cmd.Flags().BoolVar(&flags.clearContext, "clear-context", false, "remove every project context file")
	return cmd
}

func newProjectDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id|name|root_path>",
		Short: "Delete a project and everything in it",
		Long: `Delete a project and everything in it.

Cascades to the project's tasks, issues and their transcripts. Refused with
409 while it still has queued / dispatched / running tasks; cancel them first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			p, err := resolveProjectRef(cmd.Context(), client, ws, args[0])
			if err != nil {
				return err
			}
			if err := client.delete(cmd.Context(), "/api/workspaces/"+ws.ID+"/projects/"+p.ID); err != nil {
				return err
			}
			fmt.Printf("project %s deleted\n", p.Name)
			return nil
		},
	}
}

// resolveAgentIDIn accepts a UUID or an agent name inside one workspace.
func resolveAgentIDIn(ctx context.Context, client *apiClient, workspaceID, nameOrID string) (string, error) {
	if _, err := uuid.Parse(nameOrID); err == nil {
		return nameOrID, nil
	}
	var out struct {
		Agents []agentView `json:"agents"`
	}
	if err := client.get(ctx, "/api/workspaces/"+workspaceID+"/agents", &out); err != nil {
		return "", err
	}
	available := make([]string, 0, len(out.Agents))
	for _, agent := range out.Agents {
		if agent.Name == nameOrID {
			return agent.ID, nil
		}
		available = append(available, agent.Name)
	}
	if len(available) == 0 {
		return "", fmt.Errorf("agent %q not found (workspace has no agents)", nameOrID)
	}
	return "", fmt.Errorf("agent %q not found (available: %s)", nameOrID, strings.Join(available, ", "))
}
