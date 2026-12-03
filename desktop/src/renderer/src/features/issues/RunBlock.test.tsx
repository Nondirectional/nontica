// RunBlock tests (12-03-issue-as-thread): status badge, wall-clock
// duration, failure reason row, expand → transcript (with the
// requestTaskSubscribe wiring) and the cancel affordance for active runs.

import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { RunBlock, runBlockCancelSummary, runBlockDuration } from './RunBlock'
import { realtimeStore } from '../../store/realtime'
import type { Task } from '../../../../shared/protocol'

const { subscribeSpy } = vi.hoisted(() => ({ subscribeSpy: vi.fn() }))

vi.mock('../../realtime/ws', () => ({
  requestTaskSubscribe: subscribeSpy,
  requestRealtimeRedial: vi.fn(),
  onTaskSubscribe: vi.fn(() => () => {}),
  onRealtimeRedial: vi.fn(() => () => {}),
  connectRealtime: vi.fn(),
}))

vi.mock('../tasks/MessageStream', () => ({
  MessageStream: ({ taskId }: { taskId: string }): ReactElement => (
    <div data-testid={`message-stream-${taskId}`}>{`stream:${taskId}`}</div>
  ),
}))

const WID = '11111111-1111-4111-8111-111111111111'

function run(partial: Partial<Task> & { id: string }): Task {
  return {
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'completed',
    priority: 0,
    prompt: 'first pass',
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
  subscribeSpy.mockClear()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

describe('runBlockDuration (pure)', () => {
  it('formats seconds / minutes / hours from started_at → completed_at', () => {
    expect(runBlockDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:00:45Z' })).toBe('45s')
    expect(runBlockDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:03:07Z' })).toBe('3m7s')
    expect(runBlockDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:01:00Z' })).toBe('1m')
    expect(runBlockDuration({ started_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T11:02:00Z' })).toBe('1h2m')
  })

  it('falls back to dispatched_at before the run starts, and to now while running', () => {
    expect(
      runBlockDuration({ started_at: null, dispatched_at: '2026-11-28T10:00:00Z', completed_at: '2026-11-28T10:00:10Z' }),
    ).toBe('10s')
    const now = Date.now()
    const running = runBlockDuration({
      started_at: new Date(now - 5_000).toISOString(),
      completed_at: null,
    })
    expect(running).toBe('5s')
  })

  it("returns '' before the run has any timing", () => {
    expect(runBlockDuration({ started_at: null, completed_at: null })).toBe('')
  })
})

describe('runBlockCancelSummary (pure)', () => {
  it('takes the first line and truncates past 60 chars', () => {
    expect(runBlockCancelSummary({ prompt: '第一行\n第二行' })).toBe('第一行')
    const long = 'x'.repeat(80)
    expect(runBlockCancelSummary({ prompt: long })).toBe('x'.repeat(60) + '…')
  })
})

describe('RunBlock (render)', () => {
  it('shows the status label, the run id8 and the duration', () => {
    render(<RunBlock task={run({ id: 'r-done' })} />)
    expect(screen.getByTestId('run-block-r-done').textContent).toContain('已完成')
    expect(screen.getByTestId('run-block-r-done').textContent).toContain('run r-done'.slice(0, 12))
    expect(screen.getByTestId('run-block-r-done').textContent).toContain('1m')
  })

  it('shows the failure reason for a failed run', () => {
    render(<RunBlock task={run({ id: 'r-fail', status: 'failed', failure_reason: 'agent_error', error: 'boom\nstack line' })} />)
    const block = screen.getByTestId('run-block-r-fail')
    expect(block.textContent).toContain('agent 自身错误')
    expect(block.textContent).toContain('boom')
  })

  it('expands to the transcript and subscribes on expand (wiring)', async () => {
    const task = run({ id: 'r-live', status: 'running', started_at: new Date(Date.now() - 3_000).toISOString(), completed_at: null })
    render(<RunBlock task={task} onCancel={(): void => {}} />)
    expect(screen.queryByTestId('run-block-transcript-r-live')).toBeNull()
    expect(subscribeSpy).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('run-block-toggle-r-live'))
    expect(subscribeSpy).toHaveBeenCalledWith('r-live')
    expect(screen.getByTestId('run-block-transcript-r-live').textContent).toContain('stream:r-live')
  })

  it('offers cancel only for active, non-pending, non-cancelling runs', () => {
    const onCancel = vi.fn()
    const { rerender } = render(<RunBlock task={run({ id: 'r-a', status: 'queued' })} onCancel={onCancel} />)
    expect(screen.getByRole('button', { name: '取消 run r-a' })).toBeTruthy()
    // Terminal status → no cancel affordance.
    rerender(<RunBlock task={run({ id: 'r-a', status: 'failed' })} onCancel={onCancel} />)
    expect(screen.queryByRole('button', { name: '取消 run r-a' })).toBeNull()
    // No handler wired → no affordance either.
    rerender(<RunBlock task={run({ id: 'r-a', status: 'running' })} />)
    expect(screen.queryByRole('button', { name: '取消 run r-a' })).toBeNull()
    // Cancel requested already → hidden (cancel_pending semantics).
    rerender(
      <RunBlock
        task={run({ id: 'r-a', status: 'running', cancel_requested_at: '2026-11-28T10:01:30Z' })}
        onCancel={onCancel}
      />,
    )
    expect(screen.queryByRole('button', { name: '取消 run r-a' })).toBeNull()
    // Clicking the affordance calls the handler with the task.
    rerender(<RunBlock task={run({ id: 'r-a', status: 'running' })} onCancel={onCancel} />)
    fireEvent.click(screen.getByRole('button', { name: '取消 run r-a' }))
    expect(onCancel).toHaveBeenCalledWith(expect.objectContaining({ id: 'r-a' }))
  })

  it('compact mode hides the expand toggle and transcript', async () => {
    const task = run({ id: 'r-c' })
    render(<RunBlock task={task} compact />)
    expect(screen.queryByTestId('run-block-toggle-r-c')).toBeNull()
    // Even after re-render cycles there is no transcript region.
    await waitFor(() => {
      expect(screen.queryByTestId('run-block-transcript-r-c')).toBeNull()
    })
    expect(subscribeSpy).not.toHaveBeenCalled()
  })
})
