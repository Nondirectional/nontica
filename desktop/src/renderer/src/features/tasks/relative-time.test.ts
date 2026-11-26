import { describe, expect, it } from 'vitest'
import { formatRelativeTime, formatAbsoluteTime } from './relative-time'

const NOW = Date.parse('2026-11-26T12:00:00')

describe('formatRelativeTime', () => {
  it('returns 刚刚 within a minute', () => {
    expect(formatRelativeTime('2026-11-26T11:59:30', NOW)).toBe('刚刚')
  })

  it('returns N 分钟前 within an hour', () => {
    expect(formatRelativeTime('2026-11-26T11:57:00', NOW)).toBe('3 分钟前')
  })

  it('returns N 小时前 within a day', () => {
    expect(formatRelativeTime('2026-11-26T09:00:00', NOW)).toBe('3 小时前')
  })

  it('returns N 天前 within 30 days', () => {
    expect(formatRelativeTime('2026-11-24T12:00:00', NOW)).toBe('2 天前')
  })

  it('falls back to absolute date after 30 days', () => {
    expect(formatRelativeTime('2026-10-01T12:00:00', NOW)).toBe(formatAbsoluteTime('2026-10-01T12:00:00'))
  })

  it('clamps future timestamps (clock skew) to 刚刚', () => {
    expect(formatRelativeTime('2026-11-26T12:05:00', NOW)).toBe('刚刚')
  })

  it('returns — for invalid input', () => {
    expect(formatRelativeTime('not-a-date', NOW)).toBe('—')
  })
})

describe('formatAbsoluteTime', () => {
  it('formats YYYY-MM-DD HH:mm in local time', () => {
    // Construct from components so the assertion is timezone-independent.
    const d = new Date(2026, 10, 26, 9, 7)
    expect(formatAbsoluteTime(d.toISOString())).toBe('2026-11-26 09:07')
  })

  it('pads month / day / hour / minute', () => {
    const d = new Date(2026, 0, 5, 3, 4)
    expect(formatAbsoluteTime(d.toISOString())).toBe('2026-01-05 03:04')
  })

  it('returns — for invalid input', () => {
    expect(formatAbsoluteTime('nope')).toBe('—')
  })
})
