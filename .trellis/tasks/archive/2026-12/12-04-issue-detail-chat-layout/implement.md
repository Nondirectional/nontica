# Implement：IssueDetail 对话优先布局（方案 B）

执行顺序按依赖排列；每步末尾跑该步的验证命令。所有路径相对 `desktop/`。

## 前置

- [x] 读 `prd.md`、`design.md`；读 spec：`.trellis/spec/frontend/index.md`、
      `component-guidelines.md`（§Master-detail、§Message stream 的 useStickToBottom 说明、§Styling）、
      `hook-guidelines.md`、`quality-guidelines.md`（§Testing rules）。
- [x] 基线：`pnpm exec tsc --noEmit` 与 `pnpm test` 全绿（记录测试数）。

## Step 1 — 测试 setup 兜底（design §3）

- [x] `src/renderer/src/test/setup.ts`：在 `scrollIntoView` stub 后新增 `Element.prototype.scrollTo`
      空函数 stub（`Object.defineProperty`，`configurable: true`，`typeof … !== 'function'` 守卫）。
- 验证：`pnpm vitest run src/renderer/src/features/conversations/ConversationView.test.tsx` 仍绿。

## Step 2 — CommentTimeline run_result 去边框（R4 / AC9）

- [x] `src/renderer/src/features/issues/CommentTimeline.tsx` run_result 分支：正文容器 class
      `max-w-[85%] rounded-lg border border-border px-3 py-2 text-sm text-fg` → `max-w-[85%] text-sm text-fg`。
- [x] `CommentTimeline.test.tsx`：新增断言——agent 正文容器（`comment-run-link-<id>` 的前一个兄弟
      / Markdown 父元素）className 不含 `border`。
- 验证：`pnpm vitest run src/renderer/src/features/issues/CommentTimeline.test.tsx`。

## Step 3 — IssueDetail：header 三行 + 转移按钮 + chips + Disclosure（R1 / R2 / AC1–AC3）

- [x] 更新文件头注释为新布局描述。
- [x] 删除本地 `MetaRow`；新增 `Checkbox`、`Disclosure`、`useStickToBottom` 导入。
- [x] header 重写为 design §2 结构（`data-testid="issue-header"`；row1 左组 = 状态 + 转移按钮，
      右组 `ml-auto` = 自动推进 Switch + 关闭；row2 标题；row3 `issue-meta` chips + `Disclosure`）。
- [x] 删除左栏的元数据 `<dl>` 块与 composer 上方的动作条。
- 验证：`pnpm exec tsc --noEmit`；`pnpm vitest run src/renderer/src/features/issues/IssueDetail.test.tsx`
      （现有转移按钮 / 自动推进 / 发言测试应仍绿）。

## Step 4 — IssueDetail：时间线贴底（R3 / AC7 / AC8）

- [x] 引入 `BOTTOM_FOLLOW_THRESHOLD_PX = 80`、`runsStateKey`、`lastCommentId`、`stick`、`stuck`、
      `handleScroll`、`jumpToBottom`（design §3）；scroller 加 `data-testid="issue-timeline"`，外层包
      `relative` 容器，`!stuck` 时渲染「回到底部」按钮（class 同 ConversationView）。
- [x] `submit()` 开头调用 `jumpToBottom()`。
- 验证：`pnpm exec tsc --noEmit`；IssueDetail 测试仍绿。

## Step 5 — IssueDetail：composer 工具条（R5 / AC4–AC6）

- [x] 去掉并排 Select 与旧 `<label><input type="checkbox">`；`ChatComposer` 不再传 `hint`。
- [x] composer 下渲染 `issue-composer-toolbar`（Select `width="auto"` + kit `Checkbox` 仅记录 +
      `ml-auto` hint，hint testid 规则见 design §5）。
- 验证：`pnpm exec tsc --noEmit`；IssueDetail 测试（含 /note 与 仅记录 notify:false 测试）仍绿。

## Step 6 — 新增测试（design §6）

- [x] `IssueDetail.test.tsx` 新增 describe「对话优先布局」：AC1 header 内转移按钮 / composer 区无；
      AC2 chips；AC3 Disclosure 默认收起 + summary 点击展开 + 空描述「（无）」；AC4 toolbar 结构；
      AC5 Checkbox role/aria-checked；AC6 hint 三态；AC7 贴底四段（stuck / detached 不贴 / jump /
      send-stick）；AC8 结构 class。
- 验证：`pnpm vitest run src/renderer/src/features/issues/IssueDetail.test.tsx`。

## Step 7 — 全量质量门

- [x] `pnpm exec tsc --noEmit` → 0 errors。
- [x] `pnpm test` → 全绿（对比基线只增不减）。
- [x] `pnpm -C desktop build`（可选，确认 electron-vite 构建 renderer 不受影响）。
- [x] 手动检查（有显示环境时）：`pnpm dev` 打开一个 issue——header 三行、描述默认收起、时间线贴底、
      composer 工具条；无显示环境则明确声明未做 GUI 验证（spec：headless caveat）。
      → **本次未做 GUI 验证**（headless 环境）；AC7 / AC8 由 jsdom 测试覆盖。

## 风险文件 / 回滚点

- `features/issues/IssueDetail.tsx`（主要改动，Step 3–5 各自可独立 revert）。
- `features/issues/CommentTimeline.tsx`（一行 class）。
- `test/setup.ts`（新增 stub，低风险）。
- 回滚：`git checkout -- <file>`；无迁移、无协议变更。

## 完成后（Phase 3）

- [x] spec 更新（`trellis-update-spec`）：`component-guidelines.md` §Master-detail pages 与
      §Status transitions 段（"IssueDetail is a two-column layout…"）改为新布局描述；
      `state-management.md` §Issue comment timeline 的「仅记录」switch → kit Checkbox + toolbar；
      Message stream 段补一句 IssueDetail 外层 scroller 使用 useStickToBottom（deps 选取原则）。
- [x] 提交；归档任务。
