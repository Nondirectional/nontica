import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Banner,
  Button,
  EmptyState,
  IconInbox,
  IconChat,
  IconDept,
  IconPipeline,
  IconPlus,
  IconUsers,
  IconButton,
} from '@non/ui'
import { AppRail, type ShellView } from './components/shell/AppRail'
import { MainCanvas } from './components/shell/MainCanvas'
import { SidebarCollapsedBar, SidebarPanel } from './components/shell/SidebarPanel'
import { StatusReadout, ToolbarButton, WindowToolbar } from './components/shell/WindowToolbar'
import { WorkspaceSwitcher } from './components/shell/WorkspaceSwitcher'
import { useSidebarState } from './components/shell/useSidebarState'
import {
  useWsState,
  useWsEverOpened,
  useOnline,
  useLogOpen,
  useTask,
  useLastApiErrorStatus,
  useSelectedTaskId,
  useView,
  useWorkspaces,
  useCurrentWorkspaceId,
} from './store/hooks'
import type { WsState } from './store/realtime'
import { realtimeStore } from './store/realtime'
import { supervisorStateLabel } from './store/status-labels'
import type { SupervisorStatus } from '../../shared/types'
import { LogDrawer } from './components/LogDrawer'
import { connectRealtime, switchWorkspace, workspaceWsUrl, type RealtimeClient } from './realtime/ws'
import { getApi } from './api/client'
import { hostLabel, wsUrlFor } from '../../shared/urls'
import type { Task } from '../../shared/protocol'
import { connectionIssue } from './features/connection/connection-issue'
import { ConnectionSettings } from './features/connection/ConnectionSettings'
import { TaskList } from './features/tasks/TaskList'
import { TaskDetail } from './features/tasks/TaskDetail'
import { NewTaskDialog } from './features/tasks/NewTaskDialog'
import { AgentsPage } from './features/agents/AgentsPage'
import { IssuesPage } from './features/issues/IssuesPage'
import { ProjectsPage } from './features/projects/ProjectList'
import { ConversationsPage } from './features/conversations/ConversationsPage'
import { OnboardingPage } from './features/workspace/OnboardingPage'

/**
 * App shell (Multica-style, design 11-29-desktop-ui-layout):
 *   [AppRail 56px] [WindowToolbar 40px]
 *                  [MainCanvas: SidebarPanel | content column]
 * Owns the single RealtimeClient per workspace: mounted once per workspace
 * selection, retargeted when the supervisor hands out a new wsUrl and
 * re-created when the user switches workspace (the socket URL carries the
 * workspace id). No workspace yet → the onboarding page replaces the canvas.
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
  const [newTaskOpen, setNewTaskOpen] = useState(false)
  const [settingsOpen, setSettingsOpen] = useState(false)
  // Must be the reactive hook: reading realtimeStore.getSelectedTaskId()
  // directly captured the first-render value (null) forever, so clicking a
  // row updated the store but never re-rendered the detail pane.
  const selectedTaskId = useSelectedTaskId()
  const selectedTask = useTask(selectedTaskId)
  const view = useView()
  const sidebar = useSidebarState('nontica.sidebar.tasks')
  const clientRef = useRef<RealtimeClient | null>(null)
  const platform = typeof navigator !== 'undefined' ? navigator.platform : undefined

  // Workspace selection effect: the first snapshot decides the workspace when
  // nothing is persisted yet (pick the first); the socket (re)connects for
  // the selected workspace whenever status or the selection changes.
  const statusRef = useRef<SupervisorStatus | null>(null)
  const snapshotHandlerRef = useRef<(() => void) | null>(null)
  useEffect(() => {
    statusRef.current = status
  }, [status])

  useEffect(() => {
    let cancelled = false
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
            // Unreachable server: the connection banner already explains it;
            // a retry happens on the next status change (effect re-runs).
            // workspacesLoaded stays false on purpose (see above).
          })
      })
      .catch(() => {
        // getStatus itself failed: same — not loaded.
      })
    return () => {
      cancelled = true
    }
  }, [status?.httpUrl])

  useEffect(() => {
    let unsubscribe: (() => void) | undefined
    let cancelled = false
    let closed = false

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

    const connectForWorkspace = (s: SupervisorStatus, wid: string): void => {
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
      const client = connectRealtime(wsUrlFor(s.wsUrl, wid), realtimeStore)
      if (closed) {
        // Effect was torn down while getStatus() was in flight (StrictMode
        // double-invoke): don't leave a client alive after close().
        client.close()
        return
      }
      clientRef.current = client
    }

    const sync = (s: SupervisorStatus | null): void => {
      const wid = realtimeStore.getCurrentWorkspaceId()
      if (s !== null && wid !== null) {
        connectForWorkspace(s, wid)
      } else if (clientRef.current !== null) {
        // No workspace selected (onboarding): no workspace-scoped socket.
        clientRef.current.close()
        clientRef.current = null
      }
    }

    void window.nontica.getStatus().then((s: SupervisorStatus) => {
      if (cancelled || closed) return
      setStatus(s)
      sync(s)
    })
    unsubscribe = window.nontica.onStatus((s: SupervisorStatus) => {
      if (closed) return
      setStatus(s)
      sync(s)
    })
    return () => {
      cancelled = true
      closed = true
      offSnapshot()
      unsubscribe?.()
      clientRef.current?.close()
      clientRef.current = null
    }
  }, [workspaceId])

  // Replay the transcript when the selected task changes
  // (11-30-fix-task-detail-message-replay, spec hook-guidelines.md §WS client
  // lifecycle: "when the selected task changes, call client.subscribe(taskId,
  // lastSeq) from the effect that tracks selection"). selectTask() only bumps
  // the store; without this the detail pane stayed on 「暂无消息」 for every
  // already-finished task (live frames reach every socket regardless).
  // - selectedTaskId comes from useSelectedTaskId(): a bare getter here would
  //   capture the first-render value forever (state-management.md).
  // - lastSeq 0 → full replay; cached rows → incremental after_seq.
  // - No cleanup: ui:subscribe is a stateless one-shot replay server-side, so
  //   there is nothing to unsubscribe and a deselection sends no frame.
  // - clientRef.current === null (task picked before the workspace socket
  //   exists, the startup race): skip here — the ws client's snapshot branch
  //   replays the explicitly tracked task once the socket opens.
  useEffect(() => {
    if (selectedTaskId === null) return
    const client = clientRef.current
    if (client === null) return
    client.subscribe(selectedTaskId, realtimeStore.lastSeq(selectedTaskId))
  }, [selectedTaskId])

  const isRemote = status?.mode === 'remote'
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
    { view: 'tasks', label: '任务', icon: <IconPipeline size={20} /> },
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
        onOpenSettings={() => setSettingsOpen(true)}
      />
      <div className="flex min-w-0 flex-1 flex-col">
        <WindowToolbar platform={platform} status={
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

        {issue && (
          <div className="mx-2 mt-2 shrink-0">
            <Banner tone={issue.tone}>
              <div className="flex items-center gap-3">
                <span>{issue.text}</span>
                <Button variant="secondary" size="sm" onClick={() => setSettingsOpen(true)}>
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
          {showOnboarding ? (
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
          ) : (
            <>
              <SidebarPanel
                state={sidebar}
                title="任务"
                actions={
                  <IconButton aria-label="新建任务" variant="active" size="md" onClick={() => setNewTaskOpen(true)}>
                    <IconPlus />
                  </IconButton>
                }
              >
                <TaskList
                  selectedTaskId={selectedTaskId}
                  onSelect={(id) => realtimeStore.selectTask(id)}
                  onNewTask={() => setNewTaskOpen(true)}
                />
              </SidebarPanel>
              <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
                {sidebar.hidden && (
                  <SidebarCollapsedBar state={sidebar} title="任务" actions={
                    <IconButton aria-label="新建任务" variant="active" size="md" onClick={() => setNewTaskOpen(true)}>
                      <IconPlus />
                    </IconButton>
                  } />
                )}
                <TaskDetailOrEmpty selectedTask={selectedTask} />
              </div>
            </>
          )}
        </MainCanvas>
      </div>

      <NewTaskDialog open={newTaskOpen} onOpenChange={setNewTaskOpen} />

      <ConnectionSettings open={settingsOpen} onOpenChange={setSettingsOpen} />

      {!isRemote && <LogDrawer open={logOpen} onClose={() => realtimeStore.setLogOpen(false)} />}
    </div>
  )
}

function TaskDetailOrEmpty({ selectedTask }: { selectedTask: Task | null }) {
  if (selectedTask === null) {
    return (
      <div className="flex min-h-0 flex-1 items-center justify-center">
        <EmptyState
          title="选择一个任务查看详情"
          description="在左侧列表中选择任务，或新建一个任务"
        />
      </div>
    )
  }
  return <TaskDetail task={selectedTask} />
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
