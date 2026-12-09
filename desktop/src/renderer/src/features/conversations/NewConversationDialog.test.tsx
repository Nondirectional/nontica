// NewConversationDialog: the project select offers a workspace-level option
// (project_id null on the wire) next to the projects; a workspace without any
// project defaults to it so the create button is reachable; a picked project
// is sent by id; the agent select stays optional.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ApiError } from '../../api/client'
import { NewConversationDialog } from './NewConversationDialog'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Project, Workspace } from '../../../../shared/protocol'

// The kit's Select is a Radix popover in jsdom; the ProjectDialog tests
// drive it with keyDown + option clicks, which is slow and brittle here. The
// dialog only needs value/onValueChange, so a stub keyed by the Select's id
// keeps the test on the dialog's own logic (which value maps to which wire
// body).
const { api, toast, select } = vi.hoisted(() => {
  const selects = new Map<string, { value: string; onValueChange: (v: string) => void }>()
  return {
    api: { createConversation: vi.fn() },
    toast: { error: vi.fn(), success: vi.fn(), info: vi.fn(), warning: vi.fn() },
    select: { selects },
  }
})

vi.mock('../../api/client', () => ({
  ApiError: class ApiError extends Error {
    constructor(
      message: string,
      readonly status: number,
    ) {
      super(message)
      this.name = 'ApiError'
    }
  },
  getApi: () => api,
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => toast,
    Select: (props: { value: string; onValueChange: (v: string) => void; children?: unknown; id?: string }) => {
      if (props.id) select.selects.set(props.id, { value: props.value, onValueChange: props.onValueChange })
      return <div data-testid="select-stub" id={props.id} />
    },
  }
})

const WID = '11111111-1111-4111-8111-111111111111'

function workspace(): Workspace {
  return { id: WID, name: 'ws', created_at: '2026-11-30T00:00:00Z', updated_at: '2026-11-30T00:00:00Z' }
}

function project(id: string, name: string): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/work/${id}`,
    default_agent_id: null,
    instruction: '',
    context_files: [],
    created_at: '2026-11-30T00:00:00Z',
    updated_at: '2026-11-30T00:00:00Z',
  }
}

function agent(id: string, name: string, over: Partial<Agent> = {}): Agent {
  return {
    id,
    workspace_id: WID,
    name,
    provider: 'pi',
    runtime_id: null,
    max_concurrent_tasks: 1,
    skills: [],
    mcp: [],
    mcp_enabled: false,
    mcp_inherit_pi: false,
    extensions_inherit_pi: false,
    created_at: '2026-11-30T00:00:00Z',
    updated_at: '2026-11-30T00:00:00Z',
    ...over,
  }
}

const PROJECT = 'new-conversation-project'
const AGENT = 'new-conversation-agent'

function projectSelect(): { value: string; onValueChange: (v: string) => void } {
  const props = select.selects.get(PROJECT)
  if (props === undefined) throw new Error('project select not rendered')
  return props
}

function agentSelect(): { value: string; onValueChange: (v: string) => void } {
  const props = select.selects.get(AGENT)
  if (props === undefined) throw new Error('agent select not rendered')
  return props
}

async function pick(value: string): Promise<void> {
  await waitFor(() => projectSelect())
  projectSelect().onValueChange(value)
}

async function pickAgent(value: string): Promise<void> {
  await waitFor(() => agentSelect())
  agentSelect().onValueChange(value)
}

describe('NewConversationDialog', () => {
  beforeEach(() => {
    cleanup()
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID)
    vi.clearAllMocks()
    select.selects.clear()
    api.createConversation.mockResolvedValue({
      id: 'c-new',
      workspace_id: WID,
      project_id: null,
      agent_id: 'a-nino',
      title: '',
      archived: false,
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    })
  })
  afterEach(() => {
    cleanup()
    realtimeStore.reset()
  })

  it('defaults to the workspace-level option when the workspace has no project', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertAgent(agent('a-nino', 'Nino'))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('__workspace_level__'))
    expect(screen.getByText(/工作区对话不属于任何项目/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: null, agent_id: '', title: '' })
  })

  it('defaults to the first project when the workspace has projects, and sends its id', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    realtimeStore.upsertProject(project('p2', 'blog'))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    expect(screen.getByText(/对话在 \/work\/p1 下进行/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: 'p1', agent_id: '', title: '' })
  })

  it('lets the user switch to the workspace level among projects and back', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    await pick('__workspace_level__')
    await waitFor(() => expect(screen.getByText(/工作区对话不属于任何项目/)).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: null, agent_id: '', title: '' })
  })

  it('keeps the agent optional (不指定 = workspace agent server-side)', async () => {
    realtimeStore.upsertWorkspace(workspace())
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('__workspace_level__'))
    expect(screen.getByRole('button', { name: '创建' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: null, agent_id: '', title: '' })
  })

  it('toasts the server error and keeps the form', async () => {
    realtimeStore.upsertWorkspace(workspace())
    api.createConversation.mockRejectedValueOnce(new ApiError('project not found', 404))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('__workspace_level__'))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith('project not found'))
  })

  it('carries the bound agent project into the project select and hint', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    realtimeStore.upsertProject(project('p2', 'blog'))
    realtimeStore.upsertAgent(agent('a-1', 'coder', { project_id: 'p2' }))
    realtimeStore.upsertAgent(agent('a-nino', 'Nino', { system_key: 'nino' }))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    // 选项文案带项目名（agentLabel）：用户在下拉里就知道选它会落在哪。这里的
    // Select 是 stub（不渲染 children），文案渲染由真实 kit 覆盖（见 AgentDialog
    // 与 repro 验证）；本用例断言值链路 + hint。
    await pickAgent('a-1')
    await waitFor(() => expect(projectSelect().value).toBe('p2'))
    expect(screen.getByText('已由 agent「coder」带出；对话将在该项目下进行')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: 'p2', agent_id: 'a-1', title: '' })
  })

  it('switching back to an unbound agent restores the default first project', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    realtimeStore.upsertProject(project('p2', 'blog'))
    realtimeStore.upsertAgent(agent('a-1', 'coder', { project_id: 'p2' }))
    realtimeStore.upsertAgent(agent('a-nino', 'Nino', { system_key: 'nino' }))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    await pickAgent('a-1')
    await waitFor(() => expect(projectSelect().value).toBe('p2'))
    // 切回 Nino（未绑定）：项目回到原缺省（首个项目），不停在 agent 带出的项目。
    await pickAgent('__none__')
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    expect(screen.queryByText(/已由 agent/)).toBeNull()
  })

  it('switching back to an unbound agent restores the manually picked project', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    realtimeStore.upsertProject(project('p2', 'blog'))
    realtimeStore.upsertProject(project('p3', 'billing'))
    realtimeStore.upsertAgent(agent('a-1', 'coder', { project_id: 'p2' }))
    realtimeStore.upsertAgent(agent('a-nino', 'Nino', { system_key: 'nino' }))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    // 手选 billing（≠ 缺省 shop、≠ agent 绑定的 blog），再选绑定 agent →
    // 带出 blog，再切回 Nino → 回到 billing。三个值互不相同，这条用例才能
    // 区分「恢复手选值」与「停在 agent 带出值 / 回到缺省」。
    await pick('p3')
    await pickAgent('a-1')
    await waitFor(() => expect(projectSelect().value).toBe('p2'))
    await pickAgent('__none__')
    await waitFor(() => expect(projectSelect().value).toBe('p3'))
  })

  it('a workspace-level conversation that picks a bound agent moves to the agent project', async () => {
    realtimeStore.upsertWorkspace(workspace())
    realtimeStore.upsertProject(project('p1', 'shop'))
    realtimeStore.upsertAgent(agent('a-1', 'coder', { project_id: 'p1' }))
    realtimeStore.upsertAgent(agent('a-nino', 'Nino', { system_key: 'nino' }))
    render(<NewConversationDialog open onOpenChange={() => {}} />)
    // 有项目时缺省是首个项目，先切到工作区对话。
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    await pick('__workspace_level__')
    await waitFor(() => expect(screen.getByText(/工作区对话不属于任何项目/)).toBeTruthy())
    await pickAgent('a-1')
    // 工作区对话下选了绑定 agent → 项目变为该 agent 的项目。
    await waitFor(() => expect(projectSelect().value).toBe('p1'))
    fireEvent.click(screen.getByRole('button', { name: '创建' }))
    await waitFor(() => expect(api.createConversation).toHaveBeenCalledTimes(1))
    expect(api.createConversation).toHaveBeenCalledWith({ project_id: 'p1', agent_id: 'a-1', title: '' })
  })
})
