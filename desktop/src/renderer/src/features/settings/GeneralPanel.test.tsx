// GeneralPanel tests (12-10-settings-general-theme): the「通用」detail
// panel renders a「主题」RadioGroup bound to kit useTheme (localStorage
// ['theme'] + <html>.dark) — selecting an option applies it immediately,
// with no「保存」button and no window.nontica traffic. The「stored value
// is reflected on first mount」cases (PRD AC5) live in
// GeneralPanel.stored-theme.test.tsx, because the kit theme store is
// module-level and cached per key: only a fresh module load (vi.resetModules
// + dynamic import) after seeding localStorage can observe the first read.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, within } from '@testing-library/react'
import { ToastProvider, TooltipProvider } from '@non/ui'
import { GeneralPanel } from './GeneralPanel'

// GeneralPanel 不碰 window.nontica；仍然装一个全 mock 的桥，任何意外触达
// （如未来有人在这里加了 getConfig）都会以显式 mock 函数的形式暴露出来，
// 而不是在测试环境里静默抛 TypeError。
const nonticaMock = vi.hoisted(() => ({
  getConfig: vi.fn(),
  saveConfig: vi.fn(),
  restart: vi.fn(),
  setTheme: vi.fn(),
}))

const THEME_KEY = 'theme'

function renderPanel(): void {
  render(
    <ToastProvider>
      <TooltipProvider>
        <GeneralPanel />
      </TooltipProvider>
    </ToastProvider>,
  )
}

beforeEach(() => {
  cleanup()
  window.localStorage.removeItem(THEME_KEY)
  document.documentElement.classList.remove('dark')
  nonticaMock.getConfig.mockReset()
  nonticaMock.saveConfig.mockReset()
  nonticaMock.restart.mockReset()
  nonticaMock.setTheme.mockReset()
  Object.defineProperty(window, 'nontica', { configurable: true, value: nonticaMock })
})

afterEach(() => {
  cleanup()
  window.localStorage.removeItem(THEME_KEY)
  document.documentElement.classList.remove('dark')
})

describe('GeneralPanel 主题单选', () => {
  it('renders the 主题 radiogroup with 浅色/深色/跟随系统 and no 保存 button', () => {
    renderPanel()

    // AC3：组可访问名「主题」，三个 radio 依次为浅色 / 深色 / 跟随系统。
    const group = screen.getByRole('radiogroup', { name: '主题' })
    expect(group).toBeInTheDocument()
    const radios = within(group).getAllByRole('radio')
    expect(radios).toHaveLength(3)
    expect(radios.map((r) => r.id)).toEqual(['general-theme-light', 'general-theme-dark', 'general-theme-system'])
    // 横排：kit 默认带 flex-col，这里靠追加的 flex-row 覆盖（两者并存，
    // 构建产物里 .flex-row 在后胜出）。删掉 flex-row 此断言变红。
    expect(group).toHaveClass('flex-row')
    expect(screen.getByRole('radio', { name: '浅色' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: '深色' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: '跟随系统' })).toBeInTheDocument()

    // AC4 的渲染面：没有「保存」按钮，渲染本身也不碰 window.nontica
    // （点击后的「不保存、不上报」断言在下方点击用例里）。
    expect(screen.queryByRole('button', { name: '保存' })).not.toBeInTheDocument()
    expect(nonticaMock.getConfig).not.toHaveBeenCalled()
    expect(nonticaMock.setTheme).not.toHaveBeenCalled()
  })

  it('clicking 深色 checks it, toggles <html>.dark and stores theme=dark', () => {
    renderPanel()

    // localStorage 为空 → useTheme 按 system 处理 → jsdom matchMedia 恒浅色
    // → 初始无 dark 类、无选中项之外的 checked。
    expect(document.documentElement.classList.contains('dark')).toBe(false)

    fireEvent.click(screen.getByRole('radio', { name: '深色' }))
    const dark = screen.getByRole('radio', { name: '深色' })
    expect(dark).toHaveAttribute('data-state', 'checked')
    expect(dark).toHaveAttribute('aria-checked', 'true')
    // R3：选即生效——setTheme 立即切换 <html>.dark 并持久化到 localStorage。
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    expect(window.localStorage.getItem(THEME_KEY)).toBe('dark')
    // AC4 的交互面：切换后也不碰 window.nontica——没有保存/重启语义，
    // 上报标题栏颜色是 App.tsx 的 effect，不经过本面板。
    expect(nonticaMock.saveConfig).not.toHaveBeenCalled()
    expect(nonticaMock.restart).not.toHaveBeenCalled()
    expect(nonticaMock.setTheme).not.toHaveBeenCalled()
  })

  it('clicking 浅色 keeps <html> light and stores theme=light', () => {
    renderPanel()

    fireEvent.click(screen.getByRole('radio', { name: '浅色' }))
    expect(screen.getByRole('radio', { name: '浅色' })).toHaveAttribute('data-state', 'checked')
    expect(screen.getByRole('radio', { name: '深色' })).toHaveAttribute('data-state', 'unchecked')
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    expect(window.localStorage.getItem(THEME_KEY)).toBe('light')
  })

  it('clicking 跟随系统 stores theme=system and resolves light under the jsdom stub', () => {
    renderPanel()

    fireEvent.click(screen.getByRole('radio', { name: '跟随系统' }))
    expect(screen.getByRole('radio', { name: '跟随系统' })).toHaveAttribute('data-state', 'checked')
    expect(window.localStorage.getItem(THEME_KEY)).toBe('system')
    // setup.ts 的 matchMedia 桩恒 matches:false（系统浅色）→ system 解析为浅色。
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })

  it('re-renders the group value after switching (controlled RadioGroup follows useTheme)', () => {
    renderPanel()

    // 连续切换：受控 value 来自 useTheme().theme，选中态随每次写入同步。
    fireEvent.click(screen.getByRole('radio', { name: '深色' }))
    expect(screen.getByRole('radio', { name: '深色' })).toHaveAttribute('data-state', 'checked')
    fireEvent.click(screen.getByRole('radio', { name: '浅色' }))
    expect(screen.getByRole('radio', { name: '深色' })).toHaveAttribute('data-state', 'unchecked')
    expect(screen.getByRole('radio', { name: '浅色' })).toHaveAttribute('data-state', 'checked')
    expect(window.localStorage.getItem(THEME_KEY)).toBe('light')
  })
})
