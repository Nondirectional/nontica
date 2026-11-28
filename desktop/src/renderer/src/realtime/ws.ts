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
  EventUIIssue,
  EventUIIssueDeleted,
  EventUIPing,
  EventUIPong,
  EventUISubscribe,
  type UIServerFrame,
  type UIClientFrame,
  EventUIAgentDeleted,
} from '../../../shared/protocol'
import { backoffDelayMs } from '../../../main/supervisor-logic'
import type { RealtimeStore } from '../store/realtime'
import type { SupervisorStatus } from '../../../shared/types'
import { resetApiErrorStatus } from '../api/client'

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
  /** Supervisor status subscription (set by connectRealtime); undone on close(). */
  private unsubscribeStatus: (() => void) | null = null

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

  /** Current target URL (read by connectRealtime to detect retargets). */
  get url(): string {
    return this.opts.url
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

  /** Target changed (config save / mode switch): drop the old socket and dial
   * the new URL immediately. Also clears the store's ever-opened marker so
   * "cannot reach <url>" banners judge the NEW target, not the old one. */
  retarget(url: string): void {
    this.opts.url = url
    this.opts.store.resetWsEverOpened()
    this.serverChanged()
    // A new target invalidates whatever the previous one last answered.
    resetApiErrorStatus()
  }

  close(): void {
    this.closedByUs = true
    this.clearTimer()
    this.socket?.close()
    this.socket = null
    this.unsubscribeStatus?.()
    this.unsubscribeStatus = null
  }

  /**
   * Follow `nontica:status` pushes (retarget on wsUrl change, reconnect on a
   * server restart). Idempotent: a second call replaces the first listener.
   */
  attachStatusChannel(onStatus: (status: SupervisorStatus) => void): void {
    this.unsubscribeStatus?.()
    this.unsubscribeStatus = window.nontica.onStatus(onStatus)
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
      case EventUIAgentDeleted:
        this.opts.store.removeAgent(frame.payload.id)
        break
      case EventUIIssue:
        this.opts.store.upsertIssue(frame.payload)
        break
      case EventUIIssueDeleted:
        this.opts.store.removeIssue(frame.payload.id)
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

/**
 * Create the app's single realtime client, connect it, and wire it to the
 * supervisor status channel. The returned client owns that subscription:
 * close() unwinds it, so a remount (StrictMode, Ctrl+R) leaks nothing.
 */
export function connectRealtime(url: string, store: RealtimeStore, opts?: Partial<WSClientOptions>): RealtimeClient {
  // "Never reached yet" is a property of this client, not of the store: a
  // StrictMode remount must not inherit the previous client's ever-opened.
  store.resetWsEverOpened()
  const client = new RealtimeClient({ ...opts, url, store })
  client.connect()
  client.attachStatusChannel((status: SupervisorStatus) => {
    // The supervisor retargeted us (remote switch, port change): dial the new
    // URL instead of re-connecting to the old one.
    if (status.wsUrl !== client.url) {
      client.retarget(status.wsUrl)
      return
    }
    // Reconnect eagerly when the server process came back (fresh start), and
    // when the user asks a remote client to "重新连接": the supervisor only
    // re-emits the same URL there, so this is the one place a manual redial
    // can come from.
    if (status.state === 'running' || status.state === 'degraded' || status.state === 'remote') {
      client.serverChanged()
    }
  })
  return client
}
