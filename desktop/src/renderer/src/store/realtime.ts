// RealtimeStore: single source of truth for tasks / messages / runtimes /
// agents / issues, fed by the WS client. Built for useSyncExternalStore: snapshots are
// cached per-key and only recomputed when the underlying revision changes, so
// selectors return stable references across unrelated updates (design §3.1).

import type { Agent, Issue, Message, Runtime, Task } from '../../../shared/protocol'

export type WsState = 'connecting' | 'open' | 'reconnecting'

const ACTIVE_STATUSES = new Set(['dispatched', 'running'])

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

/** Issue list order: still being worked on first (open / in_progress), then
 *  awaiting review, then closed; newest updated_at wins inside a group. */
const ISSUE_RANK: Record<Issue['status'], number> = { open: 0, in_progress: 0, in_review: 1, done: 2 }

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

interface StoreShape {
  tasks: Map<string, Task>
  messagesByTask: Map<string, Message[]>
  runtimes: Map<string, Runtime>
  agents: Map<string, Agent>
  issues: Map<string, Issue>
  wsState: WsState
  /** True once a socket reached 'open' since the last target change —
   * distinguishes "server down" (never opened) from "connection dropped". */
  wsEverOpened: boolean
  selectedTaskId: string | null
  /** Selected issue in the Issues view; independent of selectedTaskId. */
  selectedIssueId: string | null
  /** True once the user explicitly closed the detail pane; IssuesPage then
   *  stops falling back to the first row. Cleared by selectIssue(id)/openIssue. */
  issueDetailClosed: boolean
  logOpen: boolean
  /** Which main view App renders; 'tasks' keeps the task SplitPane,
   * 'agents' shows the agent settings page, 'issues' the issue list + detail. */
  view: AppView
}

export type AppView = 'tasks' | 'agents' | 'issues'

const initialState: StoreShape = {
  tasks: new Map(),
  messagesByTask: new Map(),
  runtimes: new Map(),
  agents: new Map(),
  issues: new Map(),
  wsState: 'connecting',
  wsEverOpened: false,
  selectedTaskId: null,
  selectedIssueId: null,
  issueDetailClosed: false,
  logOpen: false,
  view: 'tasks',
}

export class RealtimeStore {
  private state: StoreShape = initialState
  private listeners = new Set<() => void>()
  /**
   * Cached selector results keyed by selector name. Each key records the
   * sub-revision of the collection it reads, so an update to one collection
   * (e.g. runtimes) does not invalidate another's cached array (design §3.1:
   * stable references for unrelated updates).
   */
  private cache = new Map<string, { rev: number; value: unknown }>()
  private revs = { tasks: 0, task: 0, messages: 0, runtimes: 0, agents: 0, issues: 0, online: 0 }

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

  private getSnapshot<T>(key: string, kind: keyof typeof this.revs, compute: () => T): T {
    const hit = this.cache.get(key)
    if (hit && hit.rev === this.revs[kind]) return hit.value as T
    const value = compute()
    this.cache.set(key, { rev: this.revs[kind], value })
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

  getRuntimes = (): Runtime[] => this.getSnapshot('runtimes', 'runtimes', () => [...this.state.runtimes.values()])

  getAgents = (): Agent[] => this.getSnapshot('agents', 'agents', () => [...this.state.agents.values()])

  /** Online = at least one runtime in status 'online'. */
  runtimeOnline = (): boolean => this.getSnapshot('online', 'online', () => [...this.state.runtimes.values()].some((r) => r.status === 'online'))

  getWsState = (): WsState => this.state.wsState

  getWsEverOpened = (): boolean => this.state.wsEverOpened

  getSelectedTaskId = (): string | null => this.state.selectedTaskId

  getIssues = (): Issue[] => this.getSnapshot('issues', 'issues', () => sortIssues([...this.state.issues.values()]))

  getIssue = (id: string | null): Issue | null => {
    if (!id) return null
    return this.getSnapshot(`issue:${id}`, 'issues', () => this.state.issues.get(id) ?? null)
  }

  getSelectedIssueId = (): string | null => this.state.selectedIssueId

  getLogOpen = (): boolean => this.state.logOpen

  getView = (): AppView => this.state.view

  /** Monotonic counter bumped on every task upsert; the issue detail panel
   *  uses it to know when its locally cached run list may be stale. */
  getTasksRevision = (): number => this.revs.tasks

  // --- mutations ----------------------------------------------------------------

  selectTask(taskId: string | null): void {
    if (this.state.selectedTaskId === taskId) return
    this.state = { ...this.state, selectedTaskId: taskId }
    this.bump('task')
  }

  selectIssue(issueId: string | null): void {
    const issueDetailClosed = issueId === null
    if (this.state.selectedIssueId === issueId && this.state.issueDetailClosed === issueDetailClosed) return
    this.state = { ...this.state, selectedIssueId: issueId, issueDetailClosed }
    this.bump('issues')
  }

  getIssueDetailClosed = (): boolean => this.state.issueDetailClosed

  /** Issues view → open the owning issue (TaskDetail link). */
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

  /** ui:snapshot replaces every map wholesale (对账，design §3.1). */
  applySnapshot(payload: { tasks: Task[]; runtimes: Runtime[]; agents: Agent[]; issues?: Issue[] }): void {
    const tasks = new Map<string, Task>()
    for (const t of payload.tasks) tasks.set(t.id, t)
    const runtimes = new Map<string, Runtime>()
    for (const r of payload.runtimes) runtimes.set(r.id, r)
    const agents = new Map<string, Agent>()
    for (const a of payload.agents) agents.set(a.id, a)
    // Issues are absent from servers older than 004_issue → empty map.
    const issues = new Map<string, Issue>()
    for (const i of payload.issues ?? []) issues.set(i.id, i)
    // Messages survive snapshots: the server does not include transcripts,
    // and replayed history for the open task arrives via subscribe.
    this.state = {
      ...this.state,
      tasks,
      runtimes,
      agents,
      issues,
    }
    this.bump('tasks', 'task', 'runtimes', 'agents', 'issues', 'online')
  }

  upsertTask(task: Task): void {
    const tasks = new Map(this.state.tasks)
    tasks.set(task.id, task)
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
    this.bump('issues')
  }

  /** ui:agent_deleted: the server refused nothing and the row is gone. */
  removeAgent(id: string): void {
    if (!this.state.agents.has(id)) return
    const agents = new Map(this.state.agents)
    agents.delete(id)
    this.state = { ...this.state, agents }
    this.bump('agents')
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

  /** Highest seq we hold for a task — used for the subscribe after_seq. */
  lastSeq(taskId: string): number {
    const msgs = this.state.messagesByTask.get(taskId)
    return maxSeq(msgs ?? []) ?? 0
  }

  /** Test helper: replace everything. */
  reset(): void {
    this.state = initialState
    this.revs = { tasks: 0, task: 0, messages: 0, runtimes: 0, agents: 0, issues: 0, online: 0 }
    this.cache.clear()
    this.revisionBump()
  }
}

const EMPTY_MESSAGES: Message[] = []

/** App-wide singleton; providers wire the ws client into it. */
export const realtimeStore = new RealtimeStore()
