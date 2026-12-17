import { describe, expect, it } from 'vitest'
import { failureReasonView, isRetryableReason } from './failure-reason'
import type { Task } from '../../../../shared/protocol'

function task(partial: Partial<Task>): Task {
  return {
    id: 't1',
    agent_id: 'a1',
    workspace_id: 'ws-1',
    project_id: 'p-1',
    source: 'api',
    archived: false,
    status: 'failed',
    priority: 0,
    prompt: 'p',
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-01-01T00:00:00Z',
    ...partial,
  }
}

describe('isRetryableReason', () => {
  it('matches the server whitelist', () => {
    for (const r of ['runtime_offline', 'runtime_recovery', 'timeout', 'provider_network']) {
      expect(isRetryableReason(r)).toBe(true)
    }
    for (const r of ['provider_auth', 'provider_quota', 'agent_error', 'cleanup_unconfirmed', '', null, undefined]) {
      expect(isRetryableReason(r)).toBe(false)
    }
  })
})

describe('failureReasonView', () => {
  it('returns null when there is no failure_reason', () => {
    expect(failureReasonView(task({}))).toBeNull()
    expect(failureReasonView(task({ failure_reason: null }))).toBeNull()
    expect(failureReasonView(task({ failure_reason: '' }))).toBeNull()
  })

  it('provider_auth → config, warning, explicitly not retried', () => {
    const v = failureReasonView(task({ failure_reason: 'provider_auth' }))
    expect(v?.tier).toBe('config')
    expect(v?.tone).toBe('warning')
    expect(v?.retryAuto).toBe(false)
    expect(v?.hint).toContain('不会自动重试')
    expect(v?.hint).toContain('API key')
  })

  it('provider_quota → quota, warning, explicitly not retried', () => {
    const v = failureReasonView(task({ failure_reason: 'provider_quota' }))
    expect(v?.tier).toBe('quota')
    expect(v?.tone).toBe('warning')
    expect(v?.retryAuto).toBe(false)
    expect(v?.hint).toContain('不会自动重试')
  })

  it('retryable reason with attempts left → retrying, info', () => {
    const v = failureReasonView(task({ failure_reason: 'provider_network', attempt: 1, max_attempts: 3 }))
    expect(v?.tier).toBe('retrying')
    expect(v?.tone).toBe('info')
    expect(v?.retryAuto).toBe(true)
    expect(v?.retried).toBe(true)
    expect(v?.hint).toContain('1 / 3')
    expect(v?.hint).toContain('自动排队重试')
  })

  it('retryable reason on the last attempt → infra (no retry queued)', () => {
    const v = failureReasonView(task({ failure_reason: 'provider_network', attempt: 3, max_attempts: 3 }))
    expect(v?.tier).toBe('infra')
    expect(v?.retried).toBe(false)
    expect(v?.hint).toContain('最大尝试次数')
  })

  it('runtime_recovery / runtime_offline / cleanup_unconfirmed → infra', () => {
    for (const reason of ['runtime_recovery', 'runtime_offline', 'cleanup_unconfirmed']) {
      const v = failureReasonView(task({ failure_reason: reason, attempt: 3, max_attempts: 3 }))
      expect(v?.tier).toBe('infra')
      expect(v?.tone).toBe('info')
    }
  })

  it('agent_error → agent, danger, not retried', () => {
    const v = failureReasonView(task({ failure_reason: 'agent_error' }))
    expect(v?.tier).toBe('agent')
    expect(v?.tone).toBe('danger')
    expect(v?.retryAuto).toBe(false)
    expect(v?.hint).toContain('不会自动重试')
  })

  it('unknown reason → agent tier, label falls back to the raw reason', () => {
    const v = failureReasonView(task({ failure_reason: 'some_new_reason' }))
    expect(v?.tier).toBe('agent')
    expect(v?.label).toBe('some_new_reason')
  })
})

it('distinguishes a lost session from an uncertain Codex network retry', () => {
  const lost = failureReasonView(task({ provider: 'codex', failure_reason: 'session_unrecoverable' }))
  expect(lost?.hint).toContain('手动重开')
  const network = failureReasonView(task({ provider: 'codex', failure_reason: 'provider_network' }))
  expect(network?.retried).toBe(false)
  expect(network?.hint).toContain('不会自动重发')
})
