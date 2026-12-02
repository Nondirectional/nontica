# 合并连续命令执行为一行（可展开）

## Goal

对话 / 任务 transcript 的「执行过程」列表里，agent 连续执行的多条命令（典型为
`bash ls` → `bash rg …` → `bash cat …`）目前每条各占一行，把真正的思考 / 中间
结论淹没。要把**连续同工具**的调用折叠成一行「`bash ×N` + 概要串联」，点击展开
回到现有的逐条 `ActivityRow`（每条仍可再展开 INPUT/OUTPUT）。纯渲染层改动，
任务详情（`MessageStream`）与对话视图（`ConversationView` → `TaskTranscriptView`）
同时生效。

## Background（已核实）

- 现链路：`features/tasks/round-layout.ts` `layoutRounds()` 把一轮的 `Message[]`
  折叠成 `Activity[]`；`tool` activity = `pairToolCalls` 配好对的一个
  `tool_use`/`tool_result`，**一行一个**；`features/tasks/ActivityRollup.tsx`
  `ActivityRow` 用 `Disclosure variant="plain"` 渲染，`data-activity="tool"`。
- `layoutRounds` 已经在合并连续同 kind 的 `text` / `thinking`（无分隔符直连），
  **但 tool 不合并**——这就是刷屏的来源。
- 结果锚点是**该轮最后一个 tool 项**（`lastToolIndex`）：其后的 text 是最终回复。
  分组不能改变这个锚点。
- `status` 行在一轮有真实工作后会被整轮丢弃（12-02-drop-running-status-row），
  丢弃发生在 fold 之后、`statusIndices` 过滤——**分组必须放在丢弃之后**，
  否则一个残留 status 会把本该连续的两条命令切成两组。
- `ACTIVITY_WINDOW = 15` 以 activity 计数；折叠态显示 `slice(-15)`，头部
  「执行过程 · 共 N 条」用 `activities.length`。
- 现有摘要：`toolCallSummary(tool, input)` = 工具名 + 首个命中
  `path / command / file_path / pattern / url / query / name / id` 的字符串参数，
  截 60 字（`pair-tool-calls.ts`）。bash 的 input 形状来自 pi 的
  `tool_execution_start` 事件 → `params map[string]any`（`internal/agent/pi.go`
  `tool_execution_start` 分支），实际 key 为 `command`。
- `ConversationView.tsx:345` 的 replay 轮 / 直播轮都走共享的 `TaskTranscriptView`，
  `lastNodeKey` 以 `rounds / lastActivities / result` 结构 identity 驱动贴底——
  **组数变化 = 结构变化**，贴底语义自然跟上，不需要额外处理。
- kit `Disclosure`（`node_modules/@non/ui/src/components/ui/Disclosure.tsx`）：
  受控 `open + onOpenChange` 与非受控 `defaultOpen` 均可，`variant="plain"|"card"`，
  summary 右侧自带旋转 chevron，有 `actions` 槽。无需改 kit。
- 测试面：`round-layout.test.ts`（19 用例，纯函数）、`MessageStream.test.tsx`
  （13 用例，`data-activity` / `span.truncate` / `共 N 条` 断言）、
  `ConversationView.test.tsx` / `App.test.tsx` 只用 `data-turn` / `data-turn-status` /
  `user-bubble`，不受影响。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | 分组在 `round-layout.ts` 的 fold 末尾（status 丢弃**之后**）做，产出新 kind `tool_group { tool, tools: ToolActivity[] }`；`tool`（单个）kind 保留不动 | 已确认 |
| D2 | **按工具名分组**：连续且 `tool` 相同的 ≥2 个 tool activity 合成一组；不同工具名 / text / thinking 都是分隔符。理由：`read ×5` 比「工具 ×5」信息量大；混工具展开后视觉是乱的 | 已确认（用户 12-02「OK，按你建议的来」） |
| D2a | 单条（组里只有 1 个）**不显示 `×1`**，折叠行与今天的 `tool` 行视觉完全一致（实际不生成组，仍为 `tool` kind） | 已确认 |
| D3 | **所有工具一视同仁**，不特判 bash。理由：`read`/`edit` 连续 5 次同样刷屏；统一规则更简单、测试更少 | 已确认 |
| D4 | 折叠行 = `IconPipeline` + **工具名** + `×N` 徽标 + 各条概要串联（` · ` 连接，整体截 60 字），如「bash ×3  ls -la · rg foo · cat bar.ts」 | 已确认 |
| D5 | 组内任一条若 `result === null`（正在执行、无结果）→ 该组**默认展开**。理由：否则当前正在跑的命令藏在折叠里，用户以为卡住。~~跑完自动收起~~ **已改为不自动收起**（review 12-02）：非受控 `defaultOpen` 只在挂载时生效，组跑完后若强制收起会打断正在读输出的用户；待下一轮重建时自然回到折叠态 | 已确认（自动收起部分已按 review 调整） |
| D6 | 两级折叠都用现有 `Disclosure variant="plain"`；展开后组内每条就是**现有 `ActivityRow`**（复用，不复制） | 已确认 |

## Requirements

- **R1 `round-layout.ts`**：`Activity` 联合新增
  `{ kind: 'tool_group'; id: string; tool: string | null; tools: ToolActivity[] }`
  （`ToolActivity` = 现有 `{ kind: 'tool'; … }` 分支，抽成命名类型）。fold 结束、
  status 过滤后，对 `round.activities` 做一遍 stable 分组：连续且 `kind === 'tool'`
  且 `tool` 相同的项收进一个 `tool_group`（≥2 个才成组，1 个保持 `tool`）。
  结果锚点 `lastToolIndex`、`result` / `errors` / `status` 规则不变。
- **R2 `ActivityRollup.tsx`**：新增 `ToolGroupRow`：外层 `Disclosure`（折叠态
  summary = 工具名 + `×N` Badge + 串联概要，`data-activity="tool_group"`）；展开态
  渲染 `tools.map(ActivityRow)`（每条保留 `data-activity="tool"` + 徽标 + 二级
  INPUT/OUTPUT）。`ICONS` 查表加 `tool_group: IconPipeline`。`ACTIVITY_WINDOW`
  和「共 N 条」以**分组后的 activity 数**计数（自然结果，不改常量）。
- **R3 流式**：`ToolGroupRow` 初始 `open = tools.some(t => t.result === null)`
  （仅初始态；用户手动操作后不被流覆盖——用非受控 `defaultOpen`，组对象因
  `layoutRounds` 每次重建而重新挂载时取最新值）。`ToolBadges` 在组级汇总：
  任一条 `output_truncated` → 组行显示「已截断」；任一条 `result === null` →
  组行显示「无结果」。
- **R4 规范**：`component-guidelines.md` 「Message stream」节补 `tool_group` 规则
  （分组时机、分隔符、折叠行文案、默认展开条件）。

## Acceptance Criteria

- [x] AC1（分组规则，`round-layout.test.ts`）：`[bash a, bash b, bash c]` → 1 个
  `tool_group{tool:'bash', tools.length:3}`；`[bash a, read f, bash b]` →
  `[tool, tool, tool]`（3 个，不合）；`[bash a, text, bash b]` → `[tool, text, tool]`；
  `[bash a]` → `[tool]`；`[read a, read b, bash c, bash d]` →
  `[tool_group{read}, tool_group{bash}]`。
- [x] AC2（status 不切断分组）：`[bash a, status "running", bash b]`（有真实工作，
  status 被丢）→ `[tool_group{bash}]`。
- [x] AC3（结果锚点不变）：`[bash a, bash b, text "回复"]` → `[tool_group]`，
  `result === "回复"`，`activities.length === 1`。
- [x] AC4（渲染，`MessageStream.test.tsx`）：3 条 bash → 恰好 1 个
  `[data-activity="tool_group"]`，其文本含 `bash`、`×3`、三条命令概要；组行
  `details` 未展开时内部无 `[data-activity="tool"]` 可见（或：展开后恰好 3 个
  `[data-activity="tool"]`，各自可再展开出 INPUT/OUTPUT）。
- [x] AC5（窗口计数）：16 组 bash ×2（32 条 tool 行）→ 折叠态
  `[data-activity]:not([data-activity="error"])` 恰好 `ACTIVITY_WINDOW` 个
  `tool_group` 行，头部「共 16 条」。
- [x] AC6（流式默认展开）：组内末条 `result === null` → 组 `details` 带 `open`；
  全部有结果 → 无 `open`。
- [x] AC7（既有行为不回归）：`round-layout.test.ts` 19 个、`MessageStream.test.tsx`
  13 个既有用例在调整分组断言后全绿；`ConversationView.test.tsx` /
  `App.test.tsx` 不改且全绿。
- [x] AC8（质量门）：`pnpm -C desktop exec tsc --noEmit` 0 错误；
  `pnpm -C desktop test` 全绿；UI 文案简体中文（组行无新增中文文案，仅 `×N`）。
  → tsc 0；vitest 42 files / 576 passed / 7 skipped（`NONTICA_ACCEPT` 门控的集成测试）。
- [ ] AC9（真机）：对话页一轮里连续 3 条 bash 命令折叠成一行，点击展开为 3 行，
  再点一条展开 INPUT/OUTPUT；进行中的组默认展开。
  → headless 环境无法验证，待用户真机确认。

## Out of Scope

- 跨轮分组（一轮结束 = user 下一条，组不跨 user 边界）。
- 按工具参数进一步聚合（如「`read` 了 5 个文件」折叠成文件列表）。
- 折叠行的「复制全部命令」等操作（`Disclosure actions` 槽预留给后续）。
- 虚拟列表 / `ACTIVITY_WINDOW` 常量调整。
- `desktop/electron.vite.config.ts` 的未提交改动（端口 5173 / strictPort）——
  不在本任务 commit 范围内。

## Review notes（12-02）

- **组 key 稳定性**（reviewer major）：tool 行 id 原为 `use.id ?? result.id`，result-first 到达时 id 翻转 → 组 `<li>` 重挂载 → 用户的展开/收起状态丢失。已改为 `use.call_id ?? result.call_id ?? use.id ?? result.id`（配对键优先，到达顺序无关），`round-layout.test.ts`「keys a tool row by call_id…」锁定。
- **D5 自动收起**：见上表，改为不自动收起（R3 优先）。
- 空参数成员不再产生悬空的 ` · `（`MessageStream.test.tsx`「shows only the name and ×N…」锁定）。
- `ActivityRow` summary switch 改为穷尽（`never`），新增 Activity kind 时编译期报错。

## Notes

- 轻量任务（纯渲染层、两个源文件 + 测试），PRD-only；关键实现约束已全部写进 R1–R4。
- 12-02 并行任务 `12-02-streaming-status-flash`（隐藏流式中的 status-only 块）与本任务共享 `round-layout.ts` / `ActivityRollup.tsx`，后动工者需 rebase 并注意 `statusIndices` 过滤与分组步骤的先后顺序（本任务锁定：**先丢 status，再分组**）。
