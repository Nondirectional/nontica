# 修复按钮文案在 flex 行内换行（@non/ui Button 禁止收缩与断行，升级至 v0.7.1）

## Goal

桌面端任何 flex 行内的 `@non/ui` `Button` 文案都不再被挤压成两行——以「新建项目」弹窗里的「选择目录…」按钮为验收样本；同时让同一行的 `Input` 成为可收缩的一方，使「输入框可缩、按钮不可缩」的分工明确。

## Background

- 用户报告（m00001）：新建项目弹窗内「选择目录…」按钮的文字会换行。
- 根因：`@non/ui` `src/components/ui/Button.tsx` 渲染的是裸 `<button>`，基类串里没有 `whitespace-nowrap`、`shrink-0`、`inline-flex`。作为 flex item 时默认 `flex-shrink: 1`，空间不足时被压缩得比内容窄；中文文案又可在任意字符间断行，于是出现两行。
- 对照：同库 `IconButton.tsx` 的基类已是 `inline-flex shrink-0 items-center justify-center`，`Badge.tsx` 也带 `whitespace-nowrap`——「按钮不可收缩」在库里本是既定做法，`Button` 是遗漏。
- 只加 `whitespace-nowrap` 不加 `shrink-0`：按钮被压扁、文字溢出边框；只加 `shrink-0` 不加 `whitespace-nowrap`：仍可能断行。两者必须成对出现（m00021）。
- 触发点：`desktop/src/renderer/src/features/projects/ProjectDialog.tsx:228` 的 `<div className="flex items-center gap-2">` 里，`Input`（无 `min-w-0`）与 `Button`「选择目录…」同行。长路径会撑开输入框（flex item 默认 `min-width: auto`），进一步挤压按钮。
- 组件库现状：本机克隆 `/Users/non/Projects/non-ui-kit`，`master` 与 `origin/master` 同步、工作区干净；`package.json` 版本 `0.7.0` = tag `v0.7.0`。桌面端锁定在 `v0.6.0`（commit `29270c516c8504caa267f1dc22b792e482732395`），`origin/master` 只比它多一个 commit（`8a052a2`，AppDialog `width="xl"`，纯新增）。
- 发布约定（库 `README.md` §升级）：改包 → 更新 `CHANGELOG.md` → 打 tag `vX.Y.Z` → 消费方改 pin 升级。

## Requirements

- **R1（non-ui-kit）`Button` 基类补齐**：每个变体 × 尺寸的类串共享的行为类统一加入 `inline-flex items-center justify-center shrink-0 whitespace-nowrap`（`justify-center` 保持与原生 `<button>` 文字居中一致的默认观感，调用方传 `w-full` 时不跑偏）。
- **R2（non-ui-kit）loading spinner 对齐改造**：spinner 与文案改为 flex 容器内的 `gap-1.5` 对齐，删除手工维护的 `mr-1.5` 与 `align-[-2px]`；视觉结果不变（spinner 在文案左侧、垂直居中）。
- **R3（non-ui-kit）回归测试**：`src/components/ui/Button.test.tsx` 新增用例，断言各变体/尺寸基类含 `whitespace-nowrap`、`shrink-0`、`inline-flex`；loading 时按钮同时含 `gap-1.5`、spinner 不再带 `mr-1.5` / `align-[-2px]`。
- **R4（non-ui-kit）版本与发布**：`package.json` 版本 → `0.7.1`，`CHANGELOG.md` 新增 `## 0.7.1` 条目（说明原因、改动、兼容性：无 API 变化，调用方无需改动；唯一可见差异是按钮文案不再换行/被压扁）；提交并打 tag `v0.7.1`；推送 `master` 与 tag。
- **R5（nontica/desktop）升级依赖**：`desktop/package.json` 的 `@non/ui` pin 改为新 tag 对应的 commit hash，`pnpm install` 更新 `pnpm-lock.yaml`。
- **R6（nontica/desktop）输入框可收缩**：`ProjectDialog.tsx` 根目录行的 `<Input>` 加 `className="min-w-0 flex-1"`，与按钮形成「输入框可缩、按钮不可缩」的分工。
- **R7（nontica/desktop）验证**：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。

## Acceptance Criteria

- [ ] **AC1** 库 `Button.tsx` 渲染出的 `<button>`（任意 variant × size）className 含 `whitespace-nowrap`、`shrink-0`、`inline-flex`、`items-center`；`pnpm -C /Users/non/Projects/non-ui-kit test` 全绿。
- [ ] **AC2** 库 loading 态：按钮 className 含 `gap-1.5`，spinner `span[aria-hidden="true"]` 的 className 不含 `mr-1.5` 与 `align-[-2px]`。
- [ ] **AC3** 库 `package.json` `version` 为 `0.7.1`；`CHANGELOG.md` 顶部有 `## 0.7.1` 条目；存在 tag `v0.7.1` 指向该提交，且 `origin/master` 与 `origin` 上的 `v0.7.1` 已推送。
- [ ] **AC4** `desktop/package.json` 中 `@non/ui` 指向 `v0.7.1` 对应的 40 位 commit hash；`pnpm-lock.yaml` 同步更新。
- [ ] **AC5** `ProjectDialog.tsx` 根目录行的 `<Input id="project-root-path">` 含 `min-w-0 flex-1`。
- [ ] **AC6** `pnpm -C desktop exec tsc --noEmit` → 0 errors；`pnpm -C desktop test` → 全部通过。
- [ ] **AC7** （手动，可选）桌面端打开「新建项目」弹窗：窄窗口下「选择目录…」保持单行，输入框被压缩而按钮不变形。

## Out of Scope

- 不在 nontica 仓库里给各处 `<Button>` 逐个加 `className="shrink-0 whitespace-nowrap"`（方案 A），也不加全局 CSS 选择器兜底（方案 C）——修复点在组件库单一来源（方案 B，用户 m00022 确认）。
- 不改 nontica 应用侧各处 `<Button>` 的布局类（方案 A）已由上一条覆盖；本次基类新增的 `gap-1.5` 会让「图标 + 文案」按钮（`ProjectList.tsx` / `ConversationList.tsx` / `IssuesPage.tsx` / `IdleAutoRunDialog.tsx` 的 `IconPlus` + 文字）多出 6px 间距并让图标垂直居中——这是可见变化但属改进，本次不调整这些调用点，CHANGELOG 措辞待下次发版勘误。
- 不处理 `AppDialog` 之外的弹窗宽度策略。

## Notes

- 决策记录：用户 (m00022) 选择方案 B（组件库源头修复）；(m00040) 确认接受桌面端从 `v0.6.0` 直接升到 `0.7.x`（顺带引入 `v0.7.0` 的 `AppDialog width="xl"`，纯新增），并同意「nontica 建轻量任务留痕、non-ui-kit 沿用直接提交 + 版本号进 commit message 的惯例」。
- semver：纯缺陷修复 + 内部对齐方式调整，无 API 变化 → patch（`0.7.1`）。
- 库仓库 `master` 直接提交是既有惯例（历史 release commit 均直接落在 `master` 并打 tag）。
