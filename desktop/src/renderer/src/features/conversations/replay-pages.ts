// Merging older replay pages into the already-loaded transcript
// (11-30-fix-conversation-replay-truncation): the replay answers with the
// LATEST window first, and「加载更早消息」prepends strictly older turns. A
// refetch (active turn changed) must not drop already-loaded older history —
// new pages merge into the existing list instead of replacing it. Pure
// helpers, unit-testable without rendering.

import type { ConversationTurnMessages, Message } from '../../../../shared/protocol'

/** Sort by seq ascending, dedup by seq (the first copy wins). */
export function mergeMessages(messages: Message[], incoming: Message[]): Message[] {
  const bySeq = new Map<number, Message>()
  for (const m of messages) bySeq.set(m.seq, m)
  for (const m of incoming) {
    if (!bySeq.has(m.seq)) bySeq.set(m.seq, m)
  }
  return [...bySeq.values()].sort((a, b) => a.seq - b.seq)
}

/**
 * Merge older replay turns in FRONT of the already-loaded ones: `older`
 * pages arrive old→new, but every NEW turn in them is older than everything
 * in `existing`, so fresh ids are prepended while `existing` keeps its
 * order. A task_id present on both sides is a window-boundary top-up: its
 * messages merge in place (per-seq, existing copy wins), its status refreshes
 * from the newer page. `skipTaskId` (the live turn) is dropped from `older`
 * and never from `existing` — the live turn renders from the store, replay
 * rows for it are redundant. Duplicate ids within `older` itself keep the
 * first occurrence (pages never overlap; this only guards a double click).
 */
export function mergeTasks(
  existing: ConversationTurnMessages[],
  older: ConversationTurnMessages[],
  skipTaskId: string | null,
): ConversationTurnMessages[] {
  const byId = new Map<string, ConversationTurnMessages>()
  for (const turn of existing) byId.set(turn.task_id, turn)
  const freshIds = new Set<string>()
  for (const turn of older) {
    if (turn.task_id === skipTaskId) continue
    const known = byId.get(turn.task_id)
    if (known !== undefined) {
      // Keep the per-turn metadata (prompt / failure_reason / error) from the
      // newer page; only the rows are merged.
      byId.set(turn.task_id, { ...turn, messages: mergeMessages(known.messages, turn.messages) })
      continue
    }
    byId.set(turn.task_id, turn)
    freshIds.add(turn.task_id)
  }
  // Existing turns stay in display order (possibly message-topped-up); the
  // fresh ones are strictly older and go in front, old→new as received.
  const freshOrdered: ConversationTurnMessages[] = []
  const kept: ConversationTurnMessages[] = []
  for (const turn of byId.values()) {
    if (freshIds.has(turn.task_id)) freshOrdered.push(turn)
    else kept.push(turn)
  }
  return [...freshOrdered, ...kept]
}

/**
 * Derive the older-pages cursor of a merged transcript: the oldest loaded
 * task plus the smallest seq it carries. The server answers with rows
 * strictly older than `after`, so re-passing this cursor tops up any rows of
 * that task a window boundary skipped and then continues into the tasks
 * above it. `null` when nothing is loaded (the plain no-cursor request is
 * the right call then).
 */
export function olderCursor(tasks: ConversationTurnMessages[]): string | null {
  const oldest = tasks[0]
  if (oldest === undefined) return null
  let min: number | null = null
  for (const m of oldest.messages) {
    if (min === null || m.seq < min) min = m.seq
  }
  if (min === null) return null
  return `${oldest.task_id}:${min}`
}
