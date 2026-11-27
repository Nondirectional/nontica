// Token usage presentation: defensive parsing of task.result.usage into rows
// the detail panel can render. Pure functions, unit-tested.
//
// Shape (protocol.TaskResult):
//   { output?, session_id?, work_dir?, usage?: [{ model?, input, output, cache_read, cache_write }] }

export interface UsageRow {
  model: string
  input: number
  output: number
  cacheRead: number
  cacheWrite: number
  total: number
}

const EMPTY: UsageRow[] = []

function finite(value: unknown): number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : 0
}

/**
 * Parse result.usage. Any malformed entry (missing counters, non-object) is
 * skipped rather than throwing: result is JSONB the daemon wrote and the UI
 * must never crash on it.
 */
export function parseUsage(result: unknown): UsageRow[] {
  if (typeof result !== 'object' || result === null || Array.isArray(result)) return EMPTY
  const usage = (result as { usage?: unknown }).usage
  if (!Array.isArray(usage)) return EMPTY
  const rows: UsageRow[] = []
  for (const entry of usage) {
    if (typeof entry !== 'object' || entry === null) continue
    const e = entry as Record<string, unknown>
    const input = finite(e.input)
    const output = finite(e.output)
    const cacheRead = finite(e.cache_read)
    const cacheWrite = finite(e.cache_write)
    if (input === 0 && output === 0 && cacheRead === 0 && cacheWrite === 0) continue
    rows.push({
      model: typeof e.model === 'string' && e.model !== '' ? e.model : 'unknown',
      input,
      output,
      cacheRead,
      cacheWrite,
      total: input + output + cacheRead + cacheWrite,
    })
  }
  return rows
}

/** Sum every column; 0 when there are no rows. */
export function usageTotal(rows: UsageRow[]): Omit<UsageRow, 'model'> {
  const total = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 }
  for (const r of rows) {
    total.input += r.input
    total.output += r.output
    total.cacheRead += r.cacheRead
    total.cacheWrite += r.cacheWrite
    total.total += r.total
  }
  return total
}

/** 12345 → "12.3k", 1_234_567 → "1.23M", 500 → "500". */
export function formatTokens(n: number): string {
  if (n < 1000) return String(n)
  if (n < 1_000_000) {
    const k = n / 1000
    return `${k < 100 ? k.toFixed(1) : Math.round(k)}k`
  }
  return `${(n / 1_000_000).toFixed(2)}M`
}

/** Byte count for a context file: B below 1024, then KiB / MiB with one decimal. */
export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`
  return `${(n / (1024 * 1024)).toFixed(1)} MiB`
}
