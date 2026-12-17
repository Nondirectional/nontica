// Agents page (master-detail since 12-09-agents-master-detail): the shell's
// SidebarPanel holds the agent list on the left, the right column IS the
// editable AgentForm of the selected agent — no dialog, no table. Data comes
// from the realtime store (ui:snapshot / ui:agent / ui:agent_deleted), so a
// create / update done here shows up without a refetch.
//
// 选择落点：selectedAgentId 存在 realtime store（独立 revision key，选行不
// 会重算 agents 列表）；页面对它做「有效选中」派生——store 里的 id 仍在排
// 序后的列表里就用它，否则回落第一行（派生，不写回 store，否则删除 / 过滤
// 会悄悄移动用户的选择）。applySnapshot（重连对账）不清选择，删除由
// removeAgent 清掉。「正在新建」是页面局部 state（creating），新建态下列表
// 不高亮任何行；创建成功后先把服务端响应 upsertAgent 进 store 再 selectAgent
// （帧未到时列表里已有该行，不会闪回首行——与 WorkspaceSwitcher 的 create →
// upsert locally 同一先例）。删除流程留在页面：confirm → deleteAgent → toast，
// 409 原文透出；行由 ui:agent_deleted 帧移除，不是本地写。

import { useMemo, useState } from 'react'
import type { Agent, Project, Runtime } from '../../../../shared/protocol'
import { Badge, Button, EmptyState, IconPlus, IconButton, StatusDot, useConfirm, useToast } from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import { ApiError, getApi } from '../../api/client'
import { useAgents, useCurrentProjects, useRuntimes, useSelectedAgentId } from '../../store/hooks'
import { realtimeStore } from '../../store/realtime'
import { AgentForm } from './AgentForm'
import { normalizeProvider, providerLabel } from './model-options'
import { agentRowTitle, projectLabel, projectNameOrNull, runtimeDot, sortAgents } from './agent-list'
import { runtimeStatusLabel } from './runtime-hints'

function AgentRow({
  agent,
  projectById,
  runtime,
  selected,
  onSelect,
}: {
  agent: Agent
  projectById: ReadonlyMap<string, Project>
  runtime: Runtime | undefined
  selected: boolean
  onSelect: (id: string) => void
}) {
  const provider = providerLabel(agent.provider)
  // 第二行与 title 的项目文案同源（projectNameOrNull）；title 对 null 渲染
  // 「工作区级」，行内由 projectLabel 给出同一文案。
  const projectName = projectNameOrNull(agent, projectById)
  return (
    <button
      type="button"
      aria-current={selected ? 'true' : undefined}
      data-agent-selected={selected || undefined}
      className={
        '-my-1 flex w-full flex-col items-stretch gap-0.5 rounded-md px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-surface-hover hover:text-fg' +
        (selected ? ' bg-accent-soft text-accent' : '')
      }
      title={agentRowTitle(agent, projectName, runtime)}
      onClick={() => onSelect(agent.id)}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        {/* 名称不写 text-fg：选中态的 text-accent 从行上继承；未选中时
            行默认 text-fg-muted / hover:text-fg 已给出层级。 */}
        <span className="min-w-0 flex-1 truncate text-sm font-medium">{agent.name}</span>
        {agent.system_key && <Badge variant="accent">工作区</Badge>}
      </span>
      <span className="flex min-w-0 items-center gap-1.5">
        <span className="min-w-0 flex-1 truncate">
          {projectLabel(agent, projectById)} · {provider} · {agent.model ?? '继承 runtime'}
        </span>
        {/* 离线与阻塞原因不进窄栏可见文案；title 与 sr-only label 承载语义。 */}
        <StatusDot
          state={runtimeDot(runtime)}
          label={
            runtime !== undefined
              ? runtimeStatusLabel(runtime)
              : `任意在线 ${provider} runtime`
          }
        />
      </span>
    </button>
  )
}

/** 左侧列表：一个 agent 一个 AgentRow；空态文案与右侧一致（带新建按钮
 *  的空态在右侧——窄栏放按钮会挤）。 */
function AgentList({
  agents,
  selectedId,
  projectById,
  runtimeById,
  onSelect,
}: {
  agents: Agent[]
  selectedId: string | null
  projectById: Map<string, Project>
  runtimeById: Map<string, Runtime>
  onSelect: (id: string) => void
}) {
  if (agents.length === 0) {
    // 窄栏不放按钮（会挤）；带「新建 agent」按钮的空态在右侧。
    return <EmptyState title="还没有 agent" />
  }
  return (
    <ul className="divide-y divide-border pb-2 pt-2" aria-label="agent 列表">
      {agents.map((agent) => {
        const runtime = agent.runtime_id ? runtimeById.get(agent.runtime_id) : undefined
        return (
          <li key={agent.id}>
            <AgentRow
              agent={agent}
              projectById={projectById}
              runtime={runtime}
              selected={agent.id === selectedId}
              onSelect={onSelect}
            />
          </li>
        )
      })}
    </ul>
  )
}

export function AgentsPage() {
  const agents = useAgents()
  const runtimes = useRuntimes()
  const projects = useCurrentProjects()
  const storeSelectedId = useSelectedAgentId()
  const toast = useToast()
  const { confirm } = useConfirm()
  const [creating, setCreating] = useState(false)

  const sidebar = useSidebarState('nontica.sidebar.agents')

  const sorted = useMemo(() => sortAgents(agents), [agents])
  const projectById = useMemo(() => {
    const map = new Map<string, Project>()
    for (const p of projects) map.set(p.id, p)
    return map
  }, [projects])
  const runtimeById = useMemo(() => new Map(runtimes.map((rt) => [rt.id, rt])), [runtimes])

  // 有效选中：store 的 id 仍在列表 → 用它；否则回落到排序后的第一行。
  //   派生，不写回 store（否则删除 / 过滤会悄悄移动用户的选择——同
  //   IssuesPage 的规则）。
  const selected = useMemo(() => {
    const found = storeSelectedId !== null ? sorted.find((a) => a.id === storeSelectedId) : undefined
    return found ?? sorted[0] ?? null
  }, [sorted, storeSelectedId])

  const startCreate = (): void => {
    setCreating(true)
  }

  // create 与 edit 共用：选中到刚保存的那一行。create 必须先 upsertAgent——
  // ui:agent 帧未到的窗口期里 sorted 还没有这行，先 select 会闪回第一行。
  const handleSaved = (agent: Agent): void => {
    setCreating(false)
    realtimeStore.upsertAgent(agent)
    realtimeStore.selectAgent(agent.id)
  }

  const selectRow = (id: string): void => {
    setCreating(false)
    realtimeStore.selectAgent(id)
  }

  // 删除流程归页面（表单头部只是按钮）：确认弹窗文案与 409 原文处理不变。
  // 返回请求的 Promise，表单用它维持删除按钮的禁用态（局部于该表单，
  // 切行重挂载后不影响别的行）。取消确认时 Promise 立即落定。行由
  // ui:agent_deleted 帧移除（removeAgent 顺带清选中），不是本地写。
  const remove = (agent: Agent): Promise<void> => {
    return confirm({
      title: `删除 agent「${agent.name}」？`,
      description: '删除后历史任务仍保留；该 agent 不能再领取新任务。',
      confirmText: '删除',
      danger: true,
    }).then((ok) => {
      if (!ok) return
      return getApi()
        .deleteAgent(agent.id)
        .then(() => toast.success('agent 已删除'))
        .catch((err: unknown) => {
          // 无 --force 等价物：有活跃任务的 agent 删不掉（排队任务无人领取），
          // 服务端 409 就是契约，原文透出。
          toast.error(err instanceof ApiError ? err.message : err instanceof Error ? err.message : '删除失败')
        })
    })
  }

  const newAgentAction = (
    <IconButton aria-label="新建 agent" variant="active" size="md" onClick={startCreate}>
      <IconPlus />
    </IconButton>
  )

  return (
    <>
      <SidebarPanel state={sidebar} title="Agents" actions={newAgentAction}>
        <AgentList
          agents={sorted}
          // 新建态：列表不高亮任何行，与右侧「新建 agent」互相印证。
          selectedId={creating ? null : selected?.id ?? null}
          projectById={projectById}
          runtimeById={runtimeById}
          onSelect={selectRow}
        />
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="Agents" actions={newAgentAction} />}
        {creating ? (
          <AgentForm key="new" mode="create" agent={null} runtimes={runtimes} onSaved={handleSaved} onCancel={() => setCreating(false)} />
        ) : selected !== null ? (
          // 外部切换 provider 时重挂载以丢弃旧引擎草稿；同 provider 的 WS
          // 更新保持实例，让用户正在编辑的字段不被冲掉。
          <AgentForm
            key={`${selected.id}:${normalizeProvider(selected.provider)}`}
            mode="edit"
            agent={selected}
            runtimes={runtimes}
            onSaved={handleSaved}
            onDelete={remove}
          />
        ) : (
          <div className="flex min-h-0 flex-1 items-center justify-center">
            <EmptyState
              title="还没有 agent"
              description="新建一个 agent 后，任务创建时就可以选择它"
              action={
                <Button variant="primary" size="sm" onClick={startCreate}>
                  <IconPlus size={14} />
                  新建 agent
                </Button>
              }
            />
          </div>
        )}
      </div>
    </>
  )
}
