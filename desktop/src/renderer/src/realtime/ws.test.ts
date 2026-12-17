// RealtimeClient tests with a fake WebSocket: backoff sequence, subscribe on
// reconnect, snapshot handling (incl. the foreign-workspace drop), global
// workspace/project frames, ping/pong and server-restart reconnect.

import { describe, expect, it, beforeEach, vi } from 'vitest'
import {
  onRealtimeRedial,
  onTaskSubscribe,
  RealtimeClient,
  connectRealtime,
  requestRealtimeRedial,
  requestTaskSubscribe,
  switchWorkspace,
  workspaceWsUrl,
  type WSClientOptions,
} from './ws'
import {
  commandCatalogKey,
  RealtimeStore,
  WORKSPACE_STORAGE_KEY,
  conversationUsageKey,
  issueUsageKey,
  realtimeStore,
} from '../store/realtime'
import { _resetCommandRequestsForTests, COMMAND_LOADING_FALLBACK_MS, loadCommandCatalog, rememberPendingCatalog, requestCommands } from '../features/composer/command-requests'
import {
  EventUISnapshot,
  EventUITask,
  EventUIMessages,
  EventUIComment,
  EventUIContextUsage,
  EventUICommands,
  EventUIFollowupSuggestions,
  EventUIRuntime,
  EventUIPing,
  EventUIPong,
  EventUISubscribe,
  EventUIIssue,
  EventUIIssueDeleted,
  EventUIConversation,
  EventUIWorkspace,
  EventUIWorkspaceDeleted,
  EventUIProject,
  EventUIProjectDeleted,
  EventUIAgent,
  type Agent,
  type CommandInfo,
  type Comment,
  type Conversation,
  type Issue,
  type Project,
  type Task,
  type Workspace,
} from '../../../shared/protocol'
import type { HumanApi } from '../api/client'

const WID_A = '11111111-1111-4111-8111-111111111111'
const WID_B = '22222222-2222-4222-8222-222222222222'

const { bootstrapNinoMock, setWorkspaceIdMock, getWorkspaceIdMock, refreshCommandsMock, listCommandsMock } = vi.hoisted(() => ({
  bootstrapNinoMock: vi.fn(),
  setWorkspaceIdMock: vi.fn(),
  getWorkspaceIdMock: vi.fn((): string | null => null),
  // 默认值：202 已下发 / 从未探测过。单个用例可以 mockResolvedValue 覆盖。
  refreshCommandsMock: vi.fn((_agentId: string, _projectId: string | null): Promise<{ request_id: string; dispatched: number }> =>
    Promise.resolve({ request_id: 'req-1', dispatched: 1 }),
  ),
  listCommandsMock: vi.fn((_agentId: string, _projectId: string | null): Promise<null> => Promise.resolve(null)),
}))

// The ws client calls getApi().bootstrapNino() when a snapshot lacks the
// workspace agent (and syncs the workspace id first); everything else of
// HumanApi is unused here.
vi.mock('../api/client', () => ({
  getApi: (): Partial<HumanApi> => ({
    bootstrapNino: (input: void) => bootstrapNinoMock(input),
    getWorkspaceId: (): string | null => getWorkspaceIdMock(),
    setWorkspaceId: (id: string) => setWorkspaceIdMock(id),
    // 斜杠命令的探测入口（12-13）：requestCommands / loadCommandCatalog 用到。
    refreshCommands: (agentId: string, projectId: string | null) => refreshCommandsMock(agentId, projectId),
    listCommands: (agentId: string, projectId: string | null) => listCommandsMock(agentId, projectId),
  }),
  resetApiErrorStatus: (): void => {},
}))

class FakeSocket {
  static instances: FakeSocket[] = []
  onopen: ((ev?: unknown) => void) | null = null
  onclose: ((ev?: unknown) => void) | null = null
  onerror: ((ev?: unknown) => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  sent: string[] = []
  closed = false

  constructor(readonly url: string) {
    FakeSocket.instances.push(this)
  }

  send(data: string): void {
    this.sent.push(data)
  }

  close(): void {
    this.closed = true
    this.onclose?.()
  }

  // test helpers
  open(): void {
    this.onopen?.()
  }

  receive(frame: unknown): void {
    this.onmessage?.({ data: typeof frame === 'string' ? frame : JSON.stringify(frame) })
  }
}

interface ScheduledCall {
  delayMs: number
  fn: () => void
  cancelled: boolean
}

/** The workspace agent as the server would return it. */
const ninoAgent = (id = 'a-nino'): Agent => ({
  id,
  workspace_id: WID_A,
  name: 'Nino',
  system_key: 'nino',
  provider: 'pi',
  max_concurrent_tasks: 1,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
})

function snapshotWithAgents(agents: Agent[], workspaceId = WID_A): { type: string; payload: unknown } {
  return { type: EventUISnapshot, payload: { workspace_id: workspaceId, tasks: [], runtimes: [], agents } }
}

function makeEnv(existing?: RealtimeStore): {
  store: RealtimeStore
  scheduled: ScheduledCall[]
  flushTimers(): void
  opts(url: string): WSClientOptions
} {
  // 默认一个隔离的 store；斜杠命令的测试必须传模块级 `realtimeStore`，因为
  // features/composer/command-requests.ts 写的就是那个单例。
  const store = existing ?? new RealtimeStore()
  const scheduled: ScheduledCall[] = []
  return {
    store,
    scheduled,
    flushTimers() {
      for (const call of scheduled) {
        if (!call.cancelled) call.fn()
      }
      scheduled.length = 0
    },
    opts(url: string) {
      return {
        url,
        store,
        socketFactory: (u) => new FakeSocket(u) as unknown as ReturnType<NonNullable<WSClientOptions['socketFactory']>>,
        scheduleReconnect: (delayMs, fn) => {
          const call: ScheduledCall = { delayMs, fn, cancelled: false }
          scheduled.push(call)
          return () => {
            call.cancelled = true
          }
        },
      }
    },
  }
}

function snapshotFrame(tasks: Task[]): { type: string; payload: unknown } {
  return { type: EventUISnapshot, payload: { workspace_id: WID_A, tasks, runtimes: [], agents: [] } }
}

const task = (id: string, status = 'queued'): Task => ({
  archived: false,
  id,
  agent_id: 'a',
  workspace_id: WID_A,
  project_id: 'p1',
  source: 'api',
  status,
  priority: 0,
  prompt: 'p',
  cwd: '/tmp',
  attempt: 1,
  max_attempts: 3,
  created_at: '2026-11-26T10:00:00Z',
})

const workspaceRow = (id: string, name = 'main'): Workspace => ({
  id,
  name,
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
})

const conversationRow = (id: string, agentId: string, projectId: string | null): Conversation => ({
  id,
  workspace_id: WID_A,
  project_id: projectId,
  agent_id: agentId,
  title: id,
  archived: false,
  created_at: '2026-12-13T09:00:00Z',
  updated_at: '2026-12-13T09:00:00Z',
})

const issueRow = (id: string, projectId = 'p1'): Issue => ({
  id,
  workspace_id: WID_A,
  project_id: projectId,
  title: id,
  description: '',
  status: 'open',
  cwd: '/tmp',
  created_at: 'x',
  updated_at: 'x',
})

const projectRow = (id: string, workspaceId = WID_A): Project => ({
  id,
  workspace_id: workspaceId,
  name: `proj-${id}`,
  root_path: `/repo/${id}`,
  default_agent_id: null,
  instruction: '',
  created_at: '2026-11-29T01:00:00Z',
  updated_at: '2026-11-29T01:00:00Z',
})

beforeEach(() => {
  FakeSocket.instances = []
  bootstrapNinoMock.mockReset()
  setWorkspaceIdMock.mockReset()
  getWorkspaceIdMock.mockReset()
  // Default: a resolved POST, and the HTTP client starts without a workspace
  // (so the first snapshot syncs it). Individual tests override.
  bootstrapNinoMock.mockResolvedValue(ninoAgent())
  getWorkspaceIdMock.mockReturnValue(null)
})

describe('connection lifecycle', () => {
  it('opens, flips ws state, and resets backoff on success', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    expect(FakeSocket.instances).toHaveLength(1)
    expect(env.store.getWsState()).toBe('connecting')

    const socket = FakeSocket.instances[0]
    socket.open()
    expect(env.store.getWsState()).toBe('open')

    socket.close()
    expect(env.store.getWsState()).toBe('reconnecting')
    expect(env.scheduled).toHaveLength(1)
    expect(env.scheduled[0].delayMs).toBeGreaterThanOrEqual(800)
    expect(env.scheduled[0].delayMs).toBeLessThanOrEqual(1200)
  })

  it('never reconnects after an intentional close()', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    client.close()
    expect(socket.closed).toBe(true)
    expect(env.scheduled).toHaveLength(0)
  })

  it('workspaceWsUrl derives the workspace-scoped socket URL', () => {
    const env = makeEnv()
    env.store.setCurrentWorkspace(WID_B)
    expect(workspaceWsUrl('ws://h:8080/api/ws?token=t', env.store)).toBe(
      `ws://h:8080/api/workspaces/${WID_B}/ws?token=t`,
    )
  })
})

describe('backoff sequence', () => {
  it('doubles with ±20% jitter and caps at 30s', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const delays: number[] = []
    for (let i = 0; i < 7; i++) {
      const socket = FakeSocket.instances[FakeSocket.instances.length - 1]
      socket.close() // never opens: counts as a failed attempt
      const call = env.scheduled[env.scheduled.length - 1]
      delays.push(call.delayMs)
      env.flushTimers()
    }
    // Failed reconnects never reopen the socket, so the attempt counter grows:
    // base 1s,2s,4s,8s,16s,30s(capped),30s with ±20% jitter.
    expect(delays[0]).toBeGreaterThanOrEqual(800)
    expect(delays[0]).toBeLessThanOrEqual(1200)
    expect(delays[1]).toBeGreaterThanOrEqual(1600)
    expect(delays[1]).toBeLessThanOrEqual(2400)
    expect(delays[2]).toBeGreaterThanOrEqual(3200)
    expect(delays[2]).toBeLessThanOrEqual(4800)
    expect(delays[5]).toBeGreaterThanOrEqual(24000)
    expect(delays[5]).toBeLessThanOrEqual(36000)
    expect(delays[6]).toBeGreaterThanOrEqual(24000)
    expect(delays[6]).toBeLessThanOrEqual(36000)
    // every delay is ≤ the 30s cap with jitter
    expect(Math.max(...delays)).toBeLessThanOrEqual(36000)
  })
})

describe('frames', () => {
  it('snapshot replaces the store and re-subscribes the explicitly subscribed task', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.appendMessages('t-42', [
      { id: 'm1', task_id: 't-42', seq: 1, type: 'text', content: 'a', created_at: '2026-11-26T10:00:00Z' },
      { id: 'm2', task_id: 't-42', seq: 2, type: 'text', content: 'b', created_at: '2026-11-26T10:00:00Z' },
      { id: 'm3', task_id: 't-42', seq: 3, type: 'text', content: 'x', created_at: '2026-11-26T10:00:00Z' },
    ])
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    // 12-03-remove-tasks-view: the store no longer holds a selected task;
    // the replay target is whatever subscribe() recorded (a RunBlock's
    // expand effect in the issue timeline).
    client.subscribe('t-42', 0)
    socket.sent.length = 0

    socket.receive(snapshotFrame([task('t-42', 'running')]))
    expect(store.getTasks().map((t) => t.id)).toEqual(['t-42'])
    // reconnect backfill: after_seq = 3 (local max)
    expect(socket.sent).toHaveLength(1)
    const sent = JSON.parse(socket.sent[0]) as { type: string; payload: { task_id: string; after_seq: number } }
    expect(sent.type).toBe(EventUISubscribe)
    expect(sent.payload).toEqual({ task_id: 't-42', after_seq: 3 })
  })

  it('subscribe() replays from after_seq 0 when nothing is cached', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    socket.sent.length = 0

    client.subscribe('t7', 0)
    expect(socket.sent).toHaveLength(1)
    const sent = JSON.parse(socket.sent[0]) as { type: string; payload: { task_id: string; after_seq: number } }
    expect(sent.type).toBe(EventUISubscribe)
    expect(sent.payload).toEqual({ task_id: 't7', after_seq: 0 })
  })

  it('a snapshot replays the explicitly subscribed task recorded before the socket existed', () => {
    // 11-30-fix-task-detail-message-replay + 12-03-remove-tasks-view: a
    // RunBlock's expand effect can subscribe() before the socket exists
    // (clientRef still null), so the snapshot branch must remember the last
    // subscribe() target itself — there is no store-side selected task
    // anymore.
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    // Cached rows up to seq 5 (live frames that already arrived): the
    // snapshot replay must resume incrementally from the store's cache.
    store.appendMessages(
      't-explicit',
      Array.from({ length: 5 }, (_, i) => ({
        id: `m${i + 1}`,
        task_id: 't-explicit',
        seq: i + 1,
        type: 'text',
        content: `m${i + 1}`,
        created_at: '2026-11-26T10:00:00Z',
      })),
    )
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    client.subscribe('t-explicit', 5)
    socket.sent.length = 0

    socket.receive(snapshotFrame([]))
    expect(socket.sent).toHaveLength(1)
    const sent = JSON.parse(socket.sent[0]) as { type: string; payload: { task_id: string; after_seq: number } }
    expect(sent.type).toBe(EventUISubscribe)
    expect(sent.payload).toEqual({ task_id: 't-explicit', after_seq: 5 })
  })

  it('re-subscribes every remembered task after reconnect with its contiguous cursor', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.appendMessages('t-a', [
      { id: 'a1', task_id: 't-a', seq: 1, type: 'text', content: '1', created_at: '2026-11-26T10:00:00Z' },
      { id: 'a2', task_id: 't-a', seq: 2, type: 'text', content: '2', created_at: '2026-11-26T10:00:00Z' },
    ])
    // seq 2 is missing locally: replay from 1 and dedupe seq 3 on arrival.
    store.appendMessages('t-b', [
      { id: 'b1', task_id: 't-b', seq: 1, type: 'text', content: '1', created_at: '2026-11-26T10:00:00Z' },
      { id: 'b3', task_id: 't-b', seq: 3, type: 'text', content: '3', created_at: '2026-11-26T10:00:00Z' },
    ])
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    client.subscribe('t-a', 0)
    client.subscribe('t-b', 0)
    socket.sent.length = 0

    socket.receive(snapshotFrame([]))
    expect(socket.sent.map((raw) => JSON.parse(raw))).toEqual([
      { type: EventUISubscribe, payload: { task_id: 't-a', after_seq: 2 } },
      { type: EventUISubscribe, payload: { task_id: 't-b', after_seq: 1 } },
    ])

    // Overlapping replay rows are idempotent and heal the hole.
    socket.receive({
      type: EventUIMessages,
      payload: {
        task_id: 't-b',
        messages: [
          { id: 'b2', task_id: 't-b', seq: 2, type: 'text', content: '2', created_at: '2026-11-26T10:00:00Z' },
          { id: 'b3', task_id: 't-b', seq: 3, type: 'text', content: '3', created_at: '2026-11-26T10:00:00Z' },
        ],
      },
    })
    expect(store.getMessages('t-b').map((m) => m.seq)).toEqual([1, 2, 3])
  })

  it('replays active_turns only for the selected conversation and keeps it transient', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
    store.upsertConversation(conversationRow('c2', 'a1', 'p1'))
    store.upsertConversation(conversationRow('c3', 'a1', 'p1'))
    store.selectConversation('c1')
    store.appendMessages('turn-c2', [
      { id: 'm1', task_id: 'turn-c2', seq: 1, type: 'text', content: '1', created_at: '2026-11-26T10:00:00Z' },
      { id: 'm3', task_id: 'turn-c2', seq: 3, type: 'text', content: '3', created_at: '2026-11-26T10:00:00Z' },
    ])
    store.appendMessages('turn-c3', [
      { id: 'n1', task_id: 'turn-c3', seq: 1, type: 'text', content: '1', created_at: '2026-11-26T10:00:00Z' },
    ])
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const snapshot = {
      type: EventUISnapshot,
      payload: {
        workspace_id: WID_A,
        tasks: [],
        active_turns: [
          { ...task('turn-c2', 'running'), conversation_id: 'c2' },
          { ...task('turn-c3', 'running'), conversation_id: 'c3' },
        ],
        runtimes: [],
        agents: [],
      },
    }
    socket.receive(snapshot)
    expect(store.getActiveConversationTurn('c2')?.id).toBe('turn-c2')
    store.selectConversation('c2')
    expect(socket.sent).toEqual([
      JSON.stringify({
        type: EventUISubscribe,
        payload: { task_id: 'turn-c2', after_seq: 1 },
      }),
    ])
    expect(store.getActiveConversationTurn('c2')?.id).toBe('turn-c2')

    socket.sent.length = 0
    store.selectConversation('c3')
    expect(socket.sent).toEqual([
      JSON.stringify({
        type: EventUISubscribe,
        payload: { task_id: 'turn-c3', after_seq: 1 },
      }),
    ])

    // A reconnect replays only the currently selected conversation, never c2.
    socket.sent.length = 0
    socket.receive(snapshot)
    expect(socket.sent).toEqual([
      JSON.stringify({
        type: EventUISubscribe,
        payload: { task_id: 'turn-c3', after_seq: 1 },
      }),
    ])
  })

  it('requestTaskSubscribe returns cleanup that removes explicit subscriptions from replay', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    const unsubscribeHandler = onTaskSubscribe((taskId) =>
      client.subscribe(taskId, store.lastSeq(taskId)),
    )
    const cleanupA = requestTaskSubscribe('t-a')
    const cleanupB = requestTaskSubscribe('t-b')
    try {
      socket.sent.length = 0
      socket.receive(snapshotFrame([]))
      expect(socket.sent.map((raw) => (JSON.parse(raw) as { payload: { task_id: string } }).payload.task_id)).toEqual([
        't-a',
        't-b',
      ])

      cleanupA()
      socket.sent.length = 0
      socket.receive(snapshotFrame([]))
      expect(socket.sent.map((raw) => (JSON.parse(raw) as { payload: { task_id: string } }).payload.task_id)).toEqual([
        't-b',
      ])

      cleanupB()
      socket.sent.length = 0
      socket.receive(snapshotFrame([]))
      expect(socket.sent).toEqual([])
    } finally {
      cleanupA()
      cleanupB()
      unsubscribeHandler()
    }

    const noop = requestTaskSubscribe('t-without-client')
    expect(noop).toEqual(expect.any(Function))
    noop()
  })

  it('drops stale workspace-scoped frames after switching workspaces', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    store.setCurrentWorkspace(WID_B)
    socket.receive({ type: EventUITask, payload: task('stale-task', 'running') })
    socket.receive({
      type: EventUIMessages,
      payload: {
        task_id: 'stale-task',
        messages: [{ id: 'm1', task_id: 'stale-task', seq: 1, type: 'text', content: 'x', created_at: 'x' }],
      },
    })
    socket.receive({ type: EventUIAgent, payload: ninoAgent() })
    socket.receive({ type: EventUIRuntime, payload: { id: 'old', provider: 'codex' } })
    expect(store.getRuntimes()).toEqual([])
    socket.receive({ type: EventUIIssue, payload: issueRow('stale-issue') })
    socket.receive({ type: EventUIConversation, payload: { conversation: conversationRow('stale-conv', 'a1', 'p1') } })
    socket.receive({
      type: EventUIFollowupSuggestions,
      payload: { task_id: 'stale-task', followup_suggestions: [{ label: 'stale', prompt: 'stale' }] },
    })

    expect(store.getTasks()).toEqual([])
    expect(store.getMessages('stale-task')).toEqual([])
    expect(store.getAgents()).toEqual([])
    expect(store.getIssues()).toEqual([])
    expect(store.getConversations()).toEqual([])
    expect(store.getFollowupSuggestions('stale-task')).toEqual([])

    // The newly scoped socket's own task frames still land.
    const next = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_B}/ws`))
    next.connect()
    FakeSocket.instances[1].receive({
      type: EventUITask,
      payload: { ...task('fresh-task', 'running'), workspace_id: WID_B },
    })
    expect(store.getTask('fresh-task')?.id).toBe('fresh-task')
  })

  it('clears cached runtimes on workspace switch and restores them from the new snapshot', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const runtime = {
      id: 'r1',
      daemon_id: 'd',
      provider: 'codex',
      status: 'online',
      max_concurrent_tasks: 4,
      created_at: 'x',
    }
    store.upsertRuntime(runtime)
    store.setCurrentWorkspace(WID_B)
    expect(store.getRuntimes()).toEqual([])
    expect(store.runtimeOnline()).toBe(false)

    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_B}/ws`))
    client.connect()
    FakeSocket.instances[0].receive({
      type: EventUISnapshot,
      payload: {
        workspace_id: WID_B,
        tasks: [],
        runtimes: [{ ...runtime, models: [] }],
        agents: [],
      },
    })
    expect(store.getRuntimes()).toEqual([{ ...runtime, models: [] }])
    expect(store.runtimeOnline()).toBe(true)
  })

  it('drops a snapshot for a foreign workspace without applying it or bootstrapping', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive(snapshotWithAgents([], WID_B))
    expect(store.getAgents()).toEqual([])
    expect(bootstrapNinoMock).not.toHaveBeenCalled()
  })

  it('routes task/runtime/messages/agent frames to the store', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive({ type: EventUITask, payload: task('t1', 'dispatched') })
    expect(store.getTasks()[0]?.status).toBe('dispatched')

    socket.receive({
      type: EventUIRuntime,
      payload: { id: 'r1', daemon_id: 'd', provider: 'pi', status: 'online', max_concurrent_tasks: 4, created_at: 'x' },
    })
    expect(store.runtimeOnline()).toBe(true)

    socket.receive({
      type: EventUIMessages,
      payload: {
        task_id: 't1',
        messages: [
          { id: 'm2', task_id: 't1', seq: 2, type: 'text', content: 'b', created_at: 'x' },
          { id: 'm1', task_id: 't1', seq: 1, type: 'text', content: 'a', created_at: 'x' },
        ],
      },
    })
    expect(store.getMessages('t1').map((m) => m.seq)).toEqual([1, 2])
  })

  it('clears runtime models immediately when a ui:runtime frame carries []', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    const runtime = {
      id: 'r1',
      daemon_id: 'd',
      provider: 'codex',
      status: 'online',
      max_concurrent_tasks: 4,
      created_at: 'x',
    }
    socket.receive({
      type: EventUIRuntime,
      payload: {
        ...runtime,
        models: [
          {
            id: 'gpt-5',
            name: 'GPT-5',
            provider: 'openai',
            api: 'openai-responses',
            reasoning: true,
            context_window: 400000,
            max_tokens: 128000,
          },
        ],
      },
    })
    expect(store.getRuntimes()[0]?.models?.map((m) => m.id)).toEqual(['gpt-5'])

    socket.receive({ type: EventUIRuntime, payload: { ...runtime, models: [] } })
    expect(store.getRuntimes()[0]?.models).toEqual([])
  })

  it('routes a ui:followup_suggestions frame to the store and drops malformed ones', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.markFollowupPending('t1', Date.now() + 75_000)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive({
      type: EventUIFollowupSuggestions,
      payload: {
        task_id: 't1',
        followup_suggestions: [
          { label: '为什么？', prompt: '为什么是这样？' },
          { label: 'bad', prompt: 42 },
        ],
      },
    })
    // The frame resolves the pending skeleton; entries with a wrong shape are dropped.
    expect(store.getFollowupSuggestions('t1')).toEqual([{ label: '为什么？', prompt: '为什么是这样？' }])
    expect(store.getFollowupPending('t1')).toBeNull()

    // Malformed payloads must not throw nor write anything.
    socket.receive({ type: EventUIFollowupSuggestions, payload: null })
    socket.receive({ type: EventUIFollowupSuggestions, payload: { task_id: 7, followup_suggestions: [] } })
    socket.receive({ type: EventUIFollowupSuggestions, payload: { task_id: 't2' } })
    expect(store.getFollowupSuggestions('t2')).toEqual([])
  })

  it('routes a ui:comment frame to the store, drops foreign workspaces and malformed ones (12-03)', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const comment: Comment = {
      id: 'c1',
      issue_id: 'i1',
      author_type: 'member',
      type: 'comment',
      body: '你好',
      agent_id: null,
      source_task_id: null,
      trigger_task_id: null,
      dispatch: 'queued',
      parent_id: null,
      created_at: '2026-12-03T10:00:00Z',
    }
    socket.receive({ type: EventUIComment, payload: { workspace_id: WID_A, issue_id: 'i1', comment } })
    expect(store.getIssueComments('i1').map((c) => c.id)).toEqual(['c1'])

    // Foreign workspace → dropped.
    socket.receive({ type: EventUIComment, payload: { workspace_id: WID_B, issue_id: 'i1', comment } })
    expect(store.getIssueComments('i1')).toHaveLength(1)

    // Malformed payloads must not throw nor write anything.
    socket.receive({ type: EventUIComment, payload: null })
    socket.receive({ type: EventUIComment, payload: { workspace_id: WID_A, issue_id: 7, comment } })
    socket.receive({ type: EventUIComment, payload: { workspace_id: WID_A, issue_id: 'i1' } })
    socket.receive({ type: EventUIComment, payload: { workspace_id: WID_A, issue_id: 'i1', comment: { nope: 1 } } })
    expect(store.getIssueComments('i1')).toHaveLength(1)
  })

  // 12-13-context-usage-ring: the gauge's live channel. Same guards as
  // ui:comment (shape + workspace), plus the two key shapes it may carry.
  it('routes a ui:context_usage frame to the store, drops foreign workspaces and malformed ones (12-13)', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const base = {
      workspace_id: WID_A,
      task_id: 't1',
      tokens: 6200,
      context_window: 10000,
      sampled_at: '2026-12-13T10:00:01Z',
    }

    // Conversation sample.
    socket.receive({ type: EventUIContextUsage, payload: { ...base, conversation_id: 'c1' } })
    expect(store.getContextUsage(conversationUsageKey('c1'))).toEqual({
      tokens: 6200,
      context_window: 10000,
      sampled_at: '2026-12-13T10:00:01Z',
    })

    // (issue, agent) sample.
    socket.receive({ type: EventUIContextUsage, payload: { ...base, issue_id: 'i1', agent_id: 'a1' } })
    expect(store.getContextUsage(issueUsageKey('i1', 'a1'))?.tokens).toBe(6200)

    // Foreign workspace → dropped (a workspace switch resets the map).
    socket.receive({
      type: EventUIContextUsage,
      payload: { ...base, workspace_id: WID_B, conversation_id: 'c1', tokens: 1 },
    })
    expect(store.getContextUsage(conversationUsageKey('c1'))?.tokens).toBe(6200)

    // Malformed payloads must not throw nor write anything.
    socket.receive({ type: EventUIContextUsage, payload: null })
    // 缺 sampled_at：没有排序依据，无法与已有样本比较新旧。
    socket.receive({
      type: EventUIContextUsage,
      payload: { ...base, conversation_id: 'c2', sampled_at: undefined },
    })
    // 既无 conversation_id 又缺 agent_id：没有可写的键。
    socket.receive({ type: EventUIContextUsage, payload: { ...base, issue_id: 'i1' } })
    expect(store.getContextUsage(conversationUsageKey('c2'))).toBeNull()
    expect(store.getContextUsage(issueUsageKey('i1', ''))).toBeNull()
    // tokens / context_window 必须是 number|null（undefined 不可）。
    socket.receive({
      type: EventUIContextUsage,
      payload: { ...base, conversation_id: 'c3', tokens: 'lots' },
    })
    expect(store.getContextUsage(conversationUsageKey('c3'))).toBeNull()
  })

  it('routes ui:issue / ui:issue_deleted frames to the store', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const issue: Issue = {
      id: 'i1',
      workspace_id: WID_A,
      project_id: 'p1',
      title: 'ship it',
      description: '',
      status: 'open',
      cwd: '/tmp',
      created_at: 'x',
      updated_at: 'x',
    }
    socket.receive({ type: EventUIIssue, payload: issue })
    expect(store.getIssues().map((i) => i.id)).toEqual(['i1'])
    socket.receive({ type: EventUIIssue, payload: { ...issue, status: 'in_progress' } })
    expect(store.getIssue('i1')?.status).toBe('in_progress')
    socket.receive({ type: EventUIIssueDeleted, payload: { id: 'i1' } })
    expect(store.getIssues()).toEqual([])
  })

  it('routes the global workspace/project frames to the store', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive({ type: EventUIWorkspace, payload: { workspace: workspaceRow(WID_B, 'second') } })
    expect(store.getWorkspaces().map((w) => w.id)).toEqual([WID_B])
    socket.receive({ type: EventUIWorkspace, payload: { workspace: workspaceRow(WID_B, 'renamed') } })
    expect(store.getWorkspaces()[0]?.name).toBe('renamed')

    socket.receive({ type: EventUIProject, payload: { project: projectRow('p-1', WID_B) } })
    expect(store.getProject('p-1')?.name).toBe('proj-p-1')
    socket.receive({ type: EventUIProjectDeleted, payload: { id: 'p-1', workspace_id: WID_B } })
    expect(store.getProject('p-1')).toBeNull()
  })

  it('ui:workspace_deleted clears the persisted selection when the current workspace dies', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.upsertProject(projectRow('p-a', WID_A))
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive({ type: EventUIWorkspaceDeleted, payload: { id: WID_B } })
    // Another workspace's cascade does not touch the selection.
    expect(store.getCurrentWorkspaceId()).toBe(WID_A)
    expect(window.localStorage.getItem(WORKSPACE_STORAGE_KEY)).toBe(WID_A)

    socket.receive({ type: EventUIWorkspaceDeleted, payload: { id: WID_A } })
    expect(store.getCurrentWorkspaceId()).toBeNull()
    expect(window.localStorage.getItem(WORKSPACE_STORAGE_KEY)).toBeNull()
    client.close()
  })

  // 12-13-composer-slash-commands: the command catalog frame. Same guard shape
  // as ui:context_usage (shape first, workspace second), then the (agent,
  // project) pair is expanded into every matching conversation key plus every
  // (issue, agent) key.
  it('routes a ui:commands frame to the matching conversation and issue keys (12-13)', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
    store.upsertConversation(conversationRow('c2', 'a1', 'p2'))
    store.upsertConversation(conversationRow('c3', 'a-other', 'p1'))
    store.upsertConversation(conversationRow('c4', 'a1', null))
    store.upsertIssue({ ...issueRow('i1'), cwd: '/repo' })
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const commands: CommandInfo[] = [
      { name: 'review', description: '审查', source: 'prompt', path: '/p/review.md', scope: 'user', origin: 'top-level' },
      { name: 'skill:ship', source: 'skill', path: '/s/ship', scope: 'project', origin: 'top-level' },
    ]
    const base = {
      workspace_id: WID_A,
      agent_id: 'a1',
      project_id: 'p1',
      runtime_id: 'rt1',
      cwd: '/repo',
      commands,
      pi_version: 'pi 1.2.3',
      fetched_at: '2026-12-13T10:00:00Z',
    }
    socket.receive({ type: EventUICommands, payload: base })

    // 对话键：(agent, project) 都对上才写。
    expect(store.getCommandCatalog(conversationUsageKey('c1'))?.commands.map((c) => c.name)).toEqual([
      'review',
      'skill:ship',
    ])
    expect(store.getCommandCatalog(conversationUsageKey('c1'))?.piVersion).toBe('pi 1.2.3')
    expect(
      store.getCommandCatalog(
        commandCatalogKey(conversationUsageKey('c1'), 'pi', 'rt1', '/repo'),
      )?.commands,
    ).toHaveLength(2)
    expect(
      store.getCommandCatalog(
        commandCatalogKey(conversationUsageKey('c1'), 'pi', '', '/repo'),
      )?.runtimeId,
    ).toBe('rt1')
    expect(store.getCommandCatalog(conversationUsageKey('c2'))).toBeNull()
    expect(store.getCommandCatalog(conversationUsageKey('c3'))).toBeNull()
    // issue 键按 (issue, 帧里的 agent) 写。
    expect(store.getCommandCatalog(issueUsageKey('i1', 'a1'))?.commands).toHaveLength(2)
    expect(
      store.getCommandCatalog(
        commandCatalogKey(issueUsageKey('i1', 'a1'), 'pi', '', '/repo'),
      )?.commands,
    ).toHaveLength(2)

    // 工作区层对话（没有 project_id）：只有它匹配。
    socket.receive({ type: EventUICommands, payload: { ...base, project_id: undefined } })
    expect(store.getCommandCatalog(conversationUsageKey('c4'))?.commands).toHaveLength(2)
    expect(
      store.getCommandCatalog(
        commandCatalogKey(conversationUsageKey('c4'), 'pi', 'rt1', ''),
      )?.commands,
    ).toHaveLength(2)
    expect(store.getCommandCatalog(conversationUsageKey('c1'))?.fetchedAt).toBe('2026-12-13T10:00:00Z')

    client.close()
  })

  it('keeps same-cwd Pi legacy keys scoped to the matching project and issue cwd', () => {
    _resetCommandRequestsForTests()
    try {
      const env = makeEnv()
      const store = env.store
      store.setCurrentWorkspace(WID_A)
      store.upsertProject({ ...projectRow('p1'), root_path: '/repo' })
      store.upsertProject({ ...projectRow('p2'), root_path: '/repo' })
      store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
      store.upsertConversation(conversationRow('c2', 'a1', 'p2'))
      store.upsertIssue({ ...issueRow('i1', 'p1'), cwd: '/repo' })
      store.upsertIssue({ ...issueRow('i2', 'p2'), cwd: '/repo' })
      store.upsertIssue({ ...issueRow('i-old', 'p1'), cwd: '/old-repo' })
      const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
      client.connect()
      const socket = FakeSocket.instances[0]
      socket.open()

      socket.receive({
        type: EventUICommands,
        payload: {
          workspace_id: WID_A,
          provider: 'pi',
          agent_id: 'a1',
          project_id: 'p1',
          runtime_id: 'rt1',
          cwd: '/repo',
          commands: [{
            name: 'review',
            source: 'prompt',
            path: '/p/review.md',
            scope: 'user',
            origin: 'top-level',
          }],
          fetched_at: '2026-12-18T10:00:00Z',
        },
      })

      const c1 = conversationUsageKey('c1')
      const c2 = conversationUsageKey('c2')
      expect(store.getCommandCatalog(c1)?.runtimeId).toBe('rt1')
      expect(store.getCommandCatalog(commandCatalogKey(c1, 'pi', 'rt1', '/repo'))?.runtimeId).toBe('rt1')
      expect(store.getCommandCatalog(commandCatalogKey(c1, 'pi', '', '/repo'))?.runtimeId).toBe('rt1')
      expect(store.getCommandCatalog(c2)).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(c2, 'pi', 'rt1', '/repo'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(c2, 'pi', '', '/repo'))).toBeNull()

      const i1 = issueUsageKey('i1', 'a1')
      const i2 = issueUsageKey('i2', 'a1')
      const iOld = issueUsageKey('i-old', 'a1')
      expect(store.getCommandCatalog(i1)?.commands).toHaveLength(1)
      expect(store.getCommandCatalog(commandCatalogKey(i1, 'pi', 'rt1', '/repo'))?.commands).toHaveLength(1)
      expect(store.getCommandCatalog(commandCatalogKey(i1, 'pi', '', '/repo'))?.commands).toHaveLength(1)
      expect(store.getCommandCatalog(i2)).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(i2, 'pi', 'rt1', '/repo'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(i2, 'pi', '', '/repo'))).toBeNull()
      expect(store.getCommandCatalog(iOld)).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(iOld, 'pi', 'rt1', '/old-repo'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(iOld, 'pi', 'rt1', '/repo'))).toBeNull()
      client.close()
    } finally {
      _resetCommandRequestsForTests()
    }
  })

  it('writes qualified Codex catalogs to concrete and runtime-less views, including project-less empty cwd', () => {
    _resetCommandRequestsForTests()
    try {
      const env = makeEnv()
      const store = env.store
      store.setCurrentWorkspace(WID_A)
      store.upsertProject({ ...projectRow('p1'), root_path: '/repo' })
      store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
      store.upsertConversation(conversationRow('c2', 'a1', 'p2'))
      store.upsertConversation(conversationRow('c4', 'a1', null))
      store.upsertIssue({ ...issueRow('i1', 'p1'), cwd: '/repo' })
      store.upsertIssue({ ...issueRow('i2', 'p2'), cwd: '/repo' })
      const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
      client.connect()
      const socket = FakeSocket.instances[0]
      socket.open()
      const skill: CommandInfo = {
        name: 'review',
        description: '审查',
        source: 'skill',
        path: '/home/u/.codex/skills/review/SKILL.md',
        scope: 'user',
        origin: 'codex',
      }
      const frame = {
        workspace_id: WID_A,
        provider: 'codex',
        agent_id: 'a1',
        project_id: 'p1',
        runtime_id: 'rt1',
        cwd: '/repo',
        commands: [skill],
        fetched_at: '2026-12-18T10:00:00Z',
      }
      socket.receive({ type: EventUICommands, payload: frame })

      const c1 = conversationUsageKey('c1')
      const concreteC1 = commandCatalogKey(c1, 'codex', 'rt1', '/repo')
      const unboundC1 = commandCatalogKey(c1, 'codex', '', '/repo')
      expect(store.getCommandCatalog(concreteC1)).toMatchObject({
        provider: 'codex',
        runtimeId: 'rt1',
        cwd: '/repo',
      })
      expect(store.getCommandCatalog(unboundC1)).toMatchObject({
        provider: 'codex',
        runtimeId: 'rt1',
        cwd: '/repo',
      })
      expect(store.getCommandCatalog(c1)).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(c1, 'codex', 'rt1', '/other'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(conversationUsageKey('c2'), 'codex', 'rt1', '/repo'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(conversationUsageKey('c2'), 'codex', '', '/repo'))).toBeNull()

      const i1 = issueUsageKey('i1', 'a1')
      expect(store.getCommandCatalog(commandCatalogKey(i1, 'codex', 'rt1', '/repo'))?.commands).toHaveLength(1)
      expect(store.getCommandCatalog(commandCatalogKey(i1, 'codex', '', '/repo'))?.runtimeId).toBe('rt1')
      expect(store.getCommandCatalog(commandCatalogKey(issueUsageKey('i2', 'a1'), 'codex', 'rt1', '/repo'))).toBeNull()
      expect(store.getCommandCatalog(commandCatalogKey(issueUsageKey('i2', 'a1'), 'codex', '', '/repo'))).toBeNull()

      // A project-less conversation's server-owned cwd differs from every
      // project, while its desktop hook can only ask with cwd=''.
      socket.receive({
        type: EventUICommands,
        payload: {
          ...frame,
          project_id: undefined,
          cwd: '/workspace-root/c4',
          fetched_at: '2026-12-18T10:01:00Z',
        },
      })
      const c4 = conversationUsageKey('c4')
      expect(store.getCommandCatalog(commandCatalogKey(c4, 'codex', 'rt1', '/workspace-root/c4'))?.cwd).toBe(
        '/workspace-root/c4',
      )
      expect(store.getCommandCatalog(commandCatalogKey(c4, 'codex', '', ''))).toMatchObject({
        runtimeId: 'rt1',
        cwd: '/workspace-root/c4',
      })
      expect(store.getCommandCatalog(commandCatalogKey(c4, 'codex', 'rt1', ''))?.cwd).toBe(
        '/workspace-root/c4',
      )
      client.close()
    } finally {
      _resetCommandRequestsForTests()
    }
  })

  it('drops foreign-workspace and malformed ui:commands frames without throwing (12-13)', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const key = conversationUsageKey('c1')
    const command: CommandInfo = {
      name: 'review',
      source: 'prompt',
      path: '/p/review.md',
      scope: 'user',
      origin: 'top-level',
    }
    const valid = {
      workspace_id: WID_A,
      agent_id: 'a1',
      project_id: 'p1',
      runtime_id: 'rt1',
      cwd: '/repo',
      commands: [command],
      fetched_at: '2026-12-13T10:00:00Z',
    }

    // 外来 workspace：整帧丢掉（切 workspace 时 store 已经清空）。
    socket.receive({ type: EventUICommands, payload: { ...valid, workspace_id: WID_B } })
    expect(store.getCommandCatalog(key)).toBeNull()

    // 畸形帧：payload 不是对象 / 缺 commands / commands 不是数组 / 缺 fetched_at。
    socket.receive({ type: EventUICommands, payload: null })
    const { commands: _omitted, ...withoutCommands } = valid
    socket.receive({ type: EventUICommands, payload: withoutCommands })
    socket.receive({ type: EventUICommands, payload: { ...valid, commands: 'review' } })
    socket.receive({ type: EventUICommands, payload: { ...valid, fetched_at: 7 } })
    // 数组里没有一条合法命令 → 当畸形帧处理（除空数组以外）。
    socket.receive({ type: EventUICommands, payload: { ...valid, commands: [{ name: 'x' }] } })
    expect(store.getCommandCatalog(key)).toBeNull()

    // 合法帧仍然照常写入 —— 上面的畸形帧没有把 handler 弄坏。
    socket.receive({ type: EventUICommands, payload: valid })
    expect(store.getCommandCatalog(key)?.commands).toHaveLength(1)
    client.close()
  })

  it('a ui:commands frame clears the loading bit and drops the 15s fallback (12-13)', () => {
    vi.useFakeTimers()
    try {
      realtimeStore.reset()
      const env = makeEnv(realtimeStore)
      const store = env.store
      store.setCurrentWorkspace(WID_A)
      store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
      const spy = vi.spyOn(store, 'setCommandLoading')
      const key = conversationUsageKey('c1')
      const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
      client.connect()
      const socket = FakeSocket.instances[0]
      socket.open()

      requestCommands(key, 'a1', 'p1')
      expect(store.getCommandCatalog(key)?.loading).toBe(true)
      spy.mockClear()

      socket.receive({
        type: EventUICommands,
        payload: {
          workspace_id: WID_A,
          agent_id: 'a1',
          project_id: 'p1',
          runtime_id: 'rt1',
          cwd: '/repo',
          commands: [],
          fetched_at: '2026-12-13T10:00:00Z',
        },
      })
      // 空数组也是一次成功的探测结果：必须落地，否则菜单永远停在「正在读取」。
      expect(store.getCommandCatalog(key)).toMatchObject({ commands: [], loading: false })
      const callsAfterFrame = spy.mock.calls.length
      // 帧到达已把回落定时器清掉：再过 15s 不该还有一次 loading 写入。
      vi.advanceTimersByTime(COMMAND_LOADING_FALLBACK_MS * 2)
      expect(spy.mock.calls).toHaveLength(callsAfterFrame)
      client.close()
    } finally {
      _resetCommandRequestsForTests()
      vi.useRealTimers()
    }
  })

  it('isolates Codex command frames by provider, runtime and effective cwd', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    store.upsertProject({ ...projectRow('p1'), root_path: '/new-repo' })
    store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
    store.upsertIssue({ ...issueRow('i-old', 'p1'), cwd: '/old-repo' })
    store.upsertIssue({ ...issueRow('i-new', 'p1'), cwd: '/new-repo' })

    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    const skill: CommandInfo = {
      name: 'review',
      description: '审查',
      source: 'skill',
      path: '/home/u/.codex/skills/review/SKILL.md',
      scope: 'user',
      origin: 'codex',
    }
    socket.receive({
      type: EventUICommands,
      payload: {
        workspace_id: WID_A,
        provider: 'codex',
        agent_id: 'a1',
        project_id: 'p1',
        runtime_id: 'rt1',
        cwd: '/old-repo',
        commands: [skill],
        fetched_at: '2026-12-18T10:00:00Z',
      },
    })

    const oldKey = commandCatalogKey(issueUsageKey('i-old', 'a1'), 'codex', 'rt1', '/old-repo')
    expect(store.getCommandCatalog(oldKey)).toMatchObject({
      provider: 'codex',
      cwd: '/old-repo',
      runtimeId: 'rt1',
    })
    // Same project/agent/runtime, but another frozen cwd or runtime must not
    // receive the catalog.
    expect(
      store.getCommandCatalog(commandCatalogKey(issueUsageKey('i-new', 'a1'), 'codex', 'rt1', '/new-repo')),
    ).toBeNull()
    expect(
      store.getCommandCatalog(commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', '/new-repo')),
    ).toBeNull()
    expect(store.getCommandCatalog(issueUsageKey('i-old', 'a1'))).toBeNull()
    expect(
      store.getCommandCatalog(commandCatalogKey(issueUsageKey('i-old', 'a1'), 'codex', 'rt2', '/old-repo')),
    ).toBeNull()

    // A frame for the moved project root refreshes the new conversation and
    // new-cwd issue, but leaves the frozen-cwd issue untouched.
    socket.receive({
      type: EventUICommands,
      payload: {
        workspace_id: WID_A,
        provider: 'codex',
        agent_id: 'a1',
        project_id: 'p1',
        runtime_id: 'rt1',
        cwd: '/new-repo',
        commands: [skill],
        fetched_at: '2026-12-18T10:06:00Z',
      },
    })
    expect(
      store.getCommandCatalog(commandCatalogKey(conversationUsageKey('c1'), 'codex', 'rt1', '/new-repo'))
        ?.fetchedAt,
    ).toBe('2026-12-18T10:06:00Z')
    expect(
      store.getCommandCatalog(commandCatalogKey(issueUsageKey('i-new', 'a1'), 'codex', 'rt1', '/new-repo'))
        ?.fetchedAt,
    ).toBe('2026-12-18T10:06:00Z')
    expect(store.getCommandCatalog(oldKey)?.fetchedAt).toBe('2026-12-18T10:00:00Z')

    // A Codex frame containing a Pi prompt row is malformed and dropped whole.
    socket.receive({
      type: EventUICommands,
      payload: {
        workspace_id: WID_A,
        provider: 'codex',
        agent_id: 'a1',
        project_id: 'p1',
        runtime_id: 'rt2',
        cwd: '/old-repo',
        commands: [{ ...skill, source: 'prompt', origin: 'top-level' }],
        fetched_at: '2026-12-18T10:05:00Z',
      },
    })
    expect(
      store.getCommandCatalog(commandCatalogKey(issueUsageKey('i-old', 'a1'), 'codex', 'rt2', '/old-repo')),
    ).toBeNull()
    client.close()
  })

  it('buffers frames for runtime-less, project-less and Pi project consumers before rows load', async () => {
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID_A)
    _resetCommandRequestsForTests()
    listCommandsMock.mockReset().mockResolvedValue(null)
    const env = makeEnv(realtimeStore)
    const store = env.store
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    const skill: CommandInfo = {
      name: 'review',
      description: '审查',
      source: 'skill',
      path: '/home/u/.codex/skills/review/SKILL.md',
      scope: 'user',
      origin: 'codex',
    }
    try {
      // No conversation row exists yet. The hook will later ask with
      // runtimeId='' and cwd='' because project-less cwd is server-owned.
      socket.receive({
        type: EventUICommands,
        payload: {
          workspace_id: WID_A,
          provider: 'codex',
          agent_id: 'a1',
          runtime_id: 'rt1',
          cwd: '/workspace-root/c-pending-codex',
          commands: [skill],
          fetched_at: '2026-12-18T10:00:00Z',
        },
      })
      const codexKey = commandCatalogKey(conversationUsageKey('c-pending-codex'), 'codex', '', '')
      expect(store.getCommandCatalog(codexKey)).toBeNull()
      await loadCommandCatalog(codexKey, 'a1', null, { provider: 'codex' }, '')
      expect(store.getCommandCatalog(codexKey)).toMatchObject({
        provider: 'codex',
        runtimeId: 'rt1',
        cwd: '/workspace-root/c-pending-codex',
      })

      // A Pi project probe received before the conversation list must also be
      // visible to the runtime-less hook partition keyed by project cwd.
      socket.receive({
        type: EventUICommands,
        payload: {
          workspace_id: WID_A,
          provider: 'pi',
          agent_id: 'a2',
          project_id: 'p-pending',
          runtime_id: 'rt-pi',
          cwd: '/repo',
          commands: [{
            name: 'ship',
            source: 'prompt',
            path: '/p/ship.md',
            scope: 'project',
            origin: 'top-level',
          }],
          pi_version: 'pi 9.9.9',
          fetched_at: '2026-12-18T10:01:00Z',
        },
      })
      const piKey = commandCatalogKey(conversationUsageKey('c-pending-pi'), 'pi', '', '/repo')
      await loadCommandCatalog(piKey, 'a2', 'p-pending', { provider: 'pi' }, '/repo')
      expect(store.getCommandCatalog(piKey)).toMatchObject({
        provider: 'pi',
        runtimeId: 'rt-pi',
        piVersion: 'pi 9.9.9',
        cwd: '/repo',
      })
      expect(listCommandsMock).not.toHaveBeenCalled()
    } finally {
      client.close()
      _resetCommandRequestsForTests()
      listCommandsMock.mockReset().mockResolvedValue(null)
    }
  })

  it('switchWorkspace clears the module-level throttle / fallback / pending state (12-13)', () => {
    vi.useFakeTimers()
    try {
      realtimeStore.reset()
      const env = makeEnv(realtimeStore)
      const store = env.store
      store.setCurrentWorkspace(WID_A)
      store.upsertConversation(conversationRow('c1', 'a1', 'p1'))
      const key = conversationUsageKey('c1')
      const loadingSpy = vi.spyOn(store, 'setCommandLoading')
      // 一个在途的探测 + 一份待用目录 + 一条节流记录。
      requestCommands(key, 'a1', 'p1')
      rememberPendingCatalog('a1', 'p1', { commands: [], fetchedAt: '2026-12-13T10:00:00Z', runtimeId: 'rt1', piVersion: '' })
      expect(refreshCommandsMock).toHaveBeenCalledTimes(1)
      loadingSpy.mockClear()

      // 切走：store 清空，模块级状态也一起清——否则 15s 后那个在途回落定时器会在
      // 新 workspace 的 store 里凭空写一条 loading 占位（design §6）。
      switchWorkspace(store, WID_B)
      expect(store.getCommandCatalog(key)).toBeNull()
      vi.advanceTimersByTime(COMMAND_LOADING_FALLBACK_MS * 2)
      expect(loadingSpy).not.toHaveBeenCalled()
      expect(store.getCommandCatalog(key)).toBeNull()

      // 切回来：节流记录已清，挂载会立刻重新探测；待用目录也不会从上个 workspace 漏过来。
      switchWorkspace(store, WID_A)
      requestCommands(key, 'a1', 'p1')
      expect(refreshCommandsMock).toHaveBeenCalledTimes(2)
      void loadCommandCatalog(conversationUsageKey('c9'), 'a1', 'p1')
      expect(listCommandsMock).toHaveBeenCalledWith('a1', 'p1')
    } finally {
      _resetCommandRequestsForTests()
      vi.useRealTimers()
    }
  })

  it('answers ui:ping with ui:pong and ignores garbage', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    socket.sent.length = 0

    socket.receive({ type: EventUIPing })
    expect(socket.sent.map((s) => (JSON.parse(s) as { type: string }).type)).toEqual([EventUIPong])

    socket.receive('not json at all')
    socket.receive({ type: 'unknown:frame' })
    expect(socket.sent).toHaveLength(1)
  })

  it('subscribe() sends the upstream frame with after_seq', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    socket.sent.length = 0
    client.subscribe('t9', 12)
    const sent = JSON.parse(socket.sent[0]) as { type: string; payload: Record<string, unknown> }
    expect(sent.type).toBe(EventUISubscribe)
    expect(sent.payload.task_id).toBe('t9')
    expect(sent.payload.after_seq).toBe(12)
  })
})

describe('server restart', () => {
  it('serverChanged() drops the socket and reconnects without backoff', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const first = FakeSocket.instances[0]
    first.open()

    client.serverChanged()
    expect(first.closed).toBe(true)
    expect(env.scheduled).toHaveLength(0) // immediate, no backoff
    expect(FakeSocket.instances).toHaveLength(2)
    expect(env.store.getWsState()).toBe('reconnecting')

    const second = FakeSocket.instances[1]
    second.open()
    expect(env.store.getWsState()).toBe('open')
  })

  it('serverChanged() keeps reconnecting when the replacement socket later drops', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    FakeSocket.instances[0].open()

    client.serverChanged()
    const second = FakeSocket.instances[1]
    second.open()
    second.close()

    expect(env.store.getWsState()).toBe('reconnecting')
    expect(env.scheduled).toHaveLength(1)
  })

  it('a closed socket while disconnected schedules exactly one reconnect', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    FakeSocket.instances[0].close()
    expect(env.scheduled).toHaveLength(1)
  })
})

describe('retarget', () => {
  it('closes the old socket, dials the new URL, and resets ever-opened', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://old/api/workspaces/${WID_A}/ws`))
    client.connect()
    const first = FakeSocket.instances[0]
    first.open()
    expect(env.store.getWsEverOpened()).toBe(true)

    client.retarget(`ws://new/api/workspaces/${WID_A}/ws`)
    expect(client.url).toBe(`ws://new/api/workspaces/${WID_A}/ws`)
    expect(first.closed).toBe(true)
    expect(env.scheduled).toHaveLength(0) // immediate, no backoff timer
    expect(env.store.getWsEverOpened()).toBe(false) // judged against the NEW target
    expect(env.store.getWsState()).toBe('reconnecting')

    const second = FakeSocket.instances[1]
    expect(second.url).toBe(`ws://new/api/workspaces/${WID_A}/ws`)
    second.open()
    expect(env.store.getWsState()).toBe('open')
    expect(env.store.getWsEverOpened()).toBe(true)
  })

  it('ignores frames still queued on the superseded socket', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://old/api/workspaces/${WID_A}/ws`))
    client.connect()
    const oldSocket = FakeSocket.instances[0]
    oldSocket.open()

    client.retarget(`ws://new/api/workspaces/${WID_A}/ws`)
    const newSocket = FakeSocket.instances[1]
    newSocket.open()
    oldSocket.receive({ type: EventUITask, payload: task('stale', 'running') })
    expect(store.getTask('stale')).toBeNull()
    newSocket.receive({ type: EventUITask, payload: task('fresh', 'running') })
    expect(store.getTask('fresh')?.id).toBe('fresh')
  })

  it('a pending reconnect timer is cancelled by retarget', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://old/api/workspaces/${WID_A}/ws`))
    client.connect()
    FakeSocket.instances[0].close() // schedules a backoff reconnect
    expect(env.scheduled).toHaveLength(1)

    client.retarget(`ws://new/api/workspaces/${WID_A}/ws`)
    env.flushTimers() // the old timer must not fire a dial to the old URL
    expect(FakeSocket.instances).toHaveLength(2)
    expect(FakeSocket.instances[1].url).toBe(`ws://new/api/workspaces/${WID_A}/ws`)
  })
})

describe('status channel lifecycle', () => {
  it('close() unwinds the nontica:status subscription', () => {
    let listener: ((status: unknown) => void) | null = null
    let unsubscribed = 0
    Object.defineProperty(window, 'nontica', {
      configurable: true,
      value: {
        onStatus: (cb: (status: unknown) => void) => {
          listener = cb
          return () => {
            unsubscribed += 1
          }
        },
      },
    })
    const env = makeEnv()
    const client = new RealtimeClient(env.opts(`ws://old/api/workspaces/${WID_A}/ws`))
    client.connect()
    client.attachStatusChannel(() => {})
    client.attachStatusChannel(() => {}) // replaces, must not double-subscribe
    expect(unsubscribed).toBe(1)
    client.close()
    expect(unsubscribed).toBe(2)
    expect(listener).not.toBeNull()
  })
})

describe('status channel semantics', () => {
  function withBridge(): { push: (status: Record<string, unknown>) => void; unsubscribed: () => number } {
    let listener: ((status: unknown) => void) | null = null
    let unsubscribed = 0
    Object.defineProperty(window, 'nontica', {
      configurable: true,
      value: {
        onStatus: (cb: (status: unknown) => void) => {
          listener = cb
          return () => {
            unsubscribed += 1
          }
        },
      },
    })
    return { push: (status) => listener?.(status), unsubscribed: () => unsubscribed }
  }

  it('the first live push after connect redials exactly once (daemon came back)', () => {
    const env = makeEnv()
    const bridge = withBridge()
    const url = `ws://remote/api/workspaces/${WID_A}/ws`
    const client = connectRealtime(url, env.store, env.opts(url))
    // Two identical live pushes in a row: only the non-live → live EDGE
    // redials. Re-emitting the same state while live must NOT kick the
    // socket out of its handshake (the 7–9ms churn this rule fixes).
    bridge.push({ state: 'running', wsUrl: url })
    bridge.push({ state: 'running', wsUrl: url })
    expect(FakeSocket.instances).toHaveLength(2)
    expect(FakeSocket.instances[1].url).toBe(url)
    // running → degraded (still live) is not an edge either.
    bridge.push({ state: 'degraded', wsUrl: url })
    expect(FakeSocket.instances).toHaveLength(2)
    client.close()
    expect(bridge.unsubscribed()).toBe(1)
  })

  it('a non-live push re-arms the edge: stopped → running redials once more', () => {
    const env = makeEnv()
    const bridge = withBridge()
    const url = `ws://remote/api/workspaces/${WID_A}/ws`
    const client = connectRealtime(url, env.store, env.opts(url))
    bridge.push({ state: 'running', wsUrl: url })
    expect(FakeSocket.instances).toHaveLength(2)
    bridge.push({ state: 'stopped', wsUrl: url })
    expect(FakeSocket.instances).toHaveLength(2)
    bridge.push({ state: 'running', wsUrl: url })
    expect(FakeSocket.instances).toHaveLength(3)
    expect(FakeSocket.instances[2].url).toBe(url)
    client.close()
  })

  it('requestRealtimeRedial dials through the registered handler, unsubscribe disarms it', () => {
    const calls: string[] = []
    const off = onRealtimeRedial(() => calls.push('dial'))
    requestRealtimeRedial()
    expect(calls).toEqual(['dial'])
    off()
    requestRealtimeRedial()
    expect(calls).toEqual(['dial'])
    // Re-registering replaces the single subscriber; the old unsubscribe
    // must not clear the new handler.
    const offB = onRealtimeRedial(() => calls.push('dial-b'))
    off()
    requestRealtimeRedial()
    expect(calls).toEqual(['dial', 'dial-b'])
    offB()
  })

  it('a changed base wsUrl retargets to the CURRENT workspace-scoped socket', () => {
    const env = makeEnv()
    const bridge = withBridge()
    env.store.setCurrentWorkspace(WID_B)
    const client = connectRealtime(`ws://old/api/workspaces/${WID_B}/ws`, env.store, {
      ...env.opts(`ws://old/api/workspaces/${WID_B}/ws`),
    })
    bridge.push({ state: 'remote', wsUrl: `ws://new/api/ws?token=t` })
    expect(FakeSocket.instances[1].url).toBe(`ws://new/api/workspaces/${WID_B}/ws?token=t`)
    client.close()
  })
})

describe('nino bootstrap', () => {
  it.each([true, false])('drops a stale Nino response after a WS change (workspace switch=%s)', async (switchAway) => {
    const env = makeEnv()
    env.store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    socket.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)
    if (switchAway) env.store.setCurrentWorkspace(WID_B)
    else socket.receive({ type: EventUIAgent, payload: { ...ninoAgent(), provider: 'codex' } })
    await Promise.resolve()
    expect(env.store.getAgents().map((a) => a.provider)).toEqual(switchAway ? [] : ['codex'])
    client.close()
  })

  it('does not bootstrap when the snapshot already has the workspace agent', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive(snapshotWithAgents([ninoAgent()]))
    expect(env.store.getAgents().map((a) => a.id)).toEqual(['a-nino'])
    expect(bootstrapNinoMock).not.toHaveBeenCalled()
  })

  it('syncs the workspace id and bootstraps once when the snapshot lacks the agent', async () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    bootstrapNinoMock.mockResolvedValue(ninoAgent())

    socket.receive(snapshotWithAgents([]))
    expect(setWorkspaceIdMock).toHaveBeenCalledWith(WID_A)
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)
    await vi.waitFor(() => {
      expect(env.store.getAgents().some((a) => a.id === 'a-nino')).toBe(true)
    })
    expect(env.store.getAgents().find((a) => a.id === 'a-nino')?.system_key).toBe('nino')
  })

  it('sends only one bootstrap POST while the first request is still in flight', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    // Never resolves: simulates a slow POST while more snapshots arrive.
    bootstrapNinoMock.mockReturnValue(new Promise(() => {}))

    socket.receive(snapshotWithAgents([]))
    socket.receive(snapshotWithAgents([]))
    socket.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)
  })

  it('retries on the next snapshot after a failed bootstrap', async () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    bootstrapNinoMock.mockRejectedValueOnce(new Error('boom'))

    socket.receive(snapshotWithAgents([]))
    await vi.waitFor(() => expect(bootstrapNinoMock).toHaveBeenCalledTimes(1))
    // Snapshot application is unaffected by the failure...
    expect(env.store.getAgents()).toEqual([])
    // Let the rejection's catch/finally settle (the in-flight guard resets
    // there) before the next snapshot.
    await new Promise<void>((resolve) => setTimeout(resolve, 0))
    // ...and the next snapshot (reconnect) triggers a fresh attempt.
    socket.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(2)
    await vi.waitFor(() => {
      expect(env.store.getAgents().some((a) => a.id === 'a-nino')).toBe(true)
    })
  })

  it('a fresh snapshot carrying Nino after bootstrap does not re-POST', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://x/api/workspaces/${WID_A}/ws`))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    bootstrapNinoMock.mockResolvedValue(ninoAgent())

    socket.receive(snapshotWithAgents([]))
    socket.receive(snapshotWithAgents([ninoAgent()]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)
  })

  it('retarget clears the in-flight guard so the new target can bootstrap', () => {
    const env = makeEnv()
    const store = env.store
    store.setCurrentWorkspace(WID_A)
    const client = new RealtimeClient(env.opts(`ws://old/api/workspaces/${WID_A}/ws`))
    client.connect()
    const first = FakeSocket.instances[0]
    first.open()
    // A bootstrap against the old target that never resolves.
    bootstrapNinoMock.mockReturnValue(new Promise(() => {}))
    first.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)

    client.retarget(`ws://new/api/workspaces/${WID_A}/ws`)
    const second = FakeSocket.instances[1]
    second.open()
    bootstrapNinoMock.mockResolvedValue(ninoAgent())
    second.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(2)
    client.close()
  })
})
