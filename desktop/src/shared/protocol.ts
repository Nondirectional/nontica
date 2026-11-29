// Wire types for the human-side API and the /api/ws push channel.
//
// Every field is copied from the Go response DTOs in
// internal/handler/handler.go (the JSON tags are the contract) and the ui:*
// frame payloads in internal/protocol/messages.go. Optional omitempty fields
// are `| null` or optional here; absent and null are treated the same way by
// the store.

// --- human API DTOs -----------------------------------------------------------

export interface Agent {
  id: string
  name: string
  /** 身份：服务端拥有的 agent（目前只有工作区 agent 'nino'），普通 agent 省略。 */
  system_key?: string
  provider: string
  model?: string | null
  thinking_level?: string | null
  instruction?: string
  runtime_id?: string | null
  max_concurrent_tasks: number
  /** Extra `--skill` paths handed to pi (absolute on the runtime). `[]` = none;
   * the agent still gets pi's auto-discovered user and repo skills. */
  skills: string[]
  /** MCP servers for this agent. `[]` = none. */
  mcp: MCPServerConfig[]
  /** Gate for `mcp`: the daemon only connects servers when this is true. */
  mcp_enabled: boolean
  /** Inherit the runtime user's Pi MCP config: the daemon starts pi without
   * `--no-mcp`, so pi loads ~/.pi/agent/mcp.json and the trusted task dir's
   * .pi/mcp.json itself. Independent of `mcp` / `mcp_enabled` and can
   * coexist with them. */
  mcp_inherit_pi: boolean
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

/** One model a runtime's pi reports via RPC get_available_models (mirrors Go protocol.RuntimeModel).
 * The pi --model selector for it is `${provider}/${id}`. */
export interface RuntimeModel {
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
  id: string
  daemon_id: string
  provider: string
  device_name?: string | null
  cli_version?: string | null
  status: string
  last_seen_at?: string | null
  max_concurrent_tasks: number
  created_at: string
  /** pi 模型列表，由 daemon 探测后随 ui:runtime 上报；[] = 未知 */
  models?: RuntimeModel[]
}

/** A task-level context file as echoed by the API: path under <cwd>/.nontica/context/ and decoded size. */
export interface TaskContextFileView {
  path: string
  size: number
}

export interface Task {
  id: string
  agent_id: string
  runtime_id?: string | null
  source: string
  status: string
  priority: number
  prompt: string
  cwd: string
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
export type IssueStatus = 'open' | 'in_progress' | 'in_review' | 'done'

/**
 * A human-written request; every task created under it is one run. Status is
 * derived on the server from run transitions — only in_review→done|open and
 * done→open may be set by a PATCH.
 */
export interface Issue {
  id: string
  title: string
  description: string
  status: IssueStatus
  default_agent_id?: string | null
  cwd: string
  context_files?: TaskContextFileView[]
  created_at: string
  updated_at: string
}

/** GET /api/issues/{id}: the issue plus its runs in creation order. */
export interface IssueDetail extends Issue {
  runs: Task[]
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
export const EventUIPing = 'ui:ping'
export const EventUIPong = 'ui:pong'
export const EventUISubscribe = 'ui:subscribe'

export interface UISnapshotPayload {
  tasks: Task[]
  runtimes: Runtime[]
  agents: Agent[]
  /** Absent from servers older than 004_issue; the store treats it as []. */
  issues?: Issue[]
}

/** ui:agent_deleted: drop the agent from the map. Separate from ui:agent (upsert = replace). */
export interface UIAgentDeletedPayload {
  id: string
}

/** ui:issue_deleted: drop the issue from the map. */
export interface UIIssueDeletedPayload {
  id: string
}

export interface UIMessagesPayload {
  task_id: string
  messages: Message[]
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
  | { type: typeof EventUIPing; payload?: unknown }

export type UIClientFrame =
  | { type: typeof EventUISubscribe; payload: UISubscribePayload }
  | { type: typeof EventUIPong; payload?: Record<string, never> }
