// Agent 表单的纯逻辑（12-09-agents-master-detail 起自原弹窗组件原样
// 搬出，行为不变）：表单状态形状、服务端行 → 表单的灌入、编辑时的 diff
// 计算、并发数解析。无 JSX，可脱离渲染单测。
//
// diff 的核心语义来自服务端 PATCH 的指针语义：缺键 = 不改，'' = 清除 /
// 解绑。所以「未改动的空字段」绝不能进 patch（会被误解为清空），Skills
// 按**解析后的 wire 形状**比较（末尾空行不算改动）。

import type { Agent } from '../../../../shared/protocol'
import type { UpdateAgentInput } from '../../api/client'
import { parseSkills, skillsText } from './AgentCapabilities'
import { DEFAULT_PROVIDER, normalizeProvider } from './model-options'

/** 哨兵值：kit Select 在 Radix 路径上会吞掉 ''（永远不会回调空串），所以
 * 「不绑定」选项必须用非空哨兵表达，在边界上映射回表单里的 ''。与
 * features/agent-select.ts 的 NO_AGENT 同一模式（值相同无妨——属于不同的
 * Select，互不相干）。 */
export const NO_PROJECT = '__none__'

export interface FormState {
  name: string
  /** 所属项目；'' = 不绑定（工作区级可用）。Select 里由 NO_PROJECT 哨兵
   * 表达，边界上映射回 ''。 */
  projectId: string
  instruction: string
  /** Execution engine: 'pi' (legacy default) or 'codex'. */
  provider: string
  model: string
  thinking: string
  runtimeId: string
  maxConcurrent: string
  /** Textarea text for skills; the wire list is parseSkills(skills). */
  skills: string
  followupSuggestions: boolean
}

export function emptyForm(): FormState {
  return {
    name: '',
    projectId: '',
    instruction: '',
    provider: DEFAULT_PROVIDER,
    model: '',
    thinking: '',
    runtimeId: '',
    maxConcurrent: '1',
    skills: '',
    followupSuggestions: false,
  }
}

export function formFromAgent(agent: Agent | null): FormState {
  if (agent === null) return emptyForm()
  return {
    name: agent.name,
    projectId: agent.project_id ?? '',
    instruction: agent.instruction ?? '',
    provider: normalizeProvider(agent.provider),
    model: agent.model ?? '',
    thinking: agent.thinking_level ?? '',
    runtimeId: agent.runtime_id ?? '',
    maxConcurrent: String(agent.max_concurrent_tasks),
    skills: skillsText(agent.skills ?? []),
    followupSuggestions: agent.followup_suggestions ?? false,
  }
}

/** Fields whose text differs from the loaded agent; '' is a real value
 * (clear) when the field was non-empty before. */
export function diffAgentForm(initial: FormState, current: FormState): UpdateAgentInput {
  const patch: UpdateAgentInput = {}
  if (current.name.trim() !== initial.name) patch.name = current.name.trim()
  if (current.instruction !== initial.instruction) patch.instruction = current.instruction
  if (current.provider !== initial.provider) patch.provider = current.provider
  if (current.model !== initial.model) patch.model = current.model
  if (current.thinking !== initial.thinking) patch.thinking_level = current.thinking
  if (current.runtimeId !== initial.runtimeId) patch.runtime_id = current.runtimeId
  // project_id 走同一套 pointer 语义：'' = 解绑（服务端 UnsetProject），
  // 非空 = 改绑，键不出现 = 不改。未改动时绝不能发送空串，否则会误解绑。
  if (current.projectId !== initial.projectId) patch.project_id = current.projectId
  if (current.maxConcurrent !== initial.maxConcurrent) {
    patch.max_concurrent_tasks = Number.parseInt(current.maxConcurrent, 10)
  }
  // Skills are compared in their wire shape: a trailing blank line in the
  // textarea is not a change the server needs to see.
  if (!sameList(parseSkills(current.skills), parseSkills(initial.skills))) {
    patch.skills = parseSkills(current.skills)
  }
  if (current.followupSuggestions !== initial.followupSuggestions) {
    patch.followup_suggestions = current.followupSuggestions
  }
  return patch
}

/** A Nino engine switch is exchanged for server-side settings: never send the
 * outgoing engine's model / thinking / runtime, even when they were edited
 * before the switch, or they would overwrite the target's saved config. */
export function withoutEngineSettings(patch: UpdateAgentInput): UpdateAgentInput {
  const next = { ...patch }
  delete next.model
  delete next.thinking_level
  delete next.runtime_id
  return next
}

/** Explicitly clear the target engine's saved settings in the same PATCH as
 * a Nino switch, for when the restored server configuration has gone stale. */
export function clearEngineSettings(patch: UpdateAgentInput): UpdateAgentInput {
  return {
    ...withoutEngineSettings(patch),
    model: '',
    thinking_level: '',
    runtime_id: '',
  }
}

export function sameList<T>(a: T[], b: T[], key: (item: T) => string = (item) => String(item)): boolean {
  if (a.length !== b.length) return false
  return a.every((item, i) => key(item) === key(b[i]))
}

export function parseMaxConcurrent(raw: string): number | null {
  if (!/^\d+$/.test(raw.trim())) return null
  const n = Number.parseInt(raw, 10)
  return n >= 1 ? n : null
}
