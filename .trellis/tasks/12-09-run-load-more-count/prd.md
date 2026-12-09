# Run 转录「加载更多」计数失真：thinking 增量采集端合并 + 前端按轮计数

## Goal

issue 运行详情（`RunBlock` → `MessageStream`）顶部的「加载更多（前 N 条）」里，N 动辄数千。根因是 N 统计的是 `task_message` 原始行数，而 thinking 流式增量在采集端**逐 delta 落一行**，几千行在界面上只对应一两个「执行过程」块——数字本身没算错，是**计数单位与用户可见单元不一致**。

目标：
1. **治本（A）**：采集端对 pi `thinking_delta` 按行缓冲后再入库，思考行数从「每 delta 一行」降到「每行一行动」，DB 行数 / replay 流量下降 1~2 个数量级，同时保留流式期间 thinking 摘要跟随最新行的体验。
2. **治标 + 兼容存量（B）**：`MessageStream` 的隐藏计数与窗口步进按**对话轮（round）**计算，文案不再暴露原始行数，一轮不再被窗口拦腰截断；历史碎片数据无需迁移即可正确显示。

## Background（已核实）

### 数据链路

| 环节 | 位置 | 现状 |
|---|---|---|
| 采集 | `internal/agent/pi.go:493-501` | `text_delta` 经 `drainPiTextBuffer`（剥离 tool-call markup，不合并）；`thinking_delta` **每个 delta 直接 `trySend(Message{Type: MessageThinking})`**，无任何缓冲 |
| 上报 | `internal/daemon/daemon.go:972-1045` `consumeSession` | 每条 `agent.Message` 分配一个 `seq`、`taskMessageFromAgent` → 批量（`taskMessageFlushSize = 64`）`ReportTaskMessages` |
| 入库 | `internal/handler/daemon.go:493-574` → `CreateTaskMessages`（`pkg/db/queries/task_message.sql`） | 逐行 INSERT，`ON CONFLICT (id) DO NOTHING`，RETURNING 行通过 `ui:messages` 推送；append-only，无更新路径 |
| 回放 | `handleUISubscribe`（`internal/handler/ui_ws.go:159`）→ `ListTaskMessages`（seq > after_seq，**全量无上限**）；conversation 走 `ListTaskMessagesDesc` 分页（`conversationReplayLimit = 5000` 行） | 同样按行计数 |
| 前端窗口 | `desktop/src/renderer/src/features/tasks/MessageStream.tsx:24,184-191,225-234` | `WINDOW_STEP = 500`，`visible = messages.slice(len - visibleCount)`，`hiddenCount = messages.length - visible.length`，按钮文案 `加载更多（前 {hiddenCount} 条）`；窗口按**消息数**切，可把一轮拦腰截断 |
| 前端归并 | `features/tasks/round-layout.ts:249-272` | 连续 thinking 行合并为 **1 个** thinking activity（`last.content += …`，无分隔符直连） |
| 活动计数 | `features/tasks/ActivityRollup.tsx:73` | 「执行过程 · 共 N 条」N = 合并后的 activity 数（`tool_group` 算 1 条），度量的是「这段里有几个步骤」 |

### pi RPC 协议（`pi-coding-agent/docs/json.md`）

- `message_update.assistantMessageEvent` 有：`thinking_start {contentIndex}`、`thinking_delta {contentIndex, delta}`、**`thinking_end {contentIndex, content}`（`content` 是权威完整内容）**；text 同理有 `text_end`。`contentIndex` 标识内容块。
- `pi.go` 目前对 `thinking_start` / `thinking_end` / `text_end` / `message_end` **全部不处理**；`piAssistantMessageEvent` 结构体（`pi.go:838-841`）只有 `Type` / `Delta` 两个字段。
- `turn_start`（`pi.go:482-486`）会 `textBuffer.Reset()`；`output.Reset()`。流末 `flushPiTextBuffer`（`pi.go:621`）。
- 一个 assistant message 可含多个 thinking / text 块；`turn_start` / `turn_end` 包住一轮。

### 既有 spec 约束（本任务需修订）

- `.trellis/spec/backend/quality-guidelines.md:77`：「`text` / `thinking` (one `Message` **per pi delta** — the renderer's `round-layout.ts` re-groups them; **do not buffer here, that would kill streaming**)」。该规则为 `text`（最终回复打字机效果）而立，thinking 被一并带入——D1 起修订为：`text` 仍逐 delta；`thinking` 按行缓冲。
- `.trellis/spec/frontend/component-guidelines.md:30`（E1）：归并只在渲染层，store / 协议 / DB 保持 chunk 粒度——**协议 / DB 不变**，采集粒度变，E1 的「渲染层归并」部分不变。
- `.trellis/spec/frontend/component-guidelines.md:37`：「only the latest 500 **messages** render, older ones load on demand」→ 改为按轮。

### 影响面

- `thinking` 行的消费方只有渲染层：`pair-tool-calls.ts:72`、`round-layout.ts:249`、`ActivityRollup.tsx:112`。后端 / SQL / CLI（`task.go` follow、`conversation.go`）均不按 `type = 'thinking'` 过滤（`ListTaskTextMessages` 只取 `text`）。合并后每行 content 自带 `\n` 结尾，`round-layout` 无分隔符直连 → 拼接结果与今天一致。
- `MessageStream` 的使用方：`RunBlock`（issue 运行详情）。`ConversationView` 用的是 `RoundSegmentsView` / `TaskTranscriptView`，**不经过** 500 行窗口（有自己的「加载更早消息」replay 分页，按 turn 分页、不显示行数）。
- `thinkingSummary`（`ActivityRollup.tsx:46`）取**最后一个非空行**：流式期间每到达一个 `\n` 就有新行入库 → 摘要跟随，体验保留。
- 现有测试：`MessageStream.test.tsx:394-412`「shows 加载更多 when the backlog exceeds the window」用 501 条 thinking 断言「前 2 条」，改动后必须调整。`pi.go` 事件 switch 内联、无法从单测喂事件，既有模式是**读源码的 guard 测试**（`TestPiAgentStartForwardsNoMessage`，`pi_test.go:243`）与 fake pi 脚本端到端（`TestPiExecuteEnvIsolation`，`pi_test.go:517`，经 `ExecutablePath`）。
- 工作区现有 43 个未提交改动（12-08 Agent 项目绑定进行中），本任务文件与其不重叠；提交时只 add 本任务文件。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | 采集端切分策略 = **A2**：流式期间按 `\n` 缓冲 thinking delta，每满一行发一条 `Message`（行内容含结尾 `\n`，与渲染层无分隔符直连兼容）；单行超过上限（`piThinkingLineMaxBytes = 8192`，对齐 `toolOutputPreviewLimit`）时强制切发，防止无换行的超长思考撑爆内存 / 单行入库；`thinking_end` 时 flush 残余；`text` 行为完全不变 | 已确认（用户 12-09「A2」） |
| D2 | `thinking_end` 的权威 `content` **不做对账/替换**（B1）：只用于触发 flush；已发出的行不比较、不覆盖。理由：`task_message` append-only 无更新路径；引入替换需新协议字段 + 渲染层去重，收益仅覆盖「流式 delta 与最终内容不一致」的罕见情况；与 `text_end` 今天被忽略、`Result.Output` 另存权威副本的取舍对称 | 自主决策（用户 12-09 授权） |
| D3 | 前端计数与窗口单位 = **对话轮（round）**：`hiddenCount` = 被窗口裁掉的完整轮数；窗口按轮边界切（以轮的首条消息 seq 为界，永不截断一轮）；步进 = 每次多显示 `WINDOW_STEP_ROUNDS = 50` 轮；文案「加载更早的 N 轮」。理由：用户感知单位是「问 → 答」而非行；issue 的 run 常是 1~3 轮 + 数千行，按轮计数后 N 通常为 0~个位数 | 自主决策 |
| D4 | 「执行过程 · 共 N 条」**保持现状**（合并后的 activity 条数）。它回答「这段过程有几个步骤」，语义正确，与本任务的「加载更多」问题无关；只改「加载更多」的文案与计数 | 自主决策 |
| D5 | A 方案测试策略：把行缓冲抽成纯函数 `drainPiThinkingLines(buf *strings.Builder, delta string) []string` + `flushPiThinkingLines(buf) []string`（新文件 `internal/agent/pi_thinking.go`），表驱动单测；`pi.go` 事件 switch 的接线用**源码 guard 测试**钉住（`thinking_delta` 分支不得再直接 `trySend`）；端到端由现有 `NONTICA_PI_INTEGRATION` 门控测试覆盖，不新增 fake-pi 脚本 | 自主决策 |
| D6 | 首屏窗口 = 最新 `WINDOW_STEP_ROUNDS` 轮（不是全部）。存量碎片数据下，一轮可能有数千行，首屏全量渲染会卡；按轮窗口后每轮内部仍可能很重，但这是既有已知限制（`component-guidelines.md:37`「no virtual list yet」），本任务不解决 | 自主决策 |

## Requirements

### R1 采集端 thinking 按行缓冲（`internal/agent/`，D1 / D2 / D5）

- R1.1 新文件 `internal/agent/pi_thinking.go`：
  - `drainPiThinkingLines(buf *strings.Builder, delta string) []string`：追加 delta；按 `\n` 切分，**每个完整行（含结尾 `\n`）作为一个元素返回**；残余留在 buf；若 buf 超过 `piThinkingLineMaxBytes` 且其中无 `\n`，把 buf 整体作为一个元素强制发出（buf 清空）。
  - `flushPiThinkingLines(buf *strings.Builder) []string`：返回 buf 中残余（非空时），清空 buf。
  - 不做 markup 剥离（thinking 内容不进 `stripPiToolCallMarkup`，与今天一致）。
- R1.2 `pi.go` 事件 switch：
  - `thinking_delta`：`for _, line := range drainPiThinkingLines(&thinkingBuffer, d) { trySend(msgCh, Message{Type: MessageThinking, Content: line}) }`。
  - `thinking_end`：同上用 `flushPiThinkingLines`。
  - `turn_start`：`thinkingBuffer.Reset()` **之前先 flush 并发出**（上一轮的残余不能丢，也不能串到下一轮）；`message_end` / `agent_end` / `error` 不处理。
  - 流末（`pi.go:621` 附近，与 `flushPiTextBuffer` 并列）：flush thinking 残余。
- R1.3 `piAssistantMessageEvent` 不需要新字段（`thinking_end` 的 `content` 不使用）。
- R1.4 `text_delta` 路径、`output` 累积、`Result.Output` 完全不变。

### R2 `MessageStream` 按轮计数与切窗（`features/tasks/MessageStream.tsx`，D3 / D6）

- R2.1 新纯函数（放在 `round-layout.ts` 或新文件 `features/tasks/round-window.ts`）：`roundStarts(messages: Message[]): number[]` —— 每一轮首条消息在 `messages` 中的下标（`type === 'user'` 开新轮；首条非 user 的前导段算一轮，与 `layoutRounds` 的 bucket 规则一致）。
- R2.2 `MessageStream` 状态从 `visibleCount: number`（消息数）改为 `visibleRounds: number`（轮数，初始 `WINDOW_STEP_ROUNDS = 50`）；`visible = messages.slice(roundStarts[len - visibleRounds])`；`hiddenRounds = totalRounds - visibleRounds`。
- R2.3 按钮：`hiddenRounds > 0` 时显示「加载更早的 N 轮」，点击 `visibleRounds += WINDOW_STEP_ROUNDS`。
- R2.4 `taskId` 切换时重置 `visibleRounds` 与 `autoScroll`（既有 effect）。
- R2.5 `data-round` 容器加 `data-round-index`（从 0 起、相对完整 messages）便于测试与调试（可选，若实现成本高可省）。

### R3 测试

- R3.1 `internal/agent/pi_thinking_test.go`（表驱动）：① 单 delta 含 3 行 → 3 个元素、各带 `\n`；② delta 边界切断一行（`"abc"` + `"def\n"`）→ 第一次无输出、第二次 1 个元素 `"abcdef\n"`；③ `\r\n` 行尾 → 元素含 `\r\n`（不特殊处理，渲染层 `split('\n')` + `trim` 已兼容）；④ 超长无换行 → 达上限时强制发出；⑤ flush 残余 / 空 buf flush 返回空；⑥ 多行拼接后 `strings.Join(lines, "") === 原文`（无损）。
- R3.2 `internal/agent/pi_test.go` 新增源码 guard：`thinking_delta` 分支不得含 `trySend(msgCh, Message{Type: MessageThinking, Content: d})` 这种直发；必须引用 `drainPiThinkingLines`；`thinking_end` 分支必须引用 `flushPiThinkingLines`。
- R3.3 `round-window` 纯函数单测（或并入 `round-layout.test.ts`）：前导无 user 段 / 多轮 / 空数组。
- R3.4 `MessageStream.test.tsx`：
  - 改写「shows 加载更多」用例：构造 51 轮（每轮 user + 若干 thinking）→ 按钮「加载更早的 1 轮」；点击后全部可见、第一轮的 user 气泡在 DOM 中。
  - 新增：一轮内 600 条 thinking（存量碎片模拟）+ 前面 1 轮 → **不出现**「加载更早」（总轮数 2 ≤ 50），证明计数不再被行数放大。
  - 新增：窗口边界不截断轮——50 轮上限时，`visible[0].type === 'user'`（或前导段的 seq 0）。
- R3.5 既有 `MessageStream.test.tsx` 其余用例、`round-layout.test.ts`、`RunBlock.test.tsx`、`IssueDetail.test.tsx` 不回归。

### R4 规范同步（trellis-update-spec）

- R4.1 `backend/quality-guidelines.md:77` Message kinds：改为「`text` one `Message` per pi delta（打字机）；`thinking` **按行缓冲**（`pi_thinking.go` `drainPiThinkingLines`，每行一条，含结尾 `\n`，上限 8 KiB 强制切发，`thinking_end` / `turn_start` / 流末 flush；`thinking_end.content` 刻意不用于对账，D2）」，并说明 12-09 修订原因。
- R4.2 `frontend/component-guidelines.md:30` E1：补一句「采集粒度自 12-09 起 thinking 为每行一条；text 仍逐 delta；渲染层归并规则不变」。
- R4.3 `frontend/component-guidelines.md:37` Long histories：「only the latest 50 **rounds** render … 加载更早的 N 轮 … window cuts on round boundaries (`roundStarts`)」。

## Acceptance Criteria

- [x] AC1（`pi_thinking_test.go`）：输入 delta 序列 `["第一行\n第二", "行\n\n", "第三行"]` → `drain` 依次返回 `["第一行\n"]`、`["第二行\n", "\n"]`、`[]`；`flush` 返回 `["第三行"]`；`Join(all) === "第一行\n第二行\n\n第三行"`。
- [x] AC2（`pi_thinking_test.go`）：连续喂 1 万个 `"x"` 无换行 → 元素长度均 ≤ `piThinkingLineMaxBytes`，且拼接无损。
- [x] AC3（源码 guard）：`pi.go` 的 `thinking_delta` 分支不含对 `MessageThinking` 的直发（必须经 `drainPiThinkingLines`）；`thinking_end` 分支经 `flushPiThinkingLines`；`turn_start` 分支在 `Reset()` 前 flush。
- [x] AC4（`go test ./internal/agent/ -race`）全绿；`go vet ./internal/agent/` 无告警。
- [x] AC5（`roundStarts` 单测）：`[user, thinking×3, user, text]` → `[0, 4]`；`[thinking, user]` → `[0, 1]`；`[]` → `[]`。
- [x] AC6（`MessageStream.test.tsx`）：51 轮 → 按钮文案「加载更早的 1 轮」；点击后 `hiddenRounds === 0`（按钮消失），第一轮 user 气泡可见。
- [x] AC7（`MessageStream.test.tsx`）：2 轮但其中一轮含 600 条 thinking → **无**「加载更早」按钮（行数不再放大计数）。
- [x] AC8（`MessageStream.test.tsx`）：窗口边界按轮切——超过 50 轮时，可见部分首条为该轮的 `user` 行（或前导段 seq 最小者）。
- [x] AC9（质量门）：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿；`go build ./... && go test ./internal/agent/ ./internal/daemon/ -race` 全绿。
- [x] AC10（规范）：R4 三处 spec 已更新，无「500 messages」残留（`rg -n "500 \*\*messages\*\*" .trellis/spec/` 无结果）。
- [ ] AC11（真机，人工清单，无 display 无法自动验证）：① 新跑一个会思考的任务，流式期间 thinking 折叠行跟随最新行；② 展开一个历史 run，按钮显示「加载更早的 N 轮」且 N 与轮数一致；③ 翻看 DB 新任务 `select count(*) from task_message where type='thinking' and task_id=…` 相比同类旧任务下降 ≥ 90%。

## Out of Scope

- `ConversationView` 的「加载更早消息」服务端分页（按 turn，不显示行数，无此问题）。
- 虚拟列表 / `content-visibility` 优化；单轮内部数千行的渲染性能（D6，既有已知限制）。
- 历史 `task_message` 碎片数据的 DB 迁移 / 回填（前端按轮计数已兼容）。
- `thinking_end.content` 的权威对账 / `Result` 中存 thinking 全文（D2）。
- 「执行过程 · 共 N 条」的计数口径（D4）。
