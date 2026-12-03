// Human API client: write operations only — reads come from the WS snapshot
// and incremental frames (D2: zero HTTP polling).
//
// Every entity path is workspace-scoped since 11-29-workspace-project: the
// client carries the current workspace id and prefixes /api/workspaces/<wid>/…
// via wsPath(). Only /api/workspaces itself (list / create) is unscoped.

import type {
  Agent,
  AutoRunConfig,
  Comment,
  Conversation,
  ConversationMessagesResponse,
  Issue,
  IssueDetail,
  IssueStatus,
  MCPServerConfig,
  Project,
  Task,
  Workspace,
} from '../../../shared/protocol'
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
  /** Required: cwd is derived server-side from the project's root_path. */
  project_id: string
  agent_id?: string
  model?: string
  thinking_level?: string
  priority?: number
  context_files?: CreateTaskContextFile[]
}

/** POST /api/workspaces/{wid}/issues. */
export interface CreateIssueInput {
  title: string
  description?: string
  /** Required: cwd is derived server-side from the project's root_path. */
  project_id: string
  default_agent_id?: string
  context_files?: CreateTaskContextFile[]
}

/** POST /api/workspaces/{wid}/issues/{id}/comments: append one timeline
 * entry. body is the comment text (a leading '/note ' is stripped by the
 * server = record-only); when notify is false (or no agent is available)
 * the comment is recorded without triggering a run; otherwise a run is
 * queued (or coalesced into the queued run / steered into the live one). */
export interface CreateCommentInput {
  body: string
  agent_id?: string
  model?: string
  thinking_level?: string
  /** false → record only, never trigger a run (「仅记录」). */
  notify?: boolean
  /** Unused by the composer today; reserved for threaded replies. */
  parent_id?: string
}

export interface UpdateIssueInput {
  title?: string
  description?: string
  default_agent_id?: string
  /** Auto-advance during configured idle windows; only affects future
   *  scheduling (an in-flight run is untouched). */
  auto_run?: boolean
  /** Only in_progress→open (refused with 409 while the issue has an active
   *  run), in_review→done|open and done→open are accepted (409 otherwise). */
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
  extensions_inherit_pi?: boolean
  followup_suggestions?: boolean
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
  extensions_inherit_pi?: boolean
  followup_suggestions?: boolean
}

export interface CreateProjectInput {
  name: string
  /** Absolute; the server normalises it and never stats the filesystem. */
  root_path: string
  default_agent_id?: string
  instruction?: string
  /** Replaces the whole list; omit (or []) for none. */
  context_files?: CreateTaskContextFile[]
}

/** All optional: PATCH sends only what changed. `default_agent_id: ''` clears
 * (server-side UnsetDefaultAgent); a `context_files` key present = replace
 * the whole list (`[]` clears). */
export interface UpdateProjectInput {
  name?: string
  root_path?: string
  default_agent_id?: string
  instruction?: string
  context_files?: CreateTaskContextFile[]
}

/** PATCH /api/workspaces/{id}: every field is optional; `auto_run_config`
 *  replaces the whole config when present. */
export interface UpdateWorkspaceInput {
  name?: string
  auto_run_config?: AutoRunConfig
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
    /** Current workspace id: prefixes every entity path. Set at construction
     * or via setWorkspaceId when the user switches. */
    private workspaceId: string | null = null,
  ) {}

  setWorkspaceId(workspaceId: string): void {
    this.workspaceId = workspaceId
  }

  getWorkspaceId(): string | null {
    return this.workspaceId
  }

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
    if (body === null && res.status !== 204) {
      // 2xx (other than 204 No Content) with an unparsable / empty body: fail
      // loudly instead of handing the caller a null it dereferences
      // (`body.workspaces`).
      throw new ApiError(`HTTP ${res.status}: 响应为空或不是 JSON`, res.status)
    }
    return body as T
  }

  /** /api/workspaces/<wid>/… — throws when no workspace is selected yet. */
  private wsPath(suffix: string): string {
    if (this.workspaceId === null || this.workspaceId === '') {
      throw new ApiError('未选择 workspace', 0)
    }
    return `/api/workspaces/${this.workspaceId}${suffix}`
  }

  // --- workspace (unscoped) -----------------------------------------------------

  async listWorkspaces(): Promise<Workspace[]> {
    const body = await this.request<{ workspaces: Workspace[] }>('/api/workspaces')
    return body.workspaces
  }

  async createWorkspace(name: string): Promise<Workspace> {
    return this.request<Workspace>('/api/workspaces', {
      method: 'POST',
      body: JSON.stringify({ name }),
    })
  }

  /** 204 on success; 409 while the workspace still has active tasks. */
  async deleteWorkspace(workspaceId: string): Promise<void> {
    await this.request(`/api/workspaces/${workspaceId}`, { method: 'DELETE' })
  }

  /** PATCH /api/workspaces/{id}: fields present in the input replace their
   *  stored value; `auto_run_config` replaces the whole config. */
  async updateWorkspace(workspaceId: string, input: UpdateWorkspaceInput): Promise<Workspace> {
    return this.request<Workspace>(`/api/workspaces/${workspaceId}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
    })
  }

  // --- workspace-scoped entities ------------------------------------------------

  async createTask(input: CreateTaskInput): Promise<{ task_id: string }> {
    const body = await this.request<{ id: string }>(this.wsPath('/tasks'), {
      method: 'POST',
      body: JSON.stringify({
        prompt: input.prompt,
        project_id: input.project_id,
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
    await this.request(this.wsPath(`/tasks/${taskId}/cancel`), { method: 'POST', body: '{}' })
  }

  /** Task list; archived=1 → archived only (archived_at DESC), archived=0 →
   * active only, absent → all. Server caps limit at 500. */
  async listTasks(opts?: { archived?: boolean; limit?: number }): Promise<Task[]> {
    const params = new URLSearchParams()
    if (opts?.archived !== undefined) params.set('archived', opts.archived ? '1' : '0')
    if (opts?.limit !== undefined) params.set('limit', String(opts.limit))
    const query = params.size > 0 ? `?${params.toString()}` : ''
    const body = await this.request<{ tasks: Task[] }>(this.wsPath(`/tasks${query}`))
    return body.tasks
  }

  /** Delete = archive. 204 on success; 409 while the task is not terminal
   * (cancel it first). Idempotent: 204 again on an already archived task. */
  async archiveTask(taskId: string): Promise<void> {
    await this.request(this.wsPath(`/tasks/${taskId}`), { method: 'DELETE' })
  }

  /** Un-archive. 200 with the task JSON; 404 when it is not archived. */
  async restoreTask(taskId: string): Promise<Task> {
    return this.request<Task>(this.wsPath(`/tasks/${taskId}/restore`), {
      method: 'POST',
      body: '{}',
    })
  }

  async steerTask(taskId: string, message: string): Promise<void> {
    await this.request(this.wsPath(`/tasks/${taskId}/steer`), {
      method: 'POST',
      body: JSON.stringify({ message }),
    })
  }

  async listAgents(): Promise<Agent[]> {
    const body = await this.request<{ agents: Agent[] }>(this.wsPath('/agents'))
    return body.agents
  }

  /** 204 on success; 409 for the workspace agent or an agent with active tasks. */
  async deleteAgent(agentId: string): Promise<void> {
    await this.request(this.wsPath(`/agents/${agentId}`), { method: 'DELETE' })
  }

  /** Create an issue; it starts 'open'. cwd derives from the project. */
  async createIssue(input: CreateIssueInput): Promise<Issue> {
    return this.request<Issue>(this.wsPath('/issues'), {
      method: 'POST',
      body: JSON.stringify({
        title: input.title,
        description: input.description ?? '',
        project_id: input.project_id,
        default_agent_id: input.default_agent_id ?? '',
        ...(input.context_files !== undefined && input.context_files.length > 0
          ? { context_files: input.context_files }
          : {}),
      }),
    })
  }

  /** Append one comment to the issue's timeline; 201 with the stored row.
   * The response's dispatch field says how the server dispatched it (none =
   * record-only). The timeline lives in the store afterwards (ui:comment
   * frames + getIssue's comments). */
  async createComment(issueId: string, input: CreateCommentInput): Promise<Comment> {
    return this.request<Comment>(this.wsPath(`/issues/${issueId}/comments`), {
      method: 'POST',
      body: JSON.stringify({
        body: input.body,
        agent_id: input.agent_id ?? '',
        model: input.model ?? '',
        thinking_level: input.thinking_level ?? '',
        notify: input.notify ?? true,
        ...(input.parent_id !== undefined ? { parent_id: input.parent_id } : {}),
      }),
    })
  }

  /** The issue's comment timeline, ascending by created_at. after = only
   * rows created strictly after that RFC3339 timestamp (pagination); the
   * server caps limit at 500. */
  async listComments(issueId: string, opts?: { after?: string; limit?: number }): Promise<Comment[]> {
    const params = new URLSearchParams()
    if (opts?.after !== undefined) params.set('after', opts.after)
    if (opts?.limit !== undefined) params.set('limit', String(opts.limit))
    const query = params.size > 0 ? `?${params.toString()}` : ''
    const body = await this.request<{ comments: Comment[] }>(this.wsPath(`/issues/${issueId}/comments${query}`))
    return body.comments
  }

  /** Issue plus its runs (oldest first) plus its comment timeline, for the
   * detail panel. comments is absent from older servers → []. */
  async getIssue(issueId: string): Promise<IssueDetail> {
    return this.request<IssueDetail>(this.wsPath(`/issues/${issueId}`))
  }

  /** Partial update; only the keys present in `patch` are sent. */
  async updateIssue(issueId: string, patch: UpdateIssueInput): Promise<Issue> {
    return this.request<Issue>(this.wsPath(`/issues/${issueId}`), {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** 204 on success; 409 while the issue still has queued / dispatched / running runs. */
  async deleteIssue(issueId: string): Promise<void> {
    await this.request(this.wsPath(`/issues/${issueId}`), { method: 'DELETE' })
  }

  /** Create an agent. Empty-string optional fields are sent as empty strings:
   * the server stores them as NULL (= inherit runtime defaults). */
  async createAgent(input: CreateAgentInput): Promise<Agent> {
    return this.request<Agent>(this.wsPath('/agents'), { method: 'POST', body: JSON.stringify(input) })
  }

  /** Partial update: only the keys present in `patch` are sent, matching the
   * server's pointer semantics (absent = unchanged, '' = clear / unbind). */
  async updateAgent(agentId: string, patch: UpdateAgentInput): Promise<Agent> {
    return this.request<Agent>(this.wsPath(`/agents/${agentId}`), {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** Idempotent bootstrap of this workspace's agent: 200 with the existing
   * row, 201 after creating it (the server also broadcasts ui:agent then). */
  async bootstrapNino(): Promise<Agent> {
    return this.request<Agent>(this.wsPath('/agents/nino'), { method: 'POST', body: '{}' })
  }

  // --- projects (workspace-scoped) -----------------------------------------------

  async listProjects(): Promise<Project[]> {
    const body = await this.request<{ projects: Project[] }>(this.wsPath('/projects'))
    return body.projects
  }

  async createProject(input: CreateProjectInput): Promise<Project> {
    return this.request<Project>(this.wsPath('/projects'), {
      method: 'POST',
      body: JSON.stringify({
        name: input.name,
        root_path: input.root_path,
        default_agent_id: input.default_agent_id ?? '',
        instruction: input.instruction ?? '',
        ...(input.context_files !== undefined && input.context_files.length > 0
          ? { context_files: input.context_files }
          : {}),
      }),
    })
  }

  /** Partial update: only the keys present in `patch` are sent. The server's
   * pointer semantics: absent = unchanged, default_agent_id '' = clear, a
   * present context_files key replaces the whole list ([] clears). */
  async updateProject(projectId: string, patch: UpdateProjectInput): Promise<Project> {
    return this.request<Project>(this.wsPath(`/projects/${projectId}`), {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** 204 on success; 409 while the project still has active tasks. */
  async deleteProject(projectId: string): Promise<void> {
    await this.request(this.wsPath(`/projects/${projectId}`), { method: 'DELETE' })
  }

  // --- conversations (workspace-scoped; turns are tasks) -----------------------

  /** Conversations, most recently active first. archived=1 → archived only
   * (archived_at DESC); archived=0/absent → active only. Server caps limit at
   * conversationListMax (200). */
  async listConversations(projectId?: string, opts?: { archived?: boolean; limit?: number }): Promise<Conversation[]> {
    const params = new URLSearchParams()
    if (projectId) params.set('project_id', projectId)
    if (opts?.archived !== undefined) params.set('archived', opts.archived ? '1' : '0')
    if (opts?.limit !== undefined) params.set('limit', String(opts.limit))
    const query = params.size > 0 ? `?${params.toString()}` : ''
    const body = await this.request<{ conversations: Conversation[] }>(this.wsPath(`/conversations${query}`))
    return body.conversations
  }

  /** project_id null creates a project-less (workspace) conversation. */
  async createConversation(input: { project_id: string | null; agent_id?: string; title?: string }): Promise<Conversation> {
    return this.request<Conversation>(this.wsPath('/conversations'), {
      method: 'POST',
      body: JSON.stringify({
        project_id: input.project_id,
        agent_id: input.agent_id ?? '',
        title: input.title ?? '',
      }),
    })
  }

  async getConversation(conversationId: string): Promise<Conversation> {
    return this.request<Conversation>(this.wsPath(`/conversations/${conversationId}`))
  }

  async updateConversation(conversationId: string, patch: { title: string }): Promise<Conversation> {
    return this.request<Conversation>(this.wsPath(`/conversations/${conversationId}`), {
      method: 'PATCH',
      body: JSON.stringify(patch),
    })
  }

  /** Delete = archive. 204 on success; 409 while a turn is still active. */
  async archiveConversation(conversationId: string): Promise<void> {
    await this.request(this.wsPath(`/conversations/${conversationId}`), { method: 'DELETE' })
  }

  /** Un-archive. 200 with the conversation JSON; 404 when it is not archived. */
  async restoreConversation(conversationId: string): Promise<Conversation> {
    return this.request<Conversation>(this.wsPath(`/conversations/${conversationId}/restore`), {
      method: 'POST',
      body: '{}',
    })
  }

  /** One message = one task turn. 409 "conversation is busy" while the
   * previous turn is still queued / running. */
  async sendMessage(conversationId: string, input: { prompt: string; model?: string; thinking_level?: string }): Promise<Task> {
    return this.request<Task>(this.wsPath(`/conversations/${conversationId}/messages`), {
      method: 'POST',
      body: JSON.stringify({ prompt: input.prompt, model: input.model ?? '', thinking_level: input.thinking_level ?? '' }),
    })
  }

  /** Replay a conversation's transcript, latest window first. `after` = the
   * previous page's next_after: fetch strictly OLDER rows (truncated pages
   * chain older-wards until truncated=false). */
  async conversationMessages(conversationId: string, after?: string): Promise<ConversationMessagesResponse> {
    const query = after ? `?after=${encodeURIComponent(after)}` : ''
    return this.request<ConversationMessagesResponse>(this.wsPath(`/conversations/${conversationId}/messages${query}`))
  }
}

/** Singleton bound to the supervisor-provided URLs; Bearer token is derived
 * from the wsUrl query (same channel the WS client uses — no new plaintext
 * path). The workspace id is set by the ws client on every snapshot /
 * switch; before the first selection entity calls fail fast with a local
 * ApiError instead of hitting a workspace-less URL. */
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
