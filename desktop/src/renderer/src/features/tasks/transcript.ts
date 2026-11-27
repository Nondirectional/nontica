// Turn grouping for the message stream: merges per-chunk messages into a
// chat-like transcript. Merging happens ONLY at the render layer — store,
// protocol and DB keep the raw per-delta chunks (design E1), so historical
// tasks benefit with zero migration.
//
// Algorithm: run pairToolCalls over the full window first (order-free
// pairing by call_id), then fold the resulting StreamItems in stream order:
// consecutive text/thinking accumulate into one assistant turn; user opens a
// new turn; tool calls and system lines are hard separators (text before and
// after a tool call belong to different turns).

import type { Message } from '../../../../shared/protocol'
import { pairToolCalls } from './pair-tool-calls'
import type { StreamItem } from './pair-tool-calls'

/** seq / created_at span of a turn, for the hover timestamp layer. */
export interface TurnRange {
  firstSeq: number
  lastSeq: number
  firstAt?: string
  lastAt?: string
}

export type Turn =
  | { kind: 'user'; id: string; content: string; range: TurnRange }
  | { kind: 'assistant'; id: string; content: string; reasoning: string; range: TurnRange }
  | { kind: 'tool'; id: string; item: Extract<StreamItem, { kind: 'tool' }> }
  | { kind: 'system'; id: string; level: 'status' | 'error'; content: string; range: TurnRange }

/**
 * Group seq-ascending messages into turns. Output keeps first-appearance
 * order. Consecutive text/thinking deltas concatenate WITHOUT separators —
 * pi deltas are raw slices of the original text.
 */
export function groupTurns(messages: Message[]): Turn[] {
  const turns: Turn[] = []
  let assistant: Extract<Turn, { kind: 'assistant' }> | null = null

  const flush = (): void => {
    if (assistant !== null && (assistant.content !== '' || assistant.reasoning !== '')) {
      turns.push(assistant)
    }
    assistant = null
  }

  const startAssistant = (message: Message): Extract<Turn, { kind: 'assistant' }> => {
    if (assistant === null) {
      assistant = {
        kind: 'assistant',
        id: message.id,
        content: '',
        reasoning: '',
        range: single(message),
      }
    }
    return assistant
  }

  for (const item of pairToolCalls(messages)) {
    switch (item.kind) {
      case 'tool':
        flush()
        turns.push({ kind: 'tool', id: toolTurnId(item), item })
        break
      case 'text': {
        const turn = startAssistant(item.message)
        turn.content += item.message.content ?? ''
        extendRange(turn, item.message)
        break
      }
      case 'thinking': {
        const turn = startAssistant(item.message)
        turn.reasoning += item.message.content ?? ''
        extendRange(turn, item.message)
        break
      }
      case 'user':
        flush()
        turns.push({
          kind: 'user',
          id: item.message.id,
          content: item.message.content ?? '',
          range: single(item.message),
        })
        break
      default: {
        // status / error; pairToolCalls already degraded unknown types to
        // status, so no separate 'unknown' level is needed here.
        flush()
        const message = item.message
        turns.push({
          kind: 'system',
          id: message.id,
          level: item.kind === 'error' ? 'error' : 'status',
          content: message.content ?? '',
          range: single(message),
        })
      }
    }
  }
  flush()
  return turns
}

function single(message: Message): TurnRange {
  return { firstSeq: message.seq, lastSeq: message.seq, firstAt: message.created_at, lastAt: message.created_at }
}

function extendRange(turn: Extract<Turn, { kind: 'assistant' }>, message: Message): void {
  turn.range.lastSeq = message.seq
  turn.range.lastAt = message.created_at
}

function toolTurnId(item: Extract<StreamItem, { kind: 'tool' }>): string {
  return item.use?.id ?? item.result?.id ?? ''
}
