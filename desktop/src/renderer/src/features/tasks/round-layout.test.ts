// layoutRounds unit tests: user splitting, same-kind merging, tool
// hard-separation (text before → activity, text after → result), pure-text
// rounds, error extraction, status handling, prompt-only fallback, order-free
// tool pairing and range tracking (design §7 table). Pure functions — no
// rendering.

import { beforeEach, describe, expect, it } from 'vitest'
import { layoutRounds, promptOnlySegment } from './round-layout'
import type { RoundSegment } from './round-layout'
import type { Message } from '../../../../shared/protocol'

let seqCounter = 0

beforeEach(() => {
  seqCounter = 0
})

function msg(partial: Partial<Message> & { type: string }): Message {
  seqCounter += 1
  return {
    id: `m-${seqCounter}`,
    task_id: 't-round',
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

function acts(round: RoundSegment): string[] {
  return round.activities.map((a) => a.kind)
}

describe('layoutRounds', () => {
  it('splits rounds at user messages', () => {
    const rounds = layoutRounds([
      msg({ type: 'user', content: '第一问' }),
      msg({ type: 'text', content: '答一' }),
      msg({ type: 'user', content: '第二问' }),
      msg({ type: 'text', content: '答二' }),
    ])
    expect(rounds).toHaveLength(2)
    expect(rounds[0].user?.content).toBe('第一问')
    expect(rounds[1].user?.content).toBe('第二问')
    expect(rounds[0].result).toBe('答一')
    expect(rounds[1].result).toBe('答二')
  })

  it('renders a leading round without a user message as user: null (E4)', () => {
    const rounds = layoutRounds([msg({ type: 'text', content: '历史遗留' })])
    expect(rounds).toHaveLength(1)
    expect(rounds[0].user).toBeNull()
    expect(rounds[0].result).toBe('历史遗留')
  })

  it('merges consecutive thinking chunks into one activity', () => {
    const rounds = layoutRounds([msg({ type: 'thinking', content: '想A' }), msg({ type: 'thinking', content: '想B' })])
    expect(rounds).toHaveLength(1)
    expect(acts(rounds[0])).toEqual(['thinking'])
    if (rounds[0].activities[0].kind === 'thinking') {
      expect(rounds[0].activities[0].content).toBe('想A想B')
    }
  })

  it('puts all text of a toolless round in the result, activities empty', () => {
    const rounds = layoutRounds([
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'text', content: 'aa' }),
      msg({ type: 'text', content: 'bb' }),
    ])
    expect(rounds).toHaveLength(1)
    expect(rounds[0].activities).toHaveLength(0)
    expect(rounds[0].result).toBe('aabb')
  })

  it('keeps thinking and text as separate activities (per-kind icons, no cross-merge)', () => {
    // Text after the last (here: only) tool is the result; the alternating
    // thinking/text BEFORE the tool stay two independent activities — text
    // breaks a thinking merge and vice versa, they never merge into one.
    const rounds = layoutRounds([
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: 't1' }),
      msg({ type: 'text', content: 'a' }),
      msg({ type: 'thinking', content: 't2' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'text', content: 'b' }),
    ])
    expect(acts(rounds[0])).toEqual(['thinking', 'text', 'thinking', 'tool'])
    expect(rounds[0].result).toBe('b')
  })

  it('hard-separates at a tool: text before → activity, text after → result', () => {
    const rounds = layoutRounds([
      msg({ type: 'text', content: '我先看看' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'data' }),
      msg({ type: 'text', content: '找到了' }),
      msg({ type: 'text', content: '，确认' }),
    ])
    expect(acts(rounds[0])).toEqual(['text', 'tool'])
    if (rounds[0].activities[0].kind === 'text') {
      expect(rounds[0].activities[0].content).toBe('我先看看')
    }
    if (rounds[0].activities[1].kind === 'tool') {
      expect(rounds[0].activities[1].use?.call_id).toBe('c1')
      expect(rounds[0].activities[1].result?.output).toBe('data')
      expect(rounds[0].activities[1].summary).toContain('read')
    }
    expect(rounds[0].result).toBe('找到了，确认')
  })

  it('concatenates all text after the LAST tool into one result', () => {
    const rounds = layoutRounds([
      msg({ type: 'text', content: '开场' }),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'c1', input: { command: 'ls' } }),
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c1', output: 'a b' }),
      msg({ type: 'text', content: '中间' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c2', input: { path: '/x' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c2', output: 'x' }),
      msg({ type: 'text', content: '最终' }),
      msg({ type: 'text', content: '结论' }),
    ])
    expect(acts(rounds[0])).toEqual(['text', 'tool', 'text', 'tool'])
    expect(rounds[0].result).toBe('最终结论')
  })

  it('extracts errors in order and keeps them out of the result and activities', () => {
    // No tool → the text is the reply; errors are pulled out of the flow.
    const rounds = layoutRounds([
      msg({ type: 'error', content: '第一次失败' }),
      msg({ type: 'text', content: '重试中' }),
      msg({ type: 'error', content: '第二次失败' }),
    ])
    expect(rounds[0].activities).toHaveLength(0)
    expect(rounds[0].result).toBe('重试中')
    expect(rounds[0].errors.map((e) => e.content)).toEqual(['第一次失败', '第二次失败'])
  })

  it('does not let an error interrupt a text merge', () => {
    const rounds = layoutRounds([
      msg({ type: 'text', content: '前半' }),
      msg({ type: 'error', content: '流级错误' }),
      msg({ type: 'text', content: '后半' }),
    ])
    // No tool → both halves belong to the result, still concatenated.
    expect(rounds[0].result).toBe('前半后半')
    expect(rounds[0].errors).toHaveLength(1)
  })

  it('drops a status row next to a reply (status is an empty-round fallback)', () => {
    // 11-30 treated status as an ordinary activity; 12-02 made it a fallback
    // for an empty round. The reply text is this tool-less round's result, so
    // the status row — the round's only activity — is dropped.
    const rounds = layoutRounds([msg({ type: 'status', content: '已开始执行' }), msg({ type: 'text', content: 'ok' })])
    expect(acts(rounds[0])).toEqual([])
    expect(rounds[0].result).toBe('ok')
  })

  it('returns empty for empty input', () => {
    expect(layoutRounds([])).toEqual([])
  })

  it('pairs a result arriving before its use into one tool activity', () => {
    const rounds = layoutRounds([
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c9', output: 'out' }),
      msg({ type: 'tool_use', tool: 'bash', call_id: 'c9', input: { command: 'ls' } }),
    ])
    expect(acts(rounds[0])).toEqual(['tool'])
    if (rounds[0].activities[0].kind === 'tool') {
      expect(rounds[0].activities[0].use?.input).toEqual({ command: 'ls' })
      expect(rounds[0].activities[0].result?.output).toBe('out')
    }
  })

  it('tracks the seq/time range of activities and the result', () => {
    const messages = [
      msg({ type: 'user', content: 'q', created_at: '2026-01-01T00:00:01Z' }),
      msg({ type: 'thinking', content: 't', created_at: '2026-01-01T00:00:02Z' }),
      msg({ type: 'thinking', content: 't2', created_at: '2026-01-01T00:00:03Z' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: {}, created_at: '2026-01-01T00:00:04Z' }),
      msg({ type: 'text', content: 'a', created_at: '2026-01-01T00:00:05Z' }),
      msg({ type: 'text', content: 'b', created_at: '2026-01-01T00:00:06Z' }),
    ]
    const rounds = layoutRounds(messages)
    const round = rounds[0]
    expect(round.user?.range.firstSeq).toBe(1)
    expect(round.user?.range.firstAt).toBe('2026-01-01T00:00:01Z')
    if (round.activities[0].kind === 'thinking') {
      expect(round.activities[0].range.firstSeq).toBe(2)
      expect(round.activities[0].range.lastSeq).toBe(3)
      expect(round.activities[0].range.lastAt).toBe('2026-01-01T00:00:03Z')
    }
    expect(round.resultRange?.firstSeq).toBe(5)
    expect(round.resultRange?.lastSeq).toBe(6)
    expect(round.resultRange?.lastAt).toBe('2026-01-01T00:00:06Z')
  })
})

// Status rows are a fallback for an empty round, not a peer of thinking /
// tool / text (12-02-drop-running-status-row): kept only while the round has
// no other activity AND no result, dropped otherwise.
describe('layoutRounds status fallback', () => {
  it('drops a legacy "running" status row once the round has real content', () => {
    // The screenshot's shape: a tool-less reply whose only activity is the
    // legacy row. The text is the round's result (D4), so the drop must be
    // keyed on result too, not only on activities.
    const rounds = layoutRounds([msg({ type: 'user', content: 'q' }), msg({ type: 'status', content: 'running' }), msg({ type: 'text', content: 'hi' })])
    expect(acts(rounds[0])).toEqual([])
    expect(rounds[0].result).toBe('hi')
  })

  it('drops a status row interleaved with real work', () => {
    const rounds = layoutRounds([
      msg({ type: 'user', content: 'q' }),
      msg({ type: 'thinking', content: 't' }),
      msg({ type: 'status', content: 's' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
    ])
    expect(acts(rounds[0])).toEqual(['thinking', 'tool'])
  })

  it('keeps every status row of an empty round', () => {
    const rounds = layoutRounds([msg({ type: 'status', content: 'a' }), msg({ type: 'status', content: 'b' })])
    expect(acts(rounds[0])).toEqual(['status', 'status'])
    expect(rounds[0].result).toBe('')
  })
})

describe('promptOnlySegment', () => {
  it('synthesizes one user-only round for the queued-turn fallback', () => {
    const rounds = promptOnlySegment('第三题')
    expect(rounds).toHaveLength(1)
    expect(rounds[0].user?.content).toBe('第三题')
    expect(rounds[0].activities).toHaveLength(0)
    expect(rounds[0].result).toBe('')
    expect(rounds[0].errors).toHaveLength(0)
  })
})
