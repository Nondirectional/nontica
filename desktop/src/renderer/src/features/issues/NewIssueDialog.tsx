// New issue dialog (R5): title / description / cwd / default agent / context
// files — the same fields as `nontica issue create`. Submit goes through the
// REST API; the new issue enters the list via the WS ui:issue push and is
// selected so the detail pane is ready for the first run.

import { useEffect, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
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
import { ApiError, getApi } from '../../api/client'
import { useAgents } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { formatBytes } from '../tasks/usage-summary'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
import { contextFilesPayload, useContextAttachments } from '../tasks/useContextAttachments'

const LAST_CWD_KEY = 'nontica:last-cwd'

interface NewIssueDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function NewIssueDialog({ open, onOpenChange }: NewIssueDialogProps) {
  const toast = useToast()
  const agents = useAgents()
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [cwd, setCwd] = useState('')
  const [agentId, setAgentId] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const files = useContextAttachments(cwd)

  // Restore the last successfully submitted cwd (shared with NewTaskDialog).
  useEffect(() => {
    if (!open) return
    const saved = window.localStorage.getItem(LAST_CWD_KEY)
    if (saved !== null && saved !== '') setCwd(saved)
  }, [open])

  // Default to the workspace agent (Nino) once it appears — the snapshot may
  // land after the dialog opened. Direct setAgentId, no side effects here.
  // Once the user touches the field themselves (e.g. picking 不指定) the
  // auto-selection stands down.
  const nino = agents.find((a) => a.system_key === 'nino')
  const agentTouchedRef = useRef(false)
  useEffect(() => {
    if (!open) agentTouchedRef.current = false
  }, [open])
  useEffect(() => {
    if (open && !agentTouchedRef.current && agentId === '' && nino) setAgentId(nino.id)
  }, [open, agentId, nino])

  const pickDirectory = (): void => {
    void window.nontica.selectDirectory(cwd === '' ? undefined : cwd).then((dir: string | null) => {
      if (dir !== null) setCwd(dir)
    })
  }

  const pickFiles = (): void => {
    void window.nontica
      .selectFiles(cwd === '' ? undefined : cwd)
      .then((paths: string[]) => files.addAttachments(paths))
  }

  const handleSubmit = (): void => {
    if (submitting) return
    if (title.trim() === '') {
      toast.warning('请填写标题')
      return
    }
    setSubmitting(true)
    getApi()
      .createIssue({
        title: title.trim(),
        description,
        cwd,
        default_agent_id: agentId,
        ...(files.attachments.length > 0
          ? { context_files: contextFilesPayload(files.attachments, files.attachmentBodies) }
          : {}),
      })
      .then((issue) => {
        toast.success('issue 已创建')
        window.localStorage.setItem(LAST_CWD_KEY, cwd)
        setTitle('')
        setDescription('')
        setAgentId(nino?.id ?? '')
        files.reset()
        onOpenChange(false)
        // Select the new issue so the detail pane opens on it (the list row
        // itself arrives via the WS ui:issue frame).
        realtimeStore.selectIssue(issue.id)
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
      title="新建 issue"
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
        <FormField label="标题" htmlFor="new-issue-title" required>
          <Input
            id="new-issue-title"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="一句话说明要做什么"
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                handleSubmit()
              }
            }}
          />
        </FormField>

        <FormField
          label="描述"
          htmlFor="new-issue-description"
          hint="给人看的需求说明（Markdown）；默认不进入 run 的 prompt"
        >
          <Textarea
            id="new-issue-description"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="背景、验收标准、注意事项…"
            rows={6}
            onKeyDown={handleKeyDown}
          />
        </FormField>

        <FormField label="工作目录 (cwd)" htmlFor="new-issue-cwd" hint="该 issue 下的 run 默认在此目录执行">
          <div className="flex items-center gap-2">
            <Input
              id="new-issue-cwd"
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
          <FormField label="默认 Agent" htmlFor="new-issue-agent" hint="留空则交给工作区 agent（Nino）">
            <Select
              id="new-issue-agent"
              aria-label="默认 Agent"
              value={agentIdToSelect(agentId)}
              onValueChange={(v) => {
                agentTouchedRef.current = true
                setAgentId(agentIdFromSelect(v))
              }}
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
            htmlFor="new-issue-context-files"
            hint="run 开始前写入 <cwd>/.nontica/context/；单个 ≤ 1 MiB，最多 20 个"
          >
            <div
              data-testid="new-issue-dropzone"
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
        </div>
      </div>
    </AppDialog>
  )
}
