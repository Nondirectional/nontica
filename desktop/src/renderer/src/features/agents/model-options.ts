// Pure helpers for the agent / task "模型" selector (11-29-agent-model-selector).
// Options come from same-engine Runtimes (Runtime.models); this module owns
// the runtime → option-list mapping, engine-specific model selectors, thinking
// level filtering and the sentinels that stand for "留空" — the @non/ui Select
// ignores '' on both commit paths, so an empty string can never be picked as a
// clear option.

import type { Runtime, RuntimeModel } from '../../../../shared/protocol'

/** Pre-routing clients and rows omit the engine; Pi is the legacy default. */
export const DEFAULT_PROVIDER = 'pi'

export const PROVIDER_OPTIONS = [
  { value: 'pi', label: 'Pi' },
  { value: 'codex', label: 'Codex' },
] as const

/** Pi's historical thinking levels. Missing RuntimeModel.thinking_levels keeps
 * this fallback for old daemons and custom Pi models. */
export const AGENT_THINKING_LEVELS = ['off', 'minimal', 'low', 'medium', 'high', 'xhigh'] as const

/** Select value meaning "留空 / 继承 runtime 默认"; form state keeps '' (the wire value). */
export const INHERIT_MODEL = '__inherit__'
/** Select value meaning "任意在线 runtime"; form state keeps ''. */
export const NO_RUNTIME = '__any_runtime__'
/** Select value meaning "留空 / 继承 runtime 默认"; form state keeps ''. */
export const INHERIT_THINKING = '__inherit_thinking__'

export interface ModelOption {
  /** Pi: `provider/id`; Codex: bare model id. */
  value: string
  /** Plain string: the searchable Select filters on SelectItem children text. */
  label: string
  disabled?: boolean
}

export function normalizeProvider(provider?: string | null): string {
  const value = provider?.trim() ?? ''
  return value === '' ? DEFAULT_PROVIDER : value
}

/** Human-readable engine name; unknown future values stay visible verbatim. */
export function providerLabel(provider?: string | null): string {
  const normalized = normalizeProvider(provider)
  if (normalized === 'pi') return 'Pi'
  if (normalized === 'codex') return 'Codex'
  return normalized
}

/** Runtime label always distinguishes both the device and execution engine. */
export function runtimeLabel(runtime: Runtime): string {
  const device = runtime.device_name || runtime.id.slice(0, 8)
  return `${device} · ${providerLabel(runtime.provider)}`
}

/** The engine-specific selector: Pi uses `provider/id`, Codex uses bare `id`. */
export function modelSelector(m: RuntimeModel, provider: string = DEFAULT_PROVIDER): string {
  if (normalizeProvider(provider) === 'codex') return m.id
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

/** Runtimes eligible for one execution engine, including offline bindings. */
export function runtimeOptions(
  runtimes: Runtime[],
  provider: string = DEFAULT_PROVIDER,
): Runtime[] {
  const engine = normalizeProvider(provider)
  return runtimes.filter((rt) => normalizeProvider(rt.provider) === engine)
}

/**
 * Options for a model Select.
 * - `runtimeId` set → that same-engine runtime's models only (even offline), no source suffix.
 * - `runtimeId` '' → union of online runtimes of the selected engine, deduped by
 *   that engine's selector (first wins); multiple online runtimes carry a source suffix.
 */
export function modelOptions(
  runtimes: Runtime[],
  runtimeId: string,
  provider: string = DEFAULT_PROVIDER,
): ModelOption[] {
  const engine = normalizeProvider(provider)
  if (runtimeId !== '') {
    const rt = runtimes.find((r) => r.id === runtimeId)
    if (rt === undefined || normalizeProvider(rt.provider) !== engine) return []
    return (rt.models ?? [])
      .map((m) => ({ value: modelSelector(m, engine), label: modelLabel(m) }))
      .sort(compareByValue)
  }
  const online = runtimes.filter(
    (r) => r.status === 'online' && normalizeProvider(r.provider) === engine,
  )
  const withSource = online.length > 1
  const seen = new Set<string>()
  const out: ModelOption[] = []
  for (const rt of online) {
    for (const m of rt.models ?? []) {
      const value = modelSelector(m, engine)
      if (seen.has(value)) continue
      seen.add(value)
      out.push({ value, label: modelLabel(m, withSource ? runtimeLabel(rt) : undefined) })
    }
  }
  return out.sort(compareByValue)
}

/**
 * Whether `model` (an engine-specific selector) may be kept for this runtime
 * binding: '' always may; a bound runtime must use the same engine and list
 * it; otherwise any online same-engine runtime must.
 */
export function modelBelongsTo(
  model: string,
  runtimes: Runtime[],
  runtimeId: string,
  provider: string = DEFAULT_PROVIDER,
): boolean {
  if (model === '') return true
  const engine = normalizeProvider(provider)
  if (runtimeId !== '') {
    const rt = runtimes.find((r) => r.id === runtimeId)
    if (rt === undefined || normalizeProvider(rt.provider) !== engine) return false
    return (rt.models ?? []).some((m) => modelSelector(m, engine) === model)
  }
  return runtimes.some(
    (rt) =>
      rt.status === 'online' &&
      normalizeProvider(rt.provider) === engine &&
      (rt.models ?? []).some((m) => modelSelector(m, engine) === model),
  )
}

function normalizeThinkingLevel(level: string): string {
  const trimmed = level.trim()
  return trimmed === 'none' ? 'off' : trimmed
}

function orderThinkingLevels(levels: Iterable<string>): string[] {
  const remaining = new Set(levels)
  const ordered: string[] = []
  for (const level of AGENT_THINKING_LEVELS) {
    if (!remaining.delete(level)) continue
    ordered.push(level)
  }
  for (const level of remaining) ordered.push(level)
  return ordered
}

/** Levels declared by one model. An explicit [] means only the blank
 * (runtime-default) choice; an absent field is an old daemon/model. */
export function modelThinkingLevels(m: RuntimeModel): string[] {
  if (!Array.isArray(m.thinking_levels)) return [...AGENT_THINKING_LEVELS]
  const normalized = new Set<string>()
  for (const raw of m.thinking_levels) {
    const level = normalizeThinkingLevel(raw)
    if (level !== '') normalized.add(level)
  }
  return orderThinkingLevels(normalized)
}

function selectableRuntimes(
  runtimes: Runtime[],
  runtimeId: string,
  engine: string,
): Runtime[] {
  if (runtimeId !== '') {
    const rt = runtimes.find((r) => r.id === runtimeId)
    return rt !== undefined && normalizeProvider(rt.provider) === engine ? [rt] : []
  }
  return runtimes.filter(
    (rt) => rt.status === 'online' && normalizeProvider(rt.provider) === engine,
  )
}

/**
 * Thinking levels for the selected engine/runtime/model.
 * - A chosen model contributes its own declared levels.
 * - An empty model follows each runtime's `default` model, or all of that
 *   runtime's models when none is marked default, then merges the runtimes.
 * - An explicit [] yields []; a missing list (or no model metadata) keeps
 *   legacy behavior. Pi custom models missing from a known list also retain
 *   all legacy levels.
 */
export function thinkingLevelOptions(
  runtimes: Runtime[],
  runtimeId: string,
  provider: string = DEFAULT_PROVIDER,
  model: string = '',
): string[] {
  const engine = normalizeProvider(provider)
  const eligible = selectableRuntimes(runtimes, runtimeId, engine)
  const models = eligible.flatMap((rt) => rt.models ?? [])
  let candidates: RuntimeModel[]
  if (model !== '') {
    candidates = models.filter((m) => modelSelector(m, engine) === model)
  } else {
    candidates = eligible.flatMap((rt) => {
      const runtimeModels = rt.models ?? []
      const defaults = runtimeModels.filter((m) => m.default === true)
      return defaults.length > 0 ? defaults : runtimeModels
    })
  }
  if (candidates.length === 0) {
    // Pi custom models may be absent from the probed list; Codex catalogs are
    // authoritative, so an unknown Codex model can only inherit the default.
    return engine === 'pi' ? [...AGENT_THINKING_LEVELS] : []
  }

  let sawLegacyList = false
  const levels = new Set<string>()
  for (const candidate of candidates) {
    if (!Array.isArray(candidate.thinking_levels)) {
      sawLegacyList = true
      continue
    }
    for (const level of modelThinkingLevels(candidate)) levels.add(level)
  }
  if (sawLegacyList) {
    for (const level of AGENT_THINKING_LEVELS) levels.add(level)
  }
  return orderThinkingLevels(levels)
}

/** Whether a non-empty thinking level is selectable for this model. */
export function thinkingBelongsTo(
  level: string,
  runtimes: Runtime[],
  runtimeId: string,
  provider: string = DEFAULT_PROVIDER,
  model: string = '',
): boolean {
  if (level === '') return true
  return thinkingLevelOptions(runtimes, runtimeId, provider, model).includes(level)
}

/** Select value → wire value (the sentinel means "留空"). */
export function toModelValue(v: string): string {
  return v === INHERIT_MODEL ? '' : v
}

/** Wire value → Select value ('' maps to the sentinel). */
export function fromModelValue(model: string): string {
  return model === '' ? INHERIT_MODEL : model
}

/** Runtime Select value ↔ wire value ('' = any online runtime). */
export function toRuntimeValue(v: string): string {
  return v === NO_RUNTIME ? '' : v
}

export function fromRuntimeValue(runtimeId: string): string {
  return runtimeId === '' ? NO_RUNTIME : runtimeId
}

/** Thinking Select value ↔ wire value ('' = inherit runtime default). */
export function toThinkingValue(v: string): string {
  return v === INHERIT_THINKING ? '' : v
}

export function fromThinkingValue(thinking: string): string {
  return thinking === '' ? INHERIT_THINKING : thinking
}
