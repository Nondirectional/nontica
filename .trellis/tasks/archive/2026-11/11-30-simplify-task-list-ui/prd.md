# 简化任务列表 UI：状态指示灯 + 单列轻量列表

## Goal

侧栏任务列表（`desktop/src/renderer/src/features/tasks/TaskList.tsx`）目前用 `DataTable` 渲染 4 列（状态 / 任务 / Agent / 创建时间），在侧栏这种窄容器里显得拥挤。改为单列轻量列表：每行以状态指示灯开头、后接任务摘要，其余信息不再占列。

## Requirements

- R1 去掉 `DataTable` 及列定义（`COLUMNS` / `Column<Task>` / `SelectCell`），任务列表改为单列纵向列表，一行一个任务。
- R2 每行结构：`StatusDot`（来自 `@non/ui`，state 由 `taskStatusView(row).dot` 给出）置于行首，紧接任务摘要文本（`summarizePrompt(row.prompt)`，单行截断）。
- R3 不再以独立列展示状态文字、Agent 名称、创建时间；`#attempt` 不再以 Badge 形式出现在行内。这些信息收进行 `title` 提示（悬停可见），避免信息彻底丢失。
- R4 保留顶部筛选 Tabs（全部 / 进行中 / 已完成 / 失败 / 已取消）与过滤逻辑（`filterTasks`），行为不变。
- R5 保留选中态：点击行触发 `onSelect(task.id)`，当前 `selectedTaskId` 的行高亮；空态（无任务 / 过滤后无结果）继续展示"还没有任务"与"新建任务"按钮。
- R6 删除 `desktop/src/renderer/src/index.css` 中 `tr:has(button[data-task-selected])` 相关的选中高亮 hack（改为行自身携带选中态类名）。
- R7 状态文案仍来自 `taskStatusView`（规范：状态文字不得内联字符串）；`StatusDot` 自带 `sr-only` label，可访问性语义不丢失。
- R8 不改 `@non/ui`；仅使用 Tailwind 工具类 + kit 设计令牌；不改 `task-status.ts` 的纯逻辑。

## Acceptance Criteria

- [ ] AC1 `TaskList.tsx` 不再 import `DataTable` / `Badge` / `Column`，文件中不存在 `COLUMNS` 与 `SelectCell`。
- [ ] AC2 每个任务行渲染一个 `StatusDot`，且位于任务摘要文本之前（DOM 顺序）。
- [ ] AC3 行内不渲染状态文字（如"运行中"）、Agent 名称、相对时间、`#attempt` Badge；这些信息出现在行的 `title` 属性中。
- [ ] AC4 筛选 Tabs 仍可切换，切换"失败"后列表只显示 `failed` 任务（组件测试覆盖）。
- [ ] AC5 点击某行触发 `onSelect`，且 `selectedTaskId` 对应行带有可识别的选中态（`aria-current="true"` 或等价 data 属性）；组件测试覆盖。
- [ ] AC6 `index.css` 中不再出现 `tr:has(button[data-task-selected])`。
- [ ] AC7 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（新增 `TaskList.test.tsx`）。
- [ ] AC8 空态仍渲染"还没有任务"文案与"新建任务"按钮。

## Notes

- 轻量任务，PRD-only；无需 `design.md` / `implement.md`。
- 现状参考：`TaskList.tsx` 依赖 `DataTable` 的 `emptyTitle` / `emptyAction` 做空态；改为自定义列表后需自行渲染空态（可直接用 `@non/ui` 的 `EmptyState` 或保持简单文案 + `Button`）。
- 行样式参考 `@non/ui` `NavItem`（`text-xs`、`rounded-md px-2 py-1.5`、`hover:bg-surface-hover`、选中 `bg-accent-soft text-accent`），但 `NavItem` 会把 children 包成 `truncate` span，状态点放在 `icon` 槽即可。
