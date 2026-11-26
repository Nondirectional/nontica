// Realtime WS client for /api/ws.
//
// - reconnect with exponential backoff (1s ×2 → 30s cap, ±20% jitter)
// - on open: the server's first frame is ui:snapshot → store replacement
// - on reconnect: ui:subscribe{task_id, after_seq} for the currently open
//   task so its transcript backfills (design §3.2)
// - a server-status change (restart) forces close + immediate reconnect
// - ui:ping is answered with ui:pong; nothing else is sent upstream
//
// The WebSocket constructor is injectable so vitest can drive it with a fake.

import {
  EventUISnapshot,
  EventUITask,
  EventUIMessages,
  EventUIRuntime,
  EventUIAgent,
  EventUIPing,
  EventUIPong,
  EventUISubscribe,
  type UIServerFrame,
  type UIClientFrame,
} from '../../../shared/protocol'
import { backoffDelayMs } from '../../../main/supervisor-logic'
import type { RealtimeStore } from '../store/realtime'
import type { SupervisorStatus } from '../../../shared/types'

export interface WSClientOptions {
  url: string
  store: RealtimeStore
  /** Injectable WebSocket constructor (defaults to global WebSocket). */
  socketFactory?: (url: string) => Pick<WebSocket, 'close' | 'send'> & {
    onopen: ((ev?: unknown) => void) | null
    onclose: ((ev?: unknown) => void) | null
    onerror: ((ev?: unknown) => void) | null
    onmessage: ((ev: { data: unknown }) => void) | null
  }
  /** Injectable timers for tests (defaults to global setTimeout/clearTimeout). */
  scheduleReconnect?: (delayMs: number, fn: () => void) => () => void
  /**Called when a ui:frame needs routing; defaults to store handlers. */
  onFrame?: (frame: UIServerFrame) => void
}

interface FakeSocket {
  close(): void
  send(data: string): void
  onopen: ((ev?: unknown) => void) | null
  onclose: ((ev?: unknown) => void) | null
  onerror: ((ev?: unknown) => void) | null
  onmessage: ((ev: { data: unknown }) => void) | null
}

export class RealtimeClient {
  private socket: FakeSocket | null = null
  private attempt = 0
  private closedByUs = false
  private reconnectTimer: (() => void) | null = null
  private readonly schedule: (delayMs: number, fn: () => void) => () => void

  constructor(private readonly opts: WSClientOptions) {
    this.schedule =
      opts.scheduleReconnect ??
      ((delayMs, fn) => {
        const t = setTimeout(fn, delayMs)
        return () => clearTimeout(t)
      })
  }

  connect(): void {
    this.closedByUs = false
    this.openSocket()
  }

  /** Server restarted: drop the socket and reconnect right away. */
  serverChanged(): void {
    this.closedByUs = true
    this.clearTimer()
    this.socket?.close()
    this.socket = null
    this.attempt = 0
    this.openSocket()
    // openSocket labels a fresh attempt 'connecting'; a server-triggered
    // reconnect reads as 'reconnecting' until the socket opens.
    this.opts.store.setWsState('reconnecting')
  }

  close(): void {
    this.closedByUs = true
    this.clearTimer()
    this.socket?.close()
    this.socket = null
  }

  /** Ask the server to replay transcript rows with seq > afterSeq. */
  subscribe(taskId: string, afterSeq: number): void {
    this.send({ type: EventUISubscribe, payload: { task_id: taskId, after_seq: afterSeq } })
  }

  private clearTimer(): void {
    this.reconnectTimer?.()
    this.reconnectTimer = null
  }

  private openSocket(): void {
    if (this.closedByUs && this.socket === null && this.attempt < 0) return
    this.opts.store.setWsState(this.attempt === 0 ? 'connecting' : 'reconnecting')
    const ws = this.opts.socketFactory
      ? this.opts.socketFactory(this.opts.url)
      : (new WebSocket(this.opts.url) as unknown as FakeSocket)
    this.socket = ws

    ws.onopen = () => {
      this.attempt = 0
      this.opts.store.setWsState('open')
    }

    ws.onmessage = (ev) => {
      this.handleRaw(ev.data)
    }

    ws.onerror = () => {
      // close usually follows; nothing to do here.
    }

    ws.onclose = () => {
      if (this.socket !== ws) return
      this.socket = null
      if (this.closedByUs) return
      const delay = backoffDelayMs(this.attempt)
      this.attempt = Math.min(this.attempt + 1, 30)
      this.opts.store.setWsState('reconnecting')
      this.reconnectTimer = this.schedule(delay, () => {
        this.reconnectTimer = null
        this.openSocket()
      })
    }
  }

  /** Parse one raw frame and route it to the store. */
  handleRaw(data: unknown): void {
    let frame: UIServerFrame
    try {
      const parsed = JSON.parse(String(data)) as { type?: string; payload?: unknown }
      frame = parsed as UIServerFrame
    } catch {
      return
    }
    this.handleFrame(frame)
  }

  handleFrame(frame: UIServerFrame): void {
    switch (frame.type) {
      case EventUISnapshot:
        this.opts.store.applySnapshot(frame.payload)
        // After a (re)connect, backfill the transcript of the open task.
        const selected = this.opts.store.getSelectedTaskId()
        if (selected) {
          this.subscribe(selected, this.opts.store.lastSeq(selected))
        }
        break
      case EventUITask:
        this.opts.store.upsertTask(frame.payload)
        break
      case EventUIMessages:
        this.opts.store.appendMessages(frame.payload.task_id, frame.payload.messages)
        break
      case EventUIRuntime:
        this.opts.store.upsertRuntime(frame.payload)
        break
      case EventUIAgent:
        this.opts.store.upsertAgent(frame.payload)
        break
      case EventUIPing:
        this.send({ type: EventUIPong })
        break
      default:
        break
    }
  }

  private send(frame: UIClientFrame): void {
    if (!this.socket) return
    try {
      this.socket.send(JSON.stringify(frame))
    } catch {
      // sending on a closing socket; next reconnect resubscribes
    }
  }
}

/** Wire the client to the supervisor status channel: restarts reconnect. */
export function connectRealtime(url: string, store: RealtimeStore): RealtimeClient {
  const client = new RealtimeClient({ url, store })
  client.connect()
  void window.nontica.onStatus((status: SupervisorStatus) => {
    // Reconnect eagerly when the server process came back (fresh start).
    if (status.state === 'running' || status.state === 'degraded') {
      client.serverChanged()
    }
  })
  return client
}
