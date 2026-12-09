// AgentsPage tests: table rows (default badge, inherit placeholders, runtime
// binding / unbound text), empty state, row click opens the editor.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within, waitFor, act } from '@testing-library/react'
import { ToastProvider, ConfirmProvider, TooltipProvider } from '@non/ui'
import { AgentsPage } from './AgentsPage'
import { ApiError } from '../../api/client'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Project, Runtime } from '../../../../shared/protocol'

const { deleteAgentMock, toastError, confirmMock } = vi.hoisted(() => ({
  deleteAgentMock: vi.fn(),
  toastError: vi.fn(),
  confirmMock: vi.fn(),
}))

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
  getApi: () => ({
    createAgent: vi.fn(),
    updateAgent: vi.fn(),
    deleteAgent: (id: string) => deleteAgentMock(id),
  }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({ error: toastError, success: (): void => {}, info: (): void => {}, warning: (): void => {} }),
    useConfirm: () => ({ confirm: confirmMock }),
  }
})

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

function rt(): Runtime {
  return {
    id: 'rt-1',
    daemon_id: 'd-1',
    provider: 'pi',
    device_name: 'macbook',
    status: 'online',
    max_concurrent_tasks: 2,
    created_at: '2026-11-28T00:00:00Z',
  }
}

function project(id: string, name: string): Project {
  return {
    id,
    workspace_id: WID,
    name,
    root_path: `/work/${id}`,
    default_agent_id: null,
    instruction: '',
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
  }
}

function renderPage() {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <TooltipProvider>
          <AgentsPage />
        </TooltipProvider>
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
  realtimeStore.setCurrentWorkspace(WID)
  deleteAgentMock.mockReset()
  deleteAgentMock.mockResolvedValue(undefined)
  toastError.mockReset()
  confirmMock.mockReset()
  confirmMock.mockResolvedValue(true)
})

afterEach(() => cleanup())

describe('AgentsPage', () => {
  it('shows the empty state when no agents exist', () => {
    renderPage()
    expect(screen.getByText('还没有 agent')).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('renders one row per agent with inherit placeholders for unset model / thinking', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    const row = screen.getByRole('row', { name: /reviewer/ })
    expect(row.textContent).toContain('继承 runtime')
    expect(row.textContent).toContain('任意在线 runtime')
    expect(screen.queryByText('工作区')).toBeNull()
  })

  it('shows the bound project name in the 项目 column, and — when unbound', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      projects: [project('p-1', 'shop')],
      agents: [
        agent({ id: 'a-1', project_id: 'p-1' }),
        agent({ id: 'a-2', name: 'free' }),
        agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' }),
      ],
    })
    renderPage()
    expect(within(screen.getByRole('row', { name: /reviewer/ })).getByText('shop')).toBeTruthy()
    // 未绑定的普通 agent 与 Nino 都显示 —（— 不加徽章：工作区徽章专指 Nino）。
    expect(within(screen.getByRole('row', { name: /free/ })).getByText('—')).toBeTruthy()
    expect(within(screen.getByRole('row', { name: /Nino/ })).getByText('—')).toBeTruthy()
  })

  it('falls back to — when the bound project is no longer in the store (deleted)', () => {
    // 删项目后 ui:agent 重播应已清掉绑定；重播未到的窗口期里项目名查不到，
    // 显示 — 是可接受的退化。
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      projects: [],
      agents: [agent({ id: 'a-1', project_id: 'p-gone' })],
    })
    renderPage()
    expect(within(screen.getByRole('row', { name: /reviewer/ })).getByText('—')).toBeTruthy()
  })

  it('marks the workspace agent with a badge and shows the bound runtime device name', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [rt()],
      agents: [
        agent({ id: 'a-nino', name: 'Nino', system_key: 'nino', runtime_id: 'rt-1', model: 'm', thinking_level: 'high', max_concurrent_tasks: 3 }),
      ],
    })
    renderPage()
    const row = screen.getByRole('row', { name: /Nino/ })
    expect(within(row).getByText('工作区')).toBeTruthy()
    expect(row.textContent).toContain('macbook')
    expect(row.textContent).toContain('3')
    expect(row.textContent).not.toContain('继承 runtime')
  })

  it('shows capability badges: skills count, MCP count with the enabled state', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [
        agent({ id: 'a-1', skills: ['/s/a', '/s/b'], mcp: [{ name: 'fs', transport: 'stdio', command: 'npx' }], mcp_enabled: false }),
        agent({ id: 'a-2', name: 'on', mcp: [{ name: 'fs', transport: 'stdio', command: 'npx' }], mcp_enabled: true }),
      ],
    })
    renderPage()
    const off = screen.getByRole('row', { name: /reviewer/ })
    expect(within(off).getByText('skills 2')).toBeTruthy()
    expect(within(off).getByText('MCP 1（未启用）')).toBeTruthy()
    const on = screen.getByRole('row', { name: /on/ })
    expect(within(on).getByText('MCP 1')).toBeTruthy()
    expect(within(on).queryByText(/skills/)).toBeNull()
  })

  it('shows the inherit badge when mcp_inherit_pi is true', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-1', mcp_inherit_pi: true })],
    })
    renderPage()
    expect(within(screen.getByRole('row', { name: /reviewer/ })).getByText('继承 Pi MCP')).toBeTruthy()
    // Off by default: no badge.
    act(() => realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-2', name: 'plain' })] }))
    expect(screen.queryByText('继承 Pi MCP')).toBeNull()
  })

  it('shows the extensions inherit badge only when extensions_inherit_pi is true', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-1', extensions_inherit_pi: true })],
    })
    renderPage()
    expect(within(screen.getByRole('row', { name: /reviewer/ })).getByText('继承 Pi 扩展')).toBeTruthy()
    // Off: no badge (the other row keeps its own).
    act(() => realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-2', name: 'plain', extensions_inherit_pi: false })] }))
    expect(screen.queryByText('继承 Pi 扩展')).toBeNull()
  })

  it('flags an offline bound runtime', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [{ ...rt(), status: 'offline' }],
      agents: [agent({ id: 'a-1', runtime_id: 'rt-1' })],
    })
    renderPage()
    expect(screen.getByRole('row', { name: /reviewer/ }).textContent).toContain('（离线）')
  })

  it('opens the editor with the agent when a row is clicked', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getByRole('row', { name: /reviewer/ }))
    expect(screen.getByText('编辑 agent：reviewer')).toBeTruthy()
  })

  it('opens a blank create dialog from the button', () => {
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '新建 agent' }))
    // The dialog title and the page button share the text; the dialog adds a
    // create button that only exists when the create form is open.
    // Blank form: name empty, so create is rendered but disabled.
    expect(screen.getByRole('button', { name: '创建' })).toBeDisabled()
  })

  it('hides the delete button on the workspace agent', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' })],
    })
    renderPage()
    expect(screen.queryByRole('button', { name: /删除 agent/ })).toBeNull()
  })

  it('sorts the workspace agent first, before alphabetical order', () => {
    realtimeStore.applySnapshot({
      workspace_id: WID,
      tasks: [],
      runtimes: [],
      agents: [
        agent({ id: 'a-z', name: 'zzz' }),
        agent({ id: 'a-nino', name: 'Nino', system_key: 'nino' }),
        agent({ id: 'a-a', name: 'aaa' }),
      ],
    })
    renderPage()
    const rows = within(screen.getByRole('table')).getAllByRole('row')
    // Row 0 is the header row; the first body row must be Nino.
    expect(rows[1]?.textContent).toContain('Nino')
    expect(rows[1]?.textContent).toContain('工作区')
  })

  it('asks for confirmation, then calls deleteAgent for the row', async () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    expect(confirmMock).toHaveBeenCalledTimes(1)
    const opts = confirmMock.mock.calls[0][0] as { title: string; danger: boolean }
    expect(opts.title).toContain('reviewer')
    expect(opts.danger).toBe(true)
    await waitFor(() => expect(deleteAgentMock).toHaveBeenCalledWith('a-1'))
    // Row is still there until the server's ui:agent_deleted frame lands.
    expect(screen.getByRole('row', { name: /reviewer/ })).toBeTruthy()
  })

  it('does nothing when the confirmation is dismissed', () => {
    confirmMock.mockResolvedValue(false)
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    expect(deleteAgentMock).not.toHaveBeenCalled()
  })

  it('toasts the server message on 409 and keeps the row', async () => {
    deleteAgentMock.mockRejectedValue(new ApiError('agent has 1 active task(s); cancel or wait for them first', 409))
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    fireEvent.click(screen.getByRole('button', { name: '删除 agent reviewer' }))
    await waitFor(() => expect(toastError).toHaveBeenCalled())
    expect(toastError.mock.calls[0][0]).toContain('1 active task')
    expect(screen.getByRole('row', { name: /reviewer/ })).toBeTruthy()
  })

  it('removes the row when the ui:agent_deleted frame arrives', () => {
    realtimeStore.applySnapshot({ workspace_id: WID, tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    act(() => realtimeStore.removeAgent('a-1'))
    expect(screen.queryByRole('row', { name: /reviewer/ })).toBeNull()
    expect(screen.getByText('还没有 agent')).toBeTruthy()
  })
})

