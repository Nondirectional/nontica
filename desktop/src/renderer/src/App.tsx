import { useEffect, useState } from 'react'
import { StatusDot, Badge, Button, Banner, EmptyState, SplitPane } from '@non/ui'
import { useWsState, useOnline, useLogOpen, useTask } from './store/hooks'
import type { WsState } from './store/realtime'
import { supervisorStateLabel } from './store/status-labels'
import type { SupervisorStatus } from '../../shared/types'
import { LogDrawer } from './components/LogDrawer'
import { realtimeStore } from './store/realtime'
import { TaskList } from './features/tasks/TaskList'
import { TaskDetail } from './features/tasks/TaskDetail'
import { NewTaskDialog } from './features/tasks/NewTaskDialog'

/**
 * App shell: header (runtime status, supervisor state, ws state, log drawer)
 * + main SplitPane: task list (left) / task detail (right).
 */
export default function App() {
  const [status, setStatus] = useState<SupervisorStatus | null>(null)
  const wsState = useWsState()
  const online = useOnline()
  const logOpen = useLogOpen()
  const [newTaskOpen, setNewTaskOpen] = useState(false)
  const selectedTaskId = realtimeStore.getSelectedTaskId()
  const selectedTask = useTask(selectedTaskId)

  useEffect(() => {
    let unsubscribe: (() => void) | undefined
    void window.nontica.getStatus().then((s: SupervisorStatus) => setStatus(s))
    unsubscribe = window.nontica.onStatus((s: SupervisorStatus) => setStatus(s))
    return () => unsubscribe?.()
  }, [])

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
            <Badge variant={statusBadgeVariant(status)}>{supervisorStateLabel(status)}</Badge>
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
          {(status?.state === 'degraded' || status?.state === 'db-unreachable') && (
            <Button variant="secondary" size="sm" onClick={() => void window.nontica.restart()}>
              重启服务
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={() => realtimeStore.setLogOpen(!logOpen)}>
            日志
          </Button>
        </span>
      </header>

      {status?.message && (
        <div className="px-6 pt-4">
          <Banner tone={status.state === 'db-unreachable' || status.state === 'unavailable' ? 'warning' : 'danger'}>
            {status.message}
          </Banner>
        </div>
      )}

      <main className="flex min-h-0 flex-1 flex-col px-6 py-4">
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
      </main>

      <NewTaskDialog open={newTaskOpen} onOpenChange={setNewTaskOpen} />

      <LogDrawer open={logOpen} onClose={() => realtimeStore.setLogOpen(false)} />
    </div>
  )
}

function statusBadgeVariant(status: SupervisorStatus): 'success' | 'warning' | 'danger' | 'neutral' {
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
