package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// Conversation commands: a conversation is a remembered sequence of task
// turns inside one project (every turn resumes the same pi session), so
// `send` simply enqueues the next turn and `show` replays every turn's
// transcript. Delete = archive.

type conversationView struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	// ProjectID is nil for a project-less (workspace-level) conversation.
	ProjectID *string `json:"project_id"`
	AgentID   string  `json:"agent_id"`
	Provider  string  `json:"provider"`
	Title     string  `json:"title"`
	Archived  bool    `json:"archived"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

type conversationTurnMessagesView struct {
	TaskID        string                `json:"task_id"`
	Status        string                `json:"status"`
	Provider      string                `json:"provider"`
	Messages      []messageView         `json:"messages"`
	Prompt        string                `json:"prompt"`
	FailureReason string                `json:"failure_reason"`
	Error         string                `json:"error"`
	ContextFiles  []taskContextFileView `json:"context_files"`
	Cwd           string                `json:"cwd"`
}

func newConversationCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "conversation",
		Short: "Manage agent conversations (multi-turn chats inside a project)",
	}
	cmd.AddCommand(
		newConversationListCmd(),
		newConversationCreateCmd(),
		newConversationShowCmd(),
		newConversationSendCmd(),
		newConversationArchiveCmd(),
		newConversationRestoreCmd(),
		newConversationSessionCmd(),
	)
	return cmd
}

func newConversationRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restore <id>",
		Short: "Restore an archived conversation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var conv conversationView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/conversations/"+args[0]+"/restore", nil, &conv); err != nil {
				return err
			}
			fmt.Printf("conversation %s restored (provider %s)\n", args[0], displayProvider(conv.Provider))
			return nil
		},
	}
}

func newConversationListCmd() *cobra.Command {
	var projectRef string
	var archived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List conversations of the workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			query := "?"
			if archived {
				query += "archived=1&"
			}
			if projectRef != "" {
				project, err := resolveProjectRef(cmd.Context(), client, ws, projectRef)
				if err != nil {
					return err
				}
				query += "project_id=" + project.ID + "&"
			}
			var out struct {
				Conversations []conversationView `json:"conversations"`
			}
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/conversations"+query, &out); err != nil {
				return err
			}
			if len(out.Conversations) == 0 {
				fmt.Println("no conversations")
				return nil
			}
			fmt.Printf("%-36s %-8s %-12s %-36s %s\n", "ID", "PROVIDER", "UPDATED", "PROJECT", "TITLE")
			for _, c := range out.Conversations {
				title := c.Title
				if title == "" {
					title = "(untitled)"
				}
				fmt.Printf("%-36s %-8s %-12s %-36s %s\n",
					c.ID, displayProvider(c.Provider), shortTime(c.UpdatedAt),
					projectColumn(c.ProjectID), truncate(title, 60))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&projectRef, "project", "", "filter by project id, name or root_path")
	cmd.Flags().BoolVar(&archived, "archived", false, "list only archived conversations")
	return cmd
}

func newConversationCreateCmd() *cobra.Command {
	var projectRef string
	var agentName string
	var title string
	cmd := &cobra.Command{
		Use:   "create [title]",
		Short: "Create a conversation in a project, or at the workspace level without --project",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if strings.TrimSpace(title) != "" {
					return errors.New("give the title either as the positional argument or as --title, not both")
				}
				title = args[0]
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			// No --project: a project-less conversation that runs in the
			// workspace directory (the server derives cwd itself).
			body := map[string]any{
				"title": strings.TrimSpace(title),
			}
			var projectName string
			if projectRef != "" {
				project, projectErr := resolveProjectRef(cmd.Context(), client, ws, projectRef)
				if projectErr != nil {
					return projectErr
				}
				body["project_id"] = project.ID
				projectName = project.Name
			}
			if agentName != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, agentName)
				if err != nil {
					return err
				}
				body["agent_id"] = agentID
			}
			var c conversationView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/conversations", body, &c); err != nil {
				return err
			}
			provider := displayProvider(c.Provider)
			if projectRef != "" {
				fmt.Printf("conversation %s created in project %s (agent %s, provider %s)\n",
					c.ID, projectName, c.AgentID, provider)
			} else if c.ProjectID != nil && *c.ProjectID != "" {
				// CLI 没传 --project 但服务端返回了 project_id：agent 绑定了
				// 项目，服务端自动带出（12-08 R3.2）。以服务端返回为准，
				// 提示用户对话其实落在项目里，而不是工作区层。
				fmt.Printf("conversation %s created (project auto-bound from agent) (agent %s, provider %s)\n",
					c.ID, c.AgentID, provider)
			} else {
				fmt.Printf("conversation %s created at workspace level (agent %s, provider %s)\n",
					c.ID, c.AgentID, provider)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&projectRef, "project", "", "project id, name or root_path (omit for a workspace-level conversation that runs in the workspace directory)")
	cmd.Flags().StringVar(&agentName, "agent", "", "agent name or id (default: the project's default agent, else the workspace agent); fixed for every turn")
	cmd.Flags().StringVar(&title, "title", "", "optional title (default: derived from the first message)")
	return cmd
}

// projectColumn renders the PROJECT column: '-' for a project-less
// conversation (its turns run in the workspace directory).
func projectColumn(id *string) string {
	if id == nil {
		return "-"
	}
	return *id
}

func newConversationShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Replay every turn of a conversation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var c conversationView
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/conversations/"+args[0], &c); err != nil {
				return err
			}
			title := c.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Printf("conversation %s  %s  agent %s  provider %s  updated %s\n",
				c.ID, title, c.AgentID, displayProvider(c.Provider), shortTime(c.UpdatedAt))
			var pages [][]conversationTurnMessagesView
			// Tail-first replay: the first call answers with the latest window;
			// keep paging strictly older-wards until truncated=false so long
			// conversations print their full transcript in order (old→new).
			var after string
			for {
				var out struct {
					Tasks     []conversationTurnMessagesView `json:"tasks"`
					Truncated bool                           `json:"truncated"`
					NextAfter string                         `json:"next_after"`
				}
				path := wsBase(ws.ID) + "/conversations/" + args[0] + "/messages"
				if after != "" {
					path += "?after=" + after
				}
				if err := client.get(cmd.Context(), path, &out); err != nil {
					return err
				}
				// Each page answers old→new and pages are fetched new→old, so
				// collecting the pages and printing them in reverse yields the
				// whole transcript in creation order.
				pages = append(pages, out.Tasks)
				if !out.Truncated {
					break
				}
				if out.NextAfter == "" {
					break
				}
				after = out.NextAfter
			}
			for i := len(pages) - 1; i >= 0; i-- {
				for _, turn := range pages[i] {
					fmt.Printf("--- turn %s (%s) ---\n", turn.TaskID, turn.Status)
					fmt.Printf("provider: %s\n", displayProvider(turn.Provider))
					if turn.Provider != "" {
						fmt.Printf("policy: %s\n", taskPolicyDetail(turn.Provider, "api"))
					}
					if turn.FailureReason != "" {
						fmt.Printf("failure_reason: %s\n", turn.FailureReason)
					}
					if turn.Error != "" {
						fmt.Printf("error: %s\n", turn.Error)
					}
					for _, file := range turn.ContextFiles {
						kind := file.Kind
						if kind == "" {
							kind = "file"
						}
						fmt.Printf("attachment: %s (%s, %s)\n", file.Path, humanBytes(file.Size), kind)
					}
					if len(turn.Messages) == 0 && strings.TrimSpace(turn.Prompt) != "" {
						fmt.Printf("prompt: %s\n", turn.Prompt)
					}
					for _, message := range turn.Messages {
						printMessage(message)
					}
				}
			}
			return nil
		},
	}
}

func newConversationSendCmd() *cobra.Command {
	var model string
	var thinking string
	var contextPaths []string
	var imagePaths []string
	cmd := &cobra.Command{
		Use:   "send <id> <message>",
		Short: "Send one message (enqueues the next turn)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			message := strings.TrimSpace(args[1])
			if message == "" {
				return fmt.Errorf("message 不能为空")
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			body := map[string]any{
				"prompt":         message,
				"model":          model,
				"thinking_level": thinking,
			}
			if len(contextPaths) > 0 || len(imagePaths) > 0 {
				base, err := conversationAttachmentBase(cmd.Context(), client, ws.ID, args[0])
				if err != nil {
					return err
				}
				var files []map[string]string
				if len(contextPaths) > 0 {
					read, err := readContextFiles(base, contextPaths)
					if err != nil {
						return err
					}
					files = append(files, read...)
				}
				if len(imagePaths) > 0 {
					images, err := readImageFiles(base, imagePaths)
					if err != nil {
						return err
					}
					files = append(files, images...)
				}
				if len(files) > 0 {
					body["context_files"] = files
				}
			}
			var task taskView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/conversations/"+args[0]+"/messages", body, &task); err != nil {
				return err
			}
			fmt.Printf("turn %s queued (%s, provider %s, policy %s); nontica task logs %s -f\n",
				task.ID, task.Status, displayProvider(task.Provider),
				taskPolicyShort(task.Provider, task.Source), task.ID)
			if waiting := taskWaitingDetail(task); waiting != "" {
				fmt.Printf("waiting: %s\n", waiting)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&model, "model", "", "model override for this turn")
	cmd.Flags().StringVar(&thinking, "thinking", "", "thinking level override for this turn")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "plain file attachment for this turn (repeatable; relative to the project root_path or current directory for a workspace-level conversation)")
	cmd.Flags().StringArrayVar(&imagePaths, "image", nil, "image attachment for this turn (repeatable; sent as kind=image)")
	return cmd
}

func conversationAttachmentBase(ctx context.Context, client *apiClient, workspaceID, conversationID string) (string, error) {
	var conv conversationView
	if err := client.get(ctx, wsBase(workspaceID)+"/conversations/"+conversationID, &conv); err != nil {
		return "", err
	}
	if conv.ProjectID != nil && *conv.ProjectID != "" {
		var project projectView
		if err := client.get(ctx, wsBase(workspaceID)+"/projects/"+*conv.ProjectID, &project); err != nil {
			return "", err
		}
		return project.RootPath, nil
	}
	return os.Getwd()
}

func newConversationArchiveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "archive <id>",
		Short: "Archive a conversation (delete semantics; refused while a turn is active)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if err := client.delete(cmd.Context(), wsBase(ws.ID)+"/conversations/"+args[0]); err != nil {
				return err
			}
			fmt.Printf("conversation %s archived\n", args[0])
			return nil
		},
	}
}
