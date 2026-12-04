// issue-status: labels, filters and the human-triggerable transitions.

import { describe, expect, it } from 'vitest'
import {
  ISSUE_FILTER_OPTIONS,
  filterIssues,
  issueActions,
  issueStatusView,
  matchIssueFilter,
} from './issue-status'
import type { Issue } from '../../../../shared/protocol'

function issue(partial: Partial<Issue> & { id: string }): Issue {
  return {
    workspace_id: 'ws-1',
    project_id: 'p-1',
    title: 't',
    description: '',
    status: 'open',
    cwd: '/tmp',
    created_at: '2026-11-28T10:00:00Z',
    updated_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

describe('issueStatusView', () => {
  it('maps every status to a distinct Chinese label and badge', () => {
    const labels = new Set<string>()
    for (const status of ['open', 'in_progress', 'in_review', 'done', 'cancelled'] as const) {
      const view = issueStatusView(status)
      labels.add(view.label)
      expect(view.badge).toBeTruthy()
    }
    expect(labels.size).toBe(5)
    expect(issueStatusView('in_review').label).toBe('待验收')
    expect(issueStatusView('in_progress').dot).toBe('on')
    expect(issueStatusView('cancelled')).toEqual({ label: '已取消', dot: 'off', badge: 'danger' })
  })

  it('falls back to the raw status for an unknown value', () => {
    expect(issueStatusView('weird' as Issue['status']).label).toBe('weird')
  })
})

describe('filters', () => {
  it("'open' tab shows open + in_progress; 'in_review', 'done' and 'cancelled' are exact", () => {
    const open = issue({ id: '1' })
    const prog = issue({ id: '2', status: 'in_progress' })
    const review = issue({ id: '3', status: 'in_review' })
    const done = issue({ id: '4', status: 'done' })
    const cancelled = issue({ id: '5', status: 'cancelled' })
    const all = [open, prog, review, done, cancelled]
    expect(filterIssues(all, 'open').map((i) => i.id)).toEqual(['1', '2'])
    expect(filterIssues(all, 'in_review').map((i) => i.id)).toEqual(['3'])
    expect(filterIssues(all, 'done').map((i) => i.id)).toEqual(['4'])
    expect(filterIssues(all, 'cancelled').map((i) => i.id)).toEqual(['5'])
    expect(filterIssues(all, 'all')).toBe(all)
    expect(matchIssueFilter(review, 'open')).toBe(false)
    expect(matchIssueFilter(cancelled, 'open')).toBe(false)
    expect(matchIssueFilter(cancelled, 'done')).toBe(false)
  })

  it('tab order is open / in_review / all / done / cancelled', () => {
    expect(ISSUE_FILTER_OPTIONS.map((o) => o.value)).toEqual(['open', 'in_review', 'all', 'done', 'cancelled'])
    expect(ISSUE_FILTER_OPTIONS[4].label).toBe('已取消')
  })
})

describe('issueActions (manual transitions only)', () => {
  it('in_review offers 验收通过 (done) and 打回 (open)', () => {
    const actions = issueActions('in_review')
    expect(actions.map((a) => [a.label, a.next])).toEqual([
      ['验收通过', 'done'],
      ['打回', 'open'],
    ])
    expect(actions[0].variant).toBe('primary')
  })

  it('done offers 重新打开 (open)', () => {
    expect(issueActions('done').map((a) => a.next)).toEqual(['open'])
  })

  it('cancelled offers 重新打开 (open), same copy shape as done', () => {
    expect(issueActions('cancelled')).toEqual([
      expect.objectContaining({ label: '重新打开', next: 'open', variant: 'secondary' }),
    ])
    expect(issueActions('cancelled')[0].description).toBe(issueActions('done')[0].description)
  })

  it('open has no buttons (status is derived from runs); in_progress offers 还回队列', () => {
    expect(issueActions('open')).toEqual([])
    // A failed run parks the issue in in_progress; since 12-02-idle-auto-run the
    // human can send it back to the queue (the server refuses while a run is active).
    expect(issueActions('in_progress')).toEqual([
      expect.objectContaining({ label: '还回队列', next: 'open', variant: 'secondary' }),
    ])
  })
})
