// round-window pure-function unit tests (AC5 of 12-09-run-load-more-count):
// roundStarts bucketing (user opens a round, a leading non-user stretch is
// its own round, empty input) and visibleRoundSlice (empty input, few rounds,
// more rounds than the capacity, the 0/negative defence). Pure functions —
// no rendering.

import { describe, expect, it } from 'vitest'
import type { Message } from '../../../../shared/protocol'
import { roundStarts, visibleRoundSlice, WINDOW_STEP_ROUNDS } from './round-window'

let seqCounter = 0

// Minimal Message factory: only the fields round-window reads (type) plus
// the required protocol columns, mirroring MessageStream.test.tsx's msg().
function msg(type: string): Message {
  seqCounter += 1
  return {
    id: `m-${seqCounter}`,
    task_id: 't-round-window',
    seq: seqCounter,
    type,
    tool: null,
    call_id: null,
    content: `${type} #${seqCounter}`,
    input: undefined,
    output: null,
    output_truncated: null,
    created_at: '2026-01-01T00:00:00Z',
  }
}

/** Build n rounds of [user, thinking] pairs. */
function roundsOf(n: number): Message[] {
  const messages: Message[] = []
  for (let i = 0; i < n; i++) {
    messages.push(msg('user'))
    messages.push(msg('thinking'))
  }
  return messages
}

describe('roundStarts', () => {
  it('a user row opens a round: [user, thinking×3, user, text] → [0, 4]', () => {
    const messages = [msg('user'), msg('thinking'), msg('thinking'), msg('thinking'), msg('user'), msg('text')]
    expect(roundStarts(messages)).toEqual([0, 4])
  })

  it('a leading non-user stretch is its own round: [thinking, user] → [0, 1]', () => {
    expect(roundStarts([msg('thinking'), msg('user')])).toEqual([0, 1])
  })

  it('empty input → empty output', () => {
    expect(roundStarts([])).toEqual([])
  })
})

describe('visibleRoundSlice', () => {
  it('empty input → empty output', () => {
    expect(visibleRoundSlice([], WINDOW_STEP_ROUNDS)).toEqual([])
  })

  it('1 round with capacity 50 → the whole array (boundary at index 0)', () => {
    const messages = roundsOf(1)
    expect(visibleRoundSlice(messages, WINDOW_STEP_ROUNDS)).toEqual(messages)
  })

  it('51 rounds with capacity 50 → round 1 dropped, slice starts at round 2 user', () => {
    const messages = roundsOf(51)
    const slice = visibleRoundSlice(messages, WINDOW_STEP_ROUNDS)
    // 51 rounds = 102 rows; round 1 is rows [0,1], round 2 starts at row 2.
    expect(slice).toHaveLength(100)
    expect(slice[0].type).toBe('user')
    expect(slice[0].id).toBe(messages[2].id)
  })

  it('capacity 0 → the defence keeps at least 1 round', () => {
    const messages = roundsOf(3)
    expect(visibleRoundSlice(messages, 0)).toHaveLength(2)
  })

  it('60 rounds with capacity 50 → first row of the slice is round 11 user', () => {
    const messages = roundsOf(60)
    const slice = visibleRoundSlice(messages, WINDOW_STEP_ROUNDS)
    // Rounds 1..10 are 20 rows; round 11 starts at row 20.
    expect(slice[0].id).toBe(messages[20].id)
    expect(slice[0].type).toBe('user')
  })
})
