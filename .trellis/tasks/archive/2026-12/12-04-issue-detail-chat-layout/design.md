# Design：IssueDetail 对话优先布局（方案 B）

对应 `prd.md` 的 R1–R5；本文只记录技术设计。文件均在 `desktop/src/renderer/src/` 下。

## 1. 边界与不变量

- 只改三个组件文件 + 一个测试 setup：`features/issues/IssueDetail.tsx`、
  `features/issues/CommentTimeline.tsx`（仅 run_result 样式）、`test/setup.ts`；测试文件
  `IssueDetail.test.tsx`、`CommentTimeline.test.tsx` 增补。
- **不变**：数据流（`getIssue` latest-wins + `useTasksRevision` 重载；`useIssueComments` 读 store；
  乐观 `upsertComment`）、提交语义（`agent_id` / `notify:false` / `/note`）、`transition()` /
  `toggleAutoRun` / `cancelRun` 流程、Runs 侧栏 `RunRow`、`RunBlock` 组件本身、
  `IssuesPage` 的 `<IssueDetail key={issue.id}>` 挂载方式、`NO_AGENT` 哨兵。
- `IssueDetail` 根结构保持 `flex min-h-0 flex-1 flex-col` → header（横跨两栏）→ `flex min-h-0
  flex-1` 两栏；左栏 `flex min-h-0 min-w-0 flex-1 flex-col border-r`：header 之外只有
  [timeline 区][composer 区]，不再有元数据块与动作条。

## 2. Header（R1 / R2）

```
<div className="border-b border-border px-5 py-3" data-testid="issue-header">
  <div className="flex items-center gap-2">                      <!-- row 1 -->
    <StatusDot/> <span>{status.label}</span> <Badge>{id8}</Badge>
    {actions.map(Button size="sm" …)}                           <!-- 左侧组 -->
    <div className="ml-auto flex items-center gap-3">           <!-- 右侧组 -->
      <label className="flex items-center gap-2 text-xs text-fg-muted">
        <Switch aria-label="自动推进" …/> 自动推进
      </label>
      <IconButton aria-label="关闭 issue 详情" …/>
    </div>
  </div>
  <h2 className="mt-1 break-words text-base font-semibold text-fg">{title}</h2>   <!-- row 2 -->
  <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted" data-testid="issue-meta">
    <span>{defaultAgentName ?? '调度器选择'}</span><Sep/> <span>{project.name}</span><Sep/>
    <InlineCode>{cwd}</InlineCode>
    <Disclosure summary="详情" className="ml-auto" …>…</Disclosure>     <!-- row 3 末尾 -->
  </div>
</div>
```

- Row 1 左侧组与右侧组用 `ml-auto` 分隔，窄宽度下 `flex-wrap`（`gap-y-1`）让按钮换行而不是溢出。
- `Sep` = `<span className="text-fg-subtle">·</span>`；chip 不加 label 文字（AC2 要求旧 `<dl>` 标签
  不再以文本出现）。
- Disclosure：kit `Disclosure`（`variant="plain"`，uncontrolled `defaultOpen={false}`）。summary 自带
  `py-1 text-xs font-medium text-fg` + 旋转 chevron；内容：
  - 描述：`issue.description.trim() !== '' ? <Markdown content/> : <span className="text-fg-subtle">（无）</span>`
  - 上下文文件：现有 `IconFileText + InlineCode + formatBytes` 列表（为空则不渲染该节）。
  - 展开时 header 变高、时间线被压短——header 不是滚动容器，内容自然下推（PRD R1.3 接受）。
  - 技术注意：`Disclosure` 根是 `<details>`，`className` 透传到 `<details>`（kit 源码
    `cn('group', …, className)`），所以 `ml-auto` 可直接放在 Disclosure 上。
- `MetaRow`（IssueDetail 本地版）删除；`IconFileText` / `InlineCode` / `formatBytes` / `Markdown`
  仍被 Disclosure 内容使用，import 保留。

## 3. 时间线贴底（R3）

复制 ConversationView 的三件套（`features/conversations/ConversationView.tsx:62, 258-268, 366-372`）：

```ts
const BOTTOM_FOLLOW_THRESHOLD_PX = 80
const runsStateKey = runs.map((t) => t.status).join(',')
const lastCommentId = comments[comments.length - 1]?.id ?? null
const stick = useStickToBottom<HTMLDivElement>({
  threshold: BOTTOM_FOLLOW_THRESHOLD_PX,
  deps: [comments.length, lastCommentId, runs.length, runsStateKey, expandedRunId],
})
const [stuck, setStuck] = useState(true)
const handleScroll = (e: UIEvent<HTMLDivElement>) => { stick.onScroll(e); setStuck(stick.isStuck()) }
const jumpToBottom = () => { stick.stick(); setStuck(true) }
```

```tsx
<div className="relative flex min-h-0 flex-1 flex-col">
  <div ref={stick.containerRef} onScroll={handleScroll}
       className="min-h-0 flex-1 overflow-y-auto px-5 py-4" data-testid="issue-timeline">
    {empty ? <p data-testid="issue-timeline-empty">…</p> : timeline}
  </div>
  {!stuck && <button type="button" className={JUMP_CLASS} onClick={jumpToBottom}>回到底部</button>}
</div>
```

- `JUMP_CLASS` 与 ConversationView 完全一致：`absolute bottom-3 left-1/2 -translate-x-1/2
  rounded-full border border-border bg-surface px-3 py-1 text-xs text-fg-muted shadow-md
  transition-colors hover:bg-surface-hover hover:text-fg`。
- deps 全是 primitive、数组长度恒定（hook 的 `useLayoutEffect(…, deps)` 要求）。覆盖的 re-stick
  事件：评论到达（length / last id）、run 出现（`runs.length`）、run 状态变化（`runsStateKey`）、
  RunBlock 展开 / 收起（`expandedRunId`）。
- **刻意不**把展开 run 的 `messages.length` 放进 deps：每条 delta 都会让外层 `scrollTo smooth`，
  正是 spec（component-guidelines §Message stream）指出会排队动画的模式；嵌套 MessageStream 的
  自身 autoScroll 负责跟随流式内容（PRD R3.3 已知限制）。
- `submit()` 开头（请求发出前）调用 `jumpToBottom()`：用户在上滚状态下发言也应立即看到自己的
  气泡；与 ConversationView `handleSend → stick.stick()` 一致。
- 空态文案与 `issue-timeline-empty` testid 保持在 scroller 内部（现有测试依赖）。
- `test/setup.ts`：在 `scrollIntoView` stub 之后加
  `if (typeof Element.prototype.scrollTo !== 'function') { Element.prototype.scrollTo = ((): void => {}) as … }`
  ——tsconfig `strict`，需按 lib 签名 `scrollTo(options?: ScrollToOptions | number, y?: number): void`
  赋一个 vi.fn 兼容的空函数（用 `Object.defineProperty` + `configurable: true`，方便单测在实例上
  覆盖）。

## 4. run_result 去边框（R4）

`CommentTimeline.tsx` run_result 分支：
`<div className="max-w-[85%] rounded-lg border border-border px-3 py-2 text-sm text-fg">` →
`<div className="max-w-[85%] text-sm text-fg">`。其余（agent 名、时间、run link）不变。

## 5. Composer 工具条（R5）

```tsx
<div className="shrink-0 border-t border-border px-5 py-3">
  <ChatComposer value… onSubmit={submit} disabled={submitting}
                placeholder="发言，agent 会接着推进" labels={{ send: '发送', stop: '发送中' }} />
  <div className="mt-2 flex items-center gap-3" data-testid="issue-composer-toolbar">
    <Select width="auto" id="issue-run-agent" aria-label="Agent" value… onValueChange… placeholder="不指定">
      <SelectItem value={NO_AGENT}>继承 issue（{defaultAgentName ?? '调度器选择'}）</SelectItem>
      {agents.map(…)}
    </Select>
    <label className="flex items-center gap-1.5 text-xs text-fg-muted">
      <Checkbox checked={notifyOnly} onCheckedChange={(v) => setNotifyOnly(v === true)}
                data-testid="issue-notify-only" aria-label="仅记录" />
      仅记录
    </label>
    <span className="ml-auto text-xs text-fg-subtle" data-testid={noteMode || notifyOnly ? 'issue-note-hint' : undefined}>
      {noteMode ? '将以 /note 发送：只记录不触发 run'
        : notifyOnly ? '仅记录模式：发送后不触发 run'
        : 'Enter 发送 · Shift+Enter 换行'}
    </span>
  </div>
</div>
```

- `Checkbox` 是 Radix 薄封装，`{...rest}` 透传到根 `<button role="checkbox">`：`data-testid` 与
  `aria-label` 落在根上，现有 `fireEvent.click(getByTestId('issue-notify-only'))` 直接命中 Radix
  的 onClick → `onCheckedChange`（ConversationList.test 对 `bulk-select-all` 的 kit Checkbox 就是
  这么点的）。`onCheckedChange` 参数是 `boolean | 'indeterminate'`，收敛为 `v === true`。
- `<label>` 包裹 button：button 是 labelable 元素，label 的 control 即该 button，点击文字也会切换；
  可访问名由 `aria-label` 固定为「仅记录」。
- `Select` 的 `width` prop：kit 支持 `'full' | 'auto'`，`auto` 让触发器按内容宽。
- 粘底：`noteMode`/`notifyOnly` 下 hint 带 `issue-note-hint` testid（现有测试依赖），默认态文案
  与 ConversationView 一致。

## 6. 测试设计

- `IssueDetail.test.tsx` 新增 describe「对话优先布局」：
  - 转移按钮在 header 内（`within(getByTestId('issue-header'))`），composer 区内无。
  - `issue-meta` 含 Nino / 主仓库 / /repo；「描述」等旧标签不出现在文本中。
  - `<details>` 初始 `open === false` + contains 描述文本；`fireEvent.click(summary)` → `open === true`
    （jsdom 29 已验证支持 summary 点击切换）；空描述显示「（无）」。
  - toolbar 结构（AC4/AC6）；Checkbox role + aria-checked 翻转（AC5）。
  - 贴底：复制 ConversationView.test 的 jsdom 配方（实例级定义 `scrollHeight/clientHeight/scrollTop/
    scrollTo`，`fireEvent.scroll`），覆盖 stuck / detached / click-jump / send-stick（AC7）。
  - 结构 class 断言（AC8）。
- `CommentTimeline.test.tsx`：agent 正文容器 className 不含 `border`（AC9）。
- `test/setup.ts` 的 scrollTo stub 让任何渲染 IssueDetail 的测试在 jsdom 下可运行。

## 7. 兼容 / 回滚

- 纯渲染层改动，无协议、store、后端变化；回滚 = revert 这几个文件。
- 风险点：header 变高（三行）压缩时间线——可接受，因元数据块整体删除后净高度仍下降；
  Disclosure 展开把时间线压短——描述短，可接受；`Select` 触发器 `py-2` 偏高与 xs 工具条不完全齐平
  ——纯视觉，可在 kit 加 size 变体时再对齐（不在本任务）。
