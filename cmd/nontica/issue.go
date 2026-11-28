package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	ContextFiles   []taskContextFileView `json:"context_files"`
	CreatedAt      string                `json:"created_at"`
	UpdatedAt      string                `json:"updated_at"`
}

type issueDetailView struct {
	issueView
	Runs []taskView `json:"runs"`
}

func newIssueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Manage issues (a request with one or more agent runs)",
	}
	cmd.AddCommand(
		newIssueCreateCmd(),
		newIssueListCmd(),
		newIssueShowCmd(),
		newIssueRunCmd(),
		newIssueCloseCmd(),
		newIssueReopenCmd(),
	)
	return cmd
}

func newIssueCreateCmd() *cobra.Command {
	var description string
	var descFile string
	var agentName string
	var cwd string
	var contextPaths []string

	cmd := &cobra.Command{
		Use:   "create <title>",
		Short: "Create an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			title := strings.TrimSpace(args[0])
			if title == "" {
				return fmt.Errorf("title 不能为空")
			}
			body := map[string]any{
				"title":       title,
				"description": description,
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
			if cwd == "" {
				wd, err := os.Getwd()
				if err != nil {
					return fmt.Errorf("resolve working directory: %w", err)
				}
				cwd = wd
			}
			abs, err := resolveCwd(cwd)
			if err != nil {
				return err
			}
			body["cwd"] = abs
			if agentName != "" {
				client := newAPIClient(cmd)
				agentID, err := resolveAgentID(cmd.Context(), client, agentName)
				if err != nil {
					return err
				}
				body["default_agent_id"] = agentID
			}
			if len(contextPaths) > 0 {
				files, err := readContextFiles(abs, contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			var issue issueView
			if err := newAPIClient(cmd).post(cmd.Context(), "/api/issues", body, &issue); err != nil {
				return err
			}
			fmt.Printf("issue %s created (%s)\n", issue.ID, issue.Status)
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "issue description (kept on the issue, not sent to the agent)")
	cmd.Flags().StringVar(&descFile, "description-file", "", "read the description from a file")
	cmd.Flags().StringVar(&agentName, "agent", "", "default agent name or id for new runs")
	cmd.Flags().StringVar(&cwd, "cwd", "", "working directory inherited by runs (default: current directory)")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "context file inherited by runs, relative to --cwd (repeatable)")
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
			path := "/api/issues"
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
			fmt.Printf("%-36s %-12s %-10s %s\n", "ID", "STATUS", "UPDATED", "TITLE")
			for _, issue := range out.Issues {
				fmt.Printf("%-36s %-12s %-10s %s\n",
					issue.ID, issue.Status, shortTime(issue.UpdatedAt), truncate(issue.Title, 60))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "filter by status (open|in_progress|in_review|done)")
	return cmd
}

func newIssueShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show an issue with its runs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var detail issueDetailView
			if err := newAPIClient(cmd).get(cmd.Context(), "/api/issues/"+args[0], &detail); err != nil {
				return err
			}
			fmt.Printf("id:       %s\n", detail.ID)
			fmt.Printf("status:   %s\n", detail.Status)
			fmt.Printf("title:    %s\n", detail.Title)
			if detail.DefaultAgentID != nil {
				fmt.Printf("agent:    %s\n", *detail.DefaultAgentID)
			}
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
				if run.FailureReason != nil {
					line += " " + *run.FailureReason
				}
				fmt.Println(line)
			}
			return nil
		},
	}
}

func newIssueRunCmd() *cobra.Command {
	var prompt string
	var promptFile string
	var agentName string
	var model string
	var thinking string
	var contextPaths []string
	var cwd string

	cmd := &cobra.Command{
		Use:   "run <issue>",
		Short: "Start a run under an issue",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			body := map[string]any{"prompt": text}
			client := newAPIClient(cmd)
			if agentName != "" {
				agentID, err := resolveAgentID(cmd.Context(), client, agentName)
				if err != nil {
					return err
				}
				body["agent_id"] = agentID
			}
			if model != "" {
				body["model"] = model
			}
			if thinking != "" {
				body["thinking_level"] = thinking
			}
			if cwd != "" {
				abs, err := resolveCwd(cwd)
				if err != nil {
					return err
				}
				body["cwd"] = abs
			}
			if len(contextPaths) > 0 {
				base := cwd
				if base == "" {
					resolved, err := issueCwd(cmd.Context(), client, args[0])
					if err != nil {
						return err
					}
					base = resolved
				}
				files, err := readContextFiles(base, contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			var task taskView
			if err := client.post(cmd.Context(), "/api/issues/"+args[0]+"/runs", body, &task); err != nil {
				return err
			}
			fmt.Printf("task %s queued under issue %s\n", task.ID, args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&prompt, "prompt", "", "run prompt")
	cmd.Flags().StringVar(&promptFile, "prompt-file", "", "read the run prompt from a file")
	cmd.Flags().StringVar(&agentName, "agent", "", "agent name or id (default: the issue's default agent)")
	cmd.Flags().StringVar(&model, "model", "", "model override")
	cmd.Flags().StringVar(&thinking, "thinking", "", "thinking level override")
	cmd.Flags().StringVar(&cwd, "cwd", "", "working directory override")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "context file for this run only, relative to the issue cwd (repeatable)")
	return cmd
}

// issueCwd returns the issue's working directory so --context paths can be
// resolved before the run is created.
func issueCwd(ctx context.Context, client *apiClient, issueID string) (string, error) {
	var issue issueView
	if err := client.get(ctx, "/api/issues/"+issueID, &issue); err != nil {
		return "", err
	}
	return issue.Cwd, nil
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
		Short: "Reopen an issue (in_review|done → open)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return patchIssueStatus(cmd, args[0], "open")
		},
	}
}

func patchIssueStatus(cmd *cobra.Command, issueID, status string) error {
	var issue issueView
	if err := newAPIClient(cmd).patch(cmd.Context(), "/api/issues/"+issueID, map[string]any{"status": status}, &issue); err != nil {
		return err
	}
	fmt.Printf("issue %s is now %s\n", issue.ID, issue.Status)
	return nil
}

// resolveCwd makes --cwd absolute; the server also validates it, but the CLI
// needs the absolute form to resolve --context paths.
func resolveCwd(cwd string) (string, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("--cwd %s: %w", cwd, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("--cwd %s is not a directory", cwd)
	}
	return abs, nil
}
