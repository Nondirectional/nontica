// App shell integration test: rail navigation, workspace bootstrapping and
// the cold-start / redial wiring. The dedicated tasks view is gone
// (12-03-remove-tasks-view); run details now live in the issue timeline's
// RunBlocks, so the old list → detail cases were removed with it.

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { ConfirmProvider, ToastProvider, TooltipProvider } from '@non/ui'
import App from './App'
import { getApi, resetApiErrorStatus } from './api/client'
import { realtimeStore } from './store/realtime'
import type { Agent, Project, Runtime, Task } from '../../shared/protocol'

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
      // ConnectionPanel.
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
      // 12-05-integrated-titlebar: App reports its resolved theme on mount
      // and on every change; the stub records the calls for assertions.
      setTheme: vi.fn(async () => {}),
      // Unused by the list → detail path; present so other branches never throw.
      onLog: vi.fn(() => noop),
      getLogTail: vi.fn(async () => []),
      openExternal: vi.fn(async () => undefined),
      selectDirectory: vi.fn(async () => null),
      readConfig: vi.fn(async () => ({}) as never),
      writeConfig: vi.fn(async () => ({}) as never),
      probeConnection: vi.fn(async () => ({ ok: true }) as never),
      // 12-10-settings-master-detail: 设置页里的 ConnectionPanel 只在
      // settings 视图挂载时才调用；返回一份合法 PublicDesktopConfig。
      getConfig: vi.fn(async () => ({
        database_url: 'postgres://db/local',
        bind_addr: '127.0.0.1',
        port: 8080,
        mode: 'local',
        remote_url: '',
        has_daemon_token: true,
        has_human_token: false,
        max_concurrent: 4,
        pi_executable: 'pi',
      })),
      saveConfig: vi.fn(async () => null),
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
  // client 模块级的「上一个 HTTP 错误」不随 store.reset 复位：上一条用例
  // 记过的 401 会漏到下一条的横幅判断里。
  resetApiErrorStatus()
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
  projects?: Project[]
  issues?: never[]
}): void {
  realtimeStore.applySnapshot({
    workspace_id: WID,
    tasks: payload.tasks ?? [],
    runtimes: payload.runtimes ?? [],
    agents: payload.agents ?? [],
    ...(payload.projects ? { projects: payload.projects } : {}),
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

describe('App view switch (11-28-desktop-agent-settings)', () => {
  it.each([false, true])('drops Codex drafts and late saves on workspace switch (sent=%s)', async (send) => {
    const other = { id: 'new-workspace', name: 'other', created_at: agent.created_at, updated_at: agent.updated_at }
    realtimeStore.upsertWorkspace(other)
    const workspaces = realtimeStore.getWorkspaces()
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ workspaces })))
    snapshot({ runtimes: [{ ...runtime, provider: 'codex' }] })
    renderApp()
    fireEvent.click(screen.getByRole('tab', { name: 'Agents' }))
    fireEvent.click(screen.getAllByRole('button', { name: '新建 agent' })[0])
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'other-coder' } })
    fireEvent.click(screen.getByRole('combobox', { name: '引擎' }))
    fireEvent.click(await screen.findByRole('option', { name: 'Codex' }))
    let finish!: (value: Agent) => void
    const request = new Promise<Agent>((resolve) => { finish = resolve })
    const create = vi.spyOn(getApi(), 'createAgent').mockReturnValue(request)
    try {
      if (send) {
        fireEvent.click(screen.getByRole('button', { name: '创建' }))
        expect(create).toHaveBeenCalledWith(expect.objectContaining({ provider: 'codex' }))
      }
      act(() => realtimeStore.setCurrentWorkspace(other.id))
      expect(screen.queryByDisplayValue('other-coder')).toBeNull()
      await act(async () => finish({ ...agent, name: 'other-coder', provider: 'codex' }))
      expect(realtimeStore.getAgents()).toEqual([])
      expect(realtimeStore.getSelectedAgentId()).toBeNull()
    } finally {
      create.mockRestore()
    }
  })

  it('switches to the Agents page and back to the default Issues canvas', () => {
    snapshot({ runtimes: [runtime], agents: [{ ...agent, id: 'ag-x', name: 'reviewer' }] })
    renderApp()
    // 12-03-remove-tasks-view: 'issues' is the default view.
    expect(realtimeStore.getView()).toBe('issues')
    expect(screen.getByText('选择一个 issue 查看详情')).toBeInTheDocument()

    // Rail items are role="tab"; the Agents page replaces the issue canvas.
    fireEvent.click(screen.getByRole('tab', { name: 'Agents' }))
    expect(screen.queryByText('选择一个 issue 查看详情')).not.toBeInTheDocument()
    const tabs = screen.getAllByRole('tab')
    expect(tabs.find((t) => t.textContent === 'Agents')?.getAttribute('aria-selected')).toBe('true')
    // 12-09-agents-master-detail：左侧列表 + 右侧内嵌表单（无表格）。
    expect(screen.queryByRole('row', { name: /reviewer/ })).not.toBeInTheDocument()
    expect(
      within(screen.getByRole('list', { name: 'agent 列表' })).getByRole('button', { name: /reviewer/ }),
    ).toBeInTheDocument()
    expect(screen.getByLabelText(/^名称/)).toHaveValue('reviewer')
    expect(screen.getAllByRole('button', { name: '新建 agent' }).length).toBeGreaterThanOrEqual(1)

    // Back to Issues: the empty detail state again.
    fireEvent.click(screen.getByRole('tab', { name: 'Issues' }))
    expect(screen.getByText('选择一个 issue 查看详情')).toBeInTheDocument()
  })

  it('switches to the Projects page: master-detail with the embedded form, no table (12-10-projects-master-detail)', () => {
    snapshot({
      runtimes: [runtime],
      agents: [{ ...agent, id: 'ag-x', name: 'reviewer' }],
      projects: [
        {
          id: 'p-1',
          workspace_id: WID,
          name: 'shop',
          root_path: '/work/shop',
          default_agent_id: null,
          instruction: '',
          created_at: '2026-11-28T00:00:00Z',
          updated_at: '2026-11-28T00:00:00Z',
        },
      ],
    })
    renderApp()
    fireEvent.click(screen.getByRole('tab', { name: '项目' }))
    expect(screen.getAllByRole('tab').find((t) => t.textContent === '项目')?.getAttribute('aria-selected')).toBe('true')
    // 左侧列表 + 右侧内嵌表单；没有表格、没有弹窗。
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(
      within(screen.getByRole('list', { name: '项目 列表' })).getByRole('button', { name: /shop/ }),
    ).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'shop' })).toBeInTheDocument()
    expect(screen.getByLabelText(/root_path/)).toHaveValue('/work/shop')
    expect(screen.getAllByRole('button', { name: '新建项目' }).length).toBeGreaterThanOrEqual(1)

    // Back to Issues: the issue canvas replaces it.
    fireEvent.click(screen.getByRole('tab', { name: 'Issues' }))
    expect(screen.getByText('选择一个 issue 查看详情')).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: '项目 列表' })).not.toBeInTheDocument()
  })
})

describe('App shell (11-29-desktop-ui-layout)', () => {
  it('renders rail + toolbar + canvas with the Issues canvas as the default view', () => {
    snapshot({ runtimes: [runtime], agents: [agent] })
    renderApp()
    expect(screen.getByRole('navigation', { name: '主导航' })).toBeInTheDocument()
    expect(screen.getByRole('toolbar', { name: '窗口工具栏' })).toBeInTheDocument()
    expect(screen.getByTestId('content-region')).toBeInTheDocument()
    // 12-03-remove-tasks-view: the rail has no 任务 tab; Issues is first.
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    expect(within(screen.getByTestId('sidebar-panel')).getByText('Issues')).toBeInTheDocument()
    expect(screen.getByText('选择一个 issue 查看详情')).toBeInTheDocument()
    // Integrated titlebar (12-05): the resolved theme is reported to main so
    // the WCO overlay follows it. jsdom matchMedia → 'light'.
    expect(bridge.setTheme).toHaveBeenCalledTimes(1)
    expect(bridge.setTheme).toHaveBeenCalledWith('light')
  })

  it('exposes the global entry points on the rail', () => {
    renderApp()
    // 12-10-settings-master-detail: the entry is now「设置」（a view, not a
    // dialog）。
    expect(screen.getByRole('button', { name: '设置' })).toBeInTheDocument()
    // "日志" exists twice on purpose: rail icon button + toolbar text button.
    expect(screen.getAllByRole('button', { name: '日志' }).length).toBe(2)
    // Rail tabs are vertical and carry the four views (workspace switcher in
    // the toolbar, 项目 page between 对话 and Agents). AC1: no 任务 tab.
    const tablist = screen.getByRole('tablist', { name: '主导航' })
    expect(within(tablist).getAllByRole('tab').map((t) => t.textContent)).toEqual(['Issues', '对话', '项目', 'Agents'])
    expect(screen.getByRole('button', { name: '切换 workspace' })).toBeInTheDocument()
  })
})

describe('App settings view (12-10-settings-master-detail)', () => {
  /** AC5 的入口：client 没有可直写的错误 setter（只有 getLast /
   *  subscribe / reset 导出），所以走真实路径——让一次 HumanApi 调用
   *  （mount 后的 listWorkspaces 重试）吃到一个 401 响应，由 client 自己
   *  记录状态并广播。 */
  async function recordUnauthorized(): Promise<void> {
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ error: 'unauthorized' }), { status: 401 }))
    await act(async () => {
      await getApi().listWorkspaces().catch(() => {}) // 401 是预期，吞掉
    })
  }

  it('AC1: 设置 opens the master-detail page above the workspace canvas, and leaving clears it', async () => {
    snapshot({ runtimes: [runtime], agents: [agent] })
    renderApp()
    // 初始不在设置页（也不受 onboarding 影响——seeded workspace 抑制了它）。
    expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()

    // rail 底部入口「设置」→ settings 视图。
    fireEvent.click(screen.getByRole('button', { name: '设置' }))

    // master-detail：左侧「设置模块」列表 = 注册表全序（先通用后连接），
    // 默认选中第一项「通用」，右侧是通用详情（无连接表单）。
    const list = screen.getByRole('list', { name: '设置模块' })
    const rows = within(list).getAllByRole('button')
    expect(rows.map((r) => r.textContent)).toEqual(['通用', '模型', '连接'])
    expect(within(list).getByRole('button', { name: '通用' })).toHaveAttribute('aria-current', 'true')
    // 右侧：通用详情的标题 + 主题单选组；getConfig 不被通用详情触发。
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: '主题' })).toBeInTheDocument()
    expect(bridge.getConfig).not.toHaveBeenCalled()
    // 点「连接」行：右侧换成连接表单（标题 + getConfig + 「模式」字段）。
    fireEvent.click(within(list).getByRole('button', { name: '连接' }))
    expect(within(list).getByRole('button', { name: '连接' })).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
    await vi.waitFor(() => expect(bridge.getConfig).toHaveBeenCalledTimes(1))
    await vi.waitFor(() => expect(screen.getByLabelText(/模式/)).toBeInTheDocument())
    // 不是弹窗：页面上不存在任何 dialog。
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    // rail 按钮选中态（aria-pressed，底部工具组不是 tablist）。
    expect(screen.getByRole('button', { name: '设置' })).toHaveAttribute('aria-pressed', 'true')
    expect(realtimeStore.getView()).toBe('settings')

    // 切回 Issues：设置页消失、选中态消失、视图回到 issues。
    fireEvent.click(screen.getByRole('tab', { name: 'Issues' }))
    expect(screen.queryByRole('list', { name: '设置模块' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '设置' })).not.toHaveAttribute('aria-pressed')
    expect(realtimeStore.getView()).toBe('issues')
  })

  it('AC5/AC7: the 401 banner\'s 打开连接设置 lands on the 连接 section, and 通用 is one click away', async () => {
    snapshot({ runtimes: [runtime], agents: [agent] })
    renderApp()
    // wsState 初始即 'connecting'（非 open），只要记录一条 401 横幅就该出现。
    expect(realtimeStore.getWsState()).not.toBe('open')
    await recordUnauthorized()
    const openSettings = await screen.findByRole('button', { name: '打开连接设置' })
    fireEvent.click(openSettings)
    expect(screen.getByRole('list', { name: '设置模块' })).toBeInTheDocument()
    // AC7（12-10-settings-general-theme）：横幅入口直达「连接」——
    // initialSection='connection' 让选中态落在「连接」而非新的默认「通用」。
    const settingsList = screen.getByRole('list', { name: '设置模块' })
    expect(within(settingsList).getByRole('button', { name: '连接' })).toHaveAttribute('aria-current', 'true')
    expect(within(settingsList).getByRole('button', { name: '通用' })).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
    await vi.waitFor(() => expect(bridge.getConfig).toHaveBeenCalled())
    // 随后点「通用」可切到通用详情（主题单选组出现）。
    fireEvent.click(within(settingsList).getByRole('button', { name: '通用' }))
    expect(within(settingsList).getByRole('button', { name: '通用' })).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: '主题' })).toBeInTheDocument()
  })

  it('AC7 robustness: the banner click lands on 连接 even when the settings view is already open on 通用', async () => {
    snapshot({ runtimes: [runtime], agents: [agent] })
    renderApp()
    // 先从 rail 进入设置页（落「通用」），401 横幅在其上出现后点击它。
    fireEvent.click(screen.getByRole('button', { name: '设置' }))
    expect(
      within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '通用' }),
    ).toHaveAttribute('aria-current', 'true')
    await recordUnauthorized()
    const openSettings = await screen.findByRole('button', { name: '打开连接设置' })
    fireEvent.click(openSettings)
    // view 未变（setView 同值 no-op）：必须靠 App 的 key={settingsSection}
    // 重挂载把 initialSection 换成 'connection'，否则会停在「通用」。
    const settingsList = screen.getByRole('list', { name: '设置模块' })
    expect(within(settingsList).getByRole('button', { name: '连接' })).toHaveAttribute('aria-current', 'true')
    expect(within(settingsList).getByRole('button', { name: '通用' })).not.toHaveAttribute('aria-current')
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
    await vi.waitFor(() => expect(bridge.getConfig).toHaveBeenCalled())
  })

  it('R6: the rail 设置 entry lands on 通用 even when the settings view is already open on 连接', async () => {
    snapshot({ runtimes: [runtime], agents: [agent] })
    renderApp()
    // 进入设置页后手动切到「连接」。
    fireEvent.click(screen.getByRole('button', { name: '设置' }))
    fireEvent.click(within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '连接' }))
    await vi.waitFor(() => expect(bridge.getConfig).toHaveBeenCalled())
    // 再点 rail「设置」：view 不变（no-op），靠 key 重挂载回落「通用」。
    fireEvent.click(screen.getByRole('button', { name: '设置' }))
    const settingsList = screen.getByRole('list', { name: '设置模块' })
    expect(within(settingsList).getByRole('button', { name: '通用' })).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: '连接' })).not.toBeInTheDocument()
  })

  it('AC6: 设置 renders above onboarding without dialing a workspace socket, and onboarding returns on Issues', async () => {
    realtimeStore.reset()
    fetchMock.mockImplementation(async () => new Response(JSON.stringify({ workspaces: [] }), { status: 200 }))
    renderApp()
    // 服务器无 workspace → onboarding 显示；无选择 → 无 workspace socket。
    await vi.waitFor(() => expect(screen.getByTestId('onboarding-page')).toBeInTheDocument())
    connectSpies.connectRealtime.mockClear()

    fireEvent.click(screen.getByRole('button', { name: '设置' }))
    // 设置页盖在 onboarding 之上（R6/D1：自救入口不被 onboarding 拦住）。
    expect(screen.queryByTestId('onboarding-page')).not.toBeInTheDocument()
    expect(screen.getByRole('list', { name: '设置模块' })).toBeInTheDocument()

    // 切回 Issues：onboarding 照常顶替回来。
    fireEvent.click(screen.getByRole('tab', { name: 'Issues' }))
    expect(screen.getByTestId('onboarding-page')).toBeInTheDocument()

    // 全程没有为设置页建立任何 workspace socket。
    expect(connectSpies.connectRealtime).not.toHaveBeenCalled()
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
