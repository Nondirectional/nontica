// App shell integration test: the "task list → detail pane" wiring.
//
// Regression for the bug where clicking a row updated the store but the
// right-hand pane stayed on the empty state: App read
// `realtimeStore.getSelectedTaskId()` directly (a one-time, non-reactive
// read) instead of subscribing through useSyncExternalStore, so the
// selection never triggered a re-render. No test covered list → detail
// before, which is why 200+ green tests missed it.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider, TooltipProvider } from '@non/ui'
import App from './App'
import { getApi } from './api/client'
import { realtimeStore } from './store/realtime'
import type { Agent, Message, Runtime, Task } from '../../shared/protocol'

// Hoisted mock surface: the preload bridge (window.nontica) and the WS
// client. App must render without a real Electron main process.
const { bridge, connectSpies, redialSpies } = vi.hoisted(() => {
  const status = {
    state: 'running',
    mode: 'local',
    httpUrl: 'http://127.0.0.1:18080',
    wsUrl: 'ws://127.0.0.1:18080/api/ws',
    message: null,
  }
  const noop = (): void => {}
  return {
    redialSpies: {
      // Effect C registers its handler here; tests capture it to drive the
      // manual-redial channel (remote-mode 重新连接) without going through
      // ConnectionSettings.
      handler: null as (() => void) | null,
    },
    bridge: {
      status,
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
      connectRealtime: vi.fn((url: string) => ({
        // Real clients expose the dialed URL (realtime/ws.ts `get url()`);
        // connectForWorkspace compares it against the current target to
        // keep the live socket instead of rebuilding it.
        url,
        close: vi.fn(),
        subscribe: vi.fn(),
        retarget: vi.fn(),
      })),
      switchWorkspace: vi.fn((store: { setCurrentWorkspace: (id: string) => void }, id: string) => {
        store.setCurrentWorkspace(id)
        return null
      }),
    },
  }
})

vi.mock('./realtime/ws', () => ({
  connectRealtime: connectSpies.connectRealtime,
  // The switcher calls switchWorkspace (store + api client + App effect);
  // keep it a spy so the test can assert the id that was switched to.
  switchWorkspace: connectSpies.switchWorkspace,
  // Effect C registers the manual-redial channel; the factory returns the
  // unsubscribe so StrictMode's double-invoke cannot leave a handler behind.
  onRealtimeRedial: (handler: () => void) => {
    redialSpies.handler = handler
    return () => {
      if (redialSpies.handler === handler) redialSpies.handler = null
    }
  },
  requestRealtimeRedial: vi.fn(),
  // Mirrors the real workspaceWsUrl: the workspace id rides inside the URL.
  workspaceWsUrl: (baseUrl: string, store: { getCurrentWorkspaceId: () => string | null }) =>
    baseUrl.replace(/\/api\/ws(\?.*)?$/, `/api/workspaces/${store.getCurrentWorkspaceId() ?? ''}/ws$1`),
}))

// The app lists workspaces once per server URL on mount (a fresh server has
// no socket yet, so the list cannot come from a snapshot). Tests that do not
// care answer with the seeded workspace.
let fetchMock: ReturnType<typeof vi.fn>

beforeEach(() => {
  window.nontica = bridge as unknown as typeof window.nontica
  realtimeStore.reset()
  seedWorkspace()
  connectSpies.connectRealtime.mockClear()
  vi.mocked(connectSpies.connectRealtime).mockClear()
  connectSpies.switchWorkspace.mockClear()
  // The status object is shared across tests (getStatus / onStatus return the
  // same reference); a test that flips it to remote must not leak that into
  // the next one.
  bridge.status.state = 'running'
  bridge.status.mode = 'local'
  redialSpies.handler = null
  fetchMock = vi.fn(async () => new Response(JSON.stringify({ workspaces: [] }), { status: 200 }))
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  cleanup()
  realtimeStore.reset()
  vi.unstubAllGlobals()
})

const runtime: Runtime = {
  id: 'r1',
  daemon_id: 'd1',
  provider: 'pi',
  status: 'online',
  max_concurrent_tasks: 4,
  created_at: '2026-11-26T10:00:00Z',
}

const WID = '11111111-1111-4111-8111-111111111111'

const agent: Agent = {
  id: 'a1',
  workspace_id: WID,
  name: 'coder',
  provider: 'pi',
  max_concurrent_tasks: 4,
  skills: [],
  mcp: [],
  mcp_enabled: false,
  mcp_inherit_pi: false,
  extensions_inherit_pi: false,
  created_at: '2026-11-26T10:00:00Z',
  updated_at: '2026-11-26T10:00:00Z',
}

function task(id: string, prompt: string): Task {
  return {
    id,
    agent_id: 'a1',
    workspace_id: WID,
    project_id: 'p1',
    source: 'api',
    archived: false,
    status: 'queued',
    priority: 0,
    prompt,
    cwd: '/tmp',
    attempt: 1,
    max_attempts: 3,
    created_at: '2026-11-26T10:00:00Z',
  }
}

/** A workspace row + selection: the app gates the canvas on a workspace. */
function seedWorkspace(): void {
  realtimeStore.upsertWorkspace({
    id: WID,
    name: 'main',
    created_at: '2026-11-26T10:00:00Z',
    updated_at: '2026-11-26T10:00:00Z',
  })
  realtimeStore.setCurrentWorkspace(WID)
}

function snapshot(payload: {
  tasks?: Task[]
  runtimes?: Runtime[]
  agents?: Agent[]
  issues?: never[]
}): void {
  realtimeStore.applySnapshot({
    workspace_id: WID,
    tasks: payload.tasks ?? [],
    runtimes: payload.runtimes ?? [],
    agents: payload.agents ?? [],
    ...(payload.issues ? { issues: payload.issues } : {}),
  })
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
    snapshot({ tasks: [task('task-aaaa-1111', 'first prompt'), task('task-bbbb-2222', 'second prompt')], runtimes: [runtime], agents: [agent] })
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
    snapshot({ tasks: [task('task-cccc-3333', 'check login')], runtimes: [runtime], agents: [agent] })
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
    snapshot({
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
    snapshot({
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
    // Rail tabs are vertical and carry the four views (workspace switcher in
    // the toolbar, 项目 page between Issues and Agents).
    const tablist = screen.getByRole('tablist', { name: '主导航' })
    expect(within(tablist).getAllByRole('tab').map((t) => t.textContent)).toEqual(['任务', 'Issues', '对话', '项目', 'Agents'])
    expect(screen.getByRole('button', { name: '切换 workspace' })).toBeInTheDocument()
  })
})

describe('App workspaces on a fresh server', () => {
  it('lists workspaces once on mount and shows onboarding when the server has none', async () => {
    realtimeStore.reset() // fresh install: no row, nothing persisted
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ workspaces: [] }), { status: 200 }))
    renderApp()
    await vi.waitFor(() => {
      expect(screen.getByTestId('onboarding-page')).toBeInTheDocument()
    })
    // The effect re-runs when `status` lands (httpUrl undefined → real), so
    // two dials are expected; both must be the one-shot list route.
    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(1)
    for (const call of fetchMock.mock.calls) {
      expect(String(call[0])).toBe('http://127.0.0.1:18080/api/workspaces')
    }
    // No socket without a selection: the client is never created.
    expect(connectSpies.connectRealtime).not.toHaveBeenCalled()
  })

  it('picks the first listed workspace when nothing is persisted and dials its socket', async () => {
    realtimeStore.reset()
    fetchMock.mockImplementation(async () =>
      new Response(
        JSON.stringify({
          workspaces: [{ id: 'ws-list-1', name: 'alpha', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }],
        }),
        { status: 200 },
      ),
    )
    renderApp()
    await vi.waitFor(() => {
      expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-list-1')
    })
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/ws-list-1/ws',
        realtimeStore,
      )
    })
    expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()
  })

  it('leaves onboarding right after the first workspace is created', async () => {
    // Regression: OnboardingPage used to select the new workspace without
    // seeding the store's workspace list. showOnboarding is derived from
    // useWorkspaces() and the list is only fetched on mount, so the page
    // stayed on "create your first workspace" with a success toast and no
    // navigation (no socket exists yet in onboarding, so the server's
    // ui:workspace broadcast never arrived either).
    realtimeStore.reset()
    const created = { id: 'ws-new', name: '我的工作区', created_at: '2026-11-30T00:00:00Z', updated_at: '2026-11-30T00:00:00Z' }
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (init?.method === 'POST' && url.endsWith('/api/workspaces')) {
        return new Response(JSON.stringify(created), { status: 201 })
      }
      return new Response(JSON.stringify({ workspaces: [] }), { status: 200 })
    })
    renderApp()
    const page = await screen.findByTestId('onboarding-page')
    await vi.waitFor(() => {
      expect(realtimeStore.getWorkspaces()).toEqual([])
    })
    const input = within(page).getByRole('textbox', { name: 'workspace 名称' })
    fireEvent.change(input, { target: { value: created.name } })
    fireEvent.click(within(page).getByRole('button', { name: '创建 workspace' }))
    await vi.waitFor(() => {
      expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()
    })
    expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-new')
    expect(realtimeStore.getWorkspaces().map((w) => w.id)).toEqual(['ws-new'])
    // Selection landed, so the socket for the new workspace is dialed.
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/ws-new/ws',
        realtimeStore,
      )
    })
  })

  it('does not claim "no workspace" when the server cannot be reached', async () => {
    realtimeStore.reset()
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ error: 'boom' }), { status: 500 }))
    renderApp()
    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalled()
    })
    // Let the rejected request settle.
    await Promise.resolve()
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()
    expect(realtimeStore.getWorkspaces()).toEqual([])
  })

  it('drops a persisted workspace id that no longer exists', async () => {
    // What a cold start looks like when the selected workspace was deleted:
    // the row is gone but the persisted id still points at it. (The store's
    // own removeWorkspace now clears the selection, so re-select afterwards.)
    realtimeStore.removeWorkspace(WID)
    realtimeStore.setCurrentWorkspace(WID)
    expect(realtimeStore.getWorkspaces()).toEqual([])
    expect(realtimeStore.getCurrentWorkspaceId()).toBe(WID)
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ workspaces: [] }), { status: 200 }))
    renderApp()
    await vi.waitFor(() => {
      expect(screen.getByTestId('onboarding-page')).toBeInTheDocument()
    })
    expect(realtimeStore.getCurrentWorkspaceId()).toBeNull()
    expect(window.localStorage.getItem('nontica.workspace_id')).toBeNull()
  })

  it('keeps the persisted workspace when the list still has it (not the first row)', async () => {
    // Startup contract of the list effect: a persisted id that resolves is
    // the workspace used last and must survive the list arriving twice
    // (status null → real httpUrl). Only a stale id is cleared.
    realtimeStore.reset()
    const persisted = { id: 'ws-second', name: '第二个', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }
    fetchMock.mockImplementation(async () =>
      new Response(
        JSON.stringify({
          workspaces: [
            { id: 'ws-first', name: '第一个', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' },
            persisted,
          ],
        }),
        { status: 200 },
      ),
    )
    realtimeStore.setCurrentWorkspace('ws-second')
    renderApp()
    await vi.waitFor(() => {
      expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(1)
    })
    await vi.waitFor(() => {
      expect(realtimeStore.getWorkspaces().length).toBe(2)
    })
    expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-second')
    expect(window.localStorage.getItem('nontica.workspace_id')).toBe('ws-second')
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/ws-second/ws',
        realtimeStore,
      )
    })
  })

  it('retries the workspace list on the next socket cycle when the first fetch failed', async () => {
    // The 12-01 remote-mode hang: the first list fetch was cancelled
    // (StrictMode double-invoke → ERR_ABORTED), the persisted id belonged to
    // the other server, and the socket 404'd forever because nothing ever
    // refetched the list. The list effect must re-run while the socket keeps
    // retrying, and reconcile once it lands.
    realtimeStore.reset()
    const localOnly = '11111111-1111-4111-8111-000000000000'
    void realtimeStore.setCurrentWorkspace(localOnly)
    const list = { id: 'ws-remote', name: '远程', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }
    let attempts = 0
    fetchMock.mockImplementation(async () => {
      attempts += 1
      if (attempts === 1) throw new DOMException('The operation was aborted.', 'AbortError')
      return new Response(JSON.stringify({ workspaces: [list] }), { status: 200 })
    })
    renderApp()
    // First attempt aborts (StrictMode double-invoke); the status null → real
    // httpUrl hop already re-runs the effect, and every socket state change
    // afterwards is another chance — so the list lands without a reload.
    await vi.waitFor(() => {
      expect(attempts).toBeGreaterThanOrEqual(2)
    })
    await vi.waitFor(() => {
      expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-remote')
    })
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/ws-remote/ws',
        realtimeStore,
      )
    })
  })

  it('re-scopes the persisted selection when the server changes (local ↔ remote)', async () => {
    // A workspace id is only meaningful on the server that issued it. When
    // the supervisor reports a different httpUrl the store must drop the
    // other server's selection (and rows), and restore the one persisted for
    // the new server — never dial the new server with the old id.
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace(WID) // the local server's workspace
    window.localStorage.setItem('nontica.workspace_id:http://remote.example', 'ws-remote')
    const localList = { id: WID, name: '本地', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }
    const remoteList = { id: 'ws-remote', name: '远程', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }
    fetchMock.mockImplementation(async (input: RequestInfo | URL) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
      const list = url.startsWith('http://remote.example') ? remoteList : localList
      return new Response(JSON.stringify({ workspaces: [list] }), { status: 200 })
    })
    renderApp()
    await vi.waitFor(() => {
      expect(realtimeStore.getWorkspaces().map((w) => w.id)).toEqual([WID])
    })
    expect(realtimeStore.getCurrentWorkspaceId()).toBe(WID)
    expect(realtimeStore.getServerScope()).toBe('http://127.0.0.1:18080')
    // The user switches to remote: the supervisor pushes a NEW status object
    // (same reference in the harness would be bailed out by React), and from
    // now on getStatus answers with the remote server too.
    const remoteStatus = {
      ...bridge.status,
      mode: 'remote' as const,
      state: 'remote',
      httpUrl: 'http://remote.example',
      wsUrl: 'ws://remote.example/api/ws',
    }
    bridge.getStatus.mockImplementation(async () => remoteStatus)
    try {
      for (const cb of bridge.statusListeners) cb(remoteStatus)
      await vi.waitFor(() => {
        expect(realtimeStore.getServerScope()).toBe('http://remote.example')
      })
      // Restored from the remote-scoped slot, rows from the local server gone.
      expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-remote')
      await vi.waitFor(() => {
        expect(realtimeStore.getWorkspaces().map((w) => w.id)).toEqual(['ws-remote'])
      })
      await vi.waitFor(() => {
        expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
          'ws://remote.example/api/workspaces/ws-remote/ws',
          realtimeStore,
        )
      })
      // The local slot is untouched: switching back restores it.
      expect(window.localStorage.getItem('nontica.workspace_id:http://127.0.0.1:18080')).toBe(WID)
    } finally {
      bridge.getStatus.mockImplementation(async () => bridge.status)
      window.localStorage.removeItem('nontica.workspace_id:http://remote.example')
      window.localStorage.removeItem('nontica.workspace_id:http://127.0.0.1:18080')
    }
  })

  it('picks the first workspace in the list effect itself when the persisted id is stale', async () => {
    // Regression: "每次启动都没有默认的工作区". Reconciling the selection
    // used to live only in a store subscriber (handleSnapshot), which is
    // unregistered while its [workspaceId] effect re-runs — exactly the
    // window a stale-id clear opens on a cold start. The list effect owns
    // the "list arrived" moment and must land the selection itself.
    realtimeStore.reset()
    realtimeStore.setCurrentWorkspace('ws-gone') // deleted while the app was closed
    fetchMock.mockImplementation(async () =>
      new Response(
        JSON.stringify({
          workspaces: [{ id: 'ws-list-1', name: 'alpha', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }],
        }),
        { status: 200 },
      ),
    )
    renderApp()
    await vi.waitFor(() => {
      expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-list-1')
    })
    // The HTTP client follows the selection (pages hit workspace-scoped
    // routes right after the first snapshot): the switch must go through the
    // switchWorkspace choke point — store + localStorage + client flip
    // together — not a bare store write.
    expect(connectSpies.switchWorkspace).toHaveBeenCalledWith(realtimeStore, 'ws-list-1')
    expect(window.localStorage.getItem('nontica.workspace_id')).toBe('ws-list-1')
    expect(screen.queryByText('选择一个 workspace')).not.toBeInTheDocument()
    expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()
  })

  it('switches workspace from the top-bar switcher: label, socket and persisted id follow', async () => {
    // Regression: getCurrentWorkspace cached its row against the `workspaces`
    // revision, which setCurrentWorkspace does not bump — after a switch the
    // hook returned the previous row, useSyncExternalStore saw no change and
    // the switcher label / pages stayed on the old workspace.
    const other = { id: 'ws-other', name: '个人', created_at: '2026-11-29T00:00:00Z', updated_at: '2026-11-29T00:00:00Z' }
    realtimeStore.upsertWorkspace(other)
    fetchMock.mockImplementation(async () =>
      new Response(
        JSON.stringify({
          workspaces: [
            { id: WID, name: 'main', created_at: '2026-11-26T10:00:00Z', updated_at: '2026-11-26T10:00:00Z' },
            other,
          ],
        }),
        { status: 200 },
      ),
    )
    renderApp()
    const trigger = screen.getByRole('button', { name: '切换 workspace' })
    await vi.waitFor(() => {
      expect(trigger.textContent).toContain('main')
    })

    fireEvent.click(trigger)
    const list = await screen.findByRole('list', { name: 'workspace 列表' })
    // The row also carries a 「删除 workspace …」 button; pick by data attribute.
    const item = list.querySelector<HTMLButtonElement>('button[data-workspace-id="ws-other"]')
    if (!item) throw new Error('workspace item not found')
    expect(item).not.toHaveAttribute('aria-current')
    fireEvent.click(item)

    expect(realtimeStore.getCurrentWorkspaceId()).toBe('ws-other')
    expect(realtimeStore.getCurrentWorkspace()?.name).toBe('个人')
    await vi.waitFor(() => {
      expect(screen.getByRole('button', { name: '切换 workspace' }).textContent).toContain('个人')
    })
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/ws-other/ws',
        realtimeStore,
      )
    })
    expect(window.localStorage.getItem('nontica.workspace_id')).toBe('ws-other')
  })
})

describe('App cold start with a valid persisted selection (12-01-cold-start-persisted-workspace-init)', () => {
  beforeEach(() => {
    // Simulate the persisted-id cold start: localStorage holds a VALID id
    // and the server's list still contains the row. The old structure put
    // the onStatus subscription, handleSnapshot and — crucially — the
    // HTTP-client alignment only inside the [workspaceId] effect's closure,
    // where the alignment ran once at mount BEFORE the list arrived and
    // never again: the socket did connect (via the same effect's one mount
    // run), but getApi() stayed null and the switcher's cached selection
    // stayed null → 未选择 workspace + no re-response on re-selecting.
    // The alignment / aria-current assertions below are the regression
    // guards (mutation-checked: they fail on the pre-change App.tsx).
    fetchMock.mockImplementation(async () =>
      new Response(
        JSON.stringify({
          workspaces: [{ id: WID, name: 'main', created_at: '2026-11-26T10:00:00Z', updated_at: '2026-11-26T10:00:00Z' }],
        }),
        { status: 200 },
      ),
    )
  })

  it('dials the socket and aligns the HTTP client without any selection change', async () => {
    expect(realtimeStore.getCurrentWorkspaceId()).toBe(WID) // non-null from render #1
    renderApp()
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/' + WID + '/ws',
        realtimeStore,
      )
    })
    // The singleton HTTP client must target the persisted workspace, or every
    // page throws ApiError('未选择 workspace').
    expect(getApi().getWorkspaceId()).toBe(WID)
    // The switcher shows the persisted selection without waiting for a
    // snapshot (getCurrentWorkspace must invalidate its startup null when
    // the list effect upserts the row).
    expect(screen.getByRole('button', { name: '切换 workspace' }).textContent).toContain('main')
    fireEvent.click(screen.getByRole('button', { name: '切换 workspace' }))
    const list = await screen.findByRole('list', { name: 'workspace 列表' })
    const item = list.querySelector<HTMLButtonElement>(`button[data-workspace-id="${WID}"]`)
    if (!item) throw new Error('workspace item not found')
    expect(item).toHaveAttribute('aria-current')
  })

  it('re-selecting the persisted id is a benign no-op (no throw, selection stays)', async () => {
    renderApp()
    await vi.waitFor(() => {
      expect(connectSpies.connectRealtime).toHaveBeenCalledWith(
        'ws://127.0.0.1:18080/api/workspaces/' + WID + '/ws',
        realtimeStore,
      )
    })
    fireEvent.click(screen.getByRole('button', { name: '切换 workspace' }))
    const list = await screen.findByRole('list', { name: 'workspace 列表' })
    const item = list.querySelector<HTMLButtonElement>(`button[data-workspace-id="${WID}"]`)
    if (!item) throw new Error('workspace item not found')
    // isCurrent is true, so the switcher won't even call onSwitch — the
    // observable outcome is what matters: same label, same id everywhere.
    expect(item).toHaveAttribute('aria-current')
    fireEvent.click(item)
    expect(realtimeStore.getCurrentWorkspaceId()).toBe(WID)
    expect(realtimeStore.getCurrentWorkspace()?.name).toBe('main')
    expect(getApi().getWorkspaceId()).toBe(WID)
    expect(screen.getByRole('button', { name: '切换 workspace' }).textContent).toContain('main')
  })

  it('manual redial retargets only in remote mode (local restart rides the status edge)', async () => {
    renderApp()
    await vi.waitFor(() => expect(connectSpies.connectRealtime).toHaveBeenCalled())
    const client = vi.mocked(connectSpies.connectRealtime).mock.results[0].value
    expect(redialSpies.handler).not.toBeNull()
    // Local mode: restart() itself pushes stopped → running, which the
    // status edge in connectRealtime turns into one redial; a retarget here
    // would kick that socket mid-handshake (review S1).
    redialSpies.handler?.()
    expect(client.retarget).not.toHaveBeenCalled()
    // Remote mode: the supervisor only re-emits the identical status, so
    // the explicit channel is the one and only redial path.
    bridge.status.mode = 'remote'
    bridge.status.state = 'remote'
    for (const cb of bridge.statusListeners) cb(bridge.status)
    redialSpies.handler?.()
    expect(client.retarget).toHaveBeenCalledTimes(1)
    expect(client.retarget).toHaveBeenLastCalledWith('ws://127.0.0.1:18080/api/workspaces/' + WID + '/ws')
  })
})

describe('App selection → subscribe replay wiring (11-30-fix-task-detail-message-replay)', () => {
  it('calls client.subscribe(id, lastSeq) when a task is selected, and nothing when deselected', async () => {
    snapshot({
      tasks: [task('some-id', 'replay me')],
      runtimes: [runtime],
      agents: [agent],
    })
    renderApp()
    // Nothing selected yet: the effect must not have fired for the initial null.
    const client = await vi.waitFor(() => {
      const c = connectSpies.connectRealtime.mock.results.find((r) => r.type === 'return')?.value
      if (c == null) throw new Error('connectRealtime has not been called yet')
      return c
    })
    const subscribe = vi.mocked(client.subscribe)
    expect(subscribe).not.toHaveBeenCalled()

    // Selecting a task replays its transcript; the store has no cached rows,
    // so lastSeq is 0 → full replay (after_seq 0).
    act(() => {
      realtimeStore.selectTask('some-id')
    })
    expect(subscribe).toHaveBeenCalledWith('some-id', 0)

    // Deselecting sends nothing (ui:subscribe is a stateless one-shot replay
    // server-side; there is nothing to unsubscribe).
    subscribe.mockClear()
    act(() => {
      realtimeStore.selectTask(null)
    })
    expect(subscribe).not.toHaveBeenCalled()
  })
})

describe('App archive wiring (12-02-archive-bulk, AC9)', () => {
  it('archiving the selected row empties the detail pane once the archived frame lands', async () => {
    snapshot({
      tasks: [task('task-aaaa-1111', 'first prompt'), { ...task('task-bbbb-2222', 'second prompt'), status: 'completed' }],
      runtimes: [runtime],
      agents: [agent],
    })
    renderApp()
    // A terminal row shows a cancel confirm; fire it through the store API
    // the way the real bulk loop does (archiveTask → DELETE 204).
    act(() => {
      realtimeStore.selectTask('task-bbbb-2222')
    })
    expect(screen.getByText('消息流')).toBeInTheDocument()

    // The bulk loop's DELETE succeeds against the stubbed fetch…
    fetchMock.mockImplementation(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (init?.method === 'DELETE' && url.endsWith('/api/workspaces/' + WID + '/tasks/task-bbbb-2222')) {
        return new Response(null, { status: 204 })
      }
      return new Response(JSON.stringify({ workspaces: [] }), { status: 200 })
    })
    await act(async () => {
      await getApi().archiveTask('task-bbbb-2222')
    })
    expect(fetchMock.mock.calls.some(([u, i]) => String(u).endsWith('/tasks/task-bbbb-2222') && (i as RequestInit | undefined)?.method === 'DELETE')).toBe(true)

    // …then the server's archived ui:task frame lands (ws.ts routes it to
    // removeTaskFromList): the row disappears and the selection clears, so
    // the detail pane falls back to the empty state (AC9, D8).
    act(() => {
      realtimeStore.removeTaskFromList('task-bbbb-2222')
    })
    expect(screen.getByText('选择一个任务查看详情')).toBeInTheDocument()
    expect(screen.queryByText('消息流')).toBeNull()
  })

  it('archiving a NON-selected row keeps the detail pane (AC9)', () => {
    snapshot({
      tasks: [{ ...task('task-aaaa-1111', 'first prompt'), status: 'completed' }, { ...task('task-bbbb-2222', 'second prompt'), status: 'completed' }],
      runtimes: [runtime],
      agents: [agent],
    })
    renderApp()
    act(() => {
      realtimeStore.selectTask('task-aaaa-1111')
    })
    expect(screen.getByText('消息流')).toBeInTheDocument()
    act(() => {
      realtimeStore.removeTaskFromList('task-bbbb-2222')
    })
    expect(screen.getByText('消息流')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /first prompt/ })).toBeInTheDocument()
  })
})
