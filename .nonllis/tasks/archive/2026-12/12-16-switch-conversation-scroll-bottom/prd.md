# 切换会话时对话详情自动滚动到底部

Tier: trivial

## Goal

在对话页面切换会话（或首次打开某个会话）后，右侧对话详情在首屏 replay 渲染完成时**瞬时**滚动到底部并保持跟随，不停在顶部或中途、也不闪出「回到底部」按钮。

## Requirements

- 切换会话后，右侧 `ConversationView` 重新挂载（`ConversationsPage.tsx:106` `key={effective.id}`），首屏 replay 数据落地、对话内容渲染完成时，滚动容器必须直接位于底部。
- 贴底必须是瞬时写入 `scrollTop = scrollHeight` 并恢复跟随态（复用 `features/tasks/scroll-to-bottom.ts` 的 `jumpScrollToBottom`），不能只依赖 `useStickToBottom` 的自动 re-stick：该 hook 用 `scrollTo({ behavior: 'smooth' })`，长对话从顶部平滑滚到底部途中的 `scroll` 事件会把私有 `stuckRef` 判回 false，且目标高度在异步内容完成排版前已过期（与 `12-15-fix-jump-to-bottom` 同一根因）。
- 每个挂载的 `ConversationView` 只在首屏 replay 落地时做一次这种瞬时贴底；后续 live 更新仍沿用现有 `useStickToBottom` 的结构性 re-stick 规则（`deps: [turns.length, lastNodeKey]`），不改变用户向上滚动后暂停跟随的行为。
- 贴底后本地 `stuck` 状态同步为 `true`（隐藏可能刚闪出的「回到底部」按钮），且 hook 的跟随态恢复（下一次结构性变化继续贴底）。
- 空会话 / 加载失败（`replay === null` 或 `loadError`）不做无意义的贴底，不改变既有错误展示。

## Acceptance Criteria

- [x] 回归用例（`ConversationView.test.tsx`）：切换到另一个会话（重新挂载 `ConversationView`）并等 replay 渲染后，滚动容器 `scrollTop === scrollHeight`，且不显示「回到底部」按钮。
- [x] 回归用例：该次贴底后发生结构性变化（新 live turn / 新消息块），hook 仍继续贴底（`scrollTo` 被再次调用），证明跟随态被恢复而不是仅改了 `scrollTop`。
- [x] 既有「用户向上滚动后暂停跟随 / 回到底部按钮 / 点击恢复跟随」用例保持通过。
- [x] `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`、`pnpm -C desktop build` 全绿。
- [x] `.nonllis/spec/frontend/component-guidelines.md` 的 outer scroller 约定补充：切换会话首屏 replays 落地时瞬时贴底一次（与 12-15 的 helper 同一手法）。

## Plan

1. `ConversationView.tsx`：在 `useStickToBottom` 之后加一个 `useRef` 守卫 + `useLayoutEffect`（依赖 `replay`），首次 `replay !== null` 时调用 `jumpScrollToBottom(stick.containerRef.current, stick.stick)` 并 `setStuck(true)`。
2. `ConversationView.test.tsx`：补切换会话瞬时贴底 + 跟随恢复用例。
3. `scroll-to-bottom.ts` 注释补充「切换会话首屏贴底」调用场景；spec 同步 `component-guidelines.md`。
4. 跑 typecheck / test / build，逐行复核 diff，两笔提交（work + close-out）。

## Decisions

- 不改 `@non/ui` 的 `useStickToBottom`（kit 不在此仓 fork；且 issue / 其他消费方行为不动），只在 `ConversationView` 的首屏加载点补瞬时贴底。
- 不改 `IssueDetail`：本任务只覆盖对话页面。
