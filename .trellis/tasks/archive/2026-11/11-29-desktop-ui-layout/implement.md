# Implement：桌面端 UI 布局重构

执行顺序（每步后 `pnpm -C desktop exec tsc --noEmit`）：

- [ ] 1. `index.css`：加 `.app-drag` / `.app-no-drag` 工具类（`@layer utilities`）。
- [ ] 2. `components/shell/useSidebarState.ts`：localStorage 读写 + clamp + matchMedia 窄屏 + 拖拽 body 接管；纯函数 `clampSidebarWidth` / `parseSidebarPref` / `collapseByDrag` 抽到 `sidebar-prefs.ts` 便于单测。
- [ ] 3. `components/shell/PanelHeader.tsx`、`SidebarPanel.tsx`（含 resize handle + 键盘 + 折叠栏）。
- [ ] 4. `components/shell/AppRail.tsx`、`WindowToolbar.tsx`、`MainCanvas.tsx`。
- [ ] 5. `App.tsx` 接入新壳；`TaskList.tsx` 去掉 PageHeader（头部交给 PanelHeader）。
- [ ] 6. `IssuesPage.tsx` 改用 SidebarPanel；`AgentsPage.tsx` 改用 PanelHeader + 可滚动表格。
- [ ] 7. 测试：`components/shell/sidebar-prefs.test.ts`、`SidebarPanel.test.tsx`；更新 `App.test.tsx`（rail tab 切换、折叠后内容区占满）；核对 `IssuesPage.test.tsx` / `AgentsPage.test.tsx` 选择器。
- [ ] 8. 全量 `tsc` + `vitest`；`pnpm -C desktop build` 确认产物。

验证命令：
```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test
pnpm -C desktop build
```

回滚点：每一步一个 commit 粒度的改动集合，任一步失败 `git checkout -- <files>` 回到上一步。

Review gate（自查清单）：
- rail 三项 `role="tab"` + `aria-selected`，切换后选中任务保留。
- 工具栏 drag 区不吞掉按钮点击（`no-drag` 覆盖所有交互元素）。
- 侧栏拖拽期间无文本选中、无 transition；松手后 localStorage 写入正确。
- 折叠后 `inert`，Tab 键不会落入隐藏列表。
- 窄屏 (<900) 自动折叠且展开按钮 disabled。
- 所有颜色走 token；`dark:` 无需额外分支（token 自适应）。
