package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

type executionSessionView struct {
	Provider       string  `json:"provider"`
	AgentID        string  `json:"agent_id"`
	Generation     int64   `json:"generation"`
	RuntimeID      *string `json:"runtime_id"`
	BoundRuntimeID *string `json:"bound_runtime_id"`
	Model          *string `json:"model"`
	ThinkingLevel  *string `json:"thinking_level"`
	State          string  `json:"state"`
	BlockedReason  string  `json:"blocked_reason"`
}

func newConversationSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Inspect or explicitly restart a conversation execution session",
	}
	cmd.AddCommand(
		newConversationSessionShowCmd(),
		newConversationSessionRestartCmd(),
	)
	return cmd
}

func newConversationSessionShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "show <conversation-id>",
		Aliases: []string{"get"},
		Short:   "Show a conversation's effective engine, runtime binding and blocked reason",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/conversations/" + args[0] + "/session"
			session, err := getExecutionSession(cmd.Context(), client, path)
			if err != nil {
				return err
			}
			printExecutionSession(session)
			return nil
		},
	}
}

func newConversationSessionRestartCmd() *cobra.Command {
	var generation int64
	cmd := &cobra.Command{
		Use:     "restart <conversation-id>",
		Aliases: []string{"reopen"},
		Short:   "Explicitly restart a Codex conversation session while preserving old messages",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/conversations/" + args[0] + "/session"
			updated, err := restartExecutionSession(
				cmd.Context(), client, path, generation, cmd.Flags().Changed("generation"),
			)
			if err != nil {
				return err
			}
			fmt.Printf("conversation %s session restarted\n", args[0])
			printExecutionSession(updated)
			return nil
		},
	}
	cmd.Flags().Int64Var(&generation, "generation", 0, "expected current generation (default: read current session first)")
	return cmd
}

func newIssueSessionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "session",
		Short: "Inspect or explicitly restart an Issue × Agent execution session",
	}
	cmd.AddCommand(
		newIssueSessionShowCmd(),
		newIssueSessionRestartCmd(),
	)
	return cmd
}

func newIssueSessionShowCmd() *cobra.Command {
	var agentRef string
	cmd := &cobra.Command{
		Use:     "show <issue-id>",
		Aliases: []string{"get"},
		Short:   "Show an Issue × Agent session's engine, runtime binding and blocked reason",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			agentID, err := resolveSessionAgent(cmd.Context(), client, ws.ID, args[0], agentRef)
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/issues/" + args[0] + "/sessions/" + agentID
			session, err := getExecutionSession(cmd.Context(), client, path)
			if err != nil {
				return err
			}
			printExecutionSession(session)
			return nil
		},
	}
	cmd.Flags().StringVar(&agentRef, "agent", "", "agent name or id (default: issue default, project default, else Nino)")
	return cmd
}

func newIssueSessionRestartCmd() *cobra.Command {
	var agentRef string
	var generation int64
	cmd := &cobra.Command{
		Use:     "restart <issue-id>",
		Aliases: []string{"reopen"},
		Short:   "Explicitly restart a Codex Issue × Agent session while preserving old messages",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			agentID, err := resolveSessionAgent(cmd.Context(), client, ws.ID, args[0], agentRef)
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/issues/" + args[0] + "/sessions/" + agentID
			updated, err := restartExecutionSession(
				cmd.Context(), client, path, generation, cmd.Flags().Changed("generation"),
			)
			if err != nil {
				return err
			}
			fmt.Printf("issue %s agent %s session restarted\n", args[0], agentID)
			printExecutionSession(updated)
			return nil
		},
	}
	cmd.Flags().StringVar(&agentRef, "agent", "", "agent name or id (default: issue default, project default, else Nino)")
	cmd.Flags().Int64Var(&generation, "generation", 0, "expected current generation (default: read current session first)")
	return cmd
}

func resolveSessionAgent(ctx context.Context, client *apiClient, workspaceID, issueID, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref != "" {
		return resolveAgentIDIn(ctx, client, workspaceID, ref)
	}
	var issue issueView
	if err := client.get(ctx, wsBase(workspaceID)+"/issues/"+issueID, &issue); err != nil {
		return "", err
	}
	if issue.DefaultAgentID != nil && *issue.DefaultAgentID != "" {
		return *issue.DefaultAgentID, nil
	}
	if issue.ProjectID != "" {
		var project projectView
		if err := client.get(ctx, wsBase(workspaceID)+"/projects/"+issue.ProjectID, &project); err != nil {
			return "", err
		}
		if project.DefaultAgentID != nil && *project.DefaultAgentID != "" {
			return *project.DefaultAgentID, nil
		}
	}
	var agents struct {
		Agents []agentView `json:"agents"`
	}
	if err := client.get(ctx, wsBase(workspaceID)+"/agents", &agents); err != nil {
		return "", err
	}
	for _, agent := range agents.Agents {
		if agent.SystemKey == "nino" {
			return agent.ID, nil
		}
	}
	return "", errors.New("无法确定 issue 的默认 agent，请用 --agent 指定")
}

func getExecutionSession(ctx context.Context, client *apiClient, path string) (executionSessionView, error) {
	var session executionSessionView
	err := client.get(ctx, path, &session)
	return session, err
}

func restartExecutionSession(
	ctx context.Context,
	client *apiClient,
	path string,
	generation int64,
	explicitGeneration bool,
) (executionSessionView, error) {
	if !explicitGeneration {
		current, err := getExecutionSession(ctx, client, path)
		if err != nil {
			return executionSessionView{}, err
		}
		generation = current.Generation
	}
	var updated executionSessionView
	err := client.post(ctx, path+"/restart", map[string]any{"generation": generation}, &updated)
	return updated, err
}

func printExecutionSession(session executionSessionView) {
	fmt.Printf("provider:       %s\n", displayProvider(session.Provider))
	fmt.Printf("agent:          %s\n", valueOrText(session.AgentID, "-"))
	fmt.Printf("generation:     %d\n", session.Generation)
	fmt.Printf("state:          %s\n", valueOrText(session.State, "-"))
	fmt.Printf("runtime:        %s\n", valueOr(session.RuntimeID, "-"))
	fmt.Printf("bound_runtime:  %s\n", valueOr(session.BoundRuntimeID, "-"))
	fmt.Printf("model:          %s\n", valueOr(session.Model, "-"))
	fmt.Printf("thinking_level: %s\n", valueOr(session.ThinkingLevel, "-"))
	if session.BlockedReason != "" {
		fmt.Printf("blocked_reason: %s\n", formatBlockedReason(session.BlockedReason))
	}
	fmt.Printf("permissions:    %s\n", runtimePolicyDetail(session.Provider))
	if session.State == "lost" || session.BlockedReason == "session_unrecoverable" {
		fmt.Println("提示: 历史不可自动恢复；确认没有活跃任务后可执行 session restart 显式重开，旧消息会保留。")
	}
}

func valueOrText(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
