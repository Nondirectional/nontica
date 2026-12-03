package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// issueCommentView is one row of an issue's timeline. agent_id /
// source_task_id / trigger_task_id / parent_id are absent or JSON null when
// unset; dispatch is always present on member comments.
type issueCommentView struct {
	ID            string  `json:"id"`
	AuthorType    string  `json:"author_type"`
	Type          string  `json:"type"`
	Body          string  `json:"body"`
	AgentID       *string `json:"agent_id"`
	SourceTaskID  *string `json:"source_task_id"`
	TriggerTaskID *string `json:"trigger_task_id"`
	Dispatch      string  `json:"dispatch"`
	ParentID      *string `json:"parent_id"`
	CreatedAt     string  `json:"created_at"`
}

func newIssueCommentCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "comment",
		Short: "Comment on an issue timeline (the way to drive an agent run)",
	}
	cmd.AddCommand(newIssueCommentAddCmd(), newIssueCommentListCmd())
	return cmd
}

func newIssueCommentAddCmd() *cobra.Command {
	var body string
	var agentRef string
	var model string
	var thinking string
	var noNotify bool
	var parent string

	cmd := &cobra.Command{
		Use:   "add <issue_id> [body]",
		Short: "Add a comment to an issue; by default it queues a run for the agent",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := body
			if len(args) == 2 && strings.TrimSpace(args[1]) != "" {
				if strings.TrimSpace(text) != "" {
					return fmt.Errorf("--body 与位置参数不能同时使用")
				}
				text = args[1]
			}
			if text == "-" {
				raw, err := io.ReadAll(os.Stdin)
				if err != nil {
					return fmt.Errorf("read comment body from stdin: %w", err)
				}
				text = string(raw)
			}
			if strings.TrimSpace(text) == "" {
				return fmt.Errorf("评论内容不能为空（--body、第二个位置参数或 --body -）")
			}
			payload := map[string]any{}
			if noNotify {
				payload["notify"] = false
			}
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			if agentRef != "" {
				var agentID string
				agentID, err = resolveAgentIDIn(cmd.Context(), client, ws.ID, agentRef)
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
			if parent != "" {
				payload["parent_id"] = parent
			}
			comment, err := postIssueComment(cmd.Context(), client, ws.ID, args[0], text, payload)
			if err != nil {
				return err
			}
			hint := ""
			if label := issueDispatchLabel(comment.Dispatch); label != "" {
				hint = "（" + label + "）"
			}
			fmt.Printf("已添加评论 %s%s\n", id8(comment.ID), hint)
			return nil
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "comment body; \"-\" reads stdin")
	cmd.Flags().StringVar(&agentRef, "agent", "", "agent name or id the comment is addressed to (default: the issue's default agent)")
	cmd.Flags().StringVar(&model, "model", "", "model override for the triggered run")
	cmd.Flags().StringVar(&thinking, "thinking", "", "thinking level override for the triggered run")
	cmd.Flags().BoolVar(&noNotify, "no-notify", false, "leave the comment without triggering a run")
	cmd.Flags().StringVar(&parent, "parent", "", "parent comment id this one replies to")
	return cmd
}

func newIssueCommentListCmd() *cobra.Command {
	var tail int

	cmd := &cobra.Command{
		Use:   "list <issue_id>",
		Short: "Print an issue's timeline, oldest first",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := newAPIClient(cmd)
			ws, err := resolveWorkspaceRef(cmd.Context(), client, workspaceRefFromCmd(cmd))
			if err != nil {
				return err
			}
			path := wsBase(ws.ID) + "/issues/" + args[0] + "/comments"
			if tail > 0 {
				path += fmt.Sprintf("?limit=%d", tail)
			}
			var out struct {
				Comments []issueCommentView `json:"comments"`
			}
			if err := client.get(cmd.Context(), path, &out); err != nil {
				return err
			}
			for _, c := range out.Comments {
				fmt.Println(formatIssueCommentLine(c))
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&tail, "tail", 0, "show only the last N comments (server default: all)")
	return cmd
}

// postIssueComment POSTs a comment to an issue's timeline. It is the shared
// writer behind `issue comment add` and the hidden `issue run` alias; body
// must be set in payload by the caller via the text argument.
func postIssueComment(ctx context.Context, client *apiClient, workspaceID, issueID, text string, payload map[string]any) (issueCommentView, error) {
	payload["body"] = text
	var comment issueCommentView
	path := wsBase(workspaceID) + "/issues/" + issueID + "/comments"
	err := client.post(ctx, path, payload, &comment)
	return comment, err
}

// issueDispatchLabel maps the server's dispatch verdict to a Chinese hint
// appended after a created comment's id.
func issueDispatchLabel(dispatch string) string {
	switch dispatch {
	case "none":
		return "不触发 run"
	case "queued":
		return "已排队 run"
	case "coalesced":
		return "已合并到排队中的 run"
	case "steered":
		return "已注入运行中的 run"
	default:
		return ""
	}
}

// id8 is the 8-character prefix the CLI prints for UUIDs.
func id8(id string) string {
	if id == "" {
		return "-"
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// formatIssueCommentLine renders one timeline entry:
// <HH:MM> [author/type] <body first line, ≤120 runes>. Plain member / agent
// comments show the bare author; typed rows show author/type. run_error /
// run_cancelled keep their first two body lines (error + reason), joined
// with " ⏎ "; every other type keeps one.
func formatIssueCommentLine(c issueCommentView) string {
	var b strings.Builder
	if t, err := time.Parse(time.RFC3339Nano, c.CreatedAt); err == nil {
		b.WriteString(t.Local().Format("15:04"))
	} else {
		b.WriteString(c.CreatedAt)
	}
	author := c.AuthorType
	if c.Type != "comment" {
		author = c.AuthorType + "/" + c.Type
	}
	fmt.Fprintf(&b, " [%s] ", author)
	b.WriteString(strings.Join(firstBodyLines(c.Body, c.Type), " ⏎ "))
	return b.String()
}

// firstBodyLines picks how many body lines a timeline entry shows: two for
// run_error / run_cancelled (error + reason), one for everything else. Each
// kept line is rune-truncated to 120.
func firstBodyLines(body, commentType string) []string {
	raw := strings.Split(strings.TrimRight(body, "\n"), "\n")
	n := 1
	if commentType == "run_error" || commentType == "run_cancelled" {
		n = 2
	}
	if len(raw) > n {
		raw = raw[:n]
	}
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, truncate(line, 120))
	}
	if len(out) == 0 {
		return []string{"-"}
	}
	return out
}
