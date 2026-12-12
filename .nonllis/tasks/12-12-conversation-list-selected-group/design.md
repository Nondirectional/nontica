# design：对话列表选中态与按项目分组

## 1. 模块边界

| 模块 | 文件 | 职责 |
|---|---|---|
| 分组（纯函数 + 单测） | `desktop/src/renderer/src/features/conversations/conversation-groups.ts`（新增） | 把可见行按 `project_id` 分组，产出稳定的分组 key / 标题 / 行；`未知项目` 与 `工作区` 的兜底顺序 |
| 折叠偏好（纯函数 + 单测） | 同上文件内的 `parseCollapsedGroups` / `serializeCollapsedGroups` + `useCollapsedGroups` hook（或独立 `conversation-group-prefs.ts`） | localStorage 读写，`try/catch` + 非法值兜底为 `[]`；沿用 `components/shell/sidebar-prefs.ts` 的 parse/serialize 范式 |
| 列表渲染 | `features/conversations/ConversationList.tsx` | 从"平铺 `visible.map`"改为"分组 `map` → 组头（可折叠，`GroupHeader`）+ 组内行"；行内去掉 `工作区/对话` badge |
| 选中来源 | `features/conversations/ConversationsPage.tsx` | 把 `effective?.id` 作为 `selectedId` 传给 `ConversationList`（不再只认 `storeSelectedId`） |
| 选中样式 | `ConversationList.tsx` + `features/issues/IssuesPage.tsx` | 条件类名（tailwind），复用已有 `data-task-selected` 作为测试锚点 |
| 测试 | `ConversationList.test.tsx`、新增分组/偏好单测、`IssuesPage.test.tsx` | 见 §5 |

## 2. 数据流与契约

```
server REST / WS ui:conversation
        ↓
realtimeStore.conversations ──useConversations()──┐
realtimeStore.projects      ──useCurrentProjects()─┤
                                                   ├→ groupConversations(visible, projects) → groups
store.selectedConversationId ─────────────────────┘        ↓
                     ConversationsPage.effective.id → ConversationList(selectedId) → 行高亮
折叠 key 集合（localStorage）→ 组头 aria-expanded / 组内是否渲染
```

`groupConversations` 契约：

```ts
export type ConversationGroupKey = { kind: 'project'; projectId: string } | { kind: 'unknown' } | { kind: 'workspace' }
export interface ConversationGroup { key: string; title: string; rows: Conversation[] }
/** 输入顺序即输出组内顺序；组顺序：projects 顺序 → 未知项目 → 工作区；空组不出现。 */
export function groupConversations(rows: Conversation[], projects: Project[]): ConversationGroup[]
```

- `key` 是字符串：`project:<id>` / `unknown` / `workspace`。（字符串 key 让 localStorage 数组与 React key 共用一份值。）
- 未知项目不区分具体 id（列表里本来也拿不到名字），统一一个 `unknown` 组，放在所有项目组之后、`工作区` 之前。
- 组内顺序保持 `rows` 的既有顺序（服务端最近活跃在前），分组不重排。

折叠偏好契约：

```ts
export const COLLAPSED_GROUPS_KEY = 'nontica.conversations.collapsedGroups'
export function parseCollapsedGroups(raw: string | null): string[]
export function serializeCollapsedGroups(keys: readonly string[]): string
```

- 只存折叠的 key（默认全部展开 → 存空数组）；不按 workspace 分桶（project id 全局唯一，陈旧 key 无害）。
- 活跃 / 已归档两个 tab 共用同一份偏好（同一项目折叠后两个 tab 一致），符合"折叠是项目维度的偏好"。

## 3. 选中态实现

- `<li>` 上加条件类名：选中 `bg-accent-soft`、`shadow-[inset_2px_0_0_var(--accent)]`，
  非选中透明；标题 `text-fg` / `text-fg-muted` 由 `selected` 决定。
- 高亮以 `selectedId` prop 为准（来自 `effective.id`），因此"自动打开第一行""归档后 fallback"两种情形都高亮，
  且永远与右侧渲染一致；`ConversationRow` 现有的 `selected` prop 改由此计算。
- 保留行上 `data-task-selected`（测试锚点）与 `<li>` 的 `data-conversation-selected`（外部断言用），
  但样式不再依赖 `index.css` 新增 `[data-*]` 规则 —— 避免与 kit / `index.css` 的 `@layer` 特异性纠缠。
- issue 列表：`SelectCell`（`IssuesPage.tsx:151-176`）直接加同一组类名（`selected` 已在 props 里）。

### 为什么不用 kit 的 `Disclosure`

`@non/ui` 的 `Disclosure` 是原生 `<details>/<summary>`：可折叠，但**内容始终在 DOM 里**
（浏览器只是不绘制），折叠组内的行照样能被查询、被测试事件命中。本任务要求"折叠后组内行不渲染"，
所以组头改成自带 `<button aria-expanded>` + 折叠时条件渲染 `<ul>`（`ConversationList.tsx` 的 `GroupHeader`）：
`aria-expanded` 显式、DOM 诚实、行数少时省渲染。chevron 用 kit 的 `IconChevronDown` 旋转。

## 4. 兼容性 / 影响面

- 无服务端、无 `shared/protocol.ts`、无 WS 帧改动；`Conversation` / `Project` 形状不变。
- `ConversationList` 的 props 增加 `selectedId: string | null`（唯一调用方是 `ConversationsPage`）。
- 折叠状态不影响 `effective` fallback：右侧照旧渲染选中的/第一条对话，折叠只决定左侧渲染多少行。
- 多选模式：Checkbox 在 `<li>` 内、`BulkActionBar` 的 `visible` 仍是**分组前的可见集合**（全选语义不变）。

## 5. 验证

- 新增 `conversation-groups.test.ts`：分组顺序、未知项目兜底、工作区殿后、空组不出现、组内顺序保持；
  偏好 parse 的非法值兜底（非数组 / 非字符串元素 / `null`）。
- `ConversationList.test.tsx`：组标题渲染项目名、点击组头折叠后行消失且 `aria-expanded=false`、
  高亮行 = `selectedId`、多选与批量归档用例保持通过（badge 断言改为组标题断言）。
- `IssuesPage.test.tsx`：选中行带选中类名。
- `pnpm -C desktop exec tsc --noEmit` + `pnpm -C desktop test`。

## 6. 关键取舍

| 取舍 | 选择 | 理由 |
|---|---|---|
| 折叠状态存哪 | localStorage（同 `sidebar-prefs` / 主题） | 设备级 UI 偏好，与 WS 数据流无关；进 store 会让 snapshot 语义变复杂 |
| 分组 key 用对象还是字符串 | 字符串 `project:<id>` / `unknown` / `workspace` | 同时充当 React key 与 localStorage 元素，省一层映射 |
| 选中样式放 CSS 还是类名 | 类名（tailwind） | 代码库先例 `AppRail.tsx:27`；`index.css` 里加 `[data-*]` 会与 kit 层叠规则纠缠 |
| 未知项目是否按 id 分多组 | 合成一组 `未知项目` | 拿不到项目名，拆开会是多个同名哑组 |
| 折叠是否影响已归档 tab | 共用一份偏好 | 用户认知里"折叠的是项目"，不是"某个 tab 的项目" |
| 折叠实现 | 自写 `GroupHeader`（`aria-expanded` + 条件渲染） | kit `Disclosure` 用原生 `<details>`，折叠内容仍在 DOM 里，违反"折叠后不渲染"且测试无法区分 |
