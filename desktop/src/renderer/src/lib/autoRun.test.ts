// autoRun judge tests: the AC3 truth table (boundary points, cross-midnight,
// start==end), timezone independence (client-local America/New_York vs
// config Asia/Shanghai), disabled/no-interval shortcuts, and nextBoundary.

import { describe, expect, it } from 'vitest'
import { DEFAULT_AUTO_RUN_CONFIG, formatBoundary, isIdleAt, nextBoundary, normaliseAutoRunConfig } from './autoRun'
import type { AutoRunConfig } from '../../../shared/protocol'

/** Build a Date from wall-clock fields in a given timezone (inverse of the
 *  judge's zoneParts), so tests express points in the config's zone. */
function zonedISO(timeZone: string, isoWeekday: number, hhmm: string): string {
  // Reference instants whose UTC weekday+time are easy to reason about:
  // anchor on a known UTC instant then scan for the wanted local wall clock.
  const weekdays: Record<string, number> = { Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6, Sun: 7 }
  const dayName = Object.keys(weekdays).find((n) => weekdays[n] === isoWeekday) ?? 'Mon'
  const fmt = new Intl.DateTimeFormat('en-US', {
    timeZone,
    weekday: 'short',
    hourCycle: 'h23',
    hour: '2-digit',
    minute: '2-digit',
  })
  // 2026-11-30 is a Monday. Scan minute-grained from that week.
  const anchor = Date.parse('2026-11-30T00:00:00Z')
  const limit = anchor + 8 * 24 * 60 * 60 * 1000
  for (let t = anchor; t < limit; t += 60_000) {
    const parts = fmt.formatToParts(new Date(t))
    const get = (type: string): string => parts.find((p) => p.type === type)?.value ?? ''
    if (get('weekday') === dayName && `${get('hour')}:${get('minute')}` === hhmm) return new Date(t).toISOString()
  }
  throw new Error(`no instant found for ${timeZone} ${dayName} ${hhmm}`)
}

function weekdayConfig(partial: Partial<AutoRunConfig>): AutoRunConfig {
  return { ...DEFAULT_AUTO_RUN_CONFIG, enabled: true, timezone: 'Asia/Shanghai', ...partial }
}

describe('normaliseAutoRunConfig', () => {
  it('maps {} / missing / partial configs onto the disabled defaults', () => {
    expect(normaliseAutoRunConfig(undefined)).toEqual(DEFAULT_AUTO_RUN_CONFIG)
    expect(normaliseAutoRunConfig(null)).toEqual(DEFAULT_AUTO_RUN_CONFIG)
    expect(normaliseAutoRunConfig({})).toEqual(DEFAULT_AUTO_RUN_CONFIG)
    expect(normaliseAutoRunConfig({ enabled: true })).toEqual({ ...DEFAULT_AUTO_RUN_CONFIG, enabled: true })
    expect(normaliseAutoRunConfig({ enabled: true, busy: [{ days: [1], start: '09:00', end: '10:00' }] }).busy).toHaveLength(1)
  })
})

describe('isIdleAt', () => {
  it('disabled → always busy; busy=[] → always idle', () => {
    const at = zonedISO('Asia/Shanghai', 2, '10:30')
    expect(isIdleAt({ ...DEFAULT_AUTO_RUN_CONFIG, enabled: false, busy: [] }, new Date(at))).toBe(false)
    expect(isIdleAt({ ...DEFAULT_AUTO_RUN_CONFIG, enabled: true, busy: [] }, new Date(at))).toBe(true)
  })

  it('an unloadable timezone fails closed (busy), even with busy=[] (Go parity)', () => {
    const bad = weekdayConfig({ timezone: 'Mars/Olympus', busy: [{ days: [1], start: '09:00', end: '10:00' }] })
    expect(isIdleAt(bad, new Date())).toBe(false)
    // Go's IsIdleAt loads the location before it looks at the busy list; the
    // desktop badge must not claim「现在是闲时」while the scheduler stays idle.
    expect(isIdleAt(weekdayConfig({ timezone: 'Mars/Olympus', busy: [] }), new Date())).toBe(false)
  })

  it('out-of-range HH:MM rows (25:00 / 09:60) are malformed, not midnight-adjacent', () => {
    // 25:00 would otherwise parse as 1500 min = 01:00 next day and silently
    // turn a typo into a real window.
    const cfg = weekdayConfig({ busy: [{ days: [1], start: '25:00', end: '26:00' }] })
    const monday = new Date('2026-12-07T01:30:00Z') // 09:30 Asia/Shanghai
    expect(isIdleAt(cfg, monday)).toBe(true)
    const over = weekdayConfig({ busy: [{ days: [1], start: '09:60', end: '10:00' }] })
    expect(isIdleAt(over, monday)).toBe(true)
  })

  it('AC3 table: Mon–Fri 09:00–12:00 & 14:00–18:00 evaluated in Asia/Shanghai', () => {
    const config = weekdayConfig({ busy: [
      { days: [1, 2, 3, 4, 5], start: '09:00', end: '12:00' },
      { days: [1, 2, 3, 4, 5], start: '14:00', end: '18:00' },
    ] })
    const cases: Array<[number, string, boolean]> = [
      [1, '08:59', true],
      [1, '09:00', false],
      [1, '11:59', false],
      [1, '12:00', true],
      [1, '13:59', true],
      [1, '14:00', false],
      [1, '17:59', false],
      [1, '18:00', true],
      [6, '10:00', true], // Saturday
      [1, '12:30', true], // lunch gap
    ]
    for (const [day, time, idle] of cases) {
      expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', day, time))), `${day} ${time}`).toBe(idle)
    }
  })

  it('client local tz (America/New_York) ≠ config tz (Asia/Shanghai): same instant, right answer', () => {
    // UTC 2026-12-01T22:30Z = Tue 06:30 in Shanghai (idle, before 09:00)
    // = Tue 17:30 in New York. Only the config zone may matter.
    const config = weekdayConfig({ busy: [{ days: [1, 2, 3, 4, 5], start: '09:00', end: '18:00' }] })
    expect(isIdleAt(config, new Date('2026-12-01T22:30:00Z'))).toBe(true)
    // UTC 2026-12-02T02:30Z = Tue 10:30 Shanghai (busy) / Mon 21:30 New York.
    expect(isIdleAt(config, new Date('2026-12-02T02:30:00Z'))).toBe(false)
  })

  it('cross-midnight: days=[6] 23:00–02:00 covers Sat 23:30 and Sun 01:00; Sun 02:00 idle', () => {
    const config = weekdayConfig({ busy: [{ days: [6], start: '23:00', end: '02:00' }] })
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 6, '23:30')))).toBe(false)
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 7, '01:00')))).toBe(false)
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 7, '02:00')))).toBe(true)
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 6, '22:59')))).toBe(true)
  })

  it('start == end covers nothing', () => {
    const config = weekdayConfig({ busy: [{ days: [1, 2, 3, 4, 5, 6, 7], start: '09:00', end: '09:00' }] })
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 1, '09:00')))).toBe(true)
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 1, '08:59')))).toBe(true)
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 1, '09:01')))).toBe(true)
  })

  it('malformed interval rows are ignored (fail open on that row)', () => {
    const config = weekdayConfig({ busy: [{ days: [1], start: '9:00', end: '10:00' }] })
    expect(isIdleAt(config, new Date(zonedISO('Asia/Shanghai', 1, '09:30')))).toBe(true)
  })
})

describe('nextBoundary', () => {
  it('disabled or interval-free configs never flip', () => {
    expect(nextBoundary({ ...DEFAULT_AUTO_RUN_CONFIG, enabled: false }, new Date())).toBeNull()
    expect(nextBoundary({ ...DEFAULT_AUTO_RUN_CONFIG, enabled: true, busy: [] }, new Date())).toBeNull()
  })

  it('finds the busy→idle flip at 12:00 from a 11:30 lunch start', () => {
    const config = weekdayConfig({ busy: [
      { days: [1, 2, 3, 4, 5], start: '09:00', end: '12:00' },
      { days: [1, 2, 3, 4, 5], start: '14:00', end: '18:00' },
    ] })
    const at = new Date(zonedISO('Asia/Shanghai', 1, '11:30'))
    const boundary = nextBoundary(config, at)
    expect(boundary).not.toBeNull()
    expect(formatBoundary(config, boundary)).toBe('11/30 12:00')
    // and the boundary instant itself sits on the other side
    expect(isIdleAt(config, boundary as Date)).toBe(true)
  })

  it('from an idle Saturday, the next boundary is Monday 09:00', () => {
    const config = weekdayConfig({ busy: [{ days: [1, 2, 3, 4, 5], start: '09:00', end: '18:00' }] })
    const at = new Date(zonedISO('Asia/Shanghai', 6, '12:00'))
    const boundary = nextBoundary(config, at)
    expect(boundary).not.toBeNull()
    expect(isIdleAt(config, boundary as Date)).toBe(false)
    // …and that instant is a Monday 09:00 in the config zone.
    const parts = new Intl.DateTimeFormat('en-US', {
      timeZone: 'Asia/Shanghai', weekday: 'short', hourCycle: 'h23', hour: '2-digit', minute: '2-digit',
    }).formatToParts(boundary as Date)
    const get = (type: string): string => parts.find((p) => p.type === type)?.value ?? ''
    expect(get('weekday')).toBe('Mon')
    expect(`${get('hour')}:${get('minute')}`).toBe('09:00')
  })

  it('a cross-midnight boundary is found too', () => {
    const config = weekdayConfig({ busy: [{ days: [6], start: '23:00', end: '02:00' }] })
    const at = new Date(zonedISO('Asia/Shanghai', 6, '22:00'))
    const boundary = nextBoundary(config, at)
    expect(boundary).not.toBeNull()
    expect(isIdleAt(config, boundary as Date)).toBe(false) // Sat 23:00 busy
  })
})
