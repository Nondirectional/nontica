// project-list 纯函数单测：默认 agent 名三态、行 title 的完整信息。

import { describe, expect, it } from 'vitest'
import type { Agent, Project } from '../../../../shared/protocol'
import { defaultAgentLabel, projectRowTitle } from './project-list'

const WID = '11111111-1111-4111-8111-111111111111'

function project(over: Partial<Project> = {}): Project {
  return {
    id: 'p-1',
    workspace_id: WID,
    name: 'shop',
    root_path: '/work/shop',
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

const agent = (id: string, name: string): Agent => ({
  id,
  workspace_id: WID,
  name,
  provider: 'pi',
  max_concurrent_tasks: 1,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-11-28T00:00:00Z',
})

const agentById = new Map([['a-1', agent('a-1', 'reviewer')]])

describe('defaultAgentLabel', () => {
  it('unspecified (null / undefined / "") → 工作区 agent', () => {
    expect(defaultAgentLabel(project({ default_agent_id: null }), agentById)).toBe('工作区 agent')
    const { default_agent_id: _dropped, ...withoutKey } = project()
    expect(defaultAgentLabel(withoutKey as Project, agentById)).toBe('工作区 agent')
    expect(defaultAgentLabel(project({ default_agent_id: '' }), agentById)).toBe('工作区 agent')
  })

  it('set → the agent name', () => {
    expect(defaultAgentLabel(project({ default_agent_id: 'a-1' }), agentById)).toBe('reviewer')
  })

  it('set but the agent row is missing → — (deleted before the ui:agent replay lands)', () => {
    expect(defaultAgentLabel(project({ default_agent_id: 'a-gone' }), agentById)).toBe('—')
  })
})

describe('projectRowTitle', () => {
  it('carries every field across multiple lines', () => {
    const title = projectRowTitle(
      project({
        default_agent_id: 'a-1',
        instruction: '先跑测试',
        context_files: [
          { path: 'docs/a.md', size: 3 },
          { path: 'docs/b.md', size: 4 },
        ],
      }),
      'reviewer',
    )
    const lines = title.split('\n')
    expect(lines[0]).toBe('shop')
    expect(lines[1]).toBe('根目录：/work/shop')
    expect(lines[2]).toBe('默认 Agent：reviewer')
    expect(lines[3]).toBe('指令：有')
    expect(lines[4]).toBe('上下文文件：2 个')
    expect(lines[5]).toMatch(/^更新于 /)
  })

  it('reads 无 / 0 个 and 工作区 agent for a bare project', () => {
    const lines = projectRowTitle(project(), '工作区 agent').split('\n')
    expect(lines[2]).toBe('默认 Agent：工作区 agent')
    expect(lines[3]).toBe('指令：无')
    expect(lines[4]).toBe('上下文文件：0 个')
  })
})
