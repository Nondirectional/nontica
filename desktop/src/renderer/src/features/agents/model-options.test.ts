// model-options: runtime → Select option mapping (per-runtime filter, online
// union with dedupe + source suffix), membership rule, sentinel mapping and
// label formatting.

import { describe, expect, it } from 'vitest'
import type { Runtime, RuntimeModel } from '../../../../shared/protocol'
import {
  AGENT_THINKING_LEVELS,
  INHERIT_THINKING,
  INHERIT_MODEL,
  NO_RUNTIME,
  formatContextWindow,
  fromModelValue,
  fromRuntimeValue,
  fromThinkingValue,
  modelBelongsTo,
  modelLabel,
  modelOptions,
  modelSelector,
  modelThinkingLevels,
  runtimeOptions,
  runtimeLabel,
  thinkingBelongsTo,
  thinkingLevelOptions,
  toModelValue,
  toRuntimeValue,
  toThinkingValue,
} from './model-options'

function model(id: string, provider: string, over: Partial<RuntimeModel> = {}): RuntimeModel {
  return {
    id,
    name: `${provider}/${id}`,
    provider,
    api: 'openai-responses',
    reasoning: true,
    context_window: 400000,
    max_tokens: 128000,
    ...over,
  }
}

function runtime(
  id: string,
  status: string,
  models: RuntimeModel[],
  deviceName?: string,
  provider = 'pi',
): Runtime {
  return {
    id,
    daemon_id: `d-${id}`,
    provider,
    device_name: deviceName,
    status,
    max_concurrent_tasks: 2,
    created_at: '2026-11-29T00:00:00Z',
    models,
  }
}

const gpt5 = model('gpt-5', 'openai', { name: 'GPT-5' })
const claude = model('claude-sonnet-4-5', 'anthropic', { name: 'Claude Sonnet 4.5', context_window: 200000 })
const mac = runtime('rt-mac-0000', 'online', [gpt5, claude], 'macbook')
const box = runtime('rt-box-0000', 'online', [gpt5, model('gemini-3', 'google', { name: 'Gemini 3' })], 'box')
const off = runtime('rt-off-0000', 'offline', [model('offline-only', 'x', { name: 'Offline Only' })], 'offline-box')

describe('modelSelector / runtimeLabel', () => {
  it('formats Pi selectors as vendor/id and Codex selectors as bare ids', () => {
    expect(modelSelector(gpt5)).toBe('openai/gpt-5')
    expect(modelSelector(gpt5, 'pi')).toBe('openai/gpt-5')
    expect(modelSelector(gpt5, 'codex')).toBe('gpt-5')
  })

  it('distinguishes both device and engine, falling back to 8 id chars', () => {
    expect(runtimeLabel(mac)).toBe('macbook · Pi')
    expect(runtimeLabel(runtime('abcdefgh-1234', 'online', [], undefined, 'codex'))).toBe(
      'abcdefgh · Codex',
    )
    expect(runtimeLabel(runtime('codex-1', 'online', [], 'macbook', 'codex'))).toBe(
      'macbook · Codex',
    )
  })
})

describe('formatContextWindow', () => {
  it('renders K / M / raw', () => {
    expect(formatContextWindow(400000)).toBe('400K')
    expect(formatContextWindow(1048576)).toBe('1.0M')
    expect(formatContextWindow(2097152)).toBe('2.1M')
    expect(formatContextWindow(999)).toBe('999')
    expect(formatContextWindow(0)).toBe('0')
    expect(formatContextWindow(1500)).toBe('2K')
  })
})

describe('modelLabel', () => {
  it('joins id, name and context window', () => {
    expect(modelLabel(claude)).toBe('claude-sonnet-4-5 · Claude Sonnet 4.5 · 200K')
  })

  it('omits the name when it equals the id (case-insensitive) or is blank', () => {
    expect(modelLabel(model('gpt-5', 'openai', { name: 'GPT-5' }))).toBe('gpt-5 · 400K')
    expect(modelLabel(model('gpt-5', 'openai', { name: '' }))).toBe('gpt-5 · 400K')
  })

  it('appends the source runtime when given', () => {
    expect(modelLabel(claude, 'macbook')).toBe('claude-sonnet-4-5 · Claude Sonnet 4.5 · 200K · macbook')
    expect(modelLabel(claude, '')).toBe('claude-sonnet-4-5 · Claude Sonnet 4.5 · 200K')
    expect(modelLabel(claude)).toBe('claude-sonnet-4-5 · Claude Sonnet 4.5 · 200K')
  })
})

describe('modelOptions', () => {
  it('returns only the bound runtime models, sorted by selector, even when offline, without source', () => {
    expect(modelOptions([mac, box], 'rt-mac-0000')).toEqual([
      { value: 'anthropic/claude-sonnet-4-5', label: 'claude-sonnet-4-5 · Claude Sonnet 4.5 · 200K' },
      // name "GPT-5" only differs from the id by case → dropped
      { value: 'openai/gpt-5', label: 'gpt-5 · 400K' },
    ])
    expect(modelOptions([mac, off], 'rt-off-0000')).toEqual([
      { value: 'x/offline-only', label: 'offline-only · Offline Only · 400K' },
    ])
  })

  it('returns [] for an unknown runtime id or a runtime without models', () => {
    expect(modelOptions([mac], 'nope')).toEqual([])
    expect(modelOptions([runtime('rt-1', 'online', [])], 'rt-1')).toEqual([])
    expect(modelOptions([{ ...mac, models: undefined }], 'rt-mac-0000')).toEqual([])
  })

  it('unbound: union of online runtimes only, deduped by selector (first wins), sorted', () => {
    expect(modelOptions([mac, box, off], '').map((o) => o.value)).toEqual([
      'anthropic/claude-sonnet-4-5',
      'google/gemini-3',
      'openai/gpt-5',
    ])
  })

  it('unbound: labels carry the runtime name only when more than one runtime is online', () => {
    const multi = modelOptions([mac, box], '')
    expect(multi.find((o) => o.value === 'openai/gpt-5')?.label).toBe('gpt-5 · 400K · macbook · Pi')
    expect(multi.find((o) => o.value === 'google/gemini-3')?.label).toBe(
      'gemini-3 · Gemini 3 · 400K · box · Pi',
    )

    const single = modelOptions([mac, off], '')
    expect(single.every((o) => !o.label.includes(' · macbook · Pi'))).toBe(true)
    expect(single.find((o) => o.value === 'openai/gpt-5')?.label).toBe('gpt-5 · 400K')
  })

  it('unbound with no online runtime → []', () => {
    expect(modelOptions([off], '')).toEqual([])
    expect(modelOptions([], '')).toEqual([])
  })

  it('isolates engines even when two models have the same id or vendor', () => {
    const pi = runtime('rt-pi', 'online', [model('shared', 'openai', { name: 'shared' })], 'mac', 'pi')
    const codex = runtime(
      'rt-codex',
      'online',
      [model('shared', 'openai', { name: 'shared' })],
      'mac',
      'codex',
    )

    expect(modelOptions([pi, codex], 'rt-codex', 'codex')).toEqual([
      { value: 'shared', label: 'shared · 400K' },
    ])
    expect(modelOptions([pi, codex], 'rt-pi', 'codex')).toEqual([])
    expect(modelOptions([pi, codex], '', 'codex').map((o) => o.value)).toEqual(['shared'])
    expect(modelOptions([pi, codex], '', 'pi').map((o) => o.value)).toEqual(['openai/shared'])
  })
})

describe('modelBelongsTo', () => {
  const runtimes = [mac, box, off]

  it("'' always belongs", () => {
    expect(modelBelongsTo('', runtimes, '')).toBe(true)
    expect(modelBelongsTo('', runtimes, 'rt-mac-0000'))
    expect(modelBelongsTo('', runtimes, 'missing')).toBe(true)
  })

  it('bound runtime: the runtime must list it, regardless of status', () => {
    expect(modelBelongsTo('openai/gpt-5', runtimes, 'rt-mac-0000')).toBe(true)
    expect(modelBelongsTo('google/gemini-3', runtimes, 'rt-mac-0000')).toBe(false)
    expect(modelBelongsTo('x/offline-only', runtimes, 'rt-off-0000')).toBe(true)
    expect(modelBelongsTo('openai/gpt-5', runtimes, 'missing')).toBe(false)
  })

  it('unbound: any online runtime must list it', () => {
    expect(modelBelongsTo('google/gemini-3', runtimes, '')).toBe(true)
    expect(modelBelongsTo('anthropic/claude-sonnet-4-5', runtimes, '')).toBe(true)
    expect(modelBelongsTo('x/offline-only', runtimes, '')).toBe(false)
    expect(modelBelongsTo('nope/model', runtimes, '')).toBe(false)
  })

  it('uses the execution engine selector and never borrows another engine runtime', () => {
    const pi = runtime('rt-pi', 'online', [model('shared', 'openai')], 'mac', 'pi')
    const codex = runtime('rt-codex', 'online', [model('shared', 'openai')], 'mac', 'codex')
    const all = [pi, codex]

    expect(modelBelongsTo('shared', all, 'rt-codex', 'codex')).toBe(true)
    expect(modelBelongsTo('openai/shared', all, 'rt-codex', 'codex')).toBe(false)
    expect(modelBelongsTo('shared', all, 'rt-codex', 'pi')).toBe(false)
    expect(modelBelongsTo('openai/shared', all, '', 'pi')).toBe(true)
  })
})

describe('sentinel mapping', () => {
  it('INHERIT_MODEL is a non-empty sentinel', () => {
    expect(INHERIT_MODEL).not.toBe('')
    expect(INHERIT_MODEL).toBe('__inherit__')
  })

  it('toModelValue / fromModelValue are inverse for the sentinel and selectors', () => {
    expect(toModelValue(INHERIT_MODEL)).toBe('')
    expect(toModelValue('openai/gpt-5')).toBe('openai/gpt-5')
    expect(fromModelValue('')).toBe(INHERIT_MODEL)
    expect(fromModelValue('openai/gpt-5')).toBe('openai/gpt-5')
    // Round trips: wire '' ↔ sentinel, and a selector passes through both ways.
    expect(toModelValue(fromModelValue(''))).toBe('')
    expect(toModelValue(fromModelValue('openai/gpt-5'))).toBe('openai/gpt-5')
    expect(fromModelValue(toModelValue('openai/gpt-5'))).toBe('openai/gpt-5')
  })

  it('maps runtime and thinking blanks through non-empty sentinels', () => {
    expect(NO_RUNTIME).not.toBe('')
    expect(INHERIT_THINKING).not.toBe('')
    expect(fromRuntimeValue('')).toBe(NO_RUNTIME)
    expect(toRuntimeValue(NO_RUNTIME)).toBe('')
    expect(toRuntimeValue('rt-1')).toBe('rt-1')
    expect(fromThinkingValue('')).toBe(INHERIT_THINKING)
    expect(toThinkingValue(INHERIT_THINKING)).toBe('')
    expect(toThinkingValue('high')).toBe('high')
  })
})

describe('runtimeOptions', () => {
  it('lists all machines of the selected engine, including offline ones', () => {
    const pi = runtime('rt-pi', 'online', [], 'mac', 'pi')
    const codex = runtime('rt-codex', 'offline', [], 'mac', 'codex')
    expect(runtimeOptions([pi, codex], 'pi').map((rt) => rt.id)).toEqual(['rt-pi'])
    expect(runtimeOptions([pi, codex], 'codex').map((rt) => rt.id)).toEqual(['rt-codex'])
    expect(runtimeOptions([pi, codex], '').map((rt) => rt.id)).toEqual(['rt-pi'])
  })
})

describe('thinking levels', () => {
  it('maps none to off, preserves explicit [] as blank-only, and treats missing as legacy', () => {
    expect(
      modelThinkingLevels(
        model('m', 'openai', { thinking_levels: ['none', 'low', 'high', 'off'] }),
      ),
    ).toEqual(['off', 'low', 'high'])
    expect(modelThinkingLevels(model('m', 'openai', { thinking_levels: [] }))).toEqual([])
    expect(modelThinkingLevels(model('m', 'openai'))).toEqual([...AGENT_THINKING_LEVELS])
  })

  it('follows the selected model, and lets a blank model use that runtime default', () => {
    const defaultModel = model('gpt-5', 'openai', {
      default: true,
      thinking_levels: ['none', 'medium'],
    })
    const other = model('o3', 'openai', { thinking_levels: ['high'] })
    const empty = model('plain', 'openai', { thinking_levels: [] })
    const rt = runtime('rt-codex', 'online', [defaultModel, other, empty], 'mac', 'codex')

    expect(thinkingLevelOptions([rt], 'rt-codex', 'codex')).toEqual(['off', 'medium'])
    expect(thinkingLevelOptions([rt], 'rt-codex', 'codex', 'o3')).toEqual(['high'])
    expect(thinkingLevelOptions([rt], 'rt-codex', 'codex', 'plain')).toEqual([])
    expect(thinkingBelongsTo('', [rt], 'rt-codex', 'codex', 'plain')).toBe(true)
    expect(thinkingBelongsTo('high', [rt], 'rt-codex', 'codex', 'plain')).toBe(false)
  })

  it('when unbound, resolves default ?? all per runtime before merging machines', () => {
    const first = runtime(
      'rt-a',
      'online',
      [
        model('default-a', 'openai', { default: true, thinking_levels: ['low'] }),
        model('unused-a', 'openai', { thinking_levels: ['xhigh'] }),
      ],
      'a',
      'codex',
    )
    const second = runtime(
      'rt-b',
      'online',
      [
        model('one-b', 'openai', { thinking_levels: ['none'] }),
        model('two-b', 'openai', { thinking_levels: ['medium'] }),
      ],
      'b',
      'codex',
    )

    expect(thinkingLevelOptions([first, second], '', 'codex')).toEqual(['off', 'low', 'medium'])
  })

  it('merges legacy missing metadata with explicit lists without losing old support', () => {
    const legacy = runtime(
      'rt-legacy',
      'online',
      [model('old', 'openai')],
      'old',
      'pi',
    )
    const modern = runtime(
      'rt-modern',
      'online',
      [model('new', 'openai', { thinking_levels: ['low'] })],
      'new',
      'pi',
    )
    expect(thinkingLevelOptions([legacy, modern], '', 'pi')).toEqual([
      ...AGENT_THINKING_LEVELS,
    ])
  })

  it('keeps Pi custom models compatible when their id is absent from the known list', () => {
    const rt = runtime(
      'rt-pi',
      'online',
      [model('listed', 'openai', { thinking_levels: ['low'] })],
      'mac',
      'pi',
    )
    expect(thinkingLevelOptions([rt], 'rt-pi', 'pi', 'openai/custom')).toEqual([
      ...AGENT_THINKING_LEVELS,
    ])
  })

  it('does not borrow another model or Pi legacy levels for an unknown Codex model', () => {
    const rt = runtime(
      'rt-codex',
      'online',
      [model('listed', 'openai', { thinking_levels: ['low'] })],
      'mac',
      'codex',
    )
    expect(thinkingLevelOptions([rt], 'rt-codex', 'codex', 'missing')).toEqual([])
  })

  it('filters thinking metadata by execution engine even with the same model id', () => {
    const pi = runtime(
      'rt-pi',
      'online',
      [model('same', 'openai', { thinking_levels: ['low'] })],
      'mac',
      'pi',
    )
    const codex = runtime(
      'rt-codex',
      'online',
      [model('same', 'openai', { thinking_levels: ['high'] })],
      'mac',
      'codex',
    )
    expect(thinkingLevelOptions([pi, codex], '', 'pi')).toEqual(['low'])
    expect(thinkingLevelOptions([pi, codex], '', 'codex')).toEqual(['high'])
  })
})
