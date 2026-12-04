# Issue composer 悬浮模式条与快捷键提示清理

## Goal

- 对话页与 issue 页的输入框下方不再显示「Enter 发送 · Shift+Enter 换行」快捷键提示（issue 页在
  `/note` / 仅记录模式下的状态提示保留）。
- issue 详情页 composer 下方那条「Agent Select + 仅记录 Checkbox + hint」工具栏，改为**悬浮在时间线
  底部、水平居中的模式条**（Multica `ComposerDock` + `InboxBar` 的形式）：不占布局高度，composer
  独占底部一行，「回到底部」按钮移到同一悬浮行的右端。

## Background

- 现状：
  - `desktop/src/renderer/src/features/conversations/ConversationView.tsx:382` 传
    `hint="Enter 发送 · Shift+Enter 换行"`（`ChatComposer` 的 `hint` prop 渲染为输入框下方的提示行）。
  - `desktop/src/renderer/src/features/issues/IssueDetail.tsx:397-438`：composer 区
    `shrink-0 border-t px-5 py-3` 内是 `ChatComposer` + 一条 `data-testid="issue-composer-toolbar"`
    的 flex 行：kit `Select width="auto" aria-label="Agent"`（`NO_AGENT` 哨兵 = 「继承 issue（<name>）」）、
    kit `Checkbox data-testid="issue-notify-only" aria-label="仅记录"`、`ml-auto` 的三态 hint
    （`/note` → `issue-note-hint`「将以 /note 发送：只记录不触发 run」；仅记录 → `issue-note-hint`
    「仅记录模式：发送后不触发 run」；默认 →「Enter 发送 · Shift+Enter 换行」）。
  - `IssueDetail.tsx:369-393`：时间线滚动容器（`data-testid="issue-timeline"`）的父容器 `relative`，
    「回到底部」按钮是其兄弟节点，`absolute bottom-3 left-1/2 -translate-x-1/2`，仅 `!stuck` 时渲染。
- Multica 调研（`/tmp/multica-research/composer-floating-bar.md`，源码 clone `/tmp/multica-research/`
  v0.14.0，已装包解包 `/tmp/multica-asar/` v0.13.0，两者一致）：
  - `packages/views/issues/components/composer-dock.tsx` `ComposerDock`：
    `pointer-events-none absolute inset-x-0 flex min-h-10 items-center justify-center`，不占布局；
    居中条限宽 `max-w-[calc(100%-6rem)]`，右缘「Jump to latest」圆钮 `absolute right-0 top-1/2 -mt-5`，
    二者同行共存。与 composer 顶边间距 12px。
  - `packages/views/inbox/components/inbox-bar.tsx` `InboxBar`：`pointer-events-auto flex min-w-0
    max-w-full items-center rounded-lg border bg-background px-2 py-1.5 shadow-lg`，不透明、无模糊；
    入场 `opacity 0→1, y 8→0`，150ms `cubic-bezier(0.23,1,0.32,1)`，`prefers-reduced-motion` 直出。
  - `packages/views/issues/components/comment-trigger-chips.tsx` chip：`h-6 rounded-md px-1.5 text-xs
    font-medium`，默认 muted，选中态换 brand 语气色（`border-brand/28 bg-brand/7`），点击向上弹菜单
    （`side="top"`）。Multica **没有**常驻的快捷键 hint（发送提示在按钮 tooltip）。
- kit 现状（`desktop/node_modules/@non/ui` 0.8.0）：无 DropdownMenu / Popover / Menu 组件；`Select`
  走 Radix Select `position="popper"`，未暴露 `side`（只能向下弹，触发器是表单样式）。项目内已有
  "plain popover list" 先例：`components/shell/WorkspaceSwitcher.tsx`（`window` `pointerdown` 外点关闭）。
- spec 依据：`.trellis/spec/frontend/component-guidelines.md` §Styling rules（只用 kit token、不用内联
  style、尊重 `.dark`）、§Issue detail（line 299-325 的工具栏描述，本任务后需更新）；
  `.trellis/spec/frontend/state-management.md:77`（「仅记录」→ `notify:false`）。

## Requirements

### R1 删除快捷键提示

- R1.1 `ConversationView.tsx` 不再传 `hint` prop（`ChatComposer` 的 `hint` 为空时不渲染提示行，
  组件本身不改）。
- R1.2 `IssueDetail.tsx` 默认态不再渲染「Enter 发送 · Shift+Enter 换行」；`/note` 前缀与「仅记录」
  两种状态提示（`data-testid="issue-note-hint"`）保留，文案不变，渲染位置随 R2 调整。

### R2 悬浮模式条（替代 composer 下方工具栏）

- R2.1 **dock 行**：时间线 `relative` 容器内、滚动容器的兄弟位置，新增一层
  `pointer-events-none absolute inset-x-0 bottom-3 z-20 flex min-h-10 items-center justify-center`
  的行；`data-testid="issue-composer-dock"`。内部内容各自 `pointer-events-auto`。
- R2.2 **居中模式条**：dock 内居中、限宽 `max-w-[calc(100%-7rem)]`（给右端「回到底部」让位），
  外观 `rounded-lg border border-border bg-surface px-2 py-1.5 shadow-lg`，`role="toolbar"`
  `aria-label="发送模式"`，`data-testid="issue-composer-toolbar"`（沿用旧 testid，语义从"工具栏"
  变为"悬浮工具栏"）。内容：
  - **Agent chip**（`data-testid="issue-agent-chip"`，`role="combobox"` `aria-label="Agent"`，
    `aria-expanded` 随菜单）：继承态显示「继承 issue · <name>」（name 缺省「调度器选择」）muted 样式；
    指定了 agent 后显示 `<agent 名>`，并切换为强调态（`border-accent/30 bg-accent-soft text-fg`，
    带 chevron）。点击打开向上弹出的菜单（R3）。
  - **仅记录 chip**：toggle button，见 R2.4。
  - **状态提示**：`noteMode || notifyOnly` 时在条内显示 `data-testid="issue-note-hint"`
    （`text-xs text-fg-muted`），文案沿用现状；默认态不渲染任何提示。
- R2.3 **回到底部移到 dock 右端**：`!stuck` 时渲染在 dock 内，`absolute right-3 top-1/2
  -translate-y-1/2`（不再 `left-1/2`），样式沿用现有圆角 pill（`rounded-full border border-border
  bg-surface px-3 py-1 text-xs shadow-md`）。dock 常驻，因此它仍只在 `!stuck` 时出现。
- R2.4 **仅记录用 toggle chip，不用 kit Checkbox**：`data-testid="issue-notify-only"`，
  `aria-pressed={notifyOnly}`，可访问名「仅记录」；未激活 muted（同 Agent chip 继承态），激活态
  `border-accent/30 bg-accent-soft text-fg`。`createComment` 仍收到 `notify: notifyOnly`。
  （kit `Checkbox` 是 24px 方框 + 勾，塞进 24px 高的 chip 行里视觉突兀，且 Multica 的 chip 语义是
  "状态即可见反馈"；用 `aria-pressed` 的 toggle button 表达。）
- R2.5 **时间线末尾预留**：滚动容器加 `pb-14`（56px ≈ dock 行高 40 + bottom 12 + 余量），使贴底时
  最后一条评论不被 dock 遮住；空态文案同样受此 padding。
- R2.6 composer 区去掉工具栏后只剩 `ChatComposer`（`shrink-0 border-t border-border px-5 py-3`），
  输入框下方不再有任何行。
- R2.7 **入场动画**：dock 内的模式条与「回到底部」按钮各自 `opacity 0→1` + `translateY(8px)→0`，
  150ms `cubic-bezier(0.23,1,0.32,1)`；`@media (prefers-reduced-motion: reduce)` 下无动画。
  用 Tailwind 工具类（自定义 keyframes / `motion-reduce:` 变体）实现，不引入动画库。

### R3 向上弹出的 Agent 菜单（新组件）

- R3.1 新增 `desktop/src/renderer/src/components/FloatingMenu.tsx`（通用、无业务）：
  受控 `open` / `onOpenChange`，`anchor: ReactNode`（触发器）、`children`（菜单内容）、`align:
  'start' | 'center' | 'end'`、`label`（`aria-label`）、`side: 'top'` 固定向上（唯一需要的方向，
  组件内写死 `bottom-full mb-2`）。菜单容器 `absolute bottom-full mb-2 z-50 rounded-lg border
  border-border bg-surface p-1 shadow-lg min-w-[var(--floating-menu-anchor-width)]`，
  `role="menu"`，菜单项由调用方以 `FloatingMenu.Item` 渲染——或提供更简单的契约，见 design。
  点击外部 / `Escape` 关闭；关闭时焦点回到触发器。
- R3.2 `FloatingMenu` 的菜单项契约（design 定稿）：`items: { value: string; label: ReactNode;
  description?: string; selected?: boolean }[]` + `onSelect(value)`；每项 `role="menuitemradio"`
  `aria-checked={selected}`，选中项左侧 `IconCheck`（`text-accent`），`description` 为项内第二行
  `text-xs text-fg-subtle`。渲染为 `role="menu"` 的 `<ul>`/`<div>`。
- R3.3 `IssueDetail` 用 `FloatingMenu` 包裹 Agent chip：items = `[{ value: NO_AGENT, label: '继承 issue
  （<name>）', description: '由 issue 的默认 agent / 调度器决定' }, ...agents.map(a => ({ value: a.id,
  label: a.name }))`]（agent 项不带 description——`Agent` DTO 只有 provider / model 等配置字段，没有适合做
  副标题的一句话），`selected = composerAgentId`，
  `onSelect = (v) => setComposerAgentId(agentIdFromSelect(v))`（`NO_AGENT` 哨兵语义不变）。
  `composerAgentId` 的初始值沿用现状（`issue.default_agent_id`，否则最近 run 的 agent，不静默继承
  上一个 issue——见 spec line 318-320）。

### R4 测试与 spec

- R4.1 更新 `IssueDetail.test.tsx`：AC4/AC5/AC6 改为悬浮条语义（结构、`aria-pressed`、hint 三态→
  两态 + 默认无提示），新增 dock 结构 / chip 强调态 / FloatingMenu 打开-选择-关闭 / 回到底部位置
  断言；`ConversationView.test.tsx` 若有 hint 断言则同步删除。
- R4.2 新增 `FloatingMenu.test.tsx`（打开渲染 `role="menu"`、`menuitemradio` + `aria-checked`、
  点击项回调并关闭、外点 / Escape 关闭并回焦、`side=top` 的定位类）。
- R4.3 更新 `.trellis/spec/frontend/component-guidelines.md` §Issue detail 的 composer 描述
  （工具栏 → 悬浮模式条 + FloatingMenu），§Styling rules 增加「悬浮层 / 动效」小节；对话页条目
  中关于 `hint` 的描述同步。

## Acceptance Criteria

- [x] AC1（R1）`ConversationView.test.tsx`：渲染后 `queryByText('Enter 发送 · Shift+Enter 换行')`
      为 null；`IssueDetail.test.tsx` 默认态同样为 null，`/note` 前缀与仅记录激活时
      `issue-note-hint` 仍出现且文案不变。
- [x] AC2（R2.1/R2.3）`issue-composer-dock` 是 `issue-timeline` 的兄弟节点、父容器 `relative`，
      className 含 `pointer-events-none absolute inset-x-0 bottom-3 justify-center`；「回到底部」
      渲染时是 dock 的子节点，className 含 `absolute right-3`，不含 `left-1/2`。
- [x] AC3（R2.2 结构）`issue-composer-toolbar` 是 dock 的子节点（限宽包装内），`role="toolbar"`，
      className 含 `rounded-lg border bg-surface shadow-lg`；限宽包装 className 含
      `max-w-[calc(100%-7rem)]`。
- [x] AC4（R2.2/R3.3）Agent chip：`getByRole('combobox', { name: 'Agent' })` 文本含「继承 issue」
      与默认 agent 名；点击后出现 `role="menu"`，含「继承 issue（Nino）」与每个 agent 名的
      `menuitemradio`；选中某个 agent 后菜单关闭、chip 文本为该 agent 名、className 含
      `bg-accent-soft`；再打开选回「继承 issue」→ chip 文本回到「继承 issue · Nino」。
- [x] AC5（R2.4）仅记录 chip：`getByRole('button', { name: '仅记录', pressed: true|false })`
      （即 `aria-pressed`），点击翻转；激活时 className 含 `bg-accent-soft`；现有
      「the 仅记录 toggle sets notify:false」测试（`createComment` 收到 `notify:false`）继续通过。
- [x] AC6（R2.2）hint 两态：`/note` → `issue-note-hint` 含「只记录不触发 run」；仅记录 → 含
      「仅记录模式」与「不触发 run」；默认态 `queryByTestId('issue-note-hint')` 为 null 且无
      「Enter 发送」文本。
- [x] AC7（R2.5/R2.6）`issue-timeline` className 含 `pb-14`；composer 区（ChatComposer 的父
      div）内除 `ChatComposer` 外无其它子节点，`hint` 文本不存在。
- [x] AC8（R2.7）模式条与「回到底部」按钮带入场动画类（自定义 `animate-*`）且带 `motion-reduce:`
      关闭变体；`index.css` 中新增的 keyframes 名以 `nontica-` 前缀。（keyframes 前缀 jsdom 无法断言——由 reviewer 在 `electron-vite build`
      产物 CSS 中人工核实：`@keyframes nontica-fade-up` / `.animate-nontica-fade-up` /
      `motion-reduce:animate-none` 均已生成。）
- [x] AC9（R4.2）`FloatingMenu.test.tsx` 全绿：见 R4.2 列举的用例。
- [x] AC11（check 阶段新增）菜单打开时打开 `useConfirm` 对话框 → Escape 关闭对话框（菜单的
      Escape 处理不阻断 Radix）；`FloatingMenu.test.tsx` 覆盖：Escape 走 document 冒泡、已被上层
      `preventDefault` 的 Escape 不处理、焦点离开关闭且不回焦、anchor 已有 ref 被合并。
- [x] AC10（回归）`pnpm -C desktop test`、`pnpm -C desktop exec tsc --noEmit` 全绿；AC7（旧）
      贴底跟随测试（`scrollTo` 调用 / 回到底部出现与消失）在新结构下继续通过。

## Out of Scope

- `ChatComposer`（`@non/ui`）组件改动；`hint` prop 保留（其它消费方或未来可用）。
- ConversationView 的 composer 布局（只删 hint）。
- 把「回到底部」抽成共享组件。
- 发送快捷键 tooltip（Multica 把提示放在按钮 tooltip；本任务只做删除）。
- Multica 的 sticky composer / 容器查询折叠 / 虚拟列表——nontica 的 composer 本就是正常流。
