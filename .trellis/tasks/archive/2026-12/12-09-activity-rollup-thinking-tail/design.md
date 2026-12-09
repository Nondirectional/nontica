# Design：执行过程块化布局 + thinking 尾行摘要

对应 `prd.md` D1–D5。纯渲染层；只动 `desktop/src/renderer/src/features/tasks/{round-layout.ts,ActivityRollup.tsx,MessageStream.tsx}` 与 `features/conversations/ConversationView.tsx`（1 处）。

## 1. 边界与不变量

- **输入不变**：`Message[]`（seq 升序，store 保证），每 pi delta 一行。store / 协议 / DB / daemon 不动（E1）。
- **锚点不变**：结果锚点 = 该轮最后一个 tool 项（`lastToolIndex`），其后的 text 是 result；纯文字轮全部 text 是 result（11-30 D4）。
- **三条既有规则不变**：status 仅作空轮 fallback（12-02-drop-running-status-row / streaming-status-flash）；error 抽出轮外；`tool_group` 在 status 丢弃之后分组（12-02-group-consecutive-tool-calls）。
- **光标条件不变**：最后一轮 + `result !== ''` + `streaming`（D5）。

## 2. 数据结构（`round-layout.ts`）

```ts
/** 一段连续的过程（thinking / tool / tool_group / status），被文本块隔开。 */
export interface ActivityBlock {
  kind: 'activity'
  activities: Activity[]
}

/** 一段文本；`final` 即该轮的最终回复（每轮至多一个，且是最后一个文本块）。 */
export interface TextBlock {
  kind: 'text'
  content: string
  range: TurnRange
  final: boolean
}

export type RoundBlock = ActivityBlock | TextBlock

export interface RoundSegment {
  user: { content: string; range: TurnRange } | null
  /** 有序块列表：时间顺序，渲染直接 map。 */
  blocks: RoundBlock[]
  /** 派生：所有 activity 块拍平（分组后）。 */
  activities: Activity[]
  /** 派生：`final` 文本块的 content / range，无则 '' / null。 */
  result: string
  resultRange: TurnRange | null
  errors: RoundError[]
}
```

`Activity` 联合移除 `text` 分支：`thinking | tool | tool_group | status`。

### 2.1 fold 算法（替换现有 case 'text' / 'thinking' 分支）

每轮内维护：

- `currentActivity: ActivityBlock | null` —— 正在累积的过程块（对象先 push 进 `blocks`，再往里追加，和今天 `current` 的 invariant 一致）。
- `currentText: TextBlock | null` —— 正在累积的文本块（同上）。
- `statusIndices: Map<ActivityBlock, number[]>` —— 每个 activity 块内 status 行的位置（丢弃时按块过滤）。

逐项：

| item | 动作 |
|---|---|
| `thinking` | `currentText = null`；`currentActivity ??= newBlock()`；块内末尾若是 thinking 则续接，否则新 push 一个 thinking activity |
| `tool` | `currentText = null`；`currentActivity ??= newBlock()`；push tool activity |
| `status` | **不打断** `currentText`（流级事件）；`currentActivity ??= newBlock()`；记 statusIndices，push status activity |
| `text` | `currentActivity = null`；`final = i > lastToolIndex`；若 `currentText` 存在且 `currentText.final === final` → 续接（无分隔符）+ extendRange；否则新 push `TextBlock` |
| `error` | 抽进 `errors`（顺序）；**不打断**任何合并 |
| `user` | 已分桶，不可达 |

> 为什么 `status` 归到 activity 块而不是单独成块：status 只是 fallback，几乎总被丢弃；挂在相邻的活动块上，丢弃逻辑（12-02）原样复用，`hasRealWork` 判断按「该块去掉 status 后是否还有 activity」+「本轮是否有 result / 文本块」来做。

块内 thinking 续接规则与今天一致：块末尾 activity 是 thinking → `content += delta`；否则新 push。块边界本身已经天然隔开（文本块两边是不同 activity 块），所以不再需要「text 打断 thinking 合并」的显式处理。

### 2.2 轮末处理（顺序固定）

1. **status 丢弃**：`roundHasWork = 任一 activity 块去掉 status 后还有 activity || 任一文本块非空`；`trailingAndRunning = running && isLastRound`。当 `roundHasWork || trailingAndRunning` → 每个有 status 行的块过滤掉其 status 行。
   **丢弃后剪除变空的 activity 块**（实现阶段补充，reviewer 已验证无副作用）：prune 条件是「status 过滤后 `activities.length === 0`」，所以只可能剪掉原本仅含 status 的块；文本块永不剪。不剪的后果：running 尾轮 `[status running]` 的 `blocks.length` 为 1 而非 0，`nodeKey` 会把一个渲染为 null 的块计为结构边界；`[status, text A]` 会留下一个空 `ActivityRollup`。「保留 status 的空轮」走 `roundHasWork=false && !trailingAndRunning` 分支，prune 根本不执行，不受影响。
2. **分组**：对每个 activity 块单独 `groupConsecutiveTools(block.activities)`——不跨文本块（文本块本身就是分隔符）。
3. **派生**：`activities = blocks.filter(activity).flatMap(b => b.activities)`；`finalBlock = 最后一个 kind==='text' && final 的块`（倒序循环，不用 `Array.prototype.findLast`——tsconfig lib 是 ES2022，没有 ES2023 的 `findLast`）；`result = finalBlock?.content ?? ''`，`resultRange = finalBlock?.range ?? null`。

> `result` 在 fold 期间也需即时可读吗？不需要——只有轮末派生一次。`ConversationView` 读 `last.result` 也是轮末之后的对象。

### 2.3 `promptOnlySegment`

```ts
{ user: {…}, blocks: [], activities: [], result: '', resultRange: null, errors: [] }
```

## 3. 渲染（`MessageStream.tsx`）

```tsx
function RoundSegmentView({ segment, streaming }) {
  return (
    <div data-round className="flex flex-col gap-1">
      {user bubble}
      {segment.blocks.map((block, i) =>
        block.kind === 'activity' ? (
          <ActivityRollup key={`a-${block.activities[0]?.id ?? i}`} activities={block.activities} />
        ) : (
          <AssistantBlock key={`t-${block.range.firstSeq}`} content={block.content} range={block.range}
                          streaming={streaming && block.final} />
        )
      )}
      {errors}
    </div>
  )
}
```

- `AssistantBlock` = 今天 result 的容器（`message-item group py-1.5` + hover 戳 + `<Markdown>`），`data-turn="assistant"`，中间文本与最终回复完全同样式（D3）。
- `RoundSegmentsView` 的 `streaming` 下发条件保持「最后一轮 && `segment.result !== ''`」，块内再 `&& block.final`——因为每轮至多一个 `final` 块，等价于 D5。
- React key：activity 块用首条 activity 的 id（tool 用 call_id 稳定 id，和 `ToolGroupRow` 保状态的思路一致，避免流式中 remount 丢展开态）；文本块用 `range.firstSeq`。`layoutRounds` 每次 messages 变都重建对象，key 稳定性是保住用户手动展开态的唯一手段。
- **中间文本块降级时的 key 问题**：`[text A(final) → tool → ]` 这一帧 A 的 key 是 `t-2`，下一帧仍是 `t-2`，只是 `final` 翻成 false，光标消失——DOM 节点保留，用户正在选中的文字不丢。

## 4. `ActivityRollup.tsx`

- `ICONS` 去掉 `text`；`IconChat` 从导入移除（`App.tsx` 仍用它做导航图标，不受影响）。
- `summarizeForList(content)` 保留给 `status`；新增导出 `thinkingSummary(content)`：

```ts
export function thinkingSummary(content: string): string {
  const lines = content.split('\n')
  for (let i = lines.length - 1; i >= 0; i--) {
    const line = lines[i].trim()
    if (line !== '') return truncate(line, 60)
  }
  return ''
}
```

- 展开态 `thinking` 仍渲染 `activity.content` 全文（pre-wrap）。
- `ActivityRow` 的 switch 收窄为 `tool | status | thinking`，exhaustive default 不变。

## 5. `ConversationView.tsx`

- `nodeKey: \`${rounds.length}:${last.blocks.length}:${last.result !== '' ? 1 : 0}\``。`blocks.length` 是结构边界（新文本块 / 新过程块），与今天「新 activity = 边界」语义一致且更准：今天中间文本进活动列表，新文本段会计数；改后它变成新文本块，同样计数。

## 6. 测试设计

| 文件 | 变更 |
|---|---|
| `round-layout.test.ts` | `acts(round)` 改为读 `round.activities`（派生字段，值不变）；文本相关断言改读 `round.blocks`；新增 AC2 / AC3 用例 |
| `MessageStream.test.tsx` | 「intermediate text in activity list」反转为 AC4；15 条窗口用例改为交替 thinking/tool（或 thinking + 单 tool）；新增 AC1 thinking 尾行、AC5 光标 |
| `ConversationView.test.tsx` / `RunBlock.test.tsx` / `App.test.tsx` | 预期不改；跑一遍确认 |

断言选择器约定（规范沿用）：列表行用 `[data-activity-list] > ol > [data-activity]`（直接子级，jsdom 的 `<details>` 关闭态内容仍在 DOM）。

## 7. 权衡与回滚

- **为何 `blocks` 而非 `intermediate[]`**：时间顺序天然正确、渲染零重建逻辑、测试断言直观（prd D4 已定）。
- **派生字段保留**：`ConversationView`（`last.result`）、`MessageStream`（`segment.result !== ''`）与全部既有断言不改；代价是 `RoundSegment` 有冗余，但它是只读派生、单一来源（`layoutRounds`），没有漂移风险。
- **中间文本与 result 同样式**（D3）：一轮多段文本时不突出最终答案——用户明确接受；若日后要区分，只需在 `AssistantBlock` 上按 `block.final` 加类，一处改动。
- **回滚**：四个文件均为渲染层纯函数 / 组件，git revert 即可；无数据迁移、无协议变更、无持久化状态。
