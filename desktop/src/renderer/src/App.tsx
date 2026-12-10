import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Banner,
  Button,
  EmptyState,
  IconInbox,
  IconChat,
  IconDept,
  IconUsers,
  useTheme,
} from '@non/ui'
import { AppRail, type ShellView } from './components/shell/AppRail'
import { MainCanvas } from './components/shell/MainCanvas'
import { StatusReadout, ToolbarButton, WindowToolbar } from './components/shell/WindowToolbar'
import { WorkspaceSwitcher } from './components/shell/WorkspaceSwitcher'
import {
  useWsState,
  useWsEverOpened,
  useOnline,
  useLogOpen,
  useLastApiErrorStatus,
  useView,
  useWorkspaces,
  useCurrentWorkspaceId,
} from './store/hooks'
import type { WsState } from './store/realtime'
import { realtimeStore } from './store/realtime'
import { supervisorStateLabel } from './store/status-labels'
import type { SupervisorStatus } from '../../shared/types'
import { LogDrawer } from './components/LogDrawer'
import {
  connectRealtime,
  onRealtimeRedial,
  switchWorkspace,
  workspaceWsUrl,
  type RealtimeClient,
} from './realtime/ws'
import { getApi } from './api/client'
import { hostLabel, wsUrlFor } from '../../shared/urls'
import { APP_VERSION, clientUpgradeNotice } from '../../shared/version'
import { connectionIssue } from './features/connection/connection-issue'
import { AgentsPage } from './features/agents/AgentsPage'
import { SettingsPage } from './features/settings/SettingsPage'
import { IssuesPage } from './features/issues/IssuesPage'
import { ProjectsPage } from './features/projects/ProjectsPage'
import { ConversationsPage } from './features/conversations/ConversationsPage'
import { OnboardingPage } from './features/workspace/OnboardingPage'

/**
 * App shell (Multica-style, design 11-29-desktop-ui-layout):
 *   [AppRail 56px] [WindowToolbar 40px]
 *                  [MainCanvas: SidebarPanel | content column]
 * Owns the single RealtimeClient per workspace. Two effects split the job
 * (task 12-01-cold-start-persisted-workspace-init): the status effect (keyed
 * on the supervisor's httpUrl) owns subscriptions + the first sync + the
 * HTTP-client alignment and runs even when the selection never changes; the
 * selection effect (keyed on workspaceId) is pure socket lifecycle. No
 * workspace yet → the onboarding page replaces the canvas — except the
 * settings view: 'settings' is rendered FIRST in the canvas branch because
 * it does not depend on a workspace at all (only reads/writes the desktop
 * config via window.nontica). When the remote token is dead that page is
 * the only self-service way out, so onboarding must not block it (R6 of
 * 12-10-settings-master-detail); switching to any other view hands the
 * canvas back to onboarding as usual.
 */
export default function App() {
  const [status, setStatus] = useState<SupervisorStatus | null>(null)
  const wsState = useWsState()
  const wsEverOpened = useWsEverOpened()
  const lastApiError = useLastApiErrorStatus()
  const online = useOnline()
  const logOpen = useLogOpen()
  const workspaces = useWorkspaces()
  const workspaceId = useCurrentWorkspaceId()
  // The server never pre-creates a workspace (PRD W8) and there is no socket
  // before a selection (the socket URL carries the workspace id), so the
  // workspace list cannot come from a snapshot on a fresh install. One-shot
  // GET on mount instead — not polling; afterwards the global ui:workspace /
  // ui:workspace_deleted frames on any workspace socket keep it current.
  // `workspacesLoaded` is set only after the server **answered**: an
  // unreachable server must leave the canvas in its "not loaded yet" state
  // (connection banner), never claim "no workspace exists" and invite a
  // create that would fail.
  const [workspacesLoaded, setWorkspacesLoaded] = useState(false)
  const view = useView()
  // 设置页的进入意图（12-10-settings-general-theme）：'connection' = 连接横
  // 幅的「打开连接设置」直达「连接」，undefined = rail 入口落到注册表第一项
  // 「通用」。它是 SettingsPage 的一次性初值（initialSection），只在挂载那
  // 一刻读取；而用户可能已经停在设置页里（setView 同值 no-op）或在页内手
  // 动切过模块，所以仅靠 section 值做 key 不够（undefined → undefined 不重
  // 挂载）。settingsEntry 每次入口点击都 +1，作为 key 强制重挂载：
  // 「入口说了算」——不管当前停在哪，点 rail 回「通用」、点横幅到「连接」。
  // 两个 setter 与 setView 同在一个事件回调里（批处理保证首帧读到新值）。
  const [settingsEntry, setSettingsEntry] = useState<{ section?: string; seq: number }>({
    section: undefined,
    seq: 0,
  })
  const openSettings = useCallback((section?: string): void => {
    setSettingsEntry((prev) => ({ section, seq: prev.seq + 1 }))
    realtimeStore.setView('settings')
  }, [])
  const clientRef = useRef<RealtimeClient | null>(null)
  // Torn-down flag for the status effect (below). Only the status effect's
  // ASYNC paths (getStatus / onStatus callbacks) check it — a promise that
  // resolves after the effect was cleaned up must not touch state or dial.
  // The selection effect dials synchronously inside its own setup, so it
  // never consults this flag (no teardown window can exist there).
  const closedRef = useRef(false)
  // Integrated titlebar (12-05): tell main the resolved theme so the window
  // controls overlay follows it without a restart. The first-frame color is
  // already set by main (PRD A7); this covers every later change, including
  // 'system' resolving via prefers-color-scheme.
  const { resolvedTheme } = useTheme()
  useEffect(() => {
    void window.nontica.setTheme(resolvedTheme)
  }, [resolvedTheme])

  // Latest supervisor status for the effects below (refs, not closures, so a
  // callback created by one effect can read a status set by another).
  const statusRef = useRef<SupervisorStatus | null>(null)
  const snapshotHandlerRef = useRef<(() => void) | null>(null)
  useEffect(() => {
    statusRef.current = status
  }, [status])

  // Shared socket plumbing (task 12-01-cold-start-persisted-workspace-init).
  // Stable callbacks reading only refs + the store singleton: both effects
  // below call them, and neither needs to re-run when they are re-created.
  const connectForWorkspace = useCallback((s: SupervisorStatus, wid: string): void => {
    if (clientRef.current !== null) {
      // Same workspace + same base URL → keep the live socket (its own
      // status listener handles retargets); otherwise rebuild.
      const target = workspaceWsUrl(s.wsUrl, realtimeStore)
      if (clientRef.current.url !== target) {
        clientRef.current.close()
        clientRef.current = null
      } else {
        return
      }
    }
    clientRef.current = connectRealtime(wsUrlFor(s.wsUrl, wid), realtimeStore)
  }, [])

  const sync = useCallback(
    (s: SupervisorStatus | null): void => {
      const wid = realtimeStore.getCurrentWorkspaceId()
      // Align the HTTP client with the store's selection (cheap, idempotent):
      // on a cold start with a persisted id the singleton never saw a
      // switchWorkspace call, and every page would throw 未选择 workspace.
      if (wid !== null && getApi().getWorkspaceId() !== wid) getApi().setWorkspaceId(wid)
      if (s !== null && wid !== null) {
        connectForWorkspace(s, wid)
      } else if (clientRef.current !== null) {
        // No workspace selected (onboarding): no workspace-scoped socket.
        clientRef.current.close()
        clientRef.current = null
      }
    },
    [connectForWorkspace],
  )

  // The list effect re-runs on httpUrl changes AND while the socket keeps
  // retrying: a failed list fetch (StrictMode cancel, transient network, a
  // deploy recreating the container) used to leave workspacesLoaded=false for
  // good — the persisted id was never reconciled, the socket dialed a
  // workspace that does not exist on this server (404), and the banner sat
  // on 「无法连接」.
  const listRetryTick = wsState === 'connecting' ? 0 : 1
  useEffect(() => {
    let cancelled = false
    if (workspacesLoaded) return
    void window.nontica
      .getStatus()
      .then((s: SupervisorStatus) => {
        if (cancelled || s.httpUrl === '') return
        return getApi()
          .listWorkspaces()
          .then((list) => {
            if (cancelled) return
            for (const ws of list) realtimeStore.upsertWorkspace(ws)
            // Reconcile the selection against the list here, as the owner of
            // the "list arrived" moment. The store-subscribed handleSnapshot
            // below is the fallback for rows arriving later, not the primary
            // path: this effect runs twice on a cold start (httpUrl
            // undefined → real) and the subscriber is unregistered while its
            // own effect re-runs — exactly the window a stale-id clear opens,
            // which left the app on 「选择一个 workspace」 with no snapshot
            // ever arriving (no socket without a selection). Decided here:
            //   persisted + still in list → keep (the workspace used last)
            //   persisted + gone         → clear, then fall through
            //   no selection after reconcile → the first listed workspace
            // An empty list clears the selection: onboarding takes over.
            const selected = realtimeStore.getCurrentWorkspaceId()
            if (selected !== null && !list.some((ws) => ws.id === selected)) {
              realtimeStore.setCurrentWorkspace('')
            }
            if (realtimeStore.getCurrentWorkspaceId() === null && list.length > 0) {
              // switchWorkspace, not bare setCurrentWorkspace: it is the single
              // choke point that flips store + localStorage + the HTTP client's
              // workspaceId together (pages call getApi() right after the
              // first snapshot; a stale client throws 未选择 workspace).
              switchWorkspace(realtimeStore, list[0].id)
            }
          })
          .then(() => {
            if (!cancelled) setWorkspacesLoaded(true)
          })
          .catch(() => {
            // Unreachable server: the connection banner already explains it.
            // workspacesLoaded stays false on purpose; the effect re-runs on
            // the next socket state change (see listRetryTick above).
          })
      })
      .catch(() => {
        // getStatus itself failed: same — not loaded.
      })
    return () => {
      cancelled = true
    }
  }, [status?.httpUrl, listRetryTick, workspacesLoaded])

  // Effect C — supervisor/status wiring, keyed on httpUrl so it runs at
  // least once even when workspaceId never changes (a cold start with a
  // VALID persisted id used to skip every of these registrations because
  // the old `[workspaceId]` effect was the only place doing them).
  useEffect(() => {
    let unsubscribe: (() => void) | undefined
    let cancelled = false
    closedRef.current = false

    const handleSnapshot = (): void => {
      // Store bump with no selection and a known workspace: take the first
      // one (PRD W8 — the server never auto-creates one). Normally the
      // listWorkspaces effect has already decided this when the list landed
      // (it upserts before this subscriber sees the bump); this is the
      // fallback for rows that only arrive later as global ui:workspace
      // frames (e.g. created from the CLI while onboarding). Same choke
      // point as the list effect: store + localStorage + HTTP client flip
      // together.
      if (realtimeStore.getCurrentWorkspaceId() === null && realtimeStore.getWorkspaces().length > 0) {
        switchWorkspace(realtimeStore, realtimeStore.getWorkspaces()[0].id)
      }
    }
    snapshotHandlerRef.current = handleSnapshot
    const offSnapshot = realtimeStore.subscribe(handleSnapshot)

    // Align the HTTP client right away too: the list effect's reconcile can
    // call getApi() before any status lands.
    const id = realtimeStore.getCurrentWorkspaceId()
    if (id !== null && getApi().getWorkspaceId() !== id) getApi().setWorkspaceId(id)

    // Manual redial channel — REMOTE mode only. Its 重新连接 makes the
    // supervisor re-emit the identical `remote` status, so the status edge
    // in connectRealtime never fires; retarget to the same URL re-dials and
    // clears the HTTP error state. Local mode is excluded on purpose:
    // restart() there goes stopped → … → running, which the edge trigger
    // already turns into exactly one redial — a second retarget here would
    // kick that socket mid-handshake and flash 「无法连接」.
    const offRedial = onRealtimeRedial(() => {
      const s = statusRef.current
      if (s !== null && s.mode === 'remote') {
        clientRef.current?.retarget(workspaceWsUrl(s.wsUrl, realtimeStore))
      }
    })

    const syncScoped = (s: SupervisorStatus | null): void => {
      // A different server (local ↔ remote, or a new remote_url) owns a
      // different workspace list: re-scope the persisted selection first so
      // the socket below dials this server's id, never the other server's
      // (which 404s and reads as 「无法连接」). A scope change also closes the
      // live client — its workspace-scoped URL is stale.
      if (s !== null && realtimeStore.setServerScope(s.httpUrl)) {
        clientRef.current?.close()
        clientRef.current = null
        // The rows are gone too; the list effect refetches and reconciles the
        // selection against the new server's list.
        setWorkspacesLoaded(false)
      }
      sync(s)
    }

    void window.nontica.getStatus().then((s: SupervisorStatus) => {
      if (cancelled || closedRef.current) return
      // Torn down between dial and open (StrictMode double-invoke): the
      // selection effect's cleanup already closed the previous client, and
      // this sync below re-dials for the one live effect instance.
      setStatus(s)
      syncScoped(s)
    })
    unsubscribe = window.nontica.onStatus((s: SupervisorStatus) => {
      if (closedRef.current) return
      setStatus(s)
      syncScoped(s)
    })
    return () => {
      cancelled = true
      closedRef.current = true
      offSnapshot()
      unsubscribe?.()
      offRedial()
    }
  }, [status?.httpUrl, sync])

  // Effect B — pure socket lifecycle, keyed on the selection. No getStatus,
  // no onStatus, no store subscription: a cold start with a valid persisted
  // id never changes workspaceId, and dialing must not depend on it.
  useEffect(() => {
    const s = statusRef.current
    if (s !== null && workspaceId !== null) {
      connectForWorkspace(s, workspaceId)
    } else if (clientRef.current !== null) {
      // No workspace selected (onboarding): no workspace-scoped socket.
      clientRef.current.close()
      clientRef.current = null
    }
    return () => {
      clientRef.current?.close()
      clientRef.current = null
    }
  }, [workspaceId, connectForWorkspace])

  // Transcript replay is subscription-driven since 12-03-remove-tasks-view:
  // there is no "selected task" any more — a RunBlock that expands calls
  // requestTaskSubscribe(taskId) and the ws client replays it with
  // lastSeq(taskId) (0 → full replay; cached rows → incremental after_seq).
  // ui:subscribe is a stateless one-shot replay server-side, so a collapse
  // sends no frame; the snapshot branch re-subscribes the tracked task after a
  // reconnect.

  const isRemote = status?.mode === 'remote'

  // 「桌面端过旧」横幅文案（design §7.4）：仅远程模式且主进程已拉到 server 的
  // health 摘要时判定。dev 构建 / 无 min 要求 / 版本达标时都是 null，不渲染。
  // 判定用构建期注入的 APP_VERSION（shared/version），不用 Electron 运行时
  // 版本 —— 开发态它永远是 0.1.0 占位（PRD R5.3）。
  const upgradeNotice = useMemo(
    () =>
      status?.mode === 'remote' && status.remoteHealth
        ? clientUpgradeNotice(APP_VERSION, status.remoteHealth.min_client_version ?? '')
        : null,
    [status],
  )
  // Switching to remote hides the log drawer (no local processes); make sure
  // it does not pop back open when the user returns to local hosting.
  useEffect(() => {
    if (isRemote && realtimeStore.getLogOpen()) realtimeStore.setLogOpen(false)
  }, [isRemote])
  const issue = status
    ? connectionIssue(status.mode, wsState, wsEverOpened, status.httpUrl, lastApiError)
    : null

  const handleSwitchWorkspace = (nextId: string): void => {
    switchWorkspace(realtimeStore, nextId)
  }

  const railItems: ReadonlyArray<{ view: ShellView; label: string; icon: ReactNode }> = [
    { view: 'issues', label: 'Issues', icon: <IconInbox size={20} /> },
    { view: 'conversations', label: '对话', icon: <IconChat size={20} /> },
    { view: 'projects', label: '项目', icon: <IconDept size={20} /> },
    { view: 'agents', label: 'Agents', icon: <IconUsers size={20} /> },
  ]

  // Onboarding replaces the whole canvas while the server has no workspace:
  // there is nothing to list, and the switcher would be empty anyway.
  const showOnboarding = workspacesLoaded && workspaces.length === 0

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-bg">
      <AppRail
        items={railItems}
        view={view}
        onViewChange={(next) => realtimeStore.setView(next)}
        onOpenLog={isRemote ? undefined : () => realtimeStore.setLogOpen(true)}
        onOpenSettings={() => openSettings()}
        settingsActive={view === 'settings'}
      />
      <div className="flex min-w-0 flex-1 flex-col">
        <WindowToolbar status={
          <>
            <WorkspaceSwitcher onSwitch={handleSwitchWorkspace} />
            <StatusReadout state={online ? 'on' : 'off'} label={online ? 'runtime 在线' : 'runtime 离线'} text={online ? '在线' : '离线'} />
            {status && (
              <span className="flex items-center gap-1.5 text-xs text-fg-muted">
                服务：
                <Badge variant={statusBadgeVariant(status, wsState)}>
                  {isRemote ? `远程：${hostLabel(status.httpUrl)}` : supervisorStateLabel(status)}
                </Badge>
            </span>
            )}
            <StatusReadout
              state={wsState === 'open' ? 'on' : wsState === 'connecting' ? 'unknown' : 'off'}
              label={wsLabel(wsState)}
              text={wsLabel(wsState)}
            />
          </>
        } actions={
          <>
            {!isRemote && (status?.state === 'degraded' || status?.state === 'db-unreachable') && (
              <Button variant="secondary" size="sm" onClick={() => void window.nontica.restart()}>
                重启服务
              </Button>
            )}
            {!isRemote && (
              <ToolbarButton onClick={() => realtimeStore.setLogOpen(true)}>日志</ToolbarButton>
            )}
          </>
        } />

        {upgradeNotice && (
          // role="status"（非 alert）：提示不阻塞任何操作，读屏不应打断；
          // 颜色 token 对齐 Badge/Banner warning 已有的 bg-warning-soft/text-warning。
          <div
            role="status"
            className="mx-2 mt-2 shrink-0 rounded-md bg-warning-soft px-3 py-1 text-xs text-warning"
          >
            {upgradeNotice}
          </div>
        )}

        {issue && (
          <div className="mx-2 mt-2 shrink-0">
            <Banner tone={issue.tone}>
              <div className="flex items-center gap-3">
                <span>{issue.text}</span>
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={() => openSettings('connection')}
                >
                  打开连接设置
                </Button>
              </div>
            </Banner>
          </div>
        )}

        {status?.message && issue === null && (
          <div className="mx-2 mt-2 shrink-0">
            <Banner tone={status.state === 'db-unreachable' || status.state === 'unavailable' ? 'warning' : 'danger'}>
              {status.message}
            </Banner>
          </div>
        )}

        <MainCanvas>
          {/* 'settings' 必须排在最前（R6）：设置页不依赖 workspace，
              必须能盖在 onboarding / 未选 workspace 状态之上——远程模式
              token 失效时它是唯一的自救入口。 */}
          {view === 'settings' ? (
            <SettingsPage key={settingsEntry.seq} initialSection={settingsEntry.section} />
          ) : showOnboarding ? (
            <OnboardingPage />
          ) : workspaceId === null ? (
            // Workspaces exist but none is selected (e.g. the persisted id
            // no longer resolves): keep the canvas empty instead of flashing
            // stale lists.
            <div className="flex min-h-0 flex-1 items-center justify-center">
              <EmptyState title="选择一个 workspace" description="在顶栏切换器中选择要使用的 workspace" />
            </div>
          ) : view === 'issues' ? (
            <IssuesPage />
          ) : view === 'conversations' ? (
            <ConversationsPage />
          ) : view === 'projects' ? (
            <ProjectsPage />
          ) : view === 'agents' ? (
            <AgentsPage />
          ) : null}
        </MainCanvas>
      </div>

      {!isRemote && <LogDrawer open={logOpen} onClose={() => realtimeStore.setLogOpen(false)} />}
    </div>
  )
}

function statusBadgeVariant(
  status: SupervisorStatus,
  wsState: WsState,
): 'success' | 'warning' | 'danger' | 'neutral' {
  if (status.mode === 'remote') {
    // In remote mode the process state machine is idle ('remote'); the health
    // signal the user cares about is the WS connection.
    return wsState === 'open' ? 'success' : 'warning'
  }
  switch (status.state) {
    case 'running':
      return 'success'
    case 'degraded':
    case 'db-unreachable':
    case 'unavailable':
      return 'danger'
    case 'stopping':
    case 'stopped':
      return 'neutral'
    default:
      return 'warning'
  }
}

function wsLabel(state: WsState): string {
  switch (state) {
    case 'open':
      return '实时连接'
    case 'connecting':
      return '连接中'
    default:
      return '重连中'
  }
}
