# 设置页改为左侧模块 + 右侧详情布局（去弹窗）

## Goal

桌面端的设置不再是弹窗：点击左侧 rail 的设置入口后，主画布切换为一个 master-detail
页面——左侧是设置模块列表，右侧是选中模块的详情。本轮**只改 UI 布局**，首个（也是唯一的）
模块「连接」承载现有连接设置表单；后续其他设置项由用户另行添加，本任务只需保证「加一个
模块 = 加一行注册」。

## Background（仓库事实）

- 入口：`desktop/src/renderer/src/components/shell/AppRail.tsx` 底部 `IconButton`
  「连接设置」（`IconSliders`），`onOpenSettings` → `App.tsx` 的 `setSettingsOpen(true)`。
  它不是 tab，与「日志」并排在 rail 底部。
- 弹窗：`features/connection/ConnectionSettings.tsx` 以 `AppDialog` 包裹（props `open` /
  `onOpenChange`），由 `App.tsx` 挂在画布之外；`App.tsx` 的连接横幅里「打开连接设置」按钮
  同样走 `setSettingsOpen(true)`。
- 主视图切换：`realtimeStore.view: AppView`（`store/realtime.ts`），
  `AppRail` 的 `ShellView` 类型与之平行；`App.tsx` 在 `MainCanvas` 内按 view 渲染页面。
- 画布优先级：`App.tsx` 先判断 `showOnboarding`（服务器无 workspace）→ 再判断
  `workspaceId === null` → 再按 view 分发。
- master-detail 骨架已有先例：`components/shell/SidebarPanel`（`useSidebarState(key)`，宽度 /
  折叠偏好按 key 持久化，`<900px` 强制折叠）+ 右侧内容列 + `SidebarCollapsedBar`；
  12-09-agents-master-detail 刚把 agent 表单从弹窗改为该骨架里的内嵌表单（`AgentForm`：
  头部动作条与 `PanelHeader` 同高、字段区独立滚动容器 `max-w-3xl`）。
- `ConnectionSettings` 现有逻辑：打开时 `getConfig()` 灌表单；测试连接；保存（patch）；保存后
  「重新连接」→ `restart()` + `requestRealtimeRedial()` 后关闭弹窗。

## Requirements

- **R1 设置成为一级视图**：`AppView` / `ShellView` 增加 `'settings'`；rail 设置图标点击 →
  `realtimeStore.setView('settings')`（与切到 Agents 页同一机制），不再是弹窗。rail 图标保持
  在底部工具组（不并入主内容 tablist），文案「连接设置」→「设置」，进入设置页时该按钮
  显示选中态（`aria-pressed`）。
- **R2 设置页为 master-detail**：左侧 `SidebarPanel`（key `nontica.sidebar.settings`）列出
  设置模块；右侧渲染选中模块；折叠时右侧顶部为 `SidebarCollapsedBar`。
- **R3 模块注册表可扩展**：一个 `SettingsSection[]` 常量（key / 标题 / 图标 / render），
  新增设置项只需追加一项；本轮仅「连接」。
- **R4 「连接」详情 = 去壳的 `ConnectionSettings`**：组件改名 `ConnectionPanel`、无 props、
  挂载即 `getConfig()` 灌表单；外壳改为「头部标题 + 独立滚动表单区 + 底部动作条」。探测 /
  保存 / 重新连接的行为、字段 id 与全部文案不变。
- **R5 横幅入口**：顶栏连接横幅的「打开连接设置」→ 切换到设置页（默认模块即连接）。
- **R6 设置页不依赖 workspace**：画布分支里 `view === 'settings'` 先于 onboarding 与
  「未选择 workspace」判断——远程模式 token 失效时这是唯一的自救入口。切回其他视图后
  onboarding 照常顶替。
- **R7 移除弹窗**：`App.tsx` 的 `settingsOpen` state 与 `<ConnectionSettings open …>` 挂载点
  删除；「关闭」按钮与「重新连接后关闭弹窗」的动作一并删除（页面无「关闭」语义）。

## 用户决策记录

- D1（已确认）设置页优先于 onboarding 渲染（R6）。备选「受 onboarding 约束」被否决：
  首次远程配置 / 401 时入口会被挡住。

## Acceptance Criteria

- [x] **AC1**（R1/R2）点击 rail「设置」：画布变为设置页（左侧「设置模块」列表、「连接」
      被选中，右侧标题「连接」+ 连接表单），页面内无 `role="dialog"`；rail 按钮
      `aria-pressed="true"`；点击 Issues 等视图可正常切回且选中态消失。
- [x] **AC2**（R2）左侧列表仅一项「连接」且 `aria-current="true"`；折叠偏好
      `nontica.sidebar.settings` 生效：预置 `collapsed:true` 时出现「展开列表」，点击后面板回来。
- [x] **AC3**（R4）连接表单原有行为逐条保持（沿用 `ConnectionSettings.test.tsx` 全部用例，
      改为渲染无 props 的 `ConnectionPanel`）：模式切换显隐字段、非法地址阻止保存 / 测试、
      探测三态、保存 patch 内容与文案、保存后「重新连接」调 `restart()` + redial。
- [x] **AC4**（R7）「重新连接」成功后不调用任何关闭动作；「关闭」按钮不存在。
- [x] **AC5**（R5）401 + ws 非 open 时横幅出现，点「打开连接设置」→ 设置页可见。
- [x] **AC6**（R6）服务器无 workspace（onboarding 显示中）时点击 rail「设置」→ 设置页显示、
      onboarding 消失；点 Issues → onboarding 回来；期间不建立 workspace socket。
- [x] **AC7**（R7）`App.tsx` 中 `settingsOpen` / `ConnectionSettings` / `AppDialog` 均无匹配；
      `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test` 全绿。

## Out of Scope

- 新增任何设置项（通用 / 外观 / 快捷键等）——只保证注册表可扩展。
- 连接设置的字段、校验、保存语义变更；设置页内的模块选中态持久化 / 深链。
- 离开设置页时对未保存编辑的提示（现状弹窗也没有，行为不回退）。
- 左侧模块列表的搜索、分组。

## 已知限制

- 每次进入设置页都会重新 `getConfig()` 灌表单，未保存的编辑会丢——与弹窗「每次打开重灌」
  一致，非回退。
