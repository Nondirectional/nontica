// Round-window helpers for the MessageStream「加载更早」backlog (12-09-run-
// load-more-count). The old window counted RAW MESSAGE ROWS (`WINDOW_STEP =
// 500`, `messages.slice(len - n)`): thinking deltas used to land one row per
// pi delta, so a run with a few hundred visible units could hold thousands of
// rows and the button read「前 4000 条」— a number that matched nothing the
// user could see.
//
// Why ROUNDS (a「问 → 答」unit), not rows or blocks:
//   - The user's mental unit of a transcript is one round (one question plus
//     everything the assistant did to answer it). An issue run is typically
//     1–3 rounds with thousands of rows, so counting rounds makes N a
//     single-digit, honest number.
//   - Not blocks/activities: computing those requires layoutRounds first — an
//     O(n) pass WITH tool pairing that would have to run over the FULL array
//     on every streaming delta just to size the window. That is a perf
//     regression. roundStarts below is a plain O(n) scan.
//
// Why the window cuts ON a round boundary (never mid-round): loading more
// reveals whole rounds, so the top of the visible transcript always starts
// where a conversation turn starts — no「half a question」head or orphaned
// process stretch.
//
// Capacity semantics of `visibleRounds`: it is a window CAPACITY, not an
// absolute offset. While streaming appends new rounds at the tail, the
// oldest rounds fall out of the capacity on their own, so hiddenRounds grows
// naturally — same behaviour as the old row-count window.

import type { Message } from '../../../../shared/protocol'

/** How many more rounds one「加载更早」click reveals. */
export const WINDOW_STEP_ROUNDS = 50

/**
 * Index of every round's FIRST message in a seq-ascending Message[]. Same
 * bucketing rule as round-layout's layoutRounds: a `user` row opens a new
 * round; a leading stretch without one (legacy E4 tasks) is its own round.
 * Empty input → empty output.
 */
export function roundStarts(messages: Message[]): number[] {
  const starts: number[] = []
  for (let i = 0; i < messages.length; i++) {
    // i === 0 opens unconditionally so a leading non-user stretch becomes a
    // round of its own (matches layoutRounds' user:null legacy bucket).
    if (messages[i].type === 'user' || starts.length === 0) starts.push(i)
  }
  return starts
}

/**
 * The newest `visibleRounds` rounds, cut on a round boundary. `visibleRounds`
 * is clamped to ≥ 1 (defence against 0/negative): an empty array returns []
 * and any non-empty transcript always shows at least one round.
 */
export function visibleRoundSlice(messages: Message[], visibleRounds: number): Message[] {
  if (messages.length === 0) return []
  const starts = roundStarts(messages)
  const from = starts[Math.max(0, starts.length - Math.max(1, visibleRounds))]
  return messages.slice(from)
}
