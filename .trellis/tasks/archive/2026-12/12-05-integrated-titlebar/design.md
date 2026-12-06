# Design：一体化标题栏（titleBarStyle hidden + WCO）

对应 `prd.md`。改动面：`desktop/src/main/`（窗口选项 + 一个新 IPC + 主题 → overlay 颜色）、`src/preload/index.ts`、`src/shared/types.ts`、`src/renderer/src/`（`App.tsx`、`components/shell/WindowToolbar.tsx`、`components/shell/AppRail.tsx`、`components/shell/titlebar-safe-area.ts`、`components/LogDrawer.tsx`）。不改 `@non/ui`，不改 Go 侧，不改 electron-builder。

## 1. 窗口选项（main）

构造逻辑提取到新文件 `desktop/src/main/window-options.ts` —— 纯函数、不 import `electron`（只 `import type`），所以 vitest 无需 mock `electron` 就能直接测（现有主进程测试 `csp.test.ts` / `config-merge.test.ts` / `supervisor-logic.test.ts` 都是这个路数）。

```ts
export const TOOLBAR_HEIGHT = 40

/** 返回 createWindow 需要的「标题栏相关」选项，展开进 BrowserWindow 构造参数。 */
export function titleBarOptions(platform: string): TitleBarOptions {
  if (platform === 'darwin') {
    return {
      titleBarStyle: 'hidden',
      titleBarOverlay: { height: TOOLBAR_HEIGHT },
      trafficLightPosition: { x: 68, y: 13 },
    }
  }
  return { titleBarStyle: 'hidden', titleBarOverlay: { height: TOOLBAR_HEIGHT } }
}

/** 非 mac 用：setTitleBarOverlay 的参数 = 按钮区高度 + 当前主题的 overlay 配色。 */
export function overlayOptions(theme: ResolvedTheme): TitleBarOverlayOptions {
  return { height: TOOLBAR_HEIGHT, ...overlayColors(theme) }
}
```

- **不用 `frame: false`**：它会去掉系统阴影 / 动画 / 边缘缩放（Windows 上 `thickFrame` 默认 true 才补回来）。`titleBarStyle: 'hidden'` 是「内容延伸到标题栏区域」的官方路径。
- **mac 也给 `titleBarOverlay`**：只给 `titleBarStyle: 'hidden'` 时 WCO 不启用、`env(titlebar-area-*)` 无值（PRD A4b）。mac 上只需 `height`，`color` / `symbolColor` 不生效。
- **`autoHideMenuBar: true`**（Linux / Windows 生效）：否则去掉标题栏后 `installAppMenu` 的菜单栏会在窗口顶部再占一行；Alt 可唤出。直接写在 `createWindow` 的基础选项里。
- **颜色在构造后用 `setTitleBarOverlay` 给，不写进构造参数**：构造后立即对非 mac 调 `win.setTitleBarOverlay(overlayOptions('light'))`，保证首帧就是主题色（PRD A7）。只在非 mac 调用。`setTitleBarOverlay` 只能在 WCO 已启用后调用（官方文档："On a window with Window Controls Overlay already enabled, this method updates the style of the title bar overlay."）。

### 1.2 mac 红绿灯几何（按 Electron 45.5.0 源码推导，无真机验证）

- `trafficLightPosition.x` 是**关闭按钮左缘**的窗口横坐标（`WindowButtonsProxy::redraw` 里 `start = margin_.x()`）。`AppRail` 宽 56px，Brand 方块占 x≈14–42，所以取 `x: 68`（rail 56 + 12），红绿灯组从 Brand 右侧 12px 处开始，三颗按钮约占 x 68–134。
- `trafficLightPosition.y` 在同时给了 `titleBarOverlay.height` 时是「按钮底边到按钮容器底边的距离」（`getCurrentMargin`：`y = height_ - buttonHeight - margin_.y()`），且仅当该值不等于系统默认边距时才被采用，否则按钮在容器内垂直居中。红绿灯按钮高约 12–14px，容器高 40px，`y: 13` 让按钮落在 y≈13–27 之间，与 40px 工具栏视觉居中。
- 证据与行号见 §7.2。

颜色映射 `overlayColors(theme)`（同文件，纯函数）：

| theme | `color`（overlay 底色） | `symbolColor`（按钮符号） |
|---|---|---|
| `light` | `#f9fafb`（`--bg` 亮色） | `#4a5565`（`--fg-muted` 亮色） |
| `dark`  | `#0a0b0d`（`--bg` 暗色）  | `#9da1a8`（`--fg-muted` 暗色） |

色值来自 `@non/ui` `tokens.css`（`desktop/node_modules/@non/ui/src/tokens.css`）。它们是 **主进程里的字面量**（渲染端令牌无法跨进程读取），集中放在这一处并在注释里标明来源；符号色用 `--fg-muted` 而非 `--fg`，与工具栏现有文字（`text-fg-muted`）同一视觉层级。若 kit 升级改了令牌值，这里要同步 —— 用读 `tokens.css` 的单测锁住一致性（见 §6）。

`tray.ts createWindow` 改为：

```ts
const win = new BrowserWindow({
  width: 1280, height: 820, minWidth: 960, minHeight: 600,
  show: false, backgroundColor: '#00000000', title: 'nontica',
  autoHideMenuBar: true,
  ...titleBarOptions(process.platform),
  webPreferences: { /* 不变 */ },
})
if (process.platform !== 'darwin') win.setTitleBarOverlay(overlayOptions('light'))
```

## 2. IPC：主题上报

按 directory-structure 的顺序加能力：`shared/types.ts` → `main/ipc.ts` → `preload/index.ts`。

`shared/types.ts`：

```ts
/** 渲染端解析后的主题（@non/ui useTheme().resolvedTheme）。 */
export type ResolvedTheme = 'light' | 'dark'
```

`ipc.ts`：

```ts
// 渲染端当前主题 → 窗口按钮 overlay 配色。mac 无系统配色，忽略。
ipcMain.handle('nontica:setTheme', (e, theme: unknown): void => {
  if (!guard(getWindow())) return
  if (theme !== 'light' && theme !== 'dark') return
  const win = getWindow()
  if (win && process.platform !== 'darwin') win.setTitleBarOverlay(overlayOptions(theme))
})
```

`preload` 的 `NonticaBridge` 增加一项：`setTheme(theme: ResolvedTheme): Promise<void>`；另加只读属性 `platform: string`（= `process.platform`，沙箱 preload 里可读，PRD A6）；`IPC_CHANNELS` 文档清单同步。

**为什么由渲染端推**（PRD A3）：主题真相在渲染端 `localStorage['theme']`（可为 light / dark / system），主进程读不到；`nativeTheme.shouldUseDarkColors` 只反映 OS 外观，用户显式选 light / dark 时与应用实际主题不一致。system 模式下 OS 外观变化由 kit 的 `useTheme`（监听 `prefers-color-scheme`）转成 `resolvedTheme` 变化，仍走同一条上报路径。

## 3. 渲染端

### 3.1 安全区换算（`components/shell/titlebar-safe-area.ts`，纯函数）

WCO 的环境变量以**窗口左上角为原点**，而 `WindowToolbar` 从 56px 的 `AppRail` 右侧开始。把换算集中到一个无 JSX 的 `.ts` 模块（component-guidelines：纯展示逻辑放 widget 旁的 `.ts`），组件只消费它返回的对象。

```ts
/** AppRail 宽度（components/shell/AppRail.tsx 的 w-14）。 */
export const RAIL_WIDTH = 56
/** 工具栏动作区与窗口按钮之间、以及现状下与窗口右缘之间的间距。 */
export const ACTIONS_GAP = 8

/**
 * 工具栏动作区的右内边距。fallback 取「WCO 未就绪 / 未启用」时的现状：
 * env(titlebar-area-x, 0px) + env(titlebar-area-width, 100vw) == 100vw → 恰为 8px。
 */
export function toolbarActionsPaddingRight(): string {
  return 'calc(100vw - env(titlebar-area-x, 0px) - env(titlebar-area-width, 100vw) + 8px)'
}

/** 工具栏左侧状态区的左内边距：窗口左侧有按钮的 Linux 主题让位，其余平台保持 12px。 */
export function toolbarStatusPaddingLeft(): string {
  return 'calc(env(titlebar-area-x, 0px) + 12px)'
}

/** 日志抽屉内容区（含关闭按钮）的右内边距：与动作区同一公式。 */
export function logDrawerPaddingRight(): string {
  return toolbarActionsPaddingRight()
}
```

- **右侧**：按钮占用宽度 = `100vw - titlebar-area-x - titlebar-area-width`。`padding-right` = 按钮宽 + 8px 间距。WCO 未就绪时 fallback 恰好等于现状 `pr-2`（8px）。
- **左侧**：`titlebar-area-x` 是左侧按钮（若主题把按钮放左边）的右缘。mac 的红绿灯在 `AppRail` 上方、不在工具栏内，但 `titlebar-area-x` 仍约为 134px（68 + 按钮组宽约 66px），所以 mac 上工具栏状态区会被多推开约 134px——这是**有意**的：状态区本来就在 rail 右侧，被推开后的起点 = 红绿灯右缘 + 12px。若实机观感不佳，可改为 `calc(max(env(titlebar-area-x, 0px), 56px) + 12px)`，本次不做。
- jsdom 读不出 `env()` / `calc()` 的解析值（`el.style.paddingLeft` 对 `env()` 返回空串，对 `calc()` 返回重排后的乱码），所以测试断言这些函数的返回字符串，组件测试断言 `getAttribute('style')` 含 `env(titlebar-area-` 片段。

### 3.2 `WindowToolbar.tsx`

```tsx
export function WindowToolbar({ status, actions }: { status: ReactNode; actions?: ReactNode }) {
  return (
    <header role="toolbar" aria-label="窗口工具栏" data-testid="window-toolbar"
      className="app-drag flex h-10 w-full shrink-0 items-center gap-2"
      style={{ paddingLeft: toolbarStatusPaddingLeft(), paddingRight: 0 }}>
      <div className="app-no-drag flex min-w-0 items-center gap-3">{status}</div>
      {actions ? (
        <div className="app-no-drag ml-auto flex items-center gap-1"
          style={{ paddingRight: toolbarActionsPaddingRight(), boxSizing: 'border-box' }}>
          {actions}
        </div>
      ) : null}
    </header>
  )
}
```

要点：

- props 去掉 `platform`，删除 `isMacPlatform`（全仓无其他引用）。`App.tsx` 里对应的 `navigator.platform` 一并删除。
- **拖拽区连续**：留位用 padding，不用 margin —— margin 不属于元素盒子，会成为不可拖拽的死区。
- 现有的 `pr-2` 被 `toolbarActionsPaddingRight()` 取代；WCO 未就绪时数值相同。
- 测试里 `getComputedStyle` 读不到 `env()` 的解析值，因此组件测试断言 **inline style 里含有 `env(titlebar-area-` 片段** 与 `app-no-drag`，不断言像素结果。

### 3.3 顶部整条可拖（`components/shell/AppRail.tsx`）

`Brand` 外层（现为 `flex h-10 w-full items-center justify-center`）加 `app-drag`。红绿灯 / 窗口按钮所在处由系统接管，拖拽区只是兜底，不与按钮冲突。rail 的其余部分（导航按钮）不变。

### 3.4 日志抽屉让位（`components/LogDrawer.tsx`）

根容器 `fixed inset-y-0 right-0 …` 改为 `fixed inset-x-0 bottom-0 top-10 …`（从工具栏下沿开始，`top-10` = 40px），使抽屉自己的关闭按钮（`aria-label="关闭日志"`）落在窗口按钮下方，不被遮挡。抽屉宽 `w-[560px]`、`max-w-full` 保持；根容器仍靠右（`right-0`），所以类名用 `right-0 bottom-0 top-10 left-auto`。

修正：保留 `right-0`，只把 `inset-y-0` 换成 `top-10 bottom-0`——根容器是 `fixed` + `w-[560px]`，`inset-x-0` 会让它被两侧同时约束而撑满整宽，不能用。最终类名：`fixed bottom-0 right-0 top-10 z-40 flex w-[560px] max-w-full flex-col border-l border-border bg-bg shadow-lg`。

### 3.5 主题上报（`App.tsx`）

```tsx
const { resolvedTheme } = useTheme()          // @non/ui
useEffect(() => { void window.nontica.setTheme(resolvedTheme) }, [resolvedTheme])
```

`useTheme()` 在 `App` 里调用是安全的：`App.test.tsx` 的 jsdom 环境已 polyfill `matchMedia`（`test/setup.ts`），kit 的 theme store 是模块级单例；jsdom 下 `resolvedTheme` 默认 `'light'`。

`window.nontica.platform` 不再被 `App` 使用（工具栏不按平台分叉），但仍在 `NonticaBridge` 白名单里，供后续需要平台的组件使用。

### 3.6 `index.css`

`.app-drag` / `.app-no-drag` 不变。无需新增全局样式。

## 4. 关闭 / 托盘语义

不变。`win.on('close')` 里 `!quitting → preventDefault + hide()` 继续生效，overlay 的关闭按钮触发的就是 `close` 事件（PRD R7）。

## 5. 兼容 / 回滚

- 不改 store 形状、不改 WS / HTTP、不改配置文件。新增的 `nontica:setTheme` 是增量；新增的 `platform` 属性是只读常量。旧渲染端对新主进程无感。
- `window.nontica.setTheme` 在测试 stub 里缺失会抛错：`App.test.tsx` 的 `bridge` stub 要补 `setTheme: vi.fn(async () => {})`。`ProjectDialog.test.tsx` / `SidebarPanel.test.tsx` / `WorkspaceSwitcher.test.tsx` / `ConnectionSettings.test.tsx` 都不渲染 `App`，无需改。
- 右键拖拽区由系统处理（弹窗口系统菜单）：`.app-drag` 元素上不得挂自定义 `onContextMenu`（Electron 文档 custom-window-interactions）。
- 回滚：单个 commit `git revert` 即可，无数据迁移。
- 已知限制（PRD Out of Scope）：Wayland + 服务端装饰的桌面环境可能忽略 `titleBarStyle: 'hidden'`。

## 6. 测试设计

| 文件 | 用例 |
|---|---|
| `src/main/window-options.test.ts` | `titleBarOptions('darwin')` → `titleBarStyle: 'hidden'` + `titleBarOverlay.height === 40` + `trafficLightPosition: { x: 68, y: 13 }`，**无** `color` / `symbolColor`；`titleBarOptions('linux' / 'win32')` → `titleBarOverlay.height === 40` 且**无** `trafficLightPosition`；`overlayOptions('light' / 'dark')` 的 `color` / `symbolColor` 与 `desktop/node_modules/@non/ui/src/tokens.css` 的 `:root` / `.dark` 段 `--bg` / `--fg-muted` 一致（读文件解析，防止 kit 改令牌后这里漂移）。 |
| `src/renderer/src/components/shell/titlebar-safe-area.test.ts` | 三个函数返回的字符串含 `env(titlebar-area-x` 与 `env(titlebar-area-width`（左内边距只含 `titlebar-area-x`）；右侧公式的 fallback 代入 0 / 100vw 后等于 8px。 |
| `src/renderer/src/components/shell/WindowToolbar.test.tsx` | 渲染 toolbar：inline style 含 `env(titlebar-area-x`（左）与 `env(titlebar-area-width`（右）；交互子元素带 `app-no-drag`；无 `actions` 时不渲染动作区。 |
| `App.test.tsx` | 现有「renders rail + toolbar + canvas」用例补断言：mount 后 `bridge.setTheme` 以 `'light'` 被调用过一次。 |

## 7. 证据（Electron 45.5.0 源码，2026-12-05 核对）

### 7.1 WCO 启用条件与几何

- `shell/browser/native_window.h` `IsWindowControlsOverlayEnabled()` = `title_bar_style() == kHidden || [仅 mac] kHiddenInset` **且** `titlebar_overlay_`；`shell/browser/native_window.cc`：`titleBarOverlay` 为对象 → `titlebar_overlay_ = true; titlebar_overlay_height_ = dict.ValueOrDefault(kOverlayHeight, 0)`。→ mac 必须同时给 `titleBarOverlay`。
- mac `native_window_mac.mm` `GetWindowControlsOverlayRect()`：`if (!titlebar_overlay_) return std::nullopt;`；全屏返回 `gfx::Rect()`；启用后 `buttons = [buttons_proxy_ getButtonsContainerBounds]`，`overlay.set_width(GetContentSize().width() - NSWidth(buttons))`，`overlay.set_x(NSMaxX(buttons))`（非 RTL）。
- Linux `shell/browser/ui/views/electron_frame_view_layout_linux.cc`：`GetWindowControlsOverlayRect()` → `x = max(0, minimum_titlebar_x_ - client_left)`，`right = min(client_right, maximum_titlebar_x_) - client_left`，高 = `GetTopAreaHeight() - GetFrameBorderInsets().top()`；`GetWCOContentHeight()` = `titlebar_overlay_height()`（非 0 时）；`GetTopAreaHeight()` 在 `ShouldShowTitlebarAndBorder()` 为 false 时为 0（全屏 / translucent）。`GetLeadingButtonRect` 仅当 `minimum_titlebar_x_ > insets.left()` 时非空 → 按钮在左侧的主题 `titlebar-area-x > 0`。
- Linux 按钮宽度随 GTK 主题变（`freedesktop_nav_button_provider.cc` `RedrawImages`：`height = max(16, top_area_height)`，Adwaita 风格 pill 24 / margin 5 / spacing 3 / end 5，三按钮约 118px；Breeze pill 18；无图标主题回退 Chromium 矢量按钮）→ 必须用 `env(titlebar-area-width)`。
- `ElectronFrameViewLinux::CreateCaptionButtons` 仅 WCO 启用时建按钮；`NonClientHitTest`：按钮 → HTCLOSE / HTMAXBUTTON / HTMINBUTTON，leading / trailing 按钮矩形 → HTCAPTION，再 `window_->NonClientHitTest(point)`（app-region drag 在 overlay 区生效）。`Layout()` 末尾 `LayoutWindowControlsOverlay()` → `NotifyLayoutWindowControlsOverlay()`（resize / 全屏 / 主题变化后重推）；`WebContents::DidFinishNavigation` 也调。
- 配色：`ElectronFrameViewLinux::UpdateButtonColors` 读 `overlay_button_color()` / `overlay_symbol_color()`，并喂给 freedesktop provider `SetTitlebarColors(background, symbol)`；`UpdateCaptionButtonPlaceholderContainerBackground` 用 `overlay_button_color()` 画按钮底色。

### 7.2 mac 红绿灯位置语义（`shell/browser/ui/cocoa/window_buttons_proxy.mm`，v45.5.0）

- `redraw`：`start = margin_.x()`（非 RTL）= 关闭按钮左缘；容器高 = `button_height + 2*margin_.y()`，`useCustomHeight`（`height_ > button_height + 2*default_margin_.y()`）时 = `height_`。
- `getCurrentMargin`：`height_ != 0` → `y = (height_ - buttonHeight) / 2`；若 `margin_.y() != default_margin_.y()` → `y = height_ - NSHeight(left.frame) - margin_.y()`。即显式给的 `trafficLightPosition.y` 是自容器底边向上的偏移。`height_ == 0` 时按钮在标题栏容器内居中，给的 `y` 被忽略。
- `native_window_mac.mm` L253-269：transparent 或无 frame 且 style≠kNormal 时创建 `buttons_proxy_`，`[buttons_proxy_ setHeight:titlebar_overlay_height()]`，有 `traffic_light_position_` 则 `setMargin`；kHiddenInset 默认 `gfx::Point(12, 11)`。

### 7.3 沙箱 preload 的 `process.platform`

`shell/renderer/preload_utils.cc` `SetProcessProperties`：`process->Set("platform", node::per_process::metadata.platform)`；`preload_environment.cc` `CreateProcessObject` 复制 base 属性后调用它。→ 沙箱 preload 里 `process.platform` 可读。

### 7.4 测试环境限制

jsdom 29.1.1（cssstyle）对 inline style 的 `env()` 返回空串、对 `calc()` 返回重排后的串，`getComputedStyle` 读不到解析值 → 测试只断言纯函数返回值与 `style` 属性片段。

### 7.5 无法在本会话验证的部分

本机无 `DISPLAY` / `WAYLAND_DISPLAY`，也无 Xvfb / Weston：AC1 / AC2 / AC4 / AC6 / AC8 的实际观感与点击行为只能由用户在桌面环境手工验证（quality-guidelines 的 headless 限制）。
