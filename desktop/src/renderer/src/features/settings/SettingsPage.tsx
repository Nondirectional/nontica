// 设置页（12-10-settings-master-detail）：shell 里最后一个 master-detail
// 页面。左侧 SidebarPanel（key `nontica.sidebar.settings`，宽度 / 折叠偏好
// 独立持久化）列出设置模块，右侧渲染选中模块的详情。
//
// 模块注册表 SECTIONS 是新增设置项的唯一入口：加一行 = 列表多一项 + 右侧
// 多一种详情（R3）。本轮只有「连接」一个模块，选中态因此只是页面局部
// useState（默认即注册表第一项）——只有 1 个模块时把它放进 store 是过度
// 设计，等第二个模块出现时再评估。注册表在模块加载期常量非空，所以不写
// 「无模块」空态分支，也没有 actions 插槽（没有「新建设置项」这种动作）。
//
// 刻意不读 realtime store 的任何 workspace 相关 selector：设置只读写
// window.nontica 的 desktop config，不依赖 workspace——App 的画布分支里
// `view === 'settings'` 先于 onboarding / 「未选择 workspace」判断，远程
// 模式 token 失效时这是唯一不用先有 workspace 就能进去的自救入口。

import { useState } from 'react'
import type { ReactNode } from 'react'
import { IconSliders } from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import { ConnectionPanel } from '../connection/ConnectionPanel'

export interface SettingsSection {
  /** 模块 key（'connection' | 未来…），页面局部选中态的值。 */
  key: string
  /** 列表文案，也是右侧详情的标题。 */
  title: string
  /** 列表行图标（16px，与左侧窄栏行高匹配）。 */
  icon: ReactNode
  /** 渲染该模块的详情面板。 */
  render: () => ReactNode
}

const SECTIONS: readonly SettingsSection[] = [
  { key: 'connection', title: '连接', icon: <IconSliders size={16} />, render: () => <ConnectionPanel /> },
]

export function SettingsPage() {
  const sidebar = useSidebarState('nontica.sidebar.settings')
  // 当前只有 1 个模块：默认（也是唯一）选中注册表第一项。
  const [activeKey, setActiveKey] = useState<string>(SECTIONS[0].key)
  const active = SECTIONS.find((s) => s.key === activeKey) ?? SECTIONS[0]

  return (
    <>
      <SidebarPanel state={sidebar} title="设置">
        <ul aria-label="设置模块" className="divide-y divide-border px-2 py-2">
          {SECTIONS.map((section) => {
            const selected = section.key === activeKey
            return (
              <li key={section.key}>
                <button
                  type="button"
                  aria-current={selected ? 'true' : undefined}
                  data-settings-selected={selected || undefined}
                  // 行样式对齐 AgentRow / NavItem（窄栏 light sidebar 列表）：
                  // 选中态用条件类字符串拼接（渲染器里没有别处用 aria-current:
                  // 变体，这里也不引入）。
                  className={
                    'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-surface-hover hover:text-fg' +
                    (selected ? ' bg-accent-soft text-accent' : '')
                  }
                  onClick={() => setActiveKey(section.key)}
                >
                  {section.icon}
                  <span className="min-w-0 flex-1 truncate">{section.title}</span>
                </button>
              </li>
            )
          })}
        </ul>
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="设置" />}
        {active.render()}
      </div>
    </>
  )
}
