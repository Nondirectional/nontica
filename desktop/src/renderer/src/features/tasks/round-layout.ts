// Round layout for the message stream: splits one task's seq-ascending
// Message[] into rounds (a user message opens a new round), and inside each
// round separates the AGENT PROCESS (thinking / tool calls / intermediate
// text → the activity list) from the RESULT (all text after the last tool
// call → the final assistant reply, rendered as Markdown) — decision D4 of
// 11-30-activity-rollup-result-split. Errors are pulled out of the flow
// entirely so the 15-row activity window can never scroll the failure
// reason away (AC4).
//
// `status` rows are a FALLBACK for an empty round, not a peer of
// thinking / tool / text: a round keeps them only while it has no other
// activity AND no result (a status-only round still shows its status lines,
// e.g. pi died before any content); otherwise every status row of that round
// is dropped (12-02-drop-running-status-row). Keyed on BOTH activities and
// `result` because a tool-less round's reply text is `result`, not an
// activity —「[user, status running, text hi]」is the exact shape of the
// screenshot's「执行过程 · 共 1 条 / running」bug. Legacy「running」rows
// from before that task disappear at render time without a DB migration.
//
// Pure render-layer merge (same E1 stance as the old groupTurns it replaces):
// store, protocol and DB keep the raw per-delta rows. The fold mirrors
// groupTurns — run pairToolCalls once over the whole window first (order-free
// call_id pairing), then fold the StreamItems in stream order — but:
//   - thinking and text stay SEPARATE activities (per-kind icons, D3);
//   - the result anchor is the round's LAST tool item: text after it is the
//     reply. A round with no tool is a pure-text round — all its text is the
//     reply (D4), which falls out of `index > lastToolIndex` with -1;
//   - status / error are stream-level events: they never interrupt a
//     text/thinking merge (unlike groupTurns's hard system separator).
// Because the anchor needs the round's LAST tool position, items are bucketed
// per round first, then folded — a single pass cannot see the future.
//
// Consecutive same-tool calls collapse into ONE `tool_group` row
// (12-02-group-consecutive-tool-calls): a run of ≥2 adjacent `tool`
// activities with an equal `tool` name becomes a single `tool_group` (id =
// first member's id, `tools` = the run); a run of exactly 1 stays a plain
// `tool` (no ×1). Any non-tool activity (text / thinking / status) is a
// separator, and different tool names never merge. The grouping runs AFTER
// the status drop so a dropped status row cannot split a run, and it only
// re-groups the activity list — `result` / `errors` / the lastToolIndex
// anchor are computed before it and stay untouched.
//
// While the owning task is RUNNING (`options.running`), the TRAILING round
// also hides a status-only, result-less round (12-02-streaming-status-
// flash): that round is still streaming, its first text / thinking / tool
// delta is merely not there yet, and the legacy「running」row would otherwise
// draw「执行过程 · 共 1 条」for a few hundred milliseconds and then vanish
// with the first delta (or stay forever when the reply never arrives). Only
// the last bucket qualifies — a finished round has nothing else to show.

import type { Message } from '../../../../shared/protocol'
import { pairToolCalls, toolCallSummary } from './pair-tool-calls'
import type { StreamItem } from './pair-tool-calls'

/** seq / created_at span of a merged block, for the hover timestamp layer. */
export interface TurnRange {
  firstSeq: number
  lastSeq: number
  firstAt?: string
  lastAt?: string
}

/** One row of the activity list (the「执行过程」rollup). */
export type Activity =
  | { kind: 'thinking'; id: string; content: string; range: TurnRange }
  | { kind: 'text'; id: string; content: string; range: TurnRange }
  | ToolActivity
  | { kind: 'tool_group'; id: string; tool: string | null; tools: ToolActivity[] }
  | { kind: 'status'; id: string; content: string; range: TurnRange }

/** One paired tool call (a `tool_use` / `tool_result` pair, either half may be missing). */
export interface ToolActivity {
  kind: 'tool'
  id: string
  tool: string | null
  summary: string
  use: Message | null
  result: Message | null
}

/** An error row, rendered below the result block outside the window. */
export interface RoundError {
  id: string
  content: string
  range: TurnRange
}

/** One round: user prompt → agent process → final result → errors. */
export interface RoundSegment {
  user: { content: string; range: TurnRange } | null
  activities: Activity[]
  result: string
  resultRange: TurnRange | null
  errors: RoundError[]
}

/** `layoutRounds` options. */
export interface LayoutRoundsOptions {
  /**
   * True while the owning TASK is still running. The trailing round (the
   * last bucket only) then also drops its status rows while it has neither
   * real work nor a result: the round is still streaming and the status-only
   * block would flash until the first delta lands. Non-trailing rounds and
   * non-running turns keep the fallback (a finished status-only turn still
   * shows its status lines — there is nothing else to show).
   */
  running?: boolean
}

/**
 * Layout seq-ascending messages into rounds. Consecutive same-kind text /
 * thinking chunks concatenate WITHOUT separators — pi deltas are raw slices
 * of the original text. A text chunk between two thinking chunks breaks
 * their merge (per-kind activities stay independent); status and error rows
 * never break a merge (stream-level events, not content separators).
 */
export function layoutRounds(messages: Message[], options?: LayoutRoundsOptions): RoundSegment[] {
  // Bucket the paired items per round; a user item opens a new bucket. A
  // leading round without a user message keeps user: null (E4 legacy tasks).
  const buckets: { user: Message | null; items: StreamItem[] }[] = []
  for (const item of pairToolCalls(messages)) {
    if (item.kind === 'user') {
      buckets.push({ user: item.message, items: [] })
      continue
    }
    if (buckets.length === 0) {
      buckets.push({ user: null, items: [] })
    }
    buckets[buckets.length - 1].items.push(item)
  }

  const rounds: RoundSegment[] = []
  for (let b = 0; b < buckets.length; b++) {
    const bucket = buckets[b]
    const isLastRound = b === buckets.length - 1
    const round: RoundSegment = {
      user: bucket.user !== null ? { content: bucket.user.content ?? '', range: single(bucket.user) } : null,
      activities: [],
      result: '',
      resultRange: null,
      errors: [],
    }
    rounds.push(round)

    // The result anchor: the position of this round's LAST tool item. Text
    // after it is the reply; a tool-less round has anchor -1, so ALL its
    // text is the reply (pure-text round, D4).
    let lastToolIndex = -1
    for (let i = 0; i < bucket.items.length; i++) {
      if (bucket.items[i].kind === 'tool') lastToolIndex = i
    }

    // Current same-kind merge (thinking or text) accumulating in activities.
    // Invariant: `current` always references an object ALREADY pushed to
    // `round.activities` — merged text/thinking chunks keep appending into
    // the pushed activity (same reference), so flushing is just nulling.
    // `startCurrent` mutates it; readers copy to a local first because TS
    // narrows a closure-mutated let to never at use sites after a null path.
    let current: { kind: 'thinking' | 'text'; id: string; content: string; range: TurnRange } | null = null
    // Positions of the status rows pushed below; dropped after the fold when
    // the round turned out to own real work (status is a fallback only).
    const statusIndices: number[] = []

    const startCurrent = (kind: 'thinking' | 'text', m: Message): void => {
      const activity: Activity =
        kind === 'text'
          ? { kind: 'text', id: m.id, content: m.content ?? '', range: single(m) }
          : { kind: 'thinking', id: m.id, content: m.content ?? '', range: single(m) }
      round.activities.push(activity)
      current = activity
    }

    for (let i = 0; i < bucket.items.length; i++) {
      const item = bucket.items[i]
      switch (item.kind) {
        case 'tool': {
          current = null
          const tool = item.use?.tool ?? item.result?.tool ?? null
          round.activities.push({
            kind: 'tool',
            // Pairing key first: a tool_result can arrive BEFORE its tool_use
            // (pairToolCalls fills `use` later), and the row's React key must
            // not flip with arrival order — a tool_group keyed on its first
            // member would otherwise remount and lose the user's open state.
            id: item.use?.call_id ?? item.result?.call_id ?? item.use?.id ?? item.result?.id ?? '',
            tool,
            summary: toolCallSummary(tool, item.use?.input),
            use: item.use,
            result: item.result,
          })
          break
        }
        case 'text': {
          // Any text breaks a thinking merge (content event, per-kind
          // activities), then either extends a text-activity merge or
          // appends to the result.
          const m = item.message
          const textCurrent = current as { kind: 'text'; content: string; range: TurnRange } | null
          if (i > lastToolIndex) {
            current = null
            round.result += m.content ?? ''
            if (round.resultRange === null) round.resultRange = single(m)
            else extendRange(round.resultRange, m)
          } else if (textCurrent === null || textCurrent.kind !== 'text') {
            startCurrent('text', m)
          } else {
            textCurrent.content += m.content ?? ''
            extendRange(textCurrent.range, m)
          }
          break
        }
        case 'thinking': {
          const m = item.message
          const thinkingCurrent = current as { kind: 'thinking'; content: string; range: TurnRange } | null
          if (thinkingCurrent === null || thinkingCurrent.kind !== 'thinking') {
            startCurrent('thinking', m)
          } else {
            thinkingCurrent.content += m.content ?? ''
            extendRange(thinkingCurrent.range, m)
          }
          break
        }
        case 'status': {
          // Stream-level event: its own activity, no merge interruption. A
          // fallback row — see the statusIndices drop after the loop.
          statusIndices.push(round.activities.length)
          round.activities.push({ kind: 'status', id: item.message.id, content: item.message.content ?? '', range: single(item.message) })
          break
        }
        case 'error': {
          // Stream-level event: pulled out of the flow entirely, order kept.
          // Never interrupts a text/thinking merge (D4: the result anchor is
          // the last tool, not the errors).
          round.errors.push({ id: item.message.id, content: item.message.content ?? '', range: single(item.message) })
          break
        }
        case 'user':
          break // bucketed above; unreachable
      }
    }
    // Status rows are only an EMPTY round's fallback: once the round owns any
    // thinking / tool / text activity, or has a result (a tool-less round's
    // reply is result, not an activity), every status row of the round is
    // dropped. A running turn's TRAILING round additionally hides a
    // status-only, result-less round: it is still streaming, not finished
    // (the user bubble stays — only the rollup is hidden).
    const trailingAndRunning = options?.running === true && isLastRound
    const hasRealWork = round.activities.length > statusIndices.length || round.result !== ''
    if (statusIndices.length > 0 && (hasRealWork || trailingAndRunning)) {
      const drop = new Set(statusIndices)
      round.activities = round.activities.filter((_, i) => !drop.has(i))
    }
    // Group consecutive same-tool runs LAST, after the status drop: a dropped
    // status row must not split what is really a consecutive run (AC2).
    round.activities = groupConsecutiveTools(round.activities)
    current = null
  }
  return rounds
}

/**
 * Collapse every run of ≥2 CONSECUTIVE `tool` activities whose `tool` name
 * is equal (both null counts as equal) into ONE `tool_group`. Stable single
 * pass: a run of exactly 1 stays a plain `tool` (no ×1, D2a); any non-tool
 * activity and a different tool name both end the current run. Grouping is
 * by tool NAME only — `read ×3` says more than「工具 ×3」(D2), and all tools
 * are treated alike (D3).
 */
export function groupConsecutiveTools(activities: Activity[]): Activity[] {
  const out: Activity[] = []
  let run: ToolActivity[] = []
  const flush = (): void => {
    if (run.length >= 2) {
      out.push({ kind: 'tool_group', id: run[0].id, tool: run[0].tool, tools: run })
    } else if (run.length === 1) {
      out.push(run[0])
    }
    run = []
  }
  for (const activity of activities) {
    if (activity.kind !== 'tool') {
      flush()
      out.push(activity)
      continue
    }
    if (run.length > 0 && run[run.length - 1].tool !== activity.tool) {
      flush()
    }
    run.push(activity)
  }
  flush()
  return out
}

/**
 * The queued-turn fallback for ConversationView: a user bubble synthesized
 * from the task's prompt before the daemon reports the first user row.
 */
export function promptOnlySegment(prompt: string): RoundSegment[] {
  return [
    {
      user: { content: prompt, range: { firstSeq: 0, lastSeq: 0 } },
      activities: [],
      result: '',
      resultRange: null,
      errors: [],
    },
  ]
}

function single(message: Message): TurnRange {
  return { firstSeq: message.seq, lastSeq: message.seq, firstAt: message.created_at, lastAt: message.created_at }
}

function extendRange(range: TurnRange, message: Message): void {
  range.lastSeq = message.seq
  range.lastAt = message.created_at
}
