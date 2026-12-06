# 桌面端一体化标题栏：titleBarStyle hidden + Window Controls Overlay

## Goal

把 nontica 桌面端的系统标题栏去掉，让现有的 40px `WindowToolbar` 兼任标题栏：窗口按钮（最小化 / 最大化 / 关闭）叠在工具栏右上角并与当前主题同色，工具栏内容自动让出按钮所在区域。目标是回收系统标题栏占用的那一整行空间，并让窗口顶部成为一体的界面。

## Background

- 现状：`desktop/src/main/tray.ts` `createWindow`（约 L50）未设 `frame` / `titleBarStyle`，是系统默认标题栏；其下又渲染一条自绘的 40px `WindowToolbar`（`desktop/src/renderer/src/components/shell/WindowToolbar.tsx`），两层各占一行。
- `WindowToolbar` 已经是 `-webkit-app-region: drag` 拖拽区（`index.css` 的 `.app-drag` / `.app-no-drag`），交互子元素全部 `no-drag`。去掉系统标题栏后它直接就是标题栏。
- 上一个布局任务（11-29-desktop-ui-layout）把「真正隐藏系统标题栏」列为 Out of Scope，本任务补上。其 D5 决策：mac 红绿灯留位按 `navigator.platform` 判断（`paddingLeft` 88 / 12）。
- 发布目标只有 Linux AppImage（`electron-builder.yml`：`mac.target: []`、`win.target: []`），但窗口选项与样式对 mac / Windows 一并给正确值。
- 主进程与渲染进程之间只有一个桥：`window.nontica`（`src/preload/index.ts` 的 `NonticaBridge` 白名单，`contextIsolation: true` + `sandbox: true`）。
- 主题：`@non/ui` 的 `useTheme`（`localStorage['theme']`，值 light / dark / system，`<html>.dark` 是载体；system 时跟随 `prefers-color-scheme`）。渲染端目前没有主题切换入口，但暗色模式已可用（首屏防白闪脚本 + kit hook）。主进程不知道渲染端当前主题。
- 运行日志抽屉（`desktop/src/renderer/src/components/LogDrawer.tsx`）目前是 `fixed inset-y-0 right-0`，关闭按钮在窗口右上角——开启窗口按钮后会被原生按钮盖住，必须一并让位。
- Electron 实装版本 45.5.0；本任务的几何与启用条件按该版本源码核实（证据见 `design.md` §7）。

## Requirements

- R1 **隐藏系统标题栏**：`BrowserWindow` 用 `titleBarStyle: 'hidden'`，窗口内容延伸到顶部；`WindowToolbar` 成为唯一的顶栏（拖拽窗口 + 状态 + 全局动作）。不使用 `frame: false`（会丢掉系统阴影 / 动画 / 边缘缩放）。
- R2 **系统窗口按钮（Window Controls Overlay）**：所有平台开启 `titleBarOverlay`，高度与 `WindowToolbar` 一致（40px）。非 mac 由系统绘制最小化 / 最大化 / 关闭按钮；mac 保留原生红绿灯。不自绘按钮、不新增最小化 / 最大化 / 关闭的 IPC 通道。
- R3 **主题跟随**：overlay 的底色与符号色跟随渲染端的明暗主题（取自 `@non/ui` 的 `--bg` / `--fg-muted` 语义令牌的实际色值），主题变化时无需重启应用即可更新。
- R4 **安全区**：工具栏内容与日志抽屉的内容不得与窗口按钮重叠。布局用 Window Controls Overlay 的 CSS 环境变量（`env(titlebar-area-x)` / `env(titlebar-area-width)`）推导，而非写死按钮宽度——Linux 按钮宽度随 GTK 主题变化（Adwaita 约 118px，Breeze 更窄，无图标主题时回退 Chromium 矢量按钮），部分主题（如 Yaru）按钮在左侧，此时 `titlebar-area-x > 0`。
- R5 **mac 红绿灯对齐**：mac 上保留原生红绿灯，并用 `trafficLightPosition` 把它们放到 `AppRail` 的 Brand 右侧、与 `WindowToolbar` 垂直居中。
- R6 **菜单栏不占行**：隐藏系统标题栏后应用菜单栏（`installAppMenu`）不得在窗口顶部再占一行（Linux 上 `autoHideMenuBar`，Alt 唤出）。
- R7 **关闭按钮语义不变**：overlay 的关闭按钮仍走现有的「关闭 = 隐藏到托盘」（D7），托盘「退出」仍是唯一真正退出路径；无需改动现有 `close` 处理逻辑。
- R8 **无新增依赖、不改 `@non/ui`**；所有颜色走语义令牌，不写 hex 字面量到组件里。
- R9 **测试**：新增单测覆盖本任务的纯逻辑与组件行为；`pnpm -C desktop exec tsc --noEmit` 0 错误，`pnpm -C desktop test` 全绿。

## Decisions

| # | 决策 |
|---|---|
| A1 | **用系统按钮（`titleBarOverlay`），不自绘**。用户已确认。官方推荐做法，符合各平台习惯，且不用给 preload 白名单加窗口控制能力（`NonticaBridge` 保持最小）。 |
| A2 | **不做「使用一体化标题栏」设置项**。用户已确认。回滚靠 `git revert`。 |
| A3 | **主题同步走「渲染端告知主进程」**：渲染端把解析后的主题（`light` / `dark`）通过一个新的 invoke 通道发给主进程，主进程调 `win.setTitleBarOverlay()`。不引入 `nativeTheme` 作为真相来源——应用主题可以是 `light` / `dark` / `system` 中任意一种（`localStorage['theme']`），`nativeTheme.shouldUseDarkColors` 只反映操作系统外观，与「应用实际显示的主题」在用户显式选 light 或 dark 时不一致。 |
| A4 | **安全区用 CSS 环境变量，原点是窗口左缘**：`env(titlebar-area-x)` / `env(titlebar-area-width)` 以窗口为参照，而 `WindowToolbar` 从 56px 的 `AppRail` 右侧开始，所以横向换算用窗口宽 `100vw`，不能用工具栏自己的 `100%`。fallback 取「WCO 未就绪 / 未启用时」的现状间距（左 12px、右 8px），CSS 变量就绪后由其接管。 |
| A4b | **mac 也必须给 `titleBarOverlay`**：只给 `titleBarStyle: 'hidden'` 时 WCO 不启用、`env(titlebar-area-*)` 无值（`IsWindowControlsOverlayEnabled()` 要求 titleBarStyle 为 hidden **且** `titlebar_overlay_` 为真）。mac 上只需 `{ height: 40 }`（`color` / `symbolColor` 仅 win32 / linux）。 |
| A4c | **`WindowToolbar` 不再按平台分叉横向留位**：mac 的红绿灯在 `AppRail` 上方、不在工具栏内，所以所有平台的左 fallback 都是 12px，横向留位完全交给 `env(titlebar-area-x)`。`WindowToolbar` 去掉 `platform` prop 与 `isMacPlatform()`。 |
| A5 | **纯逻辑可单测**：窗口选项构造、主题 → 颜色映射放 `src/main/window-options.ts`，安全区 CSS 值放 `components/shell/titlebar-safe-area.ts`——都不依赖 `electron`（vitest 不 mock `electron`，现有主进程测试都只测纯模块）。jsdom 读不出 `env()` / `calc()` 的解析值，所以组件测试断言纯函数的返回对象，不断言像素结果。 |
| A6 | **平台值取自 preload 的 `process.platform`**：沙箱 preload 里 `process.platform` 可用（Electron 45.5.0 `shell/renderer/preload_utils.cc` `SetProcessProperties`），作为 `NonticaBridge` 的只读字符串属性 `platform` 暴露，渲染端首帧即得、无闪动；不新增 `getPlatform` IPC，不写异步 hook。渲染端不再用已废弃的 `navigator.platform`。 |
| A7 | **首帧配色由主进程自己定**：`createWindow` 构造窗口后对非 mac 立即 `win.setTitleBarOverlay(overlayOptions('light'))`，不依赖渲染端上报；渲染端的 `setTheme` 只负责主题**变化**时更新。首帧短暂亮色可接受（防白闪脚本与 kit 主题 store 都以亮色为默认）。 |

## Acceptance Criteria

- [ ] AC1 系统标题栏消失：窗口顶部只有 40px 的 `WindowToolbar`，其上方没有系统标题栏行；拖拽工具栏空白处可移动窗口。
- [ ] AC2 Linux / Windows 出现系统窗口按钮，按钮区高度为 40px（与工具栏等高）；点击最小化 / 最大化 / 关闭行为正确，关闭只是隐藏到托盘。
- [ ] AC3 overlay 底色与符号色符合主题：亮色主题下与 `--bg` / `--fg-muted` 一致，暗色主题下与暗色令牌一致；主题变化后无需重启即更新。
- [ ] AC4 「重启服务」「日志」不被窗口按钮遮挡：工具栏右侧动作区在窗口按钮左侧结束，并保留 8px 间距；日志抽屉的关闭按钮同样不被遮挡。
- [ ] AC5 mac 上红绿灯位于 `AppRail` 的 Brand 右侧、垂直居中于顶部 40px，不与任何内容重叠。（本次无 mac 环境，按代码与单测核对，不做真机验证；几何按 Electron 源码推导，见 `design.md` §1.2。）
- [ ] AC6 菜单栏不占行：窗口顶部没有菜单栏行；Linux 上按 Alt 可唤出菜单。
- [ ] AC7 `tsc` 0 错误、`vitest` 全绿（含新增单测）；`pnpm -C desktop build` 产物成功。
- [ ] AC8 `pnpm -C desktop dev` 在 Linux 桌面环境实际运行：标题栏一体、按钮可用、主题切换后 overlay 变色。（本会话无显示环境，留给用户手工验证。）

## Out of Scope

- 自绘窗口按钮、自定义按钮样式 / 悬停效果。
- 主题切换入口本身（工具栏里的明暗切换按钮）——本任务只保证「主题变了 overlay 跟着变」。
- mac `hiddenInset` / `customButtonsOnHover`、毛玻璃（`vibrancy`）、窗口圆角。
- Linux 上 Wayland 的服务端装饰（SSD）适配——若桌面环境强制 SSD，`titleBarStyle: 'hidden'` 可能不生效，届时记录为已知限制。
- Windows 打包（`win.target: []` 不变）。
