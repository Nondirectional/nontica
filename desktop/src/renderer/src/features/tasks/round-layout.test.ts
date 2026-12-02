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

// 12-02-group-consecutive-tool-calls: a run of ≥2 CONSECUTIVE tool
// activities with the same tool name collapses into one tool_group; text /
// thinking / status separate runs, a single call stays a plain tool row.
describe('layoutRounds tool grouping', () => {
  function use(tool: string | null, callId: string, input: Record<string, string>): Message {
    return msg({ type: 'tool_use', tool, call_id: callId, input })
  }

  function groupsOf(round: RoundSegment): Array<{ tool: string | null; length: number }> {
    return round.activities
      .filter((a): a is Extract<typeof a, { kind: 'tool_group' }> => a.kind === 'tool_group')
      .map((g) => ({ tool: g.tool, length: g.tools.length }))
  }

  it('groups three consecutive same-tool calls into one tool_group (AC1)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'ls' }), use('bash', 'c2', { command: 'rg foo' }), use('bash', 'c3', { command: 'cat bar.ts' })])
    expect(acts(rounds[0])).toEqual(['tool_group'])
    expect(groupsOf(rounds[0])).toEqual([{ tool: 'bash', length: 3 }])
    const group = rounds[0].activities[0]
    if (group.kind === 'tool_group') {
      // id = first member's id (= its call_id, see the stable-key test below); members are the original tool activities.
      expect(group.id).toBe('c1')
      expect(group.tools.map((t) => t.kind)).toEqual(['tool', 'tool', 'tool'])
      expect(group.tools.map((t) => t.summary)).toEqual(['bash ls', 'bash rg foo', 'bash cat bar.ts'])
    }
  })

  it('does not merge across a different tool name (AC1)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' }), use('read', 'c2', { path: '/f' }), use('bash', 'c3', { command: 'b' })])
    expect(acts(rounds[0])).toEqual(['tool', 'tool', 'tool'])
  })

  it('does not merge across intermediate text (AC1)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' }), msg({ type: 'text', content: '中间说明' }), use('bash', 'c2', { command: 'b' })])
    expect(acts(rounds[0])).toEqual(['tool', 'text', 'tool'])
  })

  it('keeps a single call as a plain tool row — no ×1 (AC1, D2a)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' })])
    expect(acts(rounds[0])).toEqual(['tool'])
  })

  it('yields one group per run: [read a, read b, bash c, bash d] → read group + bash group (AC1)', () => {
    const rounds = layoutRounds([
      use('read', 'c1', { path: '/a' }),
      use('read', 'c2', { path: '/b' }),
      use('bash', 'c3', { command: 'c' }),
      use('bash', 'c4', { command: 'd' }),
    ])
    expect(acts(rounds[0])).toEqual(['tool_group', 'tool_group'])
    expect(groupsOf(rounds[0])).toEqual([
      { tool: 'read', length: 2 },
      { tool: 'bash', length: 2 },
    ])
  })

  it('a dropped status row does not split a run (AC2)', () => {
    // The round owns real work, so the status row is dropped; grouping runs
    // AFTER the drop, so the two bash calls are still consecutive.
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' }), msg({ type: 'status', content: 'running' }), use('bash', 'c2', { command: 'b' })])
    expect(acts(rounds[0])).toEqual(['tool_group'])
    expect(groupsOf(rounds[0])).toEqual([{ tool: 'bash', length: 2 }])
  })

  it('a kept status row (empty round) is a separator, not a group member', () => {
    // Only status rows → no real work → they are kept and stay plain rows.
    const rounds = layoutRounds([msg({ type: 'status', content: 'running' }), msg({ type: 'status', content: 'still running' })])
    expect(acts(rounds[0])).toEqual(['status', 'status'])
  })

  it('leaves the result anchor untouched: [bash a, bash b, text 回复] → group + result (AC3)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' }), use('bash', 'c2', { command: 'b' }), msg({ type: 'text', content: '回复' })])
    expect(acts(rounds[0])).toEqual(['tool_group'])
    expect(rounds[0].activities).toHaveLength(1)
    expect(rounds[0].result).toBe('回复')
    expect(rounds[0].resultRange?.firstSeq).toBe(3)
  })

  it('groups two calls whose tool name is missing (both null count as equal)', () => {
    const rounds = layoutRounds([use(null, 'c1', { command: 'a' }), use(null, 'c2', { command: 'b' })])
    expect(acts(rounds[0])).toEqual(['tool_group'])
    expect(groupsOf(rounds[0])).toEqual([{ tool: null, length: 2 }])
  })

  it('pairs a result-first tool call before grouping (order-free pairing still applies)', () => {
    const rounds = layoutRounds([
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c2', output: 'b-out' }),
      use('bash', 'c1', { command: 'a' }),
      use('bash', 'c2', { command: 'b' }),
    ])
    expect(acts(rounds[0])).toEqual(['tool_group'])
    const group = rounds[0].activities[0]
    if (group.kind === 'tool_group') {
      // Stream order of first appearance: c2 (result-first), then c1, then
      // c2's use fills the existing slot — two members, c2 keeps its result.
      expect(group.tools.map((t) => t.use?.call_id)).toEqual(['c2', 'c1'])
      expect(group.tools[0].result?.output).toBe('b-out')
    }
  })

  it('keys a tool row by call_id so a result-first arrival never flips its id (stable React key)', () => {
    // tool_result lands BEFORE tool_use: at this point the row's only id source is the result row.
    const before = layoutRounds([msg({ type: 'tool_result', tool: 'bash', call_id: 'c9', output: 'out' })])
    expect(acts(before[0])).toEqual(['tool'])
    expect(before[0].activities[0].id).toBe('c9')

    // The tool_use arrives (a NEW message id): the row id and therefore the
    // group's id must stay put, or the keyed <li> remounts and the user's
    // open/closed choice on the group is lost mid-stream.
    const after = layoutRounds([
      msg({ type: 'tool_result', tool: 'bash', call_id: 'c9', output: 'out' }),
      use('bash', 'c8', { command: 'first' }),
      use('bash', 'c9', { command: 'second' }),
    ])
    expect(after[0].activities[0].id).toBe('c9')
    expect(after[0].activities[0].kind).toBe('tool_group')

    // Rows without a call_id fall back to the message id, use first.
    const bareUse1 = msg({ type: 'tool_use', tool: 'bash', input: { command: 'x' } })
    const bareUse2 = msg({ type: 'tool_use', tool: 'bash', input: { command: 'y' } })
    const bare = layoutRounds([bareUse1, bareUse2])
    expect(bare[0].activities.map((a) => a.id)).toEqual([bareUse1.id])
    if (bare[0].activities[0].kind === 'tool_group') expect(bare[0].activities[0].tools.map((t) => t.id)).toEqual([bareUse1.id, bareUse2.id])
  })

  it('does not group across rounds (a user message opens a new round)', () => {
    const rounds = layoutRounds([use('bash', 'c1', { command: 'a' }), msg({ type: 'user', content: 'next' }), use('bash', 'c2', { command: 'b' })])
    expect(rounds).toHaveLength(2)
    expect(acts(rounds[0])).toEqual(['tool'])
    expect(acts(rounds[1])).toEqual(['tool'])
  })
})

// 12-02-streaming-status-flash: while the owning task is RUNNING, the
// TRAILING round also hides a status-only, result-less round — it is still
// streaming, so the legacy「running」row would flash「执行过程 · 共 1 条」
// until the first delta lands. Every other case keeps the fallback rule.
describe('layoutRounds running option', () => {
  it('drops a status-only trailing round of a running turn (AC1)', () => {
    const rounds = layoutRounds([msg({ type: 'user', content: 'q' }), msg({ type: 'status', content: 'running' })], { running: true })
    expect(rounds).toHaveLength(1)
    expect(rounds[0].user?.content).toBe('q')
    expect(rounds[0].activities).toEqual([])
    expect(rounds[0].result).toBe('')
  })

  it('keeps the same status-only round when the turn is not running (AC2)', () => {
    const rounds = layoutRounds([msg({ type: 'user', content: 'q' }), msg({ type: 'status', content: 'running' })])
    expect(rounds).toHaveLength(1)
    expect(acts(rounds[0])).toEqual(['status'])
    expect(rounds[0].result).toBe('')
  })

  it('keeps the drop once the first text lands: running + [user, status, text] → [] / result (AC3, pin)', () => {
    const rounds = layoutRounds(
      [msg({ type: 'user', content: 'q' }), msg({ type: 'status', content: 'running' }), msg({ type: 'text', content: 'hi' })],
      { running: true },
    )
    expect(acts(rounds[0])).toEqual([])
    expect(rounds[0].result).toBe('hi')
  })

  it('keeps real work: running + [user, status, tool_use] → [tool] (AC3, pin)', () => {
    const rounds = layoutRounds(
      [
        msg({ type: 'user', content: 'q' }),
        msg({ type: 'status', content: 'running' }),
        msg({ type: 'tool_use', tool: 'bash', call_id: 'c1', input: { command: 'ls' } }),
      ],
      { running: true },
    )
    expect(acts(rounds[0])).toEqual(['tool'])
  })

  it('leaves a NON-trailing status-only round untouched (AC4)', () => {
    // Only the last bucket qualifies: the first round is finished and its
    // status lines are all it has to show.
    const rounds = layoutRounds(
      [
        msg({ type: 'user', content: 'q' }),
        msg({ type: 'status', content: 'a' }),
        msg({ type: 'user', content: 'again' }),
        msg({ type: 'text', content: 'x' }),
      ],
      { running: true },
    )
    expect(rounds).toHaveLength(2)
    expect(acts(rounds[0])).toEqual(['status'])
    expect(rounds[0].result).toBe('')
    expect(rounds[1].result).toBe('x')
  })

  it('drops the status once the round has a result, running or not (hasRealWork, pin)', () => {
    const rows = [msg({ type: 'user', content: 'q' }), msg({ type: 'status', content: 'running' }), msg({ type: 'text', content: 'done' })]
    expect(acts(layoutRounds(rows, { running: true })[0])).toEqual([])
    expect(acts(layoutRounds(rows)[0])).toEqual([])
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
