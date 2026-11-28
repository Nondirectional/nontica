package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var errNoAgentUpdateFields = errors.New("至少指定一个要修改的字段")

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage agent configurations",
	}
	cmd.AddCommand(newAgentCreateCmd(), newAgentListCmd(), newAgentUpdateCmd(), newAgentDeleteCmd())
	return cmd
}

// resolveAgentInstruction validates --instruction / --instruction-file for
// create and update. --instruction-file wins when both are given.
func resolveAgentInstruction(instruction, instructionFile string) (string, error) {
	if instruction != "" && instructionFile != "" {
		return "", errors.New("--instruction 与 --instruction-file 不能同时使用")
	}
	if instructionFile != "" {
		content, err := os.ReadFile(instructionFile)
		if err != nil {
			return "", fmt.Errorf("read instruction file: %w", err)
		}
		return string(content), nil
	}
	return instruction, nil
}

// agentUpdateFlags carries the raw values of the update flags; which of them
// land in the request body is decided by buildAgentUpdateBody via
// flags.Changed (an unset flag leaves the stored value untouched).
type agentUpdateFlags struct {
	name            string
	model           string
	thinking        string
	runtimeID       string
	maxConcurrent   int32
	instruction     string
	instructionFile string
}

// buildAgentUpdateBody maps changed CLI flags onto the PATCH request body:
// a flag only lands in the body when the user set it explicitly, so unset
// flags leave the stored value untouched. --instruction "" (an explicit empty
// string) is kept in the body to clear the instruction.
func buildAgentUpdateBody(flags *pflag.FlagSet, f agentUpdateFlags) (map[string]any, error) {
	body := map[string]any{}
	if flags.Changed("name") {
		body["name"] = f.name
	}
	if flags.Changed("model") {
		body["model"] = f.model
	}
	if flags.Changed("thinking") {
		body["thinking_level"] = f.thinking
	}
	if flags.Changed("runtime") {
		body["runtime_id"] = f.runtimeID
	}
	if flags.Changed("max-concurrent") {
		body["max_concurrent_tasks"] = f.maxConcurrent
	}
	if flags.Changed("instruction") || flags.Changed("instruction-file") {
		resolved, err := resolveAgentInstruction(f.instruction, f.instructionFile)
		if err != nil {
			return nil, err
		}
		body["instruction"] = resolved
	}
	if len(body) == 0 {
		return nil, errNoAgentUpdateFields
	}
	return body, nil
}

func newAgentUpdateCmd() *cobra.Command {
	var flags agentUpdateFlags

	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update an agent configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := buildAgentUpdateBody(cmd.Flags(), flags)
			if err != nil {
				return err
			}
			client := newAPIClient(cmd)
			var agent agentView
			if err := client.patch(cmd.Context(), "/api/agents/"+args[0], body, &agent); err != nil {
				return err
			}
			fmt.Printf("agent %s updated (%s)\n", agent.Name, agent.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&flags.name, "name", "", "new display name")
	cmd.Flags().StringVar(&flags.model, "model", "", "default model")
	cmd.Flags().StringVar(&flags.thinking, "thinking", "", "default thinking level")
	cmd.Flags().StringVar(&flags.runtimeID, "runtime", "", "pin to a runtime id (\"\" unbinds)")
	cmd.Flags().Int32Var(&flags.maxConcurrent, "max-concurrent", 0, "max concurrent tasks")
	cmd.Flags().StringVar(&flags.instruction, "instruction", "", "agent instruction (\"\" clears it)")
	cmd.Flags().StringVar(&flags.instructionFile, "instruction-file", "", "read the instruction from a file")
	return cmd
}

func newAgentCreateCmd() *cobra.Command {
	var model string
	var thinking string
	var runtimeID string
	var maxConcurrent int
	var instruction string
	var instructionFile string

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an agent configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, err := resolveAgentInstruction(instruction, instructionFile)
			if err != nil {
				return err
			}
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
			if resolved != "" {
				body["instruction"] = resolved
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
	cmd.Flags().StringVar(&instruction, "instruction", "", "agent instruction")
	cmd.Flags().StringVar(&instructionFile, "instruction-file", "", "read the instruction from a file")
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
			fmt.Printf("%-36s %-16s %-8s %-8s %-12s %-4s %s\n", "ID", "NAME", "MODEL", "THINK", "RUNTIME", "INSTR", "MAX")
			for _, agent := range out.Agents {
				fmt.Printf("%-36s %-16s %-8s %-8s %-12s %-4s %d\n",
					agent.ID, agent.Name, valueOr(agent.Model, "-"), valueOr(agent.ThinkingLevel, "-"),
					shortID(agent.RuntimeID), instructionMark(agent.Instruction), agent.MaxConcurrentTasks)
			}
			return nil
		},
	}
}

func instructionMark(value *string) string {
	if value == nil || *value == "" {
		return "-"
	}
	return "yes"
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

func newAgentDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an agent configuration",
		Long: `Delete an agent configuration.

Only an idle agent can be deleted: the "default" agent is protected (tasks
without an agent_id resolve to it and would recreate it), and an agent that
still has queued / dispatched / running tasks is refused — those tasks could
never be claimed afterwards. Cancel them first. Historical tasks keep their
agent_id.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			if err := client.delete(cmd.Context(), "/api/agents/"+args[0]); err != nil {
				return err
			}
			fmt.Printf("agent %s deleted\n", args[0])
			return nil
		},
	}
}
