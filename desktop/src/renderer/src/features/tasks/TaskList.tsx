// Task list panel (3.1): filter tabs + a single-column light list. Each row
// is a full-width <button> — a StatusDot first, then the prompt summary
// (single line, truncated). The dropped DataTable columns (status text /
// agent / created time / #attempt) live in the row's title attribute; the
// selected row carries its own aria-current + highlight classes (no
// DataTable, no index.css :has() hack). The page title / "new task" action
// live in the shell's PanelHeader (components/shell); this component is only
// the panel body.

import { useMemo, useState } from 'react'
import {
  Button,
  EmptyState,
  IconPlus,
  StatusDot,
  Tabs,
  TabsList,
  TabsTrigger,
} from '@non/ui'
import type { Task } from '../../../../shared/protocol'
import { useAgents, useTasks } from '../../store/hooks'
import { agentDisplayName, summarizePrompt } from './prompt-summary'
import { TASK_FILTER_OPTIONS, filterTasks, taskStatusView } from './task-status'
import type { TaskFilter } from './task-status'
import { formatAbsoluteTime } from './relative-time'

interface TaskListProps {
  selectedTaskId: string | null
  onSelect: (taskId: string) => void
  onNewTask: () => void
}

/** Hover title: the columns the light list dropped (status / agent /
 *  #attempt / created time) stay reachable here. */
function rowTitle(task: Task, agentsById: Map<string, { name: string }>): string {
  const parts: string[] = [taskStatusView(task).label, agentDisplayName(task, agentsById)]
  if (task.attempt > 1) parts.push(`#${task.attempt}`)
  parts.push(formatAbsoluteTime(task.created_at))
  return parts.join(' · ')
}

/** One light row: status dot, then the prompt summary. The selected row
 *  highlights itself (aria-current + accent classes) — no row-level CSS. */
function TaskRow({
  task,
  selected,
  onSelect,
  agentsById,
}: {
  task: Task
  selected: boolean
  onSelect: (taskId: string) => void
  agentsById: Map<string, { name: string }>
}) {
  const status = taskStatusView(task)
  return (
    <button
      type="button"
      aria-current={selected ? 'true' : undefined}
      data-task-selected={selected || undefined}
      title={rowTitle(task, agentsById)}
      onClick={() => onSelect(task.id)}
      className={
        'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft ' +
        (selected ? 'bg-accent-soft text-accent' : 'text-fg-muted hover:bg-surface-hover hover:text-fg')
      }
    >
      <StatusDot state={status.dot} label={status.label} />
      <span className="min-w-0 flex-1 truncate">{summarizePrompt(task.prompt)}</span>
    </button>
  )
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

export function TaskList({ selectedTaskId, onSelect, onNewTask }: TaskListProps) {
  const [filter, setFilter] = useState<TaskFilter>('all')
  const agents = useAgents()
  const allTasks = useTasks()
  const agentsById = useMemo(
    () => new Map(agents.map((a) => [a.id, { name: a.name }])) as Map<string, { name: string }>,
    [agents],
  )
  // Conversation turns belong to the chat view; the server already hides them
  // from the snapshot and the list, this is the defensive twin.
  const tasks = useMemo(() => filterTasks(allTasks.filter((t) => t.conversation_id == null), filter), [allTasks, filter])

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Tabs value={filter} onValueChange={(v) => setFilter(v as TaskFilter)}>
        <TabsList className="mx-4 mt-3 self-start border-border bg-transparent">
          {TASK_FILTER_OPTIONS.map((option) => (
            <TabsTrigger key={option.value} value={option.value}>
              {option.label}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {tasks.length === 0 ? (
          <EmptyState
            title="还没有任务"
            description="创建一个任务，交给 agent 执行"
            action={<EmptyNewTaskButton onNewTask={onNewTask} />}
          />
        ) : (
          <ul className="flex flex-col gap-0.5" aria-label="任务列表">
            {tasks.map((task) => (
              <li key={task.id}>
                <TaskRow
                  task={task}
                  selected={task.id === selectedTaskId}
                  onSelect={onSelect}
                  agentsById={agentsById}
                />
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}
