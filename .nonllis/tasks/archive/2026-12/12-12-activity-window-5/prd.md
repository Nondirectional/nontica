# 执行过程默认折叠为最新 5 条

## Goal

把会话执行过程（`ActivityRollup`）的默认折叠窗口从 15 条收到 5 条：一个回合里步骤稍多时，默认视线只落在最近的几步上，最终回复更靠近过程块，不被长列表挤下去；完整过程仍可一键展开。

## 现状

- 窗口常量 `ACTIVITY_WINDOW = 15`（`desktop/src/renderer/src/features/tasks/ActivityRollup.tsx:28`），折叠态只显示最新 15 行，超过才出现「展开全部 / 收起」。
- 「连续执行合并记为一条」已是现状：`round-layout.ts` 的 `groupConsecutiveTools` 把连续同名工具调用合成一个 `tool_group`，窗口与「共 N 条」都按**组**计数，不按成员（`MessageStream.test.tsx`「counts groups, not members, towards the 15-row window」）。
- 测试断言均引用 `ACTIVITY_WINDOW` 常量，但测试名 / 注释 / 头注释、`MessageStream.tsx` 头注释、`.nonllis/spec/frontend/component-guidelines.md` 里写死了「15」。

## Requirements

- **R1** `ACTIVITY_WINDOW` 由 15 改为 5；折叠态只显示每个过程块最新的 5 行，早于窗口的行不渲染。
- **R2** 其余行为不变：仍按块计数（一个回合三个过程段 = 三个标题）；「执行过程 · 共 N 条」的 N 仍是该块全部行数；行数 > 窗口时显示「展开全部 / 收起」；`tool_group` 仍按一组计一行。
- **R3** 代码注释、测试名 / 注释、`.nonllis/spec/frontend/component-guidelines.md` 中写死的「15」同步为 5（或改为不写死数字、引用常量）。

## Acceptance Criteria

- [x] AC1 一个过程块有 6 行时：默认只渲染 5 行（最新 5 行），标题显示「共 6 条」，出现「展开全部」。
- [x] AC2 一个过程块有 ≤ 5 行时：全部渲染，无「展开全部」按钮。
- [x] AC3 点「展开全部」渲染该块全部行，点「收起」回到最新 5 行。
- [x] AC4 连续同名工具调用仍合并为一组计一行（16 组 + 16 thinking 的既有用例：折叠 5 行、展开 32 行、标题「共 32 条」）。
- [x] AC5 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。
- [x] AC6 仓库内除 git 历史 / 归档任务外，不再有把执行过程窗口描述为 15 的残留（`rg -n 'newest 15|15-row|= 15|共 15'` 在 `desktop/src` 与 `.nonllis/spec` 下无命中）。

## Plan

1. `ActivityRollup.tsx`：`ACTIVITY_WINDOW = 5`，头注释 15 → 5。
2. `MessageStream.test.tsx`：测试名与注释 15 → 5；按新窗口重算各用例里写死的「最新 N 行 / 第几行可见」期望。
3. `MessageStream.tsx` 头注释、`.nonllis/spec/frontend/component-guidelines.md` 同步。
4. 跑 tsc + vitest；`nonllis-check`；提交。

## Decisions

- **D1**（用户拍板）保留折叠语义（方案 A）：默认最新 5 条 + 「展开全部 / 收起」，不做硬截断。
- **D2** 「展开全部」按钮的显隐规则不变（行数 > 窗口即出现）。阈值降低后它会更常见，属预期；是否弱化样式不在本任务范围。
