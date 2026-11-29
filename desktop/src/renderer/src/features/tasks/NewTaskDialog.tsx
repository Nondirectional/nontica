// New task dialog (3.4): prompt / project / agent / model / thinking fields.
// The project is required: cwd is derived server-side from its root_path.
// Submit goes through the REST API; the resulting task enters the list via
// the WS ui:task push (no manual store writes).

import { useEffect, useMemo, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
import {
  AppDialog,
  Button,
  FormField,
  IconButton,
  InlineCode,
  Select,
  SelectItem,
  Textarea,
  IconFileText,
  IconX,
} from '@non/ui'
import { useToast } from '@non/ui'
import { getApi, ApiError } from '../../api/client'
import { useAgents, useCurrentProjects, useRuntimes } from '../../store/hooks'
import { INHERIT_MODEL, modelBelongsTo, modelOptions, toModelValue } from '../agents/model-options'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
import { contextFilesPayload, useContextAttachments } from './useContextAttachments'
import { formatBytes } from './usage-summary'

/** Valid thinking levels (protocol.ts has thinking_level?: string; UI keeps the canonical set). */
const THINKING_LEVELS = ['off', 'minimal', 'low', 'medium', 'high'] as const
export type ThinkingLevelChoice = (typeof THINKING_LEVELS)[number]

/** Sentinel for the "not picked yet" state of the required ProjectSelect (the
 * kit Select swallows '' on the Radix path, like NO_AGENT). */
export const NO_PROJECT = '__no_project__'

interface NewTaskDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function NewTaskDialog({ open, onOpenChange }: NewTaskDialogProps) {
  const toast = useToast()
  const agents = useAgents()
  const runtimes = useRuntimes()
  const projects = useCurrentProjects()

  const [prompt, setPrompt] = useState('')
  const [projectId, setProjectId] = useState('')
  const [agentId, setAgentId] = useState('')
  // Select value (INHERIT_MODEL = follow the agent); the payload gets toModelValue(...).
  const [modelValue, setModelValue] = useState(INHERIT_MODEL)
  const [thinking, setThinking] = useState<ThinkingLevelChoice>('medium')
  const [submitting, setSubmitting] = useState(false)
  const project = useMemo(() => projects.find((p) => p.id === projectId) ?? null, [projects, projectId])
  const files = useContextAttachments(project?.root_path ?? '')

  // Models come from the selected agent's runtime; without an agent (or when
  // the agent is unbound) the union of every online runtime is offered.
  const selectedAgent = agents.find((a) => a.id === agentId)
  const options = useMemo(() => modelOptions(runtimes, selectedAgent?.runtime_id ?? ''), [runtimes, selectedAgent])
  const noModels = options.length === 0 && modelValue === INHERIT_MODEL

  // Switching agent can move the model list to another runtime. A model the
  // new runtime does not list would reach pi as an unknown selector (the
  // tasks API deliberately does not validate), so drop back to "跟随 agent".
  const nino = agents.find((a) => a.system_key === 'nino')
  // Set once the user picks an agent themselves; the auto-selection below
  // stands down for the rest of the dialog session (reset when it closes).
  const agentTouchedRef = useRef(false)

  const handleAgentChange = (next: string): void => {
    agentTouchedRef.current = true
    setAgentId(next)
    const runtimeId = agents.find((a) => a.id === next)?.runtime_id ?? ''
    if (!modelBelongsTo(toModelValue(modelValue), runtimes, runtimeId)) setModelValue(INHERIT_MODEL)
  }

  // Default to the first project whenever the dialog opens: the field is
  // required, so an empty selection only survives while no project exists.
  useEffect(() => {
    if (!open) return
    if (projectId === '' && projects.length > 0) setProjectId(projects[0].id)
  }, [open, projectId, projects])

  // Default to the workspace agent (Nino) once it appears: usually it is in
  // the snapshot the dialog opens on, but a late ui:agent must also select
  // it. Direct setAgentId — not handleAgentChange — so the automatic pick
  // never clears a model the user already chose. Once the user touches the
  // field themselves (e.g. picking 不指定) the auto-selection stands down.
  useEffect(() => {
    if (!open) agentTouchedRef.current = false
  }, [open])
  useEffect(() => {
    if (open && !agentTouchedRef.current && agentId === '' && nino) setAgentId(nino.id)
  }, [open, agentId, nino])

  const pickFiles = (): void => {
    const cwd = project?.root_path ?? ''
    void window.nontica
      .selectFiles(cwd === '' ? undefined : cwd)
      .then((paths: string[]) => files.addAttachments(paths))
  }

  const handleSubmit = (): void => {
    if (submitting) return
    if (prompt.trim() === '') {
      toast.warning('请填写任务描述')
      return
    }
    if (project === null) {
      toast.warning('请选择项目')
      return
    }
    setSubmitting(true)
    getApi()
      .createTask({
        prompt: prompt,
        project_id: project.id,
        agent_id: agentId,
        model: toModelValue(modelValue),
        thinking_level: thinking,
        ...(files.attachments.length > 0
          ? { context_files: contextFilesPayload(files.attachments, files.attachmentBodies) }
          : {}),
      })
      .then(() => {
        toast.success('任务已创建')
        setPrompt('')
        setAgentId(nino?.id ?? '')
        setModelValue(INHERIT_MODEL)
        setThinking('medium')
        files.reset()
        onOpenChange(false)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '创建失败')
      })
      .finally(() => setSubmitting(false))
  }

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>): void => {
    if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
      event.preventDefault()
      handleSubmit()
    }
  }

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title="新建任务"
      width="lg"
      footer={
        <div className="flex items-center justify-between">
          <span className="text-xs text-fg-subtle">Ctrl/Cmd + Enter 提交 · Esc 关闭</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={() => onOpenChange(false)} disabled={submitting}>
              取消
            </Button>
            <Button variant="primary" size="sm" loading={submitting} onClick={handleSubmit}>
              创建
            </Button>
          </div>
        </div>
      }
    >
      <div className="space-y-4">
        <FormField label="任务描述" htmlFor="new-task-prompt" required>
          <Textarea
            id="new-task-prompt"
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            placeholder="描述要让 agent 做什么…"
            rows={6}
            onKeyDown={handleKeyDown}
          />
        </FormField>

        <FormField label="项目" htmlFor="new-task-project" required hint={project ? `在 ${project.root_path} 下执行` : '先在「项目」页创建一个项目'}>
          <Select
            id="new-task-project"
            aria-label="项目"
            value={projectId === '' ? NO_PROJECT : projectId}
            onValueChange={(v) => setProjectId(v === NO_PROJECT ? '' : v)}
            placeholder={projects.length === 0 ? '暂无项目' : '选择项目'}
          >
            {projects.length === 0 ? (
              <SelectItem value={NO_PROJECT}>暂无项目</SelectItem>
            ) : (
              projects.map((p) => (
                <SelectItem key={p.id} value={p.id}>
                  {p.name}
                </SelectItem>
              ))
            )}
          </Select>
        </FormField>

        <div className="grid grid-cols-2 gap-4">
          <FormField label="Agent" htmlFor="new-task-agent" hint="留空则交给工作区 agent（Nino）">
            <Select
              id="new-task-agent"
              aria-label="Agent"
              value={agentIdToSelect(agentId)}
              onValueChange={(v) => handleAgentChange(agentIdFromSelect(v))}
              placeholder="不指定"
            >
              <SelectItem value={NO_AGENT}>不指定</SelectItem>
              {agents.map((agent) => (
                <SelectItem key={agent.id} value={agent.id}>
                  {agent.name}
                </SelectItem>
              ))}
            </Select>
          </FormField>

          <FormField
            label="上下文文件"
            htmlFor="new-task-context-files"
            hint="任务开始前写入 <cwd>/.nontica/context/，agent 按需读取；单个 ≤ 1 MiB，最多 20 个"
          >
            <div
              data-testid="new-task-dropzone"
              className={
                'flex items-center gap-3 rounded-md border border-dashed px-3 py-2 ' +
                (files.dragOver ? 'border-accent bg-accent/10' : 'border-border')
              }
              onDragOver={files.handleDragOver}
              onDragLeave={files.handleDragLeave}
              onDrop={files.handleDrop}
            >
              <span className="flex-1 text-sm text-fg-muted">拖放文件到这里，或</span>
              <Button variant="secondary" size="sm" onClick={pickFiles} disabled={submitting}>
                添加文件
              </Button>
            </div>
            {files.attachments.length > 0 && (
              <ul className="mt-2 space-y-1" aria-label="已添加的上下文文件">
                {files.attachments.map((a) => (
                  <li key={a.path} className="flex items-center gap-2 text-sm">
                    <IconFileText size={14} className="shrink-0 text-fg-muted" />
                    <InlineCode className="min-w-0 flex-1 truncate">{a.path}</InlineCode>
                    <span className="shrink-0 text-xs text-fg-muted">{formatBytes(a.size)}</span>
                    <IconButton
                      aria-label={`移除 ${a.path}`}
                      size="sm"
                      onClick={() => files.removeAttachment(a.path)}
                    >
                      <IconX size={14} />
                    </IconButton>
                  </li>
                ))}
              </ul>
            )}
          </FormField>

          <FormField
            label="模型"
            htmlFor="new-task-model"
            hint={noModels ? '暂无 runtime 上报模型列表' : 'provider/id'}
          >
            <Select
              id="new-task-model"
              searchable
              aria-label="模型"
              value={modelValue}
              onValueChange={setModelValue}
              disabled={noModels}
            >
              <SelectItem value={INHERIT_MODEL}>跟随 agent</SelectItem>
              {options.map((o) => (
                <SelectItem key={o.value} value={o.value}>
                  {o.label}
                </SelectItem>
              ))}
              {modelValue !== INHERIT_MODEL && !options.some((o) => o.value === modelValue) && (
                <SelectItem value={modelValue}>{`${modelValue}（当前值，不在列表中）`}</SelectItem>
              )}
            </Select>
          </FormField>
        </div>

        <FormField label="Thinking" htmlFor="new-task-thinking">
          <Select
            id="new-task-thinking"
            aria-label="Thinking level"
            value={thinking}
            onValueChange={(v) => setThinking(v as ThinkingLevelChoice)}
          >
            {THINKING_LEVELS.map((level) => (
              <SelectItem key={level} value={level}>
                {level}
              </SelectItem>
            ))}
          </Select>
        </FormField>
      </div>
    </AppDialog>
  )
}
