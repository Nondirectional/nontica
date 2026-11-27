# 设计：任务详情消息流 → 按回合归并的 Agent 对话视图

## 1. 目标与边界

把任务详情右侧的消息流从「每条 chunk 一行」改为「按回合归并的对话」：

- **渲染层归并**（E1）：`Message[]`（按 `seq` 升序）→ `Turn[]`，纯函数、可单测，历史任务无需迁移即生效。
- **daemon 补报 user 消息**（E4）：让对话视图能显示用户自己说了什么（初始 prompt + 每次 steer）。
- **升级 `@non/ui` 到 v0.6.0**：借用 `markdown.css` 排版、`streaming` 光标、`ChatComposer` 输入框。

不做：daemon text/thinking 粒度改造、虚拟列表、kit 的 `useStickToBottom` / `createChatStreamReducer`、`TaskDetail.onClose` 接线。

## 2. 数据流总览

```
pi stdout                     agent 包（Go）                       server / DB            renderer
───────────────────────────── ────────────────────────────────── ───────────────────── ─────────────────────
message_start role=user ──▶  Message{user, content} ──msgCh──▶  task_messages 行       ─┐
text_delta / thinking_delta ▶ Message{text|thinking, delta} ──▶  (每 delta 一行)        ─┤ useMessages(taskId)
tool_execution_start/end ──▶  Message{tool_use|tool_result} ──▶                        ─┤
                             ──────────────────────────────────                        ─┘
                                                                                        groupTurns(messages) → Turn[]
                                                                                        MessageStream 渲染 Turn[]
```

归并只发生在 renderer 的 `useMemo` 里，store / 协议 / DB 不变。

## 3. Go 侧：user 消息上报（方案 A：stdout hook）

### 3.1 为什么在 stdout 上 hook，而不是在请求侧发

| | A. stdout `message_start role=user`（选定） | B. 请求侧（写 stdin 成功后发） |
|---|---|---|
| 初始 prompt | 一处代码同时覆盖 | 需要 2 个发送点（`pi.go:279` + `pi_supplement.go send()`） |
| steer 被 handler 改写 | 上报 pi **实际排队**的文本 | 上报请求原文，与 pi 记录不一致 |
| steer 被拒 / `handled` | 不产生 user 消息（与 pi 一致） | 仍会显示成「已送达」的气泡 |
| 改动面 | switch 加 1 个 case | 2 处 trySend |

`pi_supplement.go:20-28` 的注释已经说明：pi 的 delivery 判定依赖「user message_start 的文本 == 排队文本」；本设计复用同一事实源。PRD R5 原文写的是方案 B（写 stdin 成功后发），本设计改为方案 A，**PRD 的 R5 在本次一并修订**。

### 3.2 改动点

`internal/agent/agent.go`

- 新增 `MessageUser MessageType = "user"`，放在 consts 列表末尾；同步文档注释。

`internal/agent/pi.go`

- `piStreamEvent` **不加字段**（`encoding/json` 不支持 `message.role` 这种嵌套 tag）。`Message` 已是 `json.RawMessage`，在 stdout 循环的 `switch evt.Type` 里新增一个 case，用现成的 `decodePiMessage`（解出 `Role`）和 `piUserMessageText`（取 content 文本，已存在于 `pi_supplement.go`）：

```go
case "message_start":
	// Report the text Pi actually started processing as a user row so the
	// transcript shows what the user asked. Input handlers may rewrite a
	// steer; handled (consumed) steers produce no user message at all.
	if msg := decodePiMessage(evt.Message); msg != nil && msg.Role == "user" {
		trySend(msgCh, Message{Type: MessageUser, Content: piUserMessageText(evt.Message.Content)})
	}
```

- `piMessage` 目前只有 `Role / Model / Usage / StopReason / ErrorMessage`，没有 `Content`；需要补一个 `Content json.RawMessage` 字段（只给这个 case 用，`decodePiMessage` 其它调用方不受影响）。

### 3.3 不变的部分

- `protocol.TaskMessage.Type` 是 `string`，server 不校验类型 → 协议、server、DB **零改动**。
- `pi_supplement.go` 的 ack / 文本比对逻辑不动。
- `MessageUser` 消息同样经过 `taskMessageFromAgent` 落库，`seq` 由 daemon 分配，顺序天然正确（user 行在它触发的 assistant 回合之前）。

### 3.4 Go 侧验证

- 单测：`pi_test.go` 新增 `TestPiUserMessageReported`——用现有的 stdout 测试手法（`io.Pipe` 喂 JSONL），喂 `message_start role=user`，断言 `msgCh` 收到 `Message{Type: MessageUser, Content: "..."}`；同时断言 `message_start role=assistant` **不**产生 user 消息。
- `go test ./internal/agent/...` 全绿；`go vet` / `golangci-lint` 不新增告警。

## 4. renderer：回合归并 `features/tasks/transcript.ts`

### 4.1 类型

```ts
import type { Message } from '../../../../shared/protocol'
import type { StreamItem } from './pair-tool-calls'

/** 首末消息的 seq / created_at，供 hover 时间戳用。 */
export interface Range {
  firstSeq: number
  lastSeq: number
  firstAt?: string
  lastAt?: string
}

export type Turn =
  | { kind: 'user'; id: string; content: string; range: Range }
  | { kind: 'assistant'; id: string; content: string; reasoning: string; range: Range }
  | { kind: 'tool'; id: string; item: StreamItem & { kind: 'tool' } }
  | { kind: 'system'; id: string; level: 'status' | 'error'; content: string; range: Range }
```

- `content` / `reasoning` 都是**字符串**（没有就 `''`），渲染侧用 `reasoning !== ''` 判断是否显示折叠块，避免 `undefined` 分支。
- `tool` 直接包现有的 `StreamItem`（`use` / `result`），`ToolRow` 组件零改动复用。
- `id` 取段内首条 message 的 `id`，作为稳定的 React key；流式期间段只会追加，`id` 不变 → 已渲染的段不重挂载。

### 4.2 归并算法

```ts
export function groupTurns(messages: Message[]): Turn[] {
  const turns: Turn[] = []
  let assistant: Extract<Turn, { kind: 'assistant' }> | null = null

  const flush = () => {
    if (assistant !== null && (assistant.content !== '' || assistant.reasoning !== '')) {
      turns.push(assistant)
    }
    assistant = null
  }

  for (const message of messages) {
    switch (message.type) {
      case 'user':
        flush()
        turns.push({ kind: 'user', id: message.id, content: message.content ?? '', range: single(message) })
        break
      case 'text':
      case 'thinking':
        if (assistant === null) {
          assistant = { kind: 'assistant', id: message.id, content: '', reasoning: '', range: single(message) }
        }
        if (message.type === 'text') assistant.content += message.content ?? ''
        else assistant.reasoning += message.content ?? ''
        assistant.range.lastSeq = message.seq
        assistant.range.lastAt = message.created_at
        break
      case 'tool_use':
      case 'tool_result':
        flush()
        turns.push(...pairToolCalls([message]).map((item) => ({ kind: 'tool', id: toolId(item), item })))
        break
      default:
        flush()
        turns.push({
          kind: 'system',
          id: message.id,
          level: message.type === 'status' ? 'status' : message.type === 'error' ? 'error' : 'unknown',
          content: message.content ?? '',
          range: single(message),
        })
    }
  }
  flush()
  return turns
}
```

要点：

- **拼接不插分隔符**：pi 的 delta 是原文切片，`a` + `b` 就是 `ab`。
- **tool 是硬分隔**：工具调用前的「我先看看」和之后的「找到了」属于两个 assistant 段。`tool_use` 和 `tool_result` 各自 `flush()`，两者之间没有 text（pi 不会在 tool_use 和 result 之间产文本），所以视觉上仍是一行 `ToolRow`。
- **`pairToolCalls([message])` 单条配对**：现有 `pairToolCalls` 是 order-free 的（按 `call_id` 配对，先 result 后 use 也能配）。但逐条调用会破坏这一点：`tool_result` 先于 `tool_use` 到达时（理论上不会，seq 保证顺序）会变成两个「无结果 / 无调用」行。**因此改为**：先对整段 `messages` 跑一次 `pairToolCalls`，得到 `StreamItem[]`，再按顺序把 `StreamItem` 归并成 `Turn[]`——`text` / `thinking` 进 assistant 段，`tool` 直接透传，其余进 system。这样完全复用现有配对逻辑，不重复实现。

修正后的实现骨架：

```ts
export function groupTurns(messages: Message[]): Turn[] {
  const turns: Turn[] = []
  let assistant: AssistantTurn | null = null
  const flush = () => { /* 同上 */ }

  for (const item of pairToolCalls(messages)) {
    if (item.kind === 'tool') {
      flush()
      turns.push({ kind: 'tool', id: item.use?.id ?? item.result?.id, item })
      continue
    }
    const message = item.message
    switch (item.kind) {
      case 'text':      appendText(message); break       // content += …
      case 'thinking':  appendThinking(message); break    // reasoning += …
      default:          /* status / error / unknown → system */ flush(); turns.push(systemTurn(message, item.kind))
    }
  }
  flush()
  return turns
}
```

`pair-tool-calls.ts` 需要补一个 `kind: 'user'`：目前未知类型会落到 `status`（`pair-tool-calls.ts:77-79`），`user` 必须在它之前被识别，否则 user 消息会被渲染成系统行。改动：`pairToolCalls` 的类型判断加 `type === 'user'` → `{ kind: 'user', message }`，`StreamItem` 联合类型相应扩展。`transcript.ts` 里 `case 'user'` → `flush()` + 新 user 回合。

### 4.3 单测 `transcript.test.ts`

| 用例 | 输入 | 断言 |
|---|---|---|
| 连续 text 合并 | text(a) text(b) text(c) | 1 个 assistant 段，content `abc` |
| thinking + text 合并 | thinking(t1) text(a) thinking(t2) text(b) | 1 个 assistant 段，reasoning `t1t2`，content `ab` |
| tool 分隔 | text(前) tool_use+result text(后) | 3 个 Turn：assistant(前) / tool / assistant(后) |
| user 开新回合 | text(a) user(q) text(b) | 3 个 Turn：assistant(a) / user(q) / assistant(b) |
| 只有 tool | tool_use | 1 个 tool Turn（result=null） |
| error / status 位置 | status(running) text(a) error(boom) | 3 个 Turn，顺序保留，level 正确 |
| 未知类型 | type:'foo' | system Turn，level `status`（`pairToolCalls` 已降级） |
| 空输入 | `[]` | `[]` |
| 空 content 的段不输出 | thinking(t) （只有 reasoning） | 仍输出 1 段（reasoning 非空） |
| range 正确 | 多段 | 每段 `firstSeq` / `lastSeq` / `lastAt` 对应首末 message |
| 结果先于调用 | result 在 use 之前（乱序） | 仍是 1 个 tool Turn（order-free 配对保持） |

## 5. renderer：`MessageStream` 按回合渲染

### 5.1 组件树

```
MessageStream(taskId)
├─ 加载更多（前 N 条）                      ← 不变
├─ scroll container（onScroll / ref）       ← 不变
│  └─ TurnView × N  (memo, key = turn.id)
│     ├─ user      → <UserBubble>      右对齐、accent-soft 底、圆角、最大宽度 80%
│     ├─ assistant → <AssistantTurn>   思考折叠（段顶）+ Markdown 正文
│     ├─ tool      → <ToolRow>         现有组件，零改动
│     └─ system    → 现有 status / error 行样式（error 红 + 图标；status 灰。未知 type 已由 pairToolCalls 降级为 status）
└─ 回到底部                                 ← 不变
```

### 5.2 `Markdown` 的 `streaming` prop

`features/tasks/Markdown.tsx` 的 props 扩成 `{ content: string; streaming?: boolean }`：

- `streaming === true` 时在根 `div` 末尾渲染 `<span className="streaming-cursor" aria-hidden="true" />`。
- 光标由 `markdown.css` 的 `.streaming-cursor` 提供样式（accent 色、`cursor-blink` 动画）；`.markdown-body > :last-child` 之后是 `inline-block`，所以它落在最后一行文字末尾。
- memo 比较函数改为 `prev.content === next.content && prev.streaming === next.streaming`。
- 历史段（非最后一段）`streaming` 为 `undefined`，不渲染光标。

### 5.3 哪一段带光标

`MessageStream` 不知道任务状态，由 `TaskDetail` 传 `streaming={task.status === 'running'}`。规则：

- `streaming && turn 是最后一个 Turn && turn.kind === 'assistant'` → 该段 `streaming`。
- 若最后一个 Turn 是 `tool`（工具执行中）或 `user`（pi 还没开始回答），**没有光标**——这符合「pi 没在生成文本」的事实，避免误导。

### 5.4 自动滚动（不换 `useStickToBottom`，E3）

现有逻辑保留：`autoScroll` state + `useLayoutEffect` 每次 render 把 `scrollTop` 钉到底；`onScroll` 里距离底部 > 80px 暂停，回到阈值内恢复。归并后每次 delta 仍触发 `useMessages` 更新 → `groupTurns` 重算 → 最后一段 `content` 变化 → 重渲染 → 钉底。行为和现在一致。

`useStickToBottom` 用 `scrollTo({ behavior: 'smooth' })`，高频 delta 下会排队大量平滑滚动动画，导致视觉滞后，因此不采用。

### 5.5 hover 时间戳与 seq

`UserBubble` / `AssistantTurn` / system 行保留现有 `group` + `opacity-0 group-hover:opacity-100` 的时间戳层：`{formatAbsoluteTime(range.lastAt)} · seq {range.firstSeq}–{range.lastSeq}`（单条时不显示区间，只显示 `seq N`）。`tool` 行不加（`ToolRow` 本来就没有）。

### 5.6 性能

- `TurnView` 用 `memo`，比较函数：`tool` 比 `item.use === item.use && item.result === item.result`；`user` / `system` 比 `content`；`assistant` 比 `content === content && reasoning === reasoning && streaming === streaming`。已完成的段（历史）引用不变 → 跳过渲染。
- 只有最后一段 `assistant` 的 `content` 在变化 → 每次 delta 只重渲染 1 个 `TurnView` + 1 个 `Markdown`（`ReactMarkdown` 对增量 content 本来就是全量 re-parse，与现状每 chunk 一次相比总开销反而更低：现在是 N 个 chunk 各一次 parse，改后是 1 段每 delta 一次）。
- `.message-item { content-visibility: auto }` 保留在每段外层。

## 6. 升级 `@non/ui` v0.5.0 → v0.6.0

### 6.1 版本与安装

- `desktop/package.json`：`"@non/ui": "github:Nondirectional/non-ui-kit#29270c51…"`（完整 hash 见 `git -C /home/non/Projects/non-ui-kit rev-parse v0.6.0`，v0.6.0 tag 指向 `29270c5`）。
- `pnpm -C desktop install`；`pnpm-lock.yaml` 随之更新。
- kit 0.6.0 新增 deps：`react-markdown`、`remark-gfm`、`rehype-highlight`（kit 自己的 dependencies，不是 peer）。
- **实施修正**：`rehype-highlight` 必须**同时**成为本仓库 `desktop/package.json` 的直接依赖（`pnpm add rehype-highlight@^7.0.2`）。原因见 §6.2 的修正说明——仅作为 kit 的传递依赖时 pnpm 严格布局下 Vite 从 root 解析不到它，`include` 形同虚设。

### 6.2 Vite 配置（防双 React 白屏）

`desktop/electron.vite.config.ts` renderer 段：

```ts
resolve: {
  alias: { '@shared': resolve(__dirname, 'src/shared') },
  // kit 的 Markdown/ChatComposer 入口会拉 react-markdown；其 peer 是 React。
  // 不 dedupe 时 pnpm 会从 kit 的 store 路径解析出第二份 React → 白屏（kit README）。
  dedupe: ['react', 'react-dom'],
},
optimizeDeps: {
  exclude: ['@non/ui'],
  include: [
    // 现有 8 项 …
    'react-markdown',
    'remark-gfm',
    'rehype-highlight',
  ],
},
```

> **实施修正（真机白屏的真正原因与修法）**：设计原假设的「双 React → 白屏」并未发生；实际白屏来自 kit 的 barrel `src/index.ts:75` re-export `./components/ui/Markdown`，其顶层 `import rehypeHighlight from 'rehype-highlight'` 在请求时执行（app 只从 `'@non/ui'` barrel 导入、kit 被 `exclude`，所以每个 re-export 模块的顶层 import 都会跑，哪怕 app 从不用 kit 的 `Markdown`）。链路 `rehype-highlight@7.0.2 → lowlight@3.3.0 → highlight.js/lib/core`（**CJS**，`module.exports`、无 default）；Vite 只在预构建时做 CJS interop，未预构建就原样发给浏览器 → `SyntaxError: The requested module '…/highlight.js/lib/core.js' does not provide an export named 'default'`，且错误只在终端、DevTools 看不到。`optimizeDeps.include: ['rehype-highlight']` 日志一直报 `Failed to resolve dependency: rehype-highlight`——pnpm 严格布局下它只是 kit 的传递依赖，不在 `desktop/node_modules/` 顶层，Vite 从 root 解析不到就静默跳过（`@radix-ui/*` / `react-remove-scroll` 那 8 条同名日志是历史噪音，请求时能从 `.pnpm/node_modules` 解析到所以仍可用）。**修法**：`pnpm add rehype-highlight@^7.0.2` 使其成为直接依赖 → `_metadata.json` 出现 `rehype-highlight`，`(client)` 错误归零。kit README 的 include/dedupe 建议隐含「消费者把三者装成直接依赖」这一前提。通用规则已沉淀到 `.trellis/spec/frontend/component-guidelines.md` §`@non/ui` mandatory wiring。附带教训：`pkill -f '<pattern>'` 会匹配到发起命令的 bash 自身（exit 143），管理 dev 进程用 PID 文件 + 进程组。

### 6.3 `markdown.css` 引入与 shiki 冲突

`index.css` 在 `tokens.css` 之后加 `@import '@non/ui/markdown.css';`。

`markdown.css` 的 `.markdown-body pre { background: var(--code-bg); color: var(--code-fg) }` 会命中 shiki 输出的 `<pre>`（`CodeBlock` 用 `dangerouslySetInnerHTML` 注入整段 `<pre class="shiki …">`）。影响分析：

- shiki 自带 inline `color` / `background-color`（`github-light` / `github-dark` 主题），inline 优先级高于 class → **实际不会被覆盖**。
- 但 kit 的 `--code-bg: #0d1117` 在 **浅色主题** 下也是深色；若某处 `<pre>` 没有 inline 背景（fallback 纯文本 `<pre>`，`Markdown.tsx:145`），会出现浅色页面里的深色块。现有 fallback 用的是 `bg-surface-hover` Tailwind 类，特异性（`.bg-surface-hover` 单 class）与 `.markdown-body pre`（class + 元素）相比**更低** → 会被 kit 规则覆盖成深底。
- 处理：`CodeBlock` 的 fallback `<pre>` 外层容器已有 `markdown-code` 类（高亮路径）或直接是 `<pre>`（fallback 路径）。给两条路径的 `<pre>` 都加一个作用域覆盖：

```css
/* index.css — @layer components */
.markdown-body .markdown-code pre,
.markdown-body pre.markdown-code {
  background: var(--surface-hover);
  color: var(--fg-muted);
}
```

> **实施结论（trellis-check 静态证明，已落地）**：shiki 高亮路径的 `<pre>` 带 inline `background-color`，不受影响；但 `CodeBlock` 首帧 `html === null`（`useEffect` 异步加载后才 `setHtml`）和未知语言的 fallback `<pre>` 没有 inline 背景，`.markdown-body pre`（特异性 0,1,1）**必然**盖掉 `bg-surface-hover`（0,1,0）——浅色主题下每个新代码块先闪一帧 `#0d1117`，流式期间正在生成的那个代码块会一直处于深底。已按上面的思路修：fallback `<pre>` 加 `markdown-code` 类，`index.css` `@layer components` 加 `.markdown-body pre.markdown-code { background-color: var(--surface-hover); color: var(--fg-muted) }`。

### 6.4 不换 kit `Markdown` 的原因（E2）

kit 的 `Markdown` 是 react-markdown + rehype-highlight（highlight.js），无复制按钮、无语言标签、无主题跟随；nontica 的 shiki 版有这三项且 CSP 零网络。只借 `markdown.css` 排版（表格 / 引用 / 任务列表 / 标题层级）和 `streaming-cursor`。

## 7. `TaskDetail`：`ChatComposer` 接入

```tsx
<ChatComposer
  value={steerText}
  onValueChange={setSteerText}
  onSubmit={handleSteer}
  busy={sending}
  placeholder="补充指示，Enter 发送"
  hint="Enter 发送 · Shift+Enter 换行"
  labels={{ send: '发送', stop: '发送中' }}
/>
```

- `busy={sending}` 时 kit 把按钮换成 `labels.stop`；本场景没有「停止发送」的概念，`onStop` 不传。**kit v0.6.0 实际行为**（实施时核实）：`busy && !onStop` 时按钮是「可点但无 `onClick`」而**非 `disabled` 态**，且 **`busy` 不拦截 Enter**（kit 源码注释「busy 只换按钮不拦截 Enter」）。因此「不可重复提交」由 `handleSteer` 自己的 `sending` 守卫保证（AC4 的实际保障层，`TaskDetail.test.tsx` 锁定了「in-flight 期间再按 Enter 不二次调用」）；`labels.stop` 改成「发送中」让文案语义正确。按钮缺 disabled 视觉态属于 kit 侧问题，按 E5 在 non-ui-kit 修，本仓库不动。
- 仅 `task.status === 'running'` 渲染（现有条件不变）。
- `Input` 的 import 如果没有别处使用则移除。
- `handleSteer` 不变：`steerTask` → `toast.success('已发送')` → `setSteerText('')`。

## 8. 风险与对策

| 风险 | 可能性 | 对策 |
|---|---|---|
| kit 升级引入白屏 | 中 | §6.2 dedupe + include + **直接依赖**；`pnpm -C desktop dev` 启动后 `(client)` 错误为 0（实际发生的是 CJS 互操作问题而非双 React，见 §6.2 修正） |
| `markdown.css` 覆盖 shiki 代码块底色 | 中 | §6.3 先观察后覆盖 |
| `groupTurns` 把 `status: running` 行归到 assistant 段 | 无 | status 走 `default` 分支 flush 成 system 行 |
| 历史 task 没有 user 行 | 必然 | PRD AC5：正常显示、无气泡、不崩溃（`groupTurns` 对没有 user 的输入自然不产生 user Turn） |
| pi 某些版本不发 `message_start role=user` | 低（pi 文档 json.md 明确列出） | 不发则没有气泡，功能降级但不出错；`TestPiUserMessageReported` 锁定我们依赖的事件形态 |
| `rehype-highlight` 的 CSS 未引入 | 无 | 我们不用 kit `Markdown`，不需要 highlight.js 主题 |
| `ChatComposer` 与现有 `Input` 高度不一致 | 低 | 实测调整外层 `border-t` 容器 padding |

## 9. 回滚

- Go 侧：revert `pi.go` / `agent.go` 的单个 commit；已落库的 `type: "user"` 行在旧 renderer 下走 `pairToolCalls` 的 unknown → status 分支，显示为灰色系统行，不崩溃。
- renderer 侧：revert `transcript.ts` / `MessageStream.tsx` / `TaskDetail.tsx` / `Markdown.tsx` / `index.css` / `electron.vite.config.ts`；`@non/ui` pin 回 `#46274ef…` + `pnpm install`。
- 两边互相独立，可以分别回滚。
