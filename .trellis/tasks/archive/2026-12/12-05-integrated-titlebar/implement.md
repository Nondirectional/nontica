# Implement：一体化标题栏

对应 `design.md`。执行顺序按依赖排列（类型 → 主进程 → preload → 渲染端 → 测试），每步后跑 `pnpm -C desktop exec tsc --noEmit`。步骤 1–10 为本次派发范围；文档同步与实机验证由主会话负责。

## 步骤

- [x] 1. `desktop/src/shared/types.ts`：新增 `export type ResolvedTheme = 'light' | 'dark'`（带注释：渲染端解析后的主题，`@non/ui` `useTheme().resolvedTheme`）。
- [x] 2. 新建 `desktop/src/main/window-options.ts`：`TOOLBAR_HEIGHT = 40`、`overlayColors(theme)`（亮 / 暗色表，取自 `@non/ui` `tokens.css` 的 `--bg` / `--fg-muted`，注释标明来源）、`titleBarOptions(platform)`、`overlayOptions(theme)`。纯函数，对 electron 只 `import type`（design §1 代码块为准）。
- [x] 3. `desktop/src/main/tray.ts` `createWindow`：基础选项加 `autoHideMenuBar: true`，展开 `...titleBarOptions(process.platform)`；构造后对非 mac 立即 `win.setTitleBarOverlay(overlayOptions('light'))`。
- [x] 4. `desktop/src/main/ipc.ts`：`nontica:setTheme`（`guard` 校验 + 只接受 `'light'` / `'dark'` + 非 mac 调 `win.setTitleBarOverlay(overlayOptions(theme))`）；`IPC_CHANNELS` 补 `nontica:setTheme`。审查补充：值校验抽成 `window-options.ts` 的 `isResolvedTheme(value: unknown): value is ResolvedTheme` 并加了单测（主进程侧原本没有覆盖）。
- [x] 5. `desktop/src/preload/index.ts`：`NonticaBridge` 加 `setTheme(theme: ResolvedTheme): Promise<void>` 与只读 `platform: string`（= `process.platform`）并实现。
- [x] 6. 新建 `desktop/src/renderer/src/components/shell/titlebar-safe-area.ts`：`RAIL_WIDTH`、`ACTIONS_GAP`、`toolbarStatusPaddingLeft()`、`toolbarActionsPaddingRight()`（design §3.1 代码块为准）。**审查时删掉了 design 里的 `logDrawerPaddingRight()`**：抽屉改为从 `top-10` 开始后已整体位于窗口按钮下方，该函数没有任何调用方，保留即死导出。
- [x] 7. `desktop/src/renderer/src/components/shell/WindowToolbar.tsx`：去掉 `platform` prop 与 `isMacPlatform()`；header 左内边距用 `toolbarStatusPaddingLeft()`，动作区右内边距用 `toolbarActionsPaddingRight()`（替代 `pr-2`）。**验收点：留位全部用 padding / calc，不出现 margin（margin 不是 drag 区）。**
- [x] 8. `desktop/src/renderer/src/App.tsx`：删掉 `navigator.platform` 与 `WindowToolbar` 的 `platform` prop；`const { resolvedTheme } = useTheme()`（`@non/ui`）+ `useEffect(() => { void window.nontica.setTheme(resolvedTheme) }, [resolvedTheme])`。
- [x] 9. `desktop/src/renderer/src/components/shell/AppRail.tsx`：`Brand` 外层加 `app-drag`，让顶部 40px 整条可拖。
- [x] 10. `desktop/src/renderer/src/components/LogDrawer.tsx`：根容器 `inset-y-0` → `top-10 bottom-0`（其余类名不变，仍靠右）。
- [x] 11. 测试：
  - [x] 11a. 新建 `desktop/src/main/window-options.test.ts`（design §6 第一行：三平台选项形状 + `overlayOptions` 与 `tokens.css` 一致性，读 `desktop/node_modules/@non/ui/src/tokens.css` 解析）。
  - [x] 11b. 新建 `desktop/src/renderer/src/components/shell/titlebar-safe-area.test.ts`（design §6 第二行）。
  - [x] 11c. 新建 `desktop/src/renderer/src/components/shell/WindowToolbar.test.tsx`（design §6 第三行）。
  - [x] 11d. `desktop/src/renderer/src/App.test.tsx`：`bridge` stub 补 `setTheme: vi.fn(async () => {})`；在「renders rail + toolbar + canvas」用例里补断言：mount 后 `setTheme` 以 `'light'` 被调用一次。
- [x] 12. 文档同步（主会话）：`.trellis/spec/frontend/component-guidelines.md` §Styling rules（`WindowToolbar` 安全区规则、`LogDrawer` `top-10`、Brand `app-drag`、拖拽区不挂 `onContextMenu`）、`directory-structure.md`（IPC 表加 `nontica:setTheme`，preload 白名单加 `setTheme` / `platform`，`main/` 清单加 `window-options.ts`）、`quality-guidelines.md`（WCO 的 headless 限制）；`README.md` 桌面应用一节视情况补一句。
- [ ] 13. 实机验证（需显示环境，本会话无）：`pnpm -C desktop build` → `pnpm -C desktop dev`，逐项核对 AC1–AC4、AC6、AC8；特别检查：拖拽工具栏空白处能移动窗口、最小化 / 最大化 / 关闭（隐藏到托盘）、亮暗主题切换后按钮区变色、「重启服务」「日志」不被按钮遮挡、日志抽屉关闭按钮不被遮挡、Alt 唤出菜单栏、右键拖拽区弹系统菜单。

## 验证命令

```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test
pnpm -C desktop build
```

## 回滚点

- 步骤 1–5（主进程 + preload）与步骤 6–11（渲染端）各是一个可独立 `git checkout -- <files>` 的集合；整体回滚为单个 commit 的 `git revert`。
- 无数据迁移、无配置变更。

## Review gate（自查清单）

- 非 mac 才调用 `setTitleBarOverlay`；调用前窗口未销毁。
- `nontica:setTheme` 有 `guard` + 值校验（只接受 `'light'` / `'dark'`）。
- 工具栏所有交互子元素仍带 `app-no-drag`；`.app-drag` 上无 `onContextMenu`。
- 留位全部用 padding / calc，无 margin；无 hex 写进组件（颜色只在 `window-options.ts`）。
- `window.nontica` 新增能力都在 `NonticaBridge` 白名单里，renderer 无新增 `ipcRenderer` 直连。
- 主进程颜色表与 `tokens.css` 一致性测试通过。
- 无 `navigator.platform`、无 `isMacPlatform` 残留（`rg "navigator\.platform|isMacPlatform" desktop/src` 应无命中）。

## 实际结果（2026-12-05）

- 步骤 1–12 全部完成。三条验证命令最终结果：`tsc --noEmit` 0 错误；`vitest run` 52 文件通过 / 1 跳过（`supervisor.integration`，需 `NONTICA_ACCEPT=1`），684 用例通过 / 7 跳过；`pnpm -C desktop build` 成功（产出 `desktop/out/main/index.cjs`、`desktop/out/preload/index.cjs`）。
- 与 design 的偏差：
  - `ipc.ts` handler 首参命名为 `_e`（tsconfig `noUnusedParameters`）。
  - `WindowToolbar.test.tsx` 用正则 `/env\([^)]*titlebar-area-x[^)]*\)/` 断言 `getAttribute('style')`：jsdom 的 cssstyle 会把 `env(titlebar-area-x, 0px)` 重写成 `env(0px * , * titlebar-area-x)`，精确字符串匹配不可行。
  - `WindowToolbar.test.tsx` 显式 `afterEach(cleanup)`：本项目 vitest 未开 globals，RTL 不会自动清理，工具栏是单例 landmark，不清理会在 `document.body` 里累积。
  - 删除了 design §3.1 的 `logDrawerPaddingRight()`（见步骤 6 的说明）；design.md 未回改，以本节为准。
- 主会话在 worker 产出上做的清理：`LogDrawer.tsx` 的注释移出 `return (`、`types.ts` 文件头注释恢复为 `//` 风格、5 个新文件与 `LogDrawer.tsx` 补回末尾换行、`titlebar-safe-area.ts` 删除多余的中文尾注。
- 已知取舍（未改，有意）：
  - 左内边距 `calc(env(titlebar-area-x, 0px) + 12px)` 相对工具栏自身左缘（窗口 x=56），而 env 原点是窗口左缘。Linux 默认（右侧按钮、`titlebar-area-x = 0`）无影响；mac 与左侧按钮的 Linux 主题会多让出 56px，偏保守、不会重叠。design §3.1 的 `max()` 备选方案本次不做。
  - `App.tsx` 的 effect 直接调用 `window.nontica.setTheme`，不做存在性判断：preload 与 renderer 同包构建，不存在「旧 preload」组合；bridge 是白名单契约，可选链会掩盖契约漂移。
- 审查流程说明：`acp_delegate` reviewer 两次派发（30 分钟、20 分钟上限）均超时且无报告，改由主会话逐项自查 Review gate 与安全基线，结论均通过；上面两处代码调整（删死导出、抽 `isResolvedTheme`）即自查产出。
- 步骤 13 实机验证未做：本会话无显示环境（无 `DISPLAY` / `WAYLAND_DISPLAY`，无 Xvfb）。需要在有桌面的机器上 `pnpm -C desktop dev` 核对 AC1–AC4、AC6、AC8；mac 的 `trafficLightPosition: { x: 68, y: 13 }` 是按 Electron 源码推导的，未经真机验证。
