// RealtimeStore: single source of truth for tasks / messages / runtimes /
// agents / issues / workspaces / projects, fed by the WS client. Built for
// useSyncExternalStore: snapshots are cached per-key and only recomputed when
// the underlying revision changes, so selectors return stable references
// across unrelated updates (design §3.1).

import type {
  Agent,
  CommandInfo,
  Comment,
  ContextUsageSample,
  Conversation,
  FollowupSuggestion,
  Issue,
  IssueContextUsageSample,
  Message,
  Project,
  Runtime,
  Task,
  UIContextUsagePayload,
  Workspace,
} from '../../../shared/protocol'
import { normaliseAutoRunConfig } from '../lib/autoRun'

export type WsState = 'connecting' | 'open' | 'reconnecting'

const ACTIVE_STATUSES = new Set(['dispatched', 'running'])

/** Epoch microseconds of an RFC3339 stamp（context-usage 的 sampled_at、命令目录的
 *  fetched_at）。无法解析的时间戳按 -Infinity 处理：它永远「不比别人新」，所以既
 *  不会覆盖真实数据，也不会因为一条脏 stamp 把去旧逻辑整个短路。 */
export function stampMicros(stamp: string): number {
  const ms = Date.parse(stamp)
  if (Number.isNaN(ms)) return Number.NEGATIVE_INFINITY
  // Date.parse truncates PostgreSQL timestamps. A null reset sample and
  // the previous generation's final sample can share a millisecond.
  const micros = /\.\d{3}(\d{1,3})/.exec(stamp)?.[1] ?? ''
  return ms * 1000 + Number(micros.padEnd(3, '0'))
}

/** Store key of a conversation's context-window sample: a conversation owns
 *  exactly one pi session (conversation-<id>.jsonl). */
export function conversationUsageKey(conversationId: string): string {
  return `conversation:${conversationId}`
}

/** Store key of an issue's sample for one agent: an issue's pi sessions are per
 *  agent (issue.session_ref), so the two together identify the session. */
export function issueUsageKey(issueId: string, agentId: string): string {
  return `issue:${issueId}:${agentId}`
}

/** Provider/runtime isolation for a command catalog. Pi without a known
 *  runtime keeps the legacy key so older servers/tests and offline legacy
 *  sessions retain the pre-12-17 behaviour. */
export function commandCatalogKey(
  baseKey: string,
  provider: 'pi' | 'codex' = 'pi',
  runtimeId = '',
  cwd = '',
): string {
  const runtime = runtimeId.trim()
  const directory = cwd.trim()
  if (provider === 'pi' && runtime === '' && directory === '') return baseKey
  return `${baseKey}|${provider}|${runtime}|${encodeURIComponent(directory)}`
}

/** 一个 (对话 / issue+agent) 键下缓存的 pi 命令目录
 *  （12-13-composer-slash-commands）。它是一份「服务端探测结果」的镜像：
 *  REST 首屏与 ui:commands 帧都写进来，组件按 key 取。
 *
 *  `fetchedAt === ''` = 还没有任何探测结果（占位记录，由 setCommandLoading 创建）；
 *  消费者用它区分「从没读到过」（菜单显示「未能读取 pi 命令」）与「读到了但空」。 */
export interface CommandCatalog {
  commands: CommandInfo[]
  /** daemon 探测完成的服务端时间戳（RFC3339）；'' = 从未探测。 */
  fetchedAt: string
  runtimeId: string
  /** Effective directory the daemon probed (an Issue keeps its frozen cwd). */
  cwd?: string
  piVersion: string
  /** Legacy frames omitted this field and were always Pi. */
  provider?: 'pi' | 'codex'
  /** 探测是否在途（由 features/composer/command-requests.ts 驱动，不是服务端数据）。 */
  loading: boolean
}

/** True when a task should float to the top of the list. */
export function isTaskActive(t: Task): boolean {
  if (ACTIVE_STATUSES.has(t.status)) return true
  // cancel-requested rows are still active until the daemon acks.
  return t.status === 'queued' && typeof t.cancel_requested_at === 'string' && t.cancel_requested_at !== ''
}

/**
 * Deterministic list order (design R3): active tasks first, then newest
 * created_at wins. Pure + stable so tests can assert exact orderings.
 */
export function sortTasks(tasks: Task[]): Task[] {
  return [...tasks].sort((a, b) => {
    const aa = isTaskActive(a) ? 0 : 1
    const bb = isTaskActive(b) ? 0 : 1
    if (aa !== bb) return aa - bb
    // Newest first; string compare works for RFC3339 timestamps.
    const t = b.created_at.localeCompare(a.created_at)
    return t !== 0 ? t : a.id.localeCompare(b.id)
  })
}

/**
 * Merge one batch of messages into an existing seq-sorted list. Same seq →
 * the NEW row wins (idempotent overwrite, design §3.1). Result is strictly
 * ascending by seq with no duplicates.
 */
export function mergeMessages(existing: Message[], incoming: Message[]): Message[] {
  if (incoming.length === 0) return existing
  const bySeq = new Map<number, Message>()
  for (const m of existing) bySeq.set(m.seq, m)
  for (const m of incoming) bySeq.set(m.seq, m)
  const merged = [...bySeq.values()]
  merged.sort((a, b) => a.seq - b.seq)
  return merged
}

/** Max seq in a message list, or null when empty. */
export function maxSeq(messages: Message[]): number | null {
  if (messages.length === 0) return null
  return messages[messages.length - 1]?.seq ?? null
}

/** Deterministic comment order: created_at ascending (timeline order), id as
 * the tiebreak. Pure + stable, like sortTasks. */
export function sortComments(comments: Comment[]): Comment[] {
  return [...comments].sort((a, b) => {
    const t = a.created_at.localeCompare(b.created_at)
    return t !== 0 ? t : a.id.localeCompare(b.id)
  })
}

/** Merge one batch of comments into an existing timeline: id dedupe (the NEW
 * row wins, idempotent overwrite like mergeMessages), then ascending by
 * created_at. Pure + copy-on-write (returns the same array when incoming is
 * empty). */
export function mergeComments(existing: Comment[], incoming: Comment[]): Comment[] {
  if (incoming.length === 0) return existing
  const byId = new Map<string, Comment>()
  for (const c of existing) byId.set(c.id, c)
  for (const c of incoming) byId.set(c.id, c)
  return sortComments([...byId.values()])
}

/** Issue list order: still being worked on first (open / in_progress), then
 *  awaiting review, then closed; cancelled sinks last. Newest updated_at wins
 *  inside a group. */
const ISSUE_RANK: Record<Issue['status'], number> = { open: 0, in_progress: 0, in_review: 1, done: 2, cancelled: 3 }

/** Deterministic issue ordering (pure + stable, like sortTasks). */
export function sortIssues(issues: Issue[]): Issue[] {
  return [...issues].sort((a, b) => {
    const ra = ISSUE_RANK[a.status] ?? 0
    const rb = ISSUE_RANK[b.status] ?? 0
    if (ra !== rb) return ra - rb
    const t = b.updated_at.localeCompare(a.updated_at)
    return t !== 0 ? t : a.id.localeCompare(b.id)
  })
}

/** Deterministic project order: newest created_at first (mirrors the server's
 * ORDER BY), id as the tiebreak. Pure + stable. */
export function sortProjects(projects: Project[]): Project[] {
  return [...projects].sort((a, b) => {
    const t = b.created_at.localeCompare(a.created_at)
    return t !== 0 ? t : a.id.localeCompare(b.id)
  })
}

/**
 * localStorage keys of the selected workspace. The store owns persistence so
 * every consumer (switcher, ws client) reads one value.
 *
 * Scoped per server since 12-01 (remote mode): a workspace id is only
 * meaningful on the server that issued it. The old unscoped key survives as
 * the「last server」slot so an upgrade keeps its selection; every write also
 * lands under `WORKSPACE_STORAGE_KEY:<scope>` so local ↔ remote flips do not
 * replay the other server's id (a 404 socket loop that read as 「无法连接」).
 */
export const WORKSPACE_STORAGE_KEY = 'nontica.workspace_id'
export const WORKSPACE_STORAGE_SCOPE_SEP = ':'

function scopedWorkspaceKey(scope: string): string {
  return scope === '' ? WORKSPACE_STORAGE_KEY : WORKSPACE_STORAGE_KEY + WORKSPACE_STORAGE_SCOPE_SEP + scope
}

function readStoredWorkspaceId(scope: string): string | null {
  try {
    const scoped = scope === '' ? null : window.localStorage.getItem(scopedWorkspaceKey(scope))
    const raw = scoped ?? window.localStorage.getItem(WORKSPACE_STORAGE_KEY)
    return raw !== null && raw !== '' ? raw : null
  } catch {
    return null
  }
}

function writeStoredWorkspaceId(id: string | null, scope: string): void {
  try {
    if (id === null) {
      window.localStorage.removeItem(WORKSPACE_STORAGE_KEY)
      if (scope !== '') window.localStorage.removeItem(scopedWorkspaceKey(scope))
      return
    }
    window.localStorage.setItem(WORKSPACE_STORAGE_KEY, id)
    if (scope !== '') window.localStorage.setItem(scopedWorkspaceKey(scope), id)
  } catch {
    // storage unavailable (tests / privacy mode): selection stays in-memory
  }
}

interface StoreShape {
  tasks: Map<string, Task>
  messagesByTask: Map<string, Message[]>
  /** Follow-up suggestions per turn (ui:followup_suggestions + replay seed).
   * Workspace-scoped through the turn's task, like messagesByTask. */
  followupSuggestions: Map<string, FollowupSuggestion[]>
  /** Turns whose suggestions the client waits for locally: absolute deadline
   * (epoch ms) of the pending skeleton (design §6). Cleared by the event,
   * the deadline, a workspace switch or reset. */
  followupPending: Map<string, number>
  runtimes: Map<string, Runtime>
  agents: Map<string, Agent>
  issues: Map<string, Issue>
  /** Workspace rows across the server (global ui:workspace frames). */
  workspaces: Map<string, Workspace>
  /** Projects of all workspaces (global ui:project frames); consumers filter
   * by currentWorkspaceId. */
  projects: Map<string, Project>
  /** The workspace the WS client is connected to; persisted to localStorage. */
  currentWorkspaceId: string | null
  wsState: WsState
  /** True once a socket reached 'open' since the last target change —
   * distinguishes "server down" (never opened) from "connection dropped". */
  wsEverOpened: boolean
  /** Selected issue in the Issues view. */
  selectedIssueId: string | null
  /** Selected agent in the Agents view（master-detail 左侧列表）。
   *  applySnapshot（重连对账）不清它——与 issue / conversation 的选择一致，
   *  重连不该把用户踢回第一行；行被删时由 removeAgent 清掉，其余情况由
   *  页面派生回落兜底。 */
  selectedAgentId: string | null
  /** Selected project in the Projects view（master-detail 左侧列表，
   *  12-10-projects-master-detail）。规则与 selectedAgentId 完全一致：
   *  applySnapshot（重连对账）不清，removeProject / setCurrentWorkspace
   *  清，其余情况由页面派生回落兜底。 */
  selectedProjectId: string | null
  /** Conversations of the current workspace (ui:conversation upserts + REST
   * loads); not part of ui:snapshot, so a workspace switch clears them. */
  conversations: Map<string, Conversation>
  /** Comment timeline per issue (ui:comment upserts + the getIssue load,
   * merged). Workspace-scoped through the issue; not part of ui:snapshot, so
   * a workspace switch clears it (12-03-issue-as-thread). */
  commentsByIssue: Map<string, Comment[]>
  /** Stored context-window samples by key (see conversationUsageKey /
   *  issueUsageKey). Not part of ui:snapshot: REST replay carries the last
   *  stored sample for the first paint and ui:context_usage keeps it live. */
  contextUsage: Map<string, ContextUsageSample>
  /** pi 命令目录，键与 contextUsage 完全相同（同一个会话 = 同一条命令目录，
   *  12-13-composer-slash-commands）。同样不进 ui:snapshot：首屏走 REST，
   *  ui:commands 帧只负责刷新；探测在途的 loading 位也在里面（占位记录）。 */
  commandsByKey: Map<string, CommandCatalog>
  selectedConversationId: string | null
  /** True once the user explicitly closed the detail pane; IssuesPage then
   *  stops falling back to the first row. Cleared by selectIssue(id)/openIssue. */
  issueDetailClosed: boolean
  logOpen: boolean
  /** Which main view App renders; 'agents' shows the agent settings page,
   * 'issues' the issue list + detail, 'projects' the project management
   * page, 'conversations' the chat view. The dedicated tasks view is gone
   * (12-03-remove-tasks-view): a run's details expand in place inside the
   * issue timeline's RunBlocks. 'settings' is the 设置页（master-detail，
   * 12-10-settings-master-detail）：它不依赖 workspace、在画布分支里先于
   * onboarding 渲染（远程模式 token 失效时的唯一自救入口）。 */
  view: AppView
}

export type AppView = 'issues' | 'projects' | 'agents' | 'conversations' | 'settings'

const initialState: StoreShape = {
  tasks: new Map(),
  messagesByTask: new Map(),
  followupSuggestions: new Map(),
  followupPending: new Map(),
  runtimes: new Map(),
  agents: new Map(),
  issues: new Map(),
  workspaces: new Map(),
  projects: new Map(),
  currentWorkspaceId: null,
  wsState: 'connecting',
  wsEverOpened: false,
  selectedIssueId: null,
  selectedAgentId: null,
  selectedProjectId: null,
  conversations: new Map(),
  commentsByIssue: new Map(),
  contextUsage: new Map(),
  commandsByKey: new Map(),
  selectedConversationId: null,
  issueDetailClosed: false,
  logOpen: false,
  view: 'issues',
}

export class RealtimeStore {
  /** The persisted workspace id is read per instance (and per reset), not
   *  once at module load: a store created after the selection was written
   *  must still see it. */
  /** The server the selection belongs to ('' until the first status lands).
   * See WORKSPACE_STORAGE_KEY for why persistence is scoped per server. */
  private serverScope = ''
  private state: StoreShape = { ...initialState, currentWorkspaceId: readStoredWorkspaceId('') }
  private listeners = new Set<() => void>()
  /**
   * Cached selector results keyed by selector name. Each key records the
   * sub-revision of the collection it reads, so an update to one collection
   * (e.g. runtimes) does not invalidate another's cached array (design §3.1:
   * stable references for unrelated updates).
   */
  private cache = new Map<string, { rev: number | readonly number[]; value: unknown }>()
  private revs = {
    tasks: 0,
    task: 0,
    messages: 0,
    followup: 0,
    runtimes: 0,
    agents: 0,
    agentSelection: 0,
    projectSelection: 0,
    issues: 0,
    conversations: 0,
    comments: 0,
    conversation: 0,
    contextUsage: 0,
    commands: 0,
    workspaces: 0,
    projects: 0,
    currentWorkspace: 0,
    online: 0,
    snapshot: 0,
  }

  private revisionBump(): void {
    for (const fn of this.listeners) fn()
  }

  private bump(...kinds: (keyof typeof this.revs)[]): void {
    for (const kind of kinds) this.revs[kind] += 1
    // One listener notification per mutation even when several collections
    // changed, so React renders once.
    this.revisionBump()
  }

  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn)
    return () => {
      this.listeners.delete(fn)
    }
  }

  private getSnapshot<T>(
    key: string,
    kind: keyof typeof this.revs | readonly (keyof typeof this.revs)[],
    compute: () => T,
  ): T {
    // A selector may read several collections (e.g. the current workspace
    // depends on both the selection and the rows map). Cache hits require
    // EVERY kind's revision to match; the stored rev mirrors that array.
    const kinds = typeof kind === 'string' ? [kind] : kind
    const hit = this.cache.get(key)
    if (hit) {
      const revs = hit.rev
      if (typeof revs !== 'number' && kinds.every((k, i) => revs[i] === this.revs[k])) return hit.value as T
    }
    const value = compute()
    this.cache.set(key, { rev: kinds.map((k) => this.revs[k]), value })
    return value
  }

  // --- state accessors (stable references via cache) ---------------------------

  getTasks = (): Task[] => this.getSnapshot('tasks', 'tasks', () => sortTasks([...this.state.tasks.values()]))

  getTask = (id: string | null): Task | null => {
    if (!id) return null
    return this.getSnapshot(`task:${id}`, 'task', () => this.state.tasks.get(id) ?? null)
  }

  getMessages = (taskId: string | null): Message[] => {
    if (!taskId) return EMPTY_MESSAGES
    return this.getSnapshot(`messages:${taskId}`, 'messages', () => this.state.messagesByTask.get(taskId) ?? EMPTY_MESSAGES)
  }

  /** Suggestions of one turn; the same EMPTY array while it has none, so
   * useSyncExternalStore sees a stable reference. */
  getFollowupSuggestions = (taskId: string | null): FollowupSuggestion[] => {
    if (!taskId) return EMPTY_FOLLOWUP_SUGGESTIONS
    return this.getSnapshot(`followup:${taskId}`, 'followup', () =>
    this.state.followupSuggestions.get(taskId) ?? EMPTY_FOLLOWUP_SUGGESTIONS,
  )
  }

  /** Deadline (epoch ms) of the turn's pending skeleton, null when none. */
  getFollowupPending = (taskId: string | null): number | null => {
    if (!taskId) return null
    return this.getSnapshot(`followup-pending:${taskId}`, 'followup', () => this.state.followupPending.get(taskId) ?? null)
  }

  getRuntimes = (): Runtime[] => this.getSnapshot('runtimes', 'runtimes', () => [...this.state.runtimes.values()])

  getAgents = (): Agent[] => this.getSnapshot('agents', 'agents', () => [...this.state.agents.values()])

  /** Online = at least one runtime in status 'online'. */
  runtimeOnline = (): boolean => this.getSnapshot('online', 'online', () => [...this.state.runtimes.values()].some((r) => r.status === 'online'))

  getWsState = (): WsState => this.state.wsState

  getWsEverOpened = (): boolean => this.state.wsEverOpened

  getIssues = (): Issue[] => this.getSnapshot('issues', 'issues', () => sortIssues([...this.state.issues.values()]))

  getIssue = (id: string | null): Issue | null => {
    if (!id) return null
    return this.getSnapshot(`issue:${id}`, 'issues', () => this.state.issues.get(id) ?? null)
  }

  getSelectedIssueId = (): string | null => this.state.selectedIssueId

  /** Conversations of the current workspace, most recently active first. */
  getConversations = (): Conversation[] =>
    this.getSnapshot('conversations', 'conversations', () =>
      [...this.state.conversations.values()]
        .filter((c) => c.workspace_id === this.state.currentWorkspaceId)
        .sort((a, b) => b.updated_at.localeCompare(a.updated_at)),
    )

  getConversation = (id: string | null): Conversation | null => {
    if (!id) return null
    return this.getSnapshot(`conversation:${id}`, 'conversation', () => this.state.conversations.get(id) ?? null)
  }

  getSelectedConversationId = (): string | null => this.state.selectedConversationId

  /** One issue's comment timeline, ascending by created_at. The same EMPTY
   * array while it has none, so useSyncExternalStore sees a stable
   * reference. */
  getIssueComments = (issueId: string | null): Comment[] => {
    if (!issueId) return EMPTY_COMMENTS
    return this.getSnapshot(`comments:${issueId}`, 'comments', () => this.state.commentsByIssue.get(issueId) ?? EMPTY_COMMENTS)
  }

  /** The conversation's turn that is still running / queued, if any. The
   * chat view subscribes to it for live messages and shows a busy state. */
  getActiveConversationTurn = (conversationId: string | null): Task | null => {
    if (!conversationId) return null
    return this.getSnapshot(`conversation-turn:${conversationId}`, 'tasks', () =>
      [...this.state.tasks.values()].find(
        (t) => t.conversation_id === conversationId && (t.status === 'queued' || t.status === 'dispatched' || t.status === 'running'),
      ) ?? null,
    )
  }

  getLogOpen = (): boolean => this.state.logOpen

  getView = (): AppView => this.state.view

  /** Monotonic counter bumped on every task upsert; the issue detail panel
   *  uses it to know when its locally cached run list may be stale. */
  getTasksRevision = (): number => this.revs.tasks

  /** Monotonic counter bumped on every applied ui:snapshot (initial connect
   *  and every reconnect); pages with HTTP-loaded lists refetch on change. */
  getSnapshotRevision = (): number => this.revs.snapshot

  /** Monotonic counter bumped on every ui:conversation frame and on
   *  setConversations; REST-backed lists that the snapshot does not cover
   *  (the 已归档 tab) refetch on change. */
  getConversationsRevision = (): number => this.revs.conversations

  /** Monotonic counter bumped on every comment upsert / merge; the issue
   * detail panel uses it like getTasksRevision (unused for now — the
   * timeline reads through useIssueComments). */
  getCommentsRevision = (): number => this.revs.comments

  // --- workspaces / projects -----------------------------------------------------

  /** Every workspace the server has (sorted by name for the switcher). */
  getWorkspaces = (): Workspace[] =>
    this.getSnapshot('workspaces', 'workspaces', () =>
      [...this.state.workspaces.values()].sort((a, b) => a.name.localeCompare(b.name)),
    )

  getWorkspace = (id: string | null): Workspace | null => {
    if (!id) return null
    return this.getSnapshot(`workspace:${id}`, 'workspaces', () => this.state.workspaces.get(id) ?? null)
  }

  getProjects = (): Project[] => this.getSnapshot('projects', 'projects', () => sortProjects([...this.state.projects.values()]))

  getProject = (id: string | null): Project | null => {
    if (!id) return null
    return this.getSnapshot(`project:${id}`, 'projects', () => this.state.projects.get(id) ?? null)
  }

  /** Projects of the current workspace only, in list order. */
  getCurrentProjects = (): Project[] =>
    this.getSnapshot('currentProjects', 'projects', () =>
      sortProjects([...this.state.projects.values()].filter((p) => p.workspace_id === this.state.currentWorkspaceId)),
    )

  getCurrentWorkspaceId = (): string | null => this.state.currentWorkspaceId

  // Cached against BOTH `currentWorkspace` and `workspaces`: setCurrentWorkspace
  // bumps the former, upsertWorkspace (the list effect's global ui:workspace
  // frames) bumps the latter. On a cold start with a persisted id the startup
  // lookup returns null before any row exists; that null must be invalidated
  // when the list effect upserts the row, or the switcher never shows the
  // selection (task 12-01-cold-start-persisted-workspace-init).
  getCurrentWorkspace = (): Workspace | null => {
    const id = this.state.currentWorkspaceId
    if (!id) return null
    return this.getSnapshot(
      'currentWorkspace',
      ['currentWorkspace', 'workspaces'] as const,
      () => this.state.workspaces.get(id) ?? null,
    )
  }

  /** Bind the selection to a server (status.httpUrl). A scope change means a
   * different server: in-memory rows and the selection are dropped and the
   * selection persisted for that server — if any — is restored. Returns true
   * when the scope changed, so the caller can re-align the HTTP client and
   * socket. Idempotent for the same scope. */
  setServerScope(scope: string): boolean {
    if (scope === this.serverScope) return false
    this.serverScope = scope
    this.state = { ...initialState, currentWorkspaceId: readStoredWorkspaceId(scope) }
    this.cache.clear()
    this.revisionBump()
    return true
  }

  getServerScope(): string {
    return this.serverScope
  }

  /**
   * Switch the active workspace: persists the id and clears every cached
   * collection (the old socket's snapshot must not leak into the new
   * workspace's view; the ws layer reconnects right after). `''` normalises
   * to null (the deleted-workspace path back into onboarding). Messages go
   * too — transcripts are workspace-scoped via their tasks. Runtimes are
   * global, but are also cleared so model pickers never flash the previous
   * workspace's options; the new snapshot restores them.
   */
  setCurrentWorkspace(workspaceId: string): void {
    const id = workspaceId === '' ? null : workspaceId
    writeStoredWorkspaceId(id, this.serverScope)
    if (this.state.currentWorkspaceId === id) return
    this.state = {
      ...this.state,
      currentWorkspaceId: id,
      tasks: new Map(),
      messagesByTask: new Map(),
      followupSuggestions: new Map(),
      followupPending: new Map(),
      agents: new Map(),
      runtimes: new Map(),
      issues: new Map(),
      projects: new Map(this.state.projects),
      conversations: new Map(),
      commentsByIssue: new Map(),
      contextUsage: new Map(),
      commandsByKey: new Map(),
      selectedIssueId: null,
      selectedAgentId: null,
      selectedProjectId: null,
      selectedConversationId: null,
      issueDetailClosed: false,
    }
    // 选中的三个 revision 一并 bump：getSelectedAgentId / getSelectedProjectId
    // 直读 state 不走缓存，功能上任何 bump 都会让订阅者重读，但 bump 列表
    // 应如实反映「哪些东西变了」（与 removeAgent / removeProject 的先例一致）。
    this.bump('tasks', 'task', 'messages', 'followup', 'runtimes', 'online', 'agents', 'agentSelection', 'projectSelection', 'issues', 'conversations', 'comments', 'conversation', 'contextUsage', 'commands', 'currentWorkspace', 'projects', 'workspaces')
  }

  /** ui:snapshot replaces the workspace-scoped maps wholesale (对账). A frame
   * describing another workspace (a stale packet around a switch) is dropped
   * without touching anything. Runtimes are global (W3) and still apply. */
  applySnapshot(payload: {
    workspace_id: string
    tasks: Task[]
    active_turns?: Task[]
    runtimes: Runtime[]
    agents: Agent[]
    issues?: Issue[]
    projects?: Project[]
  }): void {
    if (payload.workspace_id !== this.state.currentWorkspaceId) return
    const tasks = new Map<string, Task>()
    for (const t of payload.tasks) tasks.set(t.id, t)
    // Conversation turns are hidden from the regular task list; the snapshot
    // carries still-active ones separately so reconnect can resume their
    // transcript subscriptions (and getActiveConversationTurn keeps working).
    for (const t of payload.active_turns ?? []) {
      // Snapshot rows omit attachments. An input is immutable for the
      // lifetime of the task, so retain known metadata until REST returns.
      const cached = this.state.tasks.get(t.id)?.context_files
      tasks.set(t.id, !t.context_files && cached ? { ...t, context_files: cached } : t)
    }
    const runtimes = new Map<string, Runtime>()
    for (const r of payload.runtimes) runtimes.set(r.id, r)
    const agents = new Map<string, Agent>()
    for (const a of payload.agents) agents.set(a.id, a)
    // Issues are absent from servers older than 004_issue → empty map.
    const issues = new Map<string, Issue>()
    for (const i of payload.issues ?? []) issues.set(i.id, i)
    // Projects are the one cross-workspace map (the switcher and the project
    // page keep other workspaces' rows); reconcile only the snapshot's own
    // workspace and leave the rest untouched. An absent `projects` key means
    // an older server → nothing to reconcile.
    const projects = new Map<string, Project>()
    for (const [id, p] of this.state.projects) {
      if (p.workspace_id !== payload.workspace_id) projects.set(id, p)
    }
    for (const p of payload.projects ?? []) projects.set(p.id, p)
    // Messages survive snapshots: the server does not include transcripts,
    // and replayed history for the open task arrives via subscribe.
    this.state = {
      ...this.state,
      tasks,
      runtimes,
      agents,
      issues,
      projects,
    }
    // 'snapshot' also ticks: pages that load a list over HTTP (conversations)
    // use it to refetch after a reconnect, when frames may have been missed.
    this.bump('tasks', 'task', 'runtimes', 'agents', 'issues', 'online', 'projects', 'snapshot')
  }

  // --- mutations ----------------------------------------------------------------

  selectIssue(issueId: string | null): void {
    const issueDetailClosed = issueId === null
    if (this.state.selectedIssueId === issueId && this.state.issueDetailClosed === issueDetailClosed) return
    this.state = { ...this.state, selectedIssueId: issueId, issueDetailClosed }
    this.bump('issues')
  }

  /** Agents 视图的当前选中（直读 state，不走选择器缓存，同
   *  getSelectedIssueId——useSyncExternalStore 在快照不变时不会重渲染）。 */
  getSelectedAgentId = (): string | null => this.state.selectedAgentId

  /** 选中一个 agent 行（新建态由页面派生「不高亮」，不写 null 进来也安全）。
   *  故意 bump 独立的 agentSelection revision 而不是 'agents'：bump 只递增
   *  指定 key，agents 列表的缓存键不受影响——选行不会让所有 useAgents()
   *  消费者重算（selectIssue bump 'issues' 的重算是既有行为，这里避开）。 */
  selectAgent(agentId: string | null): void {
    if (this.state.selectedAgentId === agentId) return
    this.state = { ...this.state, selectedAgentId: agentId }
    this.bump('agentSelection')
  }

  /** Projects 视图的当前选中（12-10-projects-master-detail）。同
   *  getSelectedAgentId：直读 state，不走选择器缓存。 */
  getSelectedProjectId = (): string | null => this.state.selectedProjectId

  /** 选中一个项目行。同 selectAgent：只 bump 独立的 projectSelection revision，
   *  不让 getCurrentProjects() 的缓存键失效。 */
  selectProject(projectId: string | null): void {
    if (this.state.selectedProjectId === projectId) return
    this.state = { ...this.state, selectedProjectId: projectId }
    this.bump('projectSelection')
  }

  getIssueDetailClosed = (): boolean => this.state.issueDetailClosed

  /** Switch to the Issues view and select the issue (cross-reference entry
   *  point for run → issue navigation). */
  openIssue(issueId: string): void {
    this.state = { ...this.state, view: 'issues', selectedIssueId: issueId, issueDetailClosed: false }
    this.bump('issues')
  }

  setLogOpen(open: boolean): void {
    if (this.state.logOpen === open) return
    this.state = { ...this.state, logOpen: open }
    this.revisionBump()
  }

  setView(view: AppView): void {
    if (this.state.view === view) return
    this.state = { ...this.state, view }
    this.revisionBump()
  }

  setWsState(ws: WsState): void {
    const opened = this.state.wsEverOpened || ws === 'open'
    if (this.state.wsState === ws && opened === this.state.wsEverOpened) return
    // 'open' is sticky until retarget(): reconnect logic needs to know the
    // target was reachable at least once. (Stamps even when wsState is
    // already 'open' — resetWsEverOpened may have cleared the flag.)
    this.state = { ...this.state, wsState: ws, wsEverOpened: opened }
    this.revisionBump()
  }

  /** Target URL changed (retarget): forget the previous socket's success. */
  resetWsEverOpened(): void {
    if (!this.state.wsEverOpened) return
    this.state = { ...this.state, wsEverOpened: false }
    this.revisionBump()
  }

  upsertTask(task: Task): void {
    const tasks = new Map(this.state.tasks)
    tasks.set(task.id, task)
    this.state = { ...this.state, tasks }
    this.bump('tasks', 'task')
  }

  /** ui:task with archived=true: the active task map carries active rows
   * only, so the row leaves the map. No-op when the row is already gone. */
  removeTaskFromList(id: string): void {
    if (!this.state.tasks.has(id)) return
    const tasks = new Map(this.state.tasks)
    tasks.delete(id)
    this.state = { ...this.state, tasks }
    this.bump('tasks', 'task')
  }

  upsertRuntime(rt: Runtime): void {
    const runtimes = new Map(this.state.runtimes)
    runtimes.set(rt.id, rt)
    this.state = { ...this.state, runtimes }
    this.bump('runtimes', 'online')
  }

  upsertAgent(agent: Agent): void {
    const agents = new Map(this.state.agents)
    agents.set(agent.id, agent)
    this.state = { ...this.state, agents }
    this.bump('agents')
  }

  upsertIssue(issue: Issue): void {
    const issues = new Map(this.state.issues)
    issues.set(issue.id, issue)
    this.state = { ...this.state, issues }
    this.bump('issues')
  }

  /** ui:issue_deleted: clear the selection if it pointed at the removed row. */
  removeIssue(id: string): void {
    if (!this.state.issues.has(id)) return
    const issues = new Map(this.state.issues)
    issues.delete(id)
    // Deletion is not "the user closed the pane": keep issueDetailClosed as-is
    // so the fallback-to-first-row rule still applies when it was open.
    const selectedIssueId = this.state.selectedIssueId === id ? null : this.state.selectedIssueId
    this.state = { ...this.state, issues, selectedIssueId }
    // The thread goes with the issue (same cascade removeProject does for
    // every issue of a deleted project); ids are UUIDs so the rows would
    // never be reused, but leaving them is a leak.
    if (this.state.commentsByIssue.delete(id)) this.bump('comments')
    this.bump('issues')
  }

  /** ui:conversation (workspace-scoped frame) and REST loads: replace one
   * row. A frame for another workspace is ignored — the row will arrive via
   * REST after the switch. */
  upsertConversation(conversation: Conversation): void {
    if (conversation.workspace_id !== this.state.currentWorkspaceId) return
    const conversations = new Map(this.state.conversations)
    conversations.set(conversation.id, conversation)
    const contextUsage = this.withConversationSample(this.state.contextUsage, conversation)
    this.state = { ...this.state, conversations, contextUsage }
    this.bump('conversations', 'conversation', 'contextUsage')
  }

  /** A conversation DTO carries its last stored sample; fold it into the
   *  contextUsage map so the composer ring has a value on first paint. Returns
   *  the map itself when nothing changed (identity keeps the selector stable). */
  private withConversationSample(
    usage: Map<string, ContextUsageSample>,
    conversation: Conversation,
  ): Map<string, ContextUsageSample> {
    const sample = conversation.context_usage
    if (!sample) return usage
    const key = conversationUsageKey(conversation.id)
    const previous = usage.get(key)
    if (previous && stampMicros(previous.sampled_at) >= stampMicros(sample.sampled_at)) return usage
    const next = new Map(usage)
    next.set(key, sample)
    return next
  }

  /** Reconcile a REST list with changes pushed while the request was in flight.
   * Row identity is stable until an upsert or archive replaces it. */
  setConversations(
    conversations: Conversation[],
    beforeLoad: ReadonlyMap<string, Conversation> = this.state.conversations,
  ): void {
    const wid = this.state.currentWorkspaceId
    const next = new Map<string, Conversation>()
    for (const c of conversations) {
      if (beforeLoad.has(c.id) && !this.state.conversations.has(c.id)) continue
      next.set(c.id, c)
    }
    for (const [id, c] of this.state.conversations) {
      if (c.workspace_id !== wid) continue
      if (beforeLoad.get(id) !== c || (c.archived && !next.has(id))) next.set(id, c)
    }
    // One copy for the whole page, not one per row: a list refresh carries a
    // sample for every conversation.
    let contextUsage = this.state.contextUsage
    const fresh: ContextUsageSample[] = []
    const keys: string[] = []
    for (const c of next.values()) {
      const sample = c.context_usage
      if (!sample) continue
      const key = conversationUsageKey(c.id)
      const previous = contextUsage.get(key)
      if (previous && stampMicros(previous.sampled_at) >= stampMicros(sample.sampled_at)) continue
      keys.push(key)
      fresh.push(sample)
    }
    if (fresh.length > 0) {
      const copy = new Map(contextUsage)
      for (let i = 0; i < keys.length; i++) copy.set(keys[i], fresh[i])
      contextUsage = copy
    }
    // A previously known row absent from the new list may have been archived
    // offline. Leave a pending selection alone until its first row arrives.
    const selected = this.state.selectedConversationId
    const selectedConversationId =
      selected !== null && beforeLoad.has(selected) && !next.has(selected) ? null : selected
    this.state = { ...this.state, conversations: next, contextUsage, selectedConversationId }
    this.bump('conversations', 'conversation', 'contextUsage')
  }

  /** ui:conversation with archived=true routes here (realtime/ws.ts mirrors
   *  the ui:task branch): the row disappears from the active list — kept so
   *  an open chat can still render it as read-only (ConversationView's
   *  defence path) — and a matching selection is cleared so the page falls
   *  back to the first active row (D8). */
  removeConversationFromList(row: Conversation | string): void {
    // The first archive may precede the initial REST response. Retain its row
    // even without a cached copy so the older response cannot revive it.
    const id = typeof row === 'string' ? row : row.id
    const existing = typeof row === 'string' ? this.state.conversations.get(id) : row
    if (existing && existing.workspace_id !== this.state.currentWorkspaceId) return
    const conversations = new Map(this.state.conversations)
    if (existing) conversations.set(id, { ...existing, archived: true })
    else conversations.delete(id)
    const selectedConversationId =
      this.state.selectedConversationId === id ? null : this.state.selectedConversationId
    this.state = { ...this.state, conversations, selectedConversationId }
    this.bump('conversations', 'conversation')
  }

  selectConversation(conversationId: string | null): void {
    if (this.state.selectedConversationId === conversationId) return
    this.state = { ...this.state, selectedConversationId: conversationId }
    this.bump('conversation')
  }

  /** ui:comment: append one comment to the issue's timeline — id dedupe (the
   * NEW row wins), ascending by created_at, copy-on-write. No workspace
   * check here: the frame layer (realtime/ws.ts) owns the workspace guard,
   * mirroring appendMessages. */
  upsertComment(issueId: string, comment: Comment): void {
    const existing = this.state.commentsByIssue.get(issueId) ?? EMPTY_COMMENTS
    const merged = mergeComments(existing, [comment])
    if (merged === existing) return
    const commentsByIssue = new Map(this.state.commentsByIssue)
    commentsByIssue.set(issueId, merged)
    this.state = { ...this.state, commentsByIssue }
    this.bump('comments')
  }

  /** Seed from GET /issues/{id}: MERGE, not replace — ui:comment frames that
   * arrived while the request was in flight are the fresher rows and must
   * survive the load (design §6 race note). Id-dedupe keeps both sides
   * honest; sortComments fixes the order. */
  setIssueComments(issueId: string, list: readonly Comment[]): void {
    const existing = this.state.commentsByIssue.get(issueId) ?? EMPTY_COMMENTS
    const merged = mergeComments(existing, [...list])
    if (merged === existing) return
    const commentsByIssue = new Map(this.state.commentsByIssue)
    commentsByIssue.set(issueId, merged)
    this.state = { ...this.state, commentsByIssue }
    this.bump('comments')
  }

  // --- context-window usage (12-13-context-usage-ring) --------------------------

  /** Cascade helper: drop the samples whose session row was deleted with a
   *  project / workspace (12-13). Keys of deleted rows would never be read
   *  again, but the maps follow `messagesByTask` / `commentsByIssue` on every
   *  cascade — leaving them behind is the kind of slow leak this store avoids
   *  elsewhere. */
  /** 删掉与这些会话相关的按会话键缓存（contextUsage / commandsByKey 共用同一套键，
   *  所以同一个 helper 服务两张表）：一个对话一个键，一个 issue 有「每个 agent
   *  一个」多个键，后者只能按 `issue:<id>:` 前缀删。没有命中时返回原 map
   *  （引用不变 = 选择器缓存不失效）。命令目录键还带 provider/runtime/cwd
   *  后缀，所以对话与 issue 都必须按会话前缀清掉。 */
  private dropSessionKeys<V>(map: Map<string, V>, conversations: Iterable<string>, issues: Iterable<string>): Map<string, V> {
    let next = map
    const copy = (): Map<string, V> => {
      if (next === map) next = new Map(map)
      return next
    }
    for (const id of conversations) {
      const prefix = conversationUsageKey(id)
      copy().delete(prefix)
      for (const key of [...copy().keys()]) {
        if (key.startsWith(`${prefix}|`)) copy().delete(key)
      }
    }
    for (const id of issues) {
      const prefix = `issue:${id}:`
      for (const key of [...copy().keys()]) if (key.startsWith(prefix)) copy().delete(key)
    }
    return next
  }

  /** Store one sample, ignoring one that is older than what we already hold
   *  (a delayed HTTP response landing after a fresher frame). A sample whose
   *  tokens are null still overwrites: pi reports null right after compaction,
   *  and the previous number is then simply wrong — the ring must fall back to
   *  its placeholder instead of showing a context size that no longer exists. */
  upsertContextUsage(key: string, sample: ContextUsageSample): void {
    const previous = this.state.contextUsage.get(key)
    // Compare instants, not strings: an RFC3339 stamp without a fractional
    // part ('…:01Z') sorts after '…:01.5Z' as text, which would invert a
    // microsecond-apart pair.
    if (previous && stampMicros(previous.sampled_at) >= stampMicros(sample.sampled_at)) return
    const contextUsage = new Map(this.state.contextUsage)
    contextUsage.set(key, sample)
    this.state = { ...this.state, contextUsage }
    this.bump('contextUsage')
  }

  /** ui:context_usage frame: a conversation sample (one pi session per
   *  conversation) or an (issue, agent) one (an issue's sessions are per
   *  agent). The frame layer owns the workspace guard, like comments. */
  upsertContextUsageFrame(payload: UIContextUsagePayload): void {
    const sample: ContextUsageSample = {
      tokens: payload.tokens ?? null,
      context_window: payload.context_window ?? null,
      sampled_at: payload.sampled_at,
    }
    if (payload.conversation_id) {
      this.upsertContextUsage(conversationUsageKey(payload.conversation_id), sample)
      return
    }
    if (payload.issue_id && payload.agent_id) {
      this.upsertContextUsage(issueUsageKey(payload.issue_id, payload.agent_id), sample)
    }
  }

  /** Seed from GET /issues/{id}: every agent's last stored sample. Merged by
   *  sampled_at, so a ui:context_usage frame that arrived while the request was
   *  in flight wins. */
  setIssueContextUsage(issueId: string, samples: readonly IssueContextUsageSample[] | undefined): void {
    for (const sample of samples ?? []) {
      this.upsertContextUsage(issueUsageKey(issueId, sample.agent_id), {
        tokens: sample.tokens ?? null,
        context_window: sample.context_window ?? null,
        sampled_at: sample.sampled_at,
      })
    }
  }

  getContextUsage(key: string): ContextUsageSample | null {
    return this.state.contextUsage.get(key) ?? null
  }

  // --- pi command catalog (12-13-composer-slash-commands) -----------------------

  /** 写入一次探测结果（REST 首屏或 ui:commands 帧）。`fetched_at` **更旧**的丢弃
   *  （迟到的 HTTP 响应落在更新的帧后面），相等则覆盖（同一秒内的两次探测，后者
   *  带的是同一份 pi 版本信息，覆盖无成本）。写入即表示「不在探测中」，所以
   *  loading 一并清除。 */
  setCommandCatalog(
    key: string,
    catalog: {
      commands: CommandInfo[]
      fetchedAt: string
      runtimeId: string
      cwd?: string
      piVersion: string
      provider?: 'pi' | 'codex'
    },
  ): void {
    const previous = this.state.commandsByKey.get(key)
    if (previous && stampMicros(previous.fetchedAt) > stampMicros(catalog.fetchedAt)) return
    const commandsByKey = new Map(this.state.commandsByKey)
    commandsByKey.set(key, { ...catalog, provider: catalog.provider ?? 'pi', loading: false })
    this.state = { ...this.state, commandsByKey }
    this.bump('commands')
  }

  /** 探测在途位（由 features/composer/command-requests.ts 驱动：发起 refresh 时置
   *  true，帧到达 / 15s 超时回落时置 false）。未知键会建一条 `fetchedAt: ''` 的占位
   *  记录——菜单需要它才能区分「正在读取」与「读不到」。 */
  setCommandLoading(
    key: string,
    loading: boolean,
    provider: 'pi' | 'codex' = 'pi',
    cwd = '',
  ): void {
    const previous = this.state.commandsByKey.get(key)
    if (previous !== undefined && previous.loading === loading) return
    const commandsByKey = new Map(this.state.commandsByKey)
    commandsByKey.set(
      key,
      previous !== undefined
        ? { ...previous, loading }
        : { commands: [], fetchedAt: '', runtimeId: '', cwd, piVersion: '', provider, loading },
    )
    this.state = { ...this.state, commandsByKey }
    this.bump('commands')
  }

  /** 一个键下的命令目录；`null` = 这个键从来没有被写过（连 loading 占位也没有）。
   *  缓存选择器：同一个键在 `commands` revision 不变时返回**同一个对象引用**，
   *  所以 useSyncExternalStore 不会因为无关更新重渲染。 */
  getCommandCatalog(key: string): CommandCatalog | null {
    return this.getSnapshot(`commands:${key}`, 'commands', () => this.state.commandsByKey.get(key) ?? null)
  }

  /** ui:agent_deleted: the server refused nothing and the row is gone.
   *  A selection pointing at the removed row is cleared (same rule as
   *  removeIssue) so the page's fallback picks the first row again. */
  removeAgent(id: string): void {
    if (!this.state.agents.has(id)) return
    const agents = new Map(this.state.agents)
    agents.delete(id)
    const selectedAgentId = this.state.selectedAgentId === id ? null : this.state.selectedAgentId
    this.state = { ...this.state, agents, selectedAgentId }
    // 一次通知同时盖住列表与选择两个 revision。
    this.bump('agents', 'agentSelection')
  }

  /** ui:workspace (global frame): insert / replace one workspace row. The
   *  auto-run config is normalised here (older servers send nothing or `{}`)
   *  so consumers always see a complete config object. */
  upsertWorkspace(workspace: Workspace): void {
    const workspaces = new Map(this.state.workspaces)
    workspaces.set(workspace.id, { ...workspace, auto_run_config: normaliseAutoRunConfig(workspace.auto_run_config) })
    this.state = { ...this.state, workspaces }
    this.bump('workspaces')
  }

  /** ui:workspace_deleted (global frame): drop the row and everything that
   * belonged to it (the server's cascade also removes its projects, tasks,
   * issues and conversations but broadcasts only this one frame). If the
   * deleted workspace was the current one, clear the selection: App then
   * shows the 「选择 workspace」 state, or onboarding when it was the last. */
  removeWorkspace(id: string): void {
    if (!this.state.workspaces.has(id)) return
    const workspaces = new Map(this.state.workspaces)
    workspaces.delete(id)
    // Its projects die with the cascade.
    const projects = new Map(this.state.projects)
    for (const [pid, p] of projects) if (p.workspace_id === id) projects.delete(pid)
    const conversations = new Map(this.state.conversations)
    const cascadedConversationIds: string[] = []
    for (const [cid, c] of conversations) {
      if (c.workspace_id === id) {
        conversations.delete(cid)
        cascadedConversationIds.push(cid)
      }
    }
    const contextUsage = this.dropSessionKeys(this.state.contextUsage, cascadedConversationIds, [])
    const commandsByKey = this.dropSessionKeys(this.state.commandsByKey, cascadedConversationIds, [])
    this.state = { ...this.state, workspaces, projects, conversations, contextUsage, commandsByKey }
    this.bump('workspaces', 'projects', 'conversations', 'conversation', 'contextUsage', 'commands')
    if (this.state.currentWorkspaceId === id) this.setCurrentWorkspace('')
  }

  /** ui:project (global frame): insert / replace one project row. */
  upsertProject(project: Project): void {
    const projects = new Map(this.state.projects)
    projects.set(project.id, project)
    this.state = { ...this.state, projects }
    this.bump('projects')
  }

  /** ui:project_deleted (workspace frame): drop the row AND the rows that
   * the server's ON DELETE CASCADE removed with it (tasks, issues,
   * conversations) — only this one frame is broadcast. A selection that
   * pointed at one of them is cleared; a conversation selection falls back
   * the same way. */
  removeProject(id: string): void {
    if (!this.state.projects.has(id)) return
    const projects = new Map(this.state.projects)
    projects.delete(id)
    const tasks = new Map(this.state.tasks)
    const cascadedTaskIds: string[] = []
    for (const [tid, t] of tasks) {
      if (t.project_id === id) {
        tasks.delete(tid)
        cascadedTaskIds.push(tid)
      }
    }
    const issues = new Map(this.state.issues)
    const cascadedIssueIds: string[] = []
    for (const [iid, i] of issues) {
      if (i.project_id === id) {
        issues.delete(iid)
        cascadedIssueIds.push(iid)
      }
    }
    const conversations = new Map(this.state.conversations)
    const cascadedConversationIds: string[] = []
    for (const [cid, c] of conversations) {
      if (c.project_id === id) {
        conversations.delete(cid)
        cascadedConversationIds.push(cid)
      }
    }
    // Context-window samples / 命令目录 of the cascaded sessions die with their rows.
    const contextUsageCascade = this.dropSessionKeys(this.state.contextUsage, cascadedConversationIds, cascadedIssueIds)
    const commandsCascade = this.dropSessionKeys(this.state.commandsByKey, cascadedConversationIds, cascadedIssueIds)
    const selectedIssueId =
      this.state.selectedIssueId !== null && !issues.has(this.state.selectedIssueId) ? null : this.state.selectedIssueId
    const selectedConversationId =
      this.state.selectedConversationId !== null && !conversations.has(this.state.selectedConversationId)
        ? null
        : this.state.selectedConversationId
    // 指向被删项目的选中一并清掉（同 removeAgent），页面派生回落到第一行。
    const selectedProjectId = this.state.selectedProjectId === id ? null : this.state.selectedProjectId
    // The cascade removed the issues: their comment timelines die with them.
    let commentsByIssue = this.state.commentsByIssue
    if (cascadedIssueIds.length > 0) {
      commentsByIssue = new Map(this.state.commentsByIssue)
      for (const iid of cascadedIssueIds) commentsByIssue.delete(iid)
    }
    this.state = {
      ...this.state,
      projects,
      tasks,
      issues,
      conversations,
      commentsByIssue,
      contextUsage: contextUsageCascade,
      commandsByKey: commandsCascade,
      ...this.dropFollowup(cascadedTaskIds),
      selectedIssueId,
      selectedConversationId,
      selectedProjectId,
    }
    this.bump('projects', 'tasks', 'task', 'issues', 'conversations', 'comments', 'conversation', 'contextUsage', 'commands', 'followup', 'projectSelection')
  }

  /** Suggestions + pending skeleton of the given turns (a cascade deleted
   * their tasks). The same maps when nothing matched, so state stays put. */
  private dropFollowup(taskIds: readonly string[]): Pick<StoreShape, 'followupSuggestions' | 'followupPending'> {
    if (taskIds.length === 0) return { followupSuggestions: this.state.followupSuggestions, followupPending: this.state.followupPending }
    const followupSuggestions = new Map(this.state.followupSuggestions)
    const followupPending = new Map(this.state.followupPending)
    for (const tid of taskIds) {
      followupSuggestions.delete(tid)
      followupPending.delete(tid)
    }
    return { followupSuggestions, followupPending }
  }

  /** ui:messages: append + seq dedupe for one task. */
  appendMessages(taskId: string, messages: Message[]): void {
    if (messages.length === 0) return
    const existing = this.state.messagesByTask.get(taskId) ?? EMPTY_MESSAGES
    const merged = mergeMessages(existing, messages)
    const messagesByTask = new Map(this.state.messagesByTask)
    messagesByTask.set(taskId, merged)
    this.state = { ...this.state, messagesByTask }
    this.bump('messages')
  }

  /** ui:followup_suggestions: the turn's suggestions as stored by the server
   * (a copy — the frame object is not kept alive). `[]` is a real answer
   * (generated, nothing to suggest) and resolves the pending skeleton just
   * like a non-empty list. */
  setFollowupSuggestions(taskId: string, list: FollowupSuggestion[]): void {
    const followupSuggestions = new Map(this.state.followupSuggestions)
    followupSuggestions.set(taskId, [...list])
    const followupPending = new Map(this.state.followupPending)
    followupPending.delete(taskId)
    this.state = { ...this.state, followupSuggestions, followupPending }
    this.bump('followup')
  }

  /** Replay seed (GET /conversations/{id}/messages): write the turns that
   * carry stored suggestions, but NEVER overwrite a turn the map already
   * knows — a live ui:followup_suggestions frame may have arrived before
   * the HTTP answer and is the fresher value. Turns without the field are
   * ignored (omitted = nothing stored, not "clear"). */
  seedFollowupSuggestions(turns: ReadonlyArray<{ task_id: string; followup_suggestions?: FollowupSuggestion[] }>): void {
    let changed = false
    const followupSuggestions = new Map(this.state.followupSuggestions)
    for (const turn of turns) {
      if (!turn.followup_suggestions || followupSuggestions.has(turn.task_id)) continue
      followupSuggestions.set(turn.task_id, [...turn.followup_suggestions])
      changed = true
    }
    if (!changed) return
    this.state = { ...this.state, followupSuggestions }
    this.bump('followup')
  }

  /** The client watched this turn finish with the agent's switch on: show
   * the skeleton until the frame lands or the deadline passes (design §6). */
  markFollowupPending(taskId: string, deadlineMs: number): void {
    if (this.state.followupPending.get(taskId) === deadlineMs) return
    const followupPending = new Map(this.state.followupPending)
    followupPending.set(taskId, deadlineMs)
    this.state = { ...this.state, followupPending }
    this.bump('followup')
  }

  clearFollowupPending(taskId: string): void {
    if (!this.state.followupPending.has(taskId)) return
    const followupPending = new Map(this.state.followupPending)
    followupPending.delete(taskId)
    this.state = { ...this.state, followupPending }
    this.bump('followup')
  }

  /** Highest contiguous seq from 1 — used for the subscribe after_seq.
   * A gap (or a replay window that starts above 1) makes the cursor fall
   * back to the last row before it, so reconnect replays the missing range;
   * mergeMessages then dedupes any overlap. */
  lastSeq(taskId: string): number {
    const msgs = this.state.messagesByTask.get(taskId)
    let cursor = 0
    for (const msg of msgs ?? []) {
      if (msg.seq <= cursor) continue
      if (msg.seq !== cursor + 1) break
      cursor = msg.seq
    }
    return cursor
  }

  /** Test helper: replace everything (and clear the persisted selection —
   * tests must not leak a workspace id between cases). */
  reset(): void {
    this.state = { ...initialState, currentWorkspaceId: null }
    writeStoredWorkspaceId(null, this.serverScope)
    this.revs = {
      tasks: 0,
      task: 0,
      messages: 0,
      followup: 0,
      runtimes: 0,
      agents: 0,
      agentSelection: 0,
      projectSelection: 0,
      issues: 0,
      conversations: 0,
      comments: 0,
      conversation: 0,
      contextUsage: 0,
      commands: 0,
      workspaces: 0,
      projects: 0,
      currentWorkspace: 0,
      online: 0,
      snapshot: 0,
    }
    this.cache.clear()
    this.revisionBump()
  }
}

const EMPTY_MESSAGES: Message[] = []
const EMPTY_FOLLOWUP_SUGGESTIONS: FollowupSuggestion[] = []
const EMPTY_COMMENTS: Comment[] = []

/** App-wide singleton; providers wire the ws client into it. */
export const realtimeStore = new RealtimeStore()
