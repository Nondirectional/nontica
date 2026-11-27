// Agent settings page: table of agents + create / edit dialog. Data comes
// from the realtime store (fed by ui:snapshot and ui:agent frames), so a
// create / update done here shows up without a refetch.

import { useMemo, useState } from 'react'
import { Badge, Button, EmptyState, StatusDot, Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@non/ui'
import { useAgents, useRuntimes } from '../../store/hooks'
import type { Agent, Runtime } from '../../../../shared/protocol'
import { formatRelativeTime } from '../tasks/relative-time'
import { AgentDialog } from './AgentDialog'

export function AgentsPage() {
  const agents = useAgents()
  const runtimes = useRuntimes()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Agent | null>(null)

  const runtimeById = useMemo(() => new Map(runtimes.map((rt) => [rt.id, rt])), [runtimes])
  const sorted = useMemo(() => [...agents].sort((a, b) => a.name.localeCompare(b.name)), [agents])

  const openCreate = (): void => {
    setEditing(null)
    setDialogOpen(true)
  }
  const openEdit = (agent: Agent): void => {
    setEditing(agent)
    setDialogOpen(true)
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-base font-semibold">Agents</h2>
          <p className="text-sm text-fg-muted">
            每个任务由一个 agent 执行；这里配置它的指令、默认模型、thinking 与运行它的 runtime。
          </p>
        </div>
        <Button variant="primary" size="sm" onClick={openCreate}>
          新建 agent
        </Button>
      </div>

      {sorted.length === 0 ? (
        <EmptyState title="还没有 agent" description="新建一个 agent 后，任务创建时就可以选择它" />
      ) : (
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>名称</TableHead>
              <TableHead>模型</TableHead>
              <TableHead>Thinking</TableHead>
              <TableHead>Runtime</TableHead>
              <TableHead className="text-right">并发</TableHead>
              <TableHead>更新时间</TableHead>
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
                      {agent.name === 'default' && <Badge variant="accent">默认</Badge>}
                    </span>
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
                        {runtime.device_name ?? runtime.id.slice(0, 8)}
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
                </TableRow>
              )
            })}
          </TableBody>
        </Table>
      )}

      <AgentDialog open={dialogOpen} onOpenChange={setDialogOpen} agent={editing} runtimes={runtimes} />
    </div>
  )
}

export function runtimeLabel(runtime: Runtime): string {
  return runtime.device_name ?? runtime.id.slice(0, 8)
}
