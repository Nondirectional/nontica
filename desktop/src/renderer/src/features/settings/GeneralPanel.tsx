// 通用设置面板（设置页「通用」模块的右侧详情，12-10-settings-general-theme；
// 12-10-settings-theme-color 加「主题色」）：「外观」一节下有两个单选组——
// 「主题」（浅色 / 深色 / 跟随系统，kit useTheme）与「主题色」（6 个预设色板，
// 本仓 useAccentColor）。两者都是选即生效、无「保存」语义，面板不碰
// window.nontica：
//   - 主题：kit useTheme 写 localStorage['theme'] 并切换 <html>.dark；
//   - 主题色：useAccentColor 写 localStorage['accent'] 并挂 <html data-accent>，
//     index.css 的 [data-accent] 规则覆盖 --accent / --accent-fg / --accent-soft，
//     全应用 accent 类随之变色。
// 标题栏窗口按钮的 overlay 颜色由 App.tsx 既有的 resolvedTheme →
// window.nontica.setTheme effect 自动同步；overlay 不含 accent，主题色不涉及它。
// 两个维度完全正交（PRD R8）。
//
// 刻意没有底部动作条：这里没有任何需要提交的动作，不存在「保存」语义
// （对比 ConnectionPanel 的 保存 / 重新连接三段式），所以只有标题行 + 字段区两段。
// 两个单选组都横排：kit RadioGroup 默认 flex-col，这里追加 flex-row 覆盖（kit 的
// cn 是纯拼接，同组类由样式表顺序决定——已核对构建产物里 .flex-row 排在
// .flex-col 之后，与 kit RadioGroup.test「默认纵向可被 className 覆盖」是同一用法）。
//
// 色块（R6 / R7）：6 个候选里只有当前选中的一个等于 --accent，其余色块必须各自
// 带色，候选值无法都用令牌表达——所以每个色块经内联 CSS 变量给出亮 / 暗两个
// 候选值，index.css 的 .accent-swatch 规则按 .dark 选其一。这是规格允许的「真正
// 动态值」例外（与侧栏宽度同类）；禁止 style={{ background }} 直接写颜色。
// 色块 aria-hidden，可访问名由 <label htmlFor> 的中文名承载（状态不得只靠颜色
// 区分）；单选圆圈本身是 kit RadioGroupItem，选中态取 accent——即当前主题色。

import { RadioGroup, RadioGroupItem, useTheme } from '@non/ui'
import type { ThemeSetting } from '@non/ui'
import type { CSSProperties } from 'react'
import { ACCENT_PALETTES, isAccentColor } from './accent-palettes'
import type { AccentPalette } from './accent-palettes'
import { setAccentColor, useAccentColor } from './useAccentColor'

// 三个选项即 ThemeSetting 的全部取值。onValueChange 的入参是 string，
// 不用 as 断言而是回查这张表：Radix 只会回传本组渲染过的 value，查表
// 等价于收窄，同时天然防住未知值（kit 若给 ThemeSetting 加档而这里没
// 跟着加，新档不会静默生效，而是一眼可见地选不上）。
const THEME_OPTIONS: ReadonlyArray<{ value: ThemeSetting; label: string }> = [
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
  { value: 'system', label: '跟随系统' },
]

/** 色块的内联候选值：亮 / 暗各一个，由 index.css .accent-swatch 按 .dark 选用。 */
type SwatchStyle = CSSProperties & { '--swatch-light': string; '--swatch-dark': string }

/** 返回类型必须显式交叉 `--*` 键：React 的 CSSProperties 不含自定义属性，
 *  裸对象字面量会被 excess property 检查拒绝（TS2353）。 */
function swatchStyle(palette: AccentPalette): SwatchStyle {
  return { '--swatch-light': palette.light.accent, '--swatch-dark': palette.dark.accent }
}

export function GeneralPanel() {
  // 不传 key → 默认 'theme'，与 index.html 防白闪脚本一致。
  const { theme, setTheme } = useTheme()
  const { accent } = useAccentColor()

  const handleThemeChange = (value: string): void => {
    const next = THEME_OPTIONS.find((option) => option.value === value)
    if (next) setTheme(next.value)
  }

  const handleAccentChange = (value: string): void => {
    // 同上：isAccentColor 回查色板表收窄，未知值丢弃而不是 as 断言。
    if (isAccentColor(value)) setAccentColor(value)
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {/* 标题行与 ConnectionPanel / PanelHeader / 折叠条同高（h-12）。 */}
      <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
        <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">通用</h2>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
          <h3 className="text-xs font-medium text-fg-muted">外观</h3>
          <RadioGroup aria-label="主题" value={theme} onValueChange={handleThemeChange} className="flex-row gap-6">
            {THEME_OPTIONS.map((option) => (
              <div key={option.value} className="flex items-center gap-2">
                <RadioGroupItem id={`general-theme-${option.value}`} value={option.value} />
                <label htmlFor={`general-theme-${option.value}`} className="text-sm text-fg">
                  {option.label}
                </label>
              </div>
            ))}
          </RadioGroup>
          <RadioGroup
            aria-label="主题色"
            value={accent}
            onValueChange={handleAccentChange}
            className="flex-row flex-wrap gap-6"
          >
            {ACCENT_PALETTES.map((palette) => (
              <div key={palette.key} className="flex items-center gap-2">
                <RadioGroupItem id={`general-accent-${palette.key}`} value={palette.key} />
                <label htmlFor={`general-accent-${palette.key}`} className="flex items-center gap-2 text-sm text-fg">
                  <span aria-hidden="true" className="accent-swatch inline-block size-3 shrink-0 rounded-full ring-1 ring-border-strong" style={swatchStyle(palette)} />
                  {palette.label}
                </label>
              </div>
            ))}
          </RadioGroup>
        </div>
      </div>
    </div>
  )
}
