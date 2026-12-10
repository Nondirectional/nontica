// 项目表单的纯逻辑（12-10-projects-master-detail 从 ProjectDialog 抽出，
// 与 agents/agent-form.ts 对称）：表单状态形状、Project ↔ 表单的双向映射、
// edit 态的 diff。无 JSX，可脱离渲染单测。

import type { UpdateProjectInput } from '../../api/client'
import type { Project } from '../../../../shared/protocol'

export interface ProjectFormState {
  name: string
  rootPath: string
  defaultAgentId: string
  instruction: string
}

export function emptyProjectForm(): ProjectFormState {
  return { name: '', rootPath: '', defaultAgentId: '', instruction: '' }
}

export function formFromProject(project: Project | null): ProjectFormState {
  if (project === null) return emptyProjectForm()
  return {
    name: project.name,
    rootPath: project.root_path,
    defaultAgentId: project.default_agent_id ?? '',
    instruction: project.instruction ?? '',
  }
}

/** Fields whose value differs from the loaded project; '' clears the default
 * agent (UnsetDefaultAgent) when it was set before. context_files is not
 * diffed here — see the `filesTouched` rule in the component. */
export function diffProjectForm(initial: ProjectFormState, current: ProjectFormState): UpdateProjectInput {
  const patch: UpdateProjectInput = {}
  if (current.name.trim() !== initial.name) patch.name = current.name.trim()
  if (current.rootPath.trim() !== initial.rootPath) patch.root_path = current.rootPath.trim()
  if (current.defaultAgentId !== initial.defaultAgentId) patch.default_agent_id = current.defaultAgentId
  if (current.instruction !== initial.instruction) patch.instruction = current.instruction
  return patch
}
