// Token usage presentation: defensive parsing of task.result.usage into rows
// a run panel can render. Pure functions, unit-tested; the <UsageTable>
// component (moved out of the removed TaskDetail, 12-03-remove-tasks-view)
// renders those rows with a per-model breakdown and a total row.

import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@non/ui'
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

const USAGE_COLUMNS: { key: keyof Omit<UsageRow, 'model' | 'total'>; label: string }[] = [
  { key: 'input', label: 'input' },
  { key: 'output', label: 'output' },
  { key: 'cacheRead', label: 'cache_read' },
  { key: 'cacheWrite', label: 'cache_write' },
]

/** Per-model usage table + total row; the caller decides when to render it
 *  (only when result.usage parsed to at least one row). The total row appears
 *  only when several models contributed. */
export function UsageTable({ rows }: { rows: UsageRow[] }) {
  const total = usageTotal(rows)
  return (
    <Table className="text-xs">
      <TableHeader>
        <TableRow>
          <TableHead>model</TableHead>
          {USAGE_COLUMNS.map((c) => (
            <TableHead key={c.key} className="text-right">
              {c.label}
            </TableHead>
          ))}
          <TableHead className="text-right">合计</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((r) => (
          <TableRow key={r.model}>
            <TableCell className="font-mono">{r.model}</TableCell>
            {USAGE_COLUMNS.map((c) => (
              <TableCell key={c.key} className="text-right font-mono">
                {formatTokens(r[c.key])}
              </TableCell>
            ))}
            <TableCell className="text-right font-mono">{formatTokens(r.total)}</TableCell>
          </TableRow>
        ))}
        {rows.length > 1 ? (
          <TableRow>
            <TableCell className="font-medium">全部模型</TableCell>
            {USAGE_COLUMNS.map((c) => (
              <TableCell key={c.key} className="text-right font-mono">
                {formatTokens(total[c.key])}
              </TableCell>
            ))}
            <TableCell className="text-right font-mono">{formatTokens(total.total)}</TableCell>
          </TableRow>
        ) : null}
      </TableBody>
    </Table>
  )
}
