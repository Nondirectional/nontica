// Pure idle/busy judge for the workspace auto-run config (D4/D5). The
// semantics mirror the server-side Go judge exactly — ISO weekdays
// (1=Mon … 7=Sun), busy=[] → always idle, enabled=false → always busy,
// end<=start spans midnight into days+1, start==end covers nothing — so the
// desktop badge and the scheduler agree. Evaluation is done in the config's
// timezone via Intl (never the client's local zone).

import type { AutoRunConfig } from '../../../shared/protocol'

/** Disabled default: an empty config `{}` or a missing one from an older
 *  server normalises to this so consumers never see a partial object. */
export const DEFAULT_AUTO_RUN_CONFIG: AutoRunConfig = {
  enabled: false,
  timezone: 'Asia/Shanghai',
  max_in_flight: 2,
  busy: [],
}

/** Tolerate older servers / never-configured workspaces: missing or `{}`
 *  config → disabled defaults; missing pieces keep their defaults. */
export function normaliseAutoRunConfig(config: Partial<AutoRunConfig> | null | undefined): AutoRunConfig {
  if (config === null || config === undefined) return { ...DEFAULT_AUTO_RUN_CONFIG }
  return {
    enabled: config.enabled === true,
    timezone: config.timezone === undefined || config.timezone === '' ? DEFAULT_AUTO_RUN_CONFIG.timezone : config.timezone,
    max_in_flight:
      typeof config.max_in_flight === 'number' && Number.isFinite(config.max_in_flight) && config.max_in_flight >= 1
        ? Math.floor(config.max_in_flight)
        : DEFAULT_AUTO_RUN_CONFIG.max_in_flight,
    busy: Array.isArray(config.busy) ? config.busy : [],
  }
}

/** "HH:MM" in 24h → minutes since midnight; NaN when malformed. */
function parseHHMM(value: string): number {
  const match = /^(\d{2}):(\d{2})$/.exec(value)
  if (match === null) return Number.NaN
  const hours = Number(match[1])
  const minutes = Number(match[2])
  if (hours > 23 || minutes > 59) return Number.NaN
  return hours * 60 + minutes
}

/** Wall-clock parts of `date` inside `timeZone` (h23 so midnight is 0). */
interface ZoneParts {
  /** ISO weekday: 1=Mon … 7=Sun. */
  weekday: number
  hour: number
  minute: number
}

function zoneParts(date: Date, timeZone: string): ZoneParts {
  const fmt = new Intl.DateTimeFormat('en-US', {
    timeZone,
    hourCycle: 'h23',
    weekday: 'short',
    hour: '2-digit',
    minute: '2-digit',
  })
  let weekday = 0
  let hour = 0
  let minute = 0
  for (const part of fmt.formatToParts(date)) {
    if (part.type === 'weekday') {
      const names = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
      const index = names.indexOf(part.value)
      weekday = index + 1 // 1=Mon … 7=Sun
    } else if (part.type === 'hour') {
      hour = Number(part.value)
    } else if (part.type === 'minute') {
      minute = Number(part.value)
    }
  }
  return { weekday, hour, minute }
}

/** Whether one busy interval covers `parts` on the given day, honouring the
 *  cross-midnight rule: end <= start spans into days+1 (the interval is
 *  checked against both the day itself and the day before, since a span from
 *  yesterday's row can reach into today); start == end covers nothing. */
function coversInterval(interval: { days: number[]; start: string; end: string }, parts: ZoneParts): boolean {
  const start = parseHHMM(interval.start)
  const end = parseHHMM(interval.end)
  if (Number.isNaN(start) || Number.isNaN(end)) return false
  const now = parts.hour * 60 + parts.minute
  const has = (day: number): boolean => interval.days.includes(day)
  if (start === end) return false // covers nothing, never "all day"
  if (end > start) {
    // Same-day window: start <= now < end.
    return has(parts.weekday) && now >= start && now < end
  }
  // Cross-midnight: end <= start spans start..24:00 on `days` and
  // 00:00..end on the following day.
  return (
    (has(parts.weekday) && now >= start) ||
    (has(((parts.weekday + 5) % 7) + 1) && now < end)
  )
}

/** Is `date` inside the config's idle window? enabled=false is always busy;
 *  busy=[] is always idle. An unloadable timezone fails closed (busy). */
export function isIdleAt(config: AutoRunConfig, date: Date): boolean {
  if (!config.enabled) return false
  // Resolve the zone FIRST — Go's IsIdleAt loads the location before looking
  // at the busy list, so an unloadable timezone is busy even with busy=[].
  let parts: ZoneParts
  try {
    parts = zoneParts(date, config.timezone)
  } catch {
    return false
  }
  if (config.busy.length === 0) return true
  for (const interval of config.busy) {
    if (coversInterval(interval, parts)) return false
  }
  return true
}

/** The next instant (>= date, minute resolution) where idle↔busy flips,
 *  or null when the state never changes (disabled / no busy intervals).
 *  Walks minute by minute over the next 8 days — enough to cross every
 *  interval at least once (7-day week + one cross-midnight tail), and only
 *  used for the dialog hint, never on a hot path. */
export function nextBoundary(config: AutoRunConfig, date: Date): Date | null {
  if (!config.enabled || config.busy.length === 0) return null
  const idleNow = isIdleAt(config, date)
  // Start of the next whole minute (a boundary never lies inside the
  // current minute: intervals are minute-grained).
  const cursor = new Date(date.getTime())
  cursor.setSeconds(0, 0)
  cursor.setMinutes(cursor.getMinutes() + 1)
  const limit = cursor.getTime() + 8 * 24 * 60 * 60 * 1000
  while (cursor.getTime() < limit) {
    if (isIdleAt(config, cursor) !== idleNow) return new Date(cursor.getTime())
    cursor.setMinutes(cursor.getMinutes() + 1)
  }
  return null
}

/** "下个边界 14:00" hint label in the config timezone, '' when never. */
export function formatBoundary(config: AutoRunConfig, boundary: Date | null): string {
  if (boundary === null) return ''
  try {
    const fmt = new Intl.DateTimeFormat('zh-CN', {
      timeZone: config.timezone,
      hourCycle: 'h23',
      month: 'numeric',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    })
    return fmt.format(boundary)
  } catch {
    return ''
  }
}
