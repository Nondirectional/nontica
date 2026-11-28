import { useEffect, useRef, useState } from 'react'
import { StatusDot, Badge, Banner, Button, EmptyState, IconButton, SplitPane, IconSliders } from '@non/ui'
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
import type { AppView, WsState } from './store/realtime'
import { supervisorStateLabel } from './store/status-labels'
import type { SupervisorStatus } from '../../shared/types'
import { LogDrawer } from './components/LogDrawer'
import { realtimeStore } from './store/realtime'
import { connectRealtime, type RealtimeClient } from './realtime/ws'
import { hostLabel } from '../../shared/urls'
import { connectionIssue } from './features/connection/connection-issue'
import { ConnectionSettings } from './features/connection/ConnectionSettings'
import { TaskList } from './features/tasks/TaskList'
import { TaskDetail } from './features/tasks/TaskDetail'
import { NewTaskDialog } from './features/tasks/NewTaskDialog'
import { AgentsPage } from './features/agents/AgentsPage'
import { IssuesPage } from './features/issues/IssuesPage'

/**
 * App shell: header (runtime status, supervisor state, ws state, settings,
 * log drawer) + main SplitPane: task list (left) / task detail (right).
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
  const clientRef = useRef<RealtimeClient | null>(null)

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

  return (
    <div className="flex min-h-screen flex-col">
      <header className="flex items-center gap-4 border-b border-border px-6 py-3">
        <h1 className="text-base font-semibold">nontica</h1>
        <span className="flex items-center gap-1.5 text-sm text-fg-muted">
          <StatusDot state={online ? 'on' : 'off'} label={online ? 'runtime 在线' : 'runtime 离线'} />
          {online ? '在线' : '离线'}
        </span>
        {status && (
          <span className="flex items-center gap-1.5 text-sm text-fg-muted">
            服务：
            <Badge variant={statusBadgeVariant(status, wsState)}>
              {isRemote ? `远程：${hostLabel(status.httpUrl)}` : supervisorStateLabel(status)}
            </Badge>
          </span>
        )}
        <span className="flex items-center gap-1.5 text-sm text-fg-muted">
          <StatusDot
            state={wsState === 'open' ? 'on' : wsState === 'connecting' ? 'unknown' : 'off'}
            label={wsLabel(wsState)}
          />
          {wsLabel(wsState)}
        </span>
        <span className="ml-auto flex items-center gap-2">
          <span className="flex items-center gap-1" role="tablist" aria-label="主导航">
            {VIEW_OPTIONS.map((option) => (
              <Button
                key={option.value}
                variant="ghost"
                size="sm"
                role="tab"
                aria-selected={view === option.value}
                onClick={() => realtimeStore.setView(option.value)}
              >
                {option.label}
              </Button>
            ))}
          </span>
          {!isRemote && (status?.state === 'degraded' || status?.state === 'db-unreachable') && (
            <Button variant="secondary" size="sm" onClick={() => void window.nontica.restart()}>
              重启服务
            </Button>
          )}
          <IconButton
            aria-label="连接设置"
            tooltip="连接设置"
            size="sm"
            onClick={() => setSettingsOpen(true)}
          >
            <IconSliders size={16} />
          </IconButton>
          {!isRemote && (
            <Button variant="ghost" size="sm" onClick={() => realtimeStore.setLogOpen(!logOpen)}>
              日志
            </Button>
          )}
        </span>
      </header>

      {issue && (
        <div className="px-6 pt-4">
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
        <div className="px-6 pt-4">
          <Banner tone={status.state === 'db-unreachable' || status.state === 'unavailable' ? 'warning' : 'danger'}>
            {status.message}
          </Banner>
        </div>
      )}

      <main className="flex min-h-0 flex-1 flex-col px-6 py-4">
        {view === 'issues' ? (
          <IssuesPage />
        ) : view === 'agents' ? (
          <AgentsPage />
        ) : (
        <SplitPane
          left={
            <TaskList
              selectedTaskId={selectedTaskId}
              onSelect={(id) => realtimeStore.selectTask(id)}
              onNewTask={() => setNewTaskOpen(true)}
            />
          }
          right={
            selectedTask !== null ? (
              <TaskDetail task={selectedTask} />
            ) : (
              <div className="flex min-h-0 flex-1 items-center justify-center">
                <EmptyState
                  title="选择一个任务查看详情"
                  description="在左侧列表中选择任务，或新建一个任务"
                />
              </div>
            )
          }
          defaultRatio={0.42}
          minRatio={0.28}
          maxRatio={0.7}
        />
        )}
      </main>

      <NewTaskDialog open={newTaskOpen} onOpenChange={setNewTaskOpen} />

      <ConnectionSettings open={settingsOpen} onOpenChange={setSettingsOpen} />

      {!isRemote && <LogDrawer open={logOpen} onClose={() => realtimeStore.setLogOpen(false)} />}
    </div>
  )
}

const VIEW_OPTIONS: ReadonlyArray<{ value: AppView; label: string }> = [
  { value: 'tasks', label: '任务' },
  { value: 'issues', label: 'Issues' },
  { value: 'agents', label: 'Agents' },
]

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
