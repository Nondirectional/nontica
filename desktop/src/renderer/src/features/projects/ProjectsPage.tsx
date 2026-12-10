// Projects page (master-detail since 12-10-projects-master-detail): the
// shell's SidebarPanel holds the project list on the left, the right column
// IS the editable ProjectForm of the selected project — no dialog, no table.
// Data comes from the realtime store (ui:snapshot / ui:project /
// ui:project_deleted, filtered to the current workspace), so a create /
// update done here shows up without a refetch.
//
// 选择落点：selectedProjectId 存在 realtime store（独立 revision key，选行不
// 会重算 projects 列表）；页面对它做「有效选中」派生——store 里的 id 仍在当
// 前工作区列表里就用它，否则回落第一行（派生，不写回 store，否则删除 /
// 过滤会悄悄移动用户的选择）。applySnapshot（重连对账）不清选择，删除由
// removeProject 清掉。「正在新建」是页面局部 state（creating），新建态下列表
// 不高亮任何行；创建成功后先把服务端响应 upsertProject 进 store 再
// selectProject（帧未到时列表里已有该行，不会闪回首行——与 AgentsPage /
// WorkspaceSwitcher 的 create → upsert locally 同一先例）。删除流程留在页面：
// confirm → deleteProject → toast，409 原文透出；行由 ui:project_deleted 帧
// 移除，不是本地写。

import { useMemo, useState } from 'react'
import type { Agent, Project } from '../../../../shared/protocol'
import { Badge, Button, EmptyState, IconPlus, IconButton, useConfirm, useToast } from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects, useSelectedProjectId } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { ProjectForm } from './ProjectForm'
import { defaultAgentLabel, projectRowTitle } from './project-list'

function ProjectRow({
  project,
  defaultAgent,
  selected,
  onSelect,
}: {
  project: Project
  defaultAgent: string
  selected: boolean
  onSelect: (id: string) => void
}) {
  return (
    <button
      type="button"
      aria-current={selected ? 'true' : undefined}
      data-project-selected={selected || undefined}
      className={
        '-my-1 flex w-full flex-col items-stretch gap-0.5 rounded-md px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-surface-hover hover:text-fg' +
        (selected ? ' bg-accent-soft text-accent' : '')
      }
      title={projectRowTitle(project, defaultAgent)}
      onClick={() => onSelect(project.id)}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        {/* 名称不写 text-fg：选中态的 text-accent 从行上继承；未选中时
            行默认 text-fg-muted / hover:text-fg 已给出层级。 */}
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{project.name}</span>
        {project.instruction !== '' && <Badge variant="neutral">指令</Badge>}
      </span>
      {/* 第二行直接是根目录（等宽、截断）；完整信息在 title。项目没有
          runtime 那样的在线语义，所以行尾不放状态点（PRD D2）。 */}
      <span className="block min-w-0 truncate font-mono">{project.root_path}</span>
    </button>
  )
}

/** 左侧列表：一个项目一个 ProjectRow；空态文案与右侧一致（带新建按钮
 *  的空态在右侧——窄栏放按钮会挤）。 */
function ProjectList({
  projects,
  selectedId,
  agentById,
  onSelect,
}: {
  projects: Project[]
  selectedId: string | null
  agentById: ReadonlyMap<string, Agent>
  onSelect: (id: string) => void
}) {
  if (projects.length === 0) {
    // 窄栏不放按钮（会挤）；带「新建第一个项目」按钮的空态在右侧。
    return <EmptyState title="还没有项目" />
  }
  return (
    <ul className="divide-y divide-border pb-2 pt-2" aria-label="项目 列表">
      {projects.map((project) => (
        <li key={project.id}>
          <ProjectRow
            project={project}
            defaultAgent={defaultAgentLabel(project, agentById)}
            selected={project.id === selectedId}
            onSelect={onSelect}
          />
        </li>
      ))}
    </ul>
  )
}

export function ProjectsPage() {
  const projects = useCurrentProjects()
  const agents = useAgents()
  const storeSelectedId = useSelectedProjectId()
  const toast = useToast()
  const { confirm } = useConfirm()
  const [creating, setCreating] = useState(false)

  const sidebar = useSidebarState('nontica.sidebar.projects')

  const agentById = useMemo(() => new Map(agents.map((a) => [a.id, a])), [agents])

  // 有效选中：store 的 id 仍在列表 → 用它；否则回落到第一行（顺序来自
  //   store 的 sortProjects：created_at 倒序）。派生，不写回 store。
  const selected = useMemo(() => {
    const found = storeSelectedId !== null ? projects.find((p) => p.id === storeSelectedId) : undefined
    return found ?? projects[0] ?? null
  }, [projects, storeSelectedId])

  const startCreate = (): void => {
    setCreating(true)
  }

  // create 与 edit 共用：选中到刚保存的那一行。create 必须先 upsertProject——
  // ui:project 帧未到的窗口期里 projects 还没有这行，先 select 会闪回第一行。
  // edit 也 upsert：keyed 表单从 prop 取初值，store 里不换新对象的话
  // 「保存后切走再切回」会基于旧基线算 diff（PRD D4）。
  const handleSaved = (project: Project): void => {
    setCreating(false)
    realtimeStore.upsertProject(project)
    realtimeStore.selectProject(project.id)
  }

  const selectRow = (id: string): void => {
    setCreating(false)
    realtimeStore.selectProject(id)
  }

  // 删除流程归页面（表单头部只是按钮）：确认弹窗文案与 409 原文处理不变。
  // 返回请求的 Promise，表单用它维持删除按钮的禁用态（局部于该表单，
  // 切行重挂载后不影响别的行）。取消确认时 Promise 立即落定。行由
  // ui:project_deleted 帧移除（removeProject 顺带清选中），不是本地写。
  const remove = (project: Project): Promise<void> => {
    return confirm({
      title: `删除项目「${project.name}」？`,
      description: '将级联删除其下的所有任务与 issue，不可恢复。',
      confirmText: '删除',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      return getApi()
        .deleteProject(project.id)
        .then(() => toast.success('项目已删除'))
        .catch((err: unknown) => {
          // 有活跃任务的项目删不掉，服务端 409 就是契约，原文透出。
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '删除失败')
        })
    })
  }

  const newProjectAction = (
    <IconButton aria-label="新建项目" variant="active" size="md" onClick={startCreate}>
      <IconPlus />
    </IconButton>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="项目" actions={newProjectAction}>
        <ProjectList
          projects={projects}
          // 新建态：列表不高亮任何行，与右侧「新建项目」互相印证。
          selectedId={creating ? null : selected?.id ?? null}
          agentById={agentById}
          onSelect={selectRow}
        />
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="项目" actions={newProjectAction} />}
        {creating ? (
          <ProjectForm key="new" mode="create" project={null} onSaved={handleSaved} onCancel={() => setCreating(false)} />
        ) : selected !== null ? (
          <ProjectForm
            key={selected.id}
            mode="edit"
            project={selected}
            onSaved={handleSaved}
            onDelete={remove}
          />
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <EmptyState
              title="还没有项目"
              description="新建一个项目后，任务与 issue 创建时就可以选择它"
              action={
                <Button variant="primary" size="sm" onClick={startCreate}>
                  <IconPlus size={14} />
                  新建第一个项目
                </Button>
              }
            />
          </div>
        )}
      </div>
    </>
  )
}
