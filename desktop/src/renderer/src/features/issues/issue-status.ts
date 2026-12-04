// Issue status presentation: Chinese labels, dot/badge variants, tab filters
// and the transitions a human may trigger from the UI. Pure functions,
// unit-tested. The derived-status rules live on the server
// (internal/service/issue.go); this file only mirrors the vocabulary.

import type { Issue, IssueStatus } from '../../../../shared/protocol'

export interface IssueStatusView {
  /** Chinese label, e.g. 待处理 / 进行中 / 待验收 / 已完成 / 已取消 */
  label: string
  /** StatusDot state. */
  dot: 'on' | 'off' | 'unknown'
  /** Badge variant. */
  badge: 'neutral' | 'accent' | 'success' | 'warning' | 'danger'
}

const STATUS_VIEW: Record<IssueStatus, IssueStatusView> = {
  open: { label: '待处理', dot: 'unknown', badge: 'neutral' },
  in_progress: { label: '进行中', dot: 'on', badge: 'accent' },
  in_review: { label: '待验收', dot: 'unknown', badge: 'warning' },
  done: { label: '已完成', dot: 'off', badge: 'success' },
  cancelled: { label: '已取消', dot: 'off', badge: 'danger' },
}

export function issueStatusView(status: Issue['status']): IssueStatusView {
  return STATUS_VIEW[status] ?? { label: status, dot: 'unknown', badge: 'neutral' }
}

/** Tab filters for the issue list. */
export type IssueFilter = 'open' | 'in_review' | 'all' | 'done' | 'cancelled'

export function matchIssueFilter(issue: Pick<Issue, 'status'>, filter: IssueFilter): boolean {
  switch (filter) {
    case 'open':
      return issue.status === 'open' || issue.status === 'in_progress'
    case 'in_review':
      return issue.status === 'in_review'
    case 'all':
      return true
    case 'done':
      return issue.status === 'done'
    case 'cancelled':
      return issue.status === 'cancelled'
  }
}

// NO_AGENT / agentIdFromSelect / agentIdToSelect moved to features/agent-select.ts
// (shared by NewIssueDialog and the IssueDetail composer since 11-29-workspace-default-agent).
export { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'

export const ISSUE_FILTER_OPTIONS: { value: IssueFilter; label: string }[] = [
  { value: 'open', label: '待处理' },
  { value: 'in_review', label: '待验收' },
  { value: 'all', label: '全部' },
  { value: 'done', label: '已完成' },
  { value: 'cancelled', label: '已取消' },
]

export function filterIssues(issues: Issue[], filter: IssueFilter): Issue[] {
  if (filter === 'all') return issues
  return issues.filter((issue) => matchIssueFilter(issue, filter))
}

/** A human action the UI offers for the current status (PATCH /api/issues/:id). */
export interface IssueAction {
  /** Button label. */
  label: string
  /** Target status. */
  next: IssueStatus
  /** Confirm dialog copy. */
  description: string
  /** Visual variant for the button. */
  variant: 'primary' | 'secondary'
}

/**
 * Only the server's manual transitions are offered:
 *   in_review   → done (验收通过) / open (打回)
 *   in_progress → open (还回队列) — a failed run parks the issue here; the
 *                 server refuses while the issue still has an active run
 *   done        → open (重新打开)
 *   cancelled   → open (重新打开)
 * Everything else is derived from runs and has no button.
 * (open/in_progress/in_review → cancelled 取消 is offered on the list row,
 * not here — see IssuesPage RowActionIcon.)
 */
export function issueActions(status: Issue['status']): IssueAction[] {
  switch (status) {
    case 'in_progress':
      return [
        {
          label: '还回队列',
          next: 'open',
          description: 'issue 回到待处理，等待下一次手动或闲时自动推进；有活跃 run 时服务端会拒绝',
          variant: 'secondary',
        },
      ]
    case 'in_review':
      return [
        {
          label: '验收通过',
          next: 'done',
          description: 'issue 标记为已完成；之后仍可重新打开并发起新的 run',
          variant: 'primary',
        },
        {
          label: '打回',
          next: 'open',
          description: 'issue 回到待处理；补充说明后可再发起一次 run',
          variant: 'secondary',
        },
      ]
    case 'done':
      return [
        {
          label: '重新打开',
          next: 'open',
          description: 'issue 回到待处理；之前的 run 保留在时间线上',
          variant: 'secondary',
        },
      ]
    case 'cancelled':
      return [
        {
          label: '重新打开',
          next: 'open',
          description: 'issue 回到待处理；之前的 run 保留在时间线上',
          variant: 'secondary',
        },
      ]
    default:
      return []
  }
}
