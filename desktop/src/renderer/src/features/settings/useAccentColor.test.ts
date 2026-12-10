import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { ACCENT_STORAGE_KEY } from './accent-palettes'

// store 是模块级的，首次 getStore() 才读 storage 并挂 data-accent。要与 kit
// useTheme.test.ts 同形：每条用例 resetModules + 动态 import，这样「首次加载
// 回显」「默认不写回」这些只在创建瞬间成立的事实都能被观测。动态 import 的
// 模块内部 import './accent-palettes' 也会被重新加载，但它是无状态常量表，
// 没有影响。resetModules 后 @testing-library/react 也是新实例，act /
// renderHook 必须从同一个动态导入里取（不能静态 import，否则操作的是旧实例）。

type Mod = typeof import('./useAccentColor')

const html = document.documentElement

async function loadFresh(): Promise<Mod> {
  return import('./useAccentColor')
}

beforeEach(() => {
  vi.resetModules()
  window.localStorage.clear()
  html.removeAttribute('data-accent')
})

afterEach(() => {
  window.localStorage.clear()
  html.removeAttribute('data-accent')
})

describe('useAccentColor 首次加载', () => {
  it('无存储值 → 默认 紫：挂 data-accent="purple"，且不写回 storage', async () => {
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    const { result } = rtl.renderHook(() => mod.useAccentColor())
    expect(result.current.accent).toBe('purple')
    expect(html.getAttribute('data-accent')).toBe('purple')
    expect(window.localStorage.getItem(ACCENT_STORAGE_KEY)).toBeNull()
  })

  it('存储值合法 → 原样挂载并回显', async () => {
    window.localStorage.setItem(ACCENT_STORAGE_KEY, 'green')
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    const { result } = rtl.renderHook(() => mod.useAccentColor())
    expect(result.current.accent).toBe('green')
    expect(html.getAttribute('data-accent')).toBe('green')
  })

  it('存储值非法 → 回退 紫，不改写 storage', async () => {
    window.localStorage.setItem(ACCENT_STORAGE_KEY, 'neon')
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    const { result } = rtl.renderHook(() => mod.useAccentColor())
    expect(result.current.accent).toBe('purple')
    expect(html.getAttribute('data-accent')).toBe('purple')
    expect(window.localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('neon')
  })
})

describe('setAccentColor', () => {
  it('写 storage、挂 data-accent、更新快照并通知已挂载的订阅者', async () => {
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    const { result } = rtl.renderHook(() => mod.useAccentColor())
    rtl.act(() => mod.setAccentColor('blue'))
    expect(window.localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('blue')
    expect(html.getAttribute('data-accent')).toBe('blue')
    expect(result.current.accent).toBe('blue')
    expect(mod.getAccentColor()).toBe('blue')
  })

  it('连续切换：属性与存储值都被替换', async () => {
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    rtl.act(() => mod.setAccentColor('teal'))
    rtl.act(() => mod.setAccentColor('orange'))
    expect(html.getAttribute('data-accent')).toBe('orange')
    expect(window.localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('orange')
  })

  it('存 紫 是普通选择（持久化，不当成「未设置」）', async () => {
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    rtl.act(() => mod.setAccentColor('red'))
    rtl.act(() => mod.setAccentColor('purple'))
    expect(window.localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('purple')
    expect(html.getAttribute('data-accent')).toBe('purple')
  })

  it('不碰明暗维度：.dark 与 localStorage["theme"] 原样', async () => {
    const mod = await loadFresh()
    const rtl = await import('@testing-library/react')
    html.classList.add('dark')
    window.localStorage.setItem('theme', 'dark')
    rtl.act(() => mod.setAccentColor('blue'))
    expect(html.classList.contains('dark')).toBe(true)
    expect(window.localStorage.getItem('theme')).toBe('dark')
  })
})

describe('localStorage 抛异常（隐私模式）', () => {
  it('读不到 → 默认 紫 且不崩；写入失败时本次会话内仍然生效', async () => {
    const getItem = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    try {
      const mod = await loadFresh()
      const rtl = await import('@testing-library/react')
      const { result } = rtl.renderHook(() => mod.useAccentColor())
      expect(result.current.accent).toBe('purple')
      expect(html.getAttribute('data-accent')).toBe('purple')
      // 写入失败时本次会话内仍然生效（与 kit setTheme 同语义）。
      rtl.act(() => mod.setAccentColor('blue'))
      expect(html.getAttribute('data-accent')).toBe('blue')
      expect(result.current.accent).toBe('blue')
    } finally {
      getItem.mockRestore()
      setItem.mockRestore()
    }
  })
})
