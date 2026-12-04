# 优化 issue 详情页对话 UI（方案 B：对话优先布局）

## Goal

把 `IssueDetail` 从「元数据块 + 时间线 + 动作条 + composer」的表单式布局改成**对话优先**布局：对话
时间线成为左栏的视觉主体，issue 元数据退到 header 的紧凑 chip 行与按需展开的「详情」，composer
独占一行、Agent 选择 / 仅记录 / hint 收进下方工具条；状态转移按钮移到 header，时间线获得与
ConversationView 一致的贴底跟随 + 「回到底部」。Runs 侧栏与 RunBlock 展开逻辑不变。

## Background

- 现状（`desktop/src/renderer/src/features/issues/IssueDetail.tsx`，12-03-issue-as-thread 重写）：
  - header 只放状态点 + 状态文字 + id Badge、标题、自动推进 Switch、关闭 X。
  - 左栏顶部是一块 `<dl>` 元数据（Agent / 项目 / cwd / 上下文 / 描述 Markdown），常驻占据高度，
    把时间线挤到下半区；描述长时几乎看不到对话。
  - composer 一行里并排放着 `w-44` 的 Agent `Select` 和输入框，下方还挂着一个原生
    `<input type="checkbox">仅记录`；状态转移按钮（还回队列 / 验收通过 / 打回 / 重新打开）另起一行
    压在 composer 之上。
  - 时间线滚动容器没有贴底跟随：新发言 / agent 流式回复到达时不会自动滚到底部，也没有
    「回到底部」。
  - agent 的 `run_result` 行是带边框的卡片，与 ConversationView 的无边框 Markdown 流不一致。
- 参照布局：`desktop/src/renderer/src/features/conversations/ConversationView.tsx`（外层滚动容器
  `useStickToBottom` + 镜像 `stuck`状态渲染「回到底部」按钮；composer 区 `shrink-0 border-t`）。
- 用户已选定方案 B（对话优先布局，description 默认收起）。

## Requirements

### R1 Header 三行（状态 / 标题 / 元数据 chip + 详情）

- R1.1 第一行：`StatusDot` + 状态文字 + id `Badge`（保持现状），其后接状态转移按钮（来自
  `issueActions(status)`，见 R2）；行尾是 自动推进 `Switch`（带文字 label，`aria-label="自动推进"`）
  与关闭 `IconButton`（`aria-label="关闭 issue 详情"`）。
- R1.2 第二行：标题 `<h2>`。
- R1.3 第三行元数据 chip 行（`data-testid="issue-meta"`）：Agent（默认 agent 名，缺省显示
  「调度器选择」）、项目名、cwd（`InlineCode`），以 `text-xs text-fg-muted` 的紧凑行内形式排布，
  chip 之间以「·」分隔；末尾是「详情」`Disclosure`（kit，variant plain，uncontrolled，
  `defaultOpen={false}`）的 summary，展开后显示描述（`Markdown`，空描述显示「（无）」）与上下文
  文件列表（沿用现有 `IconFileText` + `InlineCode` + `formatBytes` 行）。展开时把时间线往下挤，
  可接受（描述通常很短）。
- R1.4 Runs 侧栏不变：上述内容只占左栏宽度，右栏 `<aside data-testid="issue-runs-sidebar">`
  不变（Runs 计数、用量合计、newest-first 的 RunRow 列表、取消）。注意 header 仍横跨左右两栏
  （与现状一致），chip 行允许 `flex-wrap`。

### R2 状态转移按钮移到 header

- R2.1 按钮（`Button size="sm"`，variant / 文案 / 确认流程沿用 `issueActions` + `transition()`）
  渲染在 header 第一行状态 Badge 之后；`open` 状态没有动作时该区域为空。
- R2.2 composer 上方不再渲染状态转移按钮行。

### R3 时间线贴底跟随 + 回到底部

- R3.1 时间线滚动容器（`data-testid="issue-timeline"`）改用 kit `useStickToBottom`
  （threshold 80px，同 ConversationView）；deps 覆盖结构性变化：评论条数 + 最后一条评论 id、
  `runs.length`、run 状态签名（各 run status 拼接）、`expandedRunId`——用户处于底部时，评论新增、
  run 出现 / 状态变化、RunBlock 展开收起都会自动贴底。
- R3.2 用户上滚离开底部后暂停跟随，并在时间线右下出现「回到底部」按钮（与 ConversationView
  同款样式与结构：按钮是滚动容器的兄弟节点，父容器 `relative`）；点击立即贴底并恢复跟随；
  发送评论时主动 `stick()`。
- R3.3 已知限制（接受）：展开的 RunBlock 内的流式 transcript 由嵌套 MessageStream 自己的
  autoScroll 跟随，外层滚动容器不按每条 delta 贴底（spec 明确 `scrollTo smooth` 在高频 delta 下
  会排队动画；嵌套滚动问题另行任务处理）。

### R4 agent 回复改为左对齐无边框 Markdown

- R4.1 `CommentTimeline` 的 `run_result` 行：去掉卡片边框（`rounded-lg border border-border px-3
  py-2`），正文 `max-w-[85%]` 左对齐（父容器已是 `items-start`），顶部保留 agent 名 + 相对时间，
  下方保留 run 链接按钮（`comment-run-link-<id>`，行为不变）。

### R5 Composer 工具条

- R5.1 `ChatComposer` 独占一行（去掉并排的 Agent Select 与旧 `<label><input checkbox>` 行），
  IssueDetail 在 composer 下方渲染一条工具条（`data-testid="issue-composer-toolbar"`）：
  - Agent `Select`（`width="auto"`，id `issue-run-agent`，`aria-label="Agent"`，NO_AGENT 哨兵语义
    不变，首项「继承 issue（<name>）」）；
  - 仅记录 kit `Checkbox`（受控 `checked` / `onCheckedChange`，`data-testid="issue-notify-only"`
    与 `aria-label="仅记录"` 落在 Checkbox 根 button 上，外面包 `<label>` 带文字「仅记录」）；
  - 右侧 hint（`ml-auto`，`text-xs text-fg-subtle`；`/note` 前缀 → `data-testid="issue-note-hint"`
    「将以 /note 发送：只记录不触发 run」，仅记录勾选 → `data-testid="issue-note-hint"`「仅记录模式：
    发送后不触发 run」，否则「Enter 发送 · Shift+Enter 换行」）。
- R5.2 工具条与 composer 同属一个 `shrink-0 border-t` 的 composer 区；ChatComposer 的 `hint` prop
  不再使用。
- R5.3 提交逻辑（`createComment` + `agent_id` / `notify:false` / 乐观 upsert + toast）不变。

## Acceptance Criteria

- [ ] AC1（R2）in_review 时 header 内能按 role 找到「验收通过」「打回」，done 找到「重新打开」，
      in_progress 找到「还回队列」，open 时四者皆无；转移按钮是 `data-testid="issue-detail"`
      下 header 区域的后代，composer 区（`issue-composer-toolbar` 的父级）内没有它们。
- [ ] AC2（R1.3）`issue-meta` 行内包含 Agent 名（fixture：Nino）、项目名（主仓库）、cwd
      （/repo）；「详情」summary 是该行最后一个可见子项；初始渲染时旧 `<dl>` 的标签文字「描述」
      「上下文」「项目」「cwd」「Agent」都不作为文本出现（chip 只显示值）。
- [ ] AC3（R1.3）描述默认收起：`issue-meta` 下 `<details>` 初始 `open === false` 且包含描述正文
      节点（jsdom 不实现可见性，不断言可见性）；点击 summary 后 `open === true`（若 jsdom 不支持
      summary 点击切换，则只断言初始态，交互由 kit Disclosure 自身测试覆盖——实现时验证）；
      空描述时展开内容显示「（无）」；上下文文件行显示 path + `formatBytes` 大小。
- [ ] AC4（R5.1）`issue-composer-toolbar` 行内包含 role combobox（name Agent）与 role checkbox
      （name 仅记录）；hint 右对齐（`ml-auto`）；textarea 的父元素中不含 combobox。
- [ ] AC5（R5.1）`issue-notify-only` 元素 role 为 checkbox，点击后 `aria-checked` 翻转；现有
      「the 仅记录 toggle sets notify:false」测试继续通过（`createComment` 收到 `notify:false`）。
- [ ] AC6（R5.1）hint：`/note` 前缀 → `issue-note-hint` 含「只记录不触发 run」；勾选仅记录 →
      `issue-note-hint` 含「不触发 run」；默认态显示「Enter 发送 · Shift+Enter 换行」。
- [ ] AC7（R3.1/3.2）贴底跟随（jsdom 配方同 `ConversationView.test.tsx:243-260`：在 scroller 上
      定义 `scrollHeight=1000` / `clientHeight=200` / `scrollTop=0` 与 `scrollTo` spy）：初始无
      「回到底部」按钮；评论到达时 `scrollTo` 被调用；`fireEvent.scroll` 置 `scrollTop=300` → 按钮
      出现，且此时新评论到达**不**调用 `scrollTo`；点击按钮 → `scrollTo` 调用
      `{ top: 1000, behavior: 'smooth' }` 且按钮消失；发送成功后再次调用 `scrollTo`。
- [ ] AC8（R3.2 结构）scroller（`issue-timeline`）带 `overflow-y-auto` + `min-h-0 flex-1`，其父
      容器带 `relative`；「回到底部」按钮渲染时是 scroller 的兄弟节点；composer 区带
      `shrink-0` + `border-t`。
- [ ] AC9（R4）`CommentTimeline` 的 agent `run_result` 正文容器（Markdown 的父元素）className
      不含 `border`。
- [ ] AC10（回归）`IssueDetail.test.tsx` / `CommentTimeline.test.tsx` / `RunBlock.test.tsx` 现有
      测试全部通过；`test/setup.ts` 新增 `Element.prototype.scrollTo` 兜底 stub 后
      `ConversationView.test.tsx` 自带的 stub 保留亦无害。

## Out of Scope

- RunBlock 内嵌 MessageStream 的嵌套滚动问题（另立任务）。
- 「回到底部」抽成 ConversationView / IssueDetail 共享组件（后续清理）。
- 任何后端 / 协议改动；Runs 侧栏的视觉与交互。

## Technical Notes（细节见 design.md）

- `IssueDetail.tsx` 文件头注释需更新为新布局描述；本地 `MetaRow` 组件删除（未导出，仅此处使用；
  `RunBlock.tsx` 有自己的 `MetaRow`）。
- 新增 kit 导入：`Checkbox`、`Disclosure`、`useStickToBottom`（均由 `@non/ui` barrel 导出）。
- 粘底 deps 全部为 primitive 且数组长度恒定，满足 hook 对 deps 的要求。
