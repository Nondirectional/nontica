// CommentTimeline (12-03-issue-as-thread): renders an issue's comment
// timeline oldest → newest. Row shapes by comment type:
//   member/comment  → user bubble (「我」) + a dispatch receipt line
//   agent/run_result → agent bubble (Markdown) + a run link (opens the run)
//   system/run_error | run_cancelled → error-styled system row (plain text)
//   system/status_change → centered one-line divider
// Under each member comment, the runs it triggered render as RunBlocks: the
// task whose trigger_task_id is the comment, plus every task whose
// coalesced_comment_ids include it — a folded (coalesced) run renders once,
// under the EARLIEST member comment that references it. steered comments
// show the receipt only: the run lives under its own trigger comment.

import { useCallback } from 'react'
import { Badge } from '@non/ui'
import { IconAlertTriangle } from '@non/ui'
import type { Comment, Task } from '../../../../shared/protocol'
import { Markdown } from '../tasks/Markdown'
import { formatRelativeTime } from '../tasks/relative-time'
import { RunBlock } from './RunBlock'

interface CommentTimelineProps {
  comments: Comment[]
  /** The issue's runs (from getIssue / live ui:task frames), used to place
   *  RunBlocks under their triggering comments. */
  runs: Task[]
  /** id → display name for agent-authored rows ('' → run id fallback). */
  agentNames: Map<string, string>
  onCancelRun?: (task: Task) => void
  cancelPendingTaskId?: string | null
  /** The run currently expanded (controlled so a run link or the Runs
   *  sidebar can expand its block in place); null = all collapsed. */
  expandedRunId?: string | null
  /** Called on every expansion change from any RunBlock in the timeline. */
  onExpandRun?: (taskId: string | null) => void
}

/** The dispatch receipt line under a member comment. */
export function dispatchReceipt(comment: Pick<Comment, 'dispatch'>): string {
  switch (comment.dispatch) {
    case 'queued':
      return '已排队 run'
    case 'coalesced':
      return '已合并到排队中的 run'
    case 'steered':
      return '已注入运行中的 run'
    default:
      return '仅记录，不触发 run'
  }
}

/** Runs to render under one member comment: its own trigger run plus every
 * run that coalesced it. A coalesced run renders only under the EARLIEST
 * member comment that references it (created_at order, id tiebreak) so it
 * appears exactly once in the timeline. */
export function runsForComment(comment: Comment, runs: Task[], comments: Comment[]): Task[] {
  const result: Task[] = []
  // Every run this comment directly triggered (one comment can fan out to
  // several runs in a multica dispatch).
  for (const task of runs) {
    if (task.trigger_comment_id === comment.id) result.push(task)
  }
  for (const task of runs) {
    if (!task.coalesced_comment_ids?.includes(comment.id)) continue
    // Only the earliest member comment referencing this run renders it.
    const referencing = comments
      .filter((c) => c.author_type === 'member' && c.type === 'comment' && (task.coalesced_comment_ids?.includes(c.id) ?? false))
      .sort((a, b) => (a.created_at.localeCompare(b.created_at) !== 0 ? a.created_at.localeCompare(b.created_at) : a.id.localeCompare(b.id)))
    if (referencing[0]?.id !== comment.id) continue
    result.push(task)
  }
  return result
}

export function CommentTimeline({
  comments,
  runs,
  agentNames,
  onCancelRun,
  cancelPendingTaskId,
  expandedRunId = null,
  onExpandRun,
}: CommentTimelineProps) {
  // A run link toggles: same id again collapses it (the timeline owns the
  // expansion state; there is no separate Tasks view — 12-03-remove-tasks-view).
  const handleRunLink = useCallback(
    (taskId: string) => onExpandRun?.(expandedRunId === taskId ? null : taskId),
    [onExpandRun, expandedRunId],
  )
  // RunBlock header toggle → same toggle semantics (false = collapse this one).
  const handleRunExpandedChange = useCallback(
    (taskId: string, next: boolean) => onExpandRun?.(next ? taskId : expandedRunId === taskId ? null : taskId),
    [onExpandRun, expandedRunId],
  )
  return (
    <div className="space-y-3" data-testid="comment-timeline">
      {comments.map((comment) => {
        if (comment.type === 'status_change') {
          const body = comment.body.trim() !== '' ? comment.body : ''
          return (
            <div key={comment.id} className="flex items-center gap-2" data-testid={`comment-row-${comment.id}`}>
              <div className="h-px min-w-0 flex-1 bg-border" />
              <span className="shrink-0 text-xs text-fg-subtle">{body}</span>
              <div className="h-px min-w-0 flex-1 bg-border" />
            </div>
          )
        }
        const delegated = comment.type === 'comment' && comment.author_type === 'agent'
        if (comment.author_type === 'member' || delegated) {
          const under = runsForComment(comment, runs, comments)
          return (
            // The row wrapper owns the testid and contains BOTH the bubble
            // and the triggered runs below it, so `within(row)` queries see
            // the run blocks (spec: runs render "under" the comment).
            <div key={comment.id} className="flex flex-col gap-1" data-testid={`comment-row-${comment.id}`}>
              <div className="flex flex-col items-end gap-1">
                <div className="flex max-w-[85%] items-center gap-2">
                  <span className="text-xs text-fg-subtle">{formatRelativeTime(comment.created_at)}</span>
                  <span className="text-xs text-fg-muted">
                    {delegated ? `${agentNames.get(comment.agent_id ?? '') ?? 'Agent'} 自动委派` : '我'}
                  </span>
                </div>
                <div className="whitespace-pre-wrap break-words rounded-lg bg-accent-soft px-3 py-2 text-sm text-fg">
                  {comment.body}
                </div>
                <span className="text-xs text-fg-subtle" data-testid={`comment-dispatch-${comment.id}`}>
                  {dispatchReceipt(comment)}
                </span>
              </div>
              {under.length > 0 ? (
                <div className="ml-6 space-y-2 self-stretch border-l border-border pl-3">
                  {under.map((task) => (
                    <RunBlock
                      key={task.id}
                      task={task}
                      expanded={expandedRunId === task.id}
                      onExpandedChange={(next) => handleRunExpandedChange(task.id, next)}
                      onCancel={onCancelRun}
                      cancelPending={cancelPendingTaskId === task.id}
                    />
                  ))}
                </div>
              ) : null}
            </div>
          )
        }
        if (comment.type === 'run_result') {
          const name = (comment.agent_id ? agentNames.get(comment.agent_id) : undefined) ?? comment.agent_id ?? 'agent'
          const run = comment.source_task_id ? runs.find((t) => t.id === comment.source_task_id) : undefined
          return (
            <div key={comment.id} className="flex flex-col items-start gap-1" data-testid={`comment-row-${comment.id}`}>
              <div className="flex max-w-[85%] items-center gap-2">
                <span className="text-xs text-fg-muted">{name}</span>
                <span className="text-xs text-fg-subtle">{formatRelativeTime(comment.created_at)}</span>
              </div>
              <div className="max-w-[85%] text-sm text-fg">
                <Markdown content={comment.body} />
              </div>
              {run !== undefined ? (
                <button
                  type="button"
                  className="font-mono text-xs text-fg-muted underline decoration-dotted hover:text-fg"
                  onClick={() => handleRunLink(run.id)}
                  data-testid={`comment-run-link-${comment.id}`}
                >
                  run {comment.source_task_id?.slice(0, 8)}
                </button>
              ) : null}
            </div>
          )
        }
        // run_error / run_cancelled (and any future system rows): error-styled
        // plain-text block, multi-line preserved.
        return (
          <div key={comment.id} className="flex flex-col items-start gap-1" data-testid={`comment-row-${comment.id}`}>
            <div className="flex items-center gap-2">
              <IconAlertTriangle size={14} className="text-danger" />
              <Badge variant={comment.type === 'run_error' ? 'danger' : 'warning'}>
                {comment.type === 'run_error' ? 'run 失败' : 'run 已取消'}
              </Badge>
              <span className="text-xs text-fg-subtle">{formatRelativeTime(comment.created_at)}</span>
            </div>
            <pre className="max-w-full overflow-x-auto whitespace-pre-wrap break-words rounded-md border border-border px-3 py-2 font-mono text-xs text-danger">
              {comment.body}
            </pre>
          </div>
        )
      })}
    </div>
  )
}
