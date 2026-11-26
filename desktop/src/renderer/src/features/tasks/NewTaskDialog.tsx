// New task dialog (3.4): prompt / cwd / agent / model / thinking fields.
// Submit goes through the REST API; the resulting task enters the list via
// the WS ui:task push (no manual store writes).

import { useEffect, useState } from 'react'
import type { KeyboardEvent } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem, Textarea } from '@non/ui'
import { useToast } from '@non/ui'
import { getApi, ApiError } from '../../api/client'
import { useAgents } from '../../store/hooks'

/** Valid thinking levels (protocol.ts has thinking_level?: string; UI keeps the canonical set). */
const THINKING_LEVELS = ['off', 'minimal', 'low', 'medium', 'high'] as const
export type ThinkingLevelChoice = (typeof THINKING_LEVELS)[number]

const LAST_CWD_KEY = 'nontica:last-cwd'

interface NewTaskDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function NewTaskDialog({ open, onOpenChange }: NewTaskDialogProps) {
  const toast = useToast()
  const agents = useAgents()

  const [prompt, setPrompt] = useState('')
  const [cwd, setCwd] = useState('')
  const [agentId, setAgentId] = useState('')
  const [model, setModel] = useState('')
  const [thinking, setThinking] = useState<ThinkingLevelChoice>('medium')
  const [submitting, setSubmitting] = useState(false)

  // Restore the last successfully submitted cwd (localStorage), and prime
  // agent defaults each time the dialog opens.
  useEffect(() => {
    if (!open) return
    const saved = window.localStorage.getItem(LAST_CWD_KEY)
    if (saved !== null && saved !== '') setCwd(saved)
  }, [open])

  const pickDirectory = (): void => {
    void window.nontica.selectDirectory(cwd === '' ? undefined : cwd).then((dir: string | null) => {
      if (dir !== null) setCwd(dir)
    })
  }

  const handleSubmit = (): void => {
    if (submitting) return
    if (prompt.trim() === '') {
      toast.warning('请填写任务描述')
      return
    }
    setSubmitting(true)
    getApi()
      .createTask({
        prompt: prompt,
        cwd: cwd,
        agent_id: agentId,
        model: model,
        thinking_level: thinking,
      })
      .then(() => {
        toast.success('任务已创建')
        window.localStorage.setItem(LAST_CWD_KEY, cwd)
        setPrompt('')
        setAgentId('')
        setModel('')
        setThinking('medium')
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

        <FormField label="工作目录 (cwd)" htmlFor="new-task-cwd" hint="agent 将在该目录下执行">
          <div className="flex items-center gap-2">
            <Input
              id="new-task-cwd"
              value={cwd}
              onChange={(e) => setCwd(e.target.value)}
              placeholder="选择或输入绝对路径"
            />
            <Button variant="secondary" size="sm" onClick={pickDirectory}>
              选择目录
            </Button>
          </div>
        </FormField>

        <div className="grid grid-cols-2 gap-4">
          <FormField label="Agent" htmlFor="new-task-agent" hint="留空则由调度器选择">
            <Select
              id="new-task-agent"
              aria-label="Agent"
              value={agentId}
              onValueChange={setAgentId}
              placeholder="不指定"
            >
              <SelectItem value="">不指定</SelectItem>
              {agents.map((agent) => (
                <SelectItem key={agent.id} value={agent.id}>
                  {agent.name}
                </SelectItem>
              ))}
            </Select>
          </FormField>

          <FormField label="模型" htmlFor="new-task-model" hint="provider/id">
            <Input
              id="new-task-model"
              value={model}
              onChange={(e) => setModel(e.target.value)}
              placeholder="provider/id"
            />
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
