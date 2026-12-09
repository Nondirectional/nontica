# Design：thinking 按行缓冲 + MessageStream 按轮切窗

对应 `prd.md` D1–D6 / R1–R4 / AC1–AC11。两层改动互不依赖：A（采集端）只动 `internal/agent/`；B（前端）只动 `features/tasks/`。协议（`protocol.TaskMessage`）、DB schema、SQL、daemon `consumeSession`、server handler **一律不动**。

## 0. 边界与不变量

| 不变量 | 说明 |
|---|---|
| 协议不变 | `Message{Type: "thinking", Content: string}`；每条 content 自带结尾 `\n`（最后一行 / flush 残余除外）。`taskMessageFromAgent` / `ReportTaskMessages` / `CreateTaskMessages` 无感知 |
| 拼接无损 | 渲染层 `round-layout.ts:260` 对连续 thinking 行 `content += …` 无分隔符直连；新粒度下 `Join(所有行) === 原始 delta 拼接`（AC1），渲染结果与今天**逐字节一致** |
| `text` 路径不变 | `drainPiTextBuffer` / `output` 累积 / `Result.Output` / 流末 `flushPiTextBuffer` 一行不改 |
| `thinkingSummary` 兼容 | `ActivityRollup.tsx:46` 取最后非空行；每到一个 `\n` 就有新行入库 → 流式期间摘要跟随（D1 的核心动机） |
| append-only | `task_message` 无更新路径；`thinking_end.content` 不用于对账（D2） |
| 轮的边界定义 | 与 `layoutRounds` bucket 规则一致：`type === 'user'` 开新轮；首条非 user 的前导段自成一轮（E4 legacy） |

## 1. A 层：采集端（`internal/agent/`）

### 1.1 新文件 `pi_thinking.go`

```go
package agent

import "strings"

// piThinkingLineMaxBytes caps one thinking row: a reasoning block with no
// newline (some providers emit one long paragraph) must not pin an unbounded
// buffer or land as one giant row. Aligned with toolOutputPreviewLimit.
const piThinkingLineMaxBytes = 8192

// drainPiThinkingLines appends delta to buf and returns every COMPLETE line
// it closes — each element keeps its trailing "\n" so the renderer's
// separator-free concatenation reproduces the original text. The unterminated
// tail stays in buf. A tail that reaches piThinkingLineMaxBytes with no
// newline is emitted as-is (buf emptied): line boundaries are a display
// hint, never a reason to drop or delay text. "\r\n" is not special-cased
// (the '\n' ends the line; the '\r' travels with it — thinkingSummary trims).
func drainPiThinkingLines(buf *strings.Builder, delta string) []string {
	buf.WriteString(delta)
	return takePiThinkingLines(buf, false)
}

// flushPiThinkingLines returns the unterminated tail (if non-empty) and
// empties buf. Called on thinking_end, before turn_start's reset, and at
// end of stream.
func flushPiThinkingLines(buf *strings.Builder) []string {
	return takePiThinkingLines(buf, true)
}

func takePiThinkingLines(buf *strings.Builder, flushAll bool) []string {
	s := buf.String()
	if s == "" {
		return nil
	}
	var lines []string
	for {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, s[:i+1])
		s = s[i+1:]
	}
	if flushAll || len(s) >= piThinkingLineMaxBytes {
		lines = append(lines, s)
		s = ""
	}
	buf.Reset()
	buf.WriteString(s)
	return lines
}
```

设计要点：
- **返回 `[]string` 而非单个 string**：一个 delta 可能闭合多行（`"a\nb\n"`），逐行发才能保证「一行一条」。
- **超长强制切发的时机在 `len(s) >= max` 且无 `\n`**：只在「当前残余无换行」时触发；有换行的正常路径不受影响。8 KiB 按 rune 计可能被截在多字节字符中间——**用字节而非 rune**：`sanitizeText` 只剥 NUL，DB `text` 列接受任意字节序列？**否**——Postgres UTF8 会拒绝无效字节序列。因此切发点需回退到 UTF-8 边界（见 §1.2 风险）。
- `nil` 而非 `[]string{}`：调用方 `for range` 无差别，避免分配。

### 1.2 UTF-8 安全切发

`truncateRunes`（`daemon.go:1084`）是 rune 计数截断，不适用（我们要的是「≤ N 字节且不切 rune」）。实现：

```go
func piThinkingCut(s string, max int) int {
	if len(s) <= max { return len(s) }
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) { cut-- } // 回退到 rune 起点；continuation byte = 10xxxxxx
	return cut
}
```

`takePiThinkingLines` 的超长分支改为 `cut := piThinkingCut(s, piThinkingLineMaxBytes); lines = append(lines, s[:cut]); s = s[cut:]`。单测 AC2 增加「多字节字符在边界不被切开」用例（全中文 + 边界落在 3 字节中间）。

### 1.3 `pi.go` 接线（4 处）

| 位置 | 改动 |
|---|---|
| 变量声明（`pi.go:423` 附近，`var textBuffer strings.Builder` 之后） | `var thinkingBuffer strings.Builder` |
| `turn_start`（`:482-486`） | 在 `output.Reset(); textBuffer.Reset()` **之前**：`for _, l := range flushPiThinkingLines(&thinkingBuffer) { trySend(msgCh, Message{Type: MessageThinking, Content: l}) }`。**注意**：text 的 `Reset()` 是直接丢弃残余（既有行为，不动）；thinking 必须先 flush——上一轮最后一行没换行的思考不能丢。 |
| `thinking_delta`（`:498-501`） | `if d := evt.AssistantMessageEvent.Delta; d != "" { for _, l := range drainPiThinkingLines(&thinkingBuffer, d) { trySend(msgCh, Message{Type: MessageThinking, Content: l}) } }` |
| 新增 `case "thinking_end"`（紧随 `thinking_delta`） | `for _, l := range flushPiThinkingLines(&thinkingBuffer) { trySend(…) }`。不读 `evt.AssistantMessageEvent.Content`（D2）；结构体不加字段。 |
| 流末（`:621` `flushPiTextBuffer` 之后） | `for _, l := range flushPiThinkingLines(&thinkingBuffer) { trySend(…) }` |

**不处理**：`thinking_start`（无需——第一个 delta 自然开 buf）、`message_end`、`agent_end`（流末 flush 覆盖）、`error`（流末 flush 覆盖；错误行的顺序在渲染层本就是「抽出轮外」，thinking 残余晚于 error 发出无影响）。

### 1.4 为什么 flush 放在 `turn_start` 而不是 `message_end`

`message_end` 是 assistant message 的结束，一条 message 可含多个 content block（thinking → text → thinking），`thinking_end` 已覆盖块边界；`turn_start` 是「上一轮彻底结束」的兜底。两者结合，buf 在任何时刻最多持有一行（≤ 8 KiB）。

### 1.5 风险

| 风险 | 缓解 |
|---|---|
| 多字节字符在 8 KiB 边界被切 → Postgres 拒绝 | §1.2 `piThinkingCut`；单测覆盖 |
| 某些 provider 不发 `\n`（单段长思考） | 超长切发保证 ≤ 8 KiB 一行；渲染层直连无损 |
| `thinkingSummary` 对 `\r\n` 行 | `split('\n')` 后 `trim()` 去掉 `\r`——已兼容 |
| 与 12-08 任务的 `internal/handler` 改动冲突 | 本任务不改 `internal/handler`、`internal/daemon`；`internal/agent/` 无未提交改动 |

## 2. B 层：前端（`desktop/src/renderer/src/features/tasks/`）

### 2.1 纯函数 `roundStarts`（新文件 `round-window.ts`）

```ts
// Round boundaries for the transcript window (12-09-run-load-more-count):
// the index of every round's FIRST message in a seq-ascending Message[].
// Same bucketing rule as layoutRounds — a `user` row opens a round; a
// leading stretch without one (legacy E4 tasks) is its own round. The
// window cuts on these indices so a round is never split in half.
export function roundStarts(messages: Message[]): number[] {
  const starts: number[] = []
  for (let i = 0; i < messages.length; i++) {
    if (messages[i].type === 'user' || starts.length === 0) starts.push(i)
  }
  return starts
}

/** `visibleRoundSlice(messages, visibleRounds)` → the newest `visibleRounds` rounds. */
export function visibleRoundSlice(messages: Message[], visibleRounds: number): Message[] {
  if (messages.length === 0) return []
  const starts = roundStarts(messages)
  const from = starts[Math.max(0, starts.length - Math.max(1, visibleRounds))]
  return messages.slice(from)
}

export const WINDOW_STEP_ROUNDS = 50
```

- `starts.length === 0` 时（空数组）`visibleRoundSlice` 返回 `[]`；`messages.length > 0` 时 `starts[0] === 0` 恒成立（`|| starts.length === 0` 保证）。
- `Math.max(1, visibleRounds)`：防御 0 / 负数。
- `pairToolCalls` 不参与：轮边界只看 `user` 行的**原始位置**，与 tool 配对无关（`tool_result` 先于 `user` 到达的乱序场景：它属于上一轮，`slice` 边界正确）。`layoutRounds(visible)` 内部仍跑完整 bucket，前导段（若 `slice` 起点不是 user）会被当成 `user: null` 的一轮——但 `slice` 起点必是某轮首条，所以不会发生。

### 2.2 `MessageStream.tsx` 改动

```ts
const [visibleRounds, setVisibleRounds] = useState(WINDOW_STEP_ROUNDS)
// …
const visible = useMemo(() => visibleRoundSlice(messages, visibleRounds), [messages, visibleRounds])
const totalRounds = useMemo(() => roundStarts(messages).length, [messages])
const hiddenRounds = totalRounds - roundStarts(visible).length
// …
useEffect(() => { setVisibleRounds(WINDOW_STEP_ROUNDS); setAutoScroll(true) }, [taskId])
// …
{hiddenRounds > 0 ? (
  <Button variant="ghost" size="sm" onClick={() => setVisibleRounds((c) => c + WINDOW_STEP_ROUNDS)}>
    加载更早的 {hiddenRounds} 轮
  </Button>
) : null}
```

- 头部注释（`:11`「a 500-row local window」）同步改为「a 50-round local window cut on round boundaries」。
- `hiddenRounds` 用 `roundStarts(visible).length` 而非 `starts.length - n`：流式追加时 `messages` 增长，`visibleRounds` 不变，`hiddenRounds` 自然随之增长（新轮进入尾部，旧轮被挤出窗口）——与今天 `hiddenCount` 的行为一致，`visibleRounds` 是「窗口容量」而非「绝对偏移」。

### 2.3 为什么按轮而不是按 block / activity

- 用户感知单位 = 「问 → 答」；issue run 的典型形态是 1~3 轮 + 数千行。
- 按 block（`RoundSegment.blocks.length`）需要先跑 `layoutRounds`——它是 O(n) 且带 tool 配对；在 `messages` 每次 delta 变化时对全量（可能是数千行存量）跑一遍，再 slice，性能倒退。`roundStarts` 是 O(n) 纯扫描、无分配（除结果数组）。
- 按 activity 同理，且「执行过程 · 共 N 条」已有此口径（D4 保持）。

### 2.4 性能注意

- `roundStarts(messages)` 每次 `messages` 引用变化（每个 delta）重算：O(n)、n ≤ 数千，与 `useMessages` 订阅本身同量级，可接受。若后续成为瓶颈，可改为在 store 里维护，**本任务不做**。
- `visibleRoundSlice` 的 `useMemo` deps 是 `[messages, visibleRounds]`，与今天一致。

## 3. 数据流（改后）

```
pi stdout ──thinking_delta("第一行\n第二")──▶ drainPiThinkingLines ──▶ ["第一行\n"] ──▶ trySend ×1
         ──thinking_delta("行\n")──────────▶ drainPiThinkingLines ──▶ ["第二行\n"] ──▶ trySend ×1
         ──thinking_end────────────────────▶ flushPiThinkingLines ──▶ []（buf 空）
                                            （每条 Message = 一行，seq 连续，idempotency key 不变）
daemon consumeSession ─▶ seq++ per Message ─▶ ReportTaskMessages（批次大小不变）
server CreateTaskMessages ─▶ INSERT 每行 ─▶ ui:messages 推送
store appendMessages ─▶ messagesByTask（seq 去重）
MessageStream ─▶ roundStarts(messages) ─▶ visibleRoundSlice(…, 50) ─▶ TaskTranscriptView ─▶ layoutRounds（thinking 直连合并，与今天一致）
```

## 4. 兼容与回滚

| 场景 | 表现 |
|---|---|
| 历史碎片数据（每 delta 一行） | B 层按轮计数 → 「加载更早的 N 轮」正确；一轮内数千行仍全量渲染（D6 既有已知限制） |
| 旧 daemon + 新 server | 协议不变，无需 server 改动；daemon 升级后自动生效 |
| 新 daemon + 旧 UI | 每行一条 thinking，旧 UI 的 `round-layout` 无分隔符直连 → 显示不变 |
| 回滚 A | revert `pi_thinking.go` + `pi.go` 4 处；无数据迁移 |
| 回滚 B | revert `MessageStream.tsx` + `round-window.ts`；删除对应测试 |

## 5. 权衡记录

- **A2 vs A1**（用户确认 A2）：A1 一个思考块一行，行数更少，但流式期间「执行过程」为空，`thinkingSummary` 跟随最新行的体验（12-09 刚做）失效。
- **B1 vs B2**（D2）：B2 存权威副本需新 type / 标记 + 渲染层去重，行数翻倍与目标相悖；权威副本若需要应放 `Result`（另一需求）。
- **8 KiB 上限**：对齐 `toolOutputPreviewLimit`；再大会让单行 `content` 在 `ui:messages` 帧里过大；再小会让无换行的思考被切成过多行。
- **50 轮步进**：issue run 通常 ≤ 10 轮；对话页不走此窗口。50 足以让绝大多数 run 首屏无按钮，又有明确的「有更早内容」信号。
