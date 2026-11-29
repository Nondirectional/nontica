package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// workspaceEnvVar is the environment fallback for --workspace (W7).
const workspaceEnvVar = "NONTICA_WORKSPACE"

// workspaceRefFromCmd returns the workspace reference to look up: --workspace
// beats NONTICA_WORKSPACE; "" means "let the server decide" (exactly one
// workspace → that one, otherwise an actionable error, R20).
func workspaceRefFromCmd(cmd *cobra.Command) string {
	if cmd.Flags().Changed("workspace") {
		v, _ := cmd.Flags().GetString("workspace")
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(os.Getenv(workspaceEnvVar))
}

// resolveWorkspaceRef turns a --workspace / NONTICA_WORKSPACE value (or an
// explicit <id|name> argument) into a workspace. An empty ref auto-selects
// when the server holds exactly one workspace.
func resolveWorkspaceRef(ctx context.Context, client *apiClient, ref string) (workspaceView, error) {
	if ref == "" {
		list, err := listWorkspaces(ctx, client)
		if err != nil {
			return workspaceView{}, err
		}
		switch len(list) {
		case 0:
			return workspaceView{}, errors.New("no workspace yet; create one with: nontica workspace create <name>")
		case 1:
			return list[0], nil
		default:
			return workspaceView{}, fmt.Errorf("several workspaces exist; specify --workspace <id|name> or set %s; available: %s",
				workspaceEnvVar, workspaceCandidates(list))
		}
	}
	if _, err := uuid.Parse(ref); err == nil {
		var ws workspaceView
		if err := client.get(ctx, "/api/workspaces/"+ref, &ws); err != nil {
			return workspaceView{}, err
		}
		return ws, nil
	}
	list, err := listWorkspaces(ctx, client)
	if err != nil {
		return workspaceView{}, err
	}
	for _, ws := range list {
		if ws.Name == ref {
			return ws, nil
		}
	}
	if len(list) == 0 {
		return workspaceView{}, errors.New("no workspace yet; create one with: nontica workspace create <name>")
	}
	return workspaceView{}, fmt.Errorf("workspace %q not found (available: %s)", ref, workspaceCandidates(list))
}

func listWorkspaces(ctx context.Context, client *apiClient) ([]workspaceView, error) {
	var out struct {
		Workspaces []workspaceView `json:"workspaces"`
	}
	if err := client.get(ctx, "/api/workspaces", &out); err != nil {
		return nil, err
	}
	return out.Workspaces, nil
}

func workspaceCandidates(list []workspaceView) string {
	names := make([]string, 0, len(list))
	for _, ws := range list {
		names = append(names, ws.Name)
	}
	return strings.Join(names, ", ")
}

// resolveProjectRef turns --project <id|name|root_path> into a project of the
// workspace. Ambiguous names / paths are an error that lists the candidates.
func resolveProjectRef(ctx context.Context, client *apiClient, ws workspaceView, ref string) (projectView, error) {
	if _, err := uuid.Parse(ref); err == nil {
		var p projectView
		if err := client.get(ctx, "/api/workspaces/"+ws.ID+"/projects/"+ref, &p); err != nil {
			return projectView{}, err
		}
		return p, nil
	}
	projects, err := listProjects(ctx, client, ws.ID)
	if err != nil {
		return projectView{}, err
	}
	var byName, byPath []projectView
	for _, p := range projects {
		if p.Name == ref {
			byName = append(byName, p)
		}
		if p.RootPath == ref {
			byPath = append(byPath, p)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return projectView{}, fmt.Errorf("several projects are named %q; use its id or --project <root_path>: %s", ref, projectCandidates(byName))
	}
	if len(byPath) == 1 {
		return byPath[0], nil
	}
	if len(byPath) > 1 {
		return projectView{}, fmt.Errorf("several projects share root_path %q; use an id: %s", ref, projectCandidates(byPath))
	}
	if len(projects) == 0 {
		return projectView{}, fmt.Errorf("project %q not found (workspace %q has no projects; create one with: nontica project create --name <n> --root-path <dir>)", ref, ws.Name)
	}
	return projectView{}, fmt.Errorf("project %q not found (available: %s)", ref, projectCandidates(projects))
}

func projectCandidates(list []projectView) string {
	out := make([]string, 0, len(list))
	for _, p := range list {
		out = append(out, p.Name+" ("+p.RootPath+")")
	}
	return strings.Join(out, ", ")
}
