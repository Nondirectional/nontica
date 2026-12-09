# 优化执行过程显示：思考显示最新行 + 中间文本 Markdown 渲染

## Goal

对话 / issue transcript 的「执行过程」目前有两个可读性问题：

1. thinking 折叠行永远显示**第一行**开头（整段压成单行后截前 60 字），流式追加时看不到当前思考到哪里；
2. agent 的中间文本（工具调用之间的说明）被塞进执行过程列表，既没按 Markdown 渲染，又把连续的思考 / 工具切成一段一段。

目标：thinking 折叠行始终显示**最新一行**；中间文本**离开执行过程列表**，按时间顺序渲染为独立 Markdown 块，执行过程随之按文本块分段。纯渲染层改动，对话页（`ConversationView`）与 issue 运行详情（`RunBlock` → `MessageStream`）同时生效。

## Background（已核实）

- 渲染链：`Message[]`（daemon 每 pi delta 一行，`internal/agent/pi.go:493-501`）→ `pairToolCalls` → `layoutRounds`（`features/tasks/round-layout.ts`）→ `TaskTranscriptView` / `RoundSegmentsView`（`features/tasks/MessageStream.tsx`）→ `ActivityRollup`（`features/tasks/ActivityRollup.tsx`）。归并只在渲染层做（E1 决策，store / 协议 / DB 保持 chunk 粒度）。
- 需求 1 根因：`ActivityRollup.tsx:38-41` `summarizeForList` 把整段 content `replace(/\s+/g, ' ')` 压成单行再 `truncate(…, 60)` → 多行 thinking 永远只显示首行开头。`layoutRounds` 本身会把连续 thinking delta 无缝拼接成一个 activity（`round-layout.ts:215-224`），窗口 `slice(-ACTIVITY_WINDOW)` 也已按最新计数，这两处无需改。
- 需求 2 根因：`round-layout.ts:193-209` 把「最后一个 tool 之前的 text」归为 `text` activity，`ActivityRollup.tsx:89-112` 用 `IconChat` + 单行摘要 + pre-wrap 全文渲染；`MessageStream.tsx:98-115` `RoundSegmentView` 的结构是「一个 rollup + 一个 result」，因此中间文本既进不了 Markdown，也无法在时间轴上插在过程段之间。
- `RoundSegment` 现状：`{ user, activities: Activity[], result: string, resultRange, errors }`；`Activity` 联合含 `thinking | text | tool | tool_group | status`。
- `ConversationView.tsx:200-210` 直播轮用 `last.activities.length` 组 `nodeKey`（贴底 deps）；`round-layout.ts:299` `promptOnlySegment` 构造 `RoundSegment`。
- 结果锚点 = 该轮**最后一个 tool 项**（`lastToolIndex`），其后的 text 是最终回复；纯文字轮全部 text 都是 result（D4，11-30-activity-rollup-result-split）。本任务不改这个语义。
- `status` 行仅作空轮 fallback、`error` 行抽出轮外、`tool_group` 在 status 丢弃之后分组——三条规则不变。
- 规范：`.trellis/spec/frontend/component-guidelines.md`「Message stream」节记录了上述契约，完工后需同步。
- 测试面：`round-layout.test.ts`（纯函数，直接断言 `rounds[0].activities` / `round.result`）、`MessageStream.test.tsx`（含 `data-activity="text"` 断言、「中间文本在列表里不在 `.markdown-body`」用例）、`ConversationView.test.tsx` / `RunBlock.test.tsx` / `App.test.tsx` 只用 `data-turn` / `user-bubble` / `.markdown-body`。
- pi 的一轮形态是 `text → tool → text → tool → text`：最后一段 text 在下一个 tool 出现前是 result，出现后降级为中间文本。这个降级今天已存在（text 先显示在 result 位置，tool 来了被折回活动列表），改成 Markdown 块后它原地保留，只是不再是 result。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | thinking 折叠摘要 = **最后一个非空行**（从后往前第一个 `trim() !== ''` 的行，再截 60 字）；流式追加新行时自然跟随；展开后仍是全文。不带换行的长段 thinking 退化为首 60 字（与今天一致）。`status` 行保持现行压单行规则 | 已确认（用户 12-09） |
| D2 | 中间文本按时间顺序渲染为独立 Markdown 块，执行过程被文本块分段 | 已确认（用户 12-09「A」） |
| D3 | 最终回复与中间文本块**不做视觉区分**：同一套 `Markdown` + 同样的 hover seq 戳层 + `data-turn="assistant"`；只有流式光标仍只落在最后一轮的 result 上 | 已确认（用户 12-09「不用做区分」） |
| D4 | `RoundSegment` 改为**有序块列表** `blocks`；`activities` / `result` / `resultRange` 保留为派生快捷字段，由 `layoutRounds` 顺手填，调用方与既有断言不感知 | 已确认（用户 12-09「A」） |
| D5 | 光标只跟当前 result 走；新 tool 把 result 降级为中间文本块时光标自然消失（result 变空），下一段 text 开始再出现。**不改**现有 `streaming` 条件（最后一轮 + `result !== ''`） | 已确认（用户 12-09「按你的建议来」） |

## Requirements

### R1 thinking 摘要显示最新一行（`ActivityRollup.tsx`）

- 新增纯函数 `thinkingSummary(content: string): string`：按 `\n` 切行，从后往前取第一个 `trim() !== ''` 的行，`trim` 后 `truncate(…, 60)`；全空白 → `''`。
- `ActivityRow` 的 `thinking` 分支改用 `thinkingSummary`；`status` 分支继续用 `summarizeForList`（压单行）。
- 展开态仍是全文 pre-wrap，不变。

### R2 `RoundSegment` 改为有序块列表（`round-layout.ts`）

- 新类型：
  - `ActivityBlock { kind: 'activity'; activities: Activity[] }` —— 一段连续的过程（thinking / tool / tool_group / status）。
  - `TextBlock { kind: 'text'; content: string; range: TurnRange; final: boolean }` —— 一段文本；`final === true` 即该轮 result。
- `RoundSegment` 新增 `blocks: (ActivityBlock | TextBlock)[]`，按时间顺序；`activities`（所有 activity 块拍平）、`result` / `resultRange`（`final` 文本块的读法）作为派生字段一并填好。
- `Activity` 联合**移除** `text` 分支；`StreamItem` 的 `text` 项按锚点归位：`i > lastToolIndex` → `final` 文本块；否则 → `final: false` 的文本块。
- 合并规则：连续 text delta 并入**同一个**文本块（无分隔符直连，沿用 E1）；thinking / tool 是文本块的边界；status / error 不打断文本块合并（流级事件，与今天的 thinking / text 合并规则对齐）。每个轮次：文本块数量 = 该轮 text 段数，activity 块数量 = 被 text 段隔开的段数。
- `status` fallback 丢弃、`tool_group` 分组、`errors` 抽取的时机与规则不变，只是作用对象从 `round.activities` 改为各 activity 块（分组在**每个 activity 块内**做，不跨文本块）。
- `promptOnlySegment` 改为 `blocks: []`。
- 纯文字轮：全部 text 为一个 `final: true` 文本块，`activities` 为空。

### R3 按块渲染（`MessageStream.tsx`）

- `RoundSegmentView` 改为 `blocks.map`：`activity` 块 → `<ActivityRollup>`；`text` 块 → 现有的 `message-item` + hover 戳 + `<Markdown>` 容器（`data-turn="assistant"`），光标条件「`streaming && index === lastIndex && segment.result !== ''`」改为「`streaming && 最后一轮 && 该块是 `final` 块`」。
- 错误行仍在最后、结果之外。
- `ActivityRollup` 去掉 `text` 分支（`ICONS.text`、`IconChat` 导入、switch case）；`data-activity="text"` 不再产生。

### R4 `ConversationView` 接入

- 直播轮 `nodeKey` 从 `last.activities.length` 改为 `last.blocks.length`（新文本块 / 新过程块 = 结构边界，贴底语义一致）。
- 其余（replay 轮、队列回退、failed 提示）不动。

### R5 测试与规范

- `round-layout.test.ts`：断言改经 `blocks`（`blocks.map(b => b.kind)` / 文本块 `final`），保留 `activities` / `result` 派生字段的既有断言；新增「text-tool-text-tool-text → 5 个块、中间块 `final:false`、末块 `final:true`」「status 不打断文本块合并」「分组不跨文本块」用例。
- `MessageStream.test.tsx`：「中间文本在列表里」用例反转为「中间文本是独立 `.markdown-body`、列表里没有 `data-activity="text"`」；15 条窗口用例把交替 thinking/text 改为交替 thinking/tool 或纯 thinking + 工具（text 不再是 activity）；新增「thinking 摘要取最后一行」用例。
- `ConversationView.test.tsx` / `RunBlock.test.tsx` / `App.test.tsx` 预期不需改（只用 `data-turn` / `user-bubble`）。
- 质量门：`pnpm -C desktop exec tsc --noEmit` 0 错误、`pnpm -C desktop test` 全绿。
- 完工后用 trellis-update-spec 重写 `component-guidelines.md`「Message stream」节。

## Acceptance Criteria

- [x] AC1（thinking 摘要，`ActivityRollup` 单测）：thinking 内容 `"第一行\n第二行\n\n  第三行  "` 的折叠行显示「第三行」；追加 `"\n第四行"` 后摘要变为「第四行」；单行长文仍截 60 字；展开后全文完整。
- [x] AC2（块布局，`round-layout.test.ts`）：`[text A, tool c1, text B, text C, tool c2, text D]` → `blocks` = `[text(final:false, A), activity(tool c1), text(final:false, B+C), activity(tool c2), text(final:true, D)]`；`result === 'D'`；`activities.length === 2`。
- [x] AC3（合并边界）：连续 text 并入同一文本块；status / error 不打断合并；thinking 是边界。`tool_group` 分组在每个 activity 块内做、不跨文本块。
- [x] AC4（渲染顺序，`MessageStream.test.tsx`）：上述序列渲染为 `.markdown-body(A)` → `[data-activity-list](c1)` → `.markdown-body(B C)` → `[data-activity-list](c2)` → `.markdown-body(D)`，DOM 顺序与时间顺序一致；容器内无 `data-activity="text"`；`data-turn="assistant"` 数量 = 文本块数。
- [x] AC5（光标，D5）：`streaming` 时只有最后一轮的 `final` 文本块带 `.streaming-cursor`；中间文本块无光标；result 为空（末尾是 tool）无光标。
- [x] AC6（贴底，`ConversationView`）：直播轮 `nodeKey` 以 `blocks.length` 计，新文本块出现时结构边界变化（既有贴底用例不回归）。
- [x] AC7（纯文字轮 / 队列回退 / 错误行）：纯文字轮仍是单个 `.markdown-body`、无执行过程；`promptOnlySegment` 只渲染气泡；错误行仍在所有块之后、danger 样式、不在列表内。
- [x] AC8（质量门）：tsc 0 错误；vitest 全绿；无新增 `ipcRenderer`；UI 文案简体中文；`IconChat` 在 `ActivityRollup` 中不再引用。

## Out of Scope

- daemon 上报粒度 / store / 协议 / DB 变更；kit 组件改动；虚拟列表。
- 结果文本逐 delta 增长时的外层滚动跟随粒度（已知限制）。
- thinking 全文内容本身的展示方式（仍为 Disclosure 展开后的 pre-wrap）。
- 最终回复与中间文本的视觉区分（D3 明确不做）。
