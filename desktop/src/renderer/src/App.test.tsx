// App shell integration test: the "task list → detail pane" wiring.
//
// Regression for the bug where clicking a row updated the store but the
// right-hand pane stayed on the empty state: App read
// `realtimeStore.getSelectedTaskId()` directly (a one-time, non-reactive
// read) instead of subscribing through useSyncExternalStore, so the
// selection never triggered a re-render. No test covered list → detail
// before, which is why 200+ green tests missed it.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider, TooltipProvider } from '@non/ui'
import App from './App'
import { realtimeStore } from './store/realtime'
import type { Agent, Message, Runtime, Task } from '../../shared/protocol'

// Hoisted mock surface: the preload bridge (window.nontica) and the WS
// client. App must render without a real Electron main process.
const { bridge, connectSpies } = vi.hoisted(() => {
  const status = {
    state: 'running',
    mode: 'local',
    httpUrl: 'http://127.0.0.1:18080',
    wsUrl: 'ws://127.0.0.1:18080/api/ws',
    message: null,
  }
  const noop = (): void => {}
  return {
    bridge: {
      getStatus: vi.fn(async () => status),
      onStatus: vi.fn((cb: (s: typeof status) => void) => {
        bridge.statusListeners.add(cb)
        return () => bridge.statusListeners.delete(cb)
      }),
      statusListeners: new Set<(s: typeof status) => void>(),
      restart: vi.fn(async () => undefined),
      // Unused by the list → detail path; present so other branches never throw.
      onLog: vi.fn(() => noop),
      getLogTail: vi.fn(async () => []),
      openExternal: vi.fn(async () => undefined),
      selectDirectory: vi.fn(async () => null),
      readConfig: vi.fn(async () => ({}) as never),
      writeConfig: vi.fn(async () => ({}) as never),
      probeConnection: vi.fn(async () => ({ ok: true }) as never),
    },
    connectSpies: {
      connectRealtime: vi.fn(() => ({ close: vi.fn() })),
    },
  }
})

vi.mock('./realtime/ws', () => ({
  connectRealtime: connectSpies.connectRealtime,
  // App imports only connectRealtime; other modules import the type only.
}))

beforeEach(() => {
  window.nontica = bridge as unknown as typeof window.nontica
  realtimeStore.reset()
  connectSpies.connectRealtime.mockClear()
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
})

const runtime: Runtime = {
  id: 'r1',
  daemon_id: 'd1',
  provider: 'pi',
  status: 'online',
  max_concurrent_tasks: 4,
  created_at: '2026-11-26T10:00:00Z',
}

const agent: Agent = {
  id: 'a1',
  name: 'coder',
  provider: 'pi',
  max_concurrent_tasks: 4,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  created_at: '2026-11-26T10:00:00Z',
  updated_at: '2026-11-26T10:00:00Z',
}

function task(id: string, prompt: string): Task {
  return {
    id,
    agent_id: 'a1',
    source: 'api',
    status: 'queued',
    priority: 0,
    prompt,
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-26T10:00:00Z',
  }
}

// Same provider stack as main.tsx (IconButton's tooltip needs TooltipProvider).
function renderApp(): void {
  render(
    <ConfirmProvider>
      <ToastProvider>
        <TooltipProvider>
          <App />
        </TooltipProvider>
      </ToastProvider>
    </ConfirmProvider>,
  )
}

describe('App list → detail wiring', () => {
  it('shows the empty state before a task is selected', () => {
    renderApp()
    expect(screen.getByText('选择一个任务查看详情')).toBeInTheDocument()
  })

  it('renders the detail pane for the clicked task (reactive selection)', () => {
    realtimeStore.applySnapshot({
      tasks: [task('task-aaaa-1111', 'first prompt'), task('task-bbbb-2222', 'second prompt')],
      runtimes: [runtime],
      agents: [agent],
    })
    renderApp()

    // Nothing is selected yet; the pane must still show the empty state.
    expect(screen.getByText('选择一个任务查看详情')).toBeInTheDocument()
    expect(screen.queryByText('消息流')).not.toBeInTheDocument()

    fireEvent.click(screen.getByText('second prompt'))
    expect(screen.queryByText('选择一个任务查看详情')).not.toBeInTheDocument()
    // The detail pane is the region holding the 消息流 heading; the row in
    // the list also carries the prompt text, so scope the lookup to it.
    const detail = screen.getByText('消息流').closest('div.flex-1') as HTMLElement
    expect(detail).toBeInTheDocument()
    expect(within(detail).getByText('second prompt')).toBeInTheDocument()
    expect(within(detail).queryByText('first prompt')).not.toBeInTheDocument()

    // Switching to another row swaps the detail.
    fireEvent.click(screen.getByText('first prompt'))
    const detailAfter = screen.getByText('消息流').closest('div.flex-1') as HTMLElement
    expect(within(detailAfter).getByText('first prompt')).toBeInTheDocument()
    expect(within(detailAfter).queryByText('second prompt')).not.toBeInTheDocument()
  })

  it('shows the user bubble followed by the assistant turn in the message stream', () => {
    const userMessage: Message = {
      id: 'msg-u1',
      task_id: 'task-cccc-3333',
      seq: 1,
      type: 'user',
      content: '帮我检查登录流程',
      created_at: '2026-11-26T10:01:00Z',
    }
    const textMessage: Message = {
      id: 'msg-t1',
      task_id: 'task-cccc-3333',
      seq: 2,
      type: 'text',
      content: '好的，我来检查。',
      created_at: '2026-11-26T10:01:05Z',
    }
    realtimeStore.applySnapshot({
      tasks: [task('task-cccc-3333', 'check login')],
      runtimes: [runtime],
      agents: [agent],
    })
    realtimeStore.appendMessages('task-cccc-3333', [userMessage, textMessage])
    renderApp()

    fireEvent.click(screen.getByText('check login'))
    const detail = screen.getByText('消息流').closest('div.flex-1') as HTMLElement
    expect(within(detail).getByTestId('user-bubble')).toHaveTextContent('帮我检查登录流程')
    const userRow = within(detail).getByTestId('user-bubble').closest('[data-turn="user"]')
    expect(userRow).not.toBeNull()
    const assistantTurns = within(detail).getAllByText('好的，我来检查。')
    expect(assistantTurns.length).toBeGreaterThanOrEqual(1)
  })
})

describe('App view switch (11-28-desktop-agent-settings)', () => {
  it('switches to the Agents page and back without losing the selected task', () => {
    realtimeStore.applySnapshot({
      tasks: [task('task-aaaa-1111', 'first prompt'), task('task-bbbb-2222', 'second prompt')],
      runtimes: [runtime],
      agents: [{ ...agent, id: 'ag-x', name: 'reviewer' }],
    })
    renderApp()
    fireEvent.click(screen.getByText('second prompt'))
    expect(screen.getByText('消息流')).toBeInTheDocument()

    // Rail items are role="tab"; the Agents page replaces the sidebar + detail pair.
    fireEvent.click(screen.getByRole('tab', { name: 'Agents' }))
    expect(screen.queryByText('消息流')).not.toBeInTheDocument()
    const tabs = screen.getAllByRole('tab')
    expect(tabs.find((t) => t.textContent === 'Agents')?.getAttribute('aria-selected')).toBe('true')
    expect(screen.getByRole('row', { name: /reviewer/ })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '新建 agent' })).toBeInTheDocument()

    // Back to tasks: the previously selected task is still the detail pane.
    fireEvent.click(screen.getByRole('tab', { name: '任务' }))
    expect(screen.getByText('消息流')).toBeInTheDocument()
    const detail = screen.getByText('消息流').closest('div.flex-1') as HTMLElement
    expect(within(detail).getByText('second prompt')).toBeInTheDocument()
  })
})

describe('App shell (11-29-desktop-ui-layout)', () => {
  it('renders rail + toolbar + canvas and keeps the selected task when the list is folded', () => {
    realtimeStore.applySnapshot({
      tasks: [task('task-aaaa-1111', 'first prompt'), task('task-bbbb-2222', 'second prompt')],
      runtimes: [runtime],
      agents: [agent],
    })
    renderApp()
    expect(screen.getByRole('navigation', { name: '主导航' })).toBeInTheDocument()
    expect(screen.getByRole('toolbar', { name: '窗口工具栏' })).toBeInTheDocument()
    expect(screen.getByTestId('content-region')).toBeInTheDocument()
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')

    fireEvent.click(screen.getByText('second prompt'))
    expect(screen.getByText('消息流')).toBeInTheDocument()

    // Fold the list: the detail stays, the collapsed bar offers "unfold".
    fireEvent.click(screen.getByRole('button', { name: '折叠列表' }))
    expect(screen.getByTestId('sidebar-panel')).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByText('消息流')).toBeInTheDocument()
    // The folded list stays mounted (inert + aria-hidden); the role query must
    // no longer see the list row while the detail pane is still exposed.
    expect(within(screen.getByTestId('sidebar-panel')).queryByRole('button')).toBeNull()
    expect(screen.getByRole('button', { name: '展开列表' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    expect(within(screen.getByTestId('sidebar-panel')).getByText('second prompt')).toBeInTheDocument()
  })

  it('exposes the global entry points on the rail', () => {
    renderApp()
    expect(screen.getByRole('button', { name: '连接设置' })).toBeInTheDocument()
    // "日志" exists twice on purpose: rail icon button + toolbar text button.
    expect(screen.getAllByRole('button', { name: '日志' }).length).toBe(2)
    // "新建任务": panel header icon; with no tasks the empty state adds a text one.
    expect(screen.getAllByRole('button', { name: '新建任务' }).length).toBe(2)
    // Rail tabs are vertical and carry the three views.
    const tablist = screen.getByRole('tablist', { name: '主导航' })
    expect(within(tablist).getAllByRole('tab').map((t) => t.textContent)).toEqual(['任务', 'Issues', 'Agents'])
  })
})
