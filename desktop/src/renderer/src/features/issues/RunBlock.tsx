// RunBlock (12-03-issue-as-thread): a compact run card inside the issue
// timeline. Shows the status badge, wall-clock duration, failure reason and
// a cancel action; expanding reveals the transcript (MessageStream) — the
// expansion subscribes to the task's live frames through the module-level
// requestTaskSubscribe channel (realtime/ws.ts), because the App-level
// subscribe-on-select effect only covers the selected task. Also used in
// the right-hand「Runs」sidebar in compact list mode.

import { useEffect, useState } from 'react'
import { Badge, IconButton, StatusDot } from '@non/ui'
import { IconChevronDown, IconChevronRight, IconX } from '@non/ui'
import type { Task } from '../../../../shared/protocol'
import { requestTaskSubscribe } from '../../realtime/ws'
import { taskStatusView, isCancelRequested } from '../tasks/task-status'
import { failureReasonView } from '../tasks/failure-reason'
import { MessageStream } from '../tasks/MessageStream'

interface RunBlockProps {
  task: Task
  /** Compact mode (Runs sidebar): no transcript expansion, no border. */
  compact?: boolean
  onCancel?: (task: Task) => void
  /** True while the cancel request is in flight (button disabled). */
  cancelPending?: boolean
}

/** Wall-clock duration label: started_at → completed_at (or now while it is
 * running); before the run starts it derives from dispatched_at, and ''
 * when neither exists. */
export function runBlockDuration(task: Pick<Task, 'started_at' | 'completed_at' | 'dispatched_at'>): string {
  const startIso = task.started_at ?? task.dispatched_at
  if (startIso === undefined || startIso === null) return ''
  const start = Date.parse(startIso)
  const end = task.completed_at ? Date.parse(task.completed_at) : Date.now()
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return ''
  const seconds = Math.floor((end - start) / 1000)
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  if (minutes < 60) return rest === 0 ? `${minutes}m` : `${minutes}m${rest}s`
  return `${Math.floor(minutes / 60)}h${minutes % 60}m`
}

export function RunBlock({ task, compact = false, onCancel, cancelPending = false }: RunBlockProps) {
  const status = taskStatusView(task)
  const failure = failureReasonView(task)
  const duration = runBlockDuration(task)
  const [expanded, setExpanded] = useState(false)
  const cancellable =
    onCancel !== undefined &&
    !cancelPending &&
    (task.status === 'queued' || task.status === 'dispatched' || task.status === 'running') &&
    !isCancelRequested(task)

  // Expanding the transcript subscribes this task's live frames (the same
  // ui:subscribe replay the task detail pane gets on selection). Subscribed
  // tasks survive reconnects: the client remembers subscribedTaskId and
  // re-subscribes on every snapshot. No unsubscribe — the server's replay is
  // a one-shot and the frames are harmless once read.
  useEffect(() => {
    if (!expanded) return
    requestTaskSubscribe(task.id)
  }, [expanded, task.id])

  return (
    <div className={compact ? 'border-b border-border py-2 last:border-b-0' : 'rounded-md border border-border px-3 py-2'} data-testid={`run-block-${task.id}`}>
      <div className="flex items-center gap-2">
        {!compact ? (
          <button
            type="button"
            className="flex min-w-0 flex-1 items-center gap-2 text-left"
            onClick={() => setExpanded((e) => !e)}
            aria-expanded={expanded}
            data-testid={`run-block-toggle-${task.id}`}
          >
            {expanded ? <IconChevronDown size={14} className="shrink-0 text-fg-subtle" /> : <IconChevronRight size={14} className="shrink-0 text-fg-subtle" />}
            <StatusDot state={status.dot} label={status.label} />
            <Badge variant={status.badge}>{status.label}</Badge>
            <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted" title={task.id}>
              run {task.id.slice(0, 8)}
            </span>
          </button>
        ) : (
          <>
            <StatusDot state={status.dot} label={status.label} />
            <Badge variant={status.badge}>{status.label}</Badge>
            <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted" title={task.id}>
              run {task.id.slice(0, 8)}
            </span>
          </>
        )}
        {duration !== '' ? <span className="shrink-0 text-xs text-fg-muted tabular-nums">{duration}</span> : null}
        {cancellable ? (
          <IconButton aria-label={`取消 run ${task.id.slice(0, 8)}`} variant="ghost" size="md" onClick={() => onCancel?.(task)}>
            <IconX size={14} />
          </IconButton>
        ) : null}
      </div>
      {failure !== null ? (
        <div className="mt-1 flex items-start gap-2 text-xs text-fg-muted">
          <Badge variant={failure.tone === 'danger' ? 'danger' : failure.tone === 'warning' ? 'warning' : 'accent'}>
            {failure.label}
          </Badge>
          {task.error ? <span className="min-w-0 flex-1 break-words">{task.error}</span> : failure.hint !== '' ? <span className="min-w-0 flex-1 break-words">{failure.hint}</span> : null}
        </div>
      ) : null}
      {expanded && !compact ? (
        <div className="mt-2 border-t border-border pt-2" data-testid={`run-block-transcript-${task.id}`}>
          <MessageStream taskId={task.id} streaming={task.status === 'running'} running={task.status === 'running'} />
        </div>
      ) : null}
    </div>
  )
}

/** 「取消」 confirm helper shared by the timeline and the sidebar: the
 * caller owns the confirm dialog, this only formats the summary. */
export function runBlockCancelSummary(task: Pick<Task, 'prompt'>): string {
  const line = task.prompt.split('\n', 1)[0] ?? ''
  return line.length > 60 ? line.slice(0, 60) + '…' : line
}
