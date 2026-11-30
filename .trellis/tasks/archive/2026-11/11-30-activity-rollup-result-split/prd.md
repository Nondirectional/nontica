# 对话流/任务详情：活动聚合组件 + 结果 Markdown 分离

## Goal

一轮对话内 agent 的思考/工具调用/中间文字聚合为「执行过程」活动列表（默认只显示最新 15 条、分类图标、可展开全部、条目可点开详情），最终 assistant 回复从聚合中分离出来用 Markdown 渲染；错误行独立渲染不被窗口滚掉。对话页 ConversationView 与任务详情 MessageStream 两处都改（含 IssueDetail 的 run 消息流，复用同一组件）。

## Background（已核实）

- 现渲染链（11-27-chat-transcript 建立）：`Message[]`（daemon 每 pi delta 一行，`internal/agent/pi.go`）→ `pairToolCalls`（call_id 无序配对 tool_use/tool_result，`features/tasks/pair-tool-calls.ts`）→ `groupTurns`（连续 text/thinking 归并为 assistant 段，`features/tasks/transcript.ts`）→ `MessageStream.tsx` `TurnView`（user 气泡 / assistant 段+思考 Disclosure / `ToolRow` / 系统行平铺）。长任务 thinking×N + tool×N + 中间 text 全部平铺，最终回复被大量过程内容淹没。
- 归并只在渲染层做（E1 决策），store/协议/DB 保持 chunk 粒度；本任务延续。
- `MessageStream` 被 `TaskDetail.tsx:334`、`IssueDetail.tsx:145` 使用；`TurnView`+`groupTurns` 被 `ConversationView.tsx` 复用（每轮 = 一个 task，直播轮用 `useMessages(activeId)`，replay 轮来自 REST）。
- kit（`@non/ui`，llms.txt 已核对）具备所需全部图标与组件：`IconBrain`（思考）、`IconPipeline`（工具）、`IconChat`（文字）、`IconInfo`（状态）、`IconAlertTriangle`（错误）、`Disclosure`（受控/非受控均可，plain/card 变体）、`JsonView`、`Badge`。无需改 kit。
- 结果区渲染复用 `features/tasks/Markdown.tsx`（shiki，`streaming` 光标）。
- 实际 wire 消息类型只有 `user / text / thinking / tool_use / tool_result / status / error`（`internal/agent/agent.go:24-32`）；`ConversationView.test.tsx` fixture 用的 `type: 'assistant'` 是测试笔误（现被降级为 status 渲染），本次一并改为 `'text'`。
- ConversationView 直播轮的滚动跟随（`useStickToBottom` deps `[turns.length, lastNodeKey]`）只在结构边界（新 turn 出现）触发重贴底；结果文本逐 delta 增长本来就不触发跟随（现状限制，非本次引入）。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | 两处都改：ConversationView + MessageStream（TaskDetail/IssueDetail 随组件自动生效） | 已确认 |
| D2 | 活动列表折叠时只显示最新 15 条 + 顶部「共 N 条 · 展开全部」入口；展开显示全部、可收起 | 已确认 |
| D3 | 活动条目分类图标：思考 IconBrain / 工具 IconPipeline / 文字 IconChat / 状态 IconInfo / 错误 IconAlertTriangle；每条 = 图标 + 单行摘要，可点开详情（思考全文 / 工具 INPUT/OUTPUT，复用 ToolRow 的 Disclosure 模式） | 已确认 |
| D4 | 结果块 = 该轮最后一个工具调用之后的所有 text（拼接语义同 groupTurns：无分隔符直连，段内 delta 本是原文切片）；纯文字轮整段即结果；user（steer）消息开启新段；运行中实时 Markdown 渲染、其后出现新事件时当前文字段折叠进活动列表。**错误行不进活动列表**：从段中抽出，在结果块下方单独渲染（danger 样式），保证失败原因不被 15 条窗口滚掉 | 已确认 |
| D5 | 新组件 `features/tasks/ActivityRollup.tsx` + 纯函数 `features/tasks/round-layout.ts`（兄弟 `.ts` 单测）；`transcript.ts`（groupTurns）被取代并删除 | 沿用既有约定 |

## Requirements

### R1 纯函数拆分 `round-layout.ts`

- `layoutRounds(messages: Message[]): RoundSegment[]`：输入 seq 升序（store 保证），按 `user` 行切分成段；每段 `{ user, activities, result, resultRange, errors }`。
- 段内：先 `pairToolCalls`（复用现有无序配对），再折叠流：连续同 kind 的 thinking / text 各自合并为一个活动条目（内容无分隔符直连，延续 E1）；`tool_use`+`tool_result` 对 = 一个工具活动；status = 状态活动；error 抽出进 `errors`（顺序保留）。
- 结果 = 最后一个工具活动之后的全部 text 直连；其后无 text 则 result 为 `''`；段内首个 user 行缺失（历史无 user 消息，E4 降级）→ `user: null`，其余照常。
- 每个活动条目与结果保留 `TurnRange`（首末 seq / created_at，hover 时间戳层沿用）。
- `promptOnlySegment(taskId, prompt)` 帮助函数：ConversationView 队列轮回退用。

### R2 活动聚合组件 `ActivityRollup.tsx`

- 折叠态：仅最新 15 条（`ACTIVITY_WINDOW = 15`）；`> 15` 时头部行「执行过程 · 共 N 条」+ `展开全部`（ghost sm 按钮），展开后可 `收起`；`≤ 15` 只显示头部计数不带按钮；activities 为空返回 null。
- 每条活动：`data-activity="thinking|tool|text|status"` + 分类图标 + 单行摘要（思考/文字：压成单行截 60 字；工具：复用 `toolCallSummary`；状态：原文）。
- 条目可点开（D3）：思考/文字 → 全文 `whitespace-pre-wrap`；工具 → 复用 `ToolRow` 的 INPUT/OUTPUT 展开内容（`JsonView` / output pre / `已截断` / `无结果` / `无调用` 徽章语义保留）。

### R3 `MessageStream` 按段渲染

- 每段渲染顺序：user 气泡（右对齐，`data-turn="user"`、`data-testid="user-bubble"` 保留）→ `ActivityRollup` → 结果块（`Markdown`，非空才渲染，带 hover seq 戳与 `message-item` c-v）→ 错误行（danger + IconAlertTriangle，`data-activity="error"`）。
- `streaming` 光标：仅当 `streaming && 最后一段 && result !== ''`；结果为空（工具/思考进行中）无光标（与现状「最后是 tool 行则无光标」语义一致）。
- 保留：500 条消息窗口 + 加载更多、手写 autoScroll 钉底（无 deps 的 `useLayoutEffect`，每 delta 重钉）、上滚暂停 80px、回到底部、`.message-item` content-visibility。
- 导出 `TaskTranscriptView({ messages, streaming })`（段列表渲染器，含 memo 段级比较）供 ConversationView 复用；`MessageStream` 内部也用它。
- 删除 `transcript.ts` / `transcript.test.ts`（`TurnRange` 移入 `round-layout.ts`）；`pair-tool-calls.ts` 保留。

### R4 `ConversationView` 接入

- 每个 replay 轮 / 直播轮渲染 `TaskTranscriptView`（replay 轮 `streaming={false}`；直播轮 `streaming={active?.status === 'running' && liveMessages.length > 0}`）；直播轮无消息行时回退 `promptOnlySegment` 合成 user 气泡。
- `li[data-turn-status]`、failed/cancelled 提示行、409 busy、加载更早消息等既有行为不动。
- `lastNodeKey` 增强：`${taskId}:${段数}:${末段活动条数}:${result 非空}` —— 直播轮活动条数变化（结构边界）时重贴底，保持与今天「结构边界重贴底」的粒度一致。

### R5 测试与规范

- 新 `round-layout.test.ts`（≥13 用例，见 design §6）；重写 `MessageStream.test.tsx` 断言（聚合窗口/图标/详情展开/结果分离/光标条件/错误行）；`ConversationView.test.tsx` fixture `type: 'assistant'` → `'text'` 并断言结果渲染；`App.test.tsx` user 气泡路径适配（断言结果 markdown）。
- 质量门：`pnpm -C desktop exec tsc --noEmit` 0 错误、`pnpm -C desktop test` 全绿。
- 完工后用 trellis-update-spec 重写 `component-guidelines.md`「Message stream」节。

## Acceptance Criteria

- [x] AC1 拆分正确：`round-layout.test.ts` 全绿——user 切段、steer 新段、连续 thinking/text 合并、tool 硬分隔（前 text 进活动、后 text 进结果）、纯文字轮整段为结果、错误抽取保序、无 user 前导段降级、空输入、无序 tool 配对、range 追踪。
- [x] AC2 聚合窗口：>15 条时折叠显示最新 15 条 + 「共 N 条」+ 展开全部/收起；≤15 无按钮；空活动不渲染组件。
- [x] AC3 图标与详情：四类 `data-activity` 各自图标；点工具条目见 INPUT/OUTPUT（含 `已截断`/`无结果` 徽章）；点思考/文字条目见全文。
- [x] AC4 结果与错误：中间文字只出现在活动列表（不在 `.markdown-body`），最终回复渲染为 `.markdown-body`；光标仅出现于最后一段非空结果且 running；错误行在结果下方 danger 样式且不在 15 条窗口内。
- [x] AC5 两处接入：任务详情（含 IssueDetail run 流）与对话页 replay/直播轮均为「气泡 → 执行过程 → 结果」结构；直播轮队列回退气泡、失败提示、busy/409 行为不回归。
- [x] AC6 质量门：tsc 0 错误、vitest 全绿；无新增 `ipcRenderer`；UI 文案简体中文。

## Out of Scope

- 结果文本逐 delta 增长时的自动跟随（现状即不跟随，保持粒度对等；已记为已知限制）。
- daemon 上报粒度 / store / 协议 / DB 变更；kit 新组件；虚拟列表。
- 回放分页（11-30-fix-conversation-replay-truncation 并行任务覆盖）。

## Notes

- 复杂任务：design.md + implement.md 已就绪（同目录）。
