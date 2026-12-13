# 轮次结束后自动折叠执行过程

## Goal

一轮对话结束（不再进行中）后自动把该轮的执行过程整体收起，默认只留下 user 气泡与最终 result；展开后按时间顺序复原全部中间叙述与过程行。

## 现状（已核对代码）

- `ActivityRollup` 只做「窗口」折叠：折叠态显示最新 `ACTIVITY_WINDOW = 5` 行，超过 5 行才出现「展开全部 / 收起」按钮（`desktop/src/renderer/src/features/tasks/ActivityRollup.tsx:27-92`），窗口内永远至少有 5 行过程可见。
- 过程块没有「轮次已结束」的概念：`ActivityRollup` 只接收 `activities`。`MessageStream` 的 `streaming` / `running` 只用于最后一轮 final 文本块光标与 status 行丢弃（`MessageStream.tsx:105-135`、`round-layout.ts` 的 `LayoutRoundsOptions.running`）。
- 一个轮可以含多个过程块（被中间文本隔开），每个块各有自己的「执行过程 · 共 N 条」标题。
- 已完成的轮与进行中的最后一轮在渲染上没有区别；历史轮重进页面时同样显示最新 5 行过程。
- 轮级渲染入口：`RoundSegmentView` / `TaskTranscriptView` / `RoundSegmentsView`（`MessageStream.tsx:117-175`），被对话页历史轮、对话页 live turn、issue 详情 `RunBlock` 共用（`ConversationView.tsx:358-360`、`RunBlock.tsx:169`）。

## Requirements

- **R1 轮级折叠（方案 B，已拍板）**：一轮不再进行中时（不是最后一轮，或所属任务 `running === false`），该轮 `blocks` 中除最终 `final: true` 文本块外的全部内容——中间文本块 + 所有过程块——收进该轮一个折叠区。折叠态只渲染 user 气泡、最终 result（以及错误行），过程行与中间文本完全不渲染。
- **R2 折叠区标题**：`执行过程 · 共 N 条`，N = 该轮全部 `activities` 行数（`tool_group` 仍按一组计一行，与现有计数一致），右侧「展开 / 收起」按钮。整轮没有可折叠内容（无过程、无中间文本，如纯文本回复轮或只有 user 的轮）时不渲染折叠区。
- **R3 展开后按时间顺序复原**：按原 `blocks` 顺序渲染「中间文本 → 过程行 → 中间文本 → …」；过程行一次性全部列出，不再有块级「执行过程 · 共 N 条」标题、不再有二次 5 行窗口和「展开全部」，避免三层折叠。
- **R4 进行中的最后一轮保持现状**：最后一轮且任务 `running === true` 时不折叠；其每个过程块仍由 `ActivityRollup` 渲染，窗口最新 5 行 + 「展开全部 / 收起」。
- **R5 自动收起一次，手动选择保留**：live 轮变为 finished 时自动收起一次；用户之后手动展开/收起的轮，在流式追加、重渲染、切换轮次窗口后保持其选择（按轮稳定，不因重渲染重置）。
- **R6 覆盖范围**：对话页历史轮、对话页 live turn 结束瞬间、issue 详情 `RunBlock` 内的已完成轮；`RoundSegmentsView` 的 synthesized（queued turn）路径不受影响。
- **R7 不回退**：result 流式光标、错误行在折叠区外（`data-activity="error"`）、status 丢弃规则、`tool_group` 分组计数、「加载更早的 N 轮」窗口、自动滚动/回到底部行为保持不变。

## Acceptance Criteria

- [ ] **AC1** 一个已完成的轮（user + thinking + tool + final 文本）：默认只看到 user 气泡、final 文本、折叠标题「执行过程 · 共 N 条」；DOM 中不出现过程行与中间文本行。
- [ ] **AC2** 点「展开」后：全部过程行出现（不受 5 行窗口限制），中间文本按原时间顺序夹在过程行之间；点「收起」回到只有折叠标题 + result。
- [ ] **AC3** 进行中的最后一轮：过程块仍显示最新 5 行窗口与「展开全部」，没有轮级折叠标题；任务结束（`running` → false）后该轮自动收起。
- [ ] **AC4** 手动展开一个已完成轮后，追加新消息 / 重渲染，该轮保持展开；手动收起的 live 轮结束后保持收起。
- [ ] **AC5** 无可折叠内容的轮（纯文本回复、只有 user 气泡、synthesized 轮）不出现折叠标题。
- [ ] **AC6** 对话页历史轮与 issue 详情 `RunBlock` 已完成轮的行为与 AC1/AC2 一致。
- [ ] **AC7** `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿；`.nonllis/spec/frontend/component-guidelines.md` 更新为「轮级折叠 + live 轮窗口」的描述，不再写「ActivityRollup 永远显示最新 5 行」。

## 范围外

- 折叠/展开动画。
- 折叠状态持久化（写入 store / 后端）；只保留组件内会话期状态。
- 改变 `ACTIVITY_WINDOW = 5` 或 `tool_group` 分组规则。
- 后端 / DB / 协议改动。

## Plan

1. `MessageStream.tsx`：`RoundSegmentView` 增加 `live` 判定（`running === true && 最后一轮`）；实现轮级折叠容器（标题 + 展开/收起 + 条件渲染），live 轮走现有逐块 `ActivityRollup` 路径。`TaskTranscriptView` / `RoundSegmentsView` 透传 `running`。
2. `ActivityRollup.tsx`：抽出「只渲染过程行、无标题、无窗口」的复用出口（导出 `ActivityRows` 或等价 props），供轮级展开使用；live 轮的窗口逻辑不变。
3. `MessageStream.test.tsx`：既有 5 行窗口 / 分组计数 / 边界用例改为显式渲染进行中的轮（`running`），新增 AC1–AC6 用例（含展开后时间顺序、自动收起一次、手动状态保留、无可折叠内容不渲染标题）。
4. `.nonllis/spec/frontend/component-guidelines.md`：更新 ActivityRollup / 轮级折叠约定。
5. `pnpm -C desktop exec tsc --noEmit` + `pnpm -C desktop test`，`nonllis-check`，提交。

## Decisions

- **D1**（用户拍板，方案 B）整轮折叠：已完成的轮只显示 user 气泡 + 最终 result（+ 错误行），中间叙述与过程一起收进轮级折叠区；进行中的最后一轮保持展开。
- **D2** 展开后不做二次窗口：轮级展开即全部过程行，避免「展开 → 5 行 → 展开全部」三层折叠。
- **D3** 折叠态不渲染（而非 CSS 隐藏）过程 DOM：省掉历史轮的行渲染开销，代价是过程行内部展开状态在收起后丢失——可接受。
