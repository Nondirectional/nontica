// agent-list 纯函数单测：排序（工作区 agent 置顶 + 名称序）、项目名三态、
// runtime 状态点三态、行 title 的完整信息与离线标注。

import { describe, expect, it } from 'vitest'
import type { Agent, Project, Runtime } from '../../../../shared/protocol'
import { agentRowTitle, projectLabel, runtimeDot, sortAgents } from './agent-list'

const WID = '11111111-1111-4111-8111-111111111111'

function agent(over: Partial<Agent> = {}): Agent {
  return {
    id: 'a-1',
    workspace_id: WID,
    name: 'reviewer',
    provider: 'pi',
    max_concurrent_tasks: 1,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

const rt = (status: string): Runtime => ({
  id: 'rt-1',
  daemon_id: 'd-1',
  provider: 'pi',
  device_name: 'macbook',
  status,
  max_concurrent_tasks: 2,
  created_at: '2026-11-28T00:00:00Z',
})

const project = (id: string, name: string): Project => ({
  id,
  workspace_id: WID,
  name,
  root_path: `/work/${id}`,
  default_agent_id: null,
  instruction: '',
  created_at: '2026-11-28T00:00:00Z',
  updated_at: '2026-11-28T00:00:00Z',
})

describe('sortAgents', () => {
  it('pins workspace agents to the top, then alphabetical by name', () => {
    const sorted = sortAgents([
      agent({ id: 'a-z', name: 'zzz' }),
      agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' }),
      agent({ id: 'a-a', name: 'aaa' }),
    ])
    expect(sorted.map((a) => a.id)).toEqual(['a-nino', 'a-a', 'a-z'])
  })

  it('does not mutate the input', () => {
    const input = [agent({ id: 'b', name: 'b' }), agent({ id: 'a', name: 'a' })]
    sortAgents(input)
    expect(input.map((a) => a.id)).toEqual(['b', 'a'])
  })
})

describe('projectLabel', () => {
  const byId = new Map([
    ['p-1', project('p-1', 'shop')],
    ['p-gone', project('p-gone', 'deleted')], // 不在传入的 map 里才叫查不到；这里单独测
  ])

  it('bound → project name', () => {
    expect(projectLabel(agent({ project_id: 'p-1' }), byId)).toBe('shop')
  })

  it('unbound → 工作区级 (undefined / null / "")', () => {
    expect(projectLabel(agent(), byId)).toBe('工作区级')
    expect(projectLabel(agent({ project_id: null }), byId)).toBe('工作区级')
    expect(projectLabel(agent({ project_id: '' }), byId)).toBe('工作区级')
  })

  it('bound but the project row is missing → — (deleted before the ui:agent replay lands)', () => {
    expect(projectLabel(agent({ project_id: 'p-gone' }), new Map())).toBe('—')
  })
})

describe('runtimeDot', () => {
  it('undefined → unknown, ready → on, offline or blocked → off', () => {
    expect(runtimeDot(undefined)).toBe('unknown')
    expect(runtimeDot(rt('online'))).toBe('on')
    expect(runtimeDot(rt('offline'))).toBe('off')
    expect(runtimeDot({ ...rt('online'), blocked_reason: 'credentials_required' })).toBe('off')
  })
})

describe('agentRowTitle', () => {
  it('carries every field across multiple lines', () => {
    const title = agentRowTitle(
      agent({
        name: 'reviewer',
        model: 'openai/gpt-5',
        thinking_level: 'high',
        max_concurrent_tasks: 3,
      }),
      'shop',
      rt('online'),
    )
    const lines = title.split('\n')
    expect(lines[0]).toBe('reviewer')
    expect(title).toContain('项目：shop')
    expect(title).toContain('引擎：Pi')
    expect(title).toContain('模型：openai/gpt-5')
    expect(title).toContain('Thinking：high')
    expect(title).toContain('Runtime：macbook · Pi')
    expect(title).not.toContain('（离线）')
    expect(title).toContain('并发：3')
    expect(title).toContain('更新于 ')
  })

  it('unbound runtime includes the engine; an offline one is marked （离线）', () => {
    const unbound = agentRowTitle(agent(), null, undefined)
    expect(unbound).toContain('Runtime：任意在线 Pi runtime')
    expect(unbound).toContain('项目：工作区级')
    const offline = agentRowTitle(agent(), null, rt('offline'))
    expect(offline).toContain('Runtime：macbook · Pi（离线）')
  })

  it('shows Codex permission policy and blocked reason in the title', () => {
    const title = agentRowTitle(
      agent({ provider: 'codex', model: 'gpt-5' }),
      null,
      {
        ...rt('online'),
        provider: 'codex',
        blocked_reason: 'credentials_required',
      },
    )
    expect(title).toContain('引擎：Codex')
    expect(title).toContain('权限：人工 YOLO；闲时自动任务尚未开放（后续仅工作区可写）')
    expect(title).toContain('Runtime：macbook · Codex（服务端令牌未分离）')
  })
})
