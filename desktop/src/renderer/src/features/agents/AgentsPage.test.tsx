// AgentsPage tests: table rows (default badge, inherit placeholders, runtime
// binding / unbound text), empty state, row click opens the editor.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, within } from '@testing-library/react'
import { ToastProvider, ConfirmProvider } from '@non/ui'
import { AgentsPage } from './AgentsPage'
import { realtimeStore } from '../../store/realtime'
import type { Agent, Runtime } from '../../../../shared/protocol'

vi.mock('../../api/client', () => ({
  ApiError: class ApiError extends Error {},
  getApi: () => ({ createAgent: vi.fn(), updateAgent: vi.fn() }),
}))

vi.mock('@non/ui', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@non/ui')>()
  return {
    ...actual,
    useToast: () => ({ error: (): void => {}, success: (): void => {}, info: (): void => {}, warning: (): void => {} }),
  }
})

function agent(over: Partial<Agent>): Agent {
  return {
    id: over.id ?? 'a-1',
    name: 'reviewer',
    provider: 'pi',
    max_concurrent_tasks: 1,
    created_at: '2026-11-28T00:00:00Z',
    updated_at: '2026-11-28T00:00:00Z',
    ...over,
  }
}

const rt: Runtime = {
  id: 'rt-1',
  daemon_id: 'd-1',
  provider: 'pi',
  device_name: 'macbook',
  status: 'online',
  max_concurrent_tasks: 2,
  created_at: '2026-11-28T00:00:00Z',
}

function renderPage() {
  render(
    <ToastProvider>
      <ConfirmProvider>
        <AgentsPage />
      </ConfirmProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  realtimeStore.reset()
})

afterEach(() => cleanup())

describe('AgentsPage', () => {
  it('shows the empty state when no agents exist', () => {
    renderPage()
    expect(screen.getByText('还没有 agent')).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('renders one row per agent with inherit placeholders for unset model / thinking', () => {
    realtimeStore.applySnapshot({ tasks: [], runtimes: [], agents: [agent({ id: 'a-1' })] })
    renderPage()
    const row = screen.getByRole('row', { name: /reviewer/ })
    expect(row.textContent).toContain('继承 runtime')
    expect(row.textContent).toContain('任意在线 runtime')
    expect(screen.queryByText('默认')).toBeNull()
  })

  it('marks the default agent and shows the bound runtime device name', () => {
    realtimeStore.applySnapshot({
      tasks: [],
      runtimes: [rt],
      agents: [
        agent({ id: 'a-def', name: 'default', runtime_id: 'rt-1', model: 'm', thinking_level: 'high', max_concurrent_tasks: 3 }),
      ],
    })
    renderPage()
    const row = screen.getByRole('row', { name: /default/ })
    expect(within(row).getByText('默认')).toBeTruthy()
    expect(row.textContent).toContain('macbook')
    expect(row.textContent).toContain('3')
    expect(row.textContent).not.toContain('继承 runtime')
  })

  it('flags an offline bound runtime', () => {
    realtimeStore.applySnapshot({
      tasks: [],
      runtimes: [{ ...rt, status: 'offline' }],
      agents: [agent({ id: 'a-1', runtime_id: 'rt-1' })],
    })
    renderPage()
    expect(screen.getByRole('row', { name: /reviewer/ }).textContent).toContain('（离线）')
  })

  it('opens the editor with the agent when a row is clicked', () => {
    realtimeStore.applySnapshot({ tasks: [], runtimes: [], agents: [agent({ id: 'a-1', name: 'reviewer' })] })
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
})
