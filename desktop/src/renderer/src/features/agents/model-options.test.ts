// model-options: runtime → Select option mapping (per-runtime filter, online
// union with dedupe + source suffix), membership rule, sentinel mapping and
// label formatting.

import { describe, expect, it } from 'vitest'
import type { Runtime, RuntimeModel } from '../../../../shared/protocol'
import {
  INHERIT_MODEL,
  formatContextWindow,
  fromModelValue,
  modelBelongsTo,
  modelLabel,
  modelOptions,
  modelSelector,
  runtimeLabel,
  toModelValue,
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

function runtime(id: string, status: string, models: RuntimeModel[], deviceName?: string): Runtime {
  return {
    id,
    daemon_id: `d-${id}`,
    provider: 'pi',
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
  it('formats the pi selector as provider/id', () => {
    expect(modelSelector(gpt5)).toBe('openai/gpt-5')
  })

  it('prefers the device name and falls back to 8 id chars', () => {
    expect(runtimeLabel(mac)).toBe('macbook')
    expect(runtimeLabel(runtime('abcdefgh-1234', 'online', []))).toBe('abcdefgh')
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
    expect(multi.find((o) => o.value === 'openai/gpt-5')?.label).toBe('gpt-5 · 400K · macbook')
    expect(multi.find((o) => o.value === 'google/gemini-3')?.label).toBe('gemini-3 · Gemini 3 · 400K · box')

    const single = modelOptions([mac, off], '')
    expect(single.every((o) => !o.label.includes(' · macbook'))).toBe(true)
    expect(single.find((o) => o.value === 'openai/gpt-5')?.label).toBe('gpt-5 · 400K')
  })

  it('unbound with no online runtime → []', () => {
    expect(modelOptions([off], '')).toEqual([])
    expect(modelOptions([], '')).toEqual([])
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
})
