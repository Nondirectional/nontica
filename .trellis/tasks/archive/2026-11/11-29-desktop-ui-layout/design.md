# Design：桌面端 UI 布局重构（rail + 顶栏 + 画布 + 侧栏）

对应 `prd.md`。范围：只动 `desktop/src/renderer/src/`，不改 `@non/ui`、不改 main 进程。

## 1. 结构

```
<div class="flex h-screen w-screen overflow-hidden bg-bg">      ← App root（原 min-h-screen flex-col）
  <AppRail />                                                   ← 56px, shrink-0
  <div class="flex min-w-0 flex-1 flex-col">
    <WindowToolbar />                                           ← h-10, drag 区
    {banners}                                                   ← 画布外
    <MainCanvas>                                                ← flex-1 min-h-0 m-2
      <tasks|issues view>  → <SidebarPanel … /> + <content column>
      <agents view>        → 单栏
    </MainCanvas>
  </div>
</div>
```

## 2. 组件拆分（`components/shell/`）

| 文件 | 职责 |
|---|---|
| `AppRail.tsx` | `nav aria-label="主导航"`，`role="tablist"`；`RAIL_ITEMS` = tasks/issues/agents（图标 + 中文 label + title）；底部 IconButton（日志 / 连接设置）。props：`view`, `onViewChange`, `onOpenLog?`, `onOpenSettings`, `isRemote`。 |
| `WindowToolbar.tsx` | `role="toolbar" aria-label="窗口工具栏"`；mac 时 `pl-[88px]`；状态组（runtime / 服务 / WS）+ 右侧动作（重启 / 日志）。所有交互元素 `no-drag`。 |
| `MainCanvas.tsx` | 画布卡片：`m-2 rounded-lg bg-surface ring-1 ring-border shadow-sm overflow-hidden flex`。 |
| `SidebarPanel.tsx` | 固定像素宽、可折叠、可拖拽、持久化。见 §3。 |
| `PanelHeader.tsx` | `h-12` 面板头：折叠按钮 + 标题 + 右侧动作槽。 |
| `useSidebarState.ts` | 读写 localStorage（key、宽度、折叠）、窄屏自动折叠、拖拽时 body cursor 接管。 |
| `drag-region.css` → 并入 `index.css` | `.app-drag { -webkit-app-region: drag }` / `.app-no-drag { -webkit-app-region: no-drag }`。Tailwind 无此工具类，放 `@layer utilities`。 |

## 3. SidebarPanel 行为

- 尺寸常量：`DEFAULT_WIDTH = 280`、`MIN_WIDTH = 220`、`MAX_WIDTH = 420`、`COLLAPSED_WIDTH = 0`。
- 状态来源：`useSidebarState(storageKey)` → `{ width, collapsed, setWidth, toggle, expand, collapse }`。
  - 初始：`localStorage[key]` JSON `{ width?: number, collapsed?: boolean }`；非法值回落默认；`clamp(width, MIN, MAX)`。
  - 窄屏：`window.matchMedia('(max-width: 899px)')`，`matches === true` → 强制 collapsed（视觉上），不可展开（展开按钮 disabled + title「窗口过窄」）。
  - 拖拽：`onPointerDown` 在 handle 上 → `setPointerCapture`，记 `startX` / `startWidth`；`onPointerMove` → `setWidth(startWidth + (clientX - startX))`；期间 `document.body.style.cursor = 'col-resize'`、`userSelect = 'none'`；`pointerup` / `pointercancel` 恢复并持久化。拖到 `< MIN_WIDTH * 0.6` 松手 → 折叠（Multica 风格的「拖过头就收起」）；否则 clamp 到 [MIN, MAX]。
  - 键盘：handle `role="separator" aria-orientation="vertical" aria-label="调整列表宽度" aria-valuenow/min/max`（值 = 像素）；`←` -16、`→` +16、`Home` MIN、`End` MAX；`Enter` / `Space` 切换折叠。
  - 持久化：`width` 变化结束时（pointerup / 键盘）写 `{ width, collapsed }`；折叠态立即写。
- 渲染：`<aside data-testid="sidebar-panel" style={{ width: collapsed ? 0 : width }} class="relative shrink-0 transition-[width] duration-200 ease-out">`；内部 `<div class="flex h-full flex-col overflow-hidden border-r border-border" style={{ width }}>`（内层固定宽避免文字在过渡中被 reflow）；折叠时 `aria-hidden` + `inert`（React 19 支持 `inert` 布尔属性）。
- 折叠后内容列顶部渲染 `CollapsedBar`（`h-12` 展开按钮 + 标题），保证与 PanelHeader 对齐。
- 过渡：只在「折叠 / 展开」时启用 transition；拖拽时去掉 transition（否则跟手延迟）。用 `dragging` state 切换 `transition-none`。

## 4. 视图接入

- `App.tsx`：`view === 'tasks'` → `<SidebarPanel storageKey="nontica.sidebar.tasks" title="任务" …>{TaskList}</SidebarPanel>` + 内容列（TaskDetail / EmptyState）。TaskList 去掉自带 `PageHeader` 与 `gap-4`（头部由 PanelHeader 承担），保留 Tabs + 表格；「新建任务」按钮移到 PanelHeader 右侧 IconButton（`aria-label="新建任务"`）。空态里的「新建任务」按钮保留。
- `IssuesPage`：内部自带 SidebarPanel（key `nontica.sidebar.issues`，标题「Issues」），去掉手写 h2 页头与 `SplitPane`；`NewIssueDialog` 仍在 IssuesPage 内。
- `AgentsPage`：PanelHeader（标题「Agents」，右侧 IconButton「新建 agent」`aria-label`），描述一行，下面表格可滚动（`overflow-auto`）。
- `App.test.tsx`：tab 名保持「任务」「Issues」「Agents」；`新建 agent` 按钮由 text 变为 aria-label（`getByRole('button', { name: '新建 agent' })` 仍成立）。`AgentsPage.test.tsx` 中 `getByRole('button', { name: '新建 agent' })` 不变。
- `IssuesPage.test.tsx`：`getByRole('tab', { name })` 是 Radix Tabs（过滤），与 rail 的 tab 不同名（rail 不在此测试渲染）。`New issue` 按钮 name 变为「新建 issue」（原 text 也是「新建 issue」，正则 `/新建 issue/` 仍匹配）。

## 5. 样式令牌使用

- rail：`bg-sidebar`（light #f3f4f6 / dark #0d0e11）+ `border-r border-border`；active `bg-accent-soft text-accent`；hover `hover:bg-surface-hover hover:text-fg`；label `text-[11px] leading-[14px]`。
- 画布外底：`bg-bg`；画布：`bg-surface` + `ring-1 ring-border` + `shadow-sm` + `rounded-lg`。
- 工具栏：无背景（与 `bg-bg` 融合），文字 `text-xs text-fg-muted`。
- 全部用语义 token，无 hex。

## 6. 兼容 / 回滚

- 不改 store 形状、不改 WS、不改 IPC。纯渲染层重构，`git revert` 单个 commit 即可回滚。
- localStorage key 新增两个，旧版本忽略即可。
