# 桌面端 UI 布局重构：参考 Multica 的 rail + 顶栏 + 画布卡片布局

## Goal

把 desktop renderer 的「单行 header + 满屏内容」布局改成 Multica 桌面壳的层次结构：左侧窄图标 rail 做一级导航，顶部一条 40px 可拖拽窗口栏承载运行状态与全局动作，中间内容区是一张圆角画布卡片，卡片内是「可折叠 / 可拖宽 / 持久化的二级侧栏 + 详情」主从布局。目标是在 1280×820 默认窗口下信息密度更高、导航更清晰，并为 mac 红绿灯按钮预留位置。

## Background

- 现状 `desktop/src/renderer/src/App.tsx`：`<header>`（h1 nontica + 在线/离线 + 服务 Badge + WS 状态 + 右侧 role=tablist 的「任务 | Issues | Agents」ghost 按钮 + 重启服务 + 连接设置 IconButton + 日志按钮）→ Banner → `<main class="px-6 py-4">` 内 `SplitPane(TaskList, TaskDetail)` / `IssuesPage` / `AgentsPage`。
- 页面各自带标题（`TaskList` 用 `PageHeader`「任务」，`IssuesPage` / `AgentsPage` 手写 h2），列表与详情之间是 `SplitPane` 百分比分栏，没有折叠能力，宽度不持久化。
- Multica 壳（从 `/Applications/Multica.app` 解包得出）：`AppRail w-14`（工作区头像、新建 / 搜索、可排序空间列表、底部帮助 / 设置 / 账户）→ `WindowToolbar h-10`（`WebkitAppRegion: drag`，paddingLeft 88 给红绿灯）→ `MainCanvas`（`rounded-page bg-page-canvas ring-1 ring-page-border shadow`，四周 8px 留白）→ `SpacePanel aside w-(--sidebar-width)` 可折叠 + `PanelResizeHandle` 拖拽并 localStorage 持久化（MIN 200 / DEFAULT 280 / MAX 320）→ 内容列。
- `@non/ui` 0.6.0 提供 `NavItem`（纵向导航行，active 态 `bg-accent-soft text-accent`，`aria-current="page"`）、`IconButton`（必填 aria-label，`tooltip` 自动包 `Tooltip`，但 side 固定 top）、`SplitPane`（比例分栏，无折叠）、`StatusDot` / `Badge` / `Banner` / `EmptyState`。M3 约束：不改 `@non/ui`。
- 窗口 `tray.ts createWindow`：1280×820，min 960×600，标准系统标题栏（非 `hidden` / `hiddenInset`），`backgroundColor: '#00000000'`。

## Requirements

- R1 **AppRail**：左侧 56px 固定宽、全高、`bg-sidebar`、右边框；顶部是应用标识（nontica 首字母方块，`bg-accent text-accent-fg`）；中部三个 `RailItem`（任务 `IconPipeline`、Issues `IconInbox`、Agents `IconUsers`），48×48，图标 20px + 11px 标签，active 态 `bg-accent-soft text-accent`，`role="tab"` + `aria-selected`，`title` 为中文名；底部 `IconButton`：日志（非 remote）、连接设置（`IconSliders`）。
- R2 **WindowToolbar**：`h-10`，`WebkitAppRegion: drag`，左侧 88px 留给 mac 红绿灯（`process.platform` 未知时也保留，linux 上只是空白）；`role="toolbar" aria-label="窗口工具栏"`；内容 = runtime 在线 / 离线 `StatusDot` + 文案、服务 `Badge`（远程显示 `远程：host`）、WS 状态 `StatusDot` + 文案、右侧 `ml-auto`：重启服务（degraded / db-unreachable 且非 remote）、「日志」按钮（非 remote，rail 已有图标按钮，顶栏保留文字按钮便于发现）。工具栏内所有可点击元素 `WebkitAppRegion: no-drag`。
- R3 **MainCanvas**：`flex-1 min-w-0 min-h-0`，外层 `m-2`（8px 留白）内层 `rounded-lg bg-surface ring-1 ring-border shadow-sm overflow-hidden`；Banner（连接问题 / 服务消息）渲染在画布**外**、工具栏下方、rail 右侧（`mx-2 mt-2`），不挤压画布内布局。
- R4 **二级侧栏（SidebarPanel）**：任务视图和 Issues 视图的列表区改成固定像素宽度侧栏（默认 280、最小 220、最大 420），可拖拽右边缘改宽、可折叠到 0（折叠后内容区占满，列表不渲染），宽度与折叠态 localStorage 持久化（key `nontica.sidebar.tasks` / `nontica.sidebar.issues`），响应式：窗口 < 900px 时自动折叠且不可展开（mobile 行为）。拖拽期间 `document.body.style.cursor` 与 `userSelect` 被接管，松手恢复；折叠 / 展开有 220ms 宽度过渡。
- R5 **PanelHeader**：侧栏顶部 `h-12` 头部：折叠按钮（`IconButton` `IconChevronLeft` / `IconChevronRight`，aria-label「折叠列表」/「展开列表」）+ 标题（任务 / Issues）+ 右侧新建按钮（`IconButton` `IconPlus`，tooltip「新建任务」/「新建 issue」）。
- R6 **内容区**：详情面板占据剩余宽度；`TaskDetail` / `IssueDetail` 自身 header 保留；无选中项时 `EmptyState`。折叠态下顶部出现一条 `h-12` 的展开栏（展开按钮 + 标题），与 PanelHeader 同高，避免内容区顶部错位。
- R7 **AgentsPage**：单栏页面，无侧栏；页面标题与「新建 agent」改为 PanelHeader 同款 `h-12` 头部（标题 + 右侧 `IconButton` 新建），描述文案降为头部下方的 `text-xs text-fg-muted` 一行。
- R8 **拖拽分栏替代 SplitPane**：任务 / issue 视图不再使用 `@non/ui SplitPane`；百分比拖拽改为像素宽度 + 折叠，`data-testid="sidebar-panel"` / `"sidebar-resize-handle"` / `"content-region"` 供测试。
- R9 **测试**：`App.test.tsx` 改为通过 `role="tab"` 的 rail 项切换视图（名称「任务」「Issues」「Agents」保持）；新增 `SidebarPanel.test.tsx`（折叠 / 展开、拖拽改宽、键盘 ←/→ 调整、持久化 key 读写、窄屏自动折叠）；`IssuesPage.test.tsx` 若依赖 `separator` 角色需同步。
- R10 `pnpm -C desktop exec tsc --noEmit` 0 错误，`pnpm -C desktop test` 全绿。

## Decisions

| # | 决策 |
|---|---|
| D1 | **不改 `@non/ui`**：rail / 顶栏 / 画布 / 侧栏都是 nontica 壳层（app chrome），放在 `renderer/src/components/shell/`，只用 kit 原子（IconButton / StatusDot / Badge / Banner / EmptyState）+ 令牌。 |
| D2 | **像素侧栏 + 折叠，而非百分比 SplitPane**：Multica 的核心体验是「列表是一列固定宽、可收起的 panel」，百分比 SplitPane 在 1280 宽下 42% ≈ 500px 太宽；像素宽更贴近邮件 /issue 类客户端。 |
| D3 | **持久化用 localStorage 而非 store**：侧栏宽度 / 折叠是设备级 UI 偏好，不参与 WS / 任务数据流，也不需要跨视图同步；与 `theme` 同一存储层。 |
| D4 | **rail 用 `role="tab"`**：三个一级视图互斥，tablist 语义与现有测试 / 无障碍契约一致，改动最小。 |
| D5 | **红绿灯留位按平台判断**：`navigator.platform` 以 `Mac` 开头才留 88px；Linux / Windows 不留（该判断只在 renderer，不引入 IPC）。 |
| D6 | **Agents 视图无侧栏**：它是单表页，套侧栏会浪费空间。 |
| D7 | **Banner 放画布外**：连接问题需要醒目且不打断主从布局，放工具栏下方一条即可。 |

## Acceptance Criteria

- [ ] AC1 左侧出现 56px rail，三项 `role="tab"`，切换视图行为与原 header tabs 一致（切到 Agents 再切回任务，选中任务保留）。
- [ ] AC2 顶栏 40px，可拖动窗口（WebkitAppRegion drag），显示 runtime 在线 / 离线、服务 Badge、WS 状态；degraded 时出现「重启服务」。
- [ ] AC3 内容区是圆角卡片，四周 8px 留白，有细边框。
- [ ] AC4 任务列表侧栏默认 280px；拖右边缘可改宽（220–420）；点折叠按钮收起为 0 且内容区占满；再点展开恢复；刷新后宽度 / 折叠态保留。
- [ ] AC5 Issues 视图同样具备侧栏折叠 / 拖宽 / 持久化（独立 key）。
- [ ] AC6 Agents 视图为单栏，头部有「新建 agent」图标按钮。
- [ ] AC7 键盘：resize handle 聚焦后 ←/→ 步进 16px，Home / End 到最小 / 最大。
- [ ] AC8 `tsc` 0 错误、`vitest` 全绿（含新增 SidebarPanel 测试）。

## Out of Scope

- mac `titleBarStyle: hiddenInset` 真正隐藏系统标题栏（需要改 main 进程窗口参数 + 拖拽区域验证，另起任务）。
- 工作区 / 空间切换、多标签页（TabBar）、搜索按钮、账户菜单。
- 日志抽屉改为底部面板。
- 暗色主题以外的自定义主题。
