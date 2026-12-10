# 执行计划：设置页 master-detail（去弹窗）

任务类型：复杂度中等（6 个源文件 + 3 个测试文件），有 12-09 同构先例。实现由 `worker`
子代理执行（见 AGENTS.md 的映射），检查由 `reviewer` 执行。

## 0. 前置

- [ ] `git status` 确认工作区：`desktop/electron.vite.config.ts` 的改动（dev server 端口）与
      本任务无关，**不要提交、不要还原**，实现时绕开它。
- [ ] 基线：`pnpm -C desktop test` 当前全绿（记录用例数，作为回归对照）。

## 1. 有序清单

### 步骤 1 — 视图类型与入口（R1 / R7）

1. `desktop/src/renderer/src/store/realtime.ts`：`AppView` 增加 `'settings'`；`view` 字段
   的注释补一句 `'settings'` 是设置页（不依赖 workspace）。
2. `desktop/src/renderer/src/components/shell/AppRail.tsx`：
   - `ShellView` 同步增加 `'settings'`。
   - 新增 prop `settingsActive: boolean`；`onOpenSettings` 语义不变（必传）。
   - 底部「连接设置」→「设置」（`aria-label` + `Tooltip label`）；
     `aria-pressed={settingsActive || undefined}`，选中时条件类
     `bg-accent-soft text-accent`（`IconButton` 的 `variant="ghost"`，`cn` 会合并
     `className`）。不要用 `RAIL_ITEM_CLASS` 里的 `aria-selected:` 变体——它依赖 `role="tab"`。

### 步骤 2 — ConnectionPanel（R4）

3. `git mv features/connection/ConnectionSettings.tsx features/connection/ConnectionPanel.tsx`，
   同步 `git mv` 测试文件为 `ConnectionPanel.test.tsx`（保留历史）。
4. 组件改名 `ConnectionPanel`，去掉 props：
   - `useEffect` 依赖 `[open]` → `[]`，去掉 `if (!open) return`；挂载即 `getConfig()`。
     保留 `cancelled` 守卫（StrictMode 双调用下过期响应不得写 state）。
   - `handleReconnect` 里删掉 `onOpenChange(false)`，其余不变。
   - 外壳：

```tsx
<div className="flex min-h-0 flex-1 flex-col">
  {/* 与 PanelHeader / AgentForm 头部同高同内边距 */}
  <div className="flex h-12 shrink-0 items-center gap-2 border-b border-border pl-4 pr-2.5">
    <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">连接</h2>
  </div>
  <div className="min-h-0 flex-1 overflow-y-auto">
    <div className="flex max-w-3xl flex-col gap-4 px-4 py-4">
      {savedPatch !== null && <Banner tone="info">…</Banner>}
      …原表单字段原样…
    </div>
  </div>
  <div className="flex h-12 shrink-0 items-center justify-end gap-2 border-t border-border px-4">
    {savedPatch !== null && <Button …>重新连接</Button>}
    <Button variant="primary" …>保存</Button>
  </div>
</div>
```

   - **删除「关闭」按钮**（design §8）。
   - 头部注释更新：不再是 dialog，由 `SettingsPage` 挂载；挂载即读配置。

### 步骤 3 — SettingsPage（R2 / R3）

5. 新建 `desktop/src/renderer/src/features/settings/SettingsPage.tsx`，按 design §4：
   - `SettingsSection` 接口 + `SECTIONS` 常量（仅 `connection`）。
   - `useSidebarState('nontica.sidebar.settings')`；`SidebarPanel title="设置"`。
   - 列表：`<ul aria-label="设置模块">` → `<li>` → `<button aria-current data-settings-selected>`，
     类名对齐 `NavItem` / `AgentRow`（`text-xs rounded-md px-2 py-1.5`，选中
     `bg-accent-soft text-accent`），图标 + 标题单行。
   - 右列：`relative flex min-w-0 flex-1 flex-col overflow-hidden`；折叠时
     `SidebarCollapsedBar title="设置"`；内容 `active.render()`。
   - 不接 `actions`，不写空态分支。

### 步骤 4 — App.tsx 接线（R1 / R5 / R6 / R7）

6. `App.tsx`：
   - 删 `settingsOpen` state、`ConnectionSettings` import 与挂载。
   - `AppRail`：`onOpenSettings={() => realtimeStore.setView('settings')}`、
     `settingsActive={view === 'settings'}`。
   - 横幅按钮 → `realtimeStore.setView('settings')`。
   - 画布分支：`view === 'settings'` 放在 `showOnboarding` / `workspaceId === null` **之前**。
   - 顶部 JSDoc 的布局说明补一行 settings。

### 步骤 5 — 测试

7. `ConnectionPanel.test.tsx`：
   - `renderDialog` → `renderPanel`，渲染 `<ConnectionPanel />`（无 props）。
   - 新增用例：「重新连接」后**不**再有额外调用（原断言 `requestRealtimeRedialMock` 调用
     1 次保留）；「关闭」按钮不存在（`queryByRole('button', {name:'关闭'})` 为 null）。
   - 其余用例逻辑不变（AC3）。
8. 新建 `features/settings/SettingsPage.test.tsx`：
   - 渲染后：`list` 名为「设置模块」，仅 1 个按钮「连接」，`aria-current="true"`。
   - 右侧标题「连接」存在，表单「模式」字段存在。
   - 预置 `localStorage['nontica.sidebar.settings'] = {width:280, collapsed:true}` →
     出现「展开列表」按钮；点击后面板回来（AC2）。
9. `App.test.tsx`：
   - 「exposes the global entry points」：按钮名改「设置」。
   - 新增用例 AC1：点击「设置」→ 画布出现「设置模块」列表 + 标题「连接」，
     `queryByRole('dialog')` 为 null，rail 按钮带 `aria-pressed="true"`；点回 Issues →
     列表消失。
   - 新增用例 AC5：构造 401 + ws 非 open → 横幅出现 → 点「打开连接设置」→ 设置页。
   - 新增用例 AC6：`realtimeStore.reset()` + 空 workspace 列表 → onboarding 显示 →
     点「设置」→ 设置页显示、onboarding 消失 → 点 Issues → onboarding 回来。
     注意该用例里 `connectRealtime` 不应被调用（无 workspace）。

## 2. 验证命令

```bash
pnpm -C desktop exec tsc --noEmit     # 0 errors（含 @non/ui 源码）
pnpm -C desktop test                  # 全绿；用例数 = 基线 + 新增
pnpm -C desktop build                 # 不必需，但改了 App.tsx 建议跑一次确认打包
```

无显示环境：AC1 / AC2 / AC6 的真实渲染（选中态样式、侧栏拖宽、折叠动画）需要
`pnpm -C desktop dev` 人工过一遍，**不要**用单测结论代替。

## 3. 风险与回滚点

| 风险 | 位置 | 处置 |
|---|---|---|
| `ConnectionPanel` 挂载即 `getConfig()`，设置页每次进入都重灌表单（丢弃未保存编辑） | step 2 | 与弹窗「每次打开重灌」行为一致，可接受；PRD out of scope。在头部注释写明 |
| 测试 mock 的 `window.nontica` 没有 `getConfig`（App.test 的 bridge） | step 4 | `ConnectionPanel` 仅在 settings 视图挂载；App.test 新用例需在 bridge 里补 `getConfig` / `saveConfig`，或 `readConfig` 已存在可复用——实现时核对 `ConnectionPanel` 实际调用的方法名 |
| `AppView` 是 store 的全局 revision，新增字面量无影响 | step 1 | 无需处理；`setView` 早退逻辑不变 |
| 文件改名破坏 git 历史 | step 2 | 用 `git mv`，不用「新建 + 删除」 |

回滚：6 个文件整体 revert，无数据 / 配置残留。

## 4. 提交前检查门（交给 reviewer）

- [ ] `App.tsx` 中 `grep -n "settingsOpen\|ConnectionSettings\|AppDialog" ` 为空。
- [ ] `ConnectionPanel` 无 props；`useEffect` 依赖为 `[]`。
- [ ] `SECTIONS` 是唯一需要改动的新增设置项入口（加一项即多一个模块）。
- [ ] 设置页不读 `realtimeStore` 的 workspace 相关 selector。
- [ ] 中文文案、`aria-*` 齐全、无内联 style（侧栏宽度除外）。
- [ ] spec 更新（Phase 3.3）：`component-guidelines.md` §Styling rules 的布局段落补
      settings；新增「设置页」小节；`index.md` 的 Pre-Development Checklist 加一行。
