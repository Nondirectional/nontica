// GeneralPanel tests (12-10-settings-general-theme): the「通用」detail
// panel renders a「主题」RadioGroup bound to kit useTheme (localStorage
// ['theme'] + <html>.dark) — selecting an option applies it immediately,
// with no「保存」button and no window.nontica traffic. The「stored value
// is reflected on first mount」cases (PRD AC5) live in
// GeneralPanel.stored-theme.test.tsx, because the kit theme store is
// module-level and cached per key: only a fresh module load (vi.resetModules
// + dynamic import) after seeding localStorage can observe the first read.

import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, within, act } from '@testing-library/react'
import { ToastProvider, TooltipProvider } from '@non/ui'
import { GeneralPanel } from './GeneralPanel'
import { setAccentColor } from './useAccentColor'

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

// ---------------------------------------------------------------------------
// 主题色（12-10-settings-theme-color，PRD AC1 / AC2 / AC3 / AC7 / AC8）
//
// jsdom 不加载 index.css，`getComputedStyle(html).getPropertyValue('--accent')`
// 在这里永远为空——「变量真的变了」只能在真机验证（Headless caveat）。测试锁
// 的是 CSS 规则的唯一输入：<html data-accent> 属性 + localStorage['accent']。
// 「首次挂载回显存储值」（AC4 / AC5）需要 resetModules，见 GeneralPanel.accent.test.tsx。
// ---------------------------------------------------------------------------

describe('GeneralPanel 主题色单选', () => {
  const ACCENT_KEY = 'accent'
  const html = document.documentElement

  // store 是模块级缓存的：只删 DOM 属性 / storage 不会把 store 挪离默认值「紫」。
  // 而 Radix 对「点击已选中项」不发 onValueChange——如果 store 仍是 purple，
  // 点「紫」就什么都不发生，断言 data-accent 就只剩 beforeEach 刚删掉的 null。
  // 这个依赖执行顺序（前面有没用例把 store 挪走过）的用例在 --sequence.shuffle
  // 下会红（12-10 评审发现）。所以 beforeEach 真正把 store 挪到「红」：一个
  // 非默认、也不是任何用例目标色的值，每条用例都从同一个已知状态出发。
  beforeEach(() => {
    window.localStorage.removeItem(ACCENT_KEY)
    act(() => setAccentColor('red'))
  })

  afterEach(() => {
    window.localStorage.removeItem(ACCENT_KEY)
    html.removeAttribute('data-accent')
  })

  it('renders the 主题色 radiogroup with 6 swatch radios 紫/蓝/青/绿/橙/红 (AC7)', () => {
    renderPanel()

    const group = screen.getByRole('radiogroup', { name: '主题色' })
    expect(group).toBeInTheDocument()
    expect(group).toHaveClass('flex-row')
    const radios = within(group).getAllByRole('radio')
    expect(radios.map((r) => r.id)).toEqual([
      'general-accent-purple',
      'general-accent-blue',
      'general-accent-teal',
      'general-accent-green',
      'general-accent-orange',
      'general-accent-red',
    ])
    for (const name of ['紫', '蓝', '青', '绿', '橙', '红']) {
      expect(screen.getByRole('radio', { name })).toBeInTheDocument()
    }
    // 色块 aria-hidden：可访问名由 label 文本承载，状态不得只靠颜色区分（R7）。
    const swatches = group.querySelectorAll('.accent-swatch')
    expect(swatches).toHaveLength(6)
    swatches.forEach((swatch) => expect(swatch).toHaveAttribute('aria-hidden', 'true'))
    // 色块靠内联候选变量带色（亮 / 暗各一），不是 style.background 直写（D6）。
    const purple = swatches[0] as HTMLElement
    expect(purple.style.getPropertyValue('--swatch-light')).toBe('#863bff')
    expect(purple.style.getPropertyValue('--swatch-dark')).toBe('#a06fff')
    expect(purple.style.backgroundColor).toBe('')
  })

  it('clicking 蓝 mounts data-accent="blue" and stores accent=blue; nothing hits window.nontica (AC2 / AC8)', () => {
    renderPanel()
    // store 是模块级的：其它用例可能已把它切走，这里以点击后的结果为准。
    fireEvent.click(screen.getByRole('radio', { name: '蓝' }))
    expect(screen.getByRole('radio', { name: '蓝' })).toHaveAttribute('data-state', 'checked')
    expect(html.getAttribute('data-accent')).toBe('blue')
    expect(window.localStorage.getItem(ACCENT_KEY)).toBe('blue')
    expect(nonticaMock.saveConfig).not.toHaveBeenCalled()
    expect(nonticaMock.restart).not.toHaveBeenCalled()
    expect(nonticaMock.setTheme).not.toHaveBeenCalled()
    expect(nonticaMock.getConfig).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: '保存' })).not.toBeInTheDocument()
  })

  it('switching 红 → 紫 → 绿 replaces data-accent and the stored value at every step', () => {
    renderPanel()
    // 起点是 beforeEach 设的「红」；每一步都点一个「当前未选中」的项，
    // 不依赖「点已选中项」这种 Radix 不触发 onValueChange 的路径。
    expect(screen.getByRole('radio', { name: '红' })).toHaveAttribute('data-state', 'checked')
    fireEvent.click(screen.getByRole('radio', { name: '紫' }))
    expect(html.getAttribute('data-accent')).toBe('purple')
    expect(window.localStorage.getItem(ACCENT_KEY)).toBe('purple')
    fireEvent.click(screen.getByRole('radio', { name: '绿' }))
    expect(html.getAttribute('data-accent')).toBe('green')
    expect(window.localStorage.getItem(ACCENT_KEY)).toBe('green')
    expect(screen.getByRole('radio', { name: '紫' })).toHaveAttribute('data-state', 'unchecked')
  })

  it('主题色与明暗正交：切主题色不动 .dark / theme，切主题不动 data-accent / accent (AC3)', () => {
    renderPanel()
    fireEvent.click(screen.getByRole('radio', { name: '深色' }))
    expect(html.classList.contains('dark')).toBe(true)
    fireEvent.click(screen.getByRole('radio', { name: '橙' }))
    expect(html.getAttribute('data-accent')).toBe('orange')
    expect(html.classList.contains('dark')).toBe(true)
    expect(window.localStorage.getItem(THEME_KEY)).toBe('dark')
    fireEvent.click(screen.getByRole('radio', { name: '浅色' }))
    expect(html.classList.contains('dark')).toBe(false)
    expect(html.getAttribute('data-accent')).toBe('orange')
    expect(window.localStorage.getItem(ACCENT_KEY)).toBe('orange')
  })
})
