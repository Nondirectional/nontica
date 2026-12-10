// 主题色运行时 store（12-10-settings-theme-color）：与 kit 的 useTheme 同构的
// 第二个外观维度——模块级 store + useSyncExternalStore，写 localStorage['accent']
// 并在 <html> 上挂 data-accent="<key>"，由 index.css 的 [data-accent] 规则覆盖
// --accent / --accent-fg / --accent-soft。与明暗模式完全正交：不碰 .dark、不碰
// localStorage['theme']、不碰 window.nontica（PRD R5 / R8）。
//
// 为什么不进 RealtimeStore：主题色是设备级 UI 偏好，没有 workspace / WS 语义，
// 唯一读者是 GeneralPanel（和 theme、侧栏宽度同类，PRD D4）。
//
// 首屏防闪色不在这里：index.html 的内联脚本在 bundle 之前读 localStorage['accent']
// 并挂 data-accent（内联脚本无法 import，所以它是一份手拷；accent-palettes.test
// 把它的 key 列表锁到色板表上）。本模块刻意不导出 applyStoredAccentColor 之类
// 的「防闪函数」——kit 的 applyStoredTheme 之所以存在，是因为它能从
// `@non/ui/theme/preload` 子路径被消费方的 index.html 真正 import；这里没有这条路，
// 一个零调用方的导出只会误导人以为它是单一真源。getStore() 首次创建时自己
// 调 applyToDocument(readSetting())，与内联脚本等价，是 bundle 内的兜底。
//
// 存储语义（PRD R4 / D7）：缺失或非法 → 按默认「紫」处理，且**不写回** storage
// ——打开一次设置页不应产生 storage 写入；「紫」本身是普通选项，选了就存。
// data-accent 的挂载规则：默认值也挂（data-accent="purple"），这样 index.css 的
// 紫色板规则与 kit :root 现值是同一组数，DOM 上永远有一个明确的当前值可读，
// 测试与调试都不必区分「未设置」与「设为紫」。

import { useSyncExternalStore } from 'react'
import {
  ACCENT_STORAGE_KEY,
  DEFAULT_ACCENT,
  parseAccentColor,
} from './accent-palettes'
import type { AccentColor } from './accent-palettes'

/** <html> 上承载主题色的属性名（index.css 以属性选择器覆盖令牌）。 */
export const ACCENT_ATTR = 'data-accent'

function readSetting(): AccentColor {
  try {
    return parseAccentColor(localStorage.getItem(ACCENT_STORAGE_KEY))
  } catch {
    // 隐私模式等 localStorage 不可用：按默认处理
    return DEFAULT_ACCENT
  }
}

function applyToDocument(accent: AccentColor): void {
  document.documentElement.setAttribute(ACCENT_ATTR, accent)
}

interface AccentStore {
  state: { accent: AccentColor }
  listeners: Set<() => void>
}

// 与 kit useTheme 一样：模块加载 / 首次订阅时才读 storage 一次并挂属性。
// 测试「存储值回显」因此需要 vi.resetModules + 动态 import（GeneralPanel.
// stored-theme.test.tsx 的既有套路）。
let store: AccentStore | null = null

function getStore(): AccentStore {
  if (!store) {
    const accent = readSetting()
    applyToDocument(accent)
    store = { state: { accent }, listeners: new Set() }
  }
  return store
}

/** 规范契约：写 localStorage['accent']、挂 <html data-accent>、通知订阅者。 */
export function setAccentColor(accent: AccentColor): void {
  try {
    localStorage.setItem(ACCENT_STORAGE_KEY, accent)
  } catch {
    // 写入失败（隐私模式）时本次会话内仍然生效
  }
  const current = getStore()
  applyToDocument(accent)
  current.state = { accent }
  current.listeners.forEach((listener) => listener())
}

/** 当前主题色（非响应式读取；组件里用 useAccentColor）。 */
export function getAccentColor(): AccentColor {
  return getStore().state.accent
}

/** 主题色 hook；setAccentColor 已是模块级函数，这里一并提供便于就近使用。 */
export function useAccentColor(): { accent: AccentColor } {
  const snap = useSyncExternalStore(
    (callback) => {
      const current = getStore()
      current.listeners.add(callback)
      return () => {
        current.listeners.delete(callback)
      }
    },
    () => getStore().state,
    // 第三参（getServerSnapshot）对纯客户端渲染（main.tsx 只用 createRoot）是非必要的，
    // 这里防御性地给出且与 getSnapshot 同引用：React 19 在客户端首挂载时也会调一次
    // 并要求两者返回同一对象。kit useTheme 用的是两参形式，两种都可运行。
    () => getStore().state,
  )
  return snap
}
