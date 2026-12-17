// Wire types for the human-side API and the /api/ws push channel.
//
// Every field is copied from the Go response DTOs in
// internal/handler/handler.go (the JSON tags are the contract) and the ui:*
// frame payloads in internal/protocol/messages.go. Optional omitempty fields
// are `| null` or optional here; absent and null are treated the same way by
// the store.

// --- human API DTOs -----------------------------------------------------------

/** One busy interval of the auto-run config; `days` are ISO weekdays
 *  (1=Mon … 7=Sun), start/end are 24h "HH:MM" and end <= start spans
 *  midnight into the next day. start == end covers nothing. */
export interface BusyInterval {
  days: number[]
  start: string
  end: string
}

/** Workspace-level auto-run schedule (R2). An empty object `{}` (older
 *  server / never configured) means disabled. */
export interface AutoRunConfig {
  enabled: boolean
  /** IANA timezone name the busy intervals are evaluated in. */
  timezone: string
  /** Concurrent auto runs in flight, 1–10. */
  max_in_flight: number
  /** Busy intervals; [] = idle around the clock. */
  busy: BusyInterval[]
}

/** One workspace: the isolation namespace every other entity lives in. */
export interface Workspace {
  id: string
  name: string
  /** Auto-run schedule; absent (older server) or {} = disabled. Normalised
   *  by the store so consumers never see undefined. */
  auto_run_config?: AutoRunConfig
  /** Workspace-level utility model (`provider/id`) for automatic conversation
   *  titles (12-11 D1). Absent = unconfigured = first-line autoTitle fallback. */
  tool_model?: string
  codex_tool_model?: string
  created_at: string
  updated_at: string
}

/** A code directory inside a workspace; tasks / issues attach to one and
 * derive `cwd` from its `root_path`. */
export interface Project {
  id: string
  workspace_id: string
  name: string
  root_path: string
  default_agent_id?: string | null
  instruction: string
  /** Echo view only (path + size); content never leaves the server. */
  context_files?: TaskContextFileView[]
  created_at: string
  updated_at: string
}

export interface Agent {
  id: string
  /** Owning workspace; agents are never listed across workspaces. */
  workspace_id: string
  name: string
  /** 身份：服务端拥有的 agent（目前只有工作区 agent 'nino'），普通 agent 省略。 */
  system_key?: string
  provider: string
  model?: string | null
  thinking_level?: string | null
  instruction?: string
  runtime_id?: string | null
  /** 所属项目：agent 记住自己属于哪个项目，新建对话选它时项目自动带出。
   * 未绑定（工作区级）时服务端 omitempty 省略该键；工作区 agent
   * （system_key 非空）永不绑定——API 层拒绝给它们设置非空 project_id。 */
  project_id?: string | null
  max_concurrent_tasks: number
  /** Extra `--skill` paths handed to pi (absolute on the runtime). `[]` = none;
   * the agent still gets pi's auto-discovered user and repo skills. */
  skills: string[]
  /** Legacy response-only field. The server keeps old rows for compatibility
   *  but always reports an empty list; these servers are never connected. */
  mcp: MCPServerConfig[]
  /** Legacy response-only field; always true on the wire. */
  mcp_enabled: boolean
  /** Legacy response-only field; always true. Every agent starts pi without
   * `--no-mcp`, so pi loads its user-level and trusted project MCP config. */
  mcp_inherit_pi: boolean
  /** Legacy response-only field; always true. Every agent starts pi without
   * `--no-extensions`, so trusted projects' extensions and their hooks load
   * as the runtime user. */
  extensions_inherit_pi: boolean
  /** Generate clickable follow-up questions under each finished turn.
   * Optional on the wire: servers older than 12-01 omit it → treated as
   * false. Independent of the other capability gates. */
  followup_suggestions?: boolean
  created_at: string
  updated_at: string
}

/** One MCP server entry, same shape as the Go `protocol.MCPServerConfig`. */
export interface MCPServerConfig {
  name: string
  /** `stdio` (has `command`) or `http` / `streamable-http` (has `url`). Empty lets the server infer. */
  transport?: string
  command?: string
  args?: string[]
  env?: Record<string, string>
  cwd?: string
  url?: string
  headers?: Record<string, string>
  /** pi tool exposure; nontica defaults to `direct` so tools are callable by the model. */
  exposure?: string
  timeout?: number
}

/** Model vendor is distinct from the runtime engine. Pi uses vendor/id, Codex uses id. */
export interface RuntimeModel {
  /** Missing on legacy daemons. An explicit empty list allows only the default effort. */
  thinking_levels?: string[]
  default?: boolean
  id: string
  name: string
  provider: string
  api: string
  reasoning: boolean
  context_window: number
  max_tokens: number
  input?: string[]
}

export interface Runtime {
  blocked_reason?: string
  id: string
  daemon_id: string
  provider: string
  device_name?: string | null
  cli_version?: string | null
  /** nontica 自身版本；`cli_version` 是所选引擎的版本 */
  daemon_version?: string | null
  status: string
  last_seen_at?: string | null
  max_concurrent_tasks: number
  created_at: string
  /** 执行机上报的引擎模型目录，[] 清空上次结果 */
  models?: RuntimeModel[]
}

/** A task-level context file as echoed by the API: path under
 * `<cwd>/.nontica/context/<task_id>/` and decoded size. Content never leaves
 * the server (desktop reads thumbnails back through its own IPC). */
export interface TaskContextFileView {
  path: string
  size: number
  /** `image` for a multimodal attachment (sent to the model as vision); absent
   * for a plain file. Mirrors Go `taskContextFileView.Kind` (omitempty). */
  kind?: 'image' | 'file'
}

/** One attachment as sent to the server: `{path, content_base64, kind?}`
 * (mirrors Go `protocol.TaskContextFile`). `kind: 'image'` makes the daemon
 * forward the bytes to pi as a multimodal image in addition to writing the
 * file. Limits live on the server (5 MiB / image, 8 images, 1 MiB / file). */
export interface TaskContextFileInput {
  path: string
  content_base64: string
  kind?: 'image'
}

export interface Task {
  provider?: string
  target_runtime_id?: string
  session_generation?: number
  id: string
  agent_id: string
  /** Ownership columns: one workspace; one project except for the turns of a
   * project-less conversation (project_id null, cwd = the workspace dir). */
  workspace_id: string
  project_id: string | null
  runtime_id?: string | null
  source: string
  status: string
  priority: number
  prompt: string
  cwd?: string
  model?: string | null
  thinking_level?: string | null
  session_id?: string | null
  work_dir?: string | null
  attempt: number
  max_attempts: number
  parent_task_id?: string | null
  failure_reason?: string | null
  context_files?: TaskContextFileView[]
  result?: unknown
  error?: string | null
  created_at: string
  dispatched_at?: string | null
  started_at?: string | null
  completed_at?: string | null
  cancel_requested_at?: string | null
  /** Set when the task is a run under an issue; absent otherwise. */
  issue_id?: string | null
  /** Set when the task is one turn of a conversation; absent otherwise. */
  conversation_id?: string | null
  /** Runs under an issue only: the member comment that triggered / folded
   *  into / steered this run; null/absent otherwise (12-03-issue-as-thread). */
  trigger_comment_id?: string | null
  /** Runs under an issue only: every member comment this run coalesced
   *  (merged while queued) in trigger order; absent → []. */
  coalesced_comment_ids?: string[]
  /** True once the task has been archived (soft-deleted). Live task lists
   * exclude archived rows; an archived row arrives via ui:task and is dropped
   * from the active map. RFC3339 timestamp; absent before completion.
   * Mirrors taskResponse.archived / archived_at (omitempty). */
  archived: boolean
  archived_at?: string | null
}

/** A conversation: a remembered sequence of turns inside one project — or, when
 * project_id is null (since 11-30), at the workspace level. Its
 * turns are ordinary tasks (conversation_id set) that share a pi session, so
 * the agent remembers earlier turns. Delete = archive (archived=true). */
export interface Conversation {
  /** Fixed at creation, independent of subsequent Nino changes. */
  provider?: string
  id: string
  workspace_id: string
  project_id: string | null
  /** Fixed at creation: every turn runs as this agent. */
  agent_id: string
  title: string
  archived: boolean
  created_at: string
  updated_at: string
  /** Last context-window sample pi reported for this conversation's session
   *  (12-13-context-usage-ring); omitted until the first sample. A conversation
   *  is idle between turns and its context does not change then, so this is the
   *  current value, not a stale one. */
  context_usage?: ContextUsageSample
}

/** One stored context-window sample for the composer ring. `tokens` and
 *  `context_window` are null while pi cannot answer (right after compaction,
 *  until a fresh assistant response lands) — render a placeholder, never 0%.
 *  `sampled_at` orders samples: a frame older than what the store holds is
 *  dropped. Percent is derived client-side so every surface rounds alike. */
export interface ContextUsageSample {
  tokens: number | null
  context_window: number | null
  sampled_at: string
}

/** One agent's sample inside the issue detail (an issue's pi session is per
 *  (issue, agent), so the ring shows the agent the composer targets). */
export interface IssueContextUsageSample extends ContextUsageSample {
  agent_id: string
}

export interface Message {
  id: string
  task_id: string
  seq: number
  type: string
  tool?: string | null
  call_id?: string | null
  content?: string | null
  input?: unknown
  output?: string | null
  output_truncated?: boolean | null
  created_at: string
}

/** An issue status as the server derives / accepts it (internal/service/issue.go). */
export type IssueStatus = 'open' | 'in_progress' | 'in_review' | 'done' | 'cancelled'

/**
 * A human-written request; every task created under it is one run. Status is
 * derived on the server from run transitions — a PATCH may set
 * open/in_progress/in_review→cancelled (人工取消), cancelled→open (重新打开),
 * in_review→done|open and done→open.
 */
export interface Issue {
  id: string
  /** Ownership columns: one workspace, one project; cwd derives from the project. */
  workspace_id: string
  project_id: string
  title: string
  description: string
  status: IssueStatus
  /** Auto-advance during configured idle windows (absent on older servers
   *  / PATCH bodies → treated as false by consumers). */
  auto_run?: boolean
  default_agent_id?: string | null
  cwd?: string
  context_files?: TaskContextFileView[]
  created_at: string
  updated_at: string
}

/** One entry of an issue's timeline: a member comment (the trigger of a
 * run), an agent/system run outcome (run_result / run_error / run_cancelled
 * with source_task_id), or a derived status_change row. Mirrors
 * commentResponse (internal/handler/comment.go); the nullable ids are
 * `*string` + omitempty there, i.e. absent (not null) when empty. */
export interface Comment {
  id: string
  issue_id: string
  author_type: 'member' | 'agent' | 'system'
  type: 'comment' | 'status_change' | 'run_result' | 'run_error' | 'run_cancelled'
  body: string
  /** Present on agent/system run comments; absent otherwise. */
  agent_id?: string | null
  /** The run that produced it (run_result / run_error / run_cancelled). */
  source_task_id?: string | null
  /** Member comment: the run it triggered / folded into / steered. */
  trigger_task_id?: string | null
  /** Meaningful on member comments: how the server dispatched it. */
  dispatch: 'none' | 'queued' | 'coalesced' | 'steered'
  /** Run comments: the member comment that triggered the run. */
  parent_id?: string | null
  created_at: string
}

/** GET /api/issues/{id}: the issue plus its runs in creation order plus its
 * comment timeline (oldest first, since 12-03-issue-as-thread). */
export interface IssueDetail extends Issue {
  runs: Task[]
  /** Absent from servers older than 12-03; consumers treat it as []. */
  comments?: Comment[]
  /** Per-agent context-window samples (12-13-context-usage-ring); absent from
   *  servers older than 021 and empty until an agent's first run. */
  context_usage?: IssueContextUsageSample[]
}

// --- slash commands (12-13-composer-slash-commands) ----------------------------

/** pi 的 command 来源。nontica 不控制这个枚举的增长（它是 pi 自己的目录约定），
 *  所以类型里用 `| string` 兜底：daemon 原样透传 pi 的未知值，desktop 不该因为
 *  pi 加了一个新 source 就编译失败 / 渲染报错。 */
export type CommandSource = 'extension' | 'prompt' | 'skill'

/** pi 的 command 作用域；同样以 `| string` 兜底（理由见 CommandSource）。 */
export type CommandScope = 'user' | 'project' | 'temporary'

/** pi 的 command 来源层级（top-level = 用户 / 项目直接放的，package = 随包安装的）。 */
export type CommandOrigin = 'top-level' | 'package'

export interface CodexSkill {
  name: string
  path: string
  runtime_id: string
}

export interface CommandTarget {
  provider?: 'pi' | 'codex'
  runtime_id?: string
  conversation_id?: string
  issue_id?: string
}

/** 一条 pi command（prompt template / skill / 扩展命令）。镜像 Go 的
 *  `protocol.CommandInfo`（design §3.1）：`name` **不含**前导 `/`，skill 的
 *  name 是 `skill:<name>`，补全后可直接被 pi 的 `prompt` 展开。 */
export interface CommandInfo {
  name: string
  /** 扩展命令可能没有描述，所以是可选的。 */
  description?: string
  source: CommandSource | string
  /** `sourceInfo.path`：模板 / skill 的文件路径（UI 只用于 tooltip）。 */
  path: string
  scope: CommandScope | string
  origin: CommandOrigin | string
}

/** GET /api/workspaces/{wid}/commands 的响应；`null` = 这个 agent 在这个项目下
 *  还没有被 daemon 探测过（旧 server 则直接 404）。 */
export type CommandsResponse = {
  provider?: 'pi' | 'codex'
  commands: CommandInfo[]
  fetched_at: string
  runtime_id: string
  pi_version?: string
  cwd?: string
} | null

/** POST /api/workspaces/{wid}/commands/refresh 的响应（202，不等探测结果）：
 *  `dispatched` = 定向 / 广播给几个在线 runtime，0 表示没有可用的 daemon。 */
export interface RefreshCommandsResponse {
  request_id: string
  dispatched: number
}

// --- ws frame envelope --------------------------------------------------------

export const EventUISnapshot = 'ui:snapshot'
export const EventUITask = 'ui:task'
export const EventUIMessages = 'ui:messages'
export const EventUIRuntime = 'ui:runtime'
export const EventUIAgent = 'ui:agent'
export const EventUIAgentDeleted = 'ui:agent_deleted'
export const EventUIIssue = 'ui:issue'
export const EventUIIssueDeleted = 'ui:issue_deleted'
export const EventUIWorkspace = 'ui:workspace'
export const EventUIWorkspaceDeleted = 'ui:workspace_deleted'
export const EventUIProject = 'ui:project'
export const EventUIProjectDeleted = 'ui:project_deleted'
export const EventUIConversation = 'ui:conversation'
export const EventUIComment = 'ui:comment'
export const EventUIFollowupSuggestions = 'ui:followup_suggestions'
/** One stored context-window sample (12-13-context-usage-ring). Not part of
 *  ui:snapshot: REST replay carries the last stored value for the first paint. */
export const EventUIContextUsage = 'ui:context_usage'
/** daemon 探测到的 Pi 命令或 Codex 技能目录。
 *  同样不进 ui:snapshot：首屏走 GET /commands，帧只负责刷新。 */
export const EventUICommands = 'ui:commands'
export const EventUIPing = 'ui:ping'
export const EventUIPong = 'ui:pong'
export const EventUISubscribe = 'ui:subscribe'

export interface UISnapshotPayload {
  /** The workspace this snapshot describes; the store drops foreign frames. */
  workspace_id: string
  tasks: Task[]
  active_turns?: Task[]
  runtimes: Runtime[]
  agents: Agent[]
  /** Absent from servers older than 004_issue; the store treats it as []. */
  issues?: Issue[]
  /** Workspace's projects; absent from servers older than 008_workspace_project. */
  projects?: Project[]
}

/** ui:context_usage: one stored sample for a conversation (conversation_id) or
 *  for an (issue, agent) pair (issue_id + agent_id). `tokens` /
 *  `context_window` are null while pi cannot answer; `sampled_at` is the
 *  server-side stamp and orders samples. */
export interface UIContextUsagePayload {
  /** Drops a frame that arrives around a workspace switch (same guard as ui:comment). */
  workspace_id: string
  conversation_id?: string
  issue_id?: string
  agent_id?: string
  task_id: string
  tokens: number | null
  context_window: number | null
  sampled_at: string
}

/** ui:commands：按工作区、Agent、项目、引擎、执行机及目录隔离探测结果。
 *  旧帧缺少 provider 时只用于 Pi。
 *  `fetched_at` 用来丢弃迟到的旧目录。 */
export interface UICommandsPayload {
  provider?: 'pi' | 'codex'
  /** 丢弃 workspace 切换前后迟到的帧（同 ui:comment）。 */
  workspace_id: string
  agent_id: string
  project_id?: string
  runtime_id: string
  cwd?: string
  commands: CommandInfo[]
  pi_version?: string
  fetched_at: string
}

/** ui:agent_deleted: drop the agent from the map. Separate from ui:agent (upsert = replace). */
export interface UIAgentDeletedPayload {
  id: string
}

/** ui:issue_deleted: drop the issue from the map. */
export interface UIIssueDeletedPayload {
  id: string
}

/** ui:workspace / ui:workspace_deleted / ui:project / ui:project_deleted are
 * broadcast GLOBALLY (the workspace list is cross-workspace metadata every
 * switcher needs); the client filters projects by workspace_id itself. */
export interface UIWorkspacePayload {
  workspace: Workspace
}

export interface UIWorkspaceDeletedPayload {
  id: string
}

export interface UIProjectPayload {
  project: Project
}

export interface UIProjectDeletedPayload {
  id: string
  workspace_id: string
}

export interface UIMessagesPayload {
  task_id: string
  messages: Message[]
}

/** One clickable follow-up question under a finished turn. `label` is the
 * short pill text; `prompt` is the full text a click sends as the user's
 * next message. */
export interface FollowupSuggestion {
  label: string
  prompt: string
}

/** ui:followup_suggestions: the suggestions the server stored for a turn,
 * broadcast workspace-wide after the report was written. The array is always
 * present; `[]` means generated with nothing to suggest. */
export interface UIFollowupSuggestionsPayload {
  task_id: string
  followup_suggestions: FollowupSuggestion[]
}

/** ui:conversation: upsert the conversation (replace). Broadcast inside the
 * workspace only; the store keys conversations by id. */
export interface UIConversationPayload {
  conversation: Conversation
}

/** ui:comment: append one comment to the issue's timeline. Broadcast inside
 * the workspace only; the store merges by id (12-03-issue-as-thread). */
export interface UICommentPayload {
  workspace_id: string
  issue_id: string
  comment: Comment
}

/** One turn's transcript inside a conversation replay. */
export interface ConversationTurnMessages {
  provider?: string
  task_id: string
  status: string
  messages: Message[]
  /** The turn's prompt and how it ended (since 12-01): a turn that failed
   * before its first transcript row — a missing project root_path fails the
   * task before pi starts, so there is no user row either — arrives with
   * `messages: []` and only these fields to show. */
  prompt?: string
  failure_reason?: string
  error?: string
  /** This turn's attachments as the content-free view (since
   * 12-13-conversation-attachments): conversation tasks are not in the WS
   * snapshot, so the replay is where a historical turn's user bubble learns
   * its thumbnails / file chips. Absent when the turn had none. */
  context_files?: TaskContextFileView[]
  /** The turn's working directory; the desktop reads historical image
   * thumbnails from `<cwd>/.nontica/context/<task_id>/<path>`. Optional on the
   * TS side although a current server always sends it: an older server's
   * replay has no such field, and consumers treat a missing cwd as "no
   * thumbnails" (the image degrades to a file chip) rather than as an error. */
  cwd?: string
  /** Stored suggestions of this turn; omitted when it has none (never
   * generated OR generated-empty) — a missing field means nothing to show. */
  followup_suggestions?: FollowupSuggestion[]
}

/** GET /conversations/{id}/messages. Tail-first: the response holds the
 * LATEST rows up to the row cap; when truncated, `next_after` names the
 * earliest row that was returned — pass it back as ?after= to page strictly
 * OLDER-wards until truncated=false. */
export interface ConversationMessagesResponse {
  conversation_id: string
  tasks: ConversationTurnMessages[]
  truncated: boolean
  next_after?: string
}

/** Server → client, upstream only ping/subscribe allowed. */
export interface UISubscribePayload {
  task_id: string
  after_seq: number
}

export type UIServerFrame =
  | { type: typeof EventUISnapshot; payload: UISnapshotPayload }
  | { type: typeof EventUITask; payload: Task }
  | { type: typeof EventUIMessages; payload: UIMessagesPayload }
  | { type: typeof EventUIRuntime; payload: Runtime }
  | { type: typeof EventUIAgent; payload: Agent }
  | { type: typeof EventUIAgentDeleted; payload: UIAgentDeletedPayload }
  | { type: typeof EventUIIssue; payload: Issue }
  | { type: typeof EventUIIssueDeleted; payload: UIIssueDeletedPayload }
  | { type: typeof EventUIWorkspace; payload: UIWorkspacePayload }
  | { type: typeof EventUIWorkspaceDeleted; payload: UIWorkspaceDeletedPayload }
  | { type: typeof EventUIProject; payload: UIProjectPayload }
  | { type: typeof EventUIProjectDeleted; payload: UIProjectDeletedPayload }
  | { type: typeof EventUIConversation; payload: UIConversationPayload }
  | { type: typeof EventUIComment; payload: UICommentPayload }
  | { type: typeof EventUIFollowupSuggestions; payload: UIFollowupSuggestionsPayload }
  | { type: typeof EventUIContextUsage; payload: UIContextUsagePayload }
  | { type: typeof EventUICommands; payload: UICommandsPayload }
  | { type: typeof EventUIPing; payload?: unknown }

export type UIClientFrame =
  | { type: typeof EventUISubscribe; payload: UISubscribePayload }
  | { type: typeof EventUIPong; payload?: Record<string, never> }

/** Public execution_session projection. Engine-local thread handles stay private. */
export interface ExecutionSession {
  /** Server timestamp of the null usage sample committed with a restart. */
  context_reset_at?: string
  provider: string
  agent_id: string
  generation: number
  state: string
  runtime_id?: string
  bound_runtime_id?: string
  model?: string
  thinking_level?: string
  blocked_reason?: string
}
