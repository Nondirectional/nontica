package main

import (
	"os"

	"github.com/spf13/cobra"

	"nontica/internal/runmcp"
)

func newMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run the per-run stdio MCP server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := runmcp.ConfigFromEnv()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			in := cmd.InOrStdin()
			out := cmd.OutOrStdout()
			if out != os.Stdout {
				return runmcp.Serve(ctx, in, out, cfg)
			}

			// An inherited blocking stdout pipe cannot be reliably interrupted
			// by closing it, so return from ExecuteContext on cancellation and
			// let main exit the process.
			done := make(chan error, 1)
			go func() {
				done <- runmcp.Serve(ctx, in, out, cfg)
			}()
			select {
			case err := <-done:
				return err
			case <-ctx.Done():
				return nil
			}
		},
	}
}
