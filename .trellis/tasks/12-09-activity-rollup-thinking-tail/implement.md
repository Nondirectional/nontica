# 实施计划：执行过程块化布局 + thinking 尾行摘要

对应 `prd.md`（R1–R5 / AC1–AC8）与 `design.md`（§2 round-layout、§3 MessageStream、§4 ActivityRollup、§5 ConversationView、§6 测试）。

## 前置

- [x] 基线：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 52 文件 / 704 用例通过（12-09 M0）。
- [ ] 工作区有 42 个未提交改动（12-08 Agent 项目绑定任务进行中）。本任务只动 `features/tasks/{round-layout.ts,ActivityRollup.tsx,MessageStream.tsx}` + `ConversationView.tsx` + 对应测试 + `component-guidelines.md`，与 12-08 的改动文件（`agents/`、`api/client.ts`、`protocol.ts`、后端）不重叠；**提交时只 add 本任务文件**，不要 `git add -A`。

## M0 基线

- [x] 0.1 `pnpm -C desktop test 2>&1 | tail -5`，记录文件数 / 用例数 / 耗时。

## M1 `round-layout.ts`（R2 / design §2）

- [x] 1.1 类型：新增 `ActivityBlock` / `TextBlock` / `RoundBlock`；`RoundSegment` 加 `blocks`；`Activity` 联合移除 `text`。
- [x] 1.2 fold：按 design §2.1 表改写 `case 'thinking' | 'tool' | 'status' | 'text'`，维护 `currentActivity` / `currentText` / `statusIndices`。
- [x] 1.3 轮末：status 丢弃（按块）→ 分组（按块）→ 派生 `activities` / `result` / `resultRange`（design §2.2）。
- [x] 1.4 `promptOnlySegment` → `blocks: []`。
- [x] 1.5 `round-layout.test.ts`：既有用例改读派生字段 / `blocks`；新增 AC2（五块序列）、AC3（status / error 不打断文本合并、thinking 是边界、分组不跨块）。
- [x] 1.6 `pnpm -C desktop exec vitest run src/renderer/src/features/tasks/round-layout.test.ts` 全绿。

回滚点：1.1–1.5 一个逻辑单元（`git checkout -- features/tasks/round-layout.ts round-layout.test.ts`）。

## M2 `ActivityRollup.tsx`（R1 + R3 / design §4）

- [x] 2.1 新增导出 `thinkingSummary`；`ActivityRow` 的 thinking 分支改用；`status` 继续 `summarizeForList`。
- [x] 2.2 删除 `ICONS.text`、`IconChat` 导入、switch `case 'text'`、展开态的 `text` 条件；exhaustive default 保持。
- [x] 2.3 `MessageStream.test.tsx` 新增 AC1 用例（尾行 / 追加后切换 / 单行截断 / 展开全文）。

回滚点：单文件 revert。

## M3 `MessageStream.tsx`（R3 / design §3）

- [x] 3.1 抽出 `AssistantBlock`（今天 result 的容器，含 hover 戳 + `Markdown` + `data-turn="assistant"`）；`RoundSegmentView` 改 `blocks.map`；key 规则见 design §3。
- [x] 3.2 `RoundSegmentsView`：`streaming` 下发条件不变（最后一轮 + `result !== ''`），块内 `&& block.final`。
- [x] 3.3 `MessageStream.test.tsx`：「intermediate text in activity list」反转为 AC4；15 条窗口用例改交替 thinking/tool；新增 AC5（中间块无光标 / 末尾 tool 无光标 / 只有 final 块有光标）；AC7（纯文字轮、错误行位置）不回归。
- [x] 3.4 `pnpm -C desktop exec tsc --noEmit` 0 错误 + `pnpm -C desktop exec vitest run src/renderer/src/features/tasks/` 全绿。

回滚点：3.1–3.3 一个逻辑单元。

## M4 `ConversationView.tsx`（R4 / design §5）

- [x] 4.1 `nodeKey` 的 `last.activities.length` → `last.blocks.length`。
- [x] 4.2 `pnpm -C desktop exec vitest run src/renderer/src/features/conversations/ src/renderer/src/features/issues/RunBlock.test.tsx src/renderer/src/App.test.tsx` 全绿（AC6 / AC7 两处接入）。

回滚点：单文件 revert。

## 收尾

- [x] 5.1 全量门禁：`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`；`grep -n IconChat src/renderer/src/features/tasks/ActivityRollup.tsx` 无结果（AC8）。
- [ ] 5.2 真机点验（无 display，转人工清单交用户）：①对话页发一条会触发多次工具调用的消息，观察「文本 → 过程 → 文本 → 过程 → 最终回复」顺序、中间文本为 Markdown、光标只在最后一段文本上；②thinking 流式期间折叠行跟到最新一行；③issue 运行详情展开 RunBlock 同构；④streaming 中 text 被 tool 降级时光标消失、文本块不重挂（选中文字不丢）。
- [x] 5.3 trellis-update-spec：重写 `component-guidelines.md`「Message stream」节——`RoundSegment.blocks`、`Activity` 去 `text`、`thinkingSummary`、`data-activity` 集合变更、`nodeKey` 新格式；清理「`data-activity="thinking|tool|tool_group|text|status"`」与「intermediate text → pre-wrap full text」的旧描述。
- [ ] 5.4 prd AC 勾选；commit（只 add 本任务文件，见前置）。

## 验证命令

```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test
pnpm -C desktop exec vitest run src/renderer/src/features/tasks/
pnpm -C desktop exec vitest run src/renderer/src/features/conversations/ src/renderer/src/features/issues/RunBlock.test.tsx src/renderer/src/App.test.tsx
```

## 子代理派发约束（acp_delegate）

- research → `researcher`，implement → `worker`，check → `reviewer`（全局规则：不用 trellis-* 子代理）。
- 每次 dispatch 的 task 文本必须自包含：active task 路径、prd / design / implement 的绝对路径、要改的文件绝对路径、验证命令；并声明「不要 git commit」「不要动 12-08 任务的改动文件」。
