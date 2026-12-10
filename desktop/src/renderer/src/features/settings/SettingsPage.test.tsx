// SettingsPage tests (12-10-settings-master-detail): the master-detail
// 设置页 — the left「设置模块」list holds exactly the SECTIONS registry
// (one「连接」row, aria-current), the right column renders the section's
// panel (ConnectionPanel) under a「连接」heading; the sidebar fold preference
// under `nontica.sidebar.settings` hides the panel behind the collapsed bar
// and 展开列表 brings it back. Data flows through the real ConnectionPanel,
// so the window.nontica bridge (getConfig / saveConfig / restart) is mocked.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, within, waitFor, fireEvent } from '@testing-library/react'
import { ToastProvider, TooltipProvider } from '@non/ui'
import { SettingsPage } from './SettingsPage'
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
}

const SIDEBAR_KEY = 'nontica.sidebar.settings'

function renderPage(): void {
  render(
    <ToastProvider>
      <TooltipProvider>
        <SettingsPage />
      </TooltipProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  window.localStorage.removeItem(SIDEBAR_KEY)
  getConfigMock.mockReset()
  saveConfigMock.mockReset()
  restartMock.mockReset()
  requestRealtimeRedialMock.mockReset()
  saveConfigMock.mockResolvedValue({ ...baseConfig })
  restartMock.mockResolvedValue(undefined)
  Object.defineProperty(window, 'nontica', {
    configurable: true,
    value: { getConfig: getConfigMock, saveConfig: saveConfigMock, restart: restartMock },
  })
})

afterEach(() => {
  cleanup()
  window.localStorage.removeItem(SIDEBAR_KEY)
})

describe('SettingsPage', () => {
  it('renders the 设置模块 list with the single 连接 section and its panel on the right', async () => {
    getConfigMock.mockResolvedValue({ ...baseConfig })
    renderPage()

    // AC2：左侧列表存在且只有注册表里的那一项，行自带选中态（唯一模块
    // 恒选中，注册表第一项即默认）。
    const list = screen.getByRole('list', { name: '设置模块' })
    const rows = within(list).getAllByRole('button')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('连接')
    expect(rows[0]).toHaveAttribute('aria-current', 'true')
    expect(rows[0]).toHaveAttribute('data-settings-selected')

    // 右侧：模块标题（ConnectionPanel 的头部）+ 它真的把连接表单渲染出来
    // （getConfig 未 resolve 前字段区为空，等待灌入后出现「模式」字段）。
    expect(screen.getByRole('heading', { name: '连接' })).toBeInTheDocument()
    await waitFor(() => expect(getConfigMock).toHaveBeenCalled())
    await waitFor(() => {
      expect(screen.getByLabelText(/模式/)).toBeInTheDocument()
    })
  })

  it('honours the folded sidebar preference: collapsed bar replaces the panel until 展开列表', () => {
    getConfigMock.mockResolvedValue({ ...baseConfig })
    // useSidebarState 在首次 render 时读取 readPref，必须先写偏好再渲染。
    window.localStorage.setItem(SIDEBAR_KEY, JSON.stringify({ width: 280, collapsed: true }))
    renderPage()

    // AC2（折叠）：面板隐藏（aria-hidden + 折叠条上的展开按钮出现）。
    expect(screen.getByRole('button', { name: '展开列表' })).toBeInTheDocument()
    expect(screen.getByTestId('sidebar-panel')).toHaveAttribute('aria-hidden')

    // 点击展开：面板回来，模块行可见。
    fireEvent.click(screen.getByRole('button', { name: '展开列表' }))
    expect(screen.getByTestId('sidebar-panel')).not.toHaveAttribute('aria-hidden')
    expect(within(screen.getByRole('list', { name: '设置模块' })).getByRole('button', { name: '连接' })).toBeInTheDocument()
  })
})
