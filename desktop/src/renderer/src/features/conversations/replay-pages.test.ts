// Pure merge semantics for the older-history pagination of ConversationView
// (11-30-fix-conversation-replay-truncation).

import { describe, expect, it } from 'vitest'
import type { ConversationTurnMessages, Message } from '../../../../shared/protocol'
import { mergeMessages, mergeTasks, olderCursor } from './replay-pages'

function msg(taskId: string, seq: number): Message {
  return { id: `${taskId}-${seq}`, task_id: taskId, seq, type: 'text', content: `${taskId}#${seq}`, created_at: '2026-11-30T01:00:00Z' }
}

function turn(taskId: string, seqs: number[], status = 'completed'): ConversationTurnMessages {
  return { task_id: taskId, status, cwd: '/repo', messages: seqs.map((s) => msg(taskId, s)) }
}

describe('mergeMessages', () => {
  it('sorts by seq and dedups by seq with the existing copy winning', () => {
    const existing = [msg('t1', 2), msg('t1', 1)]
    const incoming = [msg('t1', 1), msg('t1', 3)]
    expect(mergeMessages(existing, incoming)).toEqual([msg('t1', 1), msg('t1', 2), msg('t1', 3)])
  })
})

describe('mergeTasks', () => {
  it('prepends fresh older turns and keeps existing order', () => {
    const existing = [turn('t2', [1, 2])]
    const older = [turn('t0', [1]), turn('t1', [3])]
    expect(mergeTasks(existing, older, null)).toEqual([turn('t0', [1]), turn('t1', [3]), turn('t2', [1, 2])])
  })

  it('merges a boundary turn in place: seq dedup and top-up, status refresh', () => {
    const existing = [turn('t1', [2, 3])]
    const older = [turn('t0', [1]), turn('t1', [1])]
    const merged = mergeTasks(existing, older, null)
    expect(merged).toEqual([turn('t0', [1]), turn('t1', [1, 2, 3])])
  })

  it('drops replay rows of the live turn but keeps stored ones', () => {
    const existing = [turn('t1', [1])]
    const older = [turn('live', [1, 2])]
    expect(mergeTasks(existing, older, 'live')).toEqual([turn('t1', [1])])
    expect(mergeTasks([], older, 'live')).toEqual([])
  })

  it('a double click (same page twice) does not duplicate', () => {
    const existing = [turn('t2', [1])]
    const older = [turn('t1', [1])]
    const once = mergeTasks(existing, older, null)
    expect(mergeTasks(once, older, null)).toEqual([turn('t1', [1]), turn('t2', [1])])
  })
})

describe('olderCursor', () => {
  it('names the oldest task and its smallest seq', () => {
    expect(olderCursor([turn('t9', [3, 4]), turn('t10', [1])])).toBe('t9:3')
  })
  it('is null for an empty or message-less list', () => {
    expect(olderCursor([])).toBeNull()
    expect(olderCursor([turn('t1', [])])).toBeNull()
  })
})
