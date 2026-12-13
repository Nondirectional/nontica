// ContextRing: how full the pi session's context window currently is
// (12-13-context-usage-ring). Drawn as a 28px arc in the composer's
// bottom-right accessory slot, with the integer percentage inside it and the
// exact numbers in the tooltip / accessible name.
//
// The data is pi's own get_session_stats → contextUsage, forwarded by the daemon
// and stored server-side: a conversation owns one session, an issue one session
// per agent. `tokens` / `context_window` are null while pi cannot answer (right
// after compaction, until a fresh assistant response lands) — the ring then
// shows an empty track with「–」, never 0%: a stale number would be a lie.

import type { ContextUsageSample } from '../../../shared/protocol'
import { formatTokens } from '../features/tasks/usage-summary'

const SIZE = 28
const RADIUS = 11.5
const STROKE = 3
const CIRCUMFERENCE = 2 * Math.PI * RADIUS

/** 0–100 when both numbers are known, otherwise null (placeholder). */
export function contextUsagePercent(sample: ContextUsageSample | null): number | null {
  if (!sample) return null
  const { tokens, context_window } = sample
  if (tokens === null || context_window === null) return null
  if (!Number.isFinite(tokens) || !Number.isFinite(context_window) || context_window <= 0) return null
  return Math.max(0, Math.min(100, (tokens / context_window) * 100))
}

/** Colour by fill level: accent while comfortable, warning from 60%, error from
 *  85% (the same two thresholds drive the tooltip text in the copy below). */
function levelClass(percent: number | null): string {
  if (percent === null) return 'text-fg-subtle'
  if (percent >= 85) return 'text-error'
  if (percent >= 60) return 'text-warning'
  return 'text-accent'
}

export interface ContextRingProps {
  /** Latest stored sample, or null when the session was never sampled. */
  sample: ContextUsageSample | null
  /** What the session belongs to, used in the accessible name: e.g.「本对话」. */
  scopeLabel: string
}

export function ContextRing({ sample, scopeLabel }: ContextRingProps) {
  const percent = contextUsagePercent(sample)
  const rounded = percent === null ? null : Math.round(percent)
  const dash = percent === null ? 0 : (CIRCUMFERENCE * percent) / 100
  const detail =
    sample && sample.tokens !== null && sample.context_window !== null
      ? `${formatTokens(sample.tokens)} / ${formatTokens(sample.context_window)} tokens`
      : '暂未知（pi 未提供，或刚压缩完尚未有新一轮回复）'
  const label = rounded === null ? `${scopeLabel}上下文使用率：未知` : `${scopeLabel}上下文已用 ${rounded}%`

  return (
    <span
      className={`inline-flex size-7 shrink-0 items-center justify-center ${levelClass(percent)}`}
      role="img"
      aria-label={`${label}（${detail}）`}
      title={`上下文已用 ${rounded === null ? '–' : `${rounded}%`} · ${detail}`}
      data-testid="context-ring"
      data-percent={rounded === null ? '' : rounded}
    >
      <svg width={SIZE} height={SIZE} viewBox={`0 0 ${SIZE} ${SIZE}`} aria-hidden="true">
        {/* Track: always visible so an unknown value still reads as a gauge. */}
        <circle
          cx={SIZE / 2}
          cy={SIZE / 2}
          r={RADIUS}
          fill="none"
          strokeWidth={STROKE}
          className="stroke-border"
        />
        {percent === null || percent === 0 ? null : (
          <circle
            cx={SIZE / 2}
            cy={SIZE / 2}
            r={RADIUS}
            fill="none"
            strokeWidth={STROKE}
            strokeLinecap="round"
            stroke="currentColor"
            strokeDasharray={`${dash} ${CIRCUMFERENCE}`}
            // Start the arc at 12 o'clock: the default start is 3 o'clock.
            transform={`rotate(-90 ${SIZE / 2} ${SIZE / 2})`}
          />
        )}
        <text
          x={SIZE / 2}
          y={SIZE / 2}
          textAnchor="middle"
          dominantBaseline="central"
          className="fill-current text-[9px] font-medium tabular-nums"
        >
          {rounded === null ? '–' : rounded}
        </text>
      </svg>
    </span>
  )
}
