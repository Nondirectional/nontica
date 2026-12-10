// Projects page (R8): the one remaining single-column table page (the Agents
// page became master-detail in 12-09-agents-master-detail) — name, root
// path, default agent, context-file count, updated time; create / edit via
// ProjectDialog, delete with confirm (409 while tasks are active is toasted
// verbatim). Data comes from the realtime store (global ui:project frames,
// filtered to the current workspace), so a save shows up without a refetch.

import { useMemo, useState } from 'react'
import {
  Badge,
  Button,
  Disclosure,
  EmptyState,
  IconPlus,
  IconButton,
  IconX,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  useConfirm,
  useToast,
} from '@non/ui'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects } from '../../store/hooks'
import type { Project } from '../../../../shared/protocol'
import { formatRelativeTime } from '../tasks/relative-time'
import { PanelHeader } from '../../components/shell/PanelHeader'
import { ProjectDialog } from './ProjectDialog'

export function ProjectsPage() {
  const projects = useCurrentProjects()
  const agents = useAgents()
  const toast = useToast()
  const { confirm } = useConfirm()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Project | null>(null)

  const agentName = useMemo(() => {
    const byId = new Map(agents.map((a) => [a.id, a.name]))
    return (id: string | null | undefined): string | null => (id ? (byId.get(id) ?? null) : null)
  }, [agents])

  const openCreate = (): void => {
    setEditing(null)
    setDialogOpen(true)
  }
  const openEdit = (project: Project): void => {
    setEditing(project)
    setDialogOpen(true)
  }

  // Same guarded-cascade contract as agents: active tasks block the delete
  // with 409 and its message is shown verbatim; the row disappears via the
  // ui:project_deleted frame, not a local write.
  const remove = (project: Project): void => {
    void confirm({
      title: `删除项目「${project.name}」？`,
      description: '将级联删除其下的所有任务与 issue，不可恢复。',
      confirmText: '删除',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      getApi()
        .deleteProject(project.id)
        .then(() => toast.success('项目已删除'))
        .catch((err: unknown) => {
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '删除失败')
        })
    })
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PanelHeader
        title="项目"
        actions={
          <IconButton aria-label="新建项目" variant="active" size="md" onClick={openCreate}>
            <IconPlus />
          </IconButton>
        }
      />
      <p className="shrink-0 px-4 pt-3 text-xs text-fg-muted">
        项目是 workspace 下的一个代码目录：任务与 issue 必须归属一个项目，工作目录
        （cwd）由项目的根目录派生；项目级指令与上下文文件会注入它的每个任务。
      </p>

      {projects.length === 0 ? (
        <div className="flex min-h-0 flex-1 items-center justify-center">
          <EmptyState
            title="还没有项目"
            description="新建一个项目后，任务与 issue 创建时就可以选择它"
            action={
              <Button variant="primary" size="sm" onClick={openCreate}>
                <IconPlus size={14} />
                新建第一个项目
              </Button>
            }
          />
        </div>
      ) : (
        <div className="min-h-0 flex-1 overflow-auto px-2 pb-2">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>名称</TableHead>
                <TableHead>根目录</TableHead>
                <TableHead>默认 Agent</TableHead>
                <TableHead className="text-right">上下文文件</TableHead>
                <TableHead>更新时间</TableHead>
                <TableHead className="w-10" aria-label="操作" />
              </TableRow>
            </TableHeader>
            <TableBody>
              {projects.map((project) => {
                const agent = agentName(project.default_agent_id)
                return (
                  <TableRow
                    key={project.id}
                    className="cursor-pointer"
                    data-project-id={project.id}
                    onClick={() => openEdit(project)}
                  >
                    <TableCell>
                      <span className="flex items-center gap-2">
                        <span className="font-medium">{project.name}</span>
                        {project.instruction !== '' && <Badge variant="neutral">指令</Badge>}
                      </span>
                    </TableCell>
                    <TableCell className="max-w-64 truncate font-mono text-xs text-fg-muted" title={project.root_path}>
                      {project.root_path}
                    </TableCell>
                    <TableCell className="text-fg-muted">{agent ?? '工作区 agent'}</TableCell>
                    <TableCell className="text-right tabular-nums">{project.context_files?.length ?? 0}</TableCell>
                    <TableCell className="text-fg-muted">{formatRelativeTime(project.updated_at)}</TableCell>
                    <TableCell>
                      <IconButton
                        variant="danger"
                        size="sm"
                        aria-label={`删除项目 ${project.name}`}
                        tooltip="删除"
                        onClick={(e) => {
                          e.stopPropagation()
                          remove(project)
                        }}
                      >
                        <IconX size={14} />
                      </IconButton>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      )}

      {/* Instruction preview across the list: the read-only Disclosure appears
          under the table when at least one project carries one. */}
      {projects.some((p) => p.instruction !== '') && (
        <div className="shrink-0 space-y-1 border-t border-border px-4 py-3">
          {projects
            .filter((p) => p.instruction !== '')
            .map((p) => (
              <Disclosure key={p.id} summary={`指令：${p.name}`} variant="plain">
                <pre className="max-h-40 overflow-auto whitespace-pre-wrap text-xs text-fg-muted">{p.instruction}</pre>
              </Disclosure>
            ))}
        </div>
      )}

      <ProjectDialog open={dialogOpen} onOpenChange={setDialogOpen} project={editing} />
    </div>
  )
}
