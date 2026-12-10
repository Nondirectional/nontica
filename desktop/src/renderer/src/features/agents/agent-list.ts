// Agents 列表行的纯派生（12-09-agents-master-detail）：排序、项目名 /
// runtime 状态点 / 行悬浮 title。无 JSX，可脱离渲染单测。信息在窄栏截断
// 后靠 title 兜底（PRD R2.2），所以 title 必须携带完整信息。

import type { Agent, Project, Runtime } from '../../../../shared/protocol'
import type { StatusDotState } from '@non/ui'
import { formatRelativeTime } from '../tasks/relative-time'
import { runtimeLabel } from './model-options'

/** 工作区 agent（system_key）置顶，其余按名称 localeCompare——镜像服务端
 * 的 ORDER BY，但列表在本地排序，因为 store 只保留插入顺序。 */
export function sortAgents(agents: Agent[]): Agent[] {
  return [...agents].sort(
    (a, b) => (b.system_key ? 1 : 0) - (a.system_key ? 1 : 0) || a.name.localeCompare(b.name),
  )
}

/** 绑定 → 项目名；项目已删但 ui:agent 重播未到的窗口期 → '—'；未绑定
 *  → null（调用方自己决定文案：行内写「工作区级」，title 同理）。 */
export function projectNameOrNull(agent: Agent, projectById: ReadonlyMap<string, Project>): string | null {
  if (!agent.project_id) return null
  return projectById.get(agent.project_id)?.name ?? '—'
}

/** 列表第二行的项目名：同 projectNameOrNull，未绑定 → 工作区级。 */
export function projectLabel(agent: Agent, projectById: ReadonlyMap<string, Project>): string {
  return projectNameOrNull(agent, projectById) ?? '工作区级'
}

/** 第二行右端的 runtime 状态点：未绑定 → unknown（空心），绑定 → 在线 on
 * / 其他 off。 */
export function runtimeDot(runtime: Runtime | undefined): StatusDotState {
  if (runtime === undefined) return 'unknown'
  return runtime.status === 'online' ? 'on' : 'off'
}

/** 行悬浮 title：完整信息多行列出（名称 / 项目 / 模型 / Thinking /
 * Runtime / 并发 / 更新时间），离线 runtime 加「（离线）」标注。 */
export function agentRowTitle(
  agent: Agent,
  projectName: string | null,
  runtime: Runtime | undefined,
): string {
  const lines = [
    agent.name,
    `项目：${projectName ?? '工作区级'}`,
    `模型：${agent.model ?? '继承 runtime'}`,
    `Thinking：${agent.thinking_level ?? '继承 runtime'}`,
    runtime !== undefined
      ? `Runtime：${runtimeLabel(runtime)}${runtime.status !== 'online' ? '（离线）' : ''}`
      : 'Runtime：任意在线 runtime',
    `并发：${agent.max_concurrent_tasks}`,
    `更新于 ${formatRelativeTime(agent.updated_at ?? agent.created_at)}`,
  ]
  return lines.join('\n')
}
