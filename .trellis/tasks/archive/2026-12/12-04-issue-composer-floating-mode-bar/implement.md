# Implement: Issue composer 悬浮模式条

执行顺序按「风险从低到高、每步可验证」排列。步骤 1-2 是独立小改动，步骤 3-5 是主体，步骤 6-7
收尾。每步末尾给出验证命令；全部通过后再进入 review gate。

## 0. 前置

- [ ] 读 `.trellis/spec/frontend/component-guidelines.md` §Styling rules、§Message stream、§Issue detail；
  `.trellis/spec/frontend/state-management.md` §Issue comment timeline。
- [ ] 确认基线绿：`pnpm -C desktop test`、`pnpm -C desktop exec tsc --noEmit`。

## 1. 删除快捷键提示（R1，PRD AC1）

- [ ] `desktop/src/renderer/src/features/conversations/ConversationView.tsx`：删除 `hint="Enter 发送 · Shift+Enter 换行"` prop。
- [ ] `ConversationView.test.tsx`：删除对「Enter 发送 · Shift+Enter 换行」的断言（若有）。
- [ ] `IssueDetail.tsx` 的默认态 hint 文案在本步骤**先不删**（步骤 4 整体重建时一并处理）。

验证：`pnpm -C desktop test -- ConversationView` 绿。

## 2. 新增 FloatingMenu（R3.1/R3.2，PRD AC9）

- [ ] `desktop/src/renderer/src/components/FloatingMenu.tsx`：按 design §3 实现（契约、渲染、交互）。
  - `useId` 生成 menu id；`cloneElement(anchor, { 'aria-controls': id, ref: anchorRef })`。
  - 根 `div.relative`；菜单 `absolute bottom-full z-50 mb-2`，`align` 三态；`min-w-(--floating-menu-anchor-width)`。
  - 项 `role="menuitemradio" aria-checked`，`IconCheck size={14}`（选中 `text-accent`，否则 `invisible`），`description` 第二行。
  - 外点 `pointerdown` 关闭、`Escape`（捕获）关闭、关闭后 `anchorRef.current?.focus()`。
- [ ] `desktop/src/renderer/src/components/FloatingMenu.test.tsx`，用例：
  1. `open=false` 不渲染 `role="menu"`；`open=true` 渲染，`aria-label` = label。
  2. 每项 `role="menuitemradio"`，`aria-checked` 与 `selected` 一致；`description` 渲染为第二行。
  3. 点击项 → `onSelect(value)` 被调用、`onOpenChange(false)` 被调用。
  4. `open=true` 时 `pointerdown` 在菜单外（`document.body`）→ `onOpenChange(false)`；在内部 → 不调用。
  5. `open=true` 时按 `Escape` → `onOpenChange(false)`。
  6. `open` true→false 后焦点回到触发器（`expect(button).toHaveFocus()`）。
  7. 菜单 className 含 `bottom-full`；`align='center'` 含 `left-1/2`，`align='end'` 含 `right-0`，默认 `left-0`。
  8. 触发器获得 `aria-controls` = 菜单 id。

验证：`pnpm -C desktop test -- FloatingMenu` 绿、`tsc --noEmit` 绿。

## 3. 动效 keyframes（R2.7，PRD AC8）

- [ ] `desktop/src/renderer/src/index.css`：在文件末尾（`@layer utilities` 之后）追加 `@theme { --animate-nontica-fade-up: …; @keyframes nontica-fade-up {…} }`（design §4）。
- [ ] 确认 Tailwind 能生成类：临时在任意组件加 `animate-nontica-fade-up` 并跑一次 build（`pnpm -C desktop build` 或 dev 的 renderer 构建），grep 产物 CSS 中是否含 `nontica-fade-up`；验证后移除临时引用。

验证：产物 CSS 含 `@keyframes nontica-fade-up`。

## 4. IssueDetail 重构（R2 + R3.3，PRD AC2-AC7、AC10）

文件：`desktop/src/renderer/src/features/issues/IssueDetail.tsx`

- [ ] 4.1 imports：去掉 `Checkbox`、`Select`、`SelectItem`；加 `IconChevronDown`、`FloatingMenu`（`components/FloatingMenu`）。保留 `NO_AGENT`、`agentIdFromSelect`。
- [ ] 4.2 state：新增 `const [agentMenuOpen, setAgentMenuOpen] = useState(false)`。
- [ ] 4.3 `useEffect`（issue.id 变化重置）里加 `setAgentMenuOpen(false)`。
- [ ] 4.4 计算 `const composerAgentName = composerAgentId ? agentsById.get(composerAgentId) ?? composerAgentId : null`。
- [ ] 4.5 时间线 scroller className 加 `pb-14`。
- [ ] 4.6 把「回到底部」按钮包进 dock（结构见 design §2.1）：
  - dock：`pointer-events-none absolute inset-x-0 bottom-3 z-20 flex min-h-10 items-center justify-center`，`data-testid="issue-composer-dock"`。
  - 限宽包装：`pointer-events-auto flex min-w-0 max-w-[calc(100%-7rem)] justify-center`。
  - toolbar：`role="toolbar" aria-label="发送模式" data-testid="issue-composer-toolbar"`，className
    `animate-nontica-fade-up flex min-w-0 items-center gap-1 rounded-lg border border-border bg-surface px-2 py-1.5 shadow-lg motion-reduce:animate-none`。
  - 「回到底部」：外层 `absolute right-3 top-1/2 -translate-y-1/2`（无动画），内层 `<button>` 带 `pointer-events-auto animate-nontica-fade-up motion-reduce:animate-none` + 原 pill 样式；`data-testid="issue-jump-to-bottom"` 新增（可选）。
- [ ] 4.7 Agent chip（FloatingMenu 的 anchor）：
  ```tsx
  <FloatingMenu
    open={agentMenuOpen}
    onOpenChange={setAgentMenuOpen}
    label="选择 Agent"
    align="start"
    anchor={
      <button type="button" role="combobox" aria-label="Agent" aria-haspopup="menu"
              aria-expanded={agentMenuOpen}
              data-testid="issue-agent-chip"
              className={cn(chipBase, composerAgentName ? chipActive : chipMuted)}
              onClick={() => setAgentMenuOpen((v) => !v)}>
        {composerAgentName
          ? <span className="truncate">{composerAgentName}</span>
          : <>继承 issue <span className="text-fg-subtle">·</span> {defaultAgentName ?? '调度器选择'}</>}
        <IconChevronDown size={12} className="shrink-0 text-fg-muted" />
      </button>
    }
    items={[
      { value: NO_AGENT, label: `继承 issue（${defaultAgentName ?? '调度器选择'}）`, description: '由 issue 的默认 agent / 调度器决定', selected: composerAgentId === '' },
      ...agents.map((a) => ({ value: a.id, label: a.name, selected: a.id === composerAgentId })),
    ]}
    onSelect={(v) => setComposerAgentId(agentIdFromSelect(v))}
  />
  ```
  chip 样式常量（文件内定义，用 kit token）：
  - `chipBase = 'inline-flex h-6 min-w-0 max-w-64 cursor-pointer items-center gap-1 rounded-md border px-2 text-xs font-medium transition-colors'`
  - `chipMuted = 'border-transparent text-fg-muted hover:bg-surface-hover hover:text-fg aria-expanded:bg-surface-hover'`
  - `chipActive = 'border-accent/30 bg-accent-soft text-fg hover:bg-accent-soft'`
- [ ] 4.8 仅记录 chip：
  ```tsx
  <button type="button" aria-pressed={notifyOnly} data-testid="issue-notify-only"
          onClick={() => setNotifyOnly((v) => !v)}
          className={cn(chipBase, notifyOnly ? chipActive : chipMuted)}>仅记录</button>
  ```
- [ ] 4.9 hint：`{noteMode || notifyOnly ? <span data-testid="issue-note-hint" className="px-1 text-xs text-fg-muted">{noteMode ? '将以 /note 发送：只记录不触发 run' : '仅记录模式：发送后不触发 run'}</span> : null}`。
  注意：**不要**让 hint 撑爆条 —— hint 是 `shrink` 的（`min-w-0 truncate`），chip 不 shrink。
- [ ] 4.10 composer 区：删除整个旧 `issue-composer-toolbar` div，只留 `<ChatComposer …/>`。
- [ ] 4.11 更新文件头注释（line 1-17）描述新布局。

验证：`pnpm -C desktop exec tsc --noEmit` 绿。

## 5. 更新 IssueDetail 测试（R4.1，PRD AC2-AC7、AC10）

文件：`desktop/src/renderer/src/features/issues/IssueDetail.test.tsx`

- [ ] 5.1 删除/改写旧 AC4「toolbar 内有 combobox + checkbox + ml-auto span」测试 → 新 AC2/AC3 结构断言：
  - dock 是 `issue-timeline` 的兄弟、父 `relative`、className 含 `pointer-events-none absolute inset-x-0 bottom-3 justify-center`。
  - toolbar `role="toolbar"`，在 dock 内，className 含 `rounded-lg border bg-surface shadow-lg`；其父含 `max-w-[calc(100%-7rem)]`。
- [ ] 5.2 新 AC4：Agent chip `getByRole('combobox', { name: 'Agent' })` 文本含「继承 issue」+ 默认 agent 名；点击 → `getByRole('menu', { name: '选择 Agent' })` 出现，含「继承 issue（Nino）」`menuitemradio` 与每个 agent；点选某 agent → 菜单消失、chip 文本 = agent 名、className 含 `bg-accent-soft`；再打开选回继承 → chip 回到「继承 issue · Nino」。
- [ ] 5.3 改 AC5：`getByRole('button', { name: '仅记录', pressed: false })` → 点击 → `pressed: true`，className 含 `bg-accent-soft`；现有 `createComment` 收到 `notify:false` 的测试保留。
- [ ] 5.4 改 AC6：默认态 `queryByTestId('issue-note-hint')` null 且无「Enter 发送」；`/note ` → 含「只记录不触发 run」；仅记录 → 含「仅记录模式」与「不触发 run」。
- [ ] 5.5 新 AC7：`issue-timeline` className 含 `pb-14`；composer 区（`getByTestId('issue-composer-dock').parentElement` 的下一个兄弟 = composer div）内只有 ChatComposer（无 toolbar、无 hint 文本）。
- [ ] 5.6 AC8：toolbar 与「回到底部」button 带 `animate-nontica-fade-up` 且 `motion-reduce:animate-none`。
- [ ] 5.7 旧 AC7 贴底跟随测试：确认仍绿（「回到底部」查询方式 role button name 不变）。
- [ ] 5.8 AC1（issue 页）：默认态 `queryByText('Enter 发送 · Shift+Enter 换行')` null。

验证：`pnpm -C desktop test -- IssueDetail` 绿。

## 6. 全量回归

- [x] `pnpm -C desktop test` 全绿（654 passed → check 修复后 660 passed / 7 skipped）。
- [x] `pnpm -C desktop exec tsc --noEmit` 绿（0 errors）。
- [x] `pnpm -C desktop lint`：package.json 无 lint script（只有 typecheck）。
- [x] Build 产物核实（代替手动冒烟，reviewer 执行）：`electron-vite build` 后 `out/renderer/assets/index.css` 含 `@keyframes nontica-fade-up`、`.animate-nontica-fade-up`、`motion-reduce:animate-none`、`aria-expanded:bg-surface-hover`、`min-w-(--floating-menu-anchor-width)`、`max-w-[calc(100%-7rem)]`、`border-accent/30`。
- [ ] 手动冒烟（dev 启动，**留给用户**）：issue 页时间线贴底时最后一条评论不被 dock 遮挡；向上滚动出现「回到底部」在 dock 右端；Agent 菜单向上弹、选后 chip 变强调态；外点 / Escape 关闭；对话页无快捷键提示。

## 7. Spec 更新（R4.3）

- [x] `.trellis/spec/frontend/component-guidelines.md` §Issue detail：工具栏 → 悬浮 dock + 模式条 + FloatingMenu（dock 骨架、chip 样式常量、hint 两态、「Enter 发送」提示已删）。
- [x] `.trellis/spec/frontend/component-guidelines.md` 新增 §`FloatingMenu` 条目（紧随 `WorkspaceSwitcher`）：契约、ref 合并、dismiss 优先级（focusin 不回焦 > Escape document 冒泡 > 外点）、**为什么不是捕获 + `stopPropagation`**（Radix DismissableLayer 的 `handleKeyDown` 行为，reviewer 探针实证）、已知限制。
- [x] `.trellis/spec/frontend/index.md` Pre-Development Checklist 加一条：菜单/弹层/document 级 keydown → 读 §FloatingMenu。
- [x] `.trellis/spec/frontend/state-management.md:77`：「仅记录」kit `Checkbox` → 悬浮模式条上的 toggle chip（`aria-pressed`）。
- [x] 动效：`@theme` keyframes `nontica-` 前缀与 `motion-reduce:` 写在 §Issue detail 条目内（单独的「悬浮层 / 动效」小节未加——当前只有一处用例，等第二个消费方出现再抽象）。

## 8. Review gate 与回滚点

- Review gate（步骤 1.4 激活前）：用户 review prd/design/implement → `task.py start`。
- 实现 dispatch：`acp_delegate` worker（映射 trellis-implement），prompt 以 `Active task: .trellis/tasks/12-04-issue-composer-floating-mode-bar` 开头，附 prd/design/implement 绝对路径与上述 spec 路径。
- Check dispatch：`acp_delegate` reviewer（映射 trellis-check）。
- 回滚点：每步一个 commit 粒度（1 / 2+3 / 4+5 / 7），任一步失败 `git checkout -- <file>` 即可，无数据迁移。
