// RunBlock tests (12-03-issue-as-thread): status badge, wall-clock
// duration, failure reason row, expand → transcript (with the
// requestTaskSubscribe wiring) and the cancel affordance for active runs.
// 12-03-remove-tasks-view added the expanded detail section cases: usage
// table, attempt chain + retry origin, model / thinking / cwd / work dir.

import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { RunBlock, runBlockCancelSummary, runBlockDuration } from './RunBlock'
import { realtimeStore } from '../../store/realtime'
import type { Runtime, Task } from '../../../../shared/protocol'

const { subscribeSpy, cleanupSpy } = vi.hoisted(() => ({
  subscribeSpy: vi.fn(),
  cleanupSpy: vi.fn(),
}))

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

function runtime(partial: Partial<Runtime> & { id: string }): Runtime {
  return {
    daemon_id: 'd1',
    provider: 'codex',
    status: 'online',
    max_concurrent_tasks: 1,
    created_at: '2026-11-28T10:00:00Z',
    ...partial,
  }
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  subscribeSpy.mockClear()
  cleanupSpy.mockClear()
  subscribeSpy.mockReturnValue(cleanupSpy)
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

  it('shows the engine badge and execution / waiting-target machine labels', () => {
    realtimeStore.upsertRuntime(runtime({ id: 'rt-exec', device_name: 'Mac-Studio' }))
    realtimeStore.upsertRuntime(runtime({ id: 'rt-orig', device_name: 'Build-Mac', status: 'offline' }))
    render(<RunBlock task={run({ id: 'r-codex', provider: 'codex', runtime_id: 'rt-exec' })} />)
    expect(screen.getByTestId('run-block-engine-r-codex').textContent).toBe('Codex')
    expect(screen.getByTestId('run-block-machine-r-codex').textContent).toBe('执行机：Mac-Studio')

    cleanup()
    render(
      <RunBlock
        task={run({
          id: 'r-queued',
          provider: 'codex',
          status: 'queued',
          target_runtime_id: 'rt-orig',
        })}
      />,
    )
    expect(screen.getByTestId('run-block-engine-r-queued').textContent).toBe('Codex')
    expect(screen.getByTestId('run-block-machine-r-queued').textContent).toBe(
      '等待指定执行机：Build-Mac（离线）',
    )

    cleanup()
    // Legacy tasks without an explicit provider are Pi; no runtime means no
    // machine line.
    render(<RunBlock task={run({ id: 'r-pi' })} />)
    expect(screen.getByTestId('run-block-engine-r-pi').textContent).toBe('Pi')
    expect(screen.queryByTestId('run-block-machine-r-pi')).toBeNull()
  })

  it('unsubscribes on collapse, task switch, and unmount through the returned cleanup', () => {
    const first = run({ id: 'r-one', status: 'running' })
    const second = run({ id: 'r-two', status: 'running' })
    const { rerender, unmount } = render(<RunBlock task={first} expanded />)
    expect(subscribeSpy).toHaveBeenCalledWith('r-one')
    expect(cleanupSpy).not.toHaveBeenCalled()

    rerender(<RunBlock task={second} expanded />)
    expect(cleanupSpy).toHaveBeenCalledTimes(1)
    expect(subscribeSpy).toHaveBeenLastCalledWith('r-two')

    rerender(<RunBlock task={second} expanded={false} />)
    expect(cleanupSpy).toHaveBeenCalledTimes(2)
    unmount()
    expect(cleanupSpy).toHaveBeenCalledTimes(2)

    const mounted = render(<RunBlock task={first} expanded />)
    mounted.unmount()
    expect(cleanupSpy).toHaveBeenCalledTimes(3)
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

})

describe('RunBlock expanded details (12-03-remove-tasks-view, AC4)', () => {
  const expand = (task: Task): void => {
    render(<RunBlock task={task} />)
    fireEvent.click(screen.getByTestId(`run-block-toggle-${task.id}`))
  }

  it('renders model / thinking / cwd / work dir metadata with the agent-default fallbacks', () => {
    expand(run({ id: 'r-meta', model: 'magpie/auto/deepseek-v4.1-flash', thinking_level: 'high', work_dir: '/repo/.runs/w1' }))
    const details = screen.getByTestId('run-block-details-r-meta')
    expect(details.textContent).toContain('magpie/auto/deepseek-v4.1-flash')
    expect(details.textContent).toContain('thinking: high')
    expect(details.textContent).toContain('/repo')
    expect(details.textContent).toContain('/repo/.runs/w1')
  })

  it('falls back to 「agent 默认」 and 「—」 when model / work_dir are unset', () => {
    expand(run({ id: 'r-default' }))
    const details = screen.getByTestId('run-block-details-r-default')
    expect(details.textContent).toContain('agent 默认')
    expect(details.textContent).toContain('—')
    expect(details.textContent).not.toContain('thinking:')
  })

  it('shows the attempt row only when attempt > 1, with the retry origin for parent_task_id', () => {
    // attempt 1: no attempt row at all.
    expand(run({ id: 'r-first' }))
    expect(screen.getByTestId('run-block-details-r-first').textContent).not.toContain('尝试')
    cleanup()
    // attempt 3 without a parent: counts only.
    expand(run({ id: 'r-retry', attempt: 3, max_attempts: 5 }))
    const retry = screen.getByTestId('run-block-details-r-retry')
    expect(retry.textContent).toContain('尝试')
    expect(retry.textContent).toContain('3 / 5')
    expect(retry.textContent).not.toContain('重试自')
    cleanup()
    // attempt 2 with a parent: 「重试自 <id8>」.
    expand(run({ id: 'r-child', attempt: 2, parent_task_id: 'abcdef12-3333-4333-8333-333333333333' }))
    const child = screen.getByTestId('run-block-details-r-child')
    expect(child.textContent).toContain('2 / 3')
    expect(child.textContent).toContain('重试自 abcdef12')
  })

  it('renders the usage table only when result.usage parses to rows, with a total row for several models', () => {
    const usage = [
      { model: 'm-a', input: 1200, output: 300, cache_read: 0, cache_write: 0 },
      { model: 'm-b', input: 40, output: 960000, cache_read: 500, cache_write: 25 },
    ]
    expand(run({ id: 'r-usage', result: { output: 'ok', usage } }))
    const details = screen.getByTestId('run-block-details-r-usage')
    expect(details.textContent).toContain('用量')
    // Per-model rows with formatted token counts.
    expect(details.textContent).toContain('m-a')
    expect(details.textContent).toContain('1.2k')
    // 960000 → k >= 100 rounds to '960k' (formatTokens contract).
    expect(details.textContent).toContain('960k')
    // Two models → the aggregate row appears.
    expect(details.textContent).toContain('全部模型')
    // Column headers survive.
    expect(details.textContent).toContain('cache_read')
    cleanup()
    // No usage → no table section at all.
    expand(run({ id: 'r-nousage' }))
    expect(screen.getByTestId('run-block-details-r-nousage').textContent).not.toContain('用量')
  })

  it('expanding is controllable: expanded/onExpandedChange win over the inner state', () => {
    const onExpandedChange = vi.fn()
    const { rerender } = render(
      <RunBlock task={run({ id: 'r-ctl' })} expanded={false} onExpandedChange={onExpandedChange} />,
    )
    expect(screen.queryByTestId('run-block-transcript-r-ctl')).toBeNull()
    fireEvent.click(screen.getByTestId('run-block-toggle-r-ctl'))
    // Controlled: nothing renders until the parent applies the change, but
    // the request went out.
    expect(onExpandedChange).toHaveBeenCalledWith(true)
    expect(screen.queryByTestId('run-block-transcript-r-ctl')).toBeNull()
    rerender(<RunBlock task={run({ id: 'r-ctl' })} expanded onExpandedChange={onExpandedChange} />)
    expect(screen.getByTestId('run-block-transcript-r-ctl')).toBeTruthy()
    // Collapsing reports false; the parent applying expanded=false runs the
    // subscription cleanup.
    fireEvent.click(screen.getByTestId('run-block-toggle-r-ctl'))
    expect(onExpandedChange).toHaveBeenLastCalledWith(false)
  })
})
