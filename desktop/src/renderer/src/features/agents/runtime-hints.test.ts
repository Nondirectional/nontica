import { describe, expect, it } from 'vitest'
import type { Runtime } from '../../../../shared/protocol'
import {
  CODEX_PERMISSION_NOTICE,
  blockedReasonHint,
  blockedReasonShort,
  providerAvailabilityHint,
  providerPermissionLabel,
  runtimeHint,
  runtimeReady,
  runtimeStatusLabel,
} from './runtime-hints'

function runtime(over: Partial<Runtime> = {}): Runtime {
  return {
    id: 'rt-1',
    daemon_id: 'd-1',
    provider: 'codex',
    device_name: 'macbook',
    status: 'online',
    max_concurrent_tasks: 2,
    created_at: '2026-12-17T00:00:00Z',
    ...over,
  }
}

describe('runtime hints', () => {
  it('separates manual YOLO from workspace-write idle runs and unknown sources', () => {
    expect(CODEX_PERMISSION_NOTICE).toContain('人工发起的 Codex 任务使用 YOLO')
    expect(CODEX_PERMISSION_NOTICE).toContain('闲时自动任务使用工作区可写沙箱')
    expect(CODEX_PERMISSION_NOTICE).toContain('无额外网络，不等待人工')
    expect(CODEX_PERMISSION_NOTICE).toContain('来源不明的任务不会按 YOLO 执行')
    expect(providerPermissionLabel('codex')).toBe('人工 YOLO；闲时自动任务工作区可写、无额外网络')
    expect(providerPermissionLabel('pi')).toBeNull()
  })

  it('describes credentials_required as missing separated server tokens', () => {
    expect(blockedReasonShort('credentials_required')).toBe('服务端令牌未分离')
    expect(blockedReasonHint('credentials_required')).toContain('HUMAN_TOKEN')
    expect(blockedReasonHint('credentials_required')).toContain('DAEMON_TOKEN')
    expect(blockedReasonHint('credentials_required')).not.toContain('Codex 登录')
  })

  it('maps every existing and newly introduced blocker to actionable copy', () => {
    for (const reason of [
      'runtime_offline',
      'bound_runtime_offline',
      'original_runtime_offline',
      'models_unavailable',
      'thinking_level_unavailable',
      'model_unavailable',
      'runtime_provider_mismatch',
      'session_unrecoverable',
    ]) {
      expect(blockedReasonShort(reason)).not.toBeNull()
      expect(blockedReasonHint(reason)).not.toBeNull()
    }
    expect(blockedReasonHint('future_reason')).toBe('future_reason')
  })

  it('treats offline and blocked runtimes as not ready', () => {
    expect(runtimeReady(runtime())).toBe(true)
    expect(runtimeReady(runtime({ status: 'offline' }))).toBe(false)
    expect(runtimeReady(runtime({ blocked_reason: 'credentials_required' }))).toBe(false)
  })

  it('formats compact list status with offline and blocker reasons', () => {
    expect(runtimeStatusLabel(runtime())).toBe('macbook · Codex')
    expect(runtimeStatusLabel(runtime({ status: 'offline' }))).toBe('macbook · Codex（离线）')
    expect(runtimeStatusLabel(runtime({ blocked_reason: 'credentials_required' }))).toBe(
      'macbook · Codex（服务端令牌未分离）',
    )
  })

  it('explains a selected offline or blocked runtime', () => {
    expect(runtimeHint(undefined)).toBeNull()
    expect(runtimeHint(runtime())).toBeNull()
    expect(runtimeHint(runtime({ status: 'offline' }))).toContain('执行机离线')
    const hint = runtimeHint(runtime({ blocked_reason: 'credentials_required' }))
    expect(hint).toContain('HUMAN_TOKEN')
    expect(hint).toContain('DAEMON_TOKEN')
  })

  it('surfaces credentials_required even when no runtime is bound', () => {
    const blocked = runtime({ blocked_reason: 'credentials_required' })
    const hint = providerAvailabilityHint('codex', [blocked])
    expect(hint).toContain('当前没有可用的 Codex 执行机')
    expect(hint).toContain('HUMAN_TOKEN')
    expect(hint).toContain('DAEMON_TOKEN')
  })

  it('stays quiet when an unbound provider has a ready runtime', () => {
    expect(providerAvailabilityHint('codex', [runtime()])).toBeNull()
  })
})
