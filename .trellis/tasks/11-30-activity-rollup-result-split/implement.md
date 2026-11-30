# 实施计划：活动聚合组件 + 结果 Markdown 分离

对应 `prd.md`（R1–R5 / AC1–AC6）与 `design.md`（§3 round-layout、§4 ActivityRollup、§5 MessageStream、§6 ConversationView、§7 测试）。

## 前置

- [x] 基线：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿，记录数字。
- [ ] `git status` 干净（用户红线：不 commit，仅确认工作区起点）。

## M1 纯函数 `round-layout.ts`（R1 / design §3）

- [x] 1.1 新建 `features/tasks/round-layout.ts`：`TurnRange`（从 transcript.ts 迁移）、`Activity` / `RoundError` / `RoundSegment` 类型、`layoutRounds(messages)`、`promptOnlySegment(taskId, prompt)`、`summarizeForList`（单行化 + truncate 60，若放组件侧则跳过）。
- [x] 1.2 新建 `round-layout.test.ts`：design §7 表 13 用例。
- [x] 1.3 `pnpm -C desktop exec vitest run src/renderer/src/features/tasks/round-layout.test.ts` 全绿。

回滚点：纯新增文件，可整体删除。

## M2 组件 `ActivityRollup.tsx`（R2 / design §4）

- [x] 2.1 新建 `features/tasks/ActivityRollup.tsx`：`ACTIVITY_WINDOW = 15`、头部计数 + 展开全部/收起（Button ghost sm）、`ActivityRow`（memo + 图标查表 + `data-activity`）、`ToolDetail`（迁移现 `ToolRow` 的 Disclosure 内容：INPUT/OUTPUT/已截断/无结果/无调用）。
- [x] 2.2 复用 `toolCallSummary`（活动构造时已在 round-layout 算好 summary）；`truncate` 复用 pair-tool-calls 导出。
- [x] 2.3 tsc 0 错误。

回滚点：纯新增文件。

## M3 `MessageStream` 重构（R3 / design §5）

- [x] 3.1 `MessageStream.tsx`：导出 `TaskTranscriptView({ messages, streaming })`（内部 `useMemo(() => layoutRounds(messages), [messages])`）；每段 UserBubble / ActivityRollup / 结果 Markdown / ErrorLine；光标规则；外壳（窗口/autoScroll/加载更多/回到底部/暂无消息）保留。
- [x] 3.2 删除 `TurnView` / `areTurnsEqual` / `AssistantTurnBody` / `SystemLine` / `ToolRow`（`ToolOutput` 迁至 ActivityRollup）；删除 `transcript.ts` + `transcript.test.ts`。
- [x] 3.3 重写 `MessageStream.test.tsx`（design §7 的 MessageStream 清单）。
- [x] 3.4 `TaskDetail.tsx` / `IssueDetail.tsx` 无需改（仍 `<MessageStream taskId streaming>`）；确认 import 无残留。
- [x] 3.5 tsc 0 错误 + `pnpm -C desktop exec vitest run src/renderer/src/features/tasks/` 全绿。

回滚点：3.1–3.3 一个逻辑单元，revert MessageStream.tsx + 删 round-layout 依赖即可。

## M4 `ConversationView` 接入（R4 / design §6）

- [x] 4.1 `ConversationView.tsx`：replay 轮 / 直播轮改 `TaskTranscriptView`；队列轮回退 `promptOnlySegment`；`lastNodeKey` 新格式；删除 `TurnView`/`groupTurns` import。
- [x] 4.2 `ConversationView.test.tsx`：fixture `'assistant'` → `'text'`；「正在想」断言改 `.markdown-body`；队列轮回退、409、加载更早消息用例不回归。
- [x] 4.3 `App.test.tsx`：user 气泡 → 结果 markdown 断言。
- [x] 4.4 tsc 0 错误 + `pnpm -C desktop test` 全绿。

回滚点：4.1 单文件 revert。

## 收尾

- [x] 5.1 全量门禁：`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`。
- [ ] 5.2 真机点验（无 display，转人工清单交用户）：①长任务详情页过程聚合 ≤15 条可展开、结果 markdown、错误行在结果下方；②对话页 replay/直播轮同构；③流式光标只在最后一段非空结果上闪。
- [x] 5.3 trellis-update-spec：重写 `component-guidelines.md`「Message stream」节（round-layout/ActivityRollup/TaskTranscriptView 取代 groupTurns/TurnView 描述）；如有残留 groupTurns 引用一并清理。
- [x] 5.4 journal / prd AC 勾选（AC 已全勾）；commit 440971b + 0c23b0c。

## 验证命令

```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test
```
