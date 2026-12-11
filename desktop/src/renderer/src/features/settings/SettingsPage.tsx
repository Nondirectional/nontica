// 设置页（12-10-settings-master-detail）：shell 里最后一个 master-detail
// 页面。左侧 SidebarPanel（key `nontica.sidebar.settings`，宽度 / 折叠偏好
// 独立持久化）列出设置模块，右侧渲染选中模块的详情。
//
// 模块注册表 SECTIONS 是新增设置项的唯一入口：加一行 = 列表多一项 + 右侧
// 多一种详情（R3）。当前有「通用」「连接」两个模块，选中态仍是页面局部
// useState；可选 prop initialSection 是 useState 的一次性初值，只在意首次
// 挂载：连接横幅的「打开连接设置」用 'connection' 直达「连接」，rail 入口
// 不带参（落到注册表第一项「通用」）。两个模块的读者仍然只有这一个组件，
// 选中态继续不进 store（没有第二个读者时不加 revision key）。注册表在模块
// 加载期常量非空，所以不写「无模块」空态分支，也没有 actions 插槽（没有
// 「新建设置项」这种动作）。
//
// 「通用」「连接」只读写 window.nontica 的 desktop config，不依赖
// workspace——App 的画布分支里 `view === 'settings'` 先于 onboarding /
// 「未选择 workspace」判断，远程模式 token 失效时这是唯一不用先有
// workspace 就能进去的自救入口。「模型」模块（12-11）读写当前 workspace，
// 但没有 workspace 时它不阻塞页面，只渲染禁用态与说明。

import { useState } from 'react'
import type { ReactNode } from 'react'
import { IconMonitor, IconSliders, IconSparkle } from '@non/ui'
import { SidebarCollapsedBar, SidebarPanel } from '../../components/shell/SidebarPanel'
import { useSidebarState } from '../../components/shell/useSidebarState'
import { GeneralPanel } from './GeneralPanel'
import { ModelPanel } from './ModelPanel'
import { ConnectionPanel } from '../connection/ConnectionPanel'

export interface SettingsSection {
  /** 模块 key（'general' | 'connection' | 未来…），页面局部选中态的值。 */
  key: string
  /** 列表文案，也是右侧详情的标题。 */
  title: string
  /** 列表行图标（16px，与左侧窄栏行高匹配）。 */
  icon: ReactNode
  /** 渲染该模块的详情面板。 */
  render: () => ReactNode
}

const SECTIONS: readonly SettingsSection[] = [
  { key: 'general', title: '通用', icon: <IconMonitor size={16} />, render: () => <GeneralPanel /> },
  // 模型（12-11-conversation-title-tool-model）：唯一读写 workspace 的模块，
  // 无 current workspace 时它自己降级为禁用态（面板内处理）。
  { key: 'model', title: '模型', icon: <IconSparkle size={16} />, render: () => <ModelPanel /> },
  { key: 'connection', title: '连接', icon: <IconSliders size={16} />, render: () => <ConnectionPanel /> },
]

export function SettingsPage({ initialSection }: { initialSection?: string }) {
  const sidebar = useSidebarState('nontica.sidebar.settings')
  // initialSection 是一次性初值：只在挂载那一刻读取，不响应 prop 的后续
  // 变化。需要「换一个初始模块」时由调用方换 key 强制重挂载（App.tsx 的
  // 挂载点就是这么做的）。传入不存在的 key 时由下方 active 的回退逻辑兜底
  // 回注册表第一项，不会白屏。
  const [activeKey, setActiveKey] = useState<string>(initialSection ?? SECTIONS[0].key)
  const active = SECTIONS.find((s) => s.key === activeKey) ?? SECTIONS[0]

  return (
    <>
      <SidebarPanel state={sidebar} title="设置">
        <ul aria-label="设置模块" className="divide-y divide-border px-2 py-2">
          {SECTIONS.map((section) => {
            // 选中态与解析后的 active.key（而非原始 activeKey）比较：传入
            // 不存在的 initialSection 时回退项也带着行高亮，与右侧实际
            // 渲染的面板一致；activeKey 合法时两者恒相等，行为不变。
            const selected = section.key === active.key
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
