package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

type issueView struct {
	ID             string                `json:"id"`
	Title          string                `json:"title"`
	Description    string                `json:"description"`
	Status         string                `json:"status"`
	DefaultAgentID *string               `json:"default_agent_id"`
	Cwd            string                `json:"cwd"`
	WorkspaceID    string                `json:"workspace_id"`
	ProjectID      string                `json:"project_id"`
	ContextFiles   []taskContextFileView `json:"context_files"`
	AutoRun        bool                  `json:"auto_run"`
	CreatedAt      string                `json:"created_at"`
	UpdatedAt      string                `json:"updated_at"`
}

// issueRunView is a task as seen from an issue, plus the comment linkage
// added by the issue-as-thread model.
type issueRunView struct {
	taskView
	TriggerCommentID    *string  `json:"trigger_comment_id"`
	CoalescedCommentIDs []string `json:"coalesced_comment_ids"`
}

// issueCreateView is the create-issue response. comments is present only
// when the server echoes the timeline (description written as first comment).
type issueCreateView struct {
	issueView
	Comments []issueCommentView `json:"comments"`
}

type issueDetailView struct {
	issueView
	Runs     []issueRunView     `json:"runs"`
	Comments []issueCommentView `json:"comments"`
}

func newIssueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Manage issues (a topic whose timeline comments drive agent runs)",
	}
	cmd.AddCommand(
		newIssueCreateCmd(),
		newIssueListCmd(),
		newIssueShowCmd(),
		newIssueCommentCmd(),
		newIssueRunCmd(),
		newIssueUpdateCmd(),
		newIssueCloseCmd(),
		newIssueReopenCmd(),
		newIssueSessionCmd(),
	)
	return cmd
}

func newIssueCreateCmd() *cobra.Command {
	var description string
	var descFile string
	var agentName string
	var projectRef string
	var contextPaths []string

	cmd := &cobra.Command{
		Use:   "create <title>",
		Short: "Create an issue (description becomes the first timeline comment and never triggers a run by itself)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			title := strings.TrimSpace(args[0])
			if title == "" {
				return fmt.Errorf("title 不能为空")
			}
			if projectRef == "" {
				return fmt.Errorf("--project is required (id, name or root_path of a project in the workspace)")
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			project, err := resolveProjectRef(cmd.Context(), client, ws, projectRef)
			if err != nil {
				return err
			}
			body := map[string]any{
				"title":       title,
				"description": description,
				"project_id":  project.ID,
			}
			if descFile != "" {
				if description != "" {
					return fmt.Errorf("--description 与 --description-file 不能同时使用")
				}
				content, err := os.ReadFile(descFile)
				if err != nil {
					return fmt.Errorf("read description file: %w", err)
				}
				body["description"] = string(content)
			}
			if agentName != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, agentName)
				if err != nil {
					return err
				}
				body["default_agent_id"] = agentID
			}
			if len(contextPaths) > 0 {
				files, err := readContextFiles(project.RootPath, contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			var issue issueCreateView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/issues", body, &issue); err != nil {
				return err
			}
			fmt.Printf("issue %s created (%s) in project %s\n", issue.ID, issue.Status, project.Name)
			if len(issue.Comments) > 0 {
				fmt.Println("首评已写入时间线")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "issue description (kept on the issue, not sent to the agent)")
	cmd.Flags().StringVar(&descFile, "description-file", "", "read the description from a file")
	cmd.Flags().StringVar(&agentName, "agent", "", "default agent name or id for new runs")
	cmd.Flags().StringVar(&projectRef, "project", "", "project id, name or root_path (required; runs inherit its root_path as cwd)")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "context file inherited by runs, relative to the project's root_path (repeatable)")
	return cmd
}

func newIssueListCmd() *cobra.Command {
	var status string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List issues",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/issues"
			if status != "" {
				path += "?status=" + status
			}
			var out struct {
				Issues []issueView `json:"issues"`
			}
			if err := client.get(cmd.Context(), path, &out); err != nil {
				return err
			}
			if len(out.Issues) == 0 {
				fmt.Println("no issues")
				return nil
			}
			fmt.Printf("%-36s %-12s %-10s %-4s %s\n", "ID", "STATUS", "UPDATED", "AUTO", "TITLE")
			for _, issue := range out.Issues {
				auto := ""
				if issue.AutoRun {
					auto = "AUTO"
				}
				fmt.Printf("%-36s %-12s %-10s %-4s %s\n",
					issue.ID, issue.Status, shortTime(issue.UpdatedAt), auto, truncate(issue.Title, 60))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "filter by status (open|in_progress|in_review|done|cancelled)")
	return cmd
}

func newIssueShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show an issue with its timeline and runs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var detail issueDetailView
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/issues/"+args[0], &detail); err != nil {
				return err
			}
			fmt.Printf("id:       %s\n", detail.ID)
			fmt.Printf("status:   %s\n", detail.Status)
			fmt.Printf("title:    %s\n", detail.Title)
			if detail.AutoRun {
				fmt.Printf("auto_run: true\n")
			}
			if detail.DefaultAgentID != nil {
				fmt.Printf("agent:    %s\n", *detail.DefaultAgentID)
			}
			fmt.Printf("project:  %s\n", detail.ProjectID)
			fmt.Printf("cwd:      %s\n", detail.Cwd)
			if len(detail.ContextFiles) > 0 {
				fmt.Printf("context:  %d file(s)\n", len(detail.ContextFiles))
				for _, f := range detail.ContextFiles {
					fmt.Printf("          %s (%s)\n", f.Path, humanBytes(f.Size))
				}
			}
			fmt.Printf("created:  %s\n", detail.CreatedAt)
			fmt.Printf("updated:  %s\n", detail.UpdatedAt)
			if detail.Description != "" {
				fmt.Printf("description:\n%s\n", detail.Description)
			}
			fmt.Printf("runs (%d):\n", len(detail.Runs))
			for _, run := range detail.Runs {
				line := fmt.Sprintf("  %-36s %-10s %s", run.ID, run.Status, shortTime(run.CreatedAt))
				line += fmt.Sprintf(" provider=%s runtime=%s policy=%s",
					displayProvider(run.Provider), taskRuntimeColumn(run.taskView), taskPolicyShort(run.Provider, run.Source))
				if run.FailureReason != nil {
					line += " " + *run.FailureReason
				}
				if run.TriggerCommentID != nil && *run.TriggerCommentID != "" {
					line += " " + id8(*run.TriggerCommentID)
				}
				if waiting := taskWaitingDetail(run.taskView); waiting != "" {
					line += " wait=" + waiting
				}
				fmt.Println(line)
			}
			if len(detail.Comments) > 0 {
				fmt.Printf("评论（%d）：\n", len(detail.Comments))
				for _, c := range detail.Comments {
					fmt.Println("  " + formatIssueCommentLine(c))
				}
			}
			return nil
		},
	}
}

// newIssueRunCmd keeps the pre-thread `issue run` surface as a hidden alias
// of `issue comment add`: the text becomes a timeline comment with notify on
// (the server queues the run); /issues/{id}/runs no longer exists.
func newIssueRunCmd() *cobra.Command {
	var prompt string
	var promptFile string
	var agentName string
	var model string
	var thinking string
	var contextPaths []string

	cmd := &cobra.Command{
		Use:    "run <issue>",
		Short:  "Start a run under an issue (hidden alias of `issue comment add`)",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "提示：issue run 已改为 issue comment add；本次已按发评论处理。")
			text := prompt
			if promptFile != "" {
				if prompt != "" {
					return fmt.Errorf("--prompt 与 --prompt-file 不能同时使用")
				}
				content, err := os.ReadFile(promptFile)
				if err != nil {
					return fmt.Errorf("read prompt file: %w", err)
				}
				text = string(content)
			}
			if strings.TrimSpace(text) == "" {
				return fmt.Errorf("--prompt 不能为空")
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			payload := map[string]any{"notify": true}
			if agentName != "" {
				var agentID string
				agentID, err = resolveAgentIDIn(cmd.Context(), client, ws.ID, agentName)
				if err != nil {
					return err
				}
				payload["agent_id"] = agentID
			}
			if model != "" {
				payload["model"] = model
			}
			if thinking != "" {
				payload["thinking_level"] = thinking
			}
			if len(contextPaths) > 0 {
				// Relative to the issue's cwd, which is its project's root_path.
				var base string
				base, err = issueCwd(cmd.Context(), client, ws.ID, args[0])
				if err != nil {
					return err
				}
				var files []map[string]string
				files, err = readContextFiles(base, contextPaths)
				if err != nil {
					return err
				}
				payload["context_files"] = files
			}
			comment, err := postIssueComment(cmd.Context(), client, ws.ID, args[0], text, payload)
			if err != nil {
				return err
			}
			fmt.Printf("评论 %s 已发布，已排队 run\n", id8(comment.ID))
			return nil
		},
	}
	cmd.Flags().StringVar(&prompt, "prompt", "", "run prompt (sent as the comment body)")
	cmd.Flags().StringVar(&promptFile, "prompt-file", "", "read the run prompt from a file (sent as the comment body)")
	cmd.Flags().StringVar(&agentName, "agent", "", "agent name or id (default: the issue's default agent)")
	cmd.Flags().StringVar(&model, "model", "", "model override")
	cmd.Flags().StringVar(&thinking, "thinking", "", "thinking level override")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "context file for this run only, relative to the issue's root_path (repeatable)")
	return cmd
}

// issueCwd returns the issue's working directory (= its project's root_path)
// so --context paths can be resolved before the run is created.
func issueCwd(ctx context.Context, client *apiClient, workspaceID, issueID string) (string, error) {
	var issue issueView
	if err := client.get(ctx, wsBase(workspaceID)+"/issues/"+issueID, &issue); err != nil {
		return "", err
	}
	return issue.Cwd, nil
}

func newIssueUpdateCmd() *cobra.Command {
	var title string
	var description string
	var autoRun bool
	var noAutoRun bool

	cmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update an issue (title / description / auto-run flag)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if title == "" && description == "" && !autoRun && !noAutoRun {
				return fmt.Errorf("nothing to update: give --title, --description, --auto-run or --no-auto-run")
			}
			if autoRun && noAutoRun {
				return fmt.Errorf("--auto-run 与 --no-auto-run 不能同时使用")
			}
			body := map[string]any{}
			if title != "" {
				body["title"] = title
			}
			if description != "" {
				body["description"] = description
			}
			if autoRun {
				body["auto_run"] = true
			}
			if noAutoRun {
				body["auto_run"] = false
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var issue issueView
			if err := client.patch(cmd.Context(), wsBase(ws.ID)+"/issues/"+args[0], body, &issue); err != nil {
				return err
			}
			fmt.Printf("issue %s updated (status %s, auto_run %t)\n", issue.ID, issue.Status, issue.AutoRun)
			return nil
		},
	}
	cmd.Flags().StringVar(&title, "title", "", "new issue title")
	cmd.Flags().StringVar(&description, "description", "", "new issue description")
	cmd.Flags().BoolVar(&autoRun, "auto-run", false, "opt the issue into idle auto-run")
	cmd.Flags().BoolVar(&noAutoRun, "no-auto-run", false, "opt the issue out of idle auto-run")
	return cmd
}

func newIssueCloseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "close <id>",
		Short: "Close an issue (in_review → done)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return patchIssueStatus(cmd, args[0], "done")
		},
	}
}

func newIssueReopenCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reopen <id>",
		Short: "Reopen an issue (in_progress|in_review|done|cancelled → open)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return patchIssueStatus(cmd, args[0], "open")
		},
	}
}

func patchIssueStatus(cmd *cobra.Command, issueID, status string) error {
	client := newAPIClient(cmd)
	ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
	if err != nil {
		return err
	}
	var issue issueView
	if err := client.patch(cmd.Context(), wsBase(ws.ID)+"/issues/"+issueID, map[string]any{"status": status}, &issue); err != nil {
		return err
	}
	fmt.Printf("issue %s is now %s\n", issue.ID, issue.Status)
	return nil
}
