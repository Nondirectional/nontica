// Pure helpers for the agent / task "模型" selector (11-29-agent-model-selector).
// Options come from the runtime's pi model list (Runtime.models, reported by
// the daemon); this module owns the runtime → option-list mapping, the
// provider/id selector format and the sentinel that stands for "留空" — the
// @non/ui Select ignores '' on both commit paths, so an empty string can never
// be picked as a "clear" option.

import type { Runtime, RuntimeModel } from '../../../../shared/protocol'

/** Select value meaning "留空 / 继承 runtime 默认"; form state keeps '' (the wire value). */
export const INHERIT_MODEL = '__inherit__'

export interface ModelOption {
  /** The pi --model selector: `provider/id`. */
  value: string
  /** Plain string: the searchable Select filters on SelectItem children text. */
  label: string
  disabled?: boolean
}

/** Display name of a runtime: device name, else the first 8 id chars. */
export function runtimeLabel(runtime: Runtime): string {
  return runtime.device_name ?? runtime.id.slice(0, 8)
}

/** The pi --model selector for a model. */
export function modelSelector(m: RuntimeModel): string {
  return `${m.provider}/${m.id}`
}

/** 400000 → "400K", 1048576 → "1.0M", 999 → "999". */
export function formatContextWindow(n: number): string {
  if (n < 1000) return `${n}`
  if (n < 1_000_000) return `${Math.round(n / 1000)}K`
  return `${(n / 1_000_000).toFixed(1)}M`
}

/** Option label: `id · name · context` (+ ` · source` when the model may come
 * from several runtimes). The name part is dropped when it merely repeats the id. */
export function modelLabel(m: RuntimeModel, source?: string): string {
  const parts = [m.id]
  if (m.name !== '' && m.name.toLowerCase() !== m.id.toLowerCase()) parts.push(m.name)
  parts.push(formatContextWindow(m.context_window))
  if (source !== undefined && source !== '') parts.push(source)
  return parts.join(' · ')
}

function compareByValue(a: ModelOption, b: ModelOption): number {
  return a.value.localeCompare(b.value)
}

/**
 * Options for a model Select.
 * - `runtimeId` set → that runtime's models only (even when it is offline), no source suffix.
 * - `runtimeId` '' → union of every online runtime, deduped by selector (first wins);
 *   when more than one online runtime exists each label carries the runtime name.
 */
export function modelOptions(runtimes: Runtime[], runtimeId: string): ModelOption[] {
  if (runtimeId !== '') {
    const rt = runtimes.find((r) => r.id === runtimeId)
    return (rt?.models ?? []).map((m) => ({ value: modelSelector(m), label: modelLabel(m) })).sort(compareByValue)
  }
  const online = runtimes.filter((r) => r.status === 'online')
  const withSource = online.length > 1
  const seen = new Set<string>()
  const out: ModelOption[] = []
  for (const rt of online) {
    for (const m of rt.models ?? []) {
      const value = modelSelector(m)
      if (seen.has(value)) continue
      seen.add(value)
      out.push({ value, label: modelLabel(m, withSource ? runtimeLabel(rt) : undefined) })
    }
  }
  return out.sort(compareByValue)
}

/**
 * Whether `model` (a `provider/id` selector) may be kept for this runtime
 * binding: '' always may; a bound runtime must list it; otherwise any online
 * runtime must.
 */
export function modelBelongsTo(model: string, runtimes: Runtime[], runtimeId: string): boolean {
  if (model === '') return true
  if (runtimeId !== '') {
    const rt = runtimes.find((r) => r.id === runtimeId)
    return (rt?.models ?? []).some((m) => modelSelector(m) === model)
  }
  return runtimes.some(
    (rt) => rt.status === 'online' && (rt.models ?? []).some((m) => modelSelector(m) === model),
  )
}

/** Select value → wire value (the sentinel means "留空"). */
export function toModelValue(v: string): string {
  return v === INHERIT_MODEL ? '' : v
}

/** Wire value → Select value ('' maps to the sentinel). */
export function fromModelValue(model: string): string {
  return model === '' ? INHERIT_MODEL : model
}
