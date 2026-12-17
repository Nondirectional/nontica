// RunBlock (12-03-issue-as-thread): a compact run card inside the issue
// timeline. Shows the status badge, wall-clock duration, failure reason and
// a cancel action; expanding reveals the transcript (MessageStream) plus the
// run's metadata (attempt chain, model / thinking / cwd / work dir) and —
// when result.usage exists — the per-model token usage table (12-03
// -remove-tasks-view folded the removed TaskDetail's unique info in here:
// the RunBlock is the only run detail entry now). The expansion subscribes
// to the task's live frames through the module-level requestTaskSubscribe
// channel (realtime/ws.ts). The right-hand「Runs」sidebar renders its own
// compact `RunRow` (IssueDetail.tsx) that expands the matching RunBlock here.

import { useEffect, useState } from 'react'
import { Badge, IconButton, StatusDot } from '@non/ui'
import { IconChevronDown, IconChevronRight, IconX } from '@non/ui'
import type { ReactNode } from 'react'
import type { Task } from '../../../../shared/protocol'
import { requestTaskSubscribe } from '../../realtime/ws'
import { useRuntimes } from '../../store/hooks'
import { normalizeProvider, providerLabel } from '../agents/model-options'
import { executionTaskMachineLabel } from '../shared/ExecutionSession'
import { taskStatusView, isCancelRequested } from '../tasks/task-status'
import { failureReasonView } from '../tasks/failure-reason'
import { parseUsage, UsageTable } from '../tasks/usage-summary'
import { MessageStream } from '../tasks/MessageStream'

interface RunBlockProps {
  task: Task
  onCancel?: (task: Task) => void
  /** True while the cancel request is in flight (button disabled). */
  cancelPending?: boolean
  /** Controlled expansion (the timeline lifts the state so a run link or
   *  the Runs sidebar can expand the matching block in place). When omitted
   *  the block manages its own state — that keeps direct renders (tests,
   *  future callers) working unchanged. */
  expanded?: boolean
  /** Controlled-change callback: (id | null) — null = collapsed. */
  onExpandedChange?: (expanded: boolean) => void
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

/** One compact metadata row inside the expanded run detail (moved from the
 * removed TaskDetail, tightened: smaller label column, xs text). */
function MetaRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-start gap-3 py-1">
      <dt className="w-20 shrink-0 text-xs text-fg-subtle">{label}</dt>
      <dd className="min-w-0 flex-1 break-words text-xs text-fg">{children}</dd>
    </div>
  )
}

/** The detail section under an expanded RunBlock: attempt chain, model /
 * thinking / cwd / work dir metadata and — only when result.usage parsed to
 * rows — the token usage table. */
function RunDetails({ task }: { task: Task }) {
  const usageRows = parseUsage(task.result)
  return (
    <div className="space-y-2" data-testid={`run-block-details-${task.id}`}>
      <dl className="divide-y divide-border">
        {task.attempt > 1 ? (
          <MetaRow label="尝试">
            <span className="tabular-nums">
              {task.attempt} / {task.max_attempts}
            </span>
            {task.parent_task_id ? (
              <span className="ml-2 font-mono text-fg-muted" title={task.parent_task_id}>
                重试自 {task.parent_task_id.slice(0, 8)}
              </span>
            ) : null}
          </MetaRow>
        ) : null}
        <MetaRow label="模型">
          {task.model ? <span className="font-mono">{task.model}</span> : <span className="text-fg-muted">agent 默认</span>}
          {task.thinking_level ? <span className="ml-2 font-mono text-fg-muted">thinking: {task.thinking_level}</span> : null}
        </MetaRow>
        <MetaRow label="cwd">
          <span className="font-mono">{task.cwd}</span>
        </MetaRow>
        <MetaRow label="执行目录">
          {task.work_dir ? <span className="font-mono">{task.work_dir}</span> : <span className="text-fg-muted">—</span>}
        </MetaRow>
      </dl>
      {usageRows.length > 0 ? (
        <div>
          <h4 className="mb-1 text-xs font-medium text-fg-subtle">用量</h4>
          <UsageTable rows={usageRows} />
        </div>
      ) : null}
    </div>
  )
}

export function RunBlock({ task, onCancel, cancelPending = false, expanded, onExpandedChange }: RunBlockProps) {
  const status = taskStatusView(task)
  const failure = failureReasonView(task)
  const duration = runBlockDuration(task)
  const runtimes = useRuntimes()
  const engine = normalizeProvider(task.provider)
  const machine = executionTaskMachineLabel(task, runtimes)
  // Uncontrolled fallback; controlled mode (expanded prop) wins whenever it
  // is provided (the standard controlled-state pattern).
  const [innerExpanded, setInnerExpanded] = useState(false)
  const expandedState = expanded ?? innerExpanded
  const setExpanded = (next: boolean): void => {
    if (expanded === undefined) setInnerExpanded(next)
    onExpandedChange?.(next)
  }
  const cancellable =
    onCancel !== undefined &&
    !cancelPending &&
    (task.status === 'queued' || task.status === 'dispatched' || task.status === 'running') &&
    !isCancelRequested(task)

  // Expanding the transcript subscribes this task's live frames. The returned
  // cleanup unsubscribes when collapsing, switching task, or unmounting.
  useEffect(() => {
    if (!expandedState) return
    return requestTaskSubscribe(task.id)
  }, [expandedState, task.id])

  return (
    <div className="rounded-md border border-border px-3 py-2" data-testid={`run-block-${task.id}`}>
      <div className="flex items-center gap-2">
        <button
          type="button"
          className="flex min-w-0 flex-1 items-center gap-2 text-left"
          onClick={() => setExpanded(!expandedState)}
          aria-expanded={expandedState}
          data-testid={`run-block-toggle-${task.id}`}
        >
          {expandedState ? <IconChevronDown size={14} className="shrink-0 text-fg-subtle" /> : <IconChevronRight size={14} className="shrink-0 text-fg-subtle" />}
          <StatusDot state={status.dot} label={status.label} />
          <Badge variant={status.badge}>{status.label}</Badge>
          <Badge
            variant={engine === 'codex' ? 'accent' : 'neutral'}
            data-testid={`run-block-engine-${task.id}`}
          >
            {providerLabel(engine)}
          </Badge>
          <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg-muted" title={task.id}>
            run {task.id.slice(0, 8)}
          </span>
        </button>
        {duration !== '' ? <span className="shrink-0 text-xs text-fg-muted tabular-nums">{duration}</span> : null}
        {cancellable ? (
          <IconButton aria-label={`取消 run ${task.id.slice(0, 8)}`} variant="ghost" size="md" onClick={() => onCancel?.(task)}>
            <IconX size={14} />
          </IconButton>
        ) : null}
      </div>
      {machine !== null ? (
        <div className="mt-1 text-xs text-fg-muted" data-testid={`run-block-machine-${task.id}`}>
          {machine}
        </div>
      ) : null}
      {failure !== null ? (
        <div className="mt-1 flex items-start gap-2 text-xs text-fg-muted">
          <Badge variant={failure.tone === 'danger' ? 'danger' : failure.tone === 'warning' ? 'warning' : 'accent'}>
            {failure.label}
          </Badge>
          {task.error ? <span className="min-w-0 flex-1 break-words">{task.error}</span> : failure.hint !== '' ? <span className="min-w-0 flex-1 break-words">{failure.hint}</span> : null}
        </div>
      ) : null}
      {expandedState ? (
        <div className="mt-2 border-t border-border pt-2" data-testid={`run-block-transcript-${task.id}`}>
          <RunDetails task={task} />
          <div className="mt-2">
            <MessageStream taskId={task.id} streaming={task.status === 'running'} running={task.status === 'running'} />
          </div>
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
