// New conversation dialog: project (optional since 11-30 — a project-less
// conversation runs at the workspace level, which is how a workspace with no
// project yet talks to its agent) + agent (optional; default = the project's
// default agent, else the workspace agent). Title is optional — the first
// message auto-titles the conversation. The created row arrives via the WS
// ui:conversation push; we also select it so the chat pane opens.

import { useEffect, useState } from 'react'
import { AppDialog, Button, FormField, Input, Select, SelectItem } from '@non/ui'
import { useToast } from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { NO_AGENT, agentIdFromSelect, agentIdToSelect } from '../agent-select'
/** Sentinel for the "no project" option: `@non/ui` Select swallows '' (same
 * reason as NO_AGENT / NO_PROJECT), so the workspace-level choice needs a
 * non-empty value that maps back to project_id null on submit. */
const WORKSPACE_LEVEL = '__workspace_level__'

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

  // Default to the first project whenever the dialog opens; a workspace
  // without any project defaults to the workspace-level option, so the
  // create button is reachable on a fresh workspace.
  useEffect(() => {
    if (!open) return
    if (projectId !== '') return
    setProjectId(projects.length > 0 ? projects[0].id : WORKSPACE_LEVEL)
  }, [open, projectId, projects])

  const handleSubmit = (): void => {
    if (submitting) return
    const projectIdToSend = projectId === WORKSPACE_LEVEL ? null : (projects.find((p) => p.id === projectId)?.id ?? null)
    // null = project-less (workspace-level) conversation, a valid choice —
    // not an error. The only invalid state is an uninitialised select.
    if (projectId === '') {
      toast.warning('请选择项目')
      return
    }
    setSubmitting(true)
    getApi()
      .createConversation({
        project_id: projectIdToSend,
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
  const workspaceLevel = projectId === WORKSPACE_LEVEL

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
        <FormField
          label="项目"
          htmlFor="new-conversation-project"
          hint={
            workspaceLevel
              ? '工作区对话不属于任何项目，在 workspace 默认目录下进行；可以在这里让 Agent 帮你建第一个项目'
              : project
                ? `对话在 ${project.root_path} 下进行`
                : '选择项目，或选「工作区对话」'
          }
        >
          <Select
            id="new-conversation-project"
            aria-label="项目"
            value={projectId === '' ? WORKSPACE_LEVEL : projectId}
            onValueChange={(v) => setProjectId(v === WORKSPACE_LEVEL ? WORKSPACE_LEVEL : v)}
            placeholder="选择项目"
          >
            <SelectItem value={WORKSPACE_LEVEL}>工作区对话（不选项目）</SelectItem>
            {projects.map((p) => (
              <SelectItem key={p.id} value={p.id}>
                {p.name}
              </SelectItem>
            ))}
          </Select>
        </FormField>
        <FormField label="Agent" htmlFor="new-conversation-agent" hint="留空 = 项目默认 Agent（工作区对话则直接用工作区 Agent Nino）">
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
