// Task list panel (3.1): DataTable + status dots + filter tabs + row
// selection. DataTable has no onRowClick, so every cell renders a clickable
// <button> (SelectCell); the selected row highlights via a row-level
// data-selected attribute styled in index.css (no @non/ui changes).

import { useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Badge,
  Button,
  DataTable,
  IconPlus,
  PageHeader,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@non/ui'
import type { Column } from '@non/ui'
import type { Task } from '../../../../shared/protocol'
import { useAgents, useTasks } from '../../store/hooks'
import { agentDisplayName, summarizePrompt } from './prompt-summary'
import { TASK_FILTER_OPTIONS, filterTasks, taskStatusView } from './task-status'
import type { TaskFilter } from './task-status'
import { formatAbsoluteTime, formatRelativeTime } from './relative-time'

interface TaskListProps {
  selectedTaskId: string | null
  onSelect: (taskId: string) => void
  onNewTask: () => void
}

const COLUMNS: Column<Task>[] = [
  { key: 'status', title: '状态', width: 120 },
  { key: 'prompt', title: '任务' },
  { key: 'agent', title: 'Agent', width: 140 },
  { key: 'created_at', title: '创建时间', width: 120, align: 'right' },
]

/** Clickable cell content; whole-row selection styling comes from CSS.
 *  Row highlight: the button carries data-task-selected and index.css lifts
 *  it to the <tr> via :has() (Electron Chromium ≥ 105).
 */
function SelectCell({
  task,
  selected,
  onSelect,
  children,
}: {
  task: Task
  selected: boolean
  onSelect: (taskId: string) => void
  children: ReactNode
}) {
  return (
    <button
      type="button"
      data-task-selected={selected || undefined}
      className="-my-1 flex w-full items-center gap-2 px-1 py-1 text-left"
      onClick={() => onSelect(task.id)}
    >
      {children}
    </button>
  )
}

interface TaskListInternalProps extends TaskListProps {
  agentsById: Map<string, { name: string }>
}

/** Empty-state action: opens the new-task dialog (same handler as the header button). */
function EmptyNewTaskButton({ onNewTask }: { onNewTask: () => void }) {
  return (
    <Button variant="secondary" size="sm" onClick={onNewTask}>
      <IconPlus size={14} />
      新建任务
    </Button>
  )
}

function TaskListTable({ selectedTaskId, onSelect, onNewTask, agentsById, filter }: TaskListInternalProps & { filter: TaskFilter }) {
  const allTasks = useTasks()
  const tasks = useMemo(() => filterTasks(allTasks, filter), [allTasks, filter])

  const columns: Column<Task>[] = useMemo(
    () =>
      COLUMNS.map((column) => {
        let render: ((row: Task) => ReactNode) | undefined
        if (column.key === 'status') {
          render = (row: Task) => {
            const status = taskStatusView(row)
            return (
              <SelectCell task={row} selected={row.id === selectedTaskId} onSelect={onSelect}>
                <StatusDot state={status.dot} label={status.label} />
                <span className="truncate">{status.label}</span>
                {row.attempt > 1 ? <Badge variant="neutral">#{row.attempt}</Badge> : null}
              </SelectCell>
            )
          }
        } else if (column.key === 'prompt') {
          render = (row: Task) => (
            <SelectCell task={row} selected={row.id === selectedTaskId} onSelect={onSelect}>
              <span className="truncate" title={row.prompt}>
                {summarizePrompt(row.prompt)}
              </span>
            </SelectCell>
          )
        } else if (column.key === 'agent') {
          render = (row: Task) => (
            <SelectCell task={row} selected={row.id === selectedTaskId} onSelect={onSelect}>
              <span className="truncate">{agentDisplayName(row, agentsById)}</span>
            </SelectCell>
          )
        } else {
          render = (row: Task) => (
            <SelectCell task={row} selected={row.id === selectedTaskId} onSelect={onSelect}>
              <span className="text-fg-muted tabular-nums" title={formatAbsoluteTime(row.created_at)}>
                {formatRelativeTime(row.created_at)}
              </span>
            </SelectCell>
          )
        }
        return { ...column, render }
      }),
    [selectedTaskId, onSelect, agentsById],
  )

  return (
    <DataTable
      columns={columns}
      data={tasks}
      rowKey={(row) => row.id}
      emptyTitle="还没有任务"
      emptyDescription="创建一个任务，交给 agent 执行"
      emptyAction={<EmptyNewTaskButton onNewTask={onNewTask} />}
    />
  )
}

export function TaskList({ selectedTaskId, onSelect, onNewTask }: TaskListProps) {
  const [filter, setFilter] = useState<TaskFilter>('all')
  const agents = useAgents()
  const agentsById = useMemo(
    () => new Map(agents.map((a) => [a.id, { name: a.name }])) as Map<string, { name: string }>,
    [agents],
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="任务"
        description="派发给 agent 的执行任务"
        actions={
          <Button variant="primary" size="sm" onClick={onNewTask}>
            <IconPlus size={14} />
            新建任务
          </Button>
        }
      />
      <Tabs value={filter} onValueChange={(v) => setFilter(v as TaskFilter)}>
        <TabsList>
          {TASK_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <div className="min-h-0 flex-1" data-task-selected-id={selectedTaskId ?? undefined}>
        <TaskListTable
          selectedTaskId={selectedTaskId}
          onSelect={onSelect}
          onNewTask={onNewTask}
          agentsById={agentsById}
          filter={filter}
        />
      </div>
    </div>
  )
}
