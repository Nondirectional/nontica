// Realtime WS client for /api/workspaces/{wid}/ws.
//
// - reconnect with exponential backoff (1s ×2 → 30s cap, ±20% jitter)
// - on open: the server's first frame is ui:snapshot → store replacement
//   (frames for a foreign workspace are dropped by the store)
// - on reconnect: ui:subscribe{task_id, after_seq} for the currently open
//   task so its transcript backfills (design §3.2)
// - a server-status change (restart) forces close + immediate reconnect
// - a workspace switch closes this client; App opens a new one for the new
//   workspace id (switchWorkspace helper)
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
  EventUIWorkspace,
  EventUIWorkspaceDeleted,
  EventUIProject,
  EventUIProjectDeleted,
  EventUIConversation,
  EventUIComment,
  EventUIContextUsage,
  EventUICommands,
  EventUIFollowupSuggestions,
  EventUIPing,
  EventUIPong,
  EventUISubscribe,
  EventUIAgentDeleted,
  type UIServerFrame,
  type UIClientFrame,
  type Comment,
  type CommandInfo,
  type FollowupSuggestion,
} from '../../../shared/protocol'
import { wsUrlFor } from '../../../shared/urls'
import { backoffDelayMs } from '../../../main/supervisor-logic'
import { conversationUsageKey, issueUsageKey, type RealtimeStore } from '../store/realtime'
import type { SupervisorStatus } from '../../../shared/types'
import { getApi, resetApiErrorStatus } from '../api/client'
import { clearCommandRequests, markCommandArrived, rememberPendingCatalog } from '../features/composer/command-requests'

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
  /** Guard against double POST /agents/nino while a snapshot-triggered
   *  bootstrap is still in flight (reconnect storms). Reset by retarget/close. */
  private ninoBootstrapping = false
  /** Last task id passed to subscribe() (11-30-fix-task-detail-message-replay):
   *  the replay target on the next snapshot. The subscribe can happen BEFORE
   *  the socket exists (RunBlock's expand effect runs while clientRef is
   *  still null during the startup race), so the snapshot branch must find
   *  the target here instead of reading any store-side selection — the store
   *  no longer tracks a selected task (12-03-remove-tasks-view). */
  private subscribedTaskId: string | null = null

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
   * "cannot reach <url>" banners judge the NEW target, not the old one.
   * The workspace id rides inside the URL (…/workspaces/{wid}/ws), so a base
   * wsUrl change re-dials the current workspace's socket. */
  retarget(url: string): void {
    this.opts.url = url
    this.opts.store.resetWsEverOpened()
    // A new target is a different server: forget the in-flight guard so the
    // new target's snapshot can trigger a fresh bootstrap if needed. (A late
    // answer from the old target is harmless — upsertAgent is idempotent.)
    this.ninoBootstrapping = false
    this.serverChanged()
    // A new target invalidates whatever the previous one last answered.
    resetApiErrorStatus()
  }

  close(): void {
    this.closedByUs = true
    this.clearTimer()
    this.socket?.close()
    this.socket = null
    this.ninoBootstrapping = false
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

  /** Ask the server to replay transcript rows with seq > afterSeq.
   *  ui:subscribe is a stateless one-shot replay server-side, so calling this
   *  repeatedly (RunBlock expansion, reconnect) has no server-side effect; the
   *  id is remembered so the next snapshot replays the same task. */
  subscribe(taskId: string, afterSeq: number): void {
    this.subscribedTaskId = taskId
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
      // A socket that never opened failed its handshake (404 unknown
      // workspace, 401 bad token, TLS) — the banner only says 「无法连接」,
      // so leave the URL (minus token) in the console for the devtools.
      if (!this.closedByUs && !this.opts.store.getWsEverOpened()) {
        console.warn('[nontica] websocket handshake failed', redactToken(this.opts.url))
      }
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
        // The store drops snapshots describing a foreign workspace (a stale
        // frame from around a switch), so bootstrap must not fire either.
        if (frame.payload.workspace_id !== this.opts.store.getCurrentWorkspaceId()) return
        this.opts.store.applySnapshot(frame.payload)
        // The workspace agent may not exist yet (fresh workspace): the server
        // is the only owner of its identity, so a missing 'nino' row triggers
        // a single idempotent bootstrap POST. Silent failure: the next
        // snapshot (after reconnect) retries. ui:agent / upsertAgent are
        // idempotent.
        this.maybeBootstrapNino()
        // After a (re)connect, backfill the transcript of the open task:
        // the one we explicitly subscribe()d (a RunBlock expansion in the
        // issue timeline, 12-03-remove-tasks-view). The store no longer has
        // a selected-task fallback (11-30-fix-task-detail-message-replay:
        // remembering the target here covers the before-the-socket race).
        const selected = this.subscribedTaskId
        if (selected) {
          this.subscribe(selected, this.opts.store.lastSeq(selected))
        }
        // The open conversation's live turn is not necessarily the subscribed task; backfill
        // it too so deltas missed while disconnected are not lost.
        const turn = this.opts.store.getActiveConversationTurn(this.opts.store.getSelectedConversationId())
        if (turn && turn.id !== selected) {
          this.subscribe(turn.id, this.opts.store.lastSeq(turn.id))
        }
        break
      case EventUITask:
        // Archived rows leave the active task map; live rows upsert as usual.
        if (frame.payload.archived) this.opts.store.removeTaskFromList(frame.payload.id)
        else this.opts.store.upsertTask(frame.payload)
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
      // The four global frames arrive on every workspace socket: the workspace
      // list is cross-workspace metadata every switcher needs.
      case EventUIWorkspace:
        this.opts.store.upsertWorkspace(frame.payload.workspace)
        break
      case EventUIWorkspaceDeleted:
        this.opts.store.removeWorkspace(frame.payload.id)
        // The cascade removed the workspace we are connected to: re-enter the
        // onboarding flow (clears the persisted selection; the next snapshot
        // would be dropped anyway).
        if (this.opts.store.getCurrentWorkspaceId() === frame.payload.id) {
          switchWorkspace(this.opts.store, '')
        }
        break
      case EventUIProject:
        this.opts.store.upsertProject(frame.payload.project)
        break
      case EventUIProjectDeleted:
        this.opts.store.removeProject(frame.payload.id)
        break
      case EventUIConversation:
        // Mirror of the ui:task branch: an archived conversation leaves the
        // active list (clearing a matching selection), live rows upsert as
        // usual. Restore frames carry archived=false and still upsert.
        if (frame.payload.conversation.archived) this.opts.store.removeConversationFromList(frame.payload.conversation.id)
        else this.opts.store.upsertConversation(frame.payload.conversation)
        break
      case EventUIComment: {
        // Minimal shape guard: a malformed frame must not throw inside the
        // socket handler. Workspace guard: frames for a foreign workspace
        // are dropped, same rule as ui:snapshot / ui:conversation.
        const payload: unknown = frame.payload
        if (payload === null || typeof payload !== 'object') break
        const { workspace_id, issue_id, comment } = payload as {
          workspace_id?: unknown
          issue_id?: unknown
          comment?: unknown
        }
        if (typeof workspace_id !== 'string' || typeof issue_id !== 'string') break
        if (workspace_id !== this.opts.store.getCurrentWorkspaceId()) break
        if (comment === null || typeof comment !== 'object') break
        const c = comment as { id?: unknown }
        if (typeof c.id !== 'string') break
        this.opts.store.upsertComment(issue_id, comment as Comment)
        break
      }
      case EventUIFollowupSuggestions: {
        // Minimal shape guard: the store indexes by task_id and copies the
        // list; a malformed frame must not throw inside the socket handler.
        const payload: unknown = frame.payload
        if (payload === null || typeof payload !== 'object') break
        const { task_id, followup_suggestions } = payload as { task_id?: unknown; followup_suggestions?: unknown }
        if (typeof task_id !== 'string' || !Array.isArray(followup_suggestions)) break
        this.opts.store.setFollowupSuggestions(
          task_id,
          followup_suggestions.filter(
            (s): s is FollowupSuggestion =>
              typeof s === 'object' && s !== null && typeof s.label === 'string' && typeof s.prompt === 'string',
          ),
        )
        break
      }
      case EventUIContextUsage: {
        // Shape guard + workspace guard, same rule as ui:comment: a malformed
        // or foreign sample must not touch the store (a switch resets it).
        const payload: unknown = frame.payload
        if (payload === null || typeof payload !== 'object') break
        const { workspace_id, conversation_id, issue_id, agent_id, task_id, tokens, context_window, sampled_at } =
          payload as Record<string, unknown>
        if (typeof workspace_id !== 'string' || workspace_id !== this.opts.store.getCurrentWorkspaceId()) break
        if (typeof task_id !== 'string' || typeof sampled_at !== 'string') break
        // Empty ids are refused: they would store a 'conversation:' / 'issue:x:'
        // key that no component ever reads.
        const hasConversation = typeof conversation_id === 'string' && conversation_id !== ''
        const hasIssueAgent =
          typeof issue_id === 'string' && issue_id !== '' && typeof agent_id === 'string' && agent_id !== ''
        if (!hasConversation && !hasIssueAgent) break
        if (!(tokens === null || typeof tokens === 'number')) break
        if (!(context_window === null || typeof context_window === 'number')) break
        this.opts.store.upsertContextUsageFrame({
          workspace_id,
          conversation_id: typeof conversation_id === 'string' ? conversation_id : undefined,
          issue_id: typeof issue_id === 'string' ? issue_id : undefined,
          agent_id: typeof agent_id === 'string' ? agent_id : undefined,
          task_id,
          tokens,
          context_window,
          sampled_at,
        })
        break
      }
      case EventUICommands: {
        // 命令目录（12-13-composer-slash-commands）：shape guard + workspace guard，
        // 与 ui:context_usage / ui:comment 同一套规则——畸形帧不写不抛，外来
        // workspace 的帧丢掉（切 workspace 时 store 已经清空）。
        const payload: unknown = frame.payload
        if (payload === null || typeof payload !== 'object') break
        const { workspace_id, agent_id, project_id, runtime_id, cwd, commands, pi_version, fetched_at } = payload as Record<
          string,
          unknown
        >
        if (typeof workspace_id !== 'string' || workspace_id !== this.opts.store.getCurrentWorkspaceId()) break
        if (
          typeof agent_id !== 'string' ||
          typeof runtime_id !== 'string' ||
          typeof cwd !== 'string' ||
          typeof fetched_at !== 'string'
        ) {
          break
        }
        if (agent_id === '' || fetched_at === '' || !Array.isArray(commands)) break
        const infos = commands.filter(
          (c): c is CommandInfo =>
            typeof c === 'object' &&
            c !== null &&
            typeof (c as Record<string, unknown>).name === 'string' &&
            typeof (c as Record<string, unknown>).path === 'string' &&
            typeof (c as Record<string, unknown>).source === 'string' &&
            typeof (c as Record<string, unknown>).scope === 'string' &&
            typeof (c as Record<string, unknown>).origin === 'string',
        )
        // 一个合法项也没有的帧丢掉，除非帧里本来就是 `[]`（机器上没有任何自定义
        // 命令）——后者必须落地，否则菜单会一直停在「正在读取」。
        if (commands.length > 0 && infos.length === 0) break
        const catalog = {
          commands: infos,
          fetchedAt: fetched_at,
          runtimeId: runtime_id,
          piVersion: typeof pi_version === 'string' ? pi_version : '',
        }
        const projectKey = typeof project_id === 'string' && project_id !== '' ? project_id : null
        // 帧可能先于列表到达（对话 / issue 行还没载入）：按 agent+project 记一份
        // 待用目录，首屏 loadCommandCatalog 在 store 没命中时取用。
        rememberPendingCatalog(agent_id, projectKey, catalog)
        const keys = new Set<string>()
        // 对话键：一个对话 = 一个 pi 会话 = 一条命令目录，过滤条件与 server 侧的
        // (agent_id, project_id) 一致。
        for (const conversation of this.opts.store.getConversations()) {
          if (conversation.agent_id !== agent_id) continue
          if ((conversation.project_id ?? null) !== projectKey) continue
          keys.add(conversationUsageKey(conversation.id))
        }
        // issue 键：一个 issue 的 pi 会话按 agent 分，所以每个 issue 都写
        // (issue, 帧里的 agent)。写的范围比当下需要的宽一点是故意的：
        // IssueDetail 的 composer agent 随时可能切换。
        for (const issue of this.opts.store.getIssues()) keys.add(issueUsageKey(issue.id, agent_id))
        for (const key of keys) {
          this.opts.store.setCommandCatalog(key, catalog)
          markCommandArrived(key)
        }
        break
      }
      case EventUIPing:
        this.send({ type: EventUIPong })
        break
      default:
        break
    }
  }

  /** POST /agents/nino once when the snapshot lacks the workspace agent. */
  private maybeBootstrapNino(): void {
    if (this.ninoBootstrapping) return
    const store = this.opts.store
    if (store.getAgents().some((a) => a.system_key === 'nino')) return
    const api = getApi()
    if (api.getWorkspaceId() !== store.getCurrentWorkspaceId()) {
      api.setWorkspaceId(store.getCurrentWorkspaceId() ?? '')
    }
    this.ninoBootstrapping = true
    api.bootstrapNino()
      .then((agent) => store.upsertAgent(agent))
      .catch(() => {})
      .finally(() => {
        this.ninoBootstrapping = false
      })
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
  // Track the supervisor's BASE wsUrl: the workspace id rides inside the
  // dialed URL, so retarget comparisons and re-dials must go through
  // workspaceWsUrl() with the store's current selection.
  let statusBaseWsUrl = url
  // Edge-triggered redial (task 12-01-cold-start-persisted-workspace-init):
  // re-dial only on a non-live → live transition. A running → running (or
  // running → degraded) re-emit is NOT a redial — it used to kick the socket
  // out of its handshake, causing a connected/disconnected churn in the
  // server log. `liveSeen` starts false, so the FIRST live push after
  // connect still redials once (covers the daemon-just-restarted case).
  let liveSeen = false
  client.attachStatusChannel((status: SupervisorStatus) => {
    // The supervisor retargeted us (remote switch, port change): dial the new
    // URL instead of re-connecting to the old one.
    if (status.wsUrl !== statusBaseWsUrl) {
      statusBaseWsUrl = status.wsUrl
      client.retarget(workspaceWsUrl(status.wsUrl, store))
      liveSeen = true
      return
    }
    // A non-live → live transition means the server process came back
    // (fresh start): reconnect eagerly. Manual redials go through the
    // explicit requestRealtimeRedial() channel instead — a remote-mode
    // 重新连接 only re-emits the identical state, so it would never trip
    // this edge.
    const live = status.state === 'running' || status.state === 'degraded' || status.state === 'remote'
    if (live && !liveSeen) {
      liveSeen = true
      client.serverChanged()
      return
    }
    if (!live) liveSeen = false
  })
  // Expanded run transcripts inside the issue timeline subscribe through
  // here (requestTaskSubscribe); see the channel's comment above.
  const unsubscribeTaskSubscribe = onTaskSubscribe((taskId) => {
    client.subscribe(taskId, store.lastSeq(taskId))
  })
  const prevClose = client.close.bind(client)
  client.close = () => {
    unsubscribeTaskSubscribe()
    prevClose()
  }
  return client
}

// Explicit redial channel for out-of-band requests (the tray / settings
// dialog's 「重新连接」 in remote mode, where the supervisor only re-emits
// the identical state and the status edge above never fires). Single
// subscriber: App is the only registrant; the registration is cancellable
// so StrictMode's double-invoke cannot leave a stale handler behind.
let redialHandler: (() => void) | null = null

export function onRealtimeRedial(handler: () => void): () => void {
  redialHandler = handler
  return () => {
    if (redialHandler === handler) redialHandler = null
  }
}

export function requestRealtimeRedial(): void {
  redialHandler?.()
}

// Out-of-band task subscribe channel (12-03-issue-as-thread): the run
// transcript inside an issue timeline expands without changing the app's
// store-level task selection, so the RunBlock must ask the CURRENT client to subscribe —
// but it cannot reach App's clientRef. This mirrors the redial channel:
// connectRealtime registers the live client, subscribers unsubscribe on
// cleanup so a StrictMode remount cannot leave a stale handler behind. On a
// reconnect the client re-subscribes its subscribedTaskId automatically
// (the snapshot branch), so an expanded transcript survives a redial.
let taskSubscribeHandler: ((taskId: string) => void) | null = null

export function onTaskSubscribe(handler: (taskId: string) => void): () => void {
  taskSubscribeHandler = handler
  return () => {
    if (taskSubscribeHandler === handler) taskSubscribeHandler = null
  }
}

export function requestTaskSubscribe(taskId: string): void {
  taskSubscribeHandler?.(taskId)
}

/**
 * Workspace switch: close the old client (if any), point the store (and the
 * HTTP client) at the new workspace, and open the new socket. `''` clears the
 * selection (the deleted-workspace path back into onboarding). The HTTP
 * client's workspaceId is kept in sync here — it is the single choke point
 * both the ws client and every dialog go through.
 */
/** The WS URL with the ?token= query (if any) blanked — for logs only. */
export function redactToken(url: string): string {
  return url.replace(/([?&]token=)[^&]*/, '$1<redacted>')
}

export function switchWorkspace(store: RealtimeStore, workspaceId: string): RealtimeClient | null {
  // setCurrentWorkspace owns persistence (bare key + per-server key), so the
  // '' case clears both slots for the current server scope.
  store.setCurrentWorkspace(workspaceId)
  // 节流表 / 15s 回落定时器 / 待用目录是 store 之外、与 workspace 绑定的
  // 模块级状态，store 清 commandsByKey 时它们也要一起清（design §6）。
  clearCommandRequests()
  const api = getApi()
  api.setWorkspaceId(workspaceId)
  // App owns the client lifecycle; it reacts to the store bump through its
  // effect and calls connectRealtime with the new workspace-scoped URL. This
  // function only flips state — returning null keeps the caller's type honest.
  return null
}

/**
 * The workspace-scoped socket URL for the store's current selection: the base
 * wsUrl with /api/workspaces/{wid} inserted before /ws. Callers guarantee a
 * non-empty workspace id before connecting.
 */
export function workspaceWsUrl(baseUrl: string, store: RealtimeStore): string {
  return wsUrlFor(baseUrl, store.getCurrentWorkspaceId() ?? '')
}
