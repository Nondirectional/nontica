// CommentTimeline tests (12-03-issue-as-thread): run placement — a run
// renders under the member comment that triggered it, a coalesced run only
// under the EARLIEST member comment that references it, a steered comment
// shows the receipt only — plus dispatchReceipt / runsForComment as pure
// helpers and the row shapes (member / agent / system / status_change).

import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { CommentTimeline, dispatchReceipt, runsForComment } from './CommentTimeline'
import { realtimeStore } from '../../store/realtime'
import type { Comment, Task } from '../../../../shared/protocol'

vi.mock('../tasks/Markdown', () => ({
  Markdown: ({ content }: { content: string }): ReactElement => <div>{content}</div>,
}))

const WID = '11111111-1111-4111-8111-111111111111'

function comment(partial: Partial<Comment> & { id: string }): Comment {
  return {
    issue_id: 'i1',
    author_type: 'member',
    type: 'comment',
    body: '看一下',
    agent_id: null,
    source_task_id: null,
    trigger_task_id: null,
    dispatch: 'queued',
    parent_id: null,
    created_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

function run(partial: Partial<Task> & { id: string }): Task {
  return {
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'completed',
    priority: 0,
    prompt: 'a run',
    cwd: '/repo',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-28T10:01:00Z',
    started_at: '2026-11-28T10:01:05Z',
    completed_at: '2026-11-28T10:02:05Z',
    issue_id: 'i1',
    trigger_comment_id: null,
    coalesced_comment_ids: [],
    ...partial,
  }
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('dispatchReceipt', () => {
  it('maps each dispatch value to its receipt copy', () => {
    expect(dispatchReceipt({ dispatch: 'queued' })).toBe('已排队 run')
    expect(dispatchReceipt({ dispatch: 'coalesced' })).toBe('已合并到排队中的 run')
    expect(dispatchReceipt({ dispatch: 'steered' })).toBe('已注入运行中的 run')
    expect(dispatchReceipt({ dispatch: 'none' })).toBe('仅记录，不触发 run')
  })
})

describe('runsForComment (pure)', () => {
  const cEarly = comment({ id: 'c-early', created_at: '2026-11-28T10:00:00Z' })
  const cLate = comment({ id: 'c-late', created_at: '2026-11-28T10:05:00Z' })

  it('returns every directly-triggered run (multica fan-out)', () => {
    const runs = [run({ id: 'r1', trigger_comment_id: 'c-early' }), run({ id: 'r2', trigger_comment_id: 'c-early' })]
    expect(runsForComment(cEarly, runs, [cEarly]).map((t) => t.id)).toEqual(['r1', 'r2'])
  })

  it('renders a coalesced run once, under the earliest referencing member comment', () => {
    const coalesced = run({ id: 'r-fold', coalesced_comment_ids: ['c-early', 'c-late'] })
    expect(runsForComment(cEarly, [coalesced], [cEarly, cLate]).map((t) => t.id)).toEqual(['r-fold'])
    expect(runsForComment(cLate, [coalesced], [cEarly, cLate])).toEqual([])
  })

  it('ignores a coalesced reference by an agent/system comment', () => {
    const coalesced = run({ id: 'r-fold', coalesced_comment_ids: ['c-agent'] })
    const cAgent = comment({ id: 'c-agent', author_type: 'agent', type: 'run_result' })
    expect(runsForComment(cAgent, [coalesced], [cAgent])).toEqual([])
  })

  it('does not place a steered comment\u2019s run (it lives under its own trigger)', () => {
    const steering = run({ id: 'r-main', trigger_comment_id: 'c-trigger' })
    const cSteer = comment({ id: 'c-steer', dispatch: 'steered' })
    expect(runsForComment(cSteer, [steering], [cSteer])).toEqual([])
  })
})

describe('CommentTimeline (render)', () => {
  const agentNames = new Map([['a1', 'coder']])

  it('keeps delegated runs under their agent comment', () => {
    const comments = [comment({ id: 'delegation', author_type: 'agent', agent_id: 'a1', source_task_id: 'origin' })]
    const runs = [run({ id: 'child', source: 'auto', trigger_comment_id: 'delegation' })]
    render(<CommentTimeline comments={comments} runs={runs} agentNames={agentNames} />)
    const row = within(screen.getByTestId('comment-row-delegation'))
    expect(row.getByText('coder 自动委派')).toBeTruthy()
    expect(row.getByTestId('run-block-child')).toBeTruthy()
    expect(row.queryByText('我')).toBeNull()
  })

  it('places trigger + coalesced runs under the right member rows, oldest → newest rows', () => {
    const comments = [
      comment({ id: 'c-early', created_at: '2026-11-28T10:00:00Z' }),
      comment({
        id: 'c-result',
        created_at: '2026-11-28T10:02:00Z',
        author_type: 'agent',
        type: 'run_result',
        body: '**已完成**',
        agent_id: 'a1',
        source_task_id: 'r1',
        parent_id: 'c-early',
      }),
      comment({ id: 'c-late', created_at: '2026-11-28T10:05:00Z' }),
      comment({
        id: 'c-cancelled',
        created_at: '2026-11-28T10:06:00Z',
        author_type: 'system',
        type: 'run_cancelled',
        body: '用户取消了这次 run',
      }),
    ]
    const runs = [
      run({ id: 'r1', trigger_comment_id: 'c-early' }),
      run({ id: 'r-fold', status: 'failed', failure_reason: 'agent_error', coalesced_comment_ids: ['c-early', 'c-late'] }),
    ]
    render(
      <CommentTimeline comments={comments} runs={runs} agentNames={agentNames} />,
    )
    // Rows exist and are ordered oldest → newest.
    const early = screen.getByTestId('comment-row-c-early')
    const result = screen.getByTestId('comment-row-c-result')
    const late = screen.getByTestId('comment-row-c-late')
    const cancelled = screen.getByTestId('comment-row-c-cancelled')
    expect(early.compareDocumentPosition(result) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(result.compareDocumentPosition(late) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(late.compareDocumentPosition(cancelled) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // r1 (trigger) and r-fold (coalesced, earliest reference) under c-early.
    expect(within(early).getByTestId('run-block-r1')).toBeTruthy()
    expect(within(early).getByTestId('run-block-r-fold')).toBeTruthy()
    // c-late references r-fold too, but renders no copy of it.
    expect(within(late).queryByTestId('run-block-r-fold')).toBeNull()
    // The agent row shows the agent name + a run link + the markdown body.
    expect(within(result).getByText('coder')).toBeTruthy()
    expect(within(result).getByTestId('comment-run-link-c-result')).toBeTruthy()
    expect(within(result).getByText('**已完成**')).toBeTruthy()
    // AC9 (12-04-issue-detail-chat-layout): the agent body container (the
    // Markdown parent, the element right before the run link) is borderless —
    // it flows like ConversationView's markdown instead of a bordered card.
    const agentBody = within(result).getByTestId('comment-run-link-c-result').previousElementSibling
    expect(agentBody?.className ?? '').not.toContain('border')
    // The cancelled system row shows its badge and the plain-text body.
    expect(within(cancelled).getByText('run 已取消')).toBeTruthy()
    expect(within(cancelled).getByText('用户取消了这次 run')).toBeTruthy()
  })

  it('shows the steer receipt without a run block, and the run under its trigger', () => {
    const comments = [
      comment({ id: 'c-trigger', created_at: '2026-11-28T10:00:00Z' }),
      comment({ id: 'c-steer', created_at: '2026-11-28T10:01:00Z', dispatch: 'steered', body: '更紧凑些' }),
    ]
    const runs = [run({ id: 'r-main', status: 'running', trigger_comment_id: 'c-trigger' })]
    render(<CommentTimeline comments={comments} runs={runs} agentNames={agentNames} />)
    const steer = screen.getByTestId('comment-row-c-steer')
    expect(within(steer).getByTestId('comment-dispatch-c-steer').textContent).toBe('已注入运行中的 run')
    expect(within(steer).queryByTestId('run-block-r-main')).toBeNull()
    expect(within(screen.getByTestId('comment-row-c-trigger')).getByTestId('run-block-r-main')).toBeTruthy()
  })

  it('renders the status_change row as a centered divider and the run link expands the RunBlock in place', () => {
    const comments = [
      comment({ id: 'c-status', author_type: 'system', type: 'status_change', body: 'open → in_progress' }),
      comment({ id: 'c-trigger', created_at: '2026-11-28T10:00:30Z' }),
      comment({
        id: 'c-result',
        created_at: '2026-11-28T10:02:00Z',
        author_type: 'agent',
        type: 'run_result',
        body: 'done',
        agent_id: 'a1',
        source_task_id: 'r1',
        dispatch: 'none',
        parent_id: 'c-trigger',
      }),
    ]
    const runs = [run({ id: 'r1', trigger_comment_id: 'c-trigger' })]
    const onExpandRun = vi.fn()
    render(
      <CommentTimeline
        comments={comments}
        runs={runs}
        agentNames={agentNames}
        expandedRunId={null}
        onExpandRun={onExpandRun}
      />,
    )
    expect(screen.getByTestId('comment-row-c-status').textContent).toContain('open → in_progress')
    // Collapsed by default: no transcript.
    expect(screen.queryByTestId('run-block-transcript-r1')).toBeNull()
    // 12-03-remove-tasks-view: the run link asks the parent to expand the
    // matching RunBlock in the timeline instead of switching to the removed
    // Tasks view.
    fireEvent.click(screen.getByTestId('comment-run-link-c-result'))
    expect(onExpandRun).toHaveBeenCalledWith('r1')

    // With the expansion applied (controlled), the transcript appears.
    cleanup()
    render(
      <CommentTimeline
        comments={comments}
        runs={runs}
        agentNames={agentNames}
        expandedRunId="r1"
        onExpandRun={onExpandRun}
      />,
    )
    expect(screen.getByTestId('run-block-transcript-r1')).toBeTruthy()
    // Clicking the same run link again asks the parent to collapse (toggle).
    fireEvent.click(screen.getByTestId('comment-run-link-c-result'))
    expect(onExpandRun).toHaveBeenLastCalledWith(null)
    // The RunBlock header toggle follows the same contract: false → collapse
    // this run (null), never another id.
    fireEvent.click(screen.getByTestId('run-block-toggle-r1'))
    expect(onExpandRun).toHaveBeenLastCalledWith(null)
  })

  it('falls back to the raw agent id (then "agent") when the name is unknown', () => {
    const comments = [
      comment({
        id: 'c-r1',
        author_type: 'agent',
        type: 'run_result',
        body: 'x',
        agent_id: 'a-ghost',
        source_task_id: null,
      }),
      comment({
        id: 'c-r2',
        author_type: 'agent',
        type: 'run_result',
        body: 'y',
        agent_id: null,
        source_task_id: null,
      }),
    ]
    render(<CommentTimeline comments={comments} runs={[]} agentNames={agentNames} />)
    expect(screen.getByTestId('comment-row-c-r1').textContent).toContain('a-ghost')
    expect(screen.getByTestId('comment-row-c-r2').textContent).toContain('agent')
  })
})
