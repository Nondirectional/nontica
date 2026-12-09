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
import type { Agent } from '../../../../shared/protocol'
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
  // 用户手动选过的项目（'' = 还没手选过）。选了绑定项目的 agent 后项目会被
  // 自动带出，切回未绑定 agent 时项目字段要回到用户原来的选择，而不是停在
  // agent 带出的项目（AC12）——manualProjectId 保留那份「用户意图」。
  const [manualProjectId, setManualProjectId] = useState('')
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
        // 手选记忆属于上一次表单；不重置会让下次「选绑定 agent → 切回」恢复到
        // 上一次会话的手选值，而不是本次的缺省。
        setManualProjectId('')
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
  // 当前选中 agent 是否绑定了项目（选「不指定」时为 null）。绑定时项目字段
  // 的值就是它带出来的，hint 提示用户对话将落在该项目下。
  const selectedAgent = agentId === '' ? null : (agents.find((a) => a.id === agentId) ?? null)
  const agentCarriedProject = selectedAgent?.project_id ?? null
  const projectFromAgent = agentCarriedProject !== null && projectId === agentCarriedProject
  // agent 选项文案：绑定了项目的 agent 显示「名称 · 项目名」，让用户在下拉里
  // 就知道选它会落在哪个项目。项目名查不到（已删除 / 未加载）时退化用 id。
  const agentLabel = (agent: Agent): string => {
    if (!agent.project_id) return agent.name
    const projectName = projects.find((p) => p.id === agent.project_id)?.name ?? agent.project_id
    return `${agent.name} · ${projectName}`
  }

  /** 用户切换 Agent：绑定了项目的 agent 把项目带出；未绑定 / Nino 则回到
   * 用户手选的项目或原缺省（首个项目，否则工作区对话）。 */
  const handleAgentChange = (v: string): void => {
    const id = agentIdFromSelect(v)
    setAgentId(id)
    const picked = agents.find((a) => a.id === id)
    if (picked?.project_id) {
      setProjectId(picked.project_id)
      return
    }
    setProjectId(manualProjectId !== '' ? manualProjectId : projects[0]?.id ?? WORKSPACE_LEVEL)
  }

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
              : projectFromAgent && selectedAgent
                ? `已由 agent「${selectedAgent.name}」带出；对话将在该项目下进行`
                : project
                  ? `对话在 ${project.root_path} 下进行`
                  : '选择项目，或选「工作区对话」'
          }
        >
          <Select
            id="new-conversation-project"
            aria-label="项目"
            value={projectId === '' ? WORKSPACE_LEVEL : projectId}
            onValueChange={(v) => {
              const next = v === WORKSPACE_LEVEL ? WORKSPACE_LEVEL : v
              setProjectId(next)
              // 记住手选结果，agent 带出的项目被切走后能恢复到它。
              setManualProjectId(next)
            }}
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
            onValueChange={handleAgentChange}
            placeholder="不指定"
          >
            <SelectItem value={NO_AGENT}>不指定</SelectItem>
            {agents.map((agent) => (
              <SelectItem key={agent.id} value={agent.id}>
                {agentLabel(agent)}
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
