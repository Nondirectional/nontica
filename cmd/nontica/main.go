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

	"nontica/internal/version"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := newRootCmd().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

const (
	// humanTokenEnvVar is read only by the CLI's human API client. Never copy
	// it into daemon configuration or an agent child environment.
	humanTokenEnvVar = "NONTICA_HUMAN_TOKEN"
	// legacyDaemonTokenEnvVar remains a fallback for existing CLI setups.
	legacyDaemonTokenEnvVar = "NONTICA_DAEMON_TOKEN"
)

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "nontica",
		Short:         "Run and control nontica agents",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// --version / `nontica version`\uff0812-09-release-version-foundation\uff09\uff1a
	// Version \u643a\u5e26 version.Line \u7684\u5b8c\u6574\u8f93\u51fa\uff08"nontica <v> (commit <c>)"\uff09\uff0c
	// \u6a21\u677f\u53ea\u8d1f\u8d23\u6253\u5370\u5b83\u2014\u2014cobra \u9ed8\u8ba4\u6a21\u677f\u4f1a\u518d\u6253\u4e00\u904d\u7a0b\u5e8f\u540d\uff0c\u5fc5\u987b\u8986\u76d6\uff08design \u00a72.3\uff09\u3002
	// cobra \u53ea\u81ea\u52a8\u63d0\u4f9b --version \u65d7\u6807\uff1bversion \u5b50\u547d\u4ee4\u8865\u4e0a\uff0c\u65b9\u4fbf\u811a\u672c\u8c03\u7528\u3002
	root.Version = version.Line("nontica")
	root.SetVersionTemplate("{{.Version}}\n")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the nontica version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			// errcheck：写入 stdout 失败（管道关闭等）不应让 version 子命令报错。
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), root.Version)
		},
	})

	root.PersistentFlags().String("server", defaultServerURL(), "nontica server URL")
	root.PersistentFlags().String("token", "", "human API bearer token (default: NONTICA_HUMAN_TOKEN, else NONTICA_DAEMON_TOKEN)")
	root.PersistentFlags().String("workspace", os.Getenv(workspaceEnvVar), "workspace id or name (default: NONTICA_WORKSPACE, else the only workspace on the server)")

	root.AddCommand(newDaemonCmd(), newWorkspaceCmd(), newProjectCmd(), newTaskCmd(), newIssueCmd(), newConversationCmd(), newAgentCmd(), newRuntimeCmd(), newMCPCmd())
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
	token := humanAPITokenFromEnv()
	if flag := cmd.Flags().Lookup("token"); flag != nil && flag.Changed {
		token = flag.Value.String()
	}
	if server == "" {
		server = defaultServerURL()
	}
	return newAPIClientFor(server, token)
}

// humanAPITokenFromEnv prefers the dedicated human credential and falls back
// to the legacy daemon-named CLI variable. An explicit --token overrides both.
func humanAPITokenFromEnv() string {
	if token := os.Getenv(humanTokenEnvVar); token != "" {
		return token
	}
	return os.Getenv(legacyDaemonTokenEnvVar)
}

// wsBase is the prefix of every workspace-scoped human API route.
func wsBase(workspaceID string) string {
	return "/api/workspaces/" + workspaceID
}
