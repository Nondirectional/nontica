// AC5（PRD 12-10-settings-general-theme）：存储值的回显——预置
// localStorage['theme'] 再渲染，「深色」选中；预置非法值「跟随系统」选中。
//
// 为什么单独一个文件：kit 的主题 store 是模块级、按 storage key 缓存的
// （stores Map），首次 useTheme 时才从 localStorage 读初值；普通测试文件里
// 模块早已加载，之后再改 localStorage 不会重读。这里用 vi.resetModules() +
// 动态 import() 保证「先写 localStorage、再首次加载 kit 模块」的顺序。
// 注意 resetModules 后 @testing-library/react 也是新实例，因此 screen /
// cleanup 都从同一个动态导入里取，每条用例显式调用本文件的 cleanup 实例。
//
// 已知无害泄漏：每条用例动态 import 的 @non/ui 都是新副本，它在模块加载
// 时向 matchMedia 桩注册一个 change 监听且永不退订（useTheme.ts）；桩是
// setup.ts 自建的、只在本文件内累积，无功能影响。但不要把这种写法照搬到
// 几十条用例的文件里。

import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'

// GeneralPanel 不碰 window.nontica。仍然装一个全 spy 的桥：任何意外触达
// 都会以「spy 被调用过」的形式暴露，而不是在测试环境里静默抛 TypeError。
const nonticaMock = vi.hoisted(() => ({
  getConfig: vi.fn(),
  saveConfig: vi.fn(),
  restart: vi.fn(),
  setTheme: vi.fn(),
}))

const THEME_KEY = 'theme'

beforeEach(() => {
  window.localStorage.clear()
  document.documentElement.classList.remove('dark')
  nonticaMock.getConfig.mockReset()
  nonticaMock.saveConfig.mockReset()
  nonticaMock.restart.mockReset()
  nonticaMock.setTheme.mockReset()
  Object.defineProperty(window, 'nontica', { configurable: true, value: nonticaMock })
  // 模块注册表整体作废：下一条用例的动态 import 会拿到全新加载的
  // @non/ui（含主题 store）与 GeneralPanel。
  vi.resetModules()
})

afterEach(() => {
  window.localStorage.clear()
  document.documentElement.classList.remove('dark')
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

describe('GeneralPanel 回显已存储的主题（AC5）', () => {
  it('stored theme=dark is reflected: 深色 checked and <html>.dark set', async () => {
    window.localStorage.setItem(THEME_KEY, 'dark')
    const { screen, cleanup } = await renderFresh()

    const dark = await screen.findByRole('radio', { name: '深色' })
    expect(dark).toHaveAttribute('data-state', 'checked')
    expect(dark).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('radio', { name: '浅色' })).toHaveAttribute('data-state', 'unchecked')
    // 防白闪脚本与 useTheme 同逻辑：预置 dark → <html> 直接带 dark 类。
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    cleanup()
  })

  it('an invalid stored value falls back to 跟随系统', async () => {
    window.localStorage.setItem(THEME_KEY, 'neon')
    const { screen, cleanup } = await renderFresh()

    const system = await screen.findByRole('radio', { name: '跟随系统' })
    expect(system).toHaveAttribute('data-state', 'checked')
    expect(screen.getByRole('radio', { name: '深色' })).not.toHaveAttribute('data-state', 'checked')
    // 非法值按 system 处理 → jsdom matchMedia 恒浅色 → 无 dark 类。
    expect(document.documentElement.classList.contains('dark')).toBe(false)
    cleanup()
  })

  it('a missing stored value shows 跟随系统 (no localStorage entry)', async () => {
    // 不写 localStorage：缺失同样按 system 处理。
    const { screen, cleanup } = await renderFresh()
    const system = await screen.findByRole('radio', { name: '跟随系统' })
    expect(system).toHaveAttribute('data-state', 'checked')
    cleanup()
  })
})
