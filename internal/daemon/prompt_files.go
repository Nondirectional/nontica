package daemon

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"nontica/internal/protocol"
)

// taskBriefHeader is the fixed behavioral preamble prepended to every task
// brief. The brief travels to pi as an --append-system-prompt file, not as a
// worktree AGENTS.md, so it reaches the agent regardless of repository
// context files or whether the cwd is a git repository at all.
const taskBriefHeader = "You are an agent scheduled by nontica. Work only inside this directory. When the task is complete, report the result in your final message."

// taskBriefUnattended is appended to the scheduled-task preamble for runs the
// idle auto-run scheduler created (task.source = "auto", 014): no human is
// watching, so the agent must not stop to wait for answers.
const taskBriefUnattended = " This run was started unattended by the idle auto-run scheduler: no human is available to answer follow-up questions. Take the most reasonable interpretation of the task and keep going — do not stop to wait for anyone. Record your conclusions, decisions and anything a human should review in your final message. Stay within the scope of the issue description; do not expand it."

// conversationBriefPrefix replaces the scheduled-task preamble for a
// conversation turn (since 11-29-agent-chat). A turn is one user message in a
// multi-turn chat: the agent answers in place instead of "completing a task",
// and the issue / project tools let it file or run work it discovers while
// talking, or manage projects when asked. Two variants: the tools line is
// only true when the server authorizes this run and its MCP bridge is ready, so the model never reaches for a tool it does not have —
// and is told why when it has none.
// A project-less conversation (since 11-30-projectless-conversation) adds
// its own paragraph: there is no project to file issues against, so the tool
// line names only the two tools that work without a project (nontica_run_issue
// and nontica_api) and tells the agent where it runs.
const (
	conversationBriefPrefix   = `[对话模式] 你正在和用户进行多轮对话（同一会话的后续消息会沿用本次的 pi session，请保持上下文连贯）。这不是一次性的调度任务：直接回答用户，不要以"任务完成"收尾。`
	conversationBriefReadOnly = "\n本次自动运行只允许用 nontica_api 查询 list_agents、list_projects、list_issues 和 get_task。不能委派或变更工作区。"
	conversationBriefTools    = `
请使用 nontica MCP 服务中对应的工具（名称可能带客户端前缀）。可用工具：nontica_create_issue（把对话中冒出的工作登记为当前项目的 issue）、nontica_run_issue（给某个 issue 留一条评论推进它：服务端把评论并入该 issue 排队中 / 运行中的 run，没有活跃 run 时新派发一次；对本 run 所属的 issue 调用会被拒绝）、nontica_api（本工作区的项目 / agent / issue / run 管理，用 action 参数选一个操作：create_project — 在本工作区新建一个项目：名称 + 绝对路径的代码目录，可附项目指令，新项目不会切换当前对话，要它干活请到新项目下新开对话；list_projects — 列出本工作区所有项目，拿到 project_id；update_project — 改某个项目的名称 / 目录 / 指令，需要 project_id；delete_project — 删除某个项目，连同它下面的全部 task / issue / 对话，需要 project_id，**不可恢复**，必须先获得用户确认再传 confirm=true；create_agent — 在本工作区新建一个 agent：名称，可附 project_id 绑定到项目（缺省为当前对话所在项目），也可指定 provider（pi 或 codex）和模型 / thinking 等级 / 指令 / 并发数 / 是否给后续建议；新 agent 未绑定 runtime，可在任意在线 runtime 上运行；list_agents — 列出本工作区所有 agent，拿到 agent_id，绑定项目的 agent 标注所属项目；update_agent — 改某个 agent 的名称 / 模型 / thinking 等级 / 指令 / 并发数 / 后续建议开关 / 所属项目，需要 agent_id，空字符串清除模型 / thinking / 指令，project_id 传空字符串解绑；delete_agent — 删除某个 agent，需要 agent_id，有活跃任务或未归档对话时服务端会拒绝，**不可恢复**，必须先获得用户确认再传 confirm=true；list_issues — 列出 issue，默认只列当前项目的，可按 status 过滤；update_issue — 改某个 issue 的标题 / 描述 / 状态 / 默认 agent，以及开关它的自动推进 auto_run，需要 issue_id；get_task — 按 task_id 查询一次 run 的状态与结果，nontica_run_issue 返回 run id 后用它确认成败）。用户明确要求「记下来 / 建个 issue / 跑一下 / 新建项目 / 改项目 / 删项目 / 新建或修改 agent / 删 agent / 看 issue 列表 / 改 issue / 查 run 结果」时使用它们；日常问答不要调用。`
	conversationBriefNoTools = `
本次对话没有配置 issue / 项目工具（未获得本次运行的 MCP 授权）：用户要求建 issue、运行 issue、新建项目、修改 / 删除项目时，直接说明你无法操作，请用户在界面里手动操作。`

	// Project-less conversation (the workspace has no project yet).
	conversationBriefProjectless = `
当前对话不属于任何项目，工作目录是本工作区的默认目录（不要在这里创建代码工程；用户想建项目时用 nontica_api 的 create_project，建好后告诉用户到新项目下新开一个对话）。`
	conversationBriefProjectlessTools = `
请使用 nontica MCP 服务中对应的工具（名称可能带客户端前缀）。可用工具：nontica_run_issue（给某个 issue 留一条评论推进它，issue 总是属于某个项目：服务端把评论并入排队中 / 运行中的 run 或新派发一次）、nontica_api（本工作区的项目 / agent / issue / run 管理，用 action 参数选一个操作：create_project — 在本工作区新建一个项目：名称 + 绝对路径的代码目录，可附项目指令，新项目不会切换当前对话，建好后告诉用户到新项目下新开对话；list_projects — 列出本工作区所有项目，拿到 project_id；update_project — 改某个项目的名称 / 目录 / 指令，需要 project_id；delete_project — 删除某个项目，连同它下面的全部 task / issue / 对话，需要 project_id，**不可恢复**，必须先获得用户确认再传 confirm=true；create_agent — 在本工作区新建一个 agent：名称，可附 project_id 绑定到项目（本次对话不属于任何项目，不传则不绑定；要用就先 list_projects 拿 project_id），也可指定 provider（pi 或 codex）和模型 / thinking 等级 / 指令 / 并发数 / 是否给后续建议；新 agent 未绑定 runtime，可在任意在线 runtime 上运行；list_agents — 列出本工作区所有 agent，拿到 agent_id，绑定项目的 agent 标注所属项目；update_agent — 改某个 agent 的名称 / 模型 / thinking 等级 / 指令 / 并发数 / 后续建议开关 / 所属项目，需要 agent_id，空字符串清除模型 / thinking / 指令，project_id 传空字符串解绑；delete_agent — 删除某个 agent，需要 agent_id，有活跃任务或未归档对话时服务端会拒绝，**不可恢复**，必须先获得用户确认再传 confirm=true；list_issues — 列出 issue，可按 status 过滤（本次对话不属于任何项目，默认列出整个工作区的 issue）；update_issue — 改某个 issue 的标题 / 描述 / 状态 / 默认 agent，以及开关它的自动推进 auto_run，需要 issue_id；get_task — 按 task_id 查询一次 run 的状态与结果，nontica_run_issue 返回 run id 后用它确认成败）。用户明确要求「新建项目 / 改项目 / 删项目 / 新建或修改 agent / 删 agent / 看 issue 列表 / 改 issue / 查 run 结果 / 跑一下某个 issue」时使用它们；日常问答不要调用。`
)

// briefOptions carries the decisions made before the brief is written that
// change its text. Zero value = plain scheduled task.
type briefOptions struct {
	// conversation is set when the task is a conversation turn.
	conversation bool
	// issue is set when the task is an issue run (12-03-issue-as-thread):
	// the brief is the conversation-style one — a run is a turn on the
	// issue's thread — but taskBriefHeader never appears.
	issue bool
	// issueTools is set only when the Run MCP server will be registered.
	issueTools bool
	// projectless is set for the turn of a conversation without a project:
	// the brief then names the workspace directory and drops only
	// nontica_create_issue (an issue needs a project); the management tool
	// takes a project_id and stays available. Issue runs are always project-bound, so the variant
	// does not apply to them.
	projectless bool
	// unattended is set for auto-run runs (task.source = "auto"): the brief
	// tells the agent no human will answer follow-ups. An auto-sourced issue
	// run (idle auto-run on the issue) also gets it; a human-sourced run does
	// not.
	unattended bool
}

// writePromptFiles materializes the task brief and the agent instruction as
// 0600 files under a fresh temp directory, ready to be handed to pi as
// --append-system-prompt arguments. The brief always exists; the instruction
// file is written only when the claimed task carries one. On any failure the
// created directory is removed before returning the error. logger should
// already carry task_id / runtime_id so a cleanup failure is attributable.
//
// dropped comes from writeContextFiles: the task-level entries that claimed to
// be images but did not sniff as one, i.e. the ones the model can NOT see and
// the agent must read itself. nil is treated as "nothing was dropped".
//
// The caller owns the returned paths and must call removePromptFiles when the
// task is done.
func writePromptFiles(logger *slog.Logger, task protocol.ClaimedTask, opts briefOptions, dropped map[string]bool) ([]string, error) {
	dir, err := os.MkdirTemp("", "nontica-prompt-")
	if err != nil {
		return nil, fmt.Errorf("create prompt temp dir: %w", err)
	}

	files := []string{filepath.Join(dir, "brief.md")}
	brief := taskBrief(task, opts)
	if opts.issueTools {
		brief += "\n本次运行的服务名称为 " + runServerName(task.ID) + "，请使用该服务名下的工具。"
	}
	brief += taskContextFilesSection(task, dropped) + "\n\n## Task\n\n" + task.Prompt + "\n"
	if err := writeFile0600(files[0], brief); err != nil {
		cleanupTempPromptDir(logger, dir)
		return nil, err
	}

	if task.AgentInstruction != "" {
		path := filepath.Join(dir, "agent-instruction.md")
		if err := writeFile0600(path, task.AgentInstruction); err != nil {
			cleanupTempPromptDir(logger, dir)
			return nil, err
		}
		files = append(files, path)
	}

	// The project instruction is appended after the agent instruction: pi
	// concatenates every --append-system-prompt file in argv order, and the
	// later text sits closer to the user message, so the project (more
	// specific than the agent's defaults) wins on conflict (design §3.4).
	if task.ProjectInstruction != "" {
		path := filepath.Join(dir, "project-instruction.md")
		if err := writeFile0600(path, task.ProjectInstruction); err != nil {
			cleanupTempPromptDir(logger, dir)
			return nil, err
		}
		files = append(files, path)
	}
	return files, nil
}

// taskBrief picks the preamble: the scheduled-task one for a plain task,
// the conversation one for a conversation turn, and — for an issue run — the
// conversation one again (a run is a turn on the issue's thread, not a
// one-shot scheduled job). Auto-run runs (unattended) add the
// no-human-watching paragraph; conversation turns deliberately ignore it.
func taskBrief(task protocol.ClaimedTask, opts briefOptions) string {
	if task.ConversationID == "" && !opts.issue {
		if opts.unattended {
			return taskBriefHeader + taskBriefUnattended
		}
		return taskBriefHeader
	}
	if opts.issue && task.ConversationID == "" {
		// Issue run: conversation prefix + tools wording, no scheduled-task
		// header, no projectless variant (an issue always has a project).
		if opts.unattended {
			if opts.issueTools {
				if task.ExecutionProvider() == protocol.ProviderCodex {
					return conversationBriefPrefix + "\n本轮仅可用 nontica_api 查询，或用 nontica_run_issue 在闲时预算内推进同项目、同默认 Agent、已开启自动推进且无活跃任务的开放 Issue。委派保持工作区可写沙箱，不能合并或插话。" + taskBriefUnattended
				}
				return conversationBriefPrefix + conversationBriefReadOnly + taskBriefUnattended
			}
			return conversationBriefPrefix + conversationBriefNoTools + taskBriefUnattended
		}
		if opts.issueTools {
			return conversationBriefPrefix + conversationBriefTools
		}
		return conversationBriefPrefix + conversationBriefNoTools
	}
	if opts.projectless {
		if opts.issueTools {
			return conversationBriefPrefix + conversationBriefProjectless + conversationBriefProjectlessTools
		}
		return conversationBriefPrefix + conversationBriefProjectless + conversationBriefNoTools
	}
	if opts.issueTools {
		return conversationBriefPrefix + conversationBriefTools
	}
	return conversationBriefPrefix + conversationBriefNoTools
}

// taskContextFilesSection renders the brief section that lists the task's
// context files by absolute path. The daemon materialised them before pi
// started; the brief only needs to tell the agent where they are.
//
// Layout since 12-13-conversation-attachments: project-level files (an
// "environment", tagged "project") live in the context root, task-level ones
// (this turn's attachments, tagged "task") in a per-task subdirectory.
//
// Each line carries a human-readable size so the model can judge whether to
// open a file at all, and an image that was successfully handed to it as a
// multimodal block is marked as already seen — re-reading it with `read`
// would burn context for nothing. dropped holds the entries that claimed to be
// images but failed the daemon's re-check: they are plain files now, so they
// get no such mark. Empty when neither level carries files.
func taskContextFilesSection(task protocol.ClaimedTask, dropped map[string]bool) string {
	if len(task.ContextFiles) == 0 && len(task.ProjectContextFiles) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n## Context files\n\n")
	b.WriteString("The following reference files were attached to this task and written under this directory. Read them when relevant; do not modify or delete them.\n")
	for _, f := range task.ProjectContextFiles {
		b.WriteString("- " + filepath.Join(task.Cwd, contextDirName, f.Path) +
			" (project, " + contextFileSize(f) + ")\n")
	}
	taskDir := filepath.Join(task.Cwd, contextDirName, contextTaskDirName(task.ID))
	for _, f := range task.ContextFiles {
		line := "- " + filepath.Join(taskDir, f.Path) + " (task, " + contextFileSize(f)
		if f.Kind == "image" && !dropped[f.Path] {
			line += ", image — already provided to you visually, do not read it again"
		}
		b.WriteString(line + ")\n")
	}
	return b.String()
}

// contextFileSize renders the size of an attached file from its base64 body.
// base64.StdEncoding.DecodedLen is exact to within two bytes per entry (it does
// not subtract padding), which is far below the precision the brief prints —
// decoding the whole body just to print a number would waste the claim's
// memory.
func contextFileSize(f protocol.TaskContextFile) string {
	return humanBytes(int64(base64.StdEncoding.DecodedLen(len(f.ContentBase64))))
}

// humanBytes renders a byte count the way the CLI does (cmd/nontica/task.go),
// so the brief and `task get` agree on what a file weighs.
func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}

// cleanupTempPromptDir removes a half-written prompt temp dir. Cleanup is
// best-effort: a leftover under os.TempDir() is swept by the system, so a
// failure is only logged.
func cleanupTempPromptDir(logger *slog.Logger, dir string) {
	if err := os.RemoveAll(dir); err != nil {
		logger.Warn("remove task prompt temp dir failed", "dir", dir, "error", err)
	}
}

// removePromptFiles deletes the prompt files' parent temp directory. It is
// best-effort: a leftover under os.TempDir() is cleaned up by the system and
// only logged here. logger should already carry task_id / runtime_id.
func removePromptFiles(logger *slog.Logger, files []string) {
	if len(files) == 0 {
		return
	}
	dir := filepath.Dir(files[0])
	if err := os.RemoveAll(dir); err != nil {
		logger.Warn("remove task prompt files failed", "dir", dir, "error", err)
	}
}

func writeFile0600(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
