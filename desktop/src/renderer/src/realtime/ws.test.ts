// RealtimeClient tests with a fake WebSocket: backoff sequence, subscribe on
// reconnect, snapshot handling, ping/pong and server-restart reconnect.

import { describe, expect, it, beforeEach, vi } from 'vitest'
import { RealtimeClient, connectRealtime, type WSClientOptions } from './ws'
import { RealtimeStore } from '../store/realtime'
import {
  EventUISnapshot,
  EventUITask,
  EventUIMessages,
  EventUIRuntime,
  EventUIPing,
  EventUIPong,
  EventUISubscribe,
  EventUIIssue,
  EventUIIssueDeleted,
  type Agent,
  type Issue,
  type Task,
} from '../../../shared/protocol'
import type { HumanApi } from '../api/client'

const { bootstrapNinoMock } = vi.hoisted(() => ({ bootstrapNinoMock: vi.fn() }))

// The ws client calls getApi().bootstrapNino() when a snapshot lacks the
// workspace agent; everything else of HumanApi is unused here.
vi.mock('../api/client', () => ({
  getApi: (): Partial<HumanApi> => ({ bootstrapNino: (input: void) => bootstrapNinoMock(input) }),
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
  name: 'Nino',
  system_key: 'nino',
  provider: 'pi',
  max_concurrent_tasks: 1,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  created_at: '2026-11-29T00:00:00Z',
  updated_at: '2026-11-29T00:00:00Z',
})

function snapshotWithAgents(agents: Agent[]): { type: string; payload: unknown } {
  return { type: EventUISnapshot, payload: { tasks: [], runtimes: [], agents } }
}

function makeEnv(): {
  store: RealtimeStore
  scheduled: ScheduledCall[]
  flushTimers(): void
  opts(url: string): WSClientOptions
} {
  const store = new RealtimeStore()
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
  return { type: EventUISnapshot, payload: { tasks, runtimes: [], agents: [] } }
}

const task = (id: string, status = 'queued'): Task => ({
  id,
  agent_id: 'a',
  source: 'api',
  status,
  priority: 0,
  prompt: 'p',
  cwd: '/tmp',
  attempt: 1,
  max_attempts: 3,
  created_at: '2026-11-26T10:00:00Z',
})

beforeEach(() => {
  FakeSocket.instances = []
  bootstrapNinoMock.mockReset()
  // Default: a resolved POST. Individual tests override with Once/rejection.
  bootstrapNinoMock.mockResolvedValue(ninoAgent())
})

describe('connection lifecycle', () => {
  it('opens, flips ws state, and resets backoff on success', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    client.close()
    expect(socket.closed).toBe(true)
    expect(env.scheduled).toHaveLength(0)
  })
})

describe('backoff sequence', () => {
  it('doubles with ±20% jitter and caps at 30s', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
  it('snapshot replaces store and re-subscribes the open task', () => {
    const env = makeEnv()
    const store = env.store
    store.selectTask('t-42')
    store.appendMessages('t-42', [
      { id: 'm1', task_id: 't-42', seq: 3, type: 'text', content: 'x', created_at: '2026-11-26T10:00:00Z' },
    ])
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    socket.sent.length = 0

    socket.receive(snapshotFrame([task('t-42', 'running')]))
    expect(store.getTasks().map((t) => t.id)).toEqual(['t-42'])
    // reconnect backfill: after_seq = 3 (local max)
    expect(socket.sent).toHaveLength(1)
    const sent = JSON.parse(socket.sent[0]) as { type: string; payload: { task_id: string; after_seq: number } }
    expect(sent.type).toBe(EventUISubscribe)
    expect(sent.payload).toEqual({ task_id: 't-42', after_seq: 3 })
  })

  it('routes task/runtime/messages/agent frames to the store', () => {
    const env = makeEnv()
    const store = env.store
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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

  it('routes ui:issue / ui:issue_deleted frames to the store', () => {
    const env = makeEnv()
    const store = env.store
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    const issue: Issue = {
      id: 'i1',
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

  it('answers ui:ping with ui:pong and ignores garbage', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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

  it('a closed socket while disconnected schedules exactly one reconnect', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    FakeSocket.instances[0].close()
    expect(env.scheduled).toHaveLength(1)
  })
})

describe('retarget', () => {
  it('closes the old socket, dials the new URL, and resets ever-opened', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://old/api/ws'))
    client.connect()
    const first = FakeSocket.instances[0]
    first.open()
    expect(env.store.getWsEverOpened()).toBe(true)

    client.retarget('ws://new/api/ws')
    expect(client.url).toBe('ws://new/api/ws')
    expect(first.closed).toBe(true)
    expect(env.scheduled).toHaveLength(0) // immediate, no backoff timer
    expect(env.store.getWsEverOpened()).toBe(false) // judged against the NEW target
    expect(env.store.getWsState()).toBe('reconnecting')

    const second = FakeSocket.instances[1]
    expect(second.url).toBe('ws://new/api/ws')
    second.open()
    expect(env.store.getWsState()).toBe('open')
    expect(env.store.getWsEverOpened()).toBe(true)
  })

  it('a pending reconnect timer is cancelled by retarget', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://old/api/ws'))
    client.connect()
    FakeSocket.instances[0].close() // schedules a backoff reconnect
    expect(env.scheduled).toHaveLength(1)

    client.retarget('ws://new/api/ws')
    env.flushTimers() // the old timer must not fire a dial to the old URL
    expect(FakeSocket.instances).toHaveLength(2)
    expect(FakeSocket.instances[1].url).toBe('ws://new/api/ws')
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
    const client = new RealtimeClient(env.opts('ws://old/api/ws'))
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

  it('remote re-emit with the same URL redials (manual 重新连接 from the tray)', () => {
    const env = makeEnv()
    const bridge = withBridge()
    const client = connectRealtime('ws://remote/api/ws', env.store, env.opts('ws://remote/api/ws'))
    const first = FakeSocket.instances[0]
    bridge.push({ state: 'remote', wsUrl: 'ws://remote/api/ws' })
    expect(first.closed).toBe(true)
    expect(FakeSocket.instances[1].url).toBe('ws://remote/api/ws')
    client.close()
    expect(bridge.unsubscribed()).toBe(1)
  })

  it('a changed wsUrl retargets instead of redialing the old URL', () => {
    const env = makeEnv()
    const bridge = withBridge()
    const client = connectRealtime('ws://old/api/ws', env.store, env.opts('ws://old/api/ws'))
    bridge.push({ state: 'remote', wsUrl: 'ws://new/api/ws?token=t' })
    expect(FakeSocket.instances[1].url).toBe('ws://new/api/ws?token=t')
    expect(client.url).toBe('ws://new/api/ws?token=t')
    client.close()
  })
})

describe('nino bootstrap', () => {
  it('does not bootstrap when the snapshot already has the workspace agent', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()

    socket.receive(snapshotWithAgents([ninoAgent()]))
    expect(env.store.getAgents().map((a) => a.id)).toEqual(['a-nino'])
    expect(bootstrapNinoMock).not.toHaveBeenCalled()
  })

  it('bootstraps once when the snapshot lacks the workspace agent and upserts the answer', async () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
    client.connect()
    const socket = FakeSocket.instances[0]
    socket.open()
    bootstrapNinoMock.mockResolvedValue(ninoAgent())

    socket.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)
    await vi.waitFor(() => {
      expect(env.store.getAgents().some((a) => a.id === 'a-nino')).toBe(true)
    })
    expect(env.store.getAgents().find((a) => a.id === 'a-nino')?.system_key).toBe('nino')
  })

  it('sends only one bootstrap POST while the first request is still in flight', () => {
    const env = makeEnv()
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://x/api/ws'))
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
    const client = new RealtimeClient(env.opts('ws://old/api/ws'))
    client.connect()
    const first = FakeSocket.instances[0]
    first.open()
    // A bootstrap against the old target that never resolves.
    bootstrapNinoMock.mockReturnValue(new Promise(() => {}))
    first.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(1)

    client.retarget('ws://new/api/ws')
    const second = FakeSocket.instances[1]
    second.open()
    bootstrapNinoMock.mockResolvedValue(ninoAgent())
    second.receive(snapshotWithAgents([]))
    expect(bootstrapNinoMock).toHaveBeenCalledTimes(2)
    client.close()
  })
})
