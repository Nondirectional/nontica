# 设计：活动聚合组件 + 结果 Markdown 分离

对应 `prd.md`（R1–R5 / AC1–AC6）。

## 1. 目标与边界

把「一轮内的过程内容」与「最终回复」在渲染层分开：

```
一轮（task segment）
├─ user 气泡（steer 开新段）
├─ ActivityRollup（执行过程：thinking / tool / 中间 text / status）
│    折叠=最新 15 条 + 共 N 条 + 展开全部/收起；条目可点开详情
├─ 结果块 = 最后一个工具调用之后的 text（Markdown，streaming 光标）
└─ 错误行（danger，不进 15 条窗口）
```

不做：daemon 粒度、store/协议变更、逐 delta 自动跟随（粒度对等，见 PRD Out of Scope）。

## 2. 数据流

```
Message[]（seq 升序，store/REST 提供）
  └─ layoutRounds(messages) → RoundSegment[]        ← 新纯函数 round-layout.ts
       RoundSegment { user, activities, result, resultRange, errors }
  └─ TaskTranscriptView({ messages, streaming })     ← MessageStream.tsx 导出
       ├─ UserBubble（沿用）
       ├─ ActivityRollup({ activities })             ← 新组件
       ├─ Markdown({ content: result, streaming })   ← 沿用
       └─ ErrorLine（沿用 SystemLine 的 error 分支样式）
```

`groupTurns`（transcript.ts）被 `layoutRounds` 取代：两者的折叠规则同源（连续同 kind 合并、tool 硬分隔、user 切段），差异仅在输出形状——`Turn[]` 平铺 vs `{activities, result}` 分离。`pairToolCalls` 原样复用（无序配对是它存在的意义）。

## 3. `round-layout.ts`

```ts
import type { Message } from '../../../../shared/protocol'
import { pairToolCalls, toolCallSummary } from './pair-tool-calls'
import type { StreamItem } from './pair-tool-calls'

export interface TurnRange { firstSeq: number; lastSeq: number; firstAt?: string; lastAt?: string }

export type Activity =
  | { kind: 'thinking'; id: string; content: string; range: TurnRange }
  | { kind: 'text'; id: string; content: string; range: TurnRange }
  | { kind: 'tool'; id: string; tool: string | null; summary: string; use: Message | null; result: Message | null }
  | { kind: 'status'; id: string; content: string; range: TurnRange }

export interface RoundError { id: string; content: string; range: TurnRange }

export interface RoundSegment {
  user: { content: string; range: TurnRange } | null
  activities: Activity[]
  result: string
  resultRange: TurnRange | null
  errors: RoundError[]
}
```

算法（对一段——两条 user 行之间——的 `Message[]`）：

1. `items = pairToolCalls(messages)`（一次全量，保持无序配对）。
2. 单遍折叠，维护：
   - `current: { kind: 'thinking'|'text', content, range } | null`（同 kind 才续，异 kind 先 flush——与 groupTurns 的 assistant 段不同，这里不把 text/thinking 混合，因为活动列表要分图标）。
   - `lastToolIndex`：最后一个 `tool` 项的位置。
   - `resultParts: string[]` / `resultRange`：`lastToolIndex` 之后的 text 直连。
   - `errors`：error 项按顺序抽出；`status` 项 → status 活动。
3. 遇到 `tool` 项：flush current → push tool 活动 → 更新 `lastToolIndex`；**其后**的 text 不再进活动，而是 append 到 `resultParts`。
4. 段切分：`user` 项 flush 全部并开新段；首段可能无 user（历史任务，E4 降级 → `user: null`）。
5. 工具活动在构造时就调用 `toolCallSummary(tool, use?.input)`（摘要纯函数，避免渲染层重复计算）。

边界规则（与 D4 对齐）：

- 纯文字轮（无 tool）：全部 text 进 result → `result !== ''`，`activities` 可能为空（组件返回 null）。
- 结果之后的 error：仍从流中抽出进 `errors`（渲染在结果下方）。
- text 段内出现 error：error 抽出、text 继续（error 不打断 text 连续性——错误行是流级事件，不是内容分隔符；同 groupTurns 对 system 的硬分隔行为保持一致*）。

> *实施注意：groupTurns 里 system 是硬分隔（flush assistant）。本设计里 status/error 是**流级事件**，status 保留在活动流、error 抽到 errors；都**不**打断 text 连续合并。理由：结果块的判定只锚定「最后一个 tool 之后」，system/error 不改变这个锚点；硬分隔反而会把一段连续 delta 切碎。

- `promptOnlySegment(taskId, prompt)`：返回 `[{ user: { content: prompt, range: { firstSeq: 0, lastSeq: 0 } }, activities: [], result: '', resultRange: null, errors: [] }]`（ConversationView 队列轮回退，替代内联字面量）。

## 4. `ActivityRollup.tsx`

```
ActivityRollup({ activities }: { activities: Activity[] })
├─ activities.length === 0 → null
├─ 头部：图标 IconPipeline + 「执行过程 · 共 N 条」（N = activities.length）
│    N > 15 → 右侧 Button ghost sm 「展开全部」/「收起」（local useState）
├─ <ol data-activity-list>（展开态全部，折叠态 slice(-15)）
│    └─ ActivityRow × N（memo，areActivitiesEqual：kind/content/use===/result===/summary===）
│         head：图标（分 kind 查表）+ 摘要单行（truncate）
│         body（Disclosure 展开）：thinking/text → pre-wrap 全文；tool → ToolDetail
└─ ToolDetail：INPUT（JsonView）+ OUTPUT（output pre / JsonView(input) fallback / 已截断 / 无结果 / 无调用）
```

- `ACTIVITY_WINDOW = 15` 模块常量；展开态用 `<details open>` 语义（Disclosure 受控模式 `open` + `onOpenChange`，`variant="plain"`）。
- 图标查表：`thinking → IconBrain`、`tool → IconPipeline`、`text → IconChat`、`status → IconInfo`（错误行不走这里）。
- 头部折叠/展开按钮是 `Button`（不嵌套在 summary 里，放在头部行右侧）。
- 摘要：`单行化(content)` = 按空白压成单空格 + `truncate(_, 60)`（pair-tool-calls 已导出 `truncate`）；status 用原文单行化。
- 每行外层保留 `message-item` class（content-visibility）与 `data-activity` 属性。

## 5. `MessageStream.tsx` / `TaskTranscriptView`

- `TaskTranscriptView({ messages, streaming })`：`layoutRounds(messages)` → 段列表；每段：
  ```tsx
  <div data-segment key={seg.user?.range.firstSeq ?? 0}>
    {seg.user ? <UserBubble …/> : null}
    <ActivityRollup activities={seg.activities} />
    {seg.result !== '' ? (
      <div className="message-item …" data-turn="assistant">
        {hoverStamp(seg.resultRange)}
        <Markdown content={seg.result} streaming={…} />
      </div>
    ) : null}
    {seg.errors.map(e => <ErrorLine …/>)}
  </div>
  ```
- 光标：`streaming && 是最后一段 && result !== ''` → `Markdown streaming`；结果为空（工具/思考进行中）无光标（TaskDetail 现测试「最后是 tool 行则无光标」语义延续）。
- `MessageStream`（外壳）保留：窗口 slice、autoScroll、加载更多、回到底部、`暂无消息`；核心渲染委托给 `TaskTranscriptView`。
- memo：`TaskTranscriptView` 每段 memo（`RoundSegmentView`，比较 `user?.content === … && activities === …（引用）&& result === … && errors === …`）——`layoutRounds` 每次返回新数组/新对象，段级 memo 只对**内容浅比较**有效：历史段引用每次都变 → memo 失效。因此 `layoutRounds` 结果整体包在 `useMemo(messages)`（调用方 `useMemo` 已有），段组件不做深度 memo，改为整列表 `memo(TaskTranscriptView, prev.messages === next.messages)`——messages 引用不变（store 缓存）时跳过整树。流式期间最后一个 delta 到来 → `appendMessages` → `messages` 新引用 → 全列表重算（段数 ≤ steer 数，开销可控；`Markdown`/`ActivityRow` 自身 memo 兜底）。
- `TurnView` / `areTurnsEqual` / `SystemLine` / `AssistantTurnBody` 删除；`UserBubble`、`ToolOutput`（改名 `ToolDetail` 的内容部分）保留迁移。

## 6. ConversationView 接入

- replay 轮：`nodes: grouped.map(t => <TurnView …>)` → `nodes: [<TaskTranscriptView key={turn.task_id} messages={turn.messages} streaming={false} />]`（一段结构，`li` 外壳/failed 提示不动）。
- 直播轮：`<TaskTranscriptView messages={liveMessages} streaming={…} />`；`groupTurns(liveMessages).length === 0` 的回退改为 `promptOnlySegment(activeId, active.prompt)`。
- `lastNodeKey = \`${taskId}:${末段活动条数}:${result 非空 ? 1 : 0}\``（原 `nodes.length` 现恒为 1）。
- `TurnView` / `groupTurns` import 删除；`StitchedTurn.nodes` 结构简化。

## 7. 测试矩阵

### round-layout.test.ts（新）

| 用例 | 断言 |
|---|---|
| user 切段 | 2 段，各自 user.content |
| 无 user 前导 | 1 段 `user: null`，其余正常 |
| 连续 thinking 合并 | 1 个 thinking 活动，content 直连 |
| 连续 text（无 tool） | activities 空、result 直连 |
| thinking 与 text 交替 | 各自独立活动（不混合） |
| tool 硬分隔 | 前后 text：前进活动、后进 result |
| 多轮 tool | 每次 tool 后 text 重置 result（直连同一结果串？——最后 tool 之后全部 text 拼接） |
| error 抽取 | errors 数组、顺序保留、不出现在 activities/result |
| error 不打断 text | text-error-text → 1 个 text 活动或结果直连 |
| status 活动 | status 在 activities |
| 空输入 | `[]` |
| 无序 tool 配对 | result 先到仍配对成一个活动 |
| range 追踪 | 活动/结果的 firstSeq/lastSeq/lastAt |

### MessageStream.test.tsx（重写）

折叠窗口 15、展开全部/收起、`data-activity` 四类、工具详情展开（INPUT/OUTPUT/已截断/无结果）、结果 markdown 分离（中间文字不在 `.markdown-body`）、光标条件（最后一段非空 result && streaming；结果空无光标）、错误行独立渲染、user 气泡保留、暂无消息、加载更多。

### ConversationView.test.tsx

fixture `'assistant'` → `'text'`；「正在想」断言走 `.markdown-body`；队列轮回退气泡不变。

### App.test.tsx

user 气泡 → 结果 markdown 路径（断言 `.markdown-body` 内文本）。

## 8. 风险与对策

| 风险 | 对策 |
|---|---|
| `data-turn="assistant"/"tool"/"system"` 选择器被外部依赖 | 全仓 rg 确认仅测试使用；测试同步重写 |
| ConversationView lastNodeKey 语义变化 | design §6 明确新 key；测试断言跟随行为（jsdom 无布局，仅断言不回归） |
| 15 条窗口把用户想看的错误滚掉 | 错误行独立渲染（D4），AC4 锁定 |
| 展开 500+ 条活动时渲染压力 | `message-item` content-visibility 已有；真机验收观察，超限再考虑展开也分页（out of scope） |
| jsdom 无 CSS，`details open` 断言手法 | 沿用现有 `hasAttribute('open')` |

## 9. 回滚

纯 renderer 改动，revert `round-layout.ts` / `ActivityRollup.tsx` / `MessageStream.tsx` / `ConversationView.tsx` + 测试即可；无协议/DB 依赖。
