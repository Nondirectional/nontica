# 设置模块：主题色切换功能

## Goal

让用户能在「设置 → 通用 → 外观」里从一个固定预设色板中挑选应用的主题色（accent），替换目前固定不变的紫色；选择即时生效、重启后保留，且明暗两种模式下都保证可读。

## 调研结论（已确认事实）

### 紫色只有三个令牌，全部定义在 kit
- `desktop/node_modules/@non/ui/src/tokens.css`（kit 0.8.0，pin `c0c6c13`）：`:root` 里 `--accent: #863bff` / `--accent-fg: #ffffff` / `--accent-soft: rgba(134, 59, 255, 0.1)`；`.dark` 里 `--accent: #a06fff` / `--accent-fg: #1a1030` / `--accent-soft: rgba(160, 111, 255, 0.16)`。
- `tokens.css:22-25` 明文规定「组件只允许消费语义令牌，颜色字面量只允许出现在本文件」。
- 渲染器 `src/`、main 进程、kit 组件目录里**没有任何紫色字面量**（全仓 grep `863bff|a06fff|134,59,255|160,111,255|violet|purple` 零命中）。所有 accent 用法都走令牌，**没有需要逐个改的硬编码**。

### accent 的消费形态
- kit 组件：`bg-accent` / `border-accent` / `text-accent` / `text-accent-fg` / `bg-accent-soft` / `ring-accent-soft` / `ring-accent` / `bg-accent-fg`。
- kit `markdown.css:100,101,120,146,157`：链接色、`accent-color`、task-list 勾选直接 `var(--accent)` / `var(--accent-soft)`。
- 渲染器 14 个文件用 accent 类，含 5 处透明度变体：`Markdown.tsx:190` `decoration-accent/40`、`ProjectForm.tsx:286` 与 `NewIssueDialog.tsx:221` `bg-accent/10`、`IssueDetail.tsx:97` `border-accent/30`、`IssueDetail.tsx:549` `bg-accent-soft/40`。
- 构建产物 `out/renderer/assets/index.css` 已确认：所有工具类都编译成 `var(--accent*)`，透明度变体编译成 `color-mix(in oklab, var(--accent) N%, transparent)`（`:1385-1449`、`:1844-1854`、`:2015-2021`）。`@theme inline` 让变量引用透传 → **只要在 `<html>` 上覆盖这三个变量，所有类（含透明度变体）自动跟随，无需改任何组件**。
- `:root` / `.dark` 的变量声明在产物里是顶层规则（`:2293` 起），不在任何 `@layer` 内。

### kit 没有换 accent 的能力，也没有色块/取色组件
- `@non/ui/src/theme/` 只有 `useTheme.ts`（light/dark/system + `<html>.dark`）和 `applyStoredTheme.ts`（防白闪）。`index.ts` 没有导出任何 accent 相关 API。
- kit 组件目录里没有 Swatch / Palette / ColorPicker；`Dot` 是 8px 固定危险色圆点，不能复用做色块。
- kit `RadioGroupItem` 是 16px 圆圈（选中态边框和圆点取 `accent`），`RadioGroup` 默认 `flex-col`，布局由消费方用 `className` 覆盖（`GeneralPanel` 现有写法就是 `flex-row gap-6`）。

### 设置页扩展点
- `features/settings/GeneralPanel.tsx`：「通用」模块的详情，目前只有「外观」一节下一个「主题」`RadioGroup`（浅色 / 深色 / 跟随系统），绑 `useTheme()`，选即生效，无保存按钮，不碰 `window.nontica`。
- 现有测试：`GeneralPanel.test.tsx`（5 例，含 `radiogroup` 名「主题」的查询）、`GeneralPanel.stored-theme.test.tsx`（3 例，`vi.resetModules` + 动态 import 验证回显——因为 kit 主题 store 是模块级缓存，这个套路要沿用）。

### CSS 之外没有紫色
- `src/main/window-options.ts:26-30` `overlayColors(theme)` 只取 `--bg` / `--fg-muted`，与 accent 无关。
- shiki 代码高亮固定 `github-light` / `github-dark`（`Markdown.tsx:57`），不读 accent 令牌。
- 结论：主题色切换**不涉及 main 进程、IPC、shared types、后端**，纯渲染器改动，不需要 design.md。

## Requirements

- **R1 预设色板**：提供 6 个固定主题色，key / 中文名 / 明暗两套 `accent` / `accent-fg` / `accent-soft`。默认「紫」且取值与 kit `tokens.css` 现值**完全一致**（不选或不支持时视觉与今天零差异）。预设表是渲染器里的一个只读常量模块，颜色字面量只允许出现在该模块（它是 nontica 侧对 kit「字面量只在 tokens.css」规则的唯一受控例外，理由见 Decisions D1）。
- **R2 生效机制**：选中后立即在 `<html>` 上设置 `data-accent="<key>"`，由 `index.css` 新增的 `[data-accent='…']` 规则覆盖 `--accent` / `--accent-fg` / `--accent-soft`，并与 `.dark` 组合出暗色取值。选择项同时写入 `localStorage['accent']`。
- **R3 防首屏闪色**：`index.html` 的防白闪内联脚本扩展为同时读 `localStorage['accent']` 并挂 `data-accent`，保证首帧就是对的颜色（与现有 `.dark` 脚本同一段、同 style）。
- **R4 回显与容错**：`localStorage['accent']` 缺失或非法 → 按默认「紫」处理，不写回、不报错；「紫」本身也作为正常选项可选、可存。
- **R5 运行时 store**：新增一个与 kit `useTheme` 同构的模块级 store + `useAccentColor()` hook（`useSyncExternalStore`），`setAccent` 写 storage + 挂属性 + 通知订阅者；不放进 `RealtimeStore`（它是设备级 UI 偏好，和 `theme` 一样与 workspace / WS 无关）。
- **R6 UI**：`GeneralPanel` 「外观」节下，「主题」单选组之后新增「主题色」单选组（`aria-label="主题色"`）：每项 = 一个色块（显示该色在**当前明暗模式**下的 accent 值，用 `var(--accent)` 的候选值经内联 CSS 变量给出——这是 R1 之外唯一允许的动态内联样式，与「侧栏宽度」同类）+ 中文名；横排，与「主题」行对齐。选即生效，无保存按钮，不碰 `window.nontica`。
- **R7 色块可访问性**：色块本身 `aria-hidden`，可访问名由 `<label htmlFor>` 的中文名承载（沿用现有 `RadioGroupItem id="general-theme-<value>"` 的写法，id 前缀 `general-accent-`）。状态不得只靠颜色区分。
- **R8 独立维度**：主题色与明暗模式完全正交，互不影响；`useTheme` 的 key、`.dark` 类、`nontica:setTheme` IPC 均不改动。

## Acceptance Criteria

- [ ] **AC1** 默认外观不变：全新环境（无 `localStorage['accent']`）打开应用，`<html>` 无 `data-accent`（或为 `purple`），「主题色」组选中「紫」，计算样式 `--accent` 为 `#863bff`（亮）/ `#a06fff`（暗）。
- [ ] **AC2** 选即生效：点击「蓝」，`<html data-accent="blue">`，`localStorage['accent'] === 'blue'`，`getComputedStyle(html).getPropertyValue('--accent')` 变为蓝色板对应值；页面内任何 `bg-accent` 元素的背景色随之改变（含透明度变体 `bg-accent/10`，因它们是 `color-mix(var(--accent))`）。
- [ ] **AC3** 明暗正交：选「蓝」后切换 浅色 / 深色 / 跟随系统，`data-accent` 保持 `blue`，`--accent` 在蓝色板的亮 / 暗两值之间切换；反向切换主题色不影响 `.dark` 类与 `localStorage['theme']`。
- [ ] **AC4** 重启回显：预置 `localStorage['accent'] = 'green'` 后首次加载，`<html data-accent="green">` 且「绿」选中（用 `vi.resetModules` + 动态 import 的既有套路测，与 `GeneralPanel.stored-theme.test.tsx` 同形）。
- [ ] **AC5** 非法值容错：预置 `localStorage['accent'] = 'neon'` → 无 `data-accent`（或回退 `purple`）、「紫」选中、不抛错、不写回 storage。
- [ ] **AC6** 防闪脚本：`index.html` 内联脚本在 `localStorage['accent'] = 'orange'` 时于 bundle 之前挂上 `data-accent="orange"`（测试以字符串断言脚本内容含该逻辑，与现有防白闪脚本同等对待）。
- [ ] **AC7** 可访问性：「主题色」是一个 `radiogroup`，6 个 `radio` 的可访问名分别为 紫 / 蓝 / 青 / 绿 / 橙 / 红；色块元素带 `aria-hidden="true"`；`id` 为 `general-accent-<key>`。
- [ ] **AC8** 无保存语义：面板没有「保存」按钮；点击主题色前后 `window.nontica.*` 的任何 mock 均未被调用。
- [ ] **AC9** 「主题」单选组行为不回归：`GeneralPanel.test.tsx` 原 5 例与 `GeneralPanel.stored-theme.test.tsx` 原 3 例全部保持通过（可按需调整选择器，但断言不删）。
- [ ] **AC10** 质量闸门：`pnpm -C desktop exec tsc --noEmit` 0 错误、`pnpm -C desktop test` 全绿（新增 1 个 `Errors` 行视为回归）、`pnpm -C desktop build` 产出 `.cjs`。

## Plan

1. 新增 `features/settings/accent-palettes.ts`：预设表（`ACCENT_PALETTES`、`AccentColor` 类型、`DEFAULT_ACCENT`、`isAccentColor` / `parseAccentColor`）+ 单测（6 项、key 唯一、默认值、非法值回退）。
2. 新增 `features/settings/useAccentColor.ts`：模块级 store + `useAccentColor()` / `setAccentColor()` + 单测（回显 / 非法值 / 通知订阅者 / 不写回 / 隐私模式抛异常，全部走 `resetModules` 套路）。防闪逻辑只在 `index.html` 内联脚本（无法 import，故本模块**不**导出零调用方的 `applyStoredAccentColor`——评审删除了初版的那一个，见 D8）。
3. `index.css`：新增 `[data-accent='…']` 六组规则（各含 `.dark` 组合），注释说明为何这里是 kit 规则的受控例外。
4. `index.html`：防白闪脚本追加 `data-accent` 分支。
5. `GeneralPanel.tsx`：新增「主题色」`RadioGroup` + 色块 label；更新 `GeneralPanel.test.tsx`（AC1 / AC2 / AC3 / AC7 / AC8）、新增 `GeneralPanel.accent.test.tsx`（AC4 / AC5，`resetModules` 套路）。
6. `.nonllis/spec/frontend/component-guidelines.md` §Settings page → GeneralPanel 补一段「主题色」约定（数据流、色块内联变量的例外、防闪脚本双读）；`index.css` 的注释同步。

## Decisions

- **D1 色板放渲染器而非改 kit**：kit `tokens.css` 规定颜色字面量只出现在该文件，但 kit 是通用库、不含「nontica 选哪 6 个色」这种产品决策；改 kit 需要发版 + bump commit，且 kit 目前没有 accent 维度。本任务把全部字面量收敛到 `accent-palettes.ts` 一个文件 + `index.css` 的 `[data-accent]` 规则块，作为 kit 规则的**受控例外**并写进 spec。若将来 kit 提供 accent 维度，迁移点只有这两个文件。
- **D2 覆盖变量而非替换类名**：所有 accent 工具类已编译为 `var(--accent*)`，覆盖变量是零组件改动的方案；给每个组件加 `data-accent` 变体会引入成百上千处改动且 kit 组件无法从外部加类。
- **D3 `data-accent` 属性而非 CSS 文件 / class**：与 `.dark` 类同构（都挂在 `<html>`），但用属性选择器避免与 kit / Tailwind 的类名空间冲突；`.dark` 本身不动（R8）。
- **D4 与 `useTheme` 同构的独立 store，不进 `RealtimeStore`**：设备级 UI 偏好，无第二读者、无 WS 语义，与 `theme` / 侧栏宽度同类；放进 realtime store 会引入无意义的 revision key。
- **D5 预设而非自定义**（用户已拍板）：暗色 accent 不是亮色的简单调亮（紫 `#863bff`→`#a06fff`、前景 `#fff`→`#1a1030` 都是人工调过的），预设能保证每个色板在明暗两模式下对比度达标；自定义需另做派生算法与对比度校验，且 kit 无取色器。
- **D6 色块颜色用内联 CSS 变量**：色块要显示"该色板在当前明暗模式下的 accent"，而此刻页面上只生效着一个 accent；6 个候选值无法都用令牌表达，故色块元素用 `style={{ '--swatch-light': …, '--swatch-dark': … }}` + CSS `.dark &` 切换，这是「真正动态值」的既定例外（规格 §Styling rules），禁止 `style={{ background }}` 直接写颜色。
- **D7 「紫」可存可选**：不把「默认」做成特殊态——`purple` 是普通选项，存了就存；只有缺失 / 非法才回退且不写回，避免打开设置页就产生 storage 写入。
- **D8 不导出防闪函数**：初版照 kit `applyStoredTheme` 的形状导出了 `applyStoredAccentColor`，但 kit 那个之所以有意义，是消费方的 `index.html` 能从 `@non/ui/theme/preload` 子路径真正 import 它；本仓的内联脚本无法 import，防闪逻辑只能是一份手拷，一个零调用方的导出只会误导人以为它是单一真源。评审删除了它；`getStore()` 首次创建时的 `applyToDocument(readSetting())` 是 bundle 内的等价兜底，`accent-palettes.test.ts` 把内联脚本的 key 列表锁到色板表上。
- **D9 对比度是硬指标不是口号**：PRD D5 承诺「明暗两模式都达标」，初版 teal（4.21）/ orange（3.73）白字压在 accent 上不到 WCAG AA 4.5——kit `Button` / `Tabs` 选中态用的是 `text-sm`/`text-xs` 普通字重，不适用大字 3:1 例外。评审发现后把两个亮色 accent 调深一档（保持色相），并把四个方向的对比度算进测试，以后改色板不达标会直接红。

## 预设色板（建议值，审阅时可改）

| key | 名称 | 亮色 accent | 亮 accent-fg | 暗 accent | 暗 accent-fg | 说明 |
|---|---|---|---|---|---|---|
| `purple` | 紫 | `#863bff` | `#ffffff` | `#a06fff` | `#1a1030` | **与 kit 现值完全一致** |
| `blue` | 蓝 | `#1e6fe0` | `#ffffff` | `#6aa6ff` | `#0b1f3f` | |
| `teal` | 青 | `#0d817b` | `#ffffff` | `#3fc4bc` | `#062a28` | 初版 `#0e8a84` 对比度 4.21 未达 AA，评审后调深（D9） |
| `green` | 绿 | `#15803d` | `#ffffff` | `#4cc38a` | `#06281a` | 暗值取 kit `--success` 暗色 |
| `orange` | 橙 | `#bf5207` | `#ffffff` | `#f0973a` | `#3a1d05` | 初版 `#d9600a` 对比度 3.73 未达 AA，评审后调深（D9） |
| `red` | 红 | `#d42b2b` | `#ffffff` | `#f07070` | `#3b0a0a` | |

`accent-soft` 一律取对应 accent 的 10%（亮）/ 16%（暗）透明度，与 kit 紫色板的现值比例一致。全部色板在明暗两模式下的对比度由 `accent-palettes.test.ts`「every palette meets WCAG AA 4.5:1」守住（accent-fg 压在 accent 上、accent 作文字压在 surface 上，四个方向都 ≥ 4.5）。

## 范围外

- 自定义 / 取色器（D5）。
- 改 kit（新增 accent 维度、色块组件）。
- 标题栏 overlay / shiki 高亮 / 任何 main 进程或后端改动。
- CLI、Web 端的主题色。
