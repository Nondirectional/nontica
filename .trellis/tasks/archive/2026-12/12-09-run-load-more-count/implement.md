# 实施计划：thinking 按行缓冲 + MessageStream 按轮切窗

对应 `prd.md`（R1–R4 / AC1–AC11）与 `design.md`（§1 采集端、§2 前端、§4 回滚）。

## 前置

- [x] 基线（12-09 M0）：`go build ./...` 0 错误；`go vet ./internal/agent/` 无告警；`go test ./internal/agent/ -race` 29 通过；`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 52 文件 / 710 通过 / 7 skipped。
- [x] 工作区有 43 个未提交改动（12-08 Agent 项目绑定进行中）→ **已改用 worktree 隔离**：`/Users/non/Projects/nontica-run-load-more-count`，分支 `feat/run-load-more-count`，基于 `main@5254221`；`desktop/node_modules` 符号链接到主工作区（codeload tarball integrity 不符，不重装），worktree 内 `pnpm exec/test` 不可用，统一走 `./node_modules/.bin/{tsc,vitest}`。本任务只动 `internal/agent/pi_thinking.go`（新）、`internal/agent/pi.go`、`internal/agent/pi_thinking_test.go`（新）、`internal/agent/pi_test.go`、`desktop/src/renderer/src/features/tasks/round-window.ts`（新）、`round-window.test.ts`（新）、`MessageStream.tsx`、`MessageStream.test.tsx` + 三份 spec。与 12-08 的改动文件**不重叠**（已核：`git status` 中无 `internal/agent/`、无 `features/tasks/`）。**提交时只 add 本任务文件**，不要 `git add -A`。

## M0 基线

- [x] 0.1 记录上述数字。

## M1 采集端行缓冲（R1 / design §1）

- [x] 1.1 新建 `internal/agent/pi_thinking.go`：`piThinkingLineMaxBytes = 8192`、`drainPiThinkingLines`、`flushPiThinkingLines`、`takePiThinkingLines`、`piThinkingCut`（UTF-8 安全切点，design §1.2）。文件头注释说明 D1 / D2 与「每行含结尾 `\n`、渲染层无分隔符直连」的契约。
- [x] 1.2 新建 `internal/agent/pi_thinking_test.go`（表驱动）：
  - AC1 三段 delta 序列的逐段返回值 + flush + Join 无损；
  - AC2 一万个 `"x"` 无换行 → 元素 ≤ 8192 字节、Join 无损；
  - 多字节边界：`strings.Repeat("中", 5000)`（15000 字节）→ 元素 1 长度 8190（2730 个完整 rune），元素 2 长度 6810，Join 无损，`utf8.ValidString` 每个元素；
  - `\r\n` 原样随行；
  - 空 buf flush → nil；`visibleRounds` 式防御不涉及。
- [x] 1.3 `pi.go` 四处接线（design §1.3）：声明 `thinkingBuffer`；`turn_start` 在 `Reset()` 之前 flush 发送；`thinking_delta` 改走 `drainPiThinkingLines`；新增 `case "thinking_end"` flush；流末 `flushPiTextBuffer` 之后 flush thinking。
- [x] 1.4 `pi_test.go` 新增源码 guard `TestPiThinkingDeltaBuffered`（沿用 `TestPiAgentStartForwardsNoMessage` 的读源码模式）：
  - `thinking_delta` 分支：不含 `Content: d}`（直发形态），含 `drainPiThinkingLines`；
  - `thinking_end` 分支含 `flushPiThinkingLines`；
  - `turn_start` 分支中 `flushPiThinkingLines` 的下标 < `textBuffer.Reset()` 的下标。
- [x] 1.5 `go build ./... && go vet ./internal/agent/ && go test ./internal/agent/ -race` 全绿。

回滚点：1.1–1.4 一个逻辑单元（`git checkout -- internal/agent/pi.go internal/agent/pi_test.go && rm internal/agent/pi_thinking*.go`）。

## M2 前端按轮切窗（R2 / design §2）

- [x] 2.1 新建 `features/tasks/round-window.ts`：`roundStarts`、`visibleRoundSlice`、`WINDOW_STEP_ROUNDS = 50`（design §2.1）。
- [x] 2.2 新建 `features/tasks/round-window.test.ts`：AC5 三组输入；`visibleRoundSlice` 空 / 1 轮 / 51 轮取 50 / `visibleRounds = 0` 防御。
- [x] 2.3 `MessageStream.tsx`：删 `WINDOW_STEP`；状态改 `visibleRounds`；`visible` / `hiddenRounds` 按 design §2.2；按钮文案「加载更早的 {hiddenRounds} 轮」；头部注释同步。
- [x] 2.4 `MessageStream.test.tsx`：
  - 改写 `:394-412`「shows 加载更多」→ AC6：51 轮（每轮 user + 1 thinking）→ 「加载更早的 1 轮」→ 点击 → 按钮消失、`user-bubble` 数 51、首气泡内容在 DOM；
  - 新增 AC7：`[user, thinking×600, user, text]` → 无「加载更早」按钮；
  - 新增 AC8：60 轮 → 可见部分 50 轮，`container.querySelector('[data-turn="user"]').textContent` 是第 11 轮的 user 文本（前 10 轮被裁）；
  - 文件头注释补「window cuts on round boundaries」。
- [x] 2.5 `pnpm -C desktop exec tsc --noEmit` 0 错误 + `pnpm -C desktop exec vitest run src/renderer/src/features/tasks/ src/renderer/src/features/issues/RunBlock.test.tsx src/renderer/src/features/issues/IssueDetail.test.tsx` 全绿（R3.5 不回归）。

回滚点：2.1–2.4 一个逻辑单元（`git checkout -- features/tasks/MessageStream.tsx features/tasks/MessageStream.test.tsx && rm features/tasks/round-window*.ts`）。

## 收尾

- [x] 3.1 全量门禁：`go build ./... && go test ./internal/agent/ ./internal/daemon/ -race`；`pnpm -C desktop exec tsc --noEmit`；`pnpm -C desktop test`。记录文件数 / 用例数。
- [x] 3.2 trellis-update-spec（R4）：
  - `backend/quality-guidelines.md:77` Message kinds —— text 逐 delta / thinking 按行（`pi_thinking.go`、上限 8 KiB UTF-8 安全切、flush 时机、`thinking_end.content` 刻意不对账）；注明修订自 12-09-run-load-more-count 及原因；
  - `frontend/component-guidelines.md:30` E1 —— 补「采集粒度：thinking 每行一条（12-09），text 仍逐 delta；渲染层归并规则不变」；
  - `frontend/component-guidelines.md:37` Long histories —— 「latest 50 **rounds**」「加载更早的 N 轮」「`roundStarts` 切轮边界」；
  - `rg -n "500 \*\*messages\*\*|WINDOW_STEP\b" .trellis/spec/ desktop/src/` 无结果（AC10）。
- [x] 3.3 prd AC1–AC10 勾选；AC11 真机清单交用户（无 display 无法自动验证，**不得声称已验证**）。
- [ ] 3.4 commit（待主会话执行）（只 add 本任务文件；建议拆两个 commit：`feat(agent): thinking 按行缓冲入库`、`fix(desktop): run 转录加载更多按轮计数`）。

## 验证命令

```bash
go build ./... && go vet ./internal/agent/ && go test ./internal/agent/ -race
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop exec vitest run src/renderer/src/features/tasks/
pnpm -C desktop test
rg -n "500 \*\*messages\*\*|WINDOW_STEP\b" .trellis/spec/ desktop/src/
```

## 风险文件 / 回滚点

| 文件 | 风险 | 回滚 |
|---|---|---|
| `internal/agent/pi.go` | `turn_start` flush 顺序错误会丢上一轮最后一行 thinking | 源码 guard 测试钉住；单文件 revert |
| `internal/agent/pi_thinking.go` | UTF-8 切点 | AC2 多字节用例 |
| `MessageStream.tsx` | `hiddenRounds` 在流式时跳动 | 与今天 `hiddenCount` 行为一致（容量语义）；AC6/AC8 |
| 三份 spec | 与 12-08 任务同时改 `component-guidelines.md`（12-08 改的是 AgentDialog 节） | 只改 Message stream / Long histories 段落；`git add -p` |

## 子代理派发约束（acp_delegate）

- research → `researcher`，implement → `worker`，check → `reviewer`（全局规则：不用 trellis-* 子代理）。
- 每次 dispatch 的 task 文本必须自包含：active task 路径 `/Users/non/Projects/nontica/.trellis/tasks/12-09-run-load-more-count`、prd / design / implement 的绝对路径、要改的文件绝对路径、验证命令；并声明「不要 git commit」「不要动 12-08 任务的改动文件（`internal/handler/`、`features/agents/`、`api/client.ts`、`shared/protocol.ts` 等）」。
- M1 与 M2 互不依赖，可并行派发两个 `worker`。


## 实施记录（12-09）

- M1 / M2 由两个 `worker` 并行派发，文件集零交集，均一次通过。
- `reviewer` 完工评审结论「需修后提交」，两条应修均已修（主会话直接改）：
  1. 源码 guard `TestPiThinkingDeltaBuffered` 对「改名直发」变异失效——分支里的中文注释本身就含 `drainPiThinkingLines`，`strings.Contains` 永真。修法：`piSourceCaseBranch` 先剥 `//` 行注释（`piLineCommentRE`）；直发检测改为 `piDirectSend`（正则取 `Content: <ident>`，排除 range 元素 `line`）；分支终点同时认「同缩进 `case`」与「同缩进 `}`」（gofmt 把 switch 体闭合括号与 case 对齐，否则内层最后一个 case 会切到文件末尾）。**三种变异全部实证被抓**：改名直发 `Content: chunk}`、`turn_start` flush 颠倒、`thinking_end` 偷读 content。
  2. `piThinkingCut` 对非法 UTF-8（整串续字节）回退到 0 → `takePiThinkingLines` 死循环。生产不可达（`json.Unmarshal` 规整非法序列，reviewer 实测），但防御成本一行：回退下界改为 `1`；新增回归用例（`"\x80"`×8202 → 11 块，终止）。
- 门禁最终值：`go test ./internal/agent/ ./internal/daemon/ -race` 189 通过（基线 188）；`go vet ./...` 0；本任务 Go 文件 gofmt 干净（`internal/handler/conversation.go` 的 gofmt 告警是 `main@5254221` 自带，与本任务无关）；tsc 0 错误；vitest 54 文件 / 721 通过 / 7 skipped（基线 52 / 710）。
- R4 spec 三处已同步（`backend/quality-guidelines.md` Message kinds + 新增「Thinking 粒度」code-spec 段；`frontend/component-guidelines.md` :30 E1 补充、:37 Long histories 改为 50 rounds + `round-window.ts` 契约）。
- 独立核实（reviewer 之外）：pi 1.x 的 Anthropic / OpenAI-completions provider 在 `content_block_stop` / `finishBlock` 时发 `thinking_end`，含 error 路径；`runLoop` 在 steering / follow-up 消费队列时必发 `turn_start`。D1 的「`thinking_end` 可靠」假设成立。
