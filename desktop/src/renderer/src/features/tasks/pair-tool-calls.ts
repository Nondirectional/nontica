// Tool call pairing: merge tool_use + tool_result rows sharing a call_id into
// one renderable unit. Streaming arrivals are arbitrarily ordered (a result
// can land before its use when frames interleave), so pairing is order-free
// and stable. Pure functions, unit-tested (AC6).

import type { Message } from '../../../../shared/protocol'

export type StreamItem =
  | { kind: 'text'; message: Message }
  | { kind: 'thinking'; message: Message }
  | { kind: 'tool'; use: Message | null; result: Message | null }
  | { kind: 'status'; message: Message }
  | { kind: 'error'; message: Message }
  | { kind: 'user'; message: Message }

export function isToolMessage(m: Message): boolean {
  return m.type === 'tool_use' || m.type === 'tool_result'
}

/**
 * Pair tool_use / tool_result messages by call_id.
 *
 * Rules:
 * - Messages WITHOUT a usable call_id stay standalone (their own item, not
 *   merged into anything).
 * - A use+result pair with the same call_id becomes ONE item, regardless of
 *   arrival order (result-first is legal during streaming).
 * - Multiple pairs keep first-appearance order of each call_id.
 * - Unpaired uses / results render alone.
 * - text / thinking / status / error / user messages pass through in stream order.
 *
 * Input must already be seq-ascending (store guarantees this); the output
 * order follows first appearance of each seq.
 */
export function pairToolCalls(messages: Message[]): StreamItem[] {
  const items: StreamItem[] = []
  // call_id -> index into items of its (possibly half-open) tool item.
  const openPairs = new Map<string, number>()

  for (const m of messages) {
    if (!isToolMessage(m)) {
      items.push(toPlainItem(m))
      continue
    }
    const callId = typeof m.call_id === 'string' && m.call_id !== '' ? m.call_id : null
    if (callId === null) {
      // No pairing key: render standalone in stream position.
      items.push({ kind: 'tool', use: m.type === 'tool_use' ? m : null, result: m.type === 'tool_result' ? m : null })
      continue
    }
    const existingIndex = openPairs.get(callId)
    if (existingIndex === undefined) {
      openPairs.set(callId, items.length)
      items.push({ kind: 'tool', use: m.type === 'tool_use' ? m : null, result: m.type === 'tool_result' ? m : null })
      continue
    }
    // Second row for a known call_id: fill the slot. (A third row would mean
    // a server-side protocol violation; the slot simply gets overwritten.)
    const item = items[existingIndex]
    if (item.kind === 'tool') {
      if (m.type === 'tool_use') item.use = m
      else item.result = m
    }
  }
  return items
}

function toPlainItem(m: Message): StreamItem {
  switch (m.type) {
    case 'text':
      return { kind: 'text', message: m }
    case 'thinking':
      return { kind: 'thinking', message: m }
    case 'status':
      return { kind: 'status', message: m }
    case 'error':
      return { kind: 'error', message: m }
    case 'user':
      // Must be recognized before the status fallback or the transcript
      // would render the user's own words as a grey system line.
      return { kind: 'user', message: m }
    // Unknown types degrade to a status line rather than disappearing. Since
    // 12-02 that status row is only kept by an otherwise-empty round (dropped
    // as soon as the round has real content), so an unknown type next to text
    // vanishes instead of showing as a grey line — extend the union above.
    default:
      return { kind: 'status', message: m }
  }
}

/** Keys that identify "the" argument worth showing in a collapsed tool row. */
const SUMMARY_KEYS = ['path', 'command', 'file_path', 'pattern', 'url', 'query', 'name', 'id'] as const

/**
 * One-line summary for a collapsed tool row: tool name + first matching
 * string argument, truncated to 60 chars. Falls back to the tool name alone.
 */
export function toolCallSummary(tool: string | null | undefined, input: unknown): string {
  const name = typeof tool === 'string' && tool !== '' ? tool : '工具调用'
  if (input !== null && typeof input === 'object') {
    const record = input as Record<string, unknown>
    for (const key of SUMMARY_KEYS) {
      const value = record[key]
      if (typeof value === 'string' && value !== '') {
        return `${name} ${truncate(value, 60)}`
      }
    }
  }
  if (typeof input === 'string' && input !== '') {
    return `${name} ${truncate(input, 60)}`
  }
  return name
}

export function truncate(text: string, max: number): string {
  return text.length > max ? text.slice(0, max) + '…' : text
}
