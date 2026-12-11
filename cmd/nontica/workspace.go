package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// workspaceView mirrors the server's workspace DTO.
type workspaceView struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	AutoRunConfig json.RawMessage `json:"auto_run_config"`
	// ToolModel is the utility model for automatic conversation titles
	// (12-11); omitted when unconfigured.
	ToolModel string `json:"tool_model,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func newWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Manage workspaces (the namespace holding projects, agents and tasks)",
	}
	cmd.AddCommand(newWorkspaceListCmd(), newWorkspaceCreateCmd(), newWorkspaceGetCmd(), newWorkspaceDeleteCmd())
	return cmd
}

func newWorkspaceListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List workspaces",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var out struct {
				Workspaces []workspaceView `json:"workspaces"`
			}
			if err := newAPIClient(cmd).get(cmd.Context(), "/api/workspaces", &out); err != nil {
				return err
			}
			if len(out.Workspaces) == 0 {
				fmt.Println("no workspaces")
				return nil
			}
			fmt.Printf("%-36s %s\n", "ID", "NAME")
			for _, ws := range out.Workspaces {
				fmt.Printf("%-36s %s\n", ws.ID, ws.Name)
			}
			return nil
		},
	}
}

func newWorkspaceCreateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "create <name>",
		Short: "Create a workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if name == "" {
				return errors.New("workspace name is required")
			}
			var ws workspaceView
			if err := newAPIClient(cmd).post(cmd.Context(), "/api/workspaces", map[string]any{"name": name}, &ws); err != nil {
				return err
			}
			fmt.Printf("workspace %s created (%s)\n", ws.Name, ws.ID)
			return nil
		},
	}
}

func newWorkspaceGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id|name>",
		Short: "Show one workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			fmt.Printf("id:       %s\nname:     %s\ncreated:  %s\nupdated:  %s\n", ws.ID, ws.Name, ws.CreatedAt, ws.UpdatedAt)
			if ws.ToolModel != "" {
				fmt.Printf("tool_model: %s\n", ws.ToolModel)
			}
			if len(ws.AutoRunConfig) > 0 {
				var buf bytes.Buffer
				if err := json.Indent(&buf, ws.AutoRunConfig, "", "  "); err == nil {
					fmt.Printf("auto_run_config: %s\n", buf.String())
				} else {
					fmt.Printf("auto_run_config: %s\n", ws.AutoRunConfig)
				}
			}
			return nil
		},
	}
}

func newWorkspaceDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id|name>",
		Short: "Delete a workspace and everything in it",
		Long: `Delete a workspace and everything in it.

Cascades to the workspace's projects, agents (including its workspace agent),
tasks, issues and their transcripts. Refused with 409 while the workspace still
has queued / dispatched / running tasks; cancel them first.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if err := client.delete(cmd.Context(), "/api/workspaces/"+ws.ID); err != nil {
				return err
			}
			fmt.Printf("workspace %s deleted\n", ws.Name)
			return nil
		},
	}
}
