// Projects 列表行的纯派生（12-10-projects-master-detail）：默认 agent 名、
// 行悬浮 title。无 JSX，可脱离渲染单测——与 agents/agent-list.ts 同构。
// 信息在窄栏截断后靠 title 兜底（PRD R2.3），所以 title 必须携带完整信息。
//
// 项目没有 runtime 那样的在线 / 离线语义，所以这里**没有**状态点派生
// （PRD D2）：第二行直接显示根目录。排序沿用 store 的 sortProjects
// （created_at 倒序），页面不再本地排序（PRD D5）。

import type { Agent, Project } from '../../../../shared/protocol'
import { formatRelativeTime } from '../tasks/relative-time'

/** 未指定默认 agent → '工作区 agent'；指定但 agent 行不在 store（已删，
 *  服务端 clear-on-delete 前的 ui:agent 重播窗口期）→ '—'；否则 agent 名。
 *  行内与 title 同源。 */
export function defaultAgentLabel(project: Project, agentById: ReadonlyMap<string, Agent>): string {
  const id = project.default_agent_id
  if (!id) return '工作区 agent'
  return agentById.get(id)?.name ?? '—'
}

/** 行悬浮 title：名称 / 根目录 / 默认 Agent / 指令 / 上下文文件数 / 更新时间
 *  多行列出。 */
export function projectRowTitle(project: Project, defaultAgent: string): string {
  const lines = [
    project.name,
    `根目录：${project.root_path}`,
    `默认 Agent：${defaultAgent}`,
    `指令：${project.instruction !== '' ? '有' : '无'}`,
    `上下文文件：${project.context_files?.length ?? 0} 个`,
    `更新于 ${formatRelativeTime(project.updated_at)}`,
  ]
  return lines.join('\n')
}
