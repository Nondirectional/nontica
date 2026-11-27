# 任务详情：消息流改为按回合归并的 Agent 对话视图

## Goal

任务详情右侧的「消息流」现在把 daemon 落库的**每条 chunk 消息**渲染成独立一行——一个 assistant 回合的文本被切成几十上百个碎片，Markdown 也按碎片切开（半句话、半截表格各渲染一次）。用户在真机验收 AC6 时反馈「是无数 chunk 的堆积，不能像正常的 Agent 对话么」。

目标：把消息流改成**按回合归并的对话视图**——user 消息独立气泡、assistant 的思考/文本/工具调用按段落归并、流式期间最后一回合持续增长；同时升级 `@non/ui` 到 v0.6.0（聊天 UI 通用件），steer 输入换用 `ChatComposer`。

## Background（已核实）

### 数据层：chunk 粒度是 daemon 造成的，渲染层单独解决不了

- `internal/agent/pi.go:381-389`：pi 的每个 `text_delta` / `thinking_delta` 原样发成一条独立 `Message`（`MessageText` / `MessageThinking`），各自落库、各自一个 `seq`。`internal/agent/pi_text.go:24` `drainPiTextBuffer` 基本来一个 delta 吐一段（只在遇到工具标记时才攒）。
- `internal/agent/agent.go:21-26`：`MessageType` 只有 `text / thinking / tool_use / tool_result / status / error`——**没有 `user`**。初始 prompt（`pi.go:279`）和 steer（`pi_supplement.go:179`）只写给 pi 的 stdin，**不作为 Message 上报**，所以对话里看不到用户说了什么。
- 渲染层 `desktop/src/renderer/src/features/tasks/MessageStream.tsx:21-54`：每条 message 一个 `StreamItemView`；`pair-tool-calls.ts` 只配对 tool_use/tool_result，text/thinking 原样透传。

### `@non/ui` v0.6.0（`/home/non/Projects/non-ui-kit` 已拉到 `29270c5`）

新增 `Markdown`（react-markdown + rehype-highlight，`streaming` 光标）、`ChatComposer`（多行输入，Enter 发送 / Shift+Enter 换行 / IME 安全，`busy` 显示停止）、`useStickToBottom`、`createChatStreamReducer`、`markdown.css`。**没有现成的「消息气泡 / 回合列表」组件**——回合布局必须在本仓库实现。

### nontica 现有 `Markdown.tsx`（`desktop/src/renderer/src/features/tasks/Markdown.tsx`）

shiki 懒加载（CSP 零网络）、随明暗主题切换、代码块带语言标签 + 复制按钮、链接渲染为不可点文本（Electron 无 openExternal 桥）。功能比 kit 的 `Markdown` 强；但排版样式散在 Tailwind 类里，表格 / 引用 / 任务列表 / 流式光标缺失。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| E1 | **归并在渲染层做**（纯函数 `groupTurns`），不改协议、不改 DB、不改 daemon 的 text/thinking 上报粒度；历史任务立刻生效 | 推荐，用户同意（m00206） |
| E2 | **保留 nontica 的 shiki 版 `Markdown`**，只引入 kit 的 `markdown.css` 排版 + `streaming` 光标；不换成 kit 的 `Markdown` | 推荐，用户同意（m00206） |
| E3 | `steer` 输入换 `ChatComposer`；`useStickToBottom` / `createChatStreamReducer` **不用**（smooth 滚动不适合高频流式；reducer 面向 delta 推送，与已落库 chunk 多一层） | 推荐，用户同意（m00206） |
| E4 | daemon 补报 `type: "user"` 消息（初始 prompt + steer），使对话视图能看到用户自己的发言；历史任务无 user 消息时按「无气泡」降级 | 推荐，用户确认（m00237） |
| E5 | UI 语言 = 简体中文；`@non/ui` 缺件时改 kit 仓库而非在本仓库 fork（沿用 electron-ui D1/D10） | 既有约定 |

## Requirements

### R1 升级 `@non/ui` 到 v0.6.0

- `desktop/package.json` 的 `@non/ui` 从 `#46274ef…`（v0.5.0）指到 `#29270c51…`（v0.6.0）；`pnpm install`；`tsc --noEmit` 0 错误。
- `desktop/src/renderer/src/index.css` 在 `tokens.css` 之后 `@import '@non/ui/markdown.css'`。
- electron-vite 配置 `optimizeDeps.include` + `resolve.dedupe` 补 `react-markdown` / `remark-gfm`（kit 的 `ChatComposer` 与 `Markdown` 同入口，`react-markdown` 会从 kit 的 pnpm store 路径解析出第二份 React → 白屏；kit README 明确要求 dedupe）。
- 验证 `markdown.css` 的 `pre` / `code` 规则与现有 shiki `CodeBlock` 不冲突：kit 的 `.markdown-body pre { background: var(--code-bg) }` 会套在 shiki 输出的 `<pre>` 上，shiki 自带 inline color，底色被覆盖需实测；必要时在本仓库给 `CodeBlock` 容器加作用域类覆盖。

### R2 回合归并（纯函数）

- 新建 `desktop/src/renderer/src/features/tasks/transcript.ts`：`groupTurns(messages: Message[]): Turn[]`。输入按 `seq` 升序（store 保证），输出保持首现顺序。
- 归并规则：
  - `type: "user"` 开启**新回合**（user 气泡 + 其后的 assistant 内容）。
  - 连续的 `text` / `thinking` 归并为一个 **assistant 段**（`content` 拼接所有 text、`reasoning` 拼接所有 thinking；拼接保留原始顺序，不插空格——pi 的 delta 本身就是原文切片）。
  - `tool_use` / `tool_result`（经 `pairToolCalls`）作为**段之间的分隔行**，两侧文本不拼接（工具调用前的「我先看看」与之后的「找到了」属于不同段）。
  - `status` / `error` 原样作为系统行保留在所在位置。
  - 未知 `type` 降级为 **status 系统行**（沿用 `pair-tool-calls.ts:77-79` 的既有降级；`system.level` 只有 `'status' | 'error'`，不再单独区分 `unknown`——`pairToolCalls` 已把未知类型折叠成 status，transcript 层再分一层是死代码）。
- 每段保留首末 `seq` 与 `created_at`，供 hover 时间戳展示。
- 单测覆盖：连续 text 合并、thinking+text 合并、tool 分隔、user 开新回合、空输入、只有 tool、error/status 位置、未知类型。

### R3 消息流按回合渲染

- `MessageStream` 改为渲染 `Turn[]`：user 气泡（右侧 accent 底）→ assistant 段（thinking 折叠在段顶、正文 `Markdown`）→ 工具行（复用现有 `ToolRow`）→ 系统行。
- 任务 `running` 时，最后一个 assistant 段带 `streaming` 光标（`Markdown` 新增 `streaming` prop）；光标在最后一行文字末尾。
- 保留现有：最近 500 条窗口 + 向上加载、自动滚动 / 上滚暂停 / 「回到底部」（不换 `useStickToBottom`，见 E3）。
- 悬停显示时间戳（现有行为）；`seq` 编号保留在 hover 层（调试用，不占正文）。

### R4 steer 输入换 `ChatComposer`

- `TaskDetail` 底部操作栏的 `Input + 发送按钮` 换成 `ChatComposer`（`value=steerText`、`onSubmit=handleSteer`、`busy=sending`、`hint="Enter 发送 · Shift+Enter 换行"`）；仅 `running` 任务显示。
- 行为不变：toast「已发送」、清空输入；`sending` 期间禁用提交。

### R5 daemon 补报 user 消息（E4）

- `internal/agent/agent.go` 新增 `MessageUser MessageType = "user"`。
- **上报点在 pi 的 stdout（`message_start role=user`）**，不在请求侧：一处代码同时覆盖初始 prompt 和所有 steer，上报的是 pi **实际排队处理**的文本（steer 可被 input handler 改写；被 `handled` 吞掉的 steer 不产生 user 消息，和 pi 的语义一致）。`pi.go` stdout 循环的 `switch evt.Type` 新增 `case "message_start"`，用现成的 `decodePiMessage` 解 `Role`、`piUserMessageText` 取文本后 `trySend(msgCh, Message{Type: MessageUser, Content: …})`。方案对比见 `design.md` §3.1。
- 不改 `protocol.TaskMessage` 结构（`type` 本来就是 string）；`taskMessageFromAgent` 不需要改。
- 渲染层：`shared/protocol.ts` 无需改类型（`type: string`）；`pair-tool-calls.ts` 新增 `kind: 'user'`（否则 user 消息会被当未知类型渲染成系统行）；`transcript.ts` 识别 `"user"`。

## Acceptance Criteria

- [x] AC1 **升级**：`pnpm -C desktop install` 成功；`tsc --noEmit` 0 错误；`ChatComposer` 可正常渲染、发送；`markdown.css` 引入后历史消息的表格 / 引用样式正常、shiki 代码块底色与明暗主题一致（不被 kit 的 `--code-bg` 覆盖出错）。
- [x] AC2 **归并正确**：`transcript.test.ts` 全绿；任一历史任务详情里，连续 text chunk 显示为**一个**段落（不是每 chunk 一行），工具调用行位于前后文本之间。
- [x] AC3 **流式**：任务 running 时最后一段末尾有闪烁光标；上滚暂停跟随、滚回底部恢复、「回到底部」可用。真机点验。
- [x] AC4 **steer**：running 任务底部为多行输入框，Enter 发送 / Shift+Enter 换行；toast「已发送」、输入清空；发送中按钮为「停止」态且不可重复提交。
- [x] AC5 **user 消息**：改动后新建的任务，详情里初始 prompt 显示为 user 气泡；每次 steer 后出现新的 user 气泡，其后是 pi 的新回合。历史任务（无 user 行）正常显示、无气泡、不崩溃。
- [x] AC6 **测试**：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（含新增 `transcript.test.ts`、更新后的 `MessageStream.test.tsx`、`App.test.tsx` 扩展 user 气泡路径）；`go test ./internal/agent/...` 全绿。

### 验证记录（2026-11-27）

- AC1：已验：`pnpm install` 成功、tsc 0 错误；`rehype-highlight` 需成为直接依赖（design §6.2 修正）；dev 启动后 `(client)` 错误 0；fallback `<pre>` 加 `markdown-code` 覆盖（design §6.3）。
- AC2：已验：`transcript.test.ts` 11/11；真机任务 `0b4ee4d7` 618 条 chunk 归并为 8 段（status / user / thinking×70 / tool×4 / text×542）。
- AC3：已验（用户真机确认，2026-11-27）：running 任务最后一段末尾有光标；上滚暂停 / 回到底部行为与改前一致。
- AC4：已验（用户真机确认，2026-11-27）：多行输入、Enter 发送、Shift+Enter 换行、toast「已发送」；in-flight 不重复提交由 `handleSteer` 的 `sending` 守卫保证（kit `busy` 不拦截 Enter，design §7）；`TaskDetail.test.tsx` 锁定。
- AC5：已验：新任务 `0b4ee4d7` 的 `seq 2` 为 `type: "user"`，位于首条 `thinking` 之前（implement 2.5）；历史任务无气泡、不崩（真机）。
- AC6：已验：tsc 0；vitest 21 files，230 passed / 7 skipped（基线 205）；`go test -race ./internal/agent/` ok；`golangci-lint run ./internal/agent/...` 0 issues。

> 真机环境：Electron dev + `desktop/bin` 重新构建（含 Go 改动）；`~/.nontica/desktop.json` 的 `database_url` 在本次会话中途发现为空（supervisor `no-dsn`），按 `deploy/docker-compose.yml` 补回并备份原文件。

## Out of Scope

- daemon 侧 text/thinking 上报粒度改造（攒到 turn_end 再发）——会失去流式体验。
- 虚拟列表（继续用 500 窗口 + `content-visibility`）。
- `useStickToBottom` / `createChatStreamReducer` 接入（见 E3）。
- `TaskDetail` 的关闭按钮接线（`onClose` 未传，独立小项）。
- electron-ui 的 AC6/7/8/10/11 真机点验（用户正在做，结果另行记录到归档 prd）。

## Open Questions

（无——E4 已确认，方案 A/B 的取舍见 `design.md` §3.1。）
