// Round layout for the message stream: splits one task's seq-ascending
// Message[] into rounds (a user message opens a new round) and lays each
// round out as an ORDERED BLOCK LIST — `RoundSegment.blocks`. An
// ActivityBlock (one contiguous stretch of agent process: thinking / tool
// calls / status) and a TextBlock (one stretch of agent prose) alternate in
// time order, so the renderer can draw intermediate prose as its own
// Markdown block BETWEEN the process stretches instead of burying it in the
// activity list. A TextBlock with `final === true` is the round's RESULT —
// the text after the round's LAST tool item (a tool-less round makes ALL
// its text final, D4 of 11-30-activity-rollup-result-split). Intermediate
// text is a `final: false` TextBlock and is NO LONGER an activity row: the
// `Activity` union has no `text` kind anymore. `activities` (all activity
// blocks flattened) and `result` / `resultRange` (the final TextBlock's
// reading) remain as DERIVED fields filled by layoutRounds, so existing
// readers and assertions keep working. Errors are pulled out of the flow
// entirely so the activity window (5 rows) can never scroll the failure
// reason away (AC4).
//
// `status` rows are a FALLBACK for an empty round, not a peer of
// thinking / tool: a round keeps them only while it has no other activity
// activity AND no non-empty text block (a status-only round still shows its
// status lines, e.g. pi died before any content); otherwise every status
// row of that round is dropped (12-02-drop-running-status-row). Legacy
// 「running」rows from before that task disappear at render time without a
// DB migration.
//
// Pure render-layer merge (same E1 stance as the old groupTurns it
// replaces): store, protocol and DB keep the raw per-delta rows. The fold
// mirrors groupTurns — run pairToolCalls once over the whole window first
// (order-free call_id pairing), then fold the StreamItems in stream order —
// but:
//   - consecutive text chunks merge into ONE TextBlock (no separator — pi
//     deltas are raw slices of the original text); a thinking chunk or a
//     tool call is a TEXT-BLOCK BOUNDARY (a new block starts on either
//     side), which is what replaces the old "text is its own activity"
//     separation;
//   - the result anchor is the round's LAST tool item: text after it is
//     `final`. A round with no tool is a pure-text round — all its text is
//     final (D4), which falls out of `index > lastToolIndex` with -1;
//   - status / error are stream-level events: they never interrupt a text
//     merge (unlike groupTurns's hard system separator). A status row opens
//     / joins the CURRENT activity stretch, so the drop below stays
//     per-stretch.
// Because the anchor needs the round's LAST tool position, items are
// bucketed per round first, then folded — a single pass cannot see the
// future.
//
// Consecutive same-tool calls collapse into ONE `tool_group` row
// (12-02-group-consecutive-tool-calls): a run of ≥2 adjacent `tool`
// activities with an equal `tool` name becomes a single `tool_group` (id =
// first member's id, `tools` = the run); a run of exactly 1 stays a plain
// `tool` (no ×1). Any non-tool activity and a different tool name never
// merge. The grouping runs per ACTIVITY BLOCK — never across a TextBlock,
// the prose is itself the separator — and AFTER the status drop so a
// dropped status row cannot split a run; `result` / `errors` / the
// lastToolIndex anchor are computed before it and stay untouched.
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

/**
 * One row of the activity list (the「执行过程」rollup). Intermediate agent
 * prose is NOT here anymore — it is a TextBlock in `RoundSegment.blocks`.
 */
export type Activity =
  | { kind: 'thinking'; id: string; content: string; range: TurnRange }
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

/** 一段连续的过程（thinking / tool / tool_group / status），被文本块隔开。 */
export interface ActivityBlock {
  kind: 'activity'
  activities: Activity[]
}

/** 一段文本；`final === true` 即该轮的最终回复（每轮至多一个，且是最后一个文本块）。 */
export interface TextBlock {
  kind: 'text'
  content: string
  range: TurnRange
  final: boolean
}

/** 有序块列表的一员：过程段与文本段按时间顺序交替。 */
export type RoundBlock = ActivityBlock | TextBlock

/** An error row, rendered below the result block outside the window. */
export interface RoundError {
  id: string
  content: string
  range: TurnRange
}

/** One round: user prompt → [process stretch / text stretch ...] → errors. */
export interface RoundSegment {
  user: { content: string; range: TurnRange } | null
  /** 有序块列表：时间顺序，渲染直接 map。 */
  blocks: RoundBlock[]
  /** 派生：所有 activity 块的 activities 拍平（status 丢弃 / 分组之后）。 */
  activities: Activity[]
  /** 派生：`final` 文本块的内容，无则 ''。 */
  result: string
  /** 派生：`final` 文本块的 range，无则 null。 */
  resultRange: TurnRange | null
  errors: RoundError[]
}

/** `layoutRounds` options. */
export interface LayoutRoundsOptions {
  /**
   * True while the owning TASK is still running. The trailing round (the
   * last bucket only) then also drops its status rows while it has neither
   * real work nor a non-empty text block: the round is still streaming and
   * the status-only block would flash until the first delta lands.
   * Non-trailing rounds and non-running turns keep the fallback (a finished
   * status-only turn still shows its status lines — there is nothing else
   * to show).
   */
  running?: boolean
}

/**
 * Layout seq-ascending messages into rounds. Consecutive text chunks merge
 * into one TextBlock and consecutive thinking chunks into one thinking
 * activity WITHOUT separators — pi deltas are raw slices of the original
 * text. A thinking chunk or a tool call breaks a text merge (block
 * boundary); status and error rows never break any merge (stream-level
 * events, not content separators).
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
      blocks: [],
      activities: [],
      result: '',
      resultRange: null,
      errors: [],
    }
    rounds.push(round)

    // The result anchor: the position of this round's LAST tool item. Text
    // after it is final (the reply); a tool-less round has anchor -1, so ALL
    // its text is final (pure-text round, D4).
    let lastToolIndex = -1
    for (let i = 0; i < bucket.items.length; i++) {
      if (bucket.items[i].kind === 'tool') lastToolIndex = i
    }

    // Fold state. Invariant for both "current" pointers: the block object
    // ALWAYS sits in `round.blocks` already — merged chunks keep appending
    // into the pushed block (same reference), so a boundary is just a null
    // assignment. All assignments are direct (no closures), which keeps TS
    // control-flow narrowing usable at the read sites.
    let currentActivity: ActivityBlock | null = null
    let currentText: TextBlock | null = null
    // Per-activity-block positions of the status rows pushed below; dropped
    // after the fold when the round turned out to own real work (status is
    // a fallback only). Keyed by the block object — fresh per fold.
    const statusIndices = new Map<ActivityBlock, number[]>()

    for (let i = 0; i < bucket.items.length; i++) {
      const item = bucket.items[i]
      switch (item.kind) {
        case 'tool': {
          currentText = null
          if (currentActivity === null) {
            currentActivity = { kind: 'activity', activities: [] }
            round.blocks.push(currentActivity)
          }
          const block = currentActivity
          const tool = item.use?.tool ?? item.result?.tool ?? null
          block.activities.push({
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
          // Text closes the current process stretch, then either extends the
          // open text block (same final-ness, no separator) or opens a new
          // one. status / error in between do NOT close it (stream events).
          currentActivity = null
          const m = item.message
          const final = i > lastToolIndex
          if (currentText !== null && currentText.final === final) {
            currentText.content += m.content ?? ''
            extendRange(currentText.range, m)
          } else {
            const block: TextBlock = { kind: 'text', content: m.content ?? '', range: single(m), final }
            round.blocks.push(block)
            currentText = block
          }
          break
        }
        case 'thinking': {
          // Thinking closes the current text block (a text-block boundary)
          // and keeps appending into the current process stretch when its
          // tail is already thinking.
          currentText = null
          if (currentActivity === null) {
            currentActivity = { kind: 'activity', activities: [] }
            round.blocks.push(currentActivity)
          }
          const block = currentActivity
          const last = block.activities[block.activities.length - 1]
          if (last !== undefined && last.kind === 'thinking') {
            last.content += item.message.content ?? ''
            extendRange(last.range, item.message)
          } else {
            block.activities.push({
              kind: 'thinking',
              id: item.message.id,
              content: item.message.content ?? '',
              range: single(item.message),
            })
          }
          break
        }
        case 'status': {
          // Stream-level event: never interrupts the open text block; it
          // opens / joins the current process stretch so the drop below
          // stays per-stretch. A fallback row — see the drop after the loop.
          if (currentActivity === null) {
            currentActivity = { kind: 'activity', activities: [] }
            round.blocks.push(currentActivity)
          }
          const block = currentActivity
          let indices = statusIndices.get(block)
          if (indices === undefined) {
            indices = []
            statusIndices.set(block, indices)
          }
          indices.push(block.activities.length)
          block.activities.push({ kind: 'status', id: item.message.id, content: item.message.content ?? '', range: single(item.message) })
          break
        }
        case 'error': {
          // Stream-level event: pulled out of the flow entirely, order kept.
          // Never interrupts a text merge (the result anchor is the last
          // tool, not the errors).
          round.errors.push({ id: item.message.id, content: item.message.content ?? '', range: single(item.message) })
          break
        }
        case 'user':
          break // bucketed above; unreachable
      }
    }

    // --- End of round, fixed order (design §2.2): drop → group → derive. ---

    // 1) Status rows are only an EMPTY round's fallback: once the round owns
    // any non-status activity in some stretch, or any non-empty text block
    // (a tool-less round's reply is a text block, not an activity), every
    // status row of the round is dropped. A running turn's TRAILING round
    // additionally hides a status-only, result-less round: it is still
    // streaming, not finished (the user bubble stays — only the rollup is
    // hidden).
    const trailingAndRunning = options?.running === true && isLastRound
    let roundHasWork = false
    for (const block of round.blocks) {
      if (block.kind === 'activity') {
        const statusCount = statusIndices.get(block)?.length ?? 0
        if (block.activities.length > statusCount) {
          roundHasWork = true
          break
        }
      } else if (block.content !== '') {
        roundHasWork = true
        break
      }
    }
    if (roundHasWork || trailingAndRunning) {
      for (const block of round.blocks) {
        if (block.kind !== 'activity') continue
        const indices = statusIndices.get(block)
        if (indices === undefined || indices.length === 0) continue
        const drop = new Set(indices)
        block.activities = block.activities.filter((_, i) => !drop.has(i))
      }
      // A status-only stretch whose rows were just dropped is no longer a
      // segment: prune it so `blocks.length` stays the true structure count
      // (the renderer keys nodes off blocks; a phantom empty block would be
      // a node that renders null). Text blocks are never pruned.
      round.blocks = round.blocks.filter((block) => block.kind === 'text' || block.activities.length > 0)
    }

    // 2) Group consecutive same-tool runs WITHIN each activity block, after
    // the status drop: a dropped status row must not split what is really a
    // consecutive run (AC2), and a TextBlock between two runs is itself the
    // separator — grouping never crosses it.
    for (const block of round.blocks) {
      if (block.kind === 'activity') block.activities = groupConsecutiveTools(block.activities)
    }

    // 3) Derive the convenience fields: flatten the activity stretches, and
    // read result / resultRange off the LAST final text block (at most one
    // exists per round — final texts are contiguous after the anchor and
    // merge into a single block). Backward loop instead of
    // Array.prototype.findLast: the tsconfig lib is ES2022, which predates
    // findLast (ES2023).
    round.activities = round.blocks.flatMap((block) => (block.kind === 'activity' ? block.activities : []))
    let finalBlock: TextBlock | null = null
    for (let i = round.blocks.length - 1; i >= 0; i--) {
      const block = round.blocks[i]
      if (block.kind === 'text' && block.final) {
        finalBlock = block
        break
      }
    }
    round.result = finalBlock !== null ? finalBlock.content : ''
    round.resultRange = finalBlock !== null ? finalBlock.range : null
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
      blocks: [],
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
