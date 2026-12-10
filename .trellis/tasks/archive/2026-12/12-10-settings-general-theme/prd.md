# 设置页通用模块：主题切换

## Goal

在设置页左侧模块列表新增「通用」，右侧详情提供「浅色 / 深色 / 跟随系统」三态主题切换。
用户不必等 toolbar 出现主题按钮、也不必知道 `@non/ui` 的循环切换顺序，就能在设置里一眼看到
三个选项与当前选中项。复用 `@non/ui` 的 `useTheme`（`localStorage['theme']` + `<html>.dark`），
**选即生效**，不走连接设置的「保存 / 重新连接」流程。

## Background（仓库事实）

- 主题机制已存在，只缺设置入口：
  - `@non/ui` 0.8.0 `src/theme/useTheme.ts`：`useTheme(key = 'theme')` 返回
    `{ theme: 'light' | 'dark' | 'system', resolvedTheme, setTheme }`；`setTheme` 写
    `localStorage[key]` 并立即切换 `<html>.dark`，模块级 store（每 key 一个）+ `useSyncExternalStore`；
    跟随系统时监听 `prefers-color-scheme` 实时生效。非法 / 缺失的存储值按 `system` 处理。
  - `desktop/src/renderer/index.html` 已有防白闪内联脚本（与 `useTheme` 同 key、同逻辑）。
  - `desktop/src/renderer/src/index.css:13-19` 已按 `.dark` 设置 `color-scheme`（原生控件 / 滚动条跟随）。
  - `desktop/src/renderer/src/App.tsx:99-102`：`useTheme().resolvedTheme` 变化 →
    `window.nontica.setTheme(resolvedTheme)` → 主进程 `nontica:setTheme` 刷窗口按钮 overlay 颜色
    （`desktop/src/main/ipc.ts:108`）。因此渲染器里切主题后标题栏按钮颜色**自动**跟随，无需主进程改动。
  - 渲染器目前没有任何主题切换 UI（`useTheme` 只被 `App.tsx` 读取；kit 的 `ThemeToggle` 未使用）。
- 设置页（`desktop/src/renderer/src/features/settings/SettingsPage.tsx`，12-10-settings-master-detail）：
  - `SECTIONS: readonly SettingsSection[]`（`{ key, title, icon, render }`）是新增模块的唯一入口，
    当前仅 `{ key: 'connection', title: '连接', icon: <IconSliders size={16} />, render: () => <ConnectionPanel /> }`。
  - 选中态是页面局部 `useState`，默认 `SECTIONS[0].key`；文件头注释写明「只有 1 个模块时放进 store
    是过度设计，等第二个模块出现时再评估」。组件无 props，`App.tsx:432` 以 `<SettingsPage />` 挂载。
  - 右侧详情为 `relative flex min-w-0 flex-1 flex-col overflow-hidden` 列，折叠时顶部是
    `SidebarCollapsedBar title="设置"`。
- 两个设置入口都只做 `realtimeStore.setView('settings')`（`App.tsx:360` rail 底部「设置」、
  `App.tsx:411` 连接横幅「打开连接设置」）。因为目前只有一个模块，「打开连接设置」必然落到
  连接表单；`App.test.tsx:301` 的 AC5 用例只断言落到设置页。
- 详情面板的既有形状（`features/connection/ConnectionPanel.tsx`、`features/agents/AgentForm.tsx`）：
  三段式——`h-12` 标题行（与 `PanelHeader` / 折叠条同高）、`min-h-0 flex-1 overflow-y-auto` 字段区
  （内层 `max-w-3xl`）、`h-12` 底部动作条（承载该面板自己的提交动作，不是每个面板都必须有）。
- kit 可用件（`@non/ui` barrel）：`RadioGroup` / `RadioGroupItem`（Radix，受控 `value` +
  `onValueChange`，`role=radiogroup` / `role=radio`，选中项 `data-state=checked`；label 由消费方组合，
  可用 `aria-label` 或 `label[htmlFor]` 指向 item 的 id）、`FormField`（`label` + `htmlFor` +
  `hint`）、图标 `IconSun` / `IconMoon` / `IconMonitor` / `IconSliders`。kit 没有「设置行」成品件。
- 测试基建（`desktop/src/renderer/src/test/setup.ts`）：jsdom 的 `matchMedia` 桩恒返回 `matches: false`
  （即系统为浅色）；`SettingsPage.test.tsx` / `App.test.tsx` 已 mock `window.nontica`
  （后者断言 `setTheme` 被以 `'light'` 调用一次，依赖 `localStorage['theme']` 为空 → `system` → 浅色）。

## Requirements

- **R1 注册「通用」模块**：`SECTIONS` 新增 `{ key: 'general', title: '通用', icon, render: () => <GeneralPanel /> }`，
  排在「连接」之前，成为列表第一项与默认选中项。
- **R2 「通用」详情**：新组件 `features/settings/GeneralPanel.tsx`，无 props，沿用详情面板的标题行 +
  字段区两段（`h-12` 标题行「通用」与 `PanelHeader` / 折叠条同高；`min-h-0 flex-1 overflow-y-auto`
  字段区，内层 `max-w-3xl`）。字段区放一个「主题」`RadioGroup`，三个选项「浅色 / 深色 / 跟随系统」，
  每项 = `RadioGroupItem` + 可点击的文字 label（`htmlFor` 指向 item 的 id）。**不渲染底部动作条**：
  本面板没有需要提交的动作（见 R3），不保留一个空的 `h-12` 条。
- **R3 选即生效**：`RadioGroup` 的 `value` 来自 `useTheme().theme`，`onValueChange` 直接调
  `setTheme(value)`。无本地草稿、无 dirty 追踪、无「保存」按钮；标题栏 overlay 颜色经
  `App.tsx` 既有的 `resolvedTheme` effect 自动同步。
- **R4 持久化与回显**：选择写入 `localStorage['theme']`（`useTheme` 默认 key，与防白闪脚本一致），
  重新进入设置页 / 重启应用后选中项回显；存储值非法或缺失时显示「跟随系统」。
- **R5 修正既有测试与注释**：`SettingsPage.test.tsx` / `App.test.tsx:271` 的 AC1 中「列表仅一项、
  连接恒选中」的断言按新注册表更新；`SettingsPage.tsx` 头部「只有 1 个模块」的注释、
  `state-management.md` / `component-guidelines.md` §Settings page 中「single module」的表述在
  Phase 3.3 同步。
- **R6 横幅入口直达「连接」**：「通用」成为默认项后，连接横幅的「打开连接设置」不能落到「通用」。
  `SettingsPage` 接受可选 prop `initialSection?: string`（默认 `SECTIONS[0].key`），仅作为 `useState`
  的初值；`App.tsx` 持有页面局部进入意图（rail 入口不带参数 → 「通用」，横幅按钮 → `'connection'`），
  并用**每次入口点击都递增的 key** 强制 `SettingsPage` 重挂载，让初值重新生效——只靠初值不够：用户
  可能已经停在设置页里（`setView` 同值 no-op）或在页内手动切过模块（D3）。不引入 store 字段。

## 用户决策记录

- D1 交互形态：单选组 `RadioGroup`（三选一，全部选项可见）而非下拉 `Select`。
  备选「复用 kit `ThemeToggle` 循环按钮」被否决：一次只显示一个档位、要靠 aria-label 才知道下一档，
  不符合「设置里一眼看到全部选项」的目标。
- D2（已确认）「通用」排在「连接」之前，是列表第一项与默认选中项。随之而来的约束由 R6 承担：
  横幅「打开连接设置」必须仍直达「连接」。
  - 备选「通用排第二、连接仍默认」被否决：以后每加一个通用类设置都得排在「连接」后面。
  - 备选「把模块选中态搬进 store」被否决：仍然只有一个读者（`SettingsPage`），违反 state-management
    「没有读者的 revision key 不加」的约定；prop 初值足够。
- D3（已确认）「已在设置页时入口点击也要生效」：评审发现 R6 的一次性初值有两个边界——
  (a) 用户已停在设置页时点横幅，`setView` 同值 no-op、不重挂载，会停在「通用」；
  (b) 经 rail 进入「通用」后在页内手动切到「连接」，再点 rail 时进入意图不变（仍是「通用」）。
  两者都按「入口说了算」修复：入口意图 + 每次点击递增的 key 强制重挂载。用户已确认（「修」）。
  - 被否决备选：不修，把「已在设置页时入口 no-op」当作明确决策接受（评审定性为真实瑕疵，
    尤其路径 (a) 与横幅文案「请在连接设置中更新 token」矛盾）。
  - 被否决备选：key 按 section 值派生（重挂载只发生在 section 变化时）——变异验证证明它
    漏掉路径 (b)，递增计数器才完整。

## Acceptance Criteria

- [x] **AC1**（R1）进入设置页：左侧「设置模块」列表依次为「通用」「连接」两项，「通用」带
      `aria-current="true"`；右侧标题为「通用」，不渲染连接表单。
- [x] **AC2**（R1/R5）点击「连接」：`aria-current` 移到「连接」，右侧为 `ConnectionPanel`
      （`getConfig` 被调用，标题「连接」）；再点「通用」回到通用详情。
- [x] **AC3**（R2/R3）通用详情内有 `role="radiogroup"`「主题」，含「浅色 / 深色 / 跟随系统」三个
      radio；点击「深色」→ 该项 `data-state="checked"`、`document.documentElement` 带 `dark` 类、
      `localStorage.getItem('theme') === 'dark'`。
- [x] **AC4**（R3）主题切换**不**出现「保存」按钮，也**不**调用 `window.nontica.saveConfig` /
      `restart`。
- [x] **AC5**（R4）预置 `localStorage['theme'] = 'dark'` 再渲染 → 「深色」选中；预置非法值
      `'neon'` → 「跟随系统」选中。
- [x] **AC6**（R5）`pnpm -C desktop exec tsc --noEmit` 与 `pnpm -C desktop test` 全绿
      （`SettingsPage.test.tsx` / `App.test.tsx` 旧断言已改，新增 `GeneralPanel.test.tsx`）。
- [x] **AC7**（R6）401 横幅出现时点「打开连接设置」→ 设置页里 `aria-current="true"` 的是「连接」，
      右侧标题「连接」且 `getConfig` 被调用；随后点「通用」可切到通用详情。
- [x] **AC8**（R6/D3）已处于设置页时入口点击仍生效：停在「通用」时点横幅 → 落「连接」；
      经页内切到「连接」后再点 rail「设置」→ 落「通用」。（两条均有能变红的回归用例：
      去掉重挂载 key / key 改按 section 派生 / 去掉横幅赋值均变红。）

## Out of Scope

- 除主题以外的任何通用设置项（语言、启动行为、快捷键等）。
- 模块选中态持久化 / 深链 / URL（仍为页面局部 state + 一次性 prop 初值，见 R5 的 spec 同步）。
- 主进程 / preload / IPC 改动（overlay 颜色已由 `App.tsx` 既有 effect 覆盖）。
- 自定义主题色、强调色、字体、字号；多套配色方案。
- 在标题栏 / toolbar 另加 `ThemeToggle` 快捷按钮。
- 「跟随系统」时的系统主题实时跟随行为变更（`useTheme` 既有行为，不改）。
