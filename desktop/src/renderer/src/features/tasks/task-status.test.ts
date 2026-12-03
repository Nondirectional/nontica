import { describe, expect, it } from 'vitest'
import { taskStatusView, isTerminalStatus, isCancelRequested } from './task-status'
import type { Task } from '../../../../shared/protocol'

function task(partial: Partial<Task>): Task {
  return {
    id: 't1',
    agent_id: 'a1',
    workspace_id: 'ws-1',
    project_id: 'p-1',
    source: 'api',
    archived: false,
    status: 'queued',
    priority: 0,
    prompt: 'p',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-01-01T00:00:00Z',
    ...partial,
  }
}

describe('isTerminalStatus', () => {
  it('recognizes canonical terminal statuses', () => {
    expect(isTerminalStatus('completed')).toBe(true)
    expect(isTerminalStatus('failed')).toBe(true)
    expect(isTerminalStatus('cancelled')).toBe(true)
    expect(isTerminalStatus('running')).toBe(false)
    expect(isTerminalStatus('queued')).toBe(false)
    expect(isTerminalStatus('dispatched')).toBe(false)
  })
})

describe('isCancelRequested', () => {
  it('is true when cancel_requested_at is set and status is not terminal', () => {
    expect(isCancelRequested(task({ status: 'running', cancel_requested_at: '2026-01-01T01:00:00Z' }))).toBe(true)
    expect(isCancelRequested(task({ status: 'queued', cancel_requested_at: '2026-01-01T01:00:00Z' }))).toBe(true)
  })

  it('is false for terminal statuses even with cancel_requested_at set', () => {
    expect(isCancelRequested(task({ status: 'cancelled', cancel_requested_at: '2026-01-01T01:00:00Z' }))).toBe(false)
    expect(isCancelRequested(task({ status: 'completed', cancel_requested_at: '2026-01-01T01:00:00Z' }))).toBe(false)
  })

  it('is false without a cancel request', () => {
    expect(isCancelRequested(task({ status: 'running' }))).toBe(false)
    expect(isCancelRequested(task({ status: 'running', cancel_requested_at: null }))).toBe(false)
    expect(isCancelRequested(task({ status: 'running', cancel_requested_at: '' }))).toBe(false)
  })
})

describe('taskStatusView', () => {
  it('cancel-requested takes precedence over running', () => {
    const view = taskStatusView(task({ status: 'running', cancel_requested_at: '2026-01-01T01:00:00Z' }))
    expect(view.label).toBe('取消中')
    expect(view.badge).toBe('warning')
  })

  it('maps each status to its Chinese label', () => {
    expect(taskStatusView(task({ status: 'queued' })).label).toBe('等待')
    expect(taskStatusView(task({ status: 'dispatched' })).label).toBe('已派发')
    expect(taskStatusView(task({ status: 'running' })).label).toBe('运行中')
    expect(taskStatusView(task({ status: 'completed' })).label).toBe('已完成')
    expect(taskStatusView(task({ status: 'failed' })).label).toBe('失败')
    expect(taskStatusView(task({ status: 'cancelled' })).label).toBe('已取消')
  })

  it('maps badge variants per status', () => {
    expect(taskStatusView(task({ status: 'completed' })).badge).toBe('success')
    expect(taskStatusView(task({ status: 'failed' })).badge).toBe('danger')
    expect(taskStatusView(task({ status: 'cancelled' })).badge).toBe('neutral')
    expect(taskStatusView(task({ status: 'running' })).badge).toBe('accent')
  })

  it('falls back to the raw status string for unknown values', () => {
    expect(taskStatusView(task({ status: 'mysterious' })).label).toBe('mysterious')
  })
})
