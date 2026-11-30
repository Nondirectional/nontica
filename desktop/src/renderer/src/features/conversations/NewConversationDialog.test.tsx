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

function agent(id: string, name: string): Agent {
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
  }
}

const PROJECT = 'new-conversation-project'

function projectSelect(): { value: string; onValueChange: (v: string) => void } {
  const props = select.selects.get(PROJECT)
  if (props === undefined) throw new Error('project select not rendered')
  return props
}

async function pick(value: string): Promise<void> {
  await waitFor(() => projectSelect())
  projectSelect().onValueChange(value)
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
})
