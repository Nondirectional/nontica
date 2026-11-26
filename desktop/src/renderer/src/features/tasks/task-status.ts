// Task status presentation: canonical terminal set, Chinese labels, dot
// states and Badge variants for a task row. Pure functions, unit-tested.

import type { Task } from '../../../../shared/protocol'

/** Canonical terminal statuses (server state machine, backend task.go). */
export const TERMINAL_STATUSES: ReadonlySet<string> = new Set(['completed', 'failed', 'cancelled'])

export function isTerminalStatus(status: string): boolean {
  return TERMINAL_STATUSES.has(status)
}

/** A cancel request is pending until the daemon acks into a terminal state. */
export function isCancelRequested(task: Pick<Task, 'status' | 'cancel_requested_at'>): boolean {
  return !isTerminalStatus(task.status) && typeof task.cancel_requested_at === 'string' && task.cancel_requested_at !== ''
}

export interface TaskStatusView {
  /** Chinese label, e.g. 运行中 / 取消中. */
  label: string
  /** StatusDot state. */
  dot: 'on' | 'off' | 'unknown'
  /** Badge variant. */
  badge: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'
}

/**
 * Derive the presentation view for a task status. cancel_requested (非终态)
 * takes precedence over the underlying status: a running task with a pending
 * cancel shows 取消中, not 运行中.
 */
export function taskStatusView(task: Pick<Task, 'status' | 'cancel_requested_at'>): TaskStatusView {
  if (isCancelRequested(task)) {
    return { label: '取消中', dot: 'unknown', badge: 'warning' }
  }
  switch (task.status) {
    case 'queued':
      return { label: '等待', dot: 'unknown', badge: 'neutral' }
    case 'dispatched':
      return { label: '已派发', dot: 'unknown', badge: 'accent' }
    case 'running':
      return { label: '运行中', dot: 'on', badge: 'accent' }
    case 'completed':
      return { label: '已完成', dot: 'on', badge: 'success' }
    case 'failed':
      return { label: '失败', dot: 'off', badge: 'danger' }
    case 'cancelled':
      return { label: '已取消', dot: 'off', badge: 'neutral' }
    default:
      return { label: task.status, dot: 'unknown', badge: 'neutral' }
  }
}

/** Filter values for the TaskList tabs. */
export type TaskFilter = 'all' | 'active' | 'completed' | 'failed' | 'cancelled'

export function matchTaskFilter(task: Pick<Task, 'status' | 'cancel_requested_at'>, filter: TaskFilter): boolean {
  switch (filter) {
    case 'all':
      return true
    case 'active':
      return !isTerminalStatus(task.status)
    case 'completed':
      return task.status === 'completed'
    case 'failed':
      return task.status === 'failed'
    case 'cancelled':
      return task.status === 'cancelled'
  }
}

export const TASK_FILTER_OPTIONS: { value: TaskFilter; label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'active', label: '进行中' },
  { value: 'completed', label: '已完成' },
  { value: 'failed', label: '失败' },
  { value: 'cancelled', label: '已取消' },
]

/** Filters + sort combine into the visible list. Pure so the UI layer stays thin. */
export function filterTasks(tasks: Task[], filter: TaskFilter): Task[] {
  if (filter === 'all') return tasks
  return tasks.filter((t) => matchTaskFilter(t, filter))
}
