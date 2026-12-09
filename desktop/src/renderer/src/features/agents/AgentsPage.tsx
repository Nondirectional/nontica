// Agent settings page (single column in the shell canvas): PanelHeader with
// the create action, one-line description, scrollable table. Data comes from
// the realtime store (fed by ui:snapshot and ui:agent frames), so a create /
// update done here shows up without a refetch.

import { useMemo, useState } from 'react'
import {
  Badge,
  EmptyState,
  IconPlus,
  IconButton,
  StatusDot,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  IconX,
  TableRow,
  useConfirm,
  useToast,
} from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects, useRuntimes } from '../../store/hooks'
import type { Agent, Project } from '../../../../shared/protocol'
import { formatRelativeTime } from '../tasks/relative-time'
import { PanelHeader } from '../../components/shell/PanelHeader'
import { AgentDialog } from './AgentDialog'
import { runtimeLabel } from './model-options'

export function AgentsPage() {
  const agents = useAgents()
  const runtimes = useRuntimes()
  const projects = useCurrentProjects()
  const toast = useToast()
  const { confirm } = useConfirm()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Agent | null>(null)

  const runtimeById = useMemo(() => new Map(runtimes.map((rt) => [rt.id, rt])), [runtimes])
  // 项目名查表：agent.project_id 只存 id，表格显示项目名；已删除的项目
  // （理论上 ui:agent 重播会先清掉绑定）退化显示 —。
  const projectById = useMemo(() => {
    const map = new Map<string, Project>()
    for (const p of projects) map.set(p.id, p)
    return map
  }, [projects])
  // Workspace agents (server-owned, system_key set) always come first; the
  // rest stay alphabetical. Mirrors the server's ORDER BY, but the list is
  // sorted locally because the store keeps insertion order.
  const sorted = useMemo(
    () =>
      [...agents].sort(
        (a, b) => (b.system_key ? 1 : 0) - (a.system_key ? 1 : 0) || a.name.localeCompare(b.name),
      ),
    [agents],
  )

  const openCreate = (): void => {
    setEditing(null)
    setDialogOpen(true)
  }
  const openEdit = (agent: Agent): void => {
    setEditing(agent)
    setDialogOpen(true)
  }

  // No --force equivalent: an agent with active tasks cannot be deleted
  // (its queued tasks would never be claimed), so the server's 409 is the
  // contract and the message is shown verbatim. The row disappears via the
  // ui:agent_deleted frame, not a local write.
  const remove = (agent: Agent): void => {
    void confirm({
      title: `删除 agent「${agent.name}」？`,
      description: '删除后历史任务仍保留；该 agent 不能再领取新任务。',
      confirmText: '删除',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      getApi()
        .deleteAgent(agent.id)
        .then(() => toast.success('agent 已删除'))
        .catch((err: unknown) => {
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '删除失败')
        })
    })
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PanelHeader
        title="Agents"
        actions={
          <IconButton aria-label="新建 agent" variant="active" size="md" onClick={openCreate}>
            <IconPlus />
          </IconButton>
        }
      />
      <p className="shrink-0 px-4 pt-3 text-xs text-fg-muted">
        每个任务由一个 agent 执行；这里配置它的指令、默认模型、thinking 与运行它的 runtime。
        未指定 agent 的任务会交给工作区 agent。
      </p>

      {sorted.length === 0 ? (
        <div className="flex min-h-0 flex-1 items-center justify-center">
          <EmptyState title="还没有 agent" description="新建一个 agent 后，任务创建时就可以选择它" />
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto px-2 pb-2">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>名称</TableHead>
                <TableHead>项目</TableHead>
                <TableHead>模型</TableHead>
                <TableHead>Thinking</TableHead>
                <TableHead>Runtime</TableHead>
                <TableHead className="text-right">并发</TableHead>
                <TableHead>更新时间</TableHead>
                <TableHead className="w-10" aria-label="操作" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {sorted.map((agent) => {
                const runtime = agent.runtime_id ? runtimeById.get(agent.runtime_id) : undefined
                return (
                  <TableRow
                    key={agent.id}
                    className="cursor-pointer"
                    data-agent-id={agent.id}
                    onClick={() => openEdit(agent)}
                  >
                    <TableCell>
                      <span className="flex items-center gap-2">
                        <span className="font-medium">{agent.name}</span>
                        {agent.system_key && <Badge variant="accent">工作区</Badge>}
                        {agent.skills?.length ? <Badge variant="neutral">skills {agent.skills.length}</Badge> : null}
                        {agent.mcp?.length ? (
                          <Badge variant={agent.mcp_enabled ? 'success' : 'warning'}>
                            MCP {agent.mcp.length}{agent.mcp_enabled ? '' : '（未启用）'}
                          </Badge>
                        ) : null}
                        {agent.mcp_inherit_pi && <Badge variant="success">继承 Pi MCP</Badge>}
                        {agent.extensions_inherit_pi && <Badge variant="success">继承 Pi 扩展</Badge>}
                        {agent.followup_suggestions && <Badge variant="success">后续提问建议</Badge>}
                      </span>
                    </TableCell>
                    <TableCell className="text-fg-muted">
                      {/* 未绑定显示 —（普通的工作区级 agent），不加徽章：
                          「工作区」徽章专指服务端拥有的 Nino。 */}
                      {agent.project_id ? (projectById.get(agent.project_id)?.name ?? '—') : '—'}
                    </TableCell>
                    <TableCell className="text-fg-muted">{agent.model ?? '继承 runtime'}</TableCell>
                    <TableCell className="text-fg-muted">{agent.thinking_level ?? '继承 runtime'}</TableCell>
                    <TableCell>
                      {runtime ? (
                        <span className="flex items-center gap-1.5">
                          <StatusDot
                            state={runtime.status === 'online' ? 'on' : 'off'}
                            label={runtime.status}
                          />
                          {runtimeLabel(runtime)}
                          {runtime.status !== 'online' && <span className="text-fg-muted">（离线）</span>}
                        </span>
                      ) : (
                        <span className="text-fg-muted">任意在线 runtime</span>
                      )}
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{agent.max_concurrent_tasks}</TableCell>
                    <TableCell className="text-fg-muted">
                      {formatRelativeTime(agent.updated_at ?? agent.created_at)}
                    </TableCell>
                    <TableCell>
                      {!agent.system_key && (
                        <IconButton
                          variant="danger"
                          size="sm"
                          aria-label={`删除 agent ${agent.name}`}
                          tooltip="删除"
                          onClick={(e) => {
                            e.stopPropagation()
                            remove(agent)
                          }}
                        >
                          <IconX size={14} />
                        </IconButton>
                      )}
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      )}

      <AgentDialog open={dialogOpen} onOpenChange={setDialogOpen} agent={editing} runtimes={runtimes} />
    </div>
  )
}
