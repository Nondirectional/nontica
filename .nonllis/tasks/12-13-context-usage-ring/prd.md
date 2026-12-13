# 对话输入框右下角上下文使用率圆环

## Goal

在对话（conversation）页的输入框里显示「当前 pi 会话上下文已用 %」的圆环指示器，数据取自 pi 自己算的 `contextUsage`，而不是用整轮累加 token 近似。

## Requirements

### 1. 数据源：pi 的 `get_session_stats`（唯一权威来源）

- pi RPC 命令 `get_session_stats` 返回 `contextUsage.{tokens, contextWindow, percent}`，`percent = tokens / contextWindow * 100`（`docs/rpc-commands.md:526-567`；实现 `dist/core/agent-session.js:3636-3688`，tokens 来自 `estimateProjectedContextTokens`，compaction 后到下一轮 assistant 前为 `null`）。
- nontica 目前**从未发送**该命令：`internal/agent/pi_supplement.go:139-157` 的通用命令写入只被 `prompt` / `steer` 使用。
- 现有 usage 链（`turn_end.message.usage` → 累加 → 终态 `task.result.usage`）**不能**当分子：它是整轮累加的计费 token（`internal/agent/pi.go:552-570`、`internal/agent/agent.go:56-64`、`internal/protocol/messages.go:436-450`），远大于上下文占用；且只在终态出现一次。

### 2. 跨层数据通路（缺一不可）

| 层 | 现状 | 需要做 |
|---|---|---|
| daemon ← pi | 只写 `prompt` / `steer`（`internal/agent/pi_supplement.go:139-157`） | 向 pi 发 `get_session_stats` 并解析 `response` 帧：**采样点＝run 启动后 + 每次 `turn_end` 后 + 终态 `agent_settled` 各一次**（已定，见 Decisions） |
| daemon → server | 只有终态 `TaskUsageEntry`（`internal/daemon/daemon.go:1307-1312,1461-1478`） | 新增 best-effort 上报 `POST /api/daemon/context-usage`，带 `task_id` / `conversation_id` / `issue_id` / `agent_id` / `tokens` / `context_window` / `sampled_at`（不带 percent，前端算） |
| DB | `conversation` 表无上下文/token 列；issue 侧无任何关联表 | `conversation` 加 `context_tokens` / `context_window` / `context_sampled_at`；新表 `issue_context_usage(issue_id, agent_id, …)`； sqlc 重生成 |
| WS 帧 | `ui:*` 常量集中在 `internal/protocol/messages.go:33-57` | 新帧 `ui:context_usage` + `desktop/src/shared/protocol.ts:423-439` 的 `UIServerFrame` 联合类型同步 |
| REST 回放 | `Conversation` / `IssueDetail` DTO 无上下文字段（`desktop/src/shared/protocol.ts:206-216,281-287`） | 两个 DTO 都带采样（对话单值；issue 按 agent 的数组），首屏不新增请求 |
| renderer store | `realtimeStore` 单例、snapshot 整体替换（`desktop/src/renderer/src/store/realtime.ts:526-527`） | 新状态位 `byConversation` / `byIssueAgent`，按 `sampled_at` 去旧 |
| 渲染 | 对话页/issue 页均无任何 token 渲染 | 圆环组件 + 通过 kit 新插槽落到 composer |

### 3. 输入框落点：在 `@non/ui` 加 accessory 插槽（已定，见 Decisions）

- 现状：`desktop/node_modules/@non/ui` 的 `src/components/ui/ChatComposer.tsx` props 只有 value/onValueChange/onSubmit/busy/onStop/disabled/placeholder/minRows/maxRows/hint/textareaProps/labels（`:13-36`），**没有 slot / accessory / className**；框内右下角被发送/停止按钮占满（`absolute bottom-2 right-2 size-8 rounded-full`，`:84-85,178-185`），textarea 靠 `pb-10 pr-12` 让位（`:79-81`）。
- kit 改动（仓库 `~/Projects/non-ui-kit/non-ui-kit-react`，remote `git@github.com:Nondirectional/non-ui-kit-react`）：
  - `ChatComposerProps` 新增 `accessory?: ReactNode`，渲染在内层 `relative` 容器里、`ComposerActionButton` **之前**（DOM 顺序决定层叠，附件在按钮左侧）。
  - `TEXTAREA_LAYOUT` 的 `pr-12` 按是否传 accessory 切档（新增查表，如 `pr-20`），**不动 `pb-10`**（`CHROME_PX` 写死 `:43-45`，改 pb 会错位 min/max 高度）。
  - kit 侧单测覆盖：不传 accessory 时与现状等价（类串不变）、传了之后 textarea 右内距变宽、按钮仍是最后一个可点击元素。
- nontica 侧：`desktop/package.json:20` 的 commit pin 换成新 commit，重新 `pnpm -C desktop install`（`@non/ui` source-direct，`optimizeDeps.exclude` 已就位）。
- `IssueDetail.tsx:480-490` 也用同一个 composer；`IssueDetail.test.tsx:840-843` 断言 composer 区 `childElementCount === 1`（只要不用 wrapper，就不动这条断言）。

### 4. 范围外（本任务不做）

- 不改对话页的对话存档语义、不新增 `task_message` 列的 usage。
- 不重构 `task.result.usage`（终态计费 token 链路保持原样）。
- 不用 `agent.model` / `RuntimeModel.context_window` 反推分母：`get_session_stats` 自带 `contextWindow`，绕过「对话轮次 `task.model` 常为 null」（`internal/handler/conversation.go:554-558`）这个空洞。

### 5. 首屏与重连（已定 b：落库）

- 每轮对话是一个 task，daemon 为其单起 pi 子进程（`internal/agent/pi.go:156-162`），run 结束进程退出；session 文件是 `~/.nontica/pi-sessions/conversation-<id>.jsonl`（`internal/daemon/daemon.go:1605-1610`），所以**下一轮启动时 pi 会恢复同一会话**。
- 因此在 **run 启动后立即采一次**（此时 pi 已恢复会话，`get_session_stats` 已有真实值，毫秒级），用于覆盖落库旧值并在发消息瞬间就有圆环可看。
- 采样落库到 conversation 行，**`Conversation` DTO**（`GET /conversations` 列表 / `GET /conversations/{id}`）带上 → 重开对话、客户端重连、工作区切换后立即显示上次采样值（idle 时上下文不变，所以它就是当前值，不是过期值）。对话页唯一的数据源就是列表 DTO，所以 `GET /conversations/{id}/messages` 不加字段（实现期收敛，避免两处重复口径）。
- `percent`/`tokens` 为 `null`（compaction 后到下一轮 assistant 前）的采样**照常覆盖落库并推送**，UI 显示占位 `--`：避免把已失效的旧数继续当实时值显示。

### 6. issue 详情的 composer（已定：一起做）

- 语义：“当前 composer 选中 agent 在该 issue 上的会话”——与对话页不同，issue 上的会话按 **(issue, agent)** 区分：`IssueSessionPath` 就是按 (agent, issue) 记录的（`internal/daemon/daemon.go:884-885,1290-1293,1605-1608`、`internal/protocol/messages.go:387-392`）。
- 当前 agent 的解析规则直接复用现有逻辑：`composerAgentId || issue.default_agent_id || runs[0]?.agent_id || ''`（`desktop/src/renderer/src/features/issues/IssueDetail.tsx:208-221`），所以切换 agent 时圆环跟着切（各自的采样）。
- 存储：新表 `issue_context_usage (issue_id, agent_id, context_tokens, context_window, context_sampled_at)`，`PRIMARY KEY (issue_id, agent_id)`；daemon 上报时从 claimed task 拿到 `AgentID`（`internal/protocol/messages.go:320`）。
- 回放：`GET /api/issues/{id}` 的 `IssueDetail` 带上一份按 agent 的采样数组（如 `context_usage?: {agent_id, tokens, context_window, sampled_at}[]`），渲染层按选中 agent 取。
- 未触发 run 的评论（“仅记录/笔记”，`IssueDetail.tsx:225-251`）不改任何采样：圆环继续显示该 agent 上次的真实值（idle 时上下文不变）。
- 只要不用 wrapper 包 composer，`IssueDetail.test.tsx:840-843` 的 `childElementCount === 1` 断言不受影响。

## Acceptance Criteria

- [ ] 对话页发起一轮消息后，输入框的圆环随采样更新，显示的百分比与在 pi TUI 里同一会话看到的上下文占用一致（允许 ±1% 舍入）
- [ ] run 启动后的首次采样在发消息后秒级内到达（不等第一个 `turn_end`）
- [ ] compaction 后、下一轮 assistant 消息之前，圆环显示占位（`--`），不显示上一次的旧值当实时值
- [ ] 关闭客户端并重新打开一个**空闲**对话，圆环立即显示上次的准确值（走 REST 回放，不等 WS 帧）；服务端重启后同样成立
- [ ] 从未产生过采样的新对话显示占位，不显示 0% 或崩溃
- [ ] issue 详情：下拉切换 agent 时圆环切到该 agent 的采样值（无采样则占位）；「仅记录」评论不改变显示值
- [ ] 圆环不与发送/停止按钮重叠、不吃点击（textarea 右下角仍可正常聚焦输入）
- [ ] 窄窗口/长文本下不溢出，row 高度计算不被改变（`CHROME_PX` 数学不变）
- [ ] 采样上报失败（400/404/5xx）时，task 终态、transcript 与 UI 其它部分不受影响，仅圆环少一次刷新
- [ ] `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`、`go build ./... && go vet ./... && golangci-lint run ./...` 全绿

## Plan（可选）

1. kit：`@non-ui` 加 `accessory` + `pr` 查表 + 单测 → push，拿新 commit hash（详 design.md §2#8）
2. DB：迁移 `021_context_usage` + queries + `make sqlc`
3. daemon：`get_session_stats` 采样（首个 `agent_start` / `turn_end`）+ 解析 + best-effort 上报
4. server：新 route / upsert / `ui:context_usage` 广播 / 两个 DTO 带采样
5. renderer：`shared/protocol.ts` 契约 → store → `<ContextRing>` → `ConversationView` + `IssueDetail` 接入 → bump pin
6. 测试与闸门：见 design.md §7；手工用真实 pi 比对一次百分比

## 待定决策

（无：四项决策已全部拍板，见 Decisions）

## Decisions（可选）

- 分子取 pi 的 `get_session_stats.contextUsage`，不取 `task.result.usage`（终态累加值语义不同）。
- 分母由 pi 返回的 `contextWindow` 提供，不用 `agent.model → RuntimeModel.context_window` 反推。
- 落点走「改 `@non-ui` 加 `accessory` 插槽 + bump commit pin」（选项 A，用户 12-13 拍板）：几何/层叠/焦点由 kit 内部处理，不在 nontica 侧写违反 kit 「禁止覆盖内距」约定的 style 覆盖。
- 采样节奏：run 启动（**首个 `agent_start`**：此时 pi 已恢复会话，秒级就有值）+ 每次 `turn_end` 后一次（用户 12-13 拍板，选项 1 + 1b）。不引入定时器、不在 `message_update` 上采样：`turn_end` 是 pi 唯一「assistant 消息已落定」的边界，此时 `contextUsage` 稳定；`message_update` 的尾部估算会在流式中抖动。
- `agent_settled` 不再单独采样（实现期修正）：pi 报 settled 后 `internal/agent/pi.go` 立刻 `closeStdin()`，此时再写 `get_session_stats` 会与关闭竞争；而最后一个 `turn_end` 已经带着终态估算，settled 不会多出任何信息。
- 首屏与重连走落库（选项 b，用户 12-13 拍板）：conversation 行持久化采样，REST 回放首屏携带；不用易失的服务端内存缓存。
- 范围包含 issue 详情的 composer（选项 2，用户 12-13 拍板），采样按 (issue, agent) 分开存；面上表现为“选中 agent 的会话”。
