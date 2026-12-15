# 对话页「回到底部」一次点击即到底（去掉平滑滚动）

## Goal

对话页 / issue 时间线的「回到底部」按钮点一次就真的到底、按钮立即消失且不再回闪；流式输出进行中同样成立。

## 现状（已核对代码）

- 外层两处滚动容器都用 kit 的 `useStickToBottom`：`ConversationView.tsx:314`、`IssueDetail.tsx:130`。kit 实现（`desktop/node_modules/@non/ui/src/hooks/useStickToBottom.ts:39-41, 60-67`）：
  - `stick()` = `stuckRef.current = true` + `el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })`
  - `onScroll` = `stuckRef.current = distance < threshold`（threshold 两处都传 80）
- 两个叠加的问题：
  1. **动画期间 stuck 被中途的 scroll 事件翻回去**：点击后 `jumpToBottom` 把 `stuckRef` 置 true、`setStuck(true)` 隐藏按钮；但平滑动画的每一帧都触发 `scroll`，前几帧距底 > 80px → `handleScroll` → `stick.onScroll` 把 `stuckRef` 判回 false → `setStuck(false)` → 按钮又冒出来；直到最后一帧距底变 0 才收回。表现为按钮闪一下又出现再消失。
  2. **动画目标在点击时就固定了**：`top: scrollHeight` 取的是点击那一刻的高度。对话在流式输出时 `scrollHeight` 每几百毫秒都在长，动画结束时距底已经 > 80px → `onScroll` 判成 false → 按钮留在屏上、自动跟随关闭，**真的要点第二次**。
- 发送消息路径同样走 `stick.stick()`（`ConversationView.tsx:353`、`IssueDetail` 的 `submit()`），同一问题。
- 内层 `MessageStream`（`MessageStream.tsx:493-533`）是手写的 `autoScroll` + `useLayoutEffect` 直接赋 `scrollTop`，没有这个问题；spec 已记录「kit 的 `useStickToBottom` 用 smooth 会排队，内层刻意不用」（`frontend/component-guidelines.md:80`），但外层没一起处理。
- 现有测试把 `scrollTo` mock 成 `vi.fn()` 只断言参数（`ConversationView.test.tsx:355-374`、`IssueDetail.test.tsx:758-783`），jsdom 不会真滚动、也不会发动画中的 scroll 事件，所以这个 bug 在单测里不可见。

## Requirements

- **R1 `jumpToBottom` 改为瞬时到底**：`ConversationView` 与 `IssueDetail` 的「回到底部」点击不再调 `stick.stick()`（smooth），改为直接把容器 `scrollTop` 设为 `scrollHeight`（无动画，与内层 `MessageStream` 一致），并置 `stuckRef` / `stuck` 为 true。
- **R2 发送消息同样瞬时到底**：`handleSend` 与 `submit()` 里的 `stick.stick()` 换成同一个瞬时到底的动作。
- **R3 不改 kit**：`@non/ui` 仓库不动、`package.json` 的 git pin 不动。瞬时到底的动作放在 nontica 侧（一个小 helper，两页共用），不再依赖 hook 的 `stick()`。
- **R4 其余行为不变**：距底 80px 阈值、上滚暂停跟随、结构变化时的 `useLayoutEffect` 自动贴底（deps 不变）、按钮位置 / 样式 / 入场动效、`handleScroll` 镜像 stuck 的方式都保持。
- **R5 测试能拦住回归**：两页的测试里 `scrollTo` 不再是唯一的断言点；至少断言「点击后容器 `scrollTop` 被直接置为 `scrollHeight`，且没有调用 smooth 的 `scrollTo`」。
- **R6 spec 同步**：`frontend/component-guidelines.md` §Message stream 里关于 `useStickToBottom` / 回到底部的描述更新为「外层结构贴底仍用 kit hook；点击回到底部 / 发送消息走瞬时的 `scrollTop = scrollHeight`，因为 smooth 动画中途的 scroll 事件会把 stuck 翻回 false、且目标高度在流式中会过期」。

## Acceptance Criteria

- [x] **AC1** 对话页滚远后点「回到底部」：容器 `scrollTop` 立即等于 `scrollHeight - clientHeight`（真实浏览器里到底），`scrollTo` 不被调用；按钮同一帧消失，之后不再出现。
- [x] **AC2** issue 时间线同 AC1。
- [x] **AC3** 流式输出进行中（`scrollHeight` 持续变长）从滚远状态点一次「回到底部」即到底并恢复跟随；之后新内容到达由自动贴底继续跟随，按钮不再出现。
- [x] **AC4** 发送消息（从滚远状态）同样一次到底并恢复跟随，按钮消失。
- [x] **AC5** 上滚暂停跟随、距底 < 80px 自动恢复、结构变化的自动贴底：现有行为不变（现有测试继续通过）。
- [x] **AC6** `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。
- [x] **AC7** `frontend/component-guidelines.md` 对应段落已更新。

## 范围外

- 改 kit `useStickToBottom`（跨仓；瞬时到底后也不再需要）。
- 保留平滑滚动动画的替代方案（`scrollend` 锁等）——用户已选 A，不要动画。
- 内层 `MessageStream` 的滚动逻辑。
- 抽取「回到底部」按钮为共用组件（spec 里已列为后续项，本任务不碰）。

## Decisions

- **方案 A（用户已拍板）**：消费侧改为瞬时到底，不保留平滑动画。代价是没有滚动过渡；收益是行为确定、一次到底、与内层一致、改动只在 nontica。
