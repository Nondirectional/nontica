// Human API client: write operations only — reads come from the WS snapshot
// and incremental frames (D2: zero HTTP polling).

import type { Agent, Issue, IssueDetail, IssueStatus, MCPServerConfig, Task } from '../../../shared/protocol'
import { tokenFromWsUrl } from '../../../shared/urls'

// --- last HTTP error tracker (drives the 401 connection banner) ---------------
// App-level chrome state, not server data: a tiny external store so the shell
// can useSyncExternalStore like the rest of its state.

let lastApiErrorStatus: number | null = null
const apiErrorListeners = new Set<() => void>()

/** Latest HumanApi HTTP failure status; null after a success. */
export function getLastApiErrorStatus(): number | null {
  return lastApiErrorStatus
}

export function subscribeApiErrors(fn: () => void): () => void {
  apiErrorListeners.add(fn)
  return () => {
    apiErrorListeners.delete(fn)
  }
}

function recordApiStatus(status: number | null): void {
  lastApiErrorStatus = status
  for (const fn of apiErrorListeners) fn()
}

/**
 * Forget the last HTTP error — called when the realtime client retargets
 * (new server / token), so a stale "token 无效" banner does not outlive the
 * configuration that caused it.
 */
export function resetApiErrorStatus(): void {
  recordApiStatus(null)
}

export interface CreateTaskContextFile {
  /** Relative path under <cwd>/.nontica/context/ */
  path: string
  content_base64: string
}

export interface CreateTaskInput {
  prompt: string
  cwd: string
  agent_id?: string
  model?: string
  thinking_level?: string
  priority?: number
  context_files?: CreateTaskContextFile[]
}

/** POST /api/issues. */
export interface CreateIssueInput {
  title: string
  description?: string
  cwd: string
  default_agent_id?: string
  context_files?: CreateTaskContextFile[]
}

/** POST /api/issues/{id}/runs: every field except prompt inherits the issue
 * when left empty; context_files replaces (does not merge with) the issue's. */
export interface CreateIssueRunInput {
  prompt: string
  agent_id?: string
  model?: string
  thinking_level?: string
  cwd?: string
  context_files?: CreateTaskContextFile[]
}

export interface UpdateIssueInput {
  title?: string
  description?: string
  default_agent_id?: string
  cwd?: string
  /** Only in_review→done|open and done→open are accepted (409 otherwise). */
  status?: IssueStatus
}

export interface CreateAgentInput {
  name: string
  model?: string
  thinking_level?: string
  runtime_id?: string
  max_concurrent_tasks?: number
  instruction?: string
  skills?: string[]
  mcp?: MCPServerConfig[]
  mcp_enabled?: boolean
  mcp_inherit_pi?: boolean
}

/** All optional: PATCH sends only what changed. Empty string clears a text
 * field or unbinds the runtime; omit the key to leave it unchanged. `skills`
 * and `mcp` replace the whole list when present; `[]` clears them. */
export interface UpdateAgentInput {
  name?: string
  model?: string
  thinking_level?: string
  runtime_id?: string
  max_concurrent_tasks?: number
  instruction?: string
  skills?: string[]
  mcp?: MCPServerConfig[]
  mcp_enabled?: boolean
  mcp_inherit_pi?: boolean
}

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export class HumanApi {
  /** Token provider — resolved per request from the supervisor wsUrl; null =
   * no Authorization header (local unauthenticated mode). */
  constructor(
    private readonly baseUrl: () => string | Promise<string>,
    private readonly token: () => string | Promise<string | null> = async () => null,
  ) {}

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const base = await this.baseUrl()
    const token = await this.token()
    const res = await fetch(`${base}${path}`, {
      ...init,
      headers: {
        'content-type': 'application/json',
        ...(token !== null && token !== '' ? { Authorization: `Bearer ${token}` } : {}),
        ...(init?.headers ?? {}),
      },
    })
    const body = (await res.json().catch(() => null)) as ({ error?: string } & Record<string, unknown>) | null
    if (!res.ok) {
      recordApiStatus(res.status)
      throw new ApiError(body?.error ?? `HTTP ${res.status}`, res.status)
    }
    recordApiStatus(null)
    return body as T
  }

  async createTask(input: CreateTaskInput): Promise<{ task_id: string }> {
    const body = await this.request<{ id: string }>('/api/tasks', {
      method: 'POST',
      body: JSON.stringify({
        prompt: input.prompt,
        cwd: input.cwd,
        agent_id: input.agent_id ?? '',
        model: input.model ?? '',
        thinking_level: input.thinking_level ?? '',
        priority: input.priority ?? 0,
        source: 'api',
        // Absent (not []) when there are no files: the server omits the
        // column and the response never echoes context_files for such tasks.
        ...(input.context_files !== undefined && input.context_files.length > 0
          ? { context_files: input.context_files }
          : {}),
      }),
    })
    return { task_id: body.id }
  }

  async cancelTask(taskId: string): Promise<void> {
    await this.request(`/api/tasks/${taskId}/cancel`, { method: 'POST', body: '{}' })
  }

  async steerTask(taskId: string, message: string): Promise<void> {
    await this.request(`/api/tasks/${taskId}/steer`, {
      method: 'POST',
      body: JSON.stringify({ message }),
    })
  }

  async listAgents(): Promise<Agent[]> {
    const body = await this.request<{ agents: Agent[] }>('/api/agents')
    return body.agents
  }

  /** 204 on success; 409 for the workspace agent or an agent with active tasks. */
  async deleteAgent(agentId: string): Promise<void> {
    await this.request(`/api/agents/${agentId}`, { method: 'DELETE' })
  }

  /** Create an issue; it starts 'open'. */
  async createIssue(input: CreateIssueInput): Promise<Issue> {
    return this.request<Issue>('/api/issues', {
      method: 'POST',
      body: JSON.stringify({
        title: input.title,
        description: input.description ?? '',
        cwd: input.cwd,
        default_agent_id: input.default_agent_id ?? '',
        ...(input.context_files !== undefined && input.context_files.length > 0
          ? { context_files: input.context_files }
          : {}),
      }),
    })
  }

  /** Start a run under an issue; the response is the queued task. */
  async createIssueRun(issueId: string, input: CreateIssueRunInput): Promise<Task> {
    return this.request<Task>(`/api/issues/${issueId}/runs`, {
      method: 'POST',
      body: JSON.stringify({
        prompt: input.prompt,
        agent_id: input.agent_id ?? '',
        model: input.model ?? '',
        thinking_level: input.thinking_level ?? '',
        cwd: input.cwd ?? '',
        ...(input.context_files !== undefined && input.context_files.length > 0
          ? { context_files: input.context_files }
          : {}),
      }),
    })
  }

  /** Issue plus its runs (oldest first), for the detail panel's timeline. */
  async getIssue(issueId: string): Promise<IssueDetail> {
    return this.request<IssueDetail>(`/api/issues/${issueId}`)
  }

  /** Partial update; only the keys present in `patch` are sent. */
  async updateIssue(issueId: string, patch: UpdateIssueInput): Promise<Issue> {
    return this.request<Issue>(`/api/issues/${issueId}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** 204 on success; 409 while the issue still has queued / dispatched / running runs. */
  async deleteIssue(issueId: string): Promise<void> {
    await this.request(`/api/issues/${issueId}`, { method: 'DELETE' })
  }

  /** Create an agent. Empty-string optional fields are sent as empty strings:
   * the server stores them as NULL (= inherit runtime defaults). */
  async createAgent(input: CreateAgentInput): Promise<Agent> {
    return this.request<Agent>('/api/agents', { method: 'POST', body: JSON.stringify(input) })
  }

  /** Partial update: only the keys present in `patch` are sent, matching the
   * server's pointer semantics (absent = unchanged, '' = clear / unbind). */
  async updateAgent(agentId: string, patch: UpdateAgentInput): Promise<Agent> {
    return this.request<Agent>(`/api/agents/${agentId}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** Idempotent bootstrap of the workspace agent: 200 with the existing row,
   * 201 after creating it (the server also broadcasts ui:agent then). */
  async bootstrapNino(): Promise<Agent> {
    return this.request<Agent>('/api/agents/nino', { method: 'POST', body: '{}' })
  }
}

/** Singleton bound to the supervisor-provided URLs; Bearer token is derived
 * from the wsUrl query (same channel the WS client uses — no new plaintext
 * path). */
let api: HumanApi | null = null

export function getApi(): HumanApi {
  if (!api) {
    api = new HumanApi(
      async () => {
        const status = await window.nontica.getStatus()
        return status.httpUrl
      },
      async () => {
        const status = await window.nontica.getStatus()
        return tokenFromWsUrl(status.wsUrl)
      },
    )
  }
  return api
}
