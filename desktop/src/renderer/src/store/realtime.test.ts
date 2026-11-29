// RealtimeStore unit tests: snapshot replacement, upserts, seq dedupe,
// ordering and selector reference stability.

import { describe, expect, it, vi } from 'vitest'
import { RealtimeStore, mergeMessages, sortTasks, isTaskActive, maxSeq, sortIssues } from './realtime'
import type { Agent, Issue, Message, Runtime, Task } from '../../../shared/protocol'

function task(partial: Partial<Task> & { id: string }): Task {
  return {
    agent_id: 'agent-1',
    source: 'api',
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
  name,
  provider: 'pi',
  max_concurrent_tasks: 4,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  created_at: '2026-11-26T10:00:00Z',
  updated_at: '2026-11-26T10:00:00Z',
})

const issue = (id: string, status: Issue['status'] = 'open', updatedAt = '2026-11-28T10:00:00Z'): Issue => ({
  id,
  title: 'issue',
  description: '',
  status,
  cwd: '/tmp',
  created_at: '2026-11-28T10:00:00Z',
  updated_at: updatedAt,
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
    store.applySnapshot({ tasks: [], runtimes: [], agents: [] })
    expect(store.getIssues()).toEqual([])
    store.applySnapshot({ tasks: [], runtimes: [], agents: [], issues: [issue('i2'), issue('i3')] })
    expect(store.getIssues().map((i) => i.id).sort()).toEqual(['i2', 'i3'])
  })

  it('ui:issue upserts by id without duplicating; ui:issue_deleted removes and clears selection', () => {
    const store = new RealtimeStore()
    store.upsertIssue(issue('i1'))
    store.upsertIssue(issue('i1', 'in_progress'))
    expect(store.getIssues().map((i) => i.status)).toEqual(['in_progress'])
    store.selectIssue('i1')
    expect(store.getSelectedIssueId()).toBe('i1')
    store.removeIssue('i1')
    expect(store.getIssues()).toEqual([])
    expect(store.getSelectedIssueId()).toBeNull()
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
    store.upsertTask(task({ id: 'old' }))
    store.appendMessages('t1', [msg(1)])
    store.applySnapshot({ tasks: [task({ id: 'new' })], runtimes: [runtime('r1', 'online')], agents: [agent('a1')] })

    expect([...store.getTasks().map((t) => t.id)]).toEqual(['new'])
    expect(store.getRuntimes().map((r) => r.id)).toEqual(['r1'])
    expect(store.getAgents().map((a) => a.id)).toEqual(['a1'])
    // transcripts survive: they arrive via ui:messages / subscribe
    expect(store.getMessages('t1').map((m) => m.seq)).toEqual([1])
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
    store.applySnapshot({ tasks: [], runtimes: [], agents: [agent('a1', 'reviewer')] })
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

  it('lastSeq feeds the subscribe after_seq', () => {
    const store = new RealtimeStore()
    expect(store.lastSeq('t1')).toBe(0)
    store.appendMessages('t1', [msg(1), msg(7)])
    expect(store.lastSeq('t1')).toBe(7)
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
})
