// New task dialog (3.4): prompt / cwd / agent / model / thinking fields.
// Submit goes through the REST API; the resulting task enters the list via
// the WS ui:task push (no manual store writes).

import { useEffect, useState } from 'react'
import type { DragEvent, KeyboardEvent } from 'react'
import {
  AppDialog,
  Button,
  FormField,
  IconButton,
  InlineCode,
  Input,
  Select,
  SelectItem,
  Textarea,
  IconFileText,
  IconX,
} from '@non/ui'
import { useToast } from '@non/ui'
import { getApi, ApiError } from '../../api/client'
import { useAgents } from '../../store/hooks'
import {
  attachmentTargetPath,
  mergeAttachments,
  pathsFromDrop,
  MAX_CONTEXT_ATTACHMENTS,
  type ContextAttachment,
} from './context-attachments'
import { formatBytes } from './usage-summary'
import type { CreateTaskContextFile } from '../../api/client'
import type { ReadFileResult } from '@shared/types'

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
  // Context files: the list the user sees plus the base64 bodies read at
  // add time (keyed by target path, never re-read from disk at submit).
  const [attachments, setAttachments] = useState<ContextAttachment[]>([])
  const [attachmentBodies, setAttachmentBodies] = useState<Map<string, string>>(() => new Map())
  const [dragOver, setDragOver] = useState(false)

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

  /**
   * Reads every picked path through the preload bridge and merges it into the
   * list. One failing file (missing, > 1 MiB, unreadable) is toasted and
   * skipped; the rest still land. Purely additive — never mutates state on
   * its own, so a rejected read halfway through cannot leave a half entry.
   */
  const addAttachments = (sourcePaths: readonly string[]): void => {
    if (sourcePaths.length === 0) return
    void Promise.allSettled(
      sourcePaths.map((sourcePath) =>
        window.nontica.readFileBase64(sourcePath).then((file: ReadFileResult) => ({
          sourcePath: file.path,
          path: attachmentTargetPath(file.path, cwd),
          size: file.size,
          body: file.contentBase64,
        })),
      ),
    ).then((results) => {
      const ready: Array<ContextAttachment & { body: string }> = []
      for (let i = 0; i < results.length; i += 1) {
        const result = results[i]
        if (result.status === 'fulfilled') {
          ready.push(result.value)
        } else {
          const reason = result.reason
          toast.error(`${sourcePaths[i]}：${reason instanceof Error ? reason.message : String(reason)}`)
        }
      }
      const { attachments: merged, dropped } = mergeAttachments(
        attachments,
        ready.map((entry): ContextAttachment => ({ sourcePath: entry.sourcePath, path: entry.path, size: entry.size })),
      )
      setAttachments(merged)
      setAttachmentBodies((prev) => {
        const next = new Map(prev)
        for (const file of ready) if (!prev.has(file.path)) next.set(file.path, file.body)
        return next
      })
      if (dropped > 0) toast.warning(`最多 ${MAX_CONTEXT_ATTACHMENTS} 个文件，已忽略 ${dropped} 个`)
    })
  }

  const pickFiles = (): void => {
    void window.nontica
      .selectFiles(cwd === '' ? undefined : cwd)
      .then((paths: string[]) => addAttachments(paths))
  }

  const removeAttachment = (path: string): void => {
    setAttachments((prev) => prev.filter((a) => a.path !== path))
    setAttachmentBodies((prev) => {
      const next = new Map(prev)
      next.delete(path)
      return next
    })
  }

  const handleDrop = (event: DragEvent<HTMLDivElement>): void => {
    event.preventDefault()
    setDragOver(false)
    addAttachments(pathsFromDrop(event.dataTransfer.files, window.nontica.pathForDroppedFile))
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
        ...(attachments.length > 0
          ? {
              context_files: attachments.map(
                (a): CreateTaskContextFile => ({ path: a.path, content_base64: attachmentBodies.get(a.path) ?? '' }),
              ),
            }
          : {}),
      })
      .then(() => {
        toast.success('任务已创建')
        window.localStorage.setItem(LAST_CWD_KEY, cwd)
        setPrompt('')
        setAgentId('')
        setModel('')
        setThinking('medium')
        setAttachments([])
        setAttachmentBodies(new Map())
        onOpenChange(false)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '创建失败')
      })
      .finally(() => setSubmitting(false))
  }

  const handleDragOver = (event: DragEvent<HTMLDivElement>): void => {
    event.preventDefault()
    setDragOver(true)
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

          <FormField
            label="上下文文件"
            htmlFor="new-task-context-files"
            hint="任务开始前写入 <cwd>/.nontica/context/，agent 按需读取；单个 ≤ 1 MiB，最多 20 个"
          >
            <div
              data-testid="new-task-dropzone"
              className={
                'flex items-center gap-3 rounded-md border border-dashed px-3 py-2 ' +
                (dragOver ? 'border-accent bg-accent/10' : 'border-border')
              }
              onDragOver={handleDragOver}
              onDragLeave={() => setDragOver(false)}
              onDrop={handleDrop}
            >
              <span className="flex-1 text-sm text-fg-muted">拖放文件到这里，或</span>
              <Button variant="secondary" size="sm" onClick={pickFiles} disabled={submitting}>
                添加文件
              </Button>
            </div>
            {attachments.length > 0 && (
              <ul className="mt-2 space-y-1" aria-label="已添加的上下文文件">
                {attachments.map((a) => (
                  <li key={a.path} className="flex items-center gap-2 text-sm">
                    <IconFileText size={14} className="shrink-0 text-fg-muted" />
                    <InlineCode className="min-w-0 flex-1 truncate">{a.path}</InlineCode>
                    <span className="shrink-0 text-xs text-fg-muted">{formatBytes(a.size)}</span>
                    <IconButton
                      aria-label={`移除 ${a.path}`}
                      size="sm"
                      onClick={() => removeAttachment(a.path)}
                    >
                      <IconX size={14} />
                    </IconButton>
                  </li>
                ))}
              </ul>
            )}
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
