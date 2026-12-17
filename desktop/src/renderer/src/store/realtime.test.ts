// RealtimeStore unit tests: snapshot replacement, upserts, seq dedupe,
// ordering and selector reference stability.

import { describe, expect, it, vi } from 'vitest'
import {
  RealtimeStore,
  commandCatalogKey,
  conversationUsageKey,
  issueUsageKey,
  mergeComments,
  mergeMessages,
  sortComments,
  sortTasks,
  isTaskActive,
  maxSeq,
  sortIssues,
  sortProjects,
  WORKSPACE_STORAGE_KEY,
} from './realtime'
import { isFollowupPending } from './hooks'
import { RealtimeClient } from '../realtime/ws'
import { EventUIConversation, EventUITask } from '../../../shared/protocol'
import type {
  Agent,
  AutoRunConfig,
  CommandInfo,
  Comment,
  Conversation,
  FollowupSuggestion,
  Issue,
  Message,
  Project,
  Runtime,
  Task,
  Workspace,
} from '../../../shared/protocol'

const WID_A = '11111111-1111-4111-8111-111111111111'
const WID_B = '22222222-2222-4222-8222-222222222222'

function task(partial: Partial<Task> & { id: string }): Task {
  return {
    agent_id: 'agent-1',
    workspace_id: WID_A,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'queued',
    priority: 0,
    prompt: 'do things',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-26T10:00:00Z',
    ...partial,
  }
}

function msg(seq: number, extra: Partial<Message> = {}): Message {
  return {
    id: `m-${seq}`,
    task_id: 't1',
    seq,
    type: 'text',
    content: `content ${seq}`,
    created_at: '2026-11-26T10:00:00Z',
    ...extra,
  }
}

const runtime = (id: string, status: string): Runtime => ({
  id,
  daemon_id: 'd1',
  provider: 'pi',
  status,
  max_concurrent_tasks: 4,
  created_at: '2026-11-26T10:00:00Z',
})

const agent = (id: string, name = 'coder'): Agent => ({
  id,
  workspace_id: WID_A,
  name,
  provider: 'pi',
  max_concurrent_tasks: 4,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  created_at: '2026-11-26T10:00:00Z',
  updated_at: '2026-11-26T10:00:00Z',
})

const issue = (id: string, status: Issue['status'] = 'open', updatedAt = '2026-11-28T10:00:00Z'): Issue => ({
  id,
  workspace_id: WID_A,
  project_id: 'p1',
  title: 'issue',
  description: '',
  status,
  cwd: '/tmp',
  created_at: '2026-11-28T10:00:00Z',
  updated_at: updatedAt,
})

const workspace = (id: string, name = 'main'): Workspace => ({
  id,
  name,
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
})

const project = (id: string, workspaceId = WID_A, createdAt = '2026-11-29T01:00:00Z'): Project => ({
  id,
  workspace_id: workspaceId,
  name: `proj-${id}`,
  root_path: `/repo/${id}`,
  default_agent_id: null,
  instruction: '',
  created_at: createdAt,
  updated_at: createdAt,
})

const conversation = (id: string, projectId = 'p1', workspaceId = WID_A): Conversation => ({
  id,
  workspace_id: workspaceId,
  project_id: projectId,
  agent_id: 'agent-1',
  title: `conv-${id}`,
  archived: false,
  created_at: '2026-11-30T00:00:00Z',
  updated_at: '2026-11-30T00:00:00Z',
})

describe('issues', () => {
  it('selectIssue(null) marks the detail as explicitly closed; selecting an issue reopens it', () => {
    const store = new RealtimeStore()
    expect(store.getIssueDetailClosed()).toBe(false)
    store.upsertIssue(issue('i1'))
    store.selectIssue('i1')
    expect(store.getIssueDetailClosed()).toBe(false)
    store.selectIssue(null)
    expect(store.getSelectedIssueId()).toBeNull()
    expect(store.getIssueDetailClosed()).toBe(true)
    store.openIssue('i1')
    expect(store.getIssueDetailClosed()).toBe(false)
    // A delete is not "the user closed the pane": the flag is left as-is.
    store.selectIssue(null)
    store.removeIssue('i1')
    expect(store.getIssueDetailClosed()).toBe(true)
  })

  it('snapshot without issues (older server) yields an empty map, with issues replaces it', () => {
    const store = new RealtimeStore()
    store.upsertIssue(issue('i1'))
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [] })
    expect(store.getIssues()).toEqual([])
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [],
      issues: [issue('i2'), issue('i3')],
    })
    expect(store.getIssues().map((i) => i.id).sort()).toEqual(['i2', 'i3'])
  })

  it('ui:issue upserts by id without duplicating; ui:issue_deleted removes and clears selection', () => {
    const store = new RealtimeStore()
    store.upsertIssue(issue('i1'))
    store.upsertIssue(issue('i1', 'in_progress'))
    expect(store.getIssues().map((i) => i.status)).toEqual(['in_progress'])
    store.selectIssue('i1')
    expect(store.getSelectedIssueId()).toBe('i1')
    store.upsertComment('i1', {
      id: 'c1',
      issue_id: 'i1',
      author_type: 'member',
      type: 'comment',
      body: 'gone with the issue',
      dispatch: 'none',
      created_at: '2026-12-03T10:01:00Z',
    })
    store.removeIssue('i1')
    expect(store.getIssues()).toEqual([])
    expect(store.getSelectedIssueId()).toBeNull()
    // The thread goes with the issue (same as the removeProject cascade).
    expect(store.getIssueComments('i1')).toEqual([])
    store.removeIssue('missing')
  })

  it('sortIssues: open/in_progress first, then in_review, then done; newest updated_at first', () => {
    const sorted = sortIssues([
      issue('done', 'done', '2026-11-28T12:00:00Z'),
      issue('old-open', 'open', '2026-11-01T00:00:00Z'),
      issue('review', 'in_review'),
      issue('prog', 'in_progress', '2026-11-28T11:00:00Z'),
      issue('new-open', 'open', '2026-11-28T13:00:00Z'),
    ])
    expect(sorted.map((i) => i.id)).toEqual(['new-open', 'prog', 'old-open', 'review', 'done'])
  })

  it('openIssue switches the view and selects', () => {
    const store = new RealtimeStore()
    store.openIssue('i9')
    expect(store.getView()).toBe('issues')
    expect(store.getSelectedIssueId()).toBe('i9')
  })
})

describe('snapshot replacement', () => {
  it('replaces all maps and keeps messages', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 'old' }))
    store.appendMessages('t1', [msg(1)])
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [task({ id: 'new' })],
      runtimes: [runtime('r1', 'online')],
      agents: [agent('a1')],
    })

    expect([...store.getTasks().map((t) => t.id)]).toEqual(['new'])
    expect(store.getRuntimes().map((r) => r.id)).toEqual(['r1'])
    expect(store.getAgents().map((a) => a.id)).toEqual(['a1'])
    // transcripts survive: they arrive via ui:messages / subscribe
    expect(store.getMessages('t1').map((m) => m.seq)).toEqual([1])
  })

  it('drops a snapshot whose workspace_id does not match the current selection', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 'mine' }))
    store.applySnapshot({
      workspace_id: WID_B,
      tasks: [task({ id: 'theirs' })],
      runtimes: [],
      agents: [agent('a-foreign')],
    })
    // Nothing from the foreign frame leaked in.
    expect(store.getTasks().map((t) => t.id)).toEqual(['mine'])
    expect(store.getAgents()).toEqual([])
  })

  it('accepts the workspace_id of the current selection and merges its projects', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [],
      projects: [project('p1')],
    })
    expect(store.getProjects().map((p) => p.id)).toEqual(['p1'])
    // A stale frame for the old workspace must not clobber the new one's rows.
    store.setCurrentWorkspace(WID_B)
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [task({ id: 'stale' })],
      runtimes: [],
      agents: [],
      projects: [],
    })
    expect(store.getTasks()).toEqual([])
  })

  it('reconciles the snapshot workspace\'s projects and keeps other workspaces\' rows', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p-gone'))
    store.upsertProject({ ...project('p-b'), workspace_id: WID_B })
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [],
      projects: [project('p-kept')],
    })
    expect(store.getProjects().map((p) => p.id).sort()).toEqual(['p-b', 'p-kept'])
    expect(store.getCurrentProjects().map((p) => p.id)).toEqual(['p-kept'])
  })

  it('merges active_turns into the task mirror and drops them on the next snapshot', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const activeTurn = task({
      id: 'turn-1',
      conversation_id: 'c1',
      project_id: null,
      status: 'running',
    })
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [task({ id: 'issue-run' })],
      active_turns: [activeTurn],
      runtimes: [],
      agents: [],
    })
    expect(store.getTask('turn-1')).toEqual(activeTurn)
    const files = [{ path: 'guide.md', size: 3 }]
    store.upsertTask({ ...activeTurn, context_files: files })
    store.applySnapshot({ workspace_id: WID_A, tasks: [task({ id: 'issue-run' })], active_turns: [activeTurn], runtimes: [], agents: [] })
    expect(store.getTask('turn-1')?.context_files).toEqual(files)
    expect(store.getActiveConversationTurn('c1')?.id).toBe('turn-1')
    expect(store.getTasks().map((t) => t.id).sort()).toEqual(['issue-run', 'turn-1'])

    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [] })
    expect(store.getTask('turn-1')).toBeNull()
    expect(store.getActiveConversationTurn('c1')).toBeNull()
  })
})

describe('upserts', () => {
  it('updates task status in place without duplicating', () => {
    const store = new RealtimeStore()
    store.upsertTask(task({ id: 't1', status: 'queued' }))
    store.upsertTask(task({ id: 't1', status: 'running', started_at: '2026-11-26T10:01:00Z' }))
    const tasks = store.getTasks()
    expect(tasks).toHaveLength(1)
    expect(tasks[0].status).toBe('running')
    expect(tasks[0].started_at).toBe('2026-11-26T10:01:00Z')
  })

  it('upserting an unrelated task does not change the tasks list reference', () => {
    const store = new RealtimeStore()
    store.upsertTask(task({ id: 't1' }))
    const first = store.getTasks()
    store.upsertRuntime(runtime('r1', 'online')) // unrelated revision
    expect(store.getTasks()).toBe(first)
    store.upsertTask(task({ id: 't2' }))
    expect(store.getTasks()).not.toBe(first)
    expect(store.getTasks()).toHaveLength(2)
  })

  it('removeAgent drops the row and is a no-op for unknown ids', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [agent('a1', 'reviewer')] })
    expect(store.getAgents().map((a) => a.id)).toEqual(['a1'])
    store.removeAgent('missing')
    expect(store.getAgents().map((a) => a.id)).toEqual(['a1'])
    store.removeAgent('a1')
    expect(store.getAgents()).toEqual([])
  })

  it('runtimeOnline flips only when a runtime is online', () => {
    const store = new RealtimeStore()
    expect(store.runtimeOnline()).toBe(false)
    store.upsertRuntime(runtime('r1', 'offline'))
    expect(store.runtimeOnline()).toBe(false)
    store.upsertRuntime(runtime('r1', 'online'))
    expect(store.runtimeOnline()).toBe(true)
  })

  it('upsertRuntime replaces models wholesale so an explicit clear removes stale options', () => {
    const store = new RealtimeStore()
    const model = {
      id: 'gpt-5',
      name: 'GPT-5',
      provider: 'openai',
      api: 'openai-responses',
      reasoning: true,
      context_window: 400000,
      max_tokens: 128000,
    }
    store.upsertRuntime({ ...runtime('r1', 'online'), models: [model] })
    const before = store.getRuntimes()
    expect(before[0]?.models?.map((m) => m.id)).toEqual(['gpt-5'])

    store.upsertRuntime({ ...runtime('r1', 'online'), models: [] })
    expect(store.getRuntimes()).not.toBe(before)
    expect(store.getRuntimes()[0]?.models).toEqual([])
  })
})

describe('messages: seq dedupe and ordering', () => {
  it('appends and keeps ascending order even for out-of-order arrival', () => {
    const store = new RealtimeStore()
    store.appendMessages('t1', [msg(1), msg(2)])
    store.appendMessages('t1', [msg(5), msg(3), msg(4)])
    expect(store.getMessages('t1').map((m) => m.seq)).toEqual([1, 2, 3, 4, 5])
  })

  it('same seq → later frame wins (idempotent overwrite)', () => {
    const store = new RealtimeStore()
    store.appendMessages('t1', [msg(1, { content: 'old' })])
    store.appendMessages('t1', [msg(1, { content: 'new' })])
    const messages = store.getMessages('t1')
    expect(messages).toHaveLength(1)
    expect(messages[0].content).toBe('new')
  })

  it('duplicate batches (server replay) do not duplicate rows', () => {
    const store = new RealtimeStore()
    const batch = [msg(1), msg(2), msg(3)]
    store.appendMessages('t1', batch)
    store.appendMessages('t1', batch)
    expect(store.getMessages('t1')).toHaveLength(3)
  })

  it('lastSeq stops before the first gap so reconnect replay heals missing rows', () => {
    const store = new RealtimeStore()
    expect(store.lastSeq('t1')).toBe(0)
    store.appendMessages('t1', [msg(1), msg(7)])
    expect(store.lastSeq('t1')).toBe(1)
    store.appendMessages('t1', [msg(2), msg(3), msg(4), msg(5), msg(6)])
    expect(store.lastSeq('t1')).toBe(7)
    // A partial window that starts above 1 must replay from the beginning.
    store.appendMessages('t2', [msg(5, { task_id: 't2' })])
    expect(store.lastSeq('t2')).toBe(0)
  })

  it('messages are per-task', () => {
    const store = new RealtimeStore()
    store.appendMessages('t1', [msg(1)])
    store.appendMessages('t2', [msg(1, { task_id: 't2' })])
    expect(store.getMessages('t1')).toHaveLength(1)
    expect(store.getMessages('t2')).toHaveLength(1)
    expect(store.getMessages('t3')).toHaveLength(0)
  })
})

describe('issue comments (12-03-issue-as-thread)', () => {
  const comment = (id: string, createdAt: string, extra: Partial<Comment> = {}): Comment => ({
    id,
    issue_id: 'i1',
    author_type: 'member',
    type: 'comment',
    body: `body ${id}`,
    agent_id: null,
    source_task_id: null,
    trigger_task_id: null,
    dispatch: 'queued',
    parent_id: null,
    created_at: createdAt,
    ...extra,
  })

  it('upsertComment appends and keeps ascending created_at order', () => {
    const store = new RealtimeStore()
    store.upsertComment('i1', comment('c2', '2026-12-03T10:02:00Z'))
    store.upsertComment('i1', comment('c1', '2026-12-03T10:01:00Z'))
    expect(store.getIssueComments('i1').map((c) => c.id)).toEqual(['c1', 'c2'])
  })

  it('upsertComment dedupes by id — the NEW row wins', () => {
    const store = new RealtimeStore()
    store.upsertComment('i1', comment('c1', '2026-12-03T10:01:00Z', { body: 'old' }))
    store.upsertComment('i1', comment('c1', '2026-12-03T10:01:00Z', { body: 'new' }))
    const rows = store.getIssueComments('i1')
    expect(rows).toHaveLength(1)
    expect(rows[0].body).toBe('new')
  })

  it('same created_at → id is the tiebreak', () => {
    expect(sortComments([comment('b', 'T'), comment('a', 'T')]).map((c) => c.id)).toEqual(['a', 'b'])
  })

  it('setIssueComments MERGES, keeping a ui:comment frame that arrived first (design §6 race)', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    // The frame lands while the getIssue round trip is in flight.
    store.upsertComment('i1', comment('live', '2026-12-03T10:05:00Z'))
    // The HTTP answer only knows the older rows.
    store.setIssueComments('i1', [
      comment('c1', '2026-12-03T10:01:00Z'),
      comment('c2', '2026-12-03T10:02:00Z'),
    ])
    const rows = store.getIssueComments('i1')
    expect(rows.map((c) => c.id)).toEqual(['c1', 'c2', 'live'])
  })

  it('setIssueComments is idempotent against rows the load already knows', () => {
    const store = new RealtimeStore()
    store.setIssueComments('i1', [comment('c1', '2026-12-03T10:01:00Z')])
    store.setIssueComments('i1', [comment('c1', '2026-12-03T10:01:00Z')])
    expect(store.getIssueComments('i1')).toHaveLength(1)
  })

  it('comments are per-issue and unknown issues get the EMPTY array', () => {
    const store = new RealtimeStore()
    store.upsertComment('i1', comment('c1', '2026-12-03T10:01:00Z'))
    store.upsertComment('i2', comment('c1', '2026-12-03T10:01:00Z', { issue_id: 'i2' }))
    expect(store.getIssueComments('i1')).toHaveLength(1)
    expect(store.getIssueComments('i2')).toHaveLength(1)
    expect(store.getIssueComments('i3')).toHaveLength(0)
    expect(store.getIssueComments(null)).toHaveLength(0)
  })

  it('workspace switch clears every timeline; applySnapshot keeps it', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertComment('i1', comment('c1', '2026-12-03T10:01:00Z'))
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [], issues: [issue('i1')] })
    expect(store.getIssueComments('i1')).toHaveLength(1)
    store.setCurrentWorkspace(WID_B)
    expect(store.getIssueComments('i1')).toHaveLength(0)
  })

  it('mergeComments returns the same array when incoming is empty (copy-on-write)', () => {
    const existing = [comment('c1', '2026-12-03T10:01:00Z')]
    expect(mergeComments(existing, [])).toBe(existing)
  })
})

describe('task ordering (activity first, then newest)', () => {
  it('active tasks float above completed ones, newest first within groups', () => {
    const tasks = [
      task({ id: 'done-old', status: 'completed', created_at: '2026-11-26T09:00:00Z' }),
      task({ id: 'running', status: 'running', created_at: '2026-11-26T08:00:00Z' }),
      task({ id: 'done-new', status: 'completed', created_at: '2026-11-26T11:00:00Z' }),
      task({ id: 'queued-new', status: 'queued', created_at: '2026-11-26T10:30:00Z' }),
    ]
    // queued (not yet dispatched) is not active: running floats, then the two
    // finished/queued rows by created_at desc.
    expect(sortTasks(tasks).map((t) => t.id)).toEqual(['running', 'done-new', 'queued-new', 'done-old'])
  })

  it('cancel-requested queued tasks count as active', () => {
    expect(isTaskActive(task({ id: 'x', status: 'queued', cancel_requested_at: '2026-11-26T10:00:00Z' }))).toBe(true)
    expect(isTaskActive(task({ id: 'x', status: 'queued' }))).toBe(false)
    expect(isTaskActive(task({ id: 'x', status: 'cancelled' }))).toBe(false)
  })

  it('sorting is stable and does not mutate the input', () => {
    const input = [task({ id: 'b', created_at: '2026-11-26T10:00:00Z' }), task({ id: 'a', created_at: '2026-11-26T10:00:00Z' })]
    const out = sortTasks(input)
    expect(out.map((t) => t.id)).toEqual(['a', 'b'])
    expect(input.map((t) => t.id)).toEqual(['b', 'a'])
  })
})

describe('workspaces / projects / switching', () => {
  it('upsertWorkspace keeps rows sorted by name for the switcher', () => {
    const store = new RealtimeStore()
    store.upsertWorkspace(workspace(WID_B, 'zeta'))
    store.upsertWorkspace(workspace(WID_A, 'alpha'))
    store.upsertWorkspace(workspace(WID_A, 'alpha')) // idempotent upsert
    expect(store.getWorkspaces().map((w) => w.name)).toEqual(['alpha', 'zeta'])
    expect(store.getWorkspaces()).toBe(store.getWorkspaces())
  })

  it('upsertWorkspace normalises auto_run_config: {} / missing → disabled defaults', () => {
    const store = new RealtimeStore()
    store.upsertWorkspace(workspace(WID_A)) // no config at all (older server)
    // `{}`-shaped config from an older server: the wire may send it, the
    // store must normalise it — cast through unknown to keep the runtime
    // behaviour under test.
    store.upsertWorkspace({ ...workspace(WID_B, 'beta'), auto_run_config: {} as unknown as AutoRunConfig })
    expect(store.getWorkspaces().map((w) => w.auto_run_config)).toEqual([
      { enabled: false, timezone: 'Asia/Shanghai', max_in_flight: 2, busy: [] },
      { enabled: false, timezone: 'Asia/Shanghai', max_in_flight: 2, busy: [] },
    ])
  })

  it('upsertWorkspace keeps a real auto_run_config intact', () => {
    const store = new RealtimeStore()
    store.upsertWorkspace({
      ...workspace(WID_A),
      auto_run_config: { enabled: true, timezone: 'Europe/Berlin', max_in_flight: 3, busy: [{ days: [6], start: '23:00', end: '02:00' }] },
    })
    expect(store.getWorkspaces()[0]?.auto_run_config).toEqual({
      enabled: true,
      timezone: 'Europe/Berlin',
      max_in_flight: 3,
      busy: [{ days: [6], start: '23:00', end: '02:00' }],
    })
  })

  it('removeWorkspace drops the row and cascades its projects locally', () => {
    const store = new RealtimeStore()
    store.upsertWorkspace(workspace(WID_A))
    store.upsertWorkspace(workspace(WID_B, 'other'))
    store.upsertProject(project('p-a', WID_A))
    store.upsertProject(project('p-b', WID_B))
    store.removeWorkspace(WID_A)
    expect(store.getWorkspaces().map((w) => w.id)).toEqual([WID_B])
    expect(store.getProjects().map((p) => p.id)).toEqual(['p-b'])
    store.removeWorkspace('missing')
  })

  // Regression: deleting the CURRENT workspace left the selection on a id
  // that no longer existed — no onboarding (other workspaces left), no
  // 「选择 workspace」 state either (selection not null), socket gone.
  it('removeWorkspace clears the selection when it was the current one', () => {
    const store = new RealtimeStore()
    store.upsertWorkspace(workspace(WID_A))
    store.upsertWorkspace(workspace(WID_B, 'other'))
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 't1' }))

    store.removeWorkspace(WID_A)

    expect(store.getCurrentWorkspaceId()).toBeNull()
    expect(store.getCurrentWorkspace()).toBeNull()
    expect(window.localStorage.getItem(WORKSPACE_STORAGE_KEY)).toBeNull()
    expect(store.getTasks()).toEqual([])
    // Deleting a non-current workspace leaves the selection alone.
    store.setCurrentWorkspace(WID_B)
    store.removeWorkspace('missing')
    expect(store.getCurrentWorkspaceId()).toBe(WID_B)
  })

  it('setCurrentWorkspace persists the id and clears workspace-scoped maps', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 't1' }))
    store.appendMessages('t1', [msg(1)])
    store.upsertRuntime(runtime('r1', 'online'))
    store.upsertAgent(agent('a1'))
    store.upsertIssue(issue('i1'))
    store.selectIssue('i1')
    store.upsertProject(project('p-a', WID_A))
    expect(store.getRuntimes().map((r) => r.id)).toEqual(['r1'])
    expect(store.runtimeOnline()).toBe(true)

    store.setCurrentWorkspace(WID_B)
    expect(store.getCurrentWorkspaceId()).toBe(WID_B)
    expect(window.localStorage.getItem(WORKSPACE_STORAGE_KEY)).toBe(WID_B)
    // Everything scoped to the old workspace is gone…
    expect(store.getTasks()).toEqual([])
    // Cached selector invalidation also proves runtimes / online were bumped.
    expect(store.getRuntimes()).toEqual([])
    expect(store.runtimeOnline()).toBe(false)
    expect(store.getAgents()).toEqual([])
    expect(store.getIssues()).toEqual([])
    expect(store.getSelectedIssueId()).toBeNull()
    expect(store.getMessages('t1')).toEqual([])
    // Projects are global metadata: the old workspace's row survives in the
    // full map, but the current workspace now has none.
    expect(store.getProjects().map((p) => p.id)).toEqual(['p-a'])
    expect(store.getCurrentProjects()).toEqual([])

    // Global runtimes return with the new workspace's snapshot.
    store.applySnapshot({
      workspace_id: WID_B,
      tasks: [],
      runtimes: [runtime('r2', 'online')],
      agents: [],
    })
    expect(store.getRuntimes().map((r) => r.id)).toEqual(['r2'])
    expect(store.runtimeOnline()).toBe(true)
  })

  it('getCurrentProjects filters by the current workspace and stays sorted', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p-old', WID_A, '2026-11-28T00:00:00Z'))
    store.upsertProject(project('p-new', WID_A, '2026-11-29T00:00:00Z'))
    store.upsertProject(project('p-other', WID_B, '2026-11-30T00:00:00Z'))
    expect(store.getCurrentProjects().map((p) => p.id)).toEqual(['p-new', 'p-old'])
    expect(store.getProjects().map((p) => p.id)).toEqual(['p-other', 'p-new', 'p-old'])
  })

  it('the workspace id survives a reload from localStorage and reset() clears it', () => {
    window.localStorage.setItem(WORKSPACE_STORAGE_KEY, WID_B)
    const store = new RealtimeStore()
    expect(store.getCurrentWorkspaceId()).toBe(WID_B)
    store.reset()
    expect(store.getCurrentWorkspaceId()).toBeNull()
    expect(window.localStorage.getItem(WORKSPACE_STORAGE_KEY)).toBeNull()
  })

  // Regression (12-01-cold-start-persisted-workspace-init): on a cold start
  // with a persisted id the startup lookup returns null before any row
  // exists; the list effect's upsertWorkspace must invalidate that null.
  it('getCurrentWorkspace recomputes when the persisted row is upserted later', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    expect(store.getCurrentWorkspace()).toBeNull()
    store.upsertWorkspace(workspace(WID_A, 'alpha'))
    expect(store.getCurrentWorkspace()?.id).toBe(WID_A)
    // Stable reference across an unrelated bump, or useSyncExternalStore
    // would loop.
    const row = store.getCurrentWorkspace()
    store.upsertTask(task({ id: 't1' }))
    expect(store.getCurrentWorkspace()).toBe(row)
  })

  it('sortProjects is newest-first and stable', () => {
    const sorted = sortProjects([
      project('a', WID_A, '2026-11-28T00:00:00Z'),
      project('b', WID_A, '2026-11-30T00:00:00Z'),
      project('c', WID_A, '2026-11-30T00:00:00Z'),
    ])
    expect(sorted.map((p) => p.id)).toEqual(['b', 'c', 'a'])
  })

  it('upsertProject / removeProject keep the map consistent', () => {
    const store = new RealtimeStore()
    store.upsertProject(project('p1'))
    store.upsertProject({ ...project('p1'), name: 'renamed' })
    expect(store.getProject('p1')?.name).toBe('renamed')
    store.removeProject('p1')
    expect(store.getProject('p1')).toBeNull()
    store.removeProject('missing')
  })

  // Regression: the server broadcasts ONE ui:project_deleted frame for the
  // cascade; rows under the project used to linger as ghosts (click → 404)
  // and a selection pointing at one kept rendering a deleted row.
  it('removeProject also drops the cascaded tasks / issues / conversations and their selections', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    store.upsertProject(project('p2'))
    store.upsertTask(task({ id: 't-gone', project_id: 'p1' }))
    store.upsertTask(task({ id: 't-keep', project_id: 'p2' }))
    store.upsertIssue({ ...issue('i-gone'), project_id: 'p1' })
    store.upsertIssue({ ...issue('i-keep'), project_id: 'p2' })
    store.upsertConversation(conversation('c-gone', 'p1'))
    store.upsertConversation(conversation('c-keep', 'p2'))
    store.selectIssue('i-gone')
    store.selectConversation('c-gone')

    store.removeProject('p1')

    expect(store.getTasks().map((t) => t.id)).toEqual(['t-keep'])
    expect(store.getIssues().map((i) => i.id)).toEqual(['i-keep'])
    expect(store.getConversations().map((c) => c.id)).toEqual(['c-keep'])
    expect(store.getSelectedIssueId()).toBeNull()
    expect(store.getSelectedConversationId()).toBeNull()
  })
})

describe('agents selection (12-09-agents-master-detail)', () => {
  it('selectAgent sets the id, dedupes identical selections and bumps only agentSelection', () => {
    const store = new RealtimeStore()
    expect(store.getSelectedAgentId()).toBeNull()
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [agent('a1', 'reviewer')] })
    const before = store.getAgents()
    store.selectAgent('a1')
    expect(store.getSelectedAgentId()).toBe('a1')
    // 选行不改变 agents 列表的缓存键：同一个数组引用（useAgents 不重算）。
    expect(store.getAgents()).toBe(before)
    store.selectAgent('a1')
    expect(store.getSelectedAgentId()).toBe('a1')
    store.selectAgent(null)
    expect(store.getSelectedAgentId()).toBeNull()
  })

  it('removeAgent clears a selection pointing at the removed row and leaves another alone', () => {
    const store = new RealtimeStore()
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [agent('a1', 'reviewer'), agent('a2', 'coder')],
    })
    store.selectAgent('a1')
    store.removeAgent('a1')
    expect(store.getSelectedAgentId()).toBeNull()
    store.selectAgent('a2')
    store.removeAgent('missing')
    expect(store.getSelectedAgentId()).toBe('a2')
  })

  it('applySnapshot keeps the selection; setCurrentWorkspace clears it', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [agent('a1')] })
    store.selectAgent('a1')
    // 重连对账不清选择（与 issue / conversation 一致）：行还在列表里，
    // 页面继续渲染它；行没了由页面派生回落兜底。
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [agent('a1')] })
    expect(store.getSelectedAgentId()).toBe('a1')
    store.setCurrentWorkspace(WID_B)
    expect(store.getSelectedAgentId()).toBeNull()
  })
})

describe('projects selection (12-10-projects-master-detail)', () => {
  it('selectProject sets the id, dedupes identical selections and bumps only projectSelection', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    expect(store.getSelectedProjectId()).toBeNull()
    const before = store.getCurrentProjects()
    store.selectProject('p1')
    expect(store.getSelectedProjectId()).toBe('p1')
    // 选行不改变 projects 列表的缓存键：同一个数组引用（useCurrentProjects 不重算）。
    expect(store.getCurrentProjects()).toBe(before)
    store.selectProject('p1')
    expect(store.getSelectedProjectId()).toBe('p1')
    store.selectProject(null)
    expect(store.getSelectedProjectId()).toBeNull()
  })

  it('removeProject clears a selection pointing at the removed row and leaves another alone', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    store.upsertProject(project('p2'))
    store.selectProject('p1')
    store.removeProject('p1')
    expect(store.getSelectedProjectId()).toBeNull()
    store.selectProject('p2')
    store.removeProject('missing')
    expect(store.getSelectedProjectId()).toBe('p2')
  })

  it('applySnapshot keeps the selection; setCurrentWorkspace clears it', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [],
      projects: [project('p1')],
    })
    store.selectProject('p1')
    // 重连对账不清选择（与 agent / issue / conversation 一致）：行还在列表里，
    // 页面继续渲染它；行没了由页面派生回落兜底。
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [],
      runtimes: [],
      agents: [],
      projects: [project('p1')],
    })
    expect(store.getSelectedProjectId()).toBe('p1')
    store.setCurrentWorkspace(WID_B)
    expect(store.getSelectedProjectId()).toBeNull()
  })
})

describe('notify semantics', () => {
  it('listeners fire on changes and selectors cache per revision', () => {
    const store = new RealtimeStore()
    const listener = vi.fn()
    store.subscribe(listener)
    store.upsertTask(task({ id: 't1' }))
    expect(listener).toHaveBeenCalledTimes(1)
    // Same revision → identical array reference for the selector.
    expect(store.getTasks()).toBe(store.getTasks())
    store.upsertTask(task({ id: 't1', status: 'failed', error: 'boom' }))
    expect(listener).toHaveBeenCalledTimes(2)
    expect(store.getTasks()[0].error).toBe('boom')
  })

  it('unsubscribe stops notifications', () => {
    const store = new RealtimeStore()
    const listener = vi.fn()
    const off = store.subscribe(listener)
    off()
    store.upsertTask(task({ id: 't1' }))
    expect(listener).not.toHaveBeenCalled()
  })
})

describe('wsEverOpened', () => {
  it('flips true on the first open and survives non-open states', () => {
    const store = new RealtimeStore()
    expect(store.getWsEverOpened()).toBe(false)
    store.setWsState('open')
    expect(store.getWsEverOpened()).toBe(true)
    store.setWsState('reconnecting')
    expect(store.getWsEverOpened()).toBe(true)
  })

  it('setWsState(open) on an already-open socket stays idempotent', () => {
    const store = new RealtimeStore()
    store.setWsState('open')
    const listener = vi.fn()
    store.subscribe(listener)
    store.setWsState('open')
    expect(listener).not.toHaveBeenCalled()
    expect(store.getWsEverOpened()).toBe(true)
  })

  it('resetWsEverOpened clears it (retarget) and notifies once', () => {
    const store = new RealtimeStore()
    store.setWsState('open')
    const listener = vi.fn()
    store.subscribe(listener)
    store.resetWsEverOpened()
    expect(store.getWsEverOpened()).toBe(false)
    expect(listener).toHaveBeenCalledTimes(1)
    store.resetWsEverOpened() // already false: no duplicate notification
    expect(listener).toHaveBeenCalledTimes(1)
  })

  it('reopening after reset flips it back to true', () => {
    const store = new RealtimeStore()
    store.setWsState('open')
    store.resetWsEverOpened()
    store.setWsState('open')
    expect(store.getWsEverOpened()).toBe(true)
  })
})

describe('follow-up suggestions', () => {
  const suggestions = (label: string): FollowupSuggestion[] => [{ label, prompt: `${label}？` }]

  it('setFollowupSuggestions stores a copy and resolves the pending skeleton', () => {
    const store = new RealtimeStore()
    store.markFollowupPending('t1', 999)
    expect(store.getFollowupPending('t1')).toBe(999)
    const list = suggestions('A')
    store.setFollowupSuggestions('t1', list)
    expect(store.getFollowupSuggestions('t1')).toEqual(list)
    // A copy: mutating the caller's array must not leak into the store.
    expect(store.getFollowupSuggestions('t1')).not.toBe(list)
    expect(store.getFollowupPending('t1')).toBeNull()
    // `[]` is a real answer (generated, nothing to suggest): stored as-is and
    // resolves the skeleton the same way.
    store.markFollowupPending('t2', 1)
    store.setFollowupSuggestions('t2', [])
    expect(store.getFollowupSuggestions('t2')).toEqual([])
    expect(store.getFollowupPending('t2')).toBeNull()
  })

  it('absent suggestions share one stable EMPTY reference', () => {
    const store = new RealtimeStore()
    const empty = store.getFollowupSuggestions('nope')
    expect(empty).toEqual([])
    store.upsertTask(task({ id: 'x' })) // unrelated bump
    expect(store.getFollowupSuggestions('nope')).toBe(empty)
    expect(store.getFollowupSuggestions(null)).toBe(empty)
  })

  it('markFollowupPending / clearFollowupPending manage the absolute deadline', () => {
    const store = new RealtimeStore()
    expect(store.getFollowupPending('t1')).toBeNull()
    store.markFollowupPending('t1', 5_000)
    expect(store.getFollowupPending('t1')).toBe(5_000)
    store.markFollowupPending('t1', 6_000)
    expect(store.getFollowupPending('t1')).toBe(6_000)
    store.clearFollowupPending('t1')
    expect(store.getFollowupPending('t1')).toBeNull()
    store.clearFollowupPending('t1') // no-op
    expect(store.getFollowupPending('t1')).toBeNull()
    expect(store.getFollowupPending(null)).toBeNull()
  })

  it('seedFollowupSuggestions fills only unknown turns and ignores a missing field', () => {
    const store = new RealtimeStore()
    const live = suggestions('live')
    store.setFollowupSuggestions('t1', live)
    const stored = store.getFollowupSuggestions('t1')
    store.seedFollowupSuggestions([
      { task_id: 't1', followup_suggestions: suggestions('stale') },
      { task_id: 't2', followup_suggestions: suggestions('from replay') },
      { task_id: 't3' },
      { task_id: 't4', followup_suggestions: [] },
    ])
    // The live frame is never overwritten by the replay (same reference as before the seed).
    expect(store.getFollowupSuggestions('t1')).toBe(stored)
    expect(store.getFollowupSuggestions('t2')).toEqual(suggestions('from replay'))
    // Omitted = nothing stored: not seeded (so a later live frame is not
    // blocked by an empty entry). An explicit [] is seeded (a real answer).
    store.seedFollowupSuggestions([{ task_id: 't3', followup_suggestions: suggestions('later') }])
    expect(store.getFollowupSuggestions('t3')).toEqual(suggestions('later'))
    expect(store.getFollowupSuggestions('t4')).toEqual([])
    // Seeding again does not replace t2 either.
    store.seedFollowupSuggestions([{ task_id: 't2', followup_suggestions: suggestions('other') }])
    expect(store.getFollowupSuggestions('t2')).toEqual(suggestions('from replay'))
  })

  it('a workspace switch clears both maps; applySnapshot keeps them', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.setFollowupSuggestions('t1', suggestions('A'))
    store.markFollowupPending('t2', 1)
    // Reconnect snapshot: transcripts survive, so do the suggestions.
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [] })
    expect(store.getFollowupSuggestions('t1')).toEqual(suggestions('A'))
    expect(store.getFollowupPending('t2')).toBe(1)
    store.setCurrentWorkspace(WID_B)
    expect(store.getFollowupSuggestions('t1')).toEqual([])
    expect(store.getFollowupPending('t2')).toBeNull()
  })

  it('removeProject drops the suggestions of the cascaded tasks only', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    store.upsertProject(project('p2'))
    store.upsertTask(task({ id: 't-gone', project_id: 'p1' }))
    store.upsertTask(task({ id: 't-keep', project_id: 'p2' }))
    store.setFollowupSuggestions('t-gone', suggestions('gone'))
    store.setFollowupSuggestions('t-keep', suggestions('keep'))
    store.markFollowupPending('t-gone', 1)
    store.markFollowupPending('t-keep', 2)
    store.removeProject('p1')
    expect(store.getFollowupSuggestions('t-gone')).toEqual([])
    expect(store.getFollowupPending('t-gone')).toBeNull()
    expect(store.getFollowupSuggestions('t-keep')).toEqual(suggestions('keep'))
    expect(store.getFollowupPending('t-keep')).toBe(2)
  })

  it('reset clears both maps', () => {
    const store = new RealtimeStore()
    store.setFollowupSuggestions('t1', suggestions('A'))
    store.markFollowupPending('t1', 1)
    store.reset()
    expect(store.getFollowupSuggestions('t1')).toEqual([])
    expect(store.getFollowupPending('t1')).toBeNull()
  })

  it('isFollowupPending compares the absolute deadline against now', () => {
    expect(isFollowupPending(null, 0)).toBe(false)
    expect(isFollowupPending(100, 99)).toBe(true)
    expect(isFollowupPending(100, 100)).toBe(false)
    expect(isFollowupPending(100, 101)).toBe(false)
  })
})

describe('pure helpers', () => {
  it('maxSeq returns the last (highest) seq or null', () => {
    expect(maxSeq([])).toBeNull()
    expect(maxSeq([msg(3), msg(9)])).toBe(9)
  })

  it('mergeMessages keeps strictly ascending seq with no duplicates', () => {
    const merged = mergeMessages([msg(2), msg(4)], [msg(3), msg(4, { content: 'again' }), msg(1)])
    expect(merged.map((m) => m.seq)).toEqual([1, 2, 3, 4])
    expect(merged.find((m) => m.seq === 4)?.content).toBe('again')
  })

  it('mergeMessages returns the same array when incoming is empty', () => {
    const existing = [msg(1)]
    expect(mergeMessages(existing, [])).toBe(existing)
  })

  it('sortComments / mergeComments: ascending created_at, id tiebreak, NEW row wins on id clash', () => {
    const c = (id: string, createdAt: string, body = id): Comment => ({
      id,
      issue_id: 'i1',
      author_type: 'member',
      type: 'comment',
      body,
      agent_id: null,
      source_task_id: null,
      trigger_task_id: null,
      dispatch: 'queued',
      parent_id: null,
      created_at: createdAt,
    })
    expect(sortComments([c('b', 'T2'), c('a', 'T1')]).map((x) => x.id)).toEqual(['a', 'b'])
    const merged = mergeComments([c('c1', 'T1', 'old'), c('c2', 'T2')], [c('c0', 'T0'), c('c1', 'T1', 'new')])
    expect(merged.map((x) => x.id)).toEqual(['c0', 'c1', 'c2'])
    expect(merged.find((x) => x.id === 'c1')?.body).toBe('new')
  })
})

describe('archive: store rules (12-02-archive-bulk)', () => {
  it('removeTaskFromList drops the archived row and keeps the others', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.applySnapshot({
      workspace_id: WID_A,
      tasks: [task({ id: 't1', status: 'completed' }), task({ id: 't2', status: 'completed' })],
      runtimes: [],
      agents: [],
    })
    store.removeTaskFromList('t1')
    expect(store.getTasks().map((t) => t.id)).toEqual(['t2'])
    // An unknown id is ignored (already gone).
    store.removeTaskFromList('t1')
    expect(store.getTasks()).toHaveLength(1)
  })

  it('removeTaskFromList bumps the task and tasks revisions', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 't1', status: 'completed' }))
    const beforeTasks = store.getTasksRevision()
    store.removeTaskFromList('t1')
    expect(store.getTasksRevision()).toBe(beforeTasks + 1)
    expect(store.getTask('t1')).toBeNull()
  })

  it('removeTaskFromList is a no-op for an unknown, unselected id', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertTask(task({ id: 't1', status: 'completed' }))
    const beforeTasks = store.getTasksRevision()
    store.removeTaskFromList('missing')
    expect(store.getTasksRevision()).toBe(beforeTasks)
    expect(store.getTask('t1')).toBeDefined()
  })

  it('archived ui:task removes the row; unarchived frames still upsert', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient({ url: 'ws://example.test/ws', store })
    client.handleFrame({ type: EventUITask, payload: task({ id: 't1', status: 'completed' }) })
    client.handleFrame({ type: EventUITask, payload: task({ id: 't2', status: 'completed' }) })
    client.handleFrame({
      type: EventUITask,
      payload: task({ id: 't1', status: 'completed', archived: true, archived_at: '2026-12-02T00:00:00Z' }),
    })
    expect(store.getTasks().map((t) => t.id)).toEqual(['t2'])
    // Regression: a live (unarchived) frame still upserts.
    client.handleFrame({ type: EventUITask, payload: task({ id: 't2', status: 'failed' }) })
    expect(store.getTask('t2')?.status).toBe('failed')
  })

  it('archived ui:conversation removes the row and clears the selection; unarchived frames still upsert', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient({ url: 'ws://example.test/ws', store })
    client.handleFrame({ type: EventUIConversation, payload: { conversation: conversation('c1') } })
    client.handleFrame({ type: EventUIConversation, payload: { conversation: conversation('c2') } })
    store.selectConversation('c1')
    client.handleFrame({
      type: EventUIConversation,
      payload: { conversation: { ...conversation('c1'), archived: true } },
    })
    expect(store.getSelectedConversationId()).toBeNull()
    // The row stays flagged so an open chat renders the read-only path.
    expect(store.getConversation('c1')?.archived).toBe(true)
    // Regression: a live (unarchived) frame still upserts — e.g. restores.
    client.handleFrame({ type: EventUIConversation, payload: { conversation: conversation('c2') } })
    expect(store.getConversation('c2')?.archived).toBe(false)
    // A DIFFERENT conversation being archived leaves the selection alone.
    store.selectConversation('c2')
    client.handleFrame({
      type: EventUIConversation,
      payload: { conversation: { ...conversation('c1'), archived: true } },
    })
    expect(store.getSelectedConversationId()).toBe('c2')
  })

  it('removeConversationFromList keeps the archived row, clears a matching selection and leaves another alone', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversation('c1'))
    store.upsertConversation(conversation('c2'))
    store.selectConversation('c1')
    store.removeConversationFromList('c1')
    // The row stays flagged so ConversationView can render the defence path.
    expect(store.getConversation('c1')?.archived).toBe(true)
    expect(store.getSelectedConversationId()).toBeNull()
    store.selectConversation('c2')
    store.removeConversationFromList('c9')
    expect(store.getSelectedConversationId()).toBe('c2')
  })

  it('does not resurrect an uncached row archived during the first REST list load', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient({ url: 'ws://example.test/ws', store })
    const beforeLoad = new Map(store.getConversations().map((row) => [row.id, row]))
    store.selectConversation('c1')
    client.handleFrame({
      type: EventUIConversation,
      payload: { conversation: { ...conversation('c1'), archived: true } },
    })
    store.setConversations([conversation('c1'), conversation('c2')], beforeLoad)
    expect(store.getSelectedConversationId()).toBeNull()
    expect(store.getConversation('c1')?.archived).toBe(true)
    expect(store.getConversation('c2')?.archived).toBe(false)
    client.handleFrame({ type: EventUIConversation, payload: { conversation: conversation('c1') } })
    expect(store.getConversation('c1')?.archived).toBe(false)
  })

  it('setConversations still retains known archived rows of the current workspace', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversation('c1'))
    store.removeConversationFromList('c1')
    store.setConversations([conversation('c2')])
    expect(store.getConversations().map((c) => c.id)).toEqual(['c2', 'c1'])
    expect(store.getConversation('c1')?.archived).toBe(true)
  })

  // 12-06-archived-conversations-refresh: the conversations revision is the
  // refetch signal for the REST-backed archived tab, so every path an archive /
  // restore frame can take must bump it.
  it('upsertConversation, removeConversationFromList and setConversations bump the conversations revision', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const before = store.getConversationsRevision()
    store.upsertConversation(conversation('c1'))
    expect(store.getConversationsRevision()).toBe(before + 1)
    store.removeConversationFromList('c1')
    expect(store.getConversationsRevision()).toBe(before + 2)
    store.setConversations([conversation('c2')])
    expect(store.getConversationsRevision()).toBe(before + 3)
  })
})

// 12-13-composer-slash-commands: the daemon-probed command catalog lives in its
// own per-session map, keyed exactly like the context-usage samples. The merge
// rule differs from tsks' idempotent upsert: an OLDER fetched_at is dropped
// (a delayed REST response must not overwrite a fresher frame), an equal one
// still writes.
describe('command catalog (12-13)', () => {
  const cmd = (name: string): CommandInfo => ({
    name,
    description: '',
    source: 'prompt',
    path: `/p/${name}.md`,
    scope: 'user',
    origin: 'top-level',
  })

  function catalog(name: string, fetchedAt: string): { commands: CommandInfo[]; fetchedAt: string; runtimeId: string; piVersion: string } {
    return { commands: [cmd(name)], fetchedAt, runtimeId: 'rt1', piVersion: 'pi-1' }
  }

  it('stores a catalog under the session key and clears loading on write', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const key = conversationUsageKey('c1')
    store.setCommandLoading(key, true)
    store.setCommandCatalog(key, catalog('review', '2026-12-13T10:00:00Z'))
    const stored = store.getCommandCatalog(key)
    expect(stored?.commands.map((c) => c.name)).toEqual(['review'])
    expect(stored?.fetchedAt).toBe('2026-12-13T10:00:00Z')
    expect(stored?.runtimeId).toBe('rt1')
    expect(stored?.piVersion).toBe('pi-1')
    expect(stored?.loading).toBe(false)
  })

  it('drops an older fetched_at and lets an equal one overwrite', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const key = issueUsageKey('i1', 'a1')
    store.setCommandCatalog(key, catalog('new', '2026-12-13T10:00:05Z'))
    store.setCommandCatalog(key, catalog('old', '2026-12-13T10:00:01Z'))
    expect(store.getCommandCatalog(key)?.commands.map((c) => c.name)).toEqual(['new'])
    // 同一戳（同一秒的两次探测）仍然覆盖：没有更新的信息，但也不该被卡住。
    store.setCommandCatalog(key, catalog('same', '2026-12-13T10:00:05Z'))
    expect(store.getCommandCatalog(key)?.commands.map((c) => c.name)).toEqual(['same'])
  })

  it('creates a placeholder when only the loading bit is known', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const key = conversationUsageKey('c1')
    expect(store.getCommandCatalog(key)).toBeNull()
    store.setCommandLoading(key, true)
    // 占位记录：fetchAt 为空 = 「探测过但还没有结果」，菜单据此显示「正在读取」。
    expect(store.getCommandCatalog(key)).toMatchObject({ commands: [], fetchedAt: '', loading: true })
    store.setCommandLoading(key, false)
    expect(store.getCommandCatalog(key)?.loading).toBe(false)
  })

  it('returns a stable reference until the commands revision moves', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const key = conversationUsageKey('c1')
    store.setCommandCatalog(key, catalog('review', '2026-12-13T10:00:00Z'))
    const first = store.getCommandCatalog(key)
    // 无关更新不重算（引用稳定 = useSyncExternalStore 不会无限重渲染）。
    store.upsertTask(task({ id: 't1' }))
    expect(store.getCommandCatalog(key)).toBe(first)
    store.setCommandCatalog(key, catalog('ship', '2026-12-13T10:00:09Z'))
    expect(store.getCommandCatalog(key)).not.toBe(first)
    expect(store.getCommandCatalog(conversationUsageKey('c9'))).toBeNull()
  })

  it('clears the map on a workspace switch but survives a snapshot', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    const key = conversationUsageKey('c1')
    store.setCommandCatalog(key, catalog('review', '2026-12-13T10:00:00Z'))
    store.applySnapshot({ workspace_id: WID_A, tasks: [], runtimes: [], agents: [] })
    // ui:snapshot 不含目录：重连对账不能把它抹掉。
    expect(store.getCommandCatalog(key)?.commands).toHaveLength(1)
    store.setCurrentWorkspace(WID_B)
    expect(store.getCommandCatalog(key)).toBeNull()
  })

  it('drops a catalog whose conversation / issue was deleted', () => {
    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    store.upsertConversation(conversation('c1'))
    store.upsertIssue(issue('i1'))
    const conversationKey = conversationUsageKey('c1')
    const issueKey = issueUsageKey('i1', 'a1')
    store.setCommandCatalog(conversationKey, catalog('review', '2026-12-13T10:00:00Z'))
    store.setCommandCatalog(issueKey, catalog('review', '2026-12-13T10:00:00Z'))
    store.removeProject('p1')
    expect(store.getCommandCatalog(conversationKey)).toBeNull()
    expect(store.getCommandCatalog(issueKey)).toBeNull()
  })

  it('isolates provider, runtime and cwd while keeping the legacy Pi key', () => {
    const base = conversationUsageKey('c1')
    expect(commandCatalogKey(base)).toBe(base)
    const pi = commandCatalogKey(base, 'pi', 'rt1', '/repo')
    const codex = commandCatalogKey(base, 'codex', 'rt1', '/repo')
    const otherCwd = commandCatalogKey(base, 'codex', 'rt1', '/other')
    const otherRuntime = commandCatalogKey(base, 'codex', 'rt2', '/repo')
    expect(new Set([base, pi, codex, otherCwd, otherRuntime]).size).toBe(5)

    const store = new RealtimeStore()
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(project('p1'))
    store.upsertConversation(conversation('c1'))
    store.setCommandCatalog(codex, catalog('codex-review', '2026-12-18T10:00:00Z'))
    store.setCommandCatalog(otherCwd, catalog('other-cwd', '2026-12-18T10:00:00Z'))
    store.removeProject('p1')
    expect(store.getCommandCatalog(codex)).toBeNull()
    expect(store.getCommandCatalog(otherCwd)).toBeNull()
  })
})
