import { describe, expect, it } from 'vitest'
import { pairToolCalls, toolCallSummary, truncate } from './pair-tool-calls'
import type { Message } from '../../../../shared/protocol'

let seqCounter = 0

function msg(partial: Partial<Message> & { type: string }): Message {
  seqCounter += 1
  return {
    id: `m${seqCounter}`,
    task_id: 't1',
    seq: seqCounter,
    type: partial.type,
    tool: partial.tool ?? null,
    call_id: partial.call_id ?? null,
    content: partial.content ?? null,
    input: partial.input,
    output: partial.output ?? null,
    output_truncated: partial.output_truncated ?? null,
    created_at: '2026-01-01T00:00:00Z',
  }
}

describe('pairToolCalls', () => {
  it('pairs a tool_use with its tool_result in order', () => {
    const items = pairToolCalls([
      msg({ type: 'text', content: 'hello' }),
      msg({ type: 'tool_use', tool: 'read', call_id: 'c1', input: { path: '/a' } }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'c1', output: 'data' }),
    ])
    // text + ONE merged tool pair = 2 items.
    expect(items).toHaveLength(2)
    expect(items[0].kind).toBe('text')
    expect(items[1].kind).toBe('tool')
    const pair = items[1]
    if (pair.kind !== 'tool') throw new Error('expected tool item')
    expect(pair.use?.call_id).toBe('c1')
    expect(pair.result?.call_id).toBe('c1')
  })

  it('pairs out-of-order arrival (result lands before its use)', () => {
    const result = msg({ type: 'tool_result', tool: 'bash', call_id: 'c9', output: 'out' })
    const use = msg({ type: 'tool_use', tool: 'bash', call_id: 'c9', input: { command: 'ls' } })
    const items = pairToolCalls([result, use])
    expect(items).toHaveLength(1)
    const pair = items[0]
    if (pair.kind !== 'tool') throw new Error('expected tool item')
    expect(pair.use).toBe(use)
    expect(pair.result).toBe(result)
  })

  it('keeps multiple pairs in first-appearance order', () => {
    const items = pairToolCalls([
      msg({ type: 'tool_use', tool: 'a', call_id: 'c1', input: {} }),
      msg({ type: 'tool_use', tool: 'b', call_id: 'c2', input: {} }),
      msg({ type: 'tool_result', tool: 'b', call_id: 'c2', output: 'rb' }),
      msg({ type: 'tool_result', tool: 'a', call_id: 'c1', output: 'ra' }),
    ])
    expect(items).toHaveLength(2)
    if (items[0].kind !== 'tool' || items[1].kind !== 'tool') throw new Error('expected tool items')
    expect(items[0].use?.tool).toBe('a')
    expect(items[1].use?.tool).toBe('b')
    expect(items[0].result?.output).toBe('ra')
    expect(items[1].result?.output).toBe('rb')
  })

  it('renders unpaired use / result standalone', () => {
    const items = pairToolCalls([
      msg({ type: 'tool_use', tool: 'solo', call_id: 'cx', input: {} }),
      msg({ type: 'tool_result', tool: 'lonely', call_id: 'cy', output: 'x' }),
    ])
    expect(items).toHaveLength(2)
    for (const item of items) {
      expect(item.kind).toBe('tool')
      if (item.kind !== 'tool') continue
      expect(item.use === null || item.result === null).toBe(true)
    }
  })

  it('keeps messages without a usable call_id standalone', () => {
    const items = pairToolCalls([
      msg({ type: 'tool_use', tool: 'anon', input: {} }),
      msg({ type: 'tool_result', tool: 'anon', output: 'y' }),
    ])
    expect(items).toHaveLength(2)
  })

  it('recognizes user messages instead of falling back to status', () => {
    const items = pairToolCalls([msg({ type: 'user', content: '帮我看看这个 bug' })])
    expect(items).toHaveLength(1)
    expect(items[0].kind).toBe('user')
    if (items[0].kind !== 'user') throw new Error('expected user item')
    expect(items[0].message.content).toBe('帮我看看这个 bug')
  })

  it('passes through text / thinking / status / error in stream order', () => {
    const items = pairToolCalls([
      msg({ type: 'thinking', content: 'hmm' }),
      msg({ type: 'status', content: 'started' }),
      msg({ type: 'error', content: 'boom' }),
    ])
    expect(items.map((i) => i.kind)).toEqual(['thinking', 'status', 'error'])
  })

  it('marks output_truncated on the result message (payload preserved)', () => {
    const items = pairToolCalls([
      msg({ type: 'tool_use', tool: 'read', call_id: 'ct', input: {} }),
      msg({ type: 'tool_result', tool: 'read', call_id: 'ct', output: 'partial', output_truncated: true }),
    ])
    const pair = items[0]
    if (pair.kind !== 'tool' || pair.result === null) throw new Error('expected paired tool item')
    expect(pair.result.output_truncated).toBe(true)
  })
})

describe('toolCallSummary', () => {
  it('uses the first matching string arg', () => {
    expect(toolCallSummary('read', { path: '/etc/hosts', mode: 'r' })).toBe('read /etc/hosts')
  })

  it('prefers command over other keys', () => {
    expect(toolCallSummary('bash', { command: 'ls -la /', cwd: '/tmp' })).toBe('bash ls -la /')
  })

  it('truncates long values to 60 chars + ellipsis', () => {
    const long = 'x'.repeat(100)
    expect(toolCallSummary('grep', { pattern: long })).toBe(`grep ${'x'.repeat(60)}…`)
  })

  it('falls back to the tool name when input has no string args', () => {
    expect(toolCallSummary('deploy', { count: 3 })).toBe('deploy')
  })

  it('handles missing tool / null input', () => {
    expect(toolCallSummary(null, null)).toBe('工具调用')
  })

  it('truncates arbitrary text', () => {
    expect(truncate('abcdef', 3)).toBe('abc…')
    expect(truncate('abc', 5)).toBe('abc')
  })
})
