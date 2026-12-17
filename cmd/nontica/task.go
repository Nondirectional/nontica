package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type taskView struct {
	ID                string                `json:"id"`
	AgentID           string                `json:"agent_id"`
	Provider          string                `json:"provider"`
	TargetRuntimeID   *string               `json:"target_runtime_id"`
	RuntimeID         *string               `json:"runtime_id"`
	SessionGeneration int64                 `json:"session_generation"`
	Source            string                `json:"source"`
	Status            string                `json:"status"`
	Priority          int32                 `json:"priority"`
	Prompt            string                `json:"prompt"`
	Cwd               string                `json:"cwd"`
	WorkspaceID       string                `json:"workspace_id"`
	ProjectID         *string               `json:"project_id"` // nil = turn of a project-less conversation
	Model             *string               `json:"model"`
	ThinkingLevel     *string               `json:"thinking_level"`
	SessionID         *string               `json:"session_id"`
	WorkDir           *string               `json:"work_dir"`
	FailureReason     *string               `json:"failure_reason"`
	Error             *string               `json:"error"`
	ContextFiles      []taskContextFileView `json:"context_files"`
	Result            json.RawMessage       `json:"result"`
	IssueID           *string               `json:"issue_id"`
	ConversationID    *string               `json:"conversation_id"`
	CreatedAt         string                `json:"created_at"`
	StartedAt         *string               `json:"started_at"`
	CompletedAt       *string               `json:"completed_at"`
	CancelRequestedAt *string               `json:"cancel_requested_at"`
}

type taskContextFileView struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	Kind string `json:"kind,omitempty"`
}

type messageView struct {
	Seq       int32   `json:"seq"`
	Type      string  `json:"type"`
	Tool      *string `json:"tool"`
	CallID    *string `json:"call_id"`
	Content   *string `json:"content"`
	Output    *string `json:"output"`
	CreatedAt string  `json:"created_at"`
}

func newTaskCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "task",
		Short: "Manage runs (one pi execution each; the API path is /tasks)",
	}
	cmd.AddCommand(
		newTaskCreateCmd(),
		newTaskListCmd(),
		newTaskGetCmd(),
		newTaskLogsCmd(),
		newTaskCancelCmd(),
		newTaskSteerCmd(),
		newTaskArchiveCmd(),
		newTaskRestoreCmd(),
	)
	return cmd
}

func newTaskArchiveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "archive <id>",
		Short: "Archive a finished run (delete semantics; refused while not terminal)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if err := client.delete(cmd.Context(), wsBase(ws.ID)+"/tasks/"+args[0]); err != nil {
				return err
			}
			fmt.Printf("任务 %s 已归档\n", args[0])
			return nil
		},
	}
}

func newTaskRestoreCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "restore <id>",
		Short: "Restore an archived run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var task taskView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/tasks/"+args[0]+"/restore", nil, &task); err != nil {
				return err
			}
			fmt.Printf("任务 %s 已恢复\n", args[0])
			return nil
		},
	}
}

func newTaskCreateCmd() *cobra.Command {
	var projectRef string
	var agentName string
	var model string
	var thinking string
	var priority int32
	var contextPaths []string
	var imagePaths []string

	cmd := &cobra.Command{
		Use:   "create <prompt>",
		Short: "Enqueue a run in a project (creates the run directly, without a timeline comment)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if projectRef == "" {
				return errors.New("--project is required (id, name or root_path of a project in the workspace)")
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
				"prompt":         args[0],
				"project_id":     project.ID,
				"source":         "cli",
				"priority":       priority,
				"model":          model,
				"thinking_level": thinking,
			}
			if agentName != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, agentName)
				if err != nil {
					return err
				}
				body["agent_id"] = agentID
			}
			if len(contextPaths) > 0 {
				// Context files are relative to the project's root_path (= cwd).
				files, err := readContextFiles(project.RootPath, contextPaths)
				if err != nil {
					return err
				}
				body["context_files"] = files
			}
			if len(imagePaths) > 0 {
				images, err := readImageFiles(project.RootPath, imagePaths)
				if err != nil {
					return err
				}
				files, _ := body["context_files"].([]map[string]string)
				body["context_files"] = append(files, images...)
			}
			var task taskView
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/tasks", body, &task); err != nil {
				return err
			}
			fmt.Printf("task %s created (%s, provider %s, policy %s) in project %s\n",
				task.ID, task.Status, displayProvider(task.Provider),
				taskPolicyShort(task.Provider, task.Source), project.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&projectRef, "project", "", "project id, name or root_path (required; the task runs in its root_path)")
	cmd.Flags().StringVar(&agentName, "agent", "", "agent name or id (default: the project's default agent, else the workspace agent)")
	cmd.Flags().StringVar(&model, "model", "", "model override")
	cmd.Flags().StringVar(&thinking, "thinking", "", "thinking level override")
	cmd.Flags().Int32Var(&priority, "priority", 0, "task priority")
	cmd.Flags().StringArrayVar(&contextPaths, "context", nil, "plain file attached to the task, relative to the project's root_path (repeatable; written to <root_path>/.nontica/context/<task-id>/)")
	cmd.Flags().StringArrayVar(&imagePaths, "image", nil, "image attachment for a vision-capable model, relative to the project's root_path (repeatable; sent as kind=image)")
	return cmd
}

// humanBytes renders a byte count for the CLI's task get output.
func humanBytes(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}

// readContextFiles loads each --context path (resolved against cwd) and
// returns the wire shape for context_files. Paths are sent relative to cwd so
// the daemon can place them under <cwd>/.nontica/context/<task-id>/ with the
// same layout; a path outside cwd is sent with its base name only. Failures are
// reported before any request is made so a bad path never creates a task.
//
// --context files are plain files the agent reads. --image entries add
// kind=image so the server validates them as multimodal input.
func readContextFiles(cwd string, paths []string) ([]map[string]string, error) {
	return readFilesWithKind(cwd, paths, "")
}

func readImageFiles(cwd string, paths []string) ([]map[string]string, error) {
	return readFilesWithKind(cwd, paths, "image")
}

func readFilesWithKind(cwd string, paths []string, kind string) ([]map[string]string, error) {
	flagName := "--context"
	if kind == "image" {
		flagName = "--image"
	}
	files := make([]map[string]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			return nil, fmt.Errorf("%s path is empty", flagName)
		}
		abs := p
		if !filepath.IsAbs(p) {
			abs = filepath.Join(cwd, p)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", flagName, p, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%s %s is a directory", flagName, p)
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", flagName, p, err)
		}
		relPath, err := filepath.Rel(cwd, abs)
		if err != nil || strings.HasPrefix(relPath, "..") {
			relPath = filepath.Base(abs)
		}
		files = append(files, map[string]string{
			"path":           filepath.ToSlash(filepath.Clean(relPath)),
			"content_base64": base64.StdEncoding.EncodeToString(raw),
		})
		if kind != "" {
			files[len(files)-1]["kind"] = kind
		}
	}
	return files, nil
}

func newTaskListCmd() *cobra.Command {
	var status string
	var agentName string
	var issueID string
	var projectRef string
	var all bool
	var archived bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List runs (conversation turns hidden unless --all)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			query := "?"
			if status != "" {
				query += "status=" + status + "&"
			}
			if agentName != "" {
				agentID, err := resolveAgentIDIn(cmd.Context(), client, ws.ID, agentName)
				if err != nil {
					return err
				}
				query += "agent_id=" + agentID + "&"
			}
			if issueID != "" {
				query += "issue_id=" + issueID + "&"
			}
			if projectRef != "" {
				project, err := resolveProjectRef(cmd.Context(), client, ws, projectRef)
				if err != nil {
					return err
				}
				query += "project_id=" + project.ID + "&"
			}
			if all {
				query += "include_conversations=1&"
			}
			if archived {
				query += "archived=1&"
			}
			var out struct {
				Tasks []taskView `json:"tasks"`
			}
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/tasks"+query, &out); err != nil {
				return err
			}
			if len(out.Tasks) == 0 {
				fmt.Println("no tasks")
				return nil
			}
			fmt.Printf("%-36s %-10s %-8s %-8s %-14s %-14s %-12s %-36s %s\n",
				"ID", "STATUS", "PRIORITY", "ENGINE", "RUNTIME", "POLICY", "CREATED", "ISSUE", "PROMPT")
			for _, task := range out.Tasks {
				issue := "-"
				if task.IssueID != nil {
					issue = *task.IssueID
				}
				if task.ConversationID != nil {
					issue = "conv:" + *task.ConversationID
				}
				fmt.Printf("%-36s %-10s %-8d %-8s %-14s %-14s %-12s %-36s %s\n",
					task.ID, task.Status, task.Priority, displayProvider(task.Provider), taskRuntimeColumn(task),
					taskPolicyShort(task.Provider, task.Source), shortTime(task.CreatedAt), issue, truncate(task.Prompt, 60))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "filter by status")
	cmd.Flags().StringVar(&agentName, "agent", "", "filter by agent name or id")
	cmd.Flags().StringVar(&issueID, "issue", "", "filter by issue id")
	cmd.Flags().StringVar(&projectRef, "project", "", "filter by project id, name or root_path")
	cmd.Flags().BoolVar(&all, "all", false, "also list conversation turns")
	cmd.Flags().BoolVar(&archived, "archived", false, "list only archived tasks")
	return cmd
}

func newTaskGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <id>",
		Short: "Show one run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			var task taskView
			if err := client.get(cmd.Context(), wsBase(ws.ID)+"/tasks/"+args[0], &task); err != nil {
				return err
			}
			fmt.Printf("id:       %s\n", task.ID)
			fmt.Printf("status:   %s\n", task.Status)
			fmt.Printf("agent:    %s\n", task.AgentID)
			fmt.Printf("provider: %s\n", displayProvider(task.Provider))
			fmt.Printf("source:   %s\n", valueOr(&task.Source, "-"))
			fmt.Printf("project:  %s\n", projectColumn(task.ProjectID))
			fmt.Printf("cwd:      %s\n", task.Cwd)
			fmt.Printf("priority: %d\n", task.Priority)
			if task.TargetRuntimeID != nil {
				fmt.Printf("target_runtime: %s\n", *task.TargetRuntimeID)
			}
			if task.RuntimeID != nil {
				fmt.Printf("runtime:  %s\n", *task.RuntimeID)
			}
			if task.SessionGeneration > 0 {
				fmt.Printf("session_generation: %d\n", task.SessionGeneration)
			}
			fmt.Printf("policy:   %s\n", taskPolicyDetail(task.Provider, task.Source))
			if waiting := taskWaitingDetail(task); waiting != "" {
				fmt.Printf("waiting:  %s\n", waiting)
			}
			if task.CancelRequestedAt != nil {
				fmt.Printf("cancel_requested: %s\n", *task.CancelRequestedAt)
			}
			if task.IssueID != nil {
				fmt.Printf("issue:    %s\n", *task.IssueID)
			}
			if task.WorkDir != nil {
				fmt.Printf("workdir:  %s\n", *task.WorkDir)
			}
			if task.FailureReason != nil {
				fmt.Printf("reason:   %s\n", *task.FailureReason)
			}
			if task.Error != nil {
				fmt.Printf("error:    %s\n", *task.Error)
			}
			if len(task.ContextFiles) > 0 {
				fmt.Printf("context:  %d file(s)\n", len(task.ContextFiles))
				for _, f := range task.ContextFiles {
					if f.Kind != "" {
						fmt.Printf("          %s (%s, %s)\n", f.Path, humanBytes(f.Size), f.Kind)
					} else {
						fmt.Printf("          %s (%s)\n", f.Path, humanBytes(f.Size))
					}
				}
			}
			fmt.Printf("created:  %s\n", task.CreatedAt)
			if task.CompletedAt != nil {
				fmt.Printf("finished: %s\n", *task.CompletedAt)
			}
			fmt.Printf("prompt:   %s\n", task.Prompt)
			if len(task.Result) > 0 && string(task.Result) != "null" {
				var pretty any
				if json.Unmarshal(task.Result, &pretty) == nil {
					if encoded, err := json.MarshalIndent(pretty, "", "  "); err == nil {
						fmt.Printf("result:\n%s\n", encoded)
					}
				}
			}
			return nil
		},
	}
}

func newTaskLogsCmd() *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs <id>",
		Short: "Print the run transcript",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			taskID := args[0]
			var afterSeq int32

			printBatch := func() error {
				path := fmt.Sprintf("%s/tasks/%s/messages?after_seq=%d", wsBase(ws.ID), taskID, afterSeq)
				var out struct {
					Messages []messageView `json:"messages"`
				}
				if err := client.get(cmd.Context(), path, &out); err != nil {
					return err
				}
				for _, message := range out.Messages {
					printMessage(message)
					if message.Seq > afterSeq {
						afterSeq = message.Seq
					}
				}
				return nil
			}

			if err := printBatch(); err != nil {
				return err
			}
			if !follow {
				return nil
			}

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-cmd.Context().Done():
					return nil
				case <-ticker.C:
					if err := printBatch(); err != nil {
						_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "poll failed:", err)
					}
				}
			}
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "poll for new messages")
	return cmd
}

func printMessage(message messageView) {
	header := fmt.Sprintf("[%d] %s", message.Seq, message.Type)
	if message.Tool != nil && *message.Tool != "" {
		header += " " + *message.Tool
	}
	text := ""
	if message.Content != nil {
		text = *message.Content
	}
	if text == "" && message.Output != nil {
		text = *message.Output
	}
	if text == "" {
		fmt.Println(header)
		return
	}
	fmt.Println(header)
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		fmt.Println("  " + line)
	}
}

func newTaskCancelCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <id>",
		Short: "Cancel a queued or running run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			var task taskView
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/tasks/"+args[0]+"/cancel", nil, &task); err != nil {
				return err
			}
			fmt.Printf("task %s: %s (provider %s, policy %s)\n",
				task.ID, task.Status, displayProvider(task.Provider),
				taskPolicyShort(task.Provider, task.Source))
			if waiting := taskWaitingDetail(task); waiting != "" {
				fmt.Printf("waiting: %s\n", waiting)
			}
			return nil
		},
	}
}

func newTaskSteerCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "steer <id> <message>",
		Short: "Send a steering message to a running run",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			var supplement struct {
				ID     string `json:"id"`
				Status string `json:"status"`
			}
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			body := map[string]string{"message": args[1]}
			if err := client.post(cmd.Context(), wsBase(ws.ID)+"/tasks/"+args[0]+"/steer", body, &supplement); err != nil {
				return err
			}
			fmt.Printf("steering message %s queued (%s)\n", supplement.ID, supplement.Status)
			return nil
		},
	}
}

type agentView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SystemKey is set only for server-owned agents (the workspace agent is
	// "nino"); empty for user agents.
	SystemKey           string   `json:"system_key"`
	Provider            string   `json:"provider"`
	Model               *string  `json:"model"`
	ThinkingLevel       *string  `json:"thinking_level"`
	RuntimeID           *string  `json:"runtime_id"`
	MaxConcurrentTasks  int32    `json:"max_concurrent_tasks"`
	Instruction         *string  `json:"instruction"`
	Skills              []string `json:"skills"`
	FollowupSuggestions bool     `json:"followup_suggestions"`
	// ProjectID is the project the agent is bound to (12-08 agent 绑定项目)；
	// nil = 工作区级 agent，不绑定任何项目。
	ProjectID *string `json:"project_id"`
}

func truncate(s string, limit int) string {
	runes := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-1]) + "…"
}

func shortTime(raw string) string {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return t.Local().Format("01-02 15:04")
}
