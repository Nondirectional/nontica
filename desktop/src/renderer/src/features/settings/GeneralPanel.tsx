// 通用设置面板（设置页「通用」模块的右侧详情，12-10-settings-general-theme）：
// 目前只有「外观」一节的三态主题单选（浅色 / 深色 / 跟随系统）。选即生效——
// 经 kit 的 useTheme 直接写 localStorage['theme'] 并立即切换 <html>.dark
// （与 index.html 的防白闪内联脚本同 key 同逻辑，重进设置页 / 重启应用都能
// 回显；存储值缺失或非法时 useTheme 按「跟随系统」处理）。标题栏窗口按钮的
// overlay 颜色由 App.tsx 既有的 resolvedTheme → window.nontica.setTheme
// effect 自动同步，本组件不碰 window.nontica。
//
// 刻意没有底部动作条：这里没有任何需要提交的动作，不存在「保存」语义
// （对比 ConnectionPanel 的 保存 / 重新连接三段式），所以只有标题行 + 字段区两段。
// 主题选项横排：kit RadioGroup 默认 flex-col，这里追加 flex-row 覆盖（kit 的 cn 是
// 纯拼接，同组类由样式表顺序决定——已核对构建产物里 .flex-row 排在 .flex-col 之后，
// 与 kit RadioGroup.test「默认纵向可被 className 覆盖」是同一用法）。

import { RadioGroup, RadioGroupItem, useTheme } from '@non/ui'
import type { ThemeSetting } from '@non/ui'

// 三个选项即 ThemeSetting 的全部取值。onValueChange 的入参是 string，
// 不用 as 断言而是回查这张表：Radix 只会回传本组渲染过的 value，查表
// 等价于收窄，同时天然防住未知值（kit 若给 ThemeSetting 加档而这里没
// 跟着加，新档不会静默生效，而是一眼可见地选不上）。
const THEME_OPTIONS: ReadonlyArray<{ value: ThemeSetting; label: string }> = [
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
  { value: 'system', label: '跟随系统' },
]

export function GeneralPanel() {
  // 不传 key → 默认 'theme'，与 index.html 防白闪脚本一致。
  const { theme, setTheme } = useTheme()

  const handleThemeChange = (value: string): void => {
    const next = THEME_OPTIONS.find((option) => option.value === value)
    if (next) setTheme(next.value)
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
        </div>
      </div>
    </div>
  )
}
