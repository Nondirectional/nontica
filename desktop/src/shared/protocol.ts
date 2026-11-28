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
  provider: string
  model?: string | null
  thinking_level?: string | null
  instruction?: string
  runtime_id?: string | null
  max_concurrent_tasks: number
  created_at: string
  updated_at: string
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

// --- ws frame envelope --------------------------------------------------------

export const EventUISnapshot = 'ui:snapshot'
export const EventUITask = 'ui:task'
export const EventUIMessages = 'ui:messages'
export const EventUIRuntime = 'ui:runtime'
export const EventUIAgent = 'ui:agent'
export const EventUIAgentDeleted = 'ui:agent_deleted'
export const EventUIPing = 'ui:ping'
export const EventUIPong = 'ui:pong'
export const EventUISubscribe = 'ui:subscribe'

export interface UISnapshotPayload {
  tasks: Task[]
  runtimes: Runtime[]
  agents: Agent[]
}

/** ui:agent_deleted: drop the agent from the map. Separate from ui:agent (upsert = replace). */
export interface UIAgentDeletedPayload {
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
  | { type: typeof EventUIPing; payload?: unknown }

export type UIClientFrame =
  | { type: typeof EventUISubscribe; payload: UISubscribePayload }
  | { type: typeof EventUIPong; payload?: Record<string, never> }
