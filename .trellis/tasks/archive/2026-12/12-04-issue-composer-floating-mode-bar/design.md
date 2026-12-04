# Design: Issue composer 悬浮模式条

## 1. 方案概览

issue 页左列（时间线 + composer）从「块级堆叠 + composer 下方工具栏」改为「时间线占满 + 悬浮
dock 行」：

```
改动前                                 改动后
┌──────────────────────┐               ┌──────────────────────┐
│ timeline             │               │ timeline (pb-14)     │
│                      │               │                      │
│   ┌ 回到底部 ┐ (abs) │               │                      │
└──────────────────────┘               │ [Agent·继承][仅记录] [↧]│ ← dock: absolute inset-x-0 bottom-3
├──────────────────────┤               │                        │    pointer-events-none，不占高度
│ composer             │               ├──────────────────────┤
│ ┌──────────────────┐ │               │ composer             │
│ │ textarea         │ │               │ ┌──────────────────┐ │
│ └──────────────────┘ │               │ └──────────────────┘ │
│ [Agent ▾][☐仅记录] hint│ ← 删除      └──────────────────────┘
└──────────────────────┘               └──────────────────────┘
```

## 2. 结构与定位

### 2.1 DOM 结构（`IssueDetail.tsx` 左列）

```
<div class="flex min-h-0 min-w-0 flex-1 flex-col border-r">   ← 左列（不变）
  <div class="relative flex min-h-0 flex-1 flex-col">          ← 时间线包装（不变，dock 的定位父级）
    <div data-testid="issue-timeline" class="min-h-0 flex-1 overflow-y-auto px-5 py-4 pb-14">…</div>
    <div data-testid="issue-composer-dock"
         class="pointer-events-none absolute inset-x-0 bottom-3 z-20 flex min-h-10 items-center justify-center">
      <div class="pointer-events-auto flex min-w-0 max-w-[calc(100%-7rem)] justify-center">   ← 限宽包装
        <div role="toolbar" aria-label="发送模式" data-testid="issue-composer-toolbar"
             class="animate-nontica-fade-up flex min-w-0 items-center gap-1 rounded-lg border border-border bg-surface px-2 py-1.5 shadow-lg motion-reduce:animate-none">
          [FloatingMenu → Agent chip] [仅记录 chip] [hint?]
        </div>
      </div>
      {!stuck && <button class="pointer-events-auto absolute right-3 top-1/2 -translate-y-1/2 …">回到底部</button>}
    </div>
  </div>
  <div class="shrink-0 border-t border-border px-5 py-3">   ← composer 区（只剩 ChatComposer）
    <ChatComposer …/>
  </div>
</div>
```

### 2.2 定位要点

- **dock 是时间线 `relative` 容器的子节点、scroller 的兄弟**，与原「回到底部」按钮同一层级，所以
  `absolute` 以该容器为包含块；scroller 是 `overflow-y-auto` 但不是定位元素，dock 不是它的后代，
  不会被裁切。
- dock 行 `pointer-events-none`：条与按钮以外的区域，鼠标事件穿透到下层 scroller（可滚轮、可选中文本）；
  条和按钮各自 `pointer-events-auto`。
- **z-index**：dock `z-20` 创建一个 stacking context；`FloatingMenu` 的菜单 `z-50` 是在 dock 的
  stacking context 内比较，对外整体表现为 z-20 —— 低于 kit 的 Radix 弹层（Dialog / Tooltip portal 到
  body，`z-50`），因此弹出的 Dialog 一定盖在菜单上。菜单向上弹时盖在时间线上（scroller 未定位，
  z 为 auto）。
- 菜单 `absolute bottom-full mb-2`，包含块是 `FloatingMenu` 根（`relative`），在 dock 之内，不被
  scroller 裁切；位置随 chip，不需要 Portal / fixed 定位（没有 scroll-with-container 问题：dock 固定，
  不随内容滚动）。

### 2.3 尺寸

- dock 行高 `min-h-10`（40px）+ `bottom-3`（12px）→ 覆盖 scroller 底部 `[底-52px, 底-12px]`。
- scroller `pb-14`（56px）> 52px，贴底时最后一条评论完整露出，且有 4px 余量。
- 限宽 `max-w-[calc(100%-7rem)]`：左右各留 3.5rem（56px）。右端「回到底部」= `right-3`（12px）+
  pill 宽约 72px ≈ 84px < 112px，不重叠；取 7rem 而非 Multica 的 6rem 是因为 nontica 的 pill 带
  文字比 Multica 的 40px 圆钮宽。
- chip 行高 24px（`h-6`）+ 容器 `py-1.5`（12px）= 36px，在 40px 的行内垂直居中。
- Agent 名过长：chip 内 label `max-w-48 truncate`，防止单个长名撑爆限宽条。

## 3. FloatingMenu 组件

`desktop/src/renderer/src/components/FloatingMenu.tsx`（通用、无业务；与 `WorkspaceSwitcher`
同属手写 popover 一族，不引入 Radix / 动画库）。

### 3.1 契约

```ts
export interface FloatingMenuItem {
  value: string
  label: ReactNode
  /** 项内第二行（text-xs text-fg-subtle）；省略则单行。 */
  description?: string
  /** 由调用方按自身 state 标记；组件不持有选择。 */
  selected?: boolean
}

export interface FloatingMenuProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** 触发器，原样渲染。组件不注入 onClick / aria-*：调用方把 role="combobox"、
   *  aria-expanded、aria-haspopup="menu"、aria-controls 写在触发器上（用 menuId）。 */
  anchor: ReactNode
  /** 菜单可访问名，同时 anchor 用它拼 aria-controls 的 id 前缀（useId）。 */
  label: string
  items: FloatingMenuItem[]
  onSelect: (value: string) => void
  /** 菜单与触发器左缘对齐（默认）| 居中 | 右缘对齐。 */
  align?: 'start' | 'center' | 'end'
}
```

组件额外暴露 `menuId`？—— **不暴露**。`aria-controls` 由组件通过 `cloneElement(anchor, { 'aria-controls': id })`
注入（仅当 anchor 是一个接受任意 props 的元素；IssueDetail 的 chip 是 `<button>`，满足）。同理
`cloneElement` 注入 `ref`，用于关闭后回焦。这样调用方只需写 `role` / `aria-expanded` /
`aria-haspopup`，不必关心 id。

> 注意：`cloneElement` 注入 `ref` 在 React 19 对函数组件无效，但 anchor 约定为 DOM 元素
> （`<button>`），文档注释写明。

### 3.2 渲染

```tsx
<div ref={rootRef} className="relative" data-floating-menu="">
  {anchor /* cloneElement: aria-controls=id, ref=anchorRef */}
  {open && (
    <div id={id} role="menu" aria-label={label}
         className={cn('absolute bottom-full z-50 mb-2 min-w-(--floating-menu-anchor-width) rounded-lg border border-border bg-surface p-1 shadow-lg',
                       align === 'start' && 'left-0', align === 'center' && 'left-1/2 -translate-x-1/2', align === 'end' && 'right-0')}>
      {items.map(item => (
        <button key={item.value} type="button" role="menuitemradio" aria-checked={item.selected}
                className="flex w-full cursor-pointer items-start gap-2 rounded-md px-2 py-1.5 text-left text-sm text-fg transition-colors hover:bg-surface-hover"
                onClick={() => { onSelect(item.value); onOpenChange(false) }}>
          <IconCheck size={14} className={cn('mt-0.5 shrink-0', item.selected ? 'text-accent' : 'invisible')} />
          <span className="min-w-0 flex-1 flex-col">
            <span className="block truncate">{item.label}</span>
            {item.description && <span className="block text-xs text-fg-subtle">{item.description}</span>}
          </span>
        </button>
      ))}
    </div>
  )}
</div>
```

- `min-w-(--floating-menu-anchor-width)`：Tailwind v4 语法（`min-w-(--var)` = `min-width: var(--var)`）。
  根 div 的 `ref` 回调里 `el.style.setProperty('--floating-menu-anchor-width', \`${anchorRef.current.getBoundingClientRect().width}px\`)`，
  在 `open` 变 true 的 effect 中执行 —— 这是 spec「真正动态值」允许的内联 style（与侧栏像素宽度
  同类）。jsdom 下 width 为 0 → `0px`，测试不依赖像素。

### 3.3 交互

- **外点关闭**：`window` `pointerdown`，`!rootRef.contains(target)` → `onOpenChange(false)`（同
  `WorkspaceSwitcher.tsx` 的 effect，依赖 `[open]`）。
- **焦点离开关闭**（check 阶段补）：`document` `focusin`，`!rootRef.contains(target)` →
  `onOpenChange(false)`，且 **不回焦**（`skipRefocusRef`）。覆盖 Tab 离开、以及菜单开着时另一个
  弹层（`useConfirm` Dialog）自动聚焦到自身——菜单不在 Radix 层栈里，这是它感知「上面有层」的方式。
- **Escape 关闭**（check 阶段修正，原设计为 `window` 捕获 + `stopPropagation`）：`document`
  `keydown` **冒泡**阶段，`e.key === 'Escape' && !e.defaultPrevented` → `preventDefault()` +
  `onOpenChange(false)`。原因：Radix `DismissableLayer`（kit Dialog / Select / Popover）在
  **document 捕获**阶段监听 Escape，且 `!event.defaultPrevented` 时才 dismiss 并自己
  `preventDefault()`（`react-dismissable-layer` `handleKeyDown`）。原设计让菜单开着时打开的
  confirm 对话框无法用 Escape 关闭（reviewer 探针实证）；改成捕获 + `preventDefault` 也不行——
  Radix 看到 `defaultPrevented` 就不 dismiss。只有「Radix 捕获在前、菜单冒泡在后」这个顺序能
  让上层赢、菜单让路。规则写进 spec：document/window 级 Escape 处理永远不用 `stopPropagation()`。
- **关闭回焦**：`open` 从 true → false 的 effect 中 `anchorRef.current?.focus()`，但
  focusin 触发的关闭除外。点击菜单项时先 `onSelect` 再 `onOpenChange(false)`，回焦由该 effect
  统一处理（不在 item onClick 里重复写）。
- **anchor 已带 ref**（check 阶段补）：`cloneElement` 注入的 ref 用回调合并——同时写组件的
  `anchorRef` 与调用方的 ref（函数 ref 原样透传，React 19 的 cleanup 返回值也透传）。
- **菜单项 focus 环**（check 阶段补）：`focus-visible:ring-2 focus-visible:ring-accent-soft`，
  与 kit `ACTION_BUTTON_CLASS` 一致，Tab 进菜单时可见焦点。
- **不做**：打开时自动聚焦首项、方向键 roving、typeahead。鼠标用户为主；键盘用户 Tab 到 chip →
  Enter 打开 → Tab 进菜单（menuitem 是原生 button，可 Tab）→ Enter 选择。写入 spec 作为已知限制。

### 3.4 可访问性角色选择

chip `role="combobox"` + 弹层 `role="menu"` / 项 `role="menuitemradio"`：
严格说 WAI-ARIA 的 combobox 应展开 listbox（项为 option），menu button 模式触发器应为
`role="button" aria-haspopup="menu"`。这里选 `combobox` 的理由：① PRD/现有测试（AC4）与旧 kit
`Select` 一致用 `getByRole('combobox', { name: 'Agent' })`，语义连续；② `aria-expanded` 在 combobox
上是标准属性；③ 项用 `menuitemradio` + `aria-checked` 表达单选。这是 Practical ARIA，不是教科书
模式；spec 中注明「若将来 kit 提供 DropdownMenu，替换之」。

## 4. 动效（`index.css`）

Tailwind v4 在 `@theme` 中定义 keyframes + `--animate-*`，即生成 `animate-nontica-fade-up` 工具类：

```css
@theme {
  --animate-nontica-fade-up: nontica-fade-up 150ms cubic-bezier(0.23, 1, 0.32, 1) both;

  @keyframes nontica-fade-up {
    from { opacity: 0; transform: translateY(8px); }
    to   { opacity: 1; transform: translateY(0); }
  }
}
```

- 加在两个元素上：模式条（toolbar）与「回到底部」按钮。按钮是条件渲染（`!stuck`），每次出现
  播放一次；模式条 mount 时播放一次。
- `motion-reduce:animate-none`：Tailwind 内置变体，`prefers-reduced-motion: reduce` 下关闭。
- **注意 transform 冲突**：「回到底部」按钮用 `-translate-y-1/2` 居中，keyframes 的 `transform`
  会覆盖它 → 动画期间按钮会跳到 `top: 50%` 而非居中。解决：按钮外包一层定位 wrapper
  （`absolute right-3 top-1/2 -translate-y-1/2`），动画类放在内层 `<button>` 上。
  模式条同理：限宽包装负责布局，动画类放 toolbar 本身（toolbar 没有 transform 类，无冲突）。
- keyframes 名 `nontica-` 前缀（AC8），避免与 kit 将来的 keyframes 撞名。

## 5. 状态与数据流（不变的部分）

- `composerAgentId` / `notifyOnly` / `composerText` 仍是 `IssueDetail` 局部 state；`NO_AGENT`
  哨兵与 `agentIdFromSelect` 复用；`nextAgentId` 计算与 `createComment` 参数不变。
- `defaultAgentName` 逻辑不变；chip 继承态文案「继承 issue · <name>」（name 缺省「调度器选择」）。
- hint 两态：`noteMode || notifyOnly` 时渲染 `issue-note-hint`，文案不变；默认态不渲染。
- `/note` 前缀 + 仅记录同时成立时，hint 显示 `/note` 文案（现状优先级不变）。

## 6. 权衡与备选

| 决策 | 选择 | 备选 | 理由 |
|---|---|---|---|
| 菜单实现 | 手写 `FloatingMenu` | Radix DropdownMenu（kit 传递依赖已存在） | 不新增直接依赖；kit 没有 menu，项目已有手写先例；需求只有「向上弹 + 单选」 |
| 菜单定位 | `absolute` 在 dock 内 | Portal + fixed（Radix 做法） | dock 固定不随内容滚动，无裁切问题；简单；不引入 Floating UI |
| 仅记录 | `aria-pressed` toggle button | kit Checkbox / 互斥 segmented | 用户确认两 chip 独立；Checkbox 24px 方框塞进 24px chip 行视觉突兀 |
| 触发器角色 | `role="combobox"` | `role="button" aria-haspopup="menu"` | 与现有测试 / kit Select 语义连续 |
| 动画 | Tailwind `@theme` keyframes | motion 库 / kit 弹层动画类 | PRD 要求不引库；kit 无导出动画类 |
| dock z | `z-20` | `z-50` | 低于 Radix 弹层，Dialog 盖菜单；高于时间线内容 |
| hint 位置 | 条内第三段 | 条外 / toast | PRD 要求保留且随 R2 调整；条内最贴近 |

## 7. 兼容与回滚

- 纯前端改动，无协议 / 服务端变化。`ChatComposer` 的 `hint` prop 不动。
- testid `issue-composer-toolbar` 沿用（语义变为悬浮条），`issue-notify-only` / `issue-note-hint`
  沿用；`issue-agent-chip` / `issue-composer-dock` 新增。
- 回滚：revert 本任务 commit 即可，无数据迁移。

## 8. 风险

- **Electron 窗口拖拽区**：dock 在 `MainCanvas` 内，不在 drag region，无需 `app-no-drag`。
- **窄屏**：`IssuesPage` 在 md 以下隐藏 Runs 侧栏；左列宽度 = 画布宽。限宽条 `max-w-[calc(100%-7rem)]`
  在极窄（< 300px）时 chip 可能被压——`min-w-0` + label `truncate` 兜底，不换行。
- **时间线内容被 dock 遮挡**：`pb-14` 解决贴底；用户滚到中间时 dock 盖住下方 52px 内容是预期
  （Multica 同样如此，`pointer-events-none` 让滚轮穿透）。
