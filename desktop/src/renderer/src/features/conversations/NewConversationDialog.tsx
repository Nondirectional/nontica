// New conversation dialog: project (required) + agent (optional; default =
// the project's default agent, else the workspace agent). Title is optional —
// the first message auto-titles the conversation. The created row arrives via
// the WS ui:conversation push; we also select it so the chat pane opens.

import { useEffect, useState } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem } from '@non/ui'
import { useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
import { NO_PROJECT } from '../tasks/NewTaskDialog'

interface NewConversationDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function NewConversationDialog({ open, onOpenChange }: NewConversationDialogProps) {
  const toast = useToast()
  const agents = useAgents()
  const projects = useCurrentProjects()
  const [title, setTitle] = useState('')
  const [projectId, setProjectId] = useState('')
  const [agentId, setAgentId] = useState('')
  const [submitting, setSubmitting] = useState(false)

  // Default to the first project whenever the dialog opens (required field).
  useEffect(() => {
    if (!open) return
    if (projectId === '' && projects.length > 0) setProjectId(projects[0].id)
  }, [open, projectId, projects])

  const handleSubmit = (): void => {
    if (submitting) return
    const project = projects.find((p) => p.id === projectId) ?? null
    if (project === null) {
      toast.warning('请选择项目')
      return
    }
    setSubmitting(true)
    getApi()
      .createConversation({
        project_id: project.id,
        agent_id: agentId,
        title: title.trim(),
      })
      .then((conversation) => {
        toast.success('对话已创建')
        setTitle('')
        setAgentId('')
        onOpenChange(false)
        realtimeStore.selectConversation(conversation.id)
      })
      .catch((err: unknown) => {
        toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '创建失败')
      })
      .finally(() => setSubmitting(false))
  }

  const project = projects.find((p) => p.id === projectId) ?? null

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title="新建对话"
      footer={
        <div className="flex items-center justify-between">
          <span className="text-xs text-fg-subtle">Esc 关闭</span>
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
        <FormField label="项目" htmlFor="new-conversation-project" required hint={project ? `对话在 ${project.root_path} 下进行` : '先在「项目」页创建一个项目'}>
          <Select
            id="new-conversation-project"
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
        <FormField label="Agent" htmlFor="new-conversation-agent" hint="留空 = 项目默认 Agent，否则工作区 Agent（Nino）">
          <Select
            id="new-conversation-agent"
            aria-label="Agent"
            value={agentIdToSelect(agentId)}
            onValueChange={(v) => setAgentId(agentIdFromSelect(v))}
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
        <FormField label="标题（可选）" htmlFor="new-conversation-title" hint="留空则用第一条消息自动命名">
          <Input
            id="new-conversation-title"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="例如：梳理登录流程"
            onKeyDown={(e) => {
              if (e.key === 'Enter') {
                e.preventDefault()
                handleSubmit()
              }
            }}
          />
        </FormField>
      </div>
    </AppDialog>
  )
}
