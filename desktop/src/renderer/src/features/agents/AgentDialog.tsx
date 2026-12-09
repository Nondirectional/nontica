// Create / edit agent dialog. Create posts the full form; edit sends only the
// fields that differ from the agent as loaded, because the server's PATCH
// semantics are: absent = unchanged, '' = clear (text fields) / unbind
// (runtime_id). Sending an unchanged empty model would wrongly "clear" it.

import { useEffect, useMemo, useState } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem, Textarea, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { CreateAgentInput, UpdateAgentInput } from '../../api/client'
import type { Agent, MCPServerConfig, Runtime } from '../../../../shared/protocol'
import { useCurrentProjects } from '../../store/hooks'
import {
  INHERIT_MODEL,
  fromModelValue,
  modelBelongsTo,
  modelOptions,
  runtimeLabel,
  toModelValue,
} from './model-options'
import {
  MCPServersEditor,
  MCPSwitch,
  MCPInheritSwitch,
  ExtensionsInheritSwitch,
  FollowupSuggestionsSwitch,
  SkillsField,
  draftFromServer,
  firstSkillError,
  parseSkills,
  skillsText,
  toMCPServers,
  type MCPServerDraft,
} from './AgentCapabilities'

/** Matches pi --thinking levels; '' means "inherit the runtime default". */
export const AGENT_THINKING_LEVELS = ['off', 'minimal', 'low', 'medium', 'high', 'xhigh'] as const

/** 哨兵值：kit Select 在 Radix 路径上会吞掉 ''（永远不会回调空串），所以
 * 「不绑定」选项必须用非空哨兵表达，在边界上映射回表单里的 ''。与
 * features/agent-select.ts 的 NO_AGENT 同一模式（值相同无妨——属于不同的
 * Select，互不相干）。 */
export const NO_PROJECT = '__none__'

interface AgentDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** null = create, non-null = edit this agent. */
  agent: Agent | null
  runtimes: Runtime[]
}

export interface FormState {
  name: string
  /** 所属项目；'' = 不绑定（工作区级可用）。Select 里由 NO_PROJECT 哨兵
   * 表达，边界上映射回 ''。 */
  projectId: string
  instruction: string
  model: string
  thinking: string
  runtimeId: string
  maxConcurrent: string
  /** Textarea text for skills; the wire list is parseSkills(skills). */
  skills: string
  mcpDrafts: MCPServerDraft[]
  mcpEnabled: boolean
  mcpInheritPi: boolean
  extensionsInheritPi: boolean
  followupSuggestions: boolean
}

export function emptyForm(): FormState {
  return {
    name: '',
    projectId: '',
    instruction: '',
    model: '',
    thinking: '',
    runtimeId: '',
    maxConcurrent: '1',
    skills: '',
    mcpDrafts: [],
    mcpEnabled: false,
    mcpInheritPi: false,
    extensionsInheritPi: false,
    followupSuggestions: false,
  }
}

function formFromAgent(agent: Agent | null): FormState {
  if (agent === null) return emptyForm()
  return {
    name: agent.name,
    projectId: agent.project_id ?? '',
    instruction: agent.instruction ?? '',
    model: agent.model ?? '',
    thinking: agent.thinking_level ?? '',
    runtimeId: agent.runtime_id ?? '',
    maxConcurrent: String(agent.max_concurrent_tasks),
    skills: skillsText(agent.skills ?? []),
    mcpDrafts: (agent.mcp ?? []).map(draftFromServer),
    mcpEnabled: agent.mcp_enabled ?? false,
    mcpInheritPi: agent.mcp_inherit_pi ?? false,
    extensionsInheritPi: agent.extensions_inherit_pi ?? false,
    followupSuggestions: agent.followup_suggestions ?? false,
  }
}

/** Fields whose text differs from the loaded agent; '' is a real value
 * (clear) when the field was non-empty before. */
export function diffAgentForm(initial: FormState, current: FormState): UpdateAgentInput {
  const patch: UpdateAgentInput = {}
  if (current.name.trim() !== initial.name) patch.name = current.name.trim()
  if (current.instruction !== initial.instruction) patch.instruction = current.instruction
  if (current.model !== initial.model) patch.model = current.model
  if (current.thinking !== initial.thinking) patch.thinking_level = current.thinking
  if (current.runtimeId !== initial.runtimeId) patch.runtime_id = current.runtimeId
  // project_id 走同一套 pointer 语义：'' = 解绑（服务端 UnsetProject），
  // 非空 = 改绑，键不出现 = 不改。未改动时绝不能发送空串，否则会误解绑。
  if (current.projectId !== initial.projectId) patch.project_id = current.projectId
  if (current.maxConcurrent !== initial.maxConcurrent) {
    patch.max_concurrent_tasks = Number.parseInt(current.maxConcurrent, 10)
  }
  // Lists are compared in their wire shape: a trailing blank line in the
  // skills textarea or a half-typed server that is still blank is not a
  // change the server needs to see.
  if (!sameList(parseSkills(current.skills), parseSkills(initial.skills))) {
    patch.skills = parseSkills(current.skills)
  }
  const currentMCP = toMCPServers(current.mcpDrafts).servers
  const initialMCP = toMCPServers(initial.mcpDrafts).servers
  if (!sameList(currentMCP, initialMCP, mcpKey)) {
    patch.mcp = currentMCP
  }
  if (current.mcpEnabled !== initial.mcpEnabled) patch.mcp_enabled = current.mcpEnabled
  if (current.mcpInheritPi !== initial.mcpInheritPi) patch.mcp_inherit_pi = current.mcpInheritPi
  if (current.extensionsInheritPi !== initial.extensionsInheritPi) {
    patch.extensions_inherit_pi = current.extensionsInheritPi
  }
  if (current.followupSuggestions !== initial.followupSuggestions) {
    patch.followup_suggestions = current.followupSuggestions
  }
  return patch
}

function sameList<T>(a: T[], b: T[], key: (item: T) => string = (item) => String(item)): boolean {
  if (a.length !== b.length) return false
  return a.every((item, i) => key(item) === key(b[i]))
}

/** Stable identity for an MCP server config: field order is the wire order
 * from toMCPServer, so JSON.stringify is deterministic for equal configs. */
function mcpKey(s: MCPServerConfig): string {
  return JSON.stringify(s)
}

export function parseMaxConcurrent(raw: string): number | null {
  if (!/^\d+$/.test(raw.trim())) return null
  const n = Number.parseInt(raw, 10)
  return n >= 1 ? n : null
}

export function AgentDialog({ open, onOpenChange, agent, runtimes }: AgentDialogProps) {
  const toast = useToast()
  const projects = useCurrentProjects()
  const [initial, setInitial] = useState<FormState>(() => formFromAgent(agent))
  const [form, setForm] = useState<FormState>(initial)
  const [submitting, setSubmitting] = useState(false)

  // Re-prime the form whenever the dialog opens for a (possibly different) agent.
  useEffect(() => {
    if (!open) return
    const next = formFromAgent(agent)
    setInitial(next)
    setForm(next)
  }, [open, agent])

  const maxConcurrent = parseMaxConcurrent(form.maxConcurrent)
  const skillError = firstSkillError(parseSkills(form.skills))
  const { servers: mcpServers, error: mcpError } = toMCPServers(form.mcpDrafts)
  const patch = agent === null ? null : diffAgentForm(initial, form)
  // Edit with an untouched form has nothing to send: keep the button off
  // rather than firing an empty PATCH.
  const canSubmit =
    form.name.trim() !== '' &&
    maxConcurrent !== null &&
    skillError === null &&
    mcpError === null &&
    !submitting &&
    (patch === null || Object.keys(patch).length > 0)

  // Model options follow the selected runtime (any online runtime when
  // unbound). A current value the list does not know is kept as its own
  // option so an old / hand-written selector is never silently rewritten.
  const options = useMemo(() => modelOptions(runtimes, form.runtimeId), [runtimes, form.runtimeId])
  const modelInOptions = options.some((o) => o.value === form.model)
  const noModels = options.length === 0 && form.model === ''
  // Distinguish "runtime online but has not reported a list" from "nothing
  // to pick from at all"; the fixes are different (wait vs. start a daemon).
  const noModelsHint =
    form.runtimeId === '' && !runtimes.some((rt) => rt.status === 'online')
      ? '没有在线 runtime'
      : 'runtime 未上报模型列表'

  const set = <K extends keyof FormState>(key: K, value: FormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }))

  const handleRuntimeChange = (next: string): void => {
    setForm((prev) => ({
      ...prev,
      runtimeId: next,
      // The model must belong to the runtime it runs on; drop it when the new
      // runtime (or, unbound, the online set) does not list it.
      model: prev.model !== '' && !modelBelongsTo(prev.model, runtimes, next) ? '' : prev.model,
    }))
  }

  const handleSubmit = (): void => {
    if (!canSubmit) return
    setSubmitting(true)
    const api = getApi()
    const request =
      agent === null
        ? api.createAgent({
            name: form.name.trim(),
            instruction: form.instruction,
            model: form.model,
            thinking_level: form.thinking,
            runtime_id: form.runtimeId,
            max_concurrent_tasks: maxConcurrent,
            skills: parseSkills(form.skills),
            mcp: mcpServers,
            mcp_enabled: form.mcpEnabled,
            mcp_inherit_pi: form.mcpInheritPi,
            extensions_inherit_pi: form.extensionsInheritPi,
            followup_suggestions: form.followupSuggestions,
            project_id: form.projectId,
          } satisfies CreateAgentInput)
        : api.updateAgent(agent.id, patch ?? {})
    request
      .then(() => {
        toast.success(agent === null ? 'agent 已创建' : 'agent 已保存')
        onOpenChange(false)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '保存失败')
      })
      .finally(() => setSubmitting(false))
  }

  const editing = agent !== null
  // The workspace agent's identity is the server-side system_key; its name
  // is presentation only and locked (the server would 400 a rename anyway).
  // 绑定关系同理：工作区 agent 永不绑定项目，字段直接禁用。
  const isWorkspaceAgent = !!agent?.system_key

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? `编辑 agent：${agent.name}` : '新建 agent'}
      width="md"
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)} disabled={submitting}>
            取消
          </Button>
          <Button variant="primary" size="sm" loading={submitting} disabled={!canSubmit} onClick={handleSubmit}>
            {editing ? '保存' : '创建'}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-4">
        <FormField
          label="名称"
          htmlFor="agent-name"
          required
          hint={agent?.system_key ? '工作区 agent 不可改名' : undefined}
        >
          <Input
            id="agent-name"
            value={form.name}
            onChange={(e) => set('name', e.target.value)}
            placeholder="例如 reviewer"
            disabled={!!agent?.system_key}
          />
        </FormField>

        <FormField
          label="所属项目"
          htmlFor="agent-project"
          hint={
            isWorkspaceAgent
              ? '工作区 agent 不绑定项目'
              : '不绑定（整个工作区可用）则新建对话时不会自动带出项目'
          }
        >
          <Select
            id="agent-project"
            aria-label="所属项目"
            value={form.projectId === '' ? NO_PROJECT : form.projectId}
            onValueChange={(v) => set('projectId', v === NO_PROJECT ? '' : v)}
            disabled={isWorkspaceAgent}
          >
            <SelectItem value={NO_PROJECT}>不绑定（整个工作区可用）</SelectItem>
            {projects.map((p) => (
              <SelectItem key={p.id} value={p.id}>
                {p.name}
              </SelectItem>
            ))}
          </Select>
        </FormField>

        <FormField
          label="指令 (instruction)"
          htmlFor="agent-instruction"
          hint="每次任务都以 --append-system-prompt 注入；留空则只带系统默认指令"
        >
          <Textarea
            id="agent-instruction"
            value={form.instruction}
            onChange={(e) => set('instruction', e.target.value)}
            rows={6}
            className="font-mono text-xs"
            placeholder="你是一个代码审查助手…"
          />
        </FormField>

        <div className="grid grid-cols-2 gap-4">
          <FormField
            label="模型"
            htmlFor="agent-model"
            hint={noModels ? noModelsHint : 'provider/id；留空继承 runtime 默认'}
          >
            <Select
              id="agent-model"
              searchable
              aria-label="模型"
              value={fromModelValue(form.model)}
              onValueChange={(v) => set('model', toModelValue(v))}
              disabled={noModels}
            >
              <SelectItem value={INHERIT_MODEL}>继承 runtime 默认</SelectItem>
              {options.map((o) => (
                <SelectItem key={o.value} value={o.value}>
                  {o.label}
                </SelectItem>
              ))}
              {form.model !== '' && !modelInOptions && (
                <SelectItem value={form.model}>{`${form.model}（当前值，不在列表中）`}</SelectItem>
              )}
            </Select>
          </FormField>
          <FormField label="Thinking" htmlFor="agent-thinking">
            <Select
              id="agent-thinking"
              aria-label="Thinking level"
              value={form.thinking}
              onValueChange={(v) => set('thinking', v)}
            >
              <SelectItem value="">继承 runtime 默认</SelectItem>
              {AGENT_THINKING_LEVELS.map((level) => (
                <SelectItem key={level} value={level}>
                  {level}
                </SelectItem>
              ))}
            </Select>
          </FormField>
        </div>

        <div className="grid grid-cols-2 gap-4">
          <FormField label="Runtime" htmlFor="agent-runtime" hint="留空则由任意在线 runtime 领取">
            <Select
              id="agent-runtime"
              aria-label="Runtime"
              value={form.runtimeId}
              onValueChange={handleRuntimeChange}
            >
              <SelectItem value="">任意在线 runtime</SelectItem>
              {runtimes.map((rt) => (
                <SelectItem key={rt.id} value={rt.id}>
                  {runtimeLabel(rt)}
                  {rt.status !== 'online' ? '（离线）' : ''}
                </SelectItem>
              ))}
            </Select>
          </FormField>
          <FormField label="并发上限" htmlFor="agent-max-concurrent" hint="同时执行的任务数">
            <Input
              id="agent-max-concurrent"
              type="number"
              min={1}
              value={form.maxConcurrent}
              onChange={(e) => set('maxConcurrent', e.target.value)}
            />
          </FormField>
        </div>

        <SkillsField value={form.skills} onChange={(text) => set('skills', text)} error={skillError} />

        <MCPServersEditor drafts={form.mcpDrafts} onChange={(drafts) => set('mcpDrafts', drafts)} error={mcpError} />
        <MCPSwitch checked={form.mcpEnabled} onChange={(checked) => set('mcpEnabled', checked)} />
        <MCPInheritSwitch checked={form.mcpInheritPi} onChange={(checked) => set('mcpInheritPi', checked)} />
        <ExtensionsInheritSwitch
          checked={form.extensionsInheritPi}
          onChange={(checked) => set('extensionsInheritPi', checked)}
        />
        <FollowupSuggestionsSwitch
          checked={form.followupSuggestions}
          onChange={(checked) => set('followupSuggestions', checked)}
        />
      </div>
    </AppDialog>
  )
}
