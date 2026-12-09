// version.ts 的纯函数测试：解析 / 比较规则与 Go internal/version 严格一致
// （AC1 同款边界；AC16 的四组横幅判定）。

import { describe, expect, it } from 'vitest'
import { APP_VERSION, parseVersion, compareVersion, clientUpgradeNotice } from './version'

describe('parseVersion', () => {
  it('accepts strict x.y.z (same rules as Go internal/version.Parse)', () => {
    expect(parseVersion('0.2.0')).toEqual([0, 2, 0])
    expect(parseVersion('10.0.1')).toEqual([10, 0, 1])
    expect(parseVersion('0.0.0')).toEqual([0, 0, 0])
    expect(parseVersion('9.9.9')).toEqual([9, 9, 9])
  })

  it('rejects leading zeros (01.2.0 would numerically alias 1.2.0)', () => {
    expect(parseVersion('01.2.0')).toBeNull()
    expect(parseVersion('1.02.0')).toBeNull()
    expect(parseVersion('1.2.03')).toBeNull()
  })

  it('rejects wrong segment counts', () => {
    expect(parseVersion('1.2')).toBeNull()
    expect(parseVersion('1.2.3.4')).toBeNull()
    expect(parseVersion('1..0')).toBeNull()
  })

  it('rejects prefixes, suffixes, whitespace, signs and empty strings', () => {
    expect(parseVersion('v1.2.0')).toBeNull()
    expect(parseVersion('1.2.0-1')).toBeNull()
    expect(parseVersion('1.2.0+b')).toBeNull()
    expect(parseVersion(' 1.2.0')).toBeNull()
    expect(parseVersion('1.2.0 ')).toBeNull()
    expect(parseVersion('')).toBeNull()
    expect(parseVersion('dev')).toBeNull()
    expect(parseVersion('-1.2.0')).toBeNull()
    expect(parseVersion('+1.2.0')).toBeNull()
  })
})

describe('compareVersion', () => {
  it('orders numerically, segment by segment', () => {
    expect(compareVersion([0, 2, 0], [0, 10, 0])).toBeLessThan(0)
    expect(compareVersion([1, 0, 0], [1, 0, 0])).toBe(0)
    expect(compareVersion([0, 10, 0], [0, 2, 0])).toBeGreaterThan(0)
    expect(compareVersion([2, 0, 0], [1, 9, 9])).toBeGreaterThan(0)
    expect(compareVersion([0, 1, 0], [0, 1, 1])).toBeLessThan(0)
  })
})

describe('clientUpgradeNotice (AC16)', () => {
  it('shows when the app build is older than the server minimum', () => {
    expect(clientUpgradeNotice('0.1.0', '0.2.0')).toBe('桌面端过旧（当前 0.1.0），请升级到 ≥ 0.2.0')
  })

  it('never shows for dev builds (unparsable self)', () => {
    expect(clientUpgradeNotice('dev', '0.2.0')).toBeNull()
  })

  it('never shows without a server minimum (empty or unparsable)', () => {
    expect(clientUpgradeNotice('0.2.0', '')).toBeNull()
    expect(clientUpgradeNotice('0.2.0', 'dev')).toBeNull()
  })

  it('does not show when the app satisfies the minimum', () => {
    expect(clientUpgradeNotice('0.2.0', '0.1.0')).toBeNull()
    expect(clientUpgradeNotice('0.2.0', '0.2.0')).toBeNull()
  })
})

describe('APP_VERSION', () => {
  it('falls back to dev when no build-time define is present (vitest)', () => {
    expect(APP_VERSION).toBe('dev')
  })
})
