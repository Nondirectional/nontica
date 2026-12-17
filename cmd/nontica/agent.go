package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var errNoAgentUpdateFields = errors.New("至少指定一个要修改的字段")

func newAgentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage agent configurations",
	}
	cmd.AddCommand(newAgentCreateCmd(), newAgentListCmd(), newAgentNinoCmd(), newAgentUpdateCmd(), newAgentDeleteCmd())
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

// resolveAgentSkills trims --skill values and drops blanks; the server
// rejects relative paths, so the CLI does not duplicate that rule here.
func resolveAgentSkills(skills []string) []string {
	out := make([]string, 0, len(skills))
	for _, s := range skills {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// agentUpdateFlags carries the raw values of the update flags; which of them
// land in the request body is decided by buildAgentUpdateBody via
// flags.Changed (an unset flag leaves the stored value untouched).
type agentUpdateFlags struct {
	name                        string
	provider                    string
	model                       string
	thinking                    string
	runtimeID                   string
	maxConcurrent               int32
	instruction                 string
	instructionFile             string
	skills                      []string
	followupSuggestions         bool
	followupSuggestionsDisabled bool
	// project 按原样保存在 body 里：--project "" 是真实的解绑值，非空值
	// 由 RunE 在解析出项目 id 后覆盖（buildAgentUpdateBody 保持纯函数，
	// 不做任何解析）。
	project string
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
	if flags.Changed("provider") {
		body["provider"] = f.provider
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
	// --project 的 "" 是真实值（解绑）：只要用户显式传了 flag 就进 body；
	// 非 id 值由 RunE 解析后覆盖。不在这里解析 workspace / 项目，保持本函数
	// 纯函数可测。
	if flags.Changed("project") {
		body["project_id"] = f.project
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
	// --skill replaces the whole list; --skill "" (or no values) clears it.
	if flags.Changed("skill") {
		body["skills"] = resolveAgentSkills(f.skills)
	}
	if f.followupSuggestions && f.followupSuggestionsDisabled {
		return nil, errors.New("--followup-suggestions 与 --followup-suggestions-disabled 不能同时使用")
	}
	if flags.Changed("followup-suggestions") {
		body["followup_suggestions"] = true
	} else if flags.Changed("followup-suggestions-disabled") {
		body["followup_suggestions"] = false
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
			client := newAPIClient(cmd)
			// workspace 先解析：--project 是项目引用（id / 名称 / 路径），
			// 要在正确的 workspace 里解析；两者本无数据依赖，但解析项目
			// 需要 ws，所以提到 body 构造之前。
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			body, err := buildAgentUpdateBody(cmd.Flags(), flags)
			if err != nil {
				return err
			}
			// --project <id|name|root_path>：解析出项目 id 后覆盖 body 里的
			// 原始引用；--project ""（解绑）不解析，保留空串。
			if cmd.Flags().Changed("project") && flags.project != "" {
				project, resolveErr := resolveProjectRef(cmd.Context(), client, ws, flags.project)
				if resolveErr != nil {
					return resolveErr
				}
				body["project_id"] = project.ID
			}
			agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, args[0])
			if err != nil {
				return err
			}
			var agent agentView
			if err := client.patch(cmd.Context(), wsBase(ws.ID)+"/agents/"+agentID, body, &agent); err != nil {
				return err
			}
			fmt.Printf("agent %s updated (%s, provider %s)\n", agent.Name, agent.ID, displayProvider(agent.Provider))
			return nil
		},
	}
	cmd.Flags().StringVar(&flags.name, "name", "", "new display name")
	cmd.Flags().StringVar(&flags.provider, "provider", "", "execution engine when switching Nino: pi or codex")
	cmd.Flags().StringVar(&flags.model, "model", "", "default model")
	cmd.Flags().StringVar(&flags.thinking, "thinking", "", "default thinking level")
	cmd.Flags().StringVar(&flags.runtimeID, "runtime", "", "pin to a runtime id (\"\" unbinds)")
	cmd.Flags().StringVar(&flags.project, "project", "", "bind to a project id, name or root_path (\"\" unbinds)")
	cmd.Flags().Int32Var(&flags.maxConcurrent, "max-concurrent", 0, "max concurrent tasks")
	cmd.Flags().StringVar(&flags.instruction, "instruction", "", "agent instruction (\"\" clears it)")
	cmd.Flags().StringVar(&flags.instructionFile, "instruction-file", "", "read the instruction from a file")
	cmd.Flags().StringArrayVar(&flags.skills, "skill", nil, "extra pi skill path on the runtime (repeatable; replaces the list, absolute paths only)")
	cmd.Flags().BoolVar(&flags.followupSuggestions, "followup-suggestions", false, "generate follow-up question suggestions after each completed chat turn")
	cmd.Flags().BoolVar(&flags.followupSuggestionsDisabled, "followup-suggestions-disabled", false, "do not generate follow-up suggestions")
	return cmd
}

func newAgentCreateCmd() *cobra.Command {
	var provider = "pi"
	var model string
	var thinking string
	var runtimeID string
	var maxConcurrent int
	var instruction string
	var instructionFile string
	var skills []string
	var followupSuggestions bool
	var projectRef string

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
				"provider":       provider,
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
			if len(skills) > 0 {
				body["skills"] = resolveAgentSkills(skills)
			}
			if followupSuggestions {
				body["followup_suggestions"] = true
			}
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			// --project <id|name|root_path>：绑定到指定项目；不带 flag = 不绑定
			// （键不进 body）。项目解析需要 workspace，放在它之后。
			if projectRef != "" {
				project, resolveErr := resolveProjectRef(cmd.Context(), client, ws, projectRef)
				if resolveErr != nil {
					return resolveErr
				}
				body["project_id"] = project.ID
			}
			var agent agentView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/agents", body, &agent); err != nil {
				return err
			}
			// 绑定结果以服务端返回为准（响应的 project_id 反映真实落库值）。
			if agent.ProjectID != nil && *agent.ProjectID != "" {
				fmt.Printf("agent %s created (%s, provider %s) (project %s)\n",
					agent.Name, agent.ID, displayProvider(agent.Provider), *agent.ProjectID)
			} else {
				fmt.Printf("agent %s created (%s, provider %s)\n",
					agent.Name, agent.ID, displayProvider(agent.Provider))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "pi", "execution engine: pi or codex (fixed after creation)")
	cmd.Flags().StringVar(&model, "model", "", "default model")
	cmd.Flags().StringVar(&thinking, "thinking", "", "default thinking level")
	cmd.Flags().StringVar(&runtimeID, "runtime", "", "pin to a runtime id")
	cmd.Flags().IntVar(&maxConcurrent, "max-concurrent", 0, "max concurrent tasks (default 1)")
	cmd.Flags().StringVar(&instruction, "instruction", "", "agent instruction")
	cmd.Flags().StringVar(&instructionFile, "instruction-file", "", "read the instruction from a file")
	cmd.Flags().StringArrayVar(&skills, "skill", nil, "extra pi skill path on the runtime (repeatable; absolute paths only)")
	cmd.Flags().BoolVar(&followupSuggestions, "followup-suggestions", false, "generate follow-up question suggestions after each completed chat turn (off by default)")
	cmd.Flags().StringVar(&projectRef, "project", "", "bind to a project id, name or root_path (omit for a workspace-level agent)")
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
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/agents", &out); err != nil {
				return err
			}
			if len(out.Agents) == 0 {
				fmt.Println("no agents")
				return nil
			}
			// 项目名建一次 id → name Map：绑定项目的 agent 显示项目名，
			// 请求失败不致命（该列退化为短 id）。
			projectNames := map[string]string{}
			if projects, err := listProjects(cmd.Context(), client, ws.ID); err == nil {
				for _, p := range projects {
					projectNames[p.ID] = p.Name
				}
			}
			fmt.Printf("%-36s %-16s %-8s %-16s %-5s %-8s %-8s %-12s %-4s %-3s %-9s %s\n",
				"ID", "NAME", "PROVIDER", "PROJECT", "KEY", "MODEL", "THINK", "RUNTIME", "INSTR", "SK", "FOLLOWUP", "MAX")
			for _, agent := range out.Agents {
				// KEY is the identity of a server-owned agent; "-" for user agents.
				// PROJECT：绑定项目的显示项目名（查不到时用短 id），未绑定 "-"。
				project := "-"
				if agent.ProjectID != nil && *agent.ProjectID != "" {
					if name, ok := projectNames[*agent.ProjectID]; ok && name != "" {
						project = name
					} else {
						project = shortID(agent.ProjectID)
					}
				}
				fmt.Printf("%-36s %-16s %-8s %-16s %-5s %-8s %-8s %-12s %-4s %-3d %-4s %d\n",
					agent.ID, agent.Name, displayProvider(agent.Provider), project,
					valueOr(&agent.SystemKey, "-"), valueOr(agent.Model, "-"), valueOr(agent.ThinkingLevel, "-"),
					shortID(agent.RuntimeID), instructionMark(agent.Instruction), len(agent.Skills), followupMark(agent), agent.MaxConcurrentTasks)
			}
			return nil
		},
	}
}

// followupMark renders the FOLLOWUP column: "on" when the agent generates
// follow-up question suggestions after each completed chat turn, "-"
func followupMark(agent agentView) string {
	if agent.FollowupSuggestions {
		return "on"
	}
	return "-"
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

func newAgentNinoCmd() *cobra.Command {
	var flags agentUpdateFlags

	cmd := &cobra.Command{
		Use:   "nino",
		Short: "Show or configure the workspace's Nino agent",
		Long: `Fetch (bootstrap if needed) and optionally configure this workspace's Nino.

Switching --provider restores the target engine's saved model, thinking level
and runtime binding. Existing conversations, Issue sessions, queued tasks and
retries keep their original engine; only later sessions use the new defaults.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := buildAgentUpdateBody(cmd.Flags(), flags)
			if err != nil && !errors.Is(err, errNoAgentUpdateFields) {
				return err
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var agent agentView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/agents/nino", map[string]any{}, &agent); err != nil {
				return err
			}
			if len(body) > 0 {
				// Cleared optional fields are omitted from PATCH responses.
				// Decode into a fresh value so bootstrap state cannot leak into
				// the displayed model, thinking level, or runtime binding.
				var updated agentView
				if err := client.patch(cmd.Context(), wsBase(ws.ID)+"/agents/"+agent.ID, body, &updated); err != nil {
					return err
				}
				agent = updated
			}
			fmt.Printf("%s (%s)\n", agent.Name, agent.ID)
			printAgentDetails(agent)
			if _, providerChanged := body["provider"]; providerChanged {
				fmt.Println("提示: 切换 Nino 只影响后续新对话、新 Issue 会话和新独立任务；已有会话保留原引擎。")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&flags.provider, "provider", "", "execution engine: pi or codex")
	cmd.Flags().StringVar(&flags.model, "model", "", "default model (\"\" clears it)")
	cmd.Flags().StringVar(&flags.thinking, "thinking", "", "default thinking level (\"\" clears it)")
	cmd.Flags().StringVar(&flags.runtimeID, "runtime", "", "pin to a runtime id (\"\" unbinds)")
	cmd.Flags().Int32Var(&flags.maxConcurrent, "max-concurrent", 0, "max concurrent tasks")
	cmd.Flags().StringVar(&flags.instruction, "instruction", "", "agent instruction (\"\" clears it)")
	cmd.Flags().StringVar(&flags.instructionFile, "instruction-file", "", "read the instruction from a file")
	cmd.Flags().StringArrayVar(&flags.skills, "skill", nil, "extra skill path on the runtime (repeatable; replaces the list)")
	cmd.Flags().BoolVar(&flags.followupSuggestions, "followup-suggestions", false, "generate follow-up suggestions after completed chat turns")
	cmd.Flags().BoolVar(&flags.followupSuggestionsDisabled, "followup-suggestions-disabled", false, "disable follow-up suggestions")
	return cmd
}

func printAgentDetails(agent agentView) {
	fmt.Printf("provider:       %s\n", displayProvider(agent.Provider))
	fmt.Printf("model:          %s\n", valueOr(agent.Model, "-"))
	fmt.Printf("thinking:       %s\n", valueOr(agent.ThinkingLevel, "-"))
	fmt.Printf("runtime:        %s\n", shortID(agent.RuntimeID))
	fmt.Printf("max_concurrent: %d\n", agent.MaxConcurrentTasks)
	fmt.Printf("instruction:    %s\n", instructionMark(agent.Instruction))
	fmt.Printf("skills:         %d\n", len(agent.Skills))
	fmt.Printf("followup:       %s\n", followupMark(agent))
	fmt.Printf("permissions:    %s\n", runtimePolicyDetail(agent.Provider))
}

func newAgentDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an agent configuration",
		Long: `Delete an agent configuration.

Only an idle agent can be deleted: the workspace agent (KEY "nino" in
"agent list") is protected — tasks without an agent_id resolve to it and
would recreate it — and an agent that still has queued / dispatched /
running tasks is refused, because those tasks could never be claimed
afterwards. Cancel them first. Historical tasks keep their agent_id.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if err := client.delete(cmd.Context(), wsBase(ws.ID)+"/agents/"+args[0]); err != nil {
				return err
			}
			fmt.Printf("agent %s deleted\n", args[0])
			return nil
		},
	}
}
