// Relative time formatting for task rows ("3 分钟前") and inline absolute
// timestamps. Pure + deterministic: `now` is always injected for tests.

/**
 * Chinese relative time. Negative / future deltas (clock skew) clamp to 刚刚.
 * Granularity: <1min 刚刚, <60min N 分钟前, <24h N 小时前, <30d N 天前, else
 * absolute date.
 */
export function formatRelativeTime(iso: string, now: number = Date.now()): string {
  const then = Date.parse(iso)
  if (Number.isNaN(then)) return '—'
  const diff = Math.max(0, now - then)
  const minute = 60_000
  const hour = 3_600_000
  const day = 86_400_000
  if (diff < minute) return '刚刚'
  if (diff < hour) return `${Math.floor(diff / minute)} 分钟前`
  if (diff < day) return `${Math.floor(diff / hour)} 小时前`
  if (diff < 30 * day) return `${Math.floor(diff / day)} 天前`
  return formatAbsoluteTime(iso)
}

/** Locale-independent absolute stamp: YYYY-MM-DD HH:mm (local time). */
export function formatAbsoluteTime(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  const p = (n: number): string => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}
