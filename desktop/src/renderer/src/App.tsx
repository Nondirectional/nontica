import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Banner,
  Button,
  EmptyState,
  IconInbox,
  IconPipeline,
  IconPlus,
  IconUsers,
  IconButton,
} from '@non/ui'
import { AppRail, type ShellView } from './components/shell/AppRail'
import { MainCanvas } from './components/shell/MainCanvas'
import { SidebarCollapsedBar, SidebarPanel } from './components/shell/SidebarPanel'
import { StatusReadout, ToolbarButton, WindowToolbar } from './components/shell/WindowToolbar'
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
} from './store/hooks'
import type { WsState } from './store/realtime'
import { supervisorStateLabel } from './store/status-labels'
import type { SupervisorStatus } from '../../shared/types'
import { LogDrawer } from './components/LogDrawer'
import { realtimeStore } from './store/realtime'
import { connectRealtime, type RealtimeClient } from './realtime/ws'
import { hostLabel } from '../../shared/urls'
import type { Task } from '../../shared/protocol'
import { connectionIssue } from './features/connection/connection-issue'
import { ConnectionSettings } from './features/connection/ConnectionSettings'
import { TaskList } from './features/tasks/TaskList'
import { TaskDetail } from './features/tasks/TaskDetail'
import { NewTaskDialog } from './features/tasks/NewTaskDialog'
import { AgentsPage } from './features/agents/AgentsPage'
import { IssuesPage } from './features/issues/IssuesPage'

/**
 * App shell (Multica-style, design 11-29-desktop-ui-layout):
 *   [AppRail 56px] [WindowToolbar 40px]
 *                  [MainCanvas: SidebarPanel | content column]
 * Owns the single RealtimeClient: mounted once, retargeted when the
 * supervisor hands out a new wsUrl (mode/port/remote switch).
 */
export default function App() {
  const [status, setStatus] = useState<SupervisorStatus | null>(null)
  const wsState = useWsState()
  const wsEverOpened = useWsEverOpened()
  const lastApiError = useLastApiErrorStatus()
  const online = useOnline()
  const logOpen = useLogOpen()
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

  useEffect(() => {
    let unsubscribe: (() => void) | undefined
    let cancelled = false
    let closed = false
    void window.nontica.getStatus().then((s: SupervisorStatus) => {
      if (cancelled || closed) return
      setStatus(s)
      // First status → wire the WS client (Q1 fix: connectRealtime previously
      // had no caller — the renderer never actually connected).
      if (clientRef.current === null) {
        const client = connectRealtime(s.wsUrl, realtimeStore)
        if (closed) {
          // Effect was torn down while getStatus() was in flight (StrictMode
          // double-invoke): don't leave a client alive after close().
          client.close()
          return
        }
        clientRef.current = client
      }
    })
    unsubscribe = window.nontica.onStatus((s: SupervisorStatus) => {
      if (closed) return
      setStatus(s)
      // connectRealtime's own onStatus listener handles retarget/serverChanged.
    })
    return () => {
      cancelled = true
      closed = true
      unsubscribe?.()
      clientRef.current?.close()
      clientRef.current = null
    }
  }, [])

  const isRemote = status?.mode === 'remote'
  // Switching to remote hides the log drawer (no local processes); make sure
  // it does not pop back open when the user returns to local hosting.
  useEffect(() => {
    if (isRemote && realtimeStore.getLogOpen()) realtimeStore.setLogOpen(false)
  }, [isRemote])
  const issue = status
    ? connectionIssue(status.mode, wsState, wsEverOpened, status.httpUrl, lastApiError)
    : null

  const railItems: ReadonlyArray<{ view: ShellView; label: string; icon: ReactNode }> = [
    { view: 'tasks', label: '任务', icon: <IconPipeline size={20} /> },
    { view: 'issues', label: 'Issues', icon: <IconInbox size={20} /> },
    { view: 'agents', label: 'Agents', icon: <IconUsers size={20} /> },
  ]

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
          {view === 'issues' ? (
            <IssuesPage />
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
