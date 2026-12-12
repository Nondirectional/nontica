# 对话列表选中态与按项目分组

## Goal

让「对话」页左侧的会话列表（1）能一眼看出右侧当前打开的是哪一条，且（2）按项目分组、组可折叠；
顺带用同一套选中样式修掉 issue 列表同样的"选中无样式"。

## Requirements

### 现状（已核实的证据）

- 列表是**平铺**的：`desktop/src/renderer/src/features/conversations/ConversationList.tsx:230-256`
  逐条渲染 `visible.map(...)`，行首只有一个 `Badge`（`工作区` / `对话`，见 `ConversationList.tsx:296-298`）——
  项目名根本没有出现在列表里，`对话` 这个 badge 对任何项目内对话都一模一样、零信息量。
- 选中态**只是数据属性，没有任何样式**：行上写了 `data-conversation-selected`
  （`ConversationList.tsx:243`）、`data-task-selected`（`ConversationList.tsx:283`），但
  `desktop/src/renderer/src/index.css` 与 `@non/ui` 里**都没有**这两个 `[data-*]` 选择器（全仓 grep 确认），
  所以选中行与普通行渲染完全一致 —— 这是"看不出选中"的根因。
- 还有一层断点：`ConversationsPage.tsx:80-82` 在没有显式选中时**兜底打开第一行**（`effective`），
  但高亮只认 `storeSelectedId`，而此时它是 `null` —— 首次进入页面或归档后 fallback 时，
  右侧开着一条对话、左侧一条都不高亮。
- 同类问题在 issue 列表：`features/issues/IssuesPage.tsx:151-176` 的 `SelectCell` 同样只写
  `data-task-selected`、无样式。
- 已有的"选中"视觉先例：`components/shell/AppRail.tsx:27` `aria-selected:bg-accent-soft aria-selected:text-accent`；
  chip 激活态 `features/issues/IssueDetail.tsx:97` `border-accent/30 bg-accent-soft`。
- 存偏好已有成熟范式：`components/shell/sidebar-prefs.ts`（纯函数 parse/serialize + 单测）
  + `useSidebarState.ts`（hook 负责 React wiring，localStorage，`try/catch` 兜底）。
- 项目名不需要新接口：`Conversation` 自带 `project_id`（`desktop/src/shared/protocol.ts:206-216`），
  项目清单在 store 里，`useCurrentProjects()`（`store/hooks.ts:121`，**newest first**）；
  右侧详情头已用同一份数据（`ConversationView.tsx:303`）。

### R1 选中态（视觉）

- 当前**真正渲染在右侧**的那一条必须有明显选中样式：`bg-accent-soft` 背景 + 左侧 2px accent 竖条
  （`shadow-[inset_2px_0_0_var(--accent)]`，inset shadow 而非 border，状态切换不改变行尺寸）+
  `text-accent`（kit `NavItem` / `AppRail` 的既有选中配色；非选中行 `text-fg-muted hover:text-fg`）。
- 高亮必须跟随 `ConversationsPage` 的 `effective`，而不是只看 `storeSelectedId`：
  首次进入页面自动打开第一行时、归档后 fallback 时，高亮与右侧渲染的必须是同一条。
- 选中来源不变：仍是 store 的 `selectedConversationId`，不改 IPC / store / 服务端。
- 键盘可达：行按钮保留 `focus-visible` ring。
- issue 列表一起修：`SelectCell` 渲染的行用同一套选中样式（同一个 `data-task-selected` 钩子）。

### R2 按项目分组（可折叠）

- 活跃列表按 `project_id` 分组，组标题显示项目名（取自 `useCurrentProjects()`），组内沿用服务端顺序（最近活跃在前）。
- 组标题行取代现在的 `工作区 / 对话` badge：组内行不再渲染该 badge。
- 工作区层对话（`project_id === null`）单独成一组，标题 `工作区`。
- 分组顺序：项目组按 `useCurrentProjects()` 顺序（newest first），`工作区` 组放最后。
- `project_id` 在当前 workspace 找不到对应项目（项目已删 / 已不属于本 workspace）：落到标题 `未知项目` 的组，**不丢行**。
- 空分组不渲染标题（没有对话的项目不出现）。
- **每个组标题可点击折叠/展开**，默认展开；折叠状态持久化到 localStorage，重启 app / 切页面保持。
- 折叠组标题仍显示项目名与组内数量（如 `nontica 3`），折叠后组内行不渲染。
- 折叠状态是纯 UI 偏好：不入 store、不走 WS、不影响选中与 fallback（右侧照旧渲染 `effective`）。
- 偏好按 workspace 作用域存储（`nontica.conversations.collapsedGroups.<workspaceId>`）：`工作区` / `未知项目`
  这类组 key 不带 workspace 维度，共用一份会让 A 空间的折叠态泄漏到 B。
- **选中变化会把该选中行所在的组展开**（effect 只依赖选中 id）：否则页面加载 / 归档后 fallback 打开的那条
  若落在折叠组里，就又回到"右侧开着、左侧一条都不高亮"；用户之后仍可手动折叠该组。
- `已归档` tab 沿用同一分组与折叠规则（同一份折叠偏好，按分组 key 匹配）。

### R3 不能破坏的既有行为

- 多选模式（`selecting`）下的 Checkbox、`BulkActionBar`、勾选/清空逻辑不变；选中行高亮在多选模式下同样可见。
  **唯一的语义修正**：全选与批量动作的作用范围从"分组前的全部可见行"收窄为"展开可见的行"（见 Decisions D5）。
- 行尾 hover 归档/恢复按钮（`RowActionIcon`）不变，多选模式下仍不渲染。
- 活跃 / 已归档 tab 切换、`ui:conversation` 推送的行增删、归档后 fallback 行为不变。
- 现有测试 `features/conversations/ConversationList.test.tsx` 断言的可见文本（badge 文案等）需同步更新，
  不能靠删断言过关。

### 已知限制（记录，不阻塞本任务）

- "自动打开第一条"取的是**最近活跃的那条**（store 顺序第一条未归档对话），分组后它不一定是列表最上面的视觉行；
  高亮永远跟随它，所以两者一致，但"第一条"指的是活跃度而不是视觉位置。
- `已归档` tab 的行**不可打开**（归档行不在 store，D8 既有行为：点行右侧不变），因此该 tab 不会出现高亮行；
  本次只保证它按项目分组 + 可折叠。
- `全选` / `BulkActionBar.total` / 批量归档恢复只作用于**展开可见**的行（见 Decisions）。

### 范围外

- 不改服务端 / `shared/protocol.ts` / REST / WS 帧。
- 不新增"按项目筛选"下拉、不做拖拽排序、不做组内其它排序方式。

## Acceptance Criteria

- [ ] 打开任意对话后，左侧对应行呈现 `bg-accent-soft` 背景 + accent 竖条；点另一行，高亮立刻跟着换，
      且右侧渲染的就是高亮那一条。
- [ ] 首次进入对话页（store 无选中、自动打开第一行）时，那一行是**高亮**的。
- [ ] 列表中每一条对话都出现在某个组标题下；标题是项目名，不再是统一的 `对话` badge。
- [ ] 工作区层对话出现在 `工作区` 组，位置在最后；找不到项目的对话出现在 `未知项目` 组。
- [ ] 点击组标题可折叠/展开，`aria-expanded` 与 `aria-controls` 随之切换；折叠组头仍显示项目名与行数；
      刷新/重启后折叠状态保持（localStorage 单测覆盖 parse/serialization 与 storage 抛异常）。
- [ ] 选中行落在折叠组时该组自动展开，随后用户仍可手动折叠它。
- [ ] 已归档 tab 同样按项目分组、同样可折叠。
- [ ] issue 列表选中行有同一套选中样式。
- [ ] 多选模式下勾选、全选、批量归档/恢复的现有测试全绿；`pnpm -C desktop test` 通过。
- [ ] 折叠一个组后点全选，`已选 n` 不含该组行，批量归档也不会请求它们（`archiveConversation` 只收到展开组的 id）；
      重新展开后这些行仍保留原勾选状态。
- [ ] `pnpm -C desktop exec tsc --noEmit` 通过。

## Decisions（可选）

- 分组标题用项目名而非 root_path：用户可读，且详情头已复用。
- 折叠状态存 localStorage（与 `sidebar-prefs` / 主题同层：设备级 UI 偏好，与 WS 数据流无关），key 为固定字符串、
  内容为折叠分组 key 的数组；项目 id 本身全局唯一，不按 workspace 分桶，陈旧 id 无害。
- 选中样式用条件类名（tailwind）落在行元素上，复用已有 `data-task-selected` 属性做测试锚点；
  不新增全局 CSS 规则，避免 `index.css` 与 kit 的特异性纠缠。
- 折叠与分组逻辑抽成纯模块（分组函数 + 偏好 parse/serialize）便于单测，组件只做渲染。

## Decisions（补充，评审后）

- **D5 全选只见所得**（用户拍板）：`全选` / `BulkActionBar.total` / 批量归档恢复的作用范围是"当前展开可见的行"，
  不是"该 tab 的全部分组前行"。理由：批量归档不可撤销，作用于用户看不见的行是错的取舍；代价是折叠组的行
  要先展开才能批量处理，且"全选"在该语义下不等于"全部"。折叠只影响计数与动作范围，不改动勾选集合（Set 保留，
  展开后勾选状态复原）。

## 待定

- 无（折叠 + issue 列表一起修 + 全选范围，均已确认）。
