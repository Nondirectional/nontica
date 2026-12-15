/**
 * 让 kit `useStickToBottom` 的滚动容器**瞬时**到底并恢复跟随态，供「回到底部」按钮、
 * 发送消息与切换会话首屏 replay 落地时调用。
 *
 * 为什么不直接用 hook 的 `stick()`（它走 `scrollTo({behavior:'smooth'})`）：
 * 1. 平滑动画的每一帧都触发 `scroll` 事件，前几帧距底仍 > 阈值，hook 的 `onScroll` 会把
 *    stuck 判回 false —— 按钮刚隐藏又冒出来，直到最后一帧才收回（按钮回闪）。
 * 2. 动画目标 `top` 取的是点击那一刻的 `scrollHeight`；流式输出中内容每几百毫秒都在长，
 *    动画结束时距底已经 > 阈值 → stuck 判成 false，按钮留在屏上、自动跟随关闭，
 *    用户真的要再点一次（12-15-fix-jump-to-bottom）。
 *
 * 为什么不**只**赋值 `scrollTop`：hook 的 stuckRef 是私有的，而 `scroll` 事件只在滚动位置
 * **变化**时派发 —— 容器本来就在底部时（按钮可见但离底 < 阈值的边界情形、或发送消息时
 * 已在底部）赋值不会产生事件，stuckRef 永远留在 false，之后流式新内容的自动跟随就失效。
 *
 * 所以顺序是：先同步赋值 `scrollTop` 到底（无动画），再调 `stick()` —— 此时容器已经到底，
 * smooth 的目标等于当前位置，不产生滚动帧；它的作用只是把 stuckRef 置 true。
 */
export function jumpScrollToBottom(el: HTMLElement | null, stick: () => void): void {
  if (el !== null) el.scrollTop = el.scrollHeight
  stick()
}
