// groupTurns unit tests: chunk merging, separators, user turns, system lines,
// range tracking and order-free tool pairing (design §4.3). Pure functions —
// no rendering.

import { describe, expect, it } from 'vitest'
import { groupTurns } from './transcript'
import type { Message } from '../../../../shared/protocol'

let seqCounter = 0

function msg(partial: Partial<Message> & { type: string }): Message {
  seqCounter += 1
  return {
    id: `m-${seqCounter}`,
    task_id: 't-transcript',
    seq: seqCounter,
    type: partial.type,
    tool: partial.tool ?? null,
    call_id: partial.call_id ?? null,
    content: partial.content ?? null,
    input: partial.input,
    output: partial.output ?? null,
    output_truncated: partial.output_truncated ?? null,
    created_at: partial.created_at ?? '2026-01-01T00:00:00Z',
  }
}

function kinds(turns: ReturnType<typeof groupTurns>): string[] {
  return turns.map((t) => t.kind)
}

describe('groupTurns', () => {
  it('merges consecutive text chunks into one assistant turn', () => {
    const turns = groupTurns([
      msg({ type: 'text', content: 'aa' }),
      msg({ type: 'text', content: 'bb' }),
      msg({ type: 'text', content: 'cc' }),
    ])
    expect(turns).toHaveLength(1)
    expect(turns[0].kind).toBe('assistant')
    if (turns[0].kind !== 'assistant') return
    expect(turns[0].content).toBe('aabbcc')
    expect(turns[0].reasoning).toBe('')
  })

  it('merges interleaved thinking + text into one assistant turn', () => {
    const turns = groupTurns([
      msg({ type: 'thinking', content: 't1' }),
      msg({ type: 'text', content: 'a' }),
      msg({ type: 'thinking', content: 't2' }),
      msg({ type: 'text', content: 'b' }),
    ])
    expect(turns).toHaveLength(1)
    if (turns[0].kind !== 'assistant') return
    expect(turns[0].reasoning).toBe('t1t2')
    expect(turns[0].content).toBe('ab')
  })

  it('splits assistant text around a tool call', () => {
    const turns = groupTurns([
      msg({ type: 'text', content: '我先看看' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'data' }),
      msg({ type: 'text', content: '找到了' }),
    ])
    expect(kinds(turns)).toEqual(['assistant', 'tool', 'assistant'])
    if (turns[0].kind !== 'assistant' || turns[2].kind !== 'assistant') return
    expect(turns[0].content).toBe('我先看看')
    expect(turns[2].content).toBe('找到了')
    if (turns[1].kind !== 'tool') return
    expect(turns[1].item.use?.call_id).toBe('c1')
    expect(turns[1].item.result?.output).toBe('data')
  })

  it('a user message opens a new turn', () => {
    const turns = groupTurns([
      msg({ type: 'text', content: 'a' }),
      msg({ type: 'user', content: '继续' }),
      msg({ type: 'text', content: 'b' }),
    ])
    expect(kinds(turns)).toEqual(['assistant', 'user', 'assistant'])
    if (turns[1].kind !== 'user') return
    expect(turns[1].content).toBe('继续')
  })

  it('keeps a standalone tool_use as one tool turn', () => {
    const turns = groupTurns([msg({ type: 'tool_use', tool: 'read', call_id: 'c2', input: {} })])
    expect(kinds(turns)).toEqual(['tool'])
    if (turns[0].kind !== 'tool') return
    expect(turns[0].item.use?.tool).toBe('read')
    expect(turns[0].item.result).toBeNull()
  })

  it('keeps status / error lines in position as system turns', () => {
    const turns = groupTurns([
      msg({ type: 'status', content: 'running' }),
      msg({ type: 'text', content: 'a' }),
      msg({ type: 'error', content: 'boom' }),
    ])
    expect(kinds(turns)).toEqual(['system', 'assistant', 'system'])
    expect(turns[0].kind === 'system' && turns[0].level).toBe('status')
    expect(turns[2].kind === 'system' && turns[2].level).toBe('error')
  })

  it('degrades unknown types to a status system turn', () => {
    const turns = groupTurns([msg({ type: 'foo', content: '?' })])
    expect(kinds(turns)).toEqual(['system'])
    if (turns[0].kind !== 'system') return
    expect(turns[0].level).toBe('status')
    expect(turns[0].content).toBe('?')
  })

  it('returns empty for empty input', () => {
    expect(groupTurns([])).toEqual([])
  })

  it('emits an assistant turn that only has reasoning', () => {
    const turns = groupTurns([msg({ type: 'thinking', content: 't' })])
    expect(turns).toHaveLength(1)
    if (turns[0].kind !== 'assistant') return
    expect(turns[0].reasoning).toBe('t')
    expect(turns[0].content).toBe('')
  })

  it('tracks the seq / time range of each turn', () => {
    const messages = [
      msg({ type: 'text', content: 'a', created_at: '2026-01-01T00:00:01Z' }),
      msg({ type: 'text', content: 'b', created_at: '2026-01-01T00:00:02Z' }),
      msg({ type: 'text', content: 'c', created_at: '2026-01-01T00:00:03Z' }),
    ]
    const turns = groupTurns(messages)
    if (turns[0].kind !== 'assistant') return
    expect(turns[0].range.firstSeq).toBe(messages[0].seq)
    expect(turns[0].range.lastSeq).toBe(messages[2].seq)
    expect(turns[0].range.firstAt).toBe('2026-01-01T00:00:01Z')
    expect(turns[0].range.lastAt).toBe('2026-01-01T00:00:03Z')
  })

  it('pairs a result arriving before its use into one tool turn', () => {
    const result = msg({ type: 'tool_result', tool: 'bash', call_id: 'c9', output: 'out' })
    const use = msg({ type: 'tool_use', tool: 'bash', call_id: 'c9', input: { command: 'ls' } })
    const turns = groupTurns([result, use])
    expect(kinds(turns)).toEqual(['tool'])
    if (turns[0].kind !== 'tool') return
    expect(turns[0].item.use?.call_id).toBe('c9')
    expect(turns[0].item.result?.output).toBe('out')
  })
})
