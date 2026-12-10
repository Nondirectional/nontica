# 设计：设置页 master-detail（去弹窗）

## 1. 边界与总览

```
AppRail ──onViewChange('settings')──▶ realtimeStore.setView('settings')
                                          │
                        App.tsx MainCanvas ┌─────────────────────┴──────────────┐
                                            │                                 │
                          view === 'settings'（优先于 onboarding）   其余视图（现状不变）
                                            │
                                       SettingsPage
                          ┌─────────────────┴──────────────────┐
                 SidebarPanel('nontica.sidebar.settings')   右侧内容列
                 「连接」(IconSliders) ── 选中               <ConnectionPanel/>
```

改动集中在 renderer 的 6 个文件 + 测试；**不碰** main / preload / shared / 服务端，不新增 IPC，
不新增持久化键（侧栏宽度沿用 `nontica.sidebar.<view>` 约定）。

## 2. 视图模型：`settings` 成为一级视图

- `store/realtime.ts`：`AppView` 增加 `'settings'`（`ShellView` 同步；`ShellView` 继续从
  `AppRail` 导出，App 用它约束 railItems —— 两个类型保持字面量一致，由 `App.tsx` 的
  `railItems: ReadonlyArray<{ view: ShellView …}>` 与 `setView(next)` 的参数类型互相校验）。
- **选中模块不进 store**：设置页只有「连接」一个模块，选中项是页面局部派生值（注册表第
  一项 / 默认项）。将来模块多了再决定是否入 store —— 现在放进 store 只会多一个没人读的
  revision key。横幅「打开连接设置」等价于「切到 settings 视图」，因为默认模块就是连接。

## 3. AppRail：设置入口的形态

现状：rail 底部是 `IconButton`（非 tab），与「日志」并排。两种选择：

| 方案 | 说明 | 取舍 |
|---|---|---|
| A. 保持底部图标按钮，文案改「设置」 | 点击 → `onViewChange('settings')`，进入设置页时按钮显示选中态 | 与 Issues/Agents 等主视图在视觉上分属两组（主内容 / 工具），符合「设置是工具而非内容」的定位；改动最小 |
| B. 把设置并入顶部 tablist，成为第 5 个 tab | 语义最统一 | 破坏现有分组（日志仍在底部，设置却上移）；主内容区多一个与数据无关的 tab |

**选 A。** 实现要点：
- `AppRail` 的 `onOpenSettings` 改为 `onOpenSettings: () => void` 语义不变（App 传入
  `() => realtimeStore.setView('settings')`），新增 `settingsActive: boolean` prop，
  `aria-pressed={settingsActive || undefined}` + 选中态类（复用 `RAIL_ITEM_CLASS` 里已有的
  `aria-selected:` 变体不可行 —— 该变体依赖 `role="tab"`，这里用 `aria-pressed` +
  显式条件类 `bg-accent-soft text-accent`）。
- 文案「连接设置」→「设置」（`aria-label` 与 Tooltip 同步）。
- 为后续保留扩展位：底部区仍是「日志」「设置」两个入口，不引入分组标题。

## 4. SettingsPage（`features/settings/SettingsPage.tsx`）

```ts
export interface SettingsSection {
  key: string            // 'connection' | 未来…
  title: string          // 列表文案，也是右侧标题
  icon: ReactNode        // <IconSliders size={16} />
  description?: string   // 列表第二行（可选）
  render: () => ReactNode
}
const SECTIONS: readonly SettingsSection[] = [
  { key: 'connection', title: '连接', icon: <IconSliders size={16} />, render: () => <ConnectionPanel /> },
]
```

- 左侧：`useSidebarState('nontica.sidebar.settings')` + `SidebarPanel title="设置"`，
  `<ul aria-label="设置模块">` 每项一个 `<button>`（`aria-current`、`data-settings-selected`、
  单行图标 + 标题）。折叠时右侧顶部渲染 `SidebarCollapsedBar title="设置"`。
- 右侧：`SECTIONS.find(s => s.key === active)?.render() ?? null`，外层
  `relative flex min-w-0 flex-1 flex-col overflow-hidden`（与 AgentsPage 右列一致）。
- 选中 state：`useState<SettingsSection['key']>(SECTIONS[0].key)`；当前只有一个模块，
  `aria-current` 恒为 true。**不做**空态分支（注册表非空是编译期事实，不是运行时状态）。
- 无 `actions` 插槽（没有「新建设置项」这种动作）。

## 5. ConnectionPanel（`features/connection/ConnectionPanel.tsx`）

由 `ConnectionSettings.tsx` 重命名 + 去壳，**逻辑零改动**，只改外壳与两处行为：

| 弹窗形态 | 内嵌形态 |
|---|---|
| props `{ open, onOpenChange }` | 无 props |
| `useEffect(..., [open])` 首次 open 时 `getConfig()` 灌表单 | `useEffect(..., [])` 挂载时灌表单（keyed remount 是唯一重灌时机，与 §Settings form 约定一致） |
| `AppDialog title="连接设置" width="md" footer={…}` | `<section>`：`PanelHeader` 风格头部（`h-12 shrink-0 border-b`，标题「连接」）→ 表单区（`min-h-0 flex-1 overflow-y-auto`，内层 `max-w-3xl … px-4 py-4`）→ 底部动作条（`shrink-0 border-t`，原 footer 内容原样搬入：重新连接 / 关闭 / 保存） |
| 「关闭」按钮 → `onOpenChange(false)` | **删除**「关闭」按钮（页面没有「关闭」概念；离开设置页 = 点别的视图） |
| 「重新连接」成功后 `onOpenChange(false)` | 去掉该调用；其余不变（`setSavedPatch(null)` + `requestRealtimeRedial()`） |
| Banner「已保存，重新连接后生效…」在 body 顶部 | 位置不变 |

- 组件名改为 `ConnectionPanel`：它不再是一个 dialog，名字应说明它是什么。文件随组件
  改名，测试文件同步改为 `ConnectionPanel.test.tsx`。
- 保留 `loaded` 门：`getConfig()` 未返回前保存按钮禁用（现状即如此）。
- 表单字段 id（`conn-mode` / `conn-remote-url` / `conn-token`）与所有文案不变 —— 测试与
  用户可见行为都不变。

## 6. App.tsx 改动

1. 删除 `settingsOpen` state、`<ConnectionSettings open …/>` 挂载点与 import。
2. `onOpenSettings={() => realtimeStore.setView('settings')}`；
   `settingsActive={view === 'settings'}`。
3. 横幅按钮 `onClick={() => realtimeStore.setView('settings')}`。
4. 画布分支顺序（R6 的落点）：

```tsx
{view === 'settings' ? (
  <SettingsPage />                       // 先于 onboarding / 未选 workspace 判断
) : showOnboarding ? (
  <OnboardingPage />
) : workspaceId === null ? (
  …选择一个 workspace…
) : view === 'issues' ? …
```

设置页不需要 workspace（只读写 `window.nontica` 的 desktop config），所以在最前面。

## 7. 兼容与回滚

- 无数据迁移、无 IPC 变更、无 localStorage 新 key（`nontica.sidebar.settings` 是既定命名）。
- 远程模式首次配置路径（R6）：401 → 横幅 → 「打开连接设置」→ 设置页（onboarding 之上）
  → 改 token → 保存 → 重新连接。弹窗时代这条路靠「弹窗挂在画布外」，现在靠分支顺序。
- 回滚 = revert 这 6 个文件；无残留状态。

## 8. 未选项（记录）

- **选中模块入 store**：只有 1 个模块时是过度设计；等第二个模块出现时再评估。
- **「关闭」按钮**：内嵌页面里没有对应语义，删掉比留一个「跳到上一个视图」更诚实。
- **Rail tab 化**：见 §3。
- **设置页内的路由 / 深链**：没有第二个模块，没有可深链的目标。
