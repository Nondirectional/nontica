// Create / edit agent dialog. Create posts the full form; edit sends only the
// fields that differ from the agent as loaded, because the server's PATCH
// semantics are: absent = unchanged, '' = clear (text fields) / unbind
// (runtime_id). Sending an unchanged empty model would wrongly "clear" it.

import { useEffect, useState } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem, Textarea, useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import type { CreateAgentInput, UpdateAgentInput } from '../../api/client'
import type { Agent, Runtime } from '../../../../shared/protocol'
import { runtimeLabel } from './AgentsPage'

/** Matches pi --thinking levels; '' means "inherit the runtime default". */
export const AGENT_THINKING_LEVELS = ['off', 'minimal', 'low', 'medium', 'high', 'xhigh'] as const

interface AgentDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** null = create, non-null = edit this agent. */
  agent: Agent | null
  runtimes: Runtime[]
}

export interface FormState {
  name: string
  instruction: string
  model: string
  thinking: string
  runtimeId: string
  maxConcurrent: string
}

function formFromAgent(agent: Agent | null): FormState {
  if (agent === null) {
    return { name: '', instruction: '', model: '', thinking: '', runtimeId: '', maxConcurrent: '1' }
  }
  return {
    name: agent.name,
    instruction: agent.instruction ?? '',
    model: agent.model ?? '',
    thinking: agent.thinking_level ?? '',
    runtimeId: agent.runtime_id ?? '',
    maxConcurrent: String(agent.max_concurrent_tasks),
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
  if (current.maxConcurrent !== initial.maxConcurrent) {
    patch.max_concurrent_tasks = Number.parseInt(current.maxConcurrent, 10)
  }
  return patch
}

export function parseMaxConcurrent(raw: string): number | null {
  if (!/^\d+$/.test(raw.trim())) return null
  const n = Number.parseInt(raw, 10)
  return n >= 1 ? n : null
}

export function AgentDialog({ open, onOpenChange, agent, runtimes }: AgentDialogProps) {
  const toast = useToast()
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
  const patch = agent === null ? null : diffAgentForm(initial, form)
  // Edit with an untouched form has nothing to send: keep the button off
  // rather than firing an empty PATCH.
  const canSubmit =
    form.name.trim() !== '' && maxConcurrent !== null && !submitting && (patch === null || Object.keys(patch).length > 0)

  const set = <K extends keyof FormState>(key: K, value: FormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }))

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
        <FormField label="名称" htmlFor="agent-name" required>
          <Input
            id="agent-name"
            value={form.name}
            onChange={(e) => set('name', e.target.value)}
            placeholder="例如 reviewer"
          />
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
          <FormField label="模型" htmlFor="agent-model" hint="provider/id；留空继承 runtime 默认">
            <Input
              id="agent-model"
              value={form.model}
              onChange={(e) => set('model', e.target.value)}
              placeholder="openai/gpt-5"
            />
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
              onValueChange={(v) => set('runtimeId', v)}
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
      </div>
    </AppDialog>
  )
}
