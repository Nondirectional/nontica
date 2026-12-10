// 主题色预设表（12-10-settings-theme-color）：设置页「通用 → 外观 → 主题色」
// 的全部候选。每个 key 对应明 / 暗两套 accent 令牌（--accent / --accent-fg /
// --accent-soft），运行时按 <html data-accent> 与 .dark 的组合由 index.css
// 覆盖（见该文件的 [data-accent] 规则块）。
//
// 这里是 nontica 侧唯一允许出现颜色字面量的 TS 文件（kit tokens.css 规定
// 字面量只在该文件；本表是受控例外，理由见 PRD D1）：色板选哪几个色是
// 产品决策，不进通用 kit。字面量只许写在本文件的 ACCENT_PALETTES 表里，
// 其余代码一律经 key 引用；index.css 的 [data-accent] 块必须与本表逐值
// 一致，index.html 防闪脚本里的 key 列表是第三份手拷（accent-palettes.test
// 逐选择器、逐属性比对，并把 index.html 的列表锁到本表上）。
//
// 「紫」取值与 kit tokens.css 的 :root / .dark 现值完全一致，是默认值：
// 没选过主题色的用户视觉零差异（PRD R1）。暗色 accent 不是亮色的简单调亮
// （前景色在暗色下换成深色而非白色），所以每个色板的明 / 暗四个值都是
// 人工定值，不做 hue 派生（PRD D5）。

/** 主题色 key；同时是 localStorage['accent'] 的合法取值与 data-accent 属性值。 */
export type AccentColor = 'purple' | 'blue' | 'teal' | 'green' | 'orange' | 'red'

export interface AccentPalette {
  readonly key: AccentColor
  /** 列表文案（简体中文，D10）。 */
  readonly label: string
  readonly light: AccentTokenValues
  readonly dark: AccentTokenValues
}

/** 一套明 / 暗模式下的三个 accent 令牌值，形态与 kit tokens.css 一致。 */
export interface AccentTokenValues {
  readonly accent: string
  readonly accentFg: string
  /** 带 alpha 的 soft 底色（kit 写法是 rgba()，这里保持同形态便于比对）。 */
  readonly accentSoft: string
}

export const ACCENT_PALETTES: readonly AccentPalette[] = [
  {
    key: 'purple',
    label: '紫',
    light: { accent: '#863bff', accentFg: '#ffffff', accentSoft: 'rgba(134, 59, 255, 0.1)' },
    dark: { accent: '#a06fff', accentFg: '#1a1030', accentSoft: 'rgba(160, 111, 255, 0.16)' },
  },
  {
    key: 'blue',
    label: '蓝',
    light: { accent: '#1e6fe0', accentFg: '#ffffff', accentSoft: 'rgba(30, 111, 224, 0.1)' },
    dark: { accent: '#6aa6ff', accentFg: '#0b1f3f', accentSoft: 'rgba(106, 166, 255, 0.16)' },
  },
  {
    key: 'teal',
    label: '青',
    light: { accent: '#0d817b', accentFg: '#ffffff', accentSoft: 'rgba(13, 129, 123, 0.1)' },
    dark: { accent: '#3fc4bc', accentFg: '#062a28', accentSoft: 'rgba(63, 196, 188, 0.16)' },
  },
  {
    key: 'green',
    label: '绿',
    light: { accent: '#15803d', accentFg: '#ffffff', accentSoft: 'rgba(21, 128, 61, 0.1)' },
    dark: { accent: '#4cc38a', accentFg: '#06281a', accentSoft: 'rgba(76, 195, 138, 0.16)' },
  },
  {
    key: 'orange',
    label: '橙',
    light: { accent: '#bf5207', accentFg: '#ffffff', accentSoft: 'rgba(191, 82, 7, 0.1)' },
    dark: { accent: '#f0973a', accentFg: '#3a1d05', accentSoft: 'rgba(240, 151, 58, 0.16)' },
  },
  {
    key: 'red',
    label: '红',
    light: { accent: '#d42b2b', accentFg: '#ffffff', accentSoft: 'rgba(212, 43, 43, 0.1)' },
    dark: { accent: '#f07070', accentFg: '#3b0a0a', accentSoft: 'rgba(240, 112, 112, 0.16)' },
  },
]

/** 默认主题色；存储缺失 / 非法时按它处理（与 kit 现值一致，PRD R1 / R4）。 */
export const DEFAULT_ACCENT: AccentColor = 'purple'

/** localStorage 键（与 index.html 防闪脚本同 key）。 */
export const ACCENT_STORAGE_KEY = 'accent'

export function isAccentColor(value: unknown): value is AccentColor {
  return ACCENT_PALETTES.some((palette) => palette.key === value)
}

/** 存储值 → 主题色；非字符串或不在表内一律回退默认值，由调用方决定是否写回。 */
export function parseAccentColor(value: unknown): AccentColor {
  return isAccentColor(value) ? value : DEFAULT_ACCENT
}

export function accentPalette(key: AccentColor): AccentPalette {
  // key 已由类型收窄到表内；找不到只能是表被改坏，让它当场抛而不是静默回退。
  const palette = ACCENT_PALETTES.find((entry) => entry.key === key)
  if (!palette) throw new Error(`unknown accent palette: ${key}`)
  return palette
}
