import { describe, expect, it } from 'vitest'
import { parseUsage, usageTotal, formatTokens, formatBytes } from './usage-summary'

describe('parseUsage', () => {
  it('parses result.usage rows and computes totals', () => {
    const rows = parseUsage({
      output: 'done',
      usage: [
        { model: 'a', input: 100, output: 20, cache_read: 5, cache_write: 1 },
        { model: 'b', input: 7, output: 0, cache_read: 0, cache_write: 0 },
      ],
    })
    expect(rows).toEqual([
      { model: 'a', input: 100, output: 20, cacheRead: 5, cacheWrite: 1, total: 126 },
      { model: 'b', input: 7, output: 0, cacheRead: 0, cacheWrite: 0, total: 7 },
    ])
  })

  it('returns [] for null / non-object / missing usage', () => {
    expect(parseUsage(null)).toEqual([])
    expect(parseUsage(undefined)).toEqual([])
    expect(parseUsage('x')).toEqual([])
    expect(parseUsage([1])).toEqual([])
    expect(parseUsage({ output: 'no usage here' })).toEqual([])
    expect(parseUsage({ usage: 'not-an-array' })).toEqual([])
  })

  it('skips malformed entries and non-numeric counters instead of throwing', () => {
    const rows = parseUsage({
      usage: [
        null,
        42,
        'str',
        { model: 'bad', input: 'lots', output: NaN, cache_read: -1, cache_write: Infinity },
        { model: 'ok', input: 3, output: 1 },
        { input: 1, output: 1 },
      ],
    })
    expect(rows).toEqual([
      { model: 'ok', input: 3, output: 1, cacheRead: 0, cacheWrite: 0, total: 4 },
      { model: 'unknown', input: 1, output: 1, cacheRead: 0, cacheWrite: 0, total: 2 },
    ])
  })

  it('drops all-zero rows', () => {
    expect(parseUsage({ usage: [{ model: 'z', input: 0, output: 0, cache_read: 0, cache_write: 0 }] })).toEqual([])
  })
})

describe('usageTotal', () => {
  it('sums every column', () => {
    const total = usageTotal([
      { model: 'a', input: 10, output: 1, cacheRead: 2, cacheWrite: 3, total: 16 },
      { model: 'b', input: 5, output: 4, cacheRead: 1, cacheWrite: 0, total: 10 },
    ])
    expect(total).toEqual({ input: 15, output: 5, cacheRead: 3, cacheWrite: 3, total: 26 })
  })

  it('is zero for no rows', () => {
    expect(usageTotal([])).toEqual({ input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 })
  })
})

describe('formatTokens', () => {
  it('formats plain, k and M', () => {
    expect(formatTokens(0)).toBe('0')
    expect(formatTokens(999)).toBe('999')
    expect(formatTokens(1000)).toBe('1.0k')
    expect(formatTokens(12_345)).toBe('12.3k')
    expect(formatTokens(1_234_567)).toBe('1.23M')
  })
})

describe('formatBytes', () => {
  it('renders B, KiB and MiB', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(1023)).toBe('1023 B')
    expect(formatBytes(1024)).toBe('1.0 KiB')
    expect(formatBytes(1536)).toBe('1.5 KiB')
    expect(formatBytes(1 << 20)).toBe('1.0 MiB')
  })
})
