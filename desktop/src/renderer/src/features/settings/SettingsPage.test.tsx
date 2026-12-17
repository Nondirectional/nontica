// SettingsPage tests (12-10-settings-master-detail, updated by
// 12-10-settings-general-theme): the master-detail 设置页 — the left
// 「设置模块」list holds exactly the SECTIONS registry (three rows「通用」
// /「模型」/「连接」in registry order, aria-current on the selected one,
// default = first row), the right column renders the section's panel
// (GeneralPanel / ModelPanel / ConnectionPanel) under its heading; the sidebar fold
// preference under `nontica.sidebar.settings` hides the panel behind the
// collapsed bar and 展开列表 brings it back. The connection section flows
// through the real ConnectionPanel, so the window.nontica bridge
// (getConfig / saveConfig / restart) is mocked; the general section needs
// no bridge at all (it only touches kit useTheme → localStorage['theme']).

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, within, waitFor, fireEvent } from '@testing-library/react'
import { ToastProvider, TooltipProvider } from '@non/ui'
import { SettingsPage } from './SettingsPage'
import { realtimeStore } from '../../store/realtime'
import type { PublicDesktopConfig } from '../../../../shared/types'

const { getConfigMock, saveConfigMock, restartMock, requestRealtimeRedialMock } = vi.hoisted(() => ({
  getConfigMock: vi.fn(),
  saveConfigMock: vi.fn(),
  restartMock: vi.fn(),
  requestRealtimeRedialMock: vi.fn(),
}))

// ConnectionPanel 只用 realtime/ws 的 requestRealtimeRedial，其余保持不导
// 入即可（同 ConnectionPanel.test.tsx 的做法）。
vi.mock('../../realtime/ws', () => ({
  requestRealtimeRedial: requestRealtimeRedialMock,
}))

const baseConfig: PublicDesktopConfig = {
  database_url: 'postgres://db/local',
  bind_addr: '127.0.0.1',
  port: 8080,
  mode: 'local',
  remote_url: '',
  has_daemon_token: true,
  has_human_token: false,
  max_concurrent: 4,
  pi_executable: 'pi',
  codex_executable: 'codex',
  providers: ['pi'],
}

const SIDEBAR_KEY = 'nontica.sidebar.settings'
// kit 的主题 store 是模块级、按 key 缓存的：首次 useTheme 从 localStorage
// 读初值后不再重读，而本文件又 mock 不了 @non/ui（SettingsPage 经 barrel
// 导入）。因此本文件只断言「选中态/标题/表单」这类与主题初值无关的行为，
// 每条用例前清掉 localStorage['theme']，避免前序用例写入的 'dark' 等残留
// 漂移 GeneralPanel 的初始渲染（主题回显的专项测试在 GeneralPanel.test.tsx
// / GeneralPanel.stored-theme.test.tsx）。
const THEME_KEY = 'theme'

function renderPage(initialSection?: string): void {
  render(
    <ToastProvider>
      <TooltipProvider>
        <SettingsPage initialSection={initialSection} />
      </TooltipProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  // ModelPanel 读 realtime store 的 current workspace；无 workspace 时它渲染
  // 降级态（下面的「点模型」用例依赖这一点）。
  realtimeStore.reset()
  window.localStorage.removeItem(SIDEBAR_KEY)
  window.localStorage.removeItem(THEME_KEY)
  document.documentElement.classList.remove('dark')
  saveConfigMock.mockReset()
  restartMock.mockReset()
  requestRealtimeRedialMock.mockReset()
  saveConfigMock.mockResolvedValue({ ...baseConfig })
  // ConnectionPanel 挂载即读 config：统一给默认返回值，「通用不读 config」
  // 用例断言 not.toHaveBeenCalled() 不受影响。
  getConfigMock.mockResolvedValue({ ...baseConfig })
  restartMock.mockResolvedValue(undefined)
  Object.defineProperty(window, 'nontica', {
    configurable: true,
    value: { getConfig: getConfigMock, saveConfig: saveConfigMock, restart: restartMock },
  })
})

afterEach(() => {
  cleanup()
  window.localStorage.removeItem(SIDEBAR_KEY)
  window.localStorage.removeItem(THEME_KEY)
  document.documentElement.classList.remove('dark')
})

describe('SettingsPage', () => {
  it('renders the 设置模块 list with 通用 first and the 通用 panel on the right (no config read)', () => {
    renderPage()

    // AC1：左侧列表 = 注册表全序（通用 → 模型 → 连接），默认选中注册表第一项。
    const list = screen.getByRole('list', { name: '设置模块' })
    const rows = within(list).getAllByRole('button')
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('通用')
    expect(rows[1]).toHaveTextContent('模型')
    expect(rows[2]).toHaveTextContent('连接')
    expect(rows[0]).toHaveAttribute('aria-current', 'true')
    expect(rows[0]).toHaveAttribute('data-settings-selected')
    expect(rows[1]).not.toHaveAttribute('aria-current')

    // 右侧：「通用」详情（GeneralPanel 的标题行 + 主题单选组）。
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: '主题' })).toBeInTheDocument()
    // 通用详情不读 desktop config：getConfig 一次都不该被调用
    // （GeneralPanel 只经 kit useTheme 读写 localStorage）。
    expect(getConfigMock).not.toHaveBeenCalled()
  })

  it('switches to 连接 on click (config read + form) and back to 通用', async () => {
    renderPage()

    // AC2：点「连接」→ aria-current 移过去，右侧换成 ConnectionPanel，
    // 真正发起 getConfig 并渲染出连接表单。
    fireEvent.click(within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '连接' }))
    expect(
      within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '连接' }),
    ).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalledTimes(1))
    await waitFor(() => {
      expect(screen.getByLabelText(/模式/)).toBeInTheDocument()
    })
    expect(screen.getByRole('checkbox', { name: 'Pi' })).toBeChecked()
    expect(screen.getByText(/daemon 配置中的凭据只有 daemon_token/)).toBeInTheDocument()
    expect(screen.queryByRole('radiogroup', { name: '主题' })).not.toBeInTheDocument()

    // 再点「通用」→ 回到通用详情，连接表单卸载。
    fireEvent.click(within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '通用' }))
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: '主题' })).toBeInTheDocument()
    expect(screen.queryByLabelText(/模式/)).not.toBeInTheDocument()
  })

  it('lands on 连接 when initialSection="connection" (banner deep-link, R6)', () => {
    renderPage('connection')
    // AC7 的组件侧：横幅入口传 'connection' → 首次挂载即选中「连接」。
    expect(
      within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '连接' }),
    ).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
  })

  it('falls back to 通用 when initialSection is unknown (no white screen)', () => {
    renderPage('nope')
    // active 回退逻辑：不在注册表的 key 回退到注册表第一项。
    expect(
      within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '通用' }),
    ).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '通用' })).toBeInTheDocument()
  })

  it('honours the folded sidebar preference: collapsed bar replaces the panel until 展开列表', () => {
    // useSidebarState 在首次 render 时读取 readPref，必须先写偏好再渲染。
    window.localStorage.setItem(SIDEBAR_KEY, JSON.stringify({ width: 280, collapsed: true }))
    renderPage()

    // AC2（折叠）：面板隐藏（aria-hidden + 折叠条上的展开按钮出现）。
    expect(screen.getByRole('button', { name: '展开列表' })).toBeInTheDocument()
    expect(screen.getByTestId('sidebar-panel')).toHaveAttribute('aria-hidden')

    // 点击展开：面板回来，模块行可见（注册表三行都在）。
    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    const list = screen.getByRole('list', { name: '设置模块' })
    expect(within(list).getByRole('button', { name: '通用' })).toBeInTheDocument()
    expect(within(list).getByRole('button', { name: '模型' })).toBeInTheDocument()
    expect(within(list).getByRole('button', { name: '连接' })).toBeInTheDocument()
  })

  it('switches to 模型 and renders its disabled state without a workspace', () => {
    renderPage()
    fireEvent.click(within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '模型' }))
    expect(
      within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '模型' }),
    ).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('heading', { name: '模型' })).toBeInTheDocument()
    // No current workspace in this test: the module degrades instead of breaking.
    expect(screen.getByText(/先选择一个工作区/)).toBeInTheDocument()
    expect(getConfigMock).not.toHaveBeenCalled()
  })
})
