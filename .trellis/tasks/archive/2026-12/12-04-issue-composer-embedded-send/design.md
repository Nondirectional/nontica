# Design：ChatComposer 按钮嵌入输入框 + 自适应 2–5 行

## 1. 改动边界

| 仓库 | 改什么 | 性质 |
|---|---|---|
| `non-ui-kit` | `src/components/ui/ChatComposer.tsx` 布局重写、新增 `minRows` / `maxRows` props、新增两个图标；`ChatComposer.test.tsx`、`Textarea.test.tsx`（若断言了 dense 类）、`icons.tsx`、`README.md`、`llms.txt`、`CHANGELOG.md`、`package.json` 版本 → **0.8.0**；打 tag `v0.8.0` 并推远端 | 源头，minor |
| `nontica` | `desktop/package.json` pin → 新 commit；`pnpm-lock.yaml`；`IssueDetail.tsx` / `ConversationView.tsx` **不改**（kit 默认值即新形态）；`IssueDetail.test.tsx` 只改与新结构冲突的断言（若有）；spec `component-guidelines.md` 补一句 | 消费方升级 |
| `zhiyu` | 不改（`file:../non-ui-kit` 直连，重装后自动得到新版；只验证 typecheck） | 兼容验证 |

为什么升 minor 而非 patch：布局形态变化（按钮从框外文字按钮 → 框内图标按钮）对所有消费方可见，
虽然 props 向后兼容，但按 kit CHANGELOG 惯例「可见差异 + 新 props」走 minor。

## 2. ChatComposer 新结构

```
<div class="relative">                           ← 定位上下文
  <textarea class="… w-full resize-none field-sizing-content
                       min-h-[…] max-h-[…]
                       pb-11 pr-12" />           ← 占满整行；底/右内边距给按钮留位
  <button type="button" aria-label="发送"        ← IconButton 风格，绝对定位右下
          class="absolute bottom-2 right-2 inline-flex size-8 …
                 rounded-full bg-accent text-accent-fg …
                 disabled:pointer-events-none disabled:opacity-50">
    <svg aria-hidden>↑</svg>
  </button>
</div>
{hint ? <div class="mt-2 text-xs text-fg-subtle">{hint}</div> : null}
```

### 2.1 高度：`field-sizing: content` + `min-height` / `max-height`

- `field-sizing: content`（Tailwind `field-sizing-content`，Chromium 123+；nontica Electron 45 ≈ Chromium 142，zhiyu 同为 Electron）让 textarea 高度跟随内容。
- 行高：`Textarea dense` 变体 = `text-sm` 默认 20px/行，`py-2` = 16px；底部还要给按钮留位。
  - 按钮高 32px（`size-8`）+ `bottom-2`（8px）= 40px，故 textarea `pb-10`（40px）——这样
    **最后一行文字永不与按钮重叠**，按钮占的区域就是底内边距。
  - 2 行内容高 = 2×20 = 40px；5 行 = 100px。
  - `min-h` = 2 行 + 上内边距 8 + 下内边距 40 + 边框 2 = **90px**。
  - `max-h` = 5 行 + 8 + 40 + 2 = **150px**。
- props → 类名用查表（kit 惯例：没有 tailwind-merge，不用拼接生成任意值类名）：

  ```ts
  const ROWS_HEIGHT: Record<number, { min: string; max: string }>…  // 不可枚举无限行数
  ```

  实际做法：只内置常见档位 **1–12**（`ROWS_MIN[1..12]`、`ROWS_MAX[1..12]`），超出范围的
  `minRows` / `maxRows` 走 `style={{ minHeight, maxHeight }}` 内联像素（`calc()` 公式同上），
  保证任意正整数都可用，且 Tailwind 扫描器能看到所有类名字面量。

  > 公式：`minH(n) = 20n + 50px`，`maxH(n) = 20n + 50px`（n 分别取 minRows / maxRows）。
  > 50 = 8（pt）+ 40（pb）+ 2（border）。若消费方经 `textareaProps.className` 改了字号 / 行高，
  > 内联像素会偏差——文档注明「行高以 dense 20px 为准」。

- `rows={minRows}`：`field-sizing: content` 下 `rows` 只作为无 CSS 时的回退与 a11y 提示，保持一致即可。
- 不用 JS 自适应（`scrollHeight` 测量）：纯 CSS 零重渲染、无闪烁，Electron 固定 Chromium 版本无需兜底。

### 2.2 按钮：icon-only，absolute 右下

- 复用 `IconButton` 的视觉语言但**不复用组件**：`IconButton` 的 `ghost/active/danger` 变体没有
  「实心 accent 圆形」档，往 `IconButton` 加变体会扩大本次改动面。直接在 `ChatComposer` 内写一个
  内部 `ComposerActionButton`（类串一次写全，符合 kit「查表、不叠加」惯例）。
  - 类：`absolute bottom-2 right-2 inline-flex size-8 shrink-0 items-center justify-center rounded-full bg-accent text-accent-fg transition-colors hover:brightness-110 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-soft disabled:pointer-events-none disabled:opacity-50`
  - `rounded-full`：tokens 只定义 6/8/12 三档圆角，但圆形按钮是 `rounded-full` 语义，不引入新 token。
  - busy → `bg-accent` 同色、■ 图标、`aria-label=labels.stop`；不发 disabled（停止永远可点，与现状一致）。
  - 发送态 `disabled={disabled || value.trim() === ''}`（与现状一致）。
- 图标新增到 `src/icons.tsx`：
  - `IconArrowUp = icon(<path d="M8 12.5V3.5M4 7.5l4-4 4 4" />)`（16 视窗，stroke 1.4）
  - `IconStop = icon(<rect x="4.5" y="4.5" width="7" height="7" rx="1" fill="currentColor" stroke="none" />)`
- 不用 `Button`：`Button` 的变体表没有 icon-only 档（kit README 明说「Button 不承接 icon-only 场景」）。

### 2.3 props 契约（向后兼容）

```ts
export interface ChatComposerProps {
  // …既有 props 不变…
  /** 最少显示行数（默认 2）；也是 textarea 的 rows 属性 */
  minRows?: number
  /** 最多显示行数（默认 5），超出后内部滚动 */
  maxRows?: number
}
```

- `textareaProps.className` 仍经 `cn` 追加在最后——消费方若想覆盖 `min-h-*` / `max-h-*`，
  因 kit 无 tailwind-merge，同前缀胜者由样式表顺序决定，**不保证覆盖成功**；正确做法是传
  `minRows` / `maxRows`。CHANGELOG 注明。
- `labels.send` / `labels.stop`：从可见文案变为 `aria-label`。README 注明。

### 2.4 zhiyu 兼容

`MessageInput.tsx:83-99` 只传 `value/onValueChange/onSubmit/busy/onStop/disabled/placeholder/textareaProps/hint`，
无 `minRows/maxRows` → 默认 2/5；`textareaProps={{ 'aria-label': '消息' }}` 仍透传。类型零变化。
视觉上 zhiyu 聊天框会一起变成「2 行起、按钮框内」——这是 kit 升级的预期效果，本任务不改 zhiyu 的 UI，
但 CHANGELOG 要写清楚。

## 3. 测试策略

- kit `ChatComposer.test.tsx`：
  - 改：`textareaProps.className` 合并断言里 `min-h-11 max-h-48 flex-1` → 新类名（`field-sizing-content`、`min-h-[90px]`、`max-h-[150px]`、`font-mono`）。
  - 改：`labels 覆盖默认文案` 用例——`getByRole('button', { name: 'Send' })` 仍成立（aria-label），另加断言按钮内**没有**文字节点（`toHaveTextContent('')`）。
  - 加：`rows` 属性 = `minRows`（默认 2）；`minRows={3} maxRows={7}` 时类名变化；越界值（如 20）走内联 style。
  - 加：按钮与 textarea 同父，按钮带 `absolute`；按钮内 svg `aria-hidden`。
  - 其余行为用例不动（AC4）。
- nontica：现有 `getByRole('button', { name: '发送' })` 查询靠 aria-label 继续命中（AC5）；
  `IssueDetail.test.tsx:601` 的「textarea 不在 toolbar 内」断言不受影响。
- 视觉（AC8）人工在 Electron 验证，jsdom 量不了高度。

## 4. 发版与升级步骤

1. kit：改代码 + 测试 + README/llms.txt/CHANGELOG（0.8.0）+ `package.json` version 0.8.0。
2. kit：`pnpm test && pnpm typecheck`；commit；`git tag v0.8.0`；`git push origin master --tags`。
3. nontica：`pnpm add @non/ui@github:Nondirectional/non-ui-kit#<新 commit sha>`（在 `desktop/`），
   与上次 0abfba5 升级方式一致（commit pin，不用 tag 名）。
4. nontica：`pnpm typecheck && pnpm test`。
5. zhiyu：`rm -rf node_modules && pnpm install && pnpm typecheck`（file: 依赖是快照，README 明示）。

## 5. 回滚

- kit：tag 已发则不改历史，发 0.8.1 修；未推远端则直接 `git reset`。
- nontica：pin 回 `d062ea9…`（0.7.1）+ `pnpm install`，消费方代码本身无改动，零成本回滚。

## 6. 取舍记录

- **纯 CSS `field-sizing` vs JS 测量**：选 CSS。理由：目标运行时只有 Electron（Chromium ≥ 123），
  无需兼容旧浏览器；零 JS、零重渲染。代价：不支持 Firefox 旧版——不在需求内。
- **内置 1–12 档查表 + 越界内联**：Tailwind 扫描器需要类名字面量，任意值不能动态拼；
  1–12 覆盖所有合理场景，越界走 style 保证 props 不撒谎。
- **不复用 `IconButton`**：它没有实心 accent 变体，加变体扩大改动面；用 `Button` 则违反「Button 不承接 icon-only」。
- **pb-10 留位而非只在有内容时显示按钮**：按钮常驻右下，空内容时 disabled 半透明；
  避免按钮出现/消失导致可用宽度跳变。
