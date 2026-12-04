// Command nontica is the daemon and operator CLI.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	// Embed the IANA tz database: the prod image (alpine:3.22) has no
	// tzdata package and the binary is built CGO_ENABLED=0, so without this
	// time.LoadLocation fails in the container for any non-UTC zone.
	_ "time/tzdata"

	"github.com/spf13/cobra"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "nontica",
		Short:         "Run and control nontica agents",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", os.Getenv("NONTICA_DAEMON_TOKEN"), "daemon bearer token")
	root.PersistentFlags().String("workspace", os.Getenv(workspaceEnvVar), "workspace id or name (default: NONTICA_WORKSPACE, else the only workspace on the server)")

	root.AddCommand(newDaemonCmd(), newWorkspaceCmd(), newProjectCmd(), newTaskCmd(), newIssueCmd(), newConversationCmd(), newAgentCmd(), newRuntimeCmd())
	return root
}

func defaultServerURL() string {
	if v := os.Getenv("NONTICA_SERVER_URL"); v != "" {
		return v
	}
	return "http://localhost:8080"
}

func newAPIClient(cmd *cobra.Command) *apiClient {
	server, _ := cmd.Flags().GetString("server")
	token, _ := cmd.Flags().GetString("token")
	if server == "" {
		server = defaultServerURL()
	}
	return newAPIClientFor(server, token)
}

// wsBase is the prefix of every workspace-scoped human API route.
func wsBase(workspaceID string) string {
	return "/api/workspaces/" + workspaceID
}
