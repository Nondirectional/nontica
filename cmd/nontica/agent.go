package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage agent configurations",
	}
	cmd.AddCommand(newAgentCreateCmd(), newAgentListCmd())
	return cmd
}

func newAgentCreateCmd() *cobra.Command {
	var model string
	var thinking string
	var runtimeID string
	var maxConcurrent int

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an agent configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			body := map[string]any{
				"name":           args[0],
				"model":          model,
				"thinking_level": thinking,
				"runtime_id":     runtimeID,
			}
			if maxConcurrent > 0 {
				body["max_concurrent_tasks"] = maxConcurrent
			}
			var agent agentView
			if err := client.post(cmd.Context(), "/api/agents", body, &agent); err != nil {
				return err
			}
			fmt.Printf("agent %s created (%s)\n", agent.Name, agent.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&model, "model", "", "default model")
	cmd.Flags().StringVar(&thinking, "thinking", "", "default thinking level")
	cmd.Flags().StringVar(&runtimeID, "runtime", "", "pin to a runtime id")
	cmd.Flags().IntVar(&maxConcurrent, "max-concurrent", 0, "max concurrent tasks (default 1)")
	return cmd
}

func newAgentListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List agent configurations",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			var out struct {
				Agents []agentView `json:"agents"`
			}
			if err := client.get(cmd.Context(), "/api/agents", &out); err != nil {
				return err
			}
			if len(out.Agents) == 0 {
				fmt.Println("no agents")
				return nil
			}
			fmt.Printf("%-36s %-16s %-8s %-8s %-12s %s\n", "ID", "NAME", "MODEL", "THINK", "RUNTIME", "MAX")
			for _, agent := range out.Agents {
				fmt.Printf("%-36s %-16s %-8s %-8s %-12s %d\n",
					agent.ID, agent.Name, valueOr(agent.Model, "-"), valueOr(agent.ThinkingLevel, "-"),
					shortID(agent.RuntimeID), agent.MaxConcurrentTasks)
			}
			return nil
		},
	}
}

func valueOr(value *string, fallback string) string {
	if value == nil || *value == "" {
		return fallback
	}
	return *value
}

func shortID(id *string) string {
	if id == nil || *id == "" {
		return "-"
	}
	value := *id
	if len(value) > 8 {
		return value[:8]
	}
	return value
}
