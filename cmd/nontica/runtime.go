package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

type runtimeView struct {
	ID                 string  `json:"id"`
	DaemonID           string  `json:"daemon_id"`
	Provider           string  `json:"provider"`
	DeviceName         *string `json:"device_name"`
	CliVersion         *string `json:"cli_version"`
	Status             string  `json:"status"`
	LastSeenAt         *string `json:"last_seen_at"`
	MaxConcurrentTasks int32   `json:"max_concurrent_tasks"`
}

func newRuntimeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runtime",
		Short: "Inspect daemon runtimes",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered runtimes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var out struct {
				Runtimes []runtimeView `json:"runtimes"`
			}
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/runtimes", &out); err != nil {
				return err
			}
			if len(out.Runtimes) == 0 {
				fmt.Println("no runtimes")
				return nil
			}
			fmt.Printf("%-36s %-12s %-16s %-8s %-8s %-10s %s\n",
				"ID", "PROVIDER", "DEVICE", "STATUS", "MAX", "VERSION", "LAST SEEN")
			for _, runtime := range out.Runtimes {
				fmt.Printf("%-36s %-12s %-16s %-8s %-8d %-10s %s\n",
					runtime.ID, runtime.Provider, valueOr(runtime.DeviceName, "-"), runtime.Status,
					runtime.MaxConcurrentTasks, valueOr(runtime.CliVersion, "-"),
					valueOr(runtime.LastSeenAt, "-"))
			}
			return nil
		},
	})
	return cmd
}
