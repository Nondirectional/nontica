// AC4 / AC5（PRD 12-10-settings-theme-color）：主题色存储值的回显——预置
// localStorage['accent'] 再首次加载，「绿」选中；预置非法值「紫」选中且不改写
// storage；缺失时「紫」选中。
//
// 为什么单独一个文件、为什么 resetModules：useAccentColor 的 store 是模块级的，
// 首次 getStore() 才从 localStorage 读初值并挂 data-accent；普通测试文件里模块
// 早已加载，之后再改 localStorage 不会重读。与 GeneralPanel.stored-theme.test.tsx
// 完全同形（含「resetModules 后 @testing-library/react 也是新实例，screen /
// cleanup 从同一个动态导入里取」和「每条用例动态 import 的 @non/ui 是新副本、向
// matchMedia 桩注册一个永不退订的监听」这两条已知无害泄漏——不要把这种写法
// 照搬到几十条用例的文件里）。

import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'

// GeneralPanel 不碰 window.nontica。仍然装一个全 mock 的桥：任何意外触达
// 都会以显式 mock 函数的形式暴露出来。
const nonticaMock = vi.hoisted(() => ({
  getConfig: vi.fn(),
  saveConfig: vi.fn(),
  restart: vi.fn(),
  setTheme: vi.fn(),
}))

const ACCENT_KEY = 'accent'
const html = document.documentElement

beforeEach(() => {
  window.localStorage.clear()
  html.removeAttribute('data-accent')
  html.classList.remove('dark')
  nonticaMock.getConfig.mockReset()
  nonticaMock.saveConfig.mockReset()
  nonticaMock.restart.mockReset()
  nonticaMock.setTheme.mockReset()
  Object.defineProperty(window, 'nontica', { configurable: true, value: nonticaMock })
  vi.resetModules()
})

afterEach(() => {
  window.localStorage.clear()
  html.removeAttribute('data-accent')
  html.classList.remove('dark')
})

/** 在「localStorage 已预置」的前提下首次加载 kit + GeneralPanel 并渲染。 */
async function renderFresh(): Promise<{
  screen: typeof import('@testing-library/react').screen
  cleanup: () => void
}> {
  const rtl = await import('@testing-library/react')
  const { ToastProvider, TooltipProvider } = await import('@non/ui')
  const { GeneralPanel } = await import('./GeneralPanel')
  rtl.render(
    <ToastProvider>
      <TooltipProvider>
        <GeneralPanel />
      </TooltipProvider>
    </ToastProvider>,
  )
  return { screen: rtl.screen, cleanup: rtl.cleanup }
}

describe('GeneralPanel 回显已存储的主题色（AC4 / AC5）', () => {
  it('stored accent=green is reflected: 绿 checked and <html data-accent="green"> (AC4)', async () => {
    window.localStorage.setItem(ACCENT_KEY, 'green')
    const { screen, cleanup } = await renderFresh()

    const green = await screen.findByRole('radio', { name: '绿' })
    expect(green).toHaveAttribute('data-state', 'checked')
    expect(green).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: '紫' })).toHaveAttribute('data-state', 'unchecked')
    expect(html.getAttribute('data-accent')).toBe('green')
    cleanup()
  })

  it('an invalid stored value falls back to 紫 and is left untouched in storage (AC5)', async () => {
    window.localStorage.setItem(ACCENT_KEY, 'neon')
    const { screen, cleanup } = await renderFresh()

    const purple = await screen.findByRole('radio', { name: '紫' })
    expect(purple).toHaveAttribute('data-state', 'checked')
    expect(screen.getByRole('radio', { name: '蓝' })).not.toHaveAttribute('data-state', 'checked')
    expect(html.getAttribute('data-accent')).toBe('purple')
    // 不写回：打开设置页不应把用户的（哪怕是坏的）存储改掉。
    expect(window.localStorage.getItem(ACCENT_KEY)).toBe('neon')
    cleanup()
  })

  it('a missing stored value shows 紫 (no localStorage entry, nothing written back)', async () => {
    const { screen, cleanup } = await renderFresh()
    const purple = await screen.findByRole('radio', { name: '紫' })
    expect(purple).toHaveAttribute('data-state', 'checked')
    expect(html.getAttribute('data-accent')).toBe('purple')
    expect(window.localStorage.getItem(ACCENT_KEY)).toBeNull()
    cleanup()
  })
})
