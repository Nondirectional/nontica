// Agents 列表行的纯派生（12-09-agents-master-detail）：排序、项目名 /
// runtime 状态点 / 行悬浮 title。无 JSX，可脱离渲染单测。信息在窄栏截断
// 后靠 title 兜底（PRD R2.2），所以 title 必须携带完整信息。

import type { Agent, Project, Runtime } from '../../../../shared/protocol'
import type { StatusDotState } from '@non/ui'
import { formatRelativeTime } from '../tasks/relative-time'
import { providerLabel } from './model-options'
import {
  providerPermissionLabel,
  runtimeReady,
  runtimeStatusLabel,
} from './runtime-hints'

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
  return runtimeReady(runtime) ? 'on' : 'off'
}

/** 行悬浮 title：完整信息多行列出（名称 / 项目 / 模型 / Thinking /
 * 引擎 / Runtime / 并发 / 更新时间），Codex 注明当前人工 YOLO 权限和
 * 尚未开放的闲时策略，离线或阻塞 runtime 附带原因。 */
export function agentRowTitle(
  agent: Agent,
  projectName: string | null,
  runtime: Runtime | undefined,
): string {
  const provider = providerLabel(agent.provider)
  const permission = providerPermissionLabel(agent.provider)
  const lines = [
    agent.name,
    `项目：${projectName ?? '工作区级'}`,
    `引擎：${provider}`,
    ...(permission === null ? [] : [`权限：${permission}`]),
    `模型：${agent.model ?? '继承 runtime'}`,
    `Thinking：${agent.thinking_level ?? '继承 runtime'}`,
    runtime !== undefined
      ? `Runtime：${runtimeStatusLabel(runtime)}`
      : `Runtime：任意在线 ${provider} runtime`,
    `并发：${agent.max_concurrent_tasks}`,
    `更新于 ${formatRelativeTime(agent.updated_at ?? agent.created_at)}`,
  ]
  return lines.join('\n')
}
