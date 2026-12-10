# Implement：Agents 页 master-detail

对应 `design.md` §2 的文件表与 §6 的测试设计。执行顺序按依赖排：先纯逻辑与 store（无 UI 依赖、可独立验证），再表单，再页面，最后 spec。每一步结束跑该步列出的验证命令；全量 `tsc` + `test` 在步骤 5 与 7 之后各跑一次。

## 前置

- 工作区里 `features/agents/` 下有 `12-08-agent-project-binding` 的未提交改动（`AgentDialog.tsx` 的 `FormState.projectId` / `NO_PROJECT` / 所属项目 Select / `diffAgentForm` 的 `project_id` 分支；两个测试文件的项目用例）。**开工前先确认这些改动已被提交或明确在本任务里一起带走**——本任务的文件搬迁会把它们一并移动，如果 12-08 还要单独提交，先让 12-08 收尾。
- 读 `.trellis/spec/frontend/component-guidelines.md` §Settings forms、§System agents in the UI、§Master-detail pages、§Styling rules → Light sidebar lists。

验证命令（全任务通用）：

```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test -- src/renderer/src/features/agents src/renderer/src/store
pnpm -C desktop test
grep -rn "AgentDialog" desktop/src   # 步骤 3 之后应为 0 条
```

## 步骤 1 — store：`selectedAgentId`（design §2.6，R4.1）

- [x] 1.1 `store/realtime.ts`：`StoreShape` 加 `selectedAgentId: string | null`（注释：Selected agent in the Agents view）；`initialState` 加 `selectedAgentId: null`；`revs` 初始表与 `reset()` 里的重置表都加 `agentSelection: 0`（`bump` 的参数类型是 `keyof typeof this.revs`，漏了编不过）。
- [x] 1.2 加 `getSelectedAgentId = (): string | null => this.state.selectedAgentId`（不走缓存）与 `selectAgent(agentId: string | null)`：相同则 return，否则替换 state 并 `this.bump('agentSelection')`。
- [x] 1.3 `removeAgent(id)`：删除时若 `selectedAgentId === id` 则置 `null`（同 `removeIssue`），`bump('agents', 'agentSelection')`。
- [x] 1.4 `setCurrentWorkspace` 的清空块加 `selectedAgentId: null`。`setServerScope` / `reset()` 用 `...initialState`，不用改。**`applySnapshot` 不动**。
- [x] 1.5 `store/hooks.ts`：`useSelectedAgentId(): string | null`（放在 `useAgents` 之后）。
- [x] 1.6 `store/realtime.test.ts`：新增 `describe('agents selection')` 三条——`selectAgent` 设置与去重、`removeAgent` 清选中、`setCurrentWorkspace` 清 `selectedAgentId`（或追加到现有「setCurrentWorkspace persists …」用例）。

验证：`pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test -- src/renderer/src/store`

## 步骤 2 — 纯逻辑拆分：`agent-form.ts`、`agent-list.ts`（design §2）

- [x] 2.1 新建 `features/agents/agent-form.ts`：从 `AgentDialog.tsx` **原样搬** `FormState`、`emptyForm`、`formFromAgent`、`diffAgentForm`、`sameList`、`mcpKey`、`parseMaxConcurrent`、`AGENT_THINKING_LEVELS`、`NO_PROJECT`（含 12-08 加的 `projectId` / `project_id` 分支与注释）。依赖：`CreateAgentInput` / `UpdateAgentInput` / `Agent` / `MCPServerConfig` 类型、`parseSkills` / `toMCPServers`（`AgentCapabilities`）、`INHERIT_MODEL` 等仍由 `AgentForm.tsx` 用，`agent-form.ts` 只搬 helper。
- [x] 2.2 新建 `features/agents/agent-list.ts`：
  - `sortAgents(agents: Agent[]): Agent[]`（`system_key` 置顶，其余 `name.localeCompare`；从 `AgentsPage` 抽出）。
  - `projectLabel(agent, projectById: ReadonlyMap<string, Project>): string`（绑定 → 项目名，查不到 → `—`，未绑定 → `工作区级`）。
  - `runtimeDot(runtime: Runtime | undefined): StatusDotState`（`undefined` → `'unknown'`，否则 `online` → `'on'` / 其他 → `'off'`）。
  - `agentRowTitle(agent, projectName: string | null, runtime: Runtime | undefined): string`，多行：`名称`、`项目：…`、`模型：…`、`Thinking：…`、`Runtime：…[（离线）]`、`并发：n`、`更新于 <formatRelativeTime>`。
- [x] 2.3 新建 `features/agents/agent-list.test.ts`：`sortAgents`、`projectLabel` 三态、`runtimeDot` 三态、`agentRowTitle` 含各字段与「（离线）」。

验证：`pnpm -C desktop exec tsc --noEmit`（此步 `AgentDialog.tsx` 仍在，两处定义并存，不冲突——`AgentsPage` 仍引用旧文件）。

## 步骤 3 — `AgentForm.tsx`，删除 `AgentDialog.tsx`（design §2.2 / §2.3，R3）

- [x] 3.1 新建 `features/agents/AgentForm.tsx`，props：`{ mode: 'create' | 'edit'; agent: Agent | null; runtimes: Runtime[]; onSaved: (agent: Agent) => void; onCancel?: () => void; onDelete?: () => void; deleting?: boolean }`。
- [x] 3.2 状态：`const [initial, setInitial] = useState(() => formFromAgent(agent))`、`const [form, setForm] = useState(initial)`、`submitting`。**不要** `[open, agent]` 的 effect——父组件用 `key` 重挂载（design §2.2）。`agent` 为 edit 态时非空，用一个 `const current = mode === 'edit' ? agent : null` 收窄类型，`isWorkspaceAgent = !!current?.system_key`。
- [x] 3.3 `dirty`：`mode === 'create' || Object.keys(diffAgentForm(initial, form)).length > 0`；`canSubmit` 与原 `AgentDialog` 相同再加 `dirty`。
- [x] 3.4 `handleSubmit`：create → `api.createAgent(全量 satisfies CreateAgentInput)`；edit → `api.updateAgent(current.id, diffAgentForm(initial, form))`。成功：`const saved = formFromAgent(response); setInitial(saved); setForm(saved); toast.success(mode === 'create' ? 'agent 已创建' : 'agent 已保存'); onSaved(response)`。失败：`toast.error(ApiError.message)`，表单不动。`finally` 复位 `submitting`。
- [x] 3.5 JSX：
  - 根：`<div className="flex min-h-0 flex-1 flex-col">`。
  - 头部（design §2.3，**去掉 `sticky top-0 z-10 bg-surface`**，保留 `h-12 … border-b border-border pl-4 pr-2.5`）：`h2`（create → 「新建 agent」；edit → `form.name.trim() || '（未命名）'`）+ 工作区 `Badge`；右侧：edit 态 [`onDelete` 存在且非工作区 agent 时渲染 `IconButton variant="danger" aria-label={\`删除 agent ${current.name}\`} disabled={deleting}` `<IconX />`，竖分隔 `span.mx-1.h-5.w-px.bg-border`] + 「放弃更改」`Button variant="ghost" size="sm" disabled={!dirty || submitting} onClick={() => setForm(initial)}`；create 态「取消」`disabled={submitting} onClick={onCancel}`；最后「保存 / 创建」`Button variant="primary" size="sm" loading={submitting} disabled={!canSubmit}`。
  - 字段区：`<div className="min-h-0 flex-1 overflow-y-auto"><div className="flex max-w-3xl flex-col gap-4 px-4 py-4">…</div></div>`。
  - 字段 JSX 从 `AgentDialog` **原样搬**：名称 / 所属项目 / 指令（`Textarea rows={10}`，原来 6，右侧更宽更高）/ 模型 + Thinking（`grid-cols-2`）/ Runtime + 并发（`grid-cols-2`）/ `SkillsField` / `MCPServersEditor` / 四个开关。`isWorkspaceAgent` 的禁用与 hint 原样保留。指令的 `font-mono text-xs` 保留。
- [x] 3.6 把 `AgentDialog.test.tsx` 重命名为 `AgentForm.test.tsx` 并迁移（design §6.1）：渲染改为 `<AgentForm mode={…} agent runtimes onSaved={onSavedMock} onCancel />`；「stays open on 4xx」→ 表单仍在且 `onSaved` 未调；「closes on success」→ `onSaved` 以响应调用（mock 的 `createAgent` / `updateAgent` 返回一个 Agent）；新增 4 条：保存成功后新基线（改回原值 → 保存禁用）、放弃更改恢复、标题跟随 `form.name`、untouched 时保存 / 放弃都禁用。helper 用例改从 `./agent-form` 导入。文件头注释更新。
- [x] 3.7 删除 `AgentDialog.tsx`；`grep -rn "AgentDialog" desktop/src` 应为 0（`AgentsPage.tsx` 的 import 会在步骤 4 处理——若想此时就让 tsc 过，可先在步骤 4.0 一起做）。

验证：`pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test -- src/renderer/src/features/agents`

## 步骤 4 — `AgentsPage.tsx` 重写（design §2.4 / §2.5 / §3，R1 / R2 / R3.3）

- [x] 4.1 导入替换：删 `Table*` / `Badge`（页面不再直接用）/ `formatRelativeTime` / `PanelHeader` / `AgentDialog`；加 `SidebarPanel` / `SidebarCollapsedBar`、`useSidebarState`、`useSelectedAgentId`、`AgentForm`、`sortAgents` / `projectLabel` / `runtimeDot` / `agentRowTitle`。
- [x] 4.2 页面状态与派生：`sidebar = useSidebarState('nontica.sidebar.agents')`、`creating` state、`deleting` state；`sorted` / `projectById` / `runtimeById` 三个 `useMemo`；`selected` 派生（store id 在 `sorted` 里 → 用它，否则 `sorted[0] ?? null`；不写回 store）。
- [x] 4.3 `AgentList` 子组件（同文件）：`sorted.length === 0` → `<EmptyState title="还没有 agent" />`；否则 `<ul className="divide-y divide-border px-2 pb-2 pt-2" aria-label="agent 列表">`，每项 `<li>` → `AgentRow`。`AgentRow` 按 design §2.4：`<button type="button" aria-current data-agent-selected className={'-my-1 flex w-full flex-col gap-0.5 rounded-md px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-surface-hover hover:text-fg' + (selected ? ' bg-accent-soft text-accent' : '')} title={agentRowTitle(…)}>`；第一行名称（`text-sm font-medium text-fg`，选中时由父级 `text-accent` 继承——若 `text-fg` 压过了它，给名称 span 去掉 `text-fg` 只在未选中时加）+ 工作区 `Badge`；第二行 `<span className="min-w-0 flex-1 truncate">{projectLabel} · {model ?? '继承 runtime'}</span>` + `<StatusDot state={runtimeDot(runtime)} label={runtime ? runtimeLabel(runtime) + (offline ? '（离线）' : '') : '任意在线 runtime'} />`。
- [x] 4.4 `newAgentAction`：`<IconButton aria-label="新建 agent" variant="active" size="md" onClick={startCreate}><IconPlus /></IconButton>`，**同时**传给 `SidebarPanel.actions` 和 `SidebarCollapsedBar.actions`。
- [x] 4.5 右侧：`<div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">`；`sidebar.hidden && <SidebarCollapsedBar … />`；三分支 `creating` → `<AgentForm key="new" mode="create" agent={null} … onCancel={() => setCreating(false)} />`；`selected` → `<AgentForm key={selected.id} mode="edit" agent={selected} … onDelete={() => remove(selected)} deleting={deleting} />`；否则右侧 `<EmptyState title="还没有 agent" description=… action={<Button variant="primary" size="sm" onClick={startCreate}><IconPlus size={14} />新建 agent</Button>} />`（居中容器 `flex min-h-0 flex-1 items-center justify-center`）。
- [x] 4.6 `handleSaved(agent)`：`setCreating(false)`；`realtimeStore.upsertAgent(agent)`（新建时帧未到，避免闪回首行——design §3.2；编辑时是幂等 upsert）；`realtimeStore.selectAgent(agent.id)`。
- [x] 4.7 `remove(agent)`：保留现有 confirm 文案与 409 处理，加 `setDeleting(true)` / `finally` 复位；成功 toast「agent 已删除」（行由 `ui:agent_deleted` 帧移除）。
- [x] 4.8 文件头注释重写（master-detail、选择落点、新建流程、删除归页面）。

验证：`pnpm -C desktop exec tsc --noEmit`

## 步骤 5 — `AgentsPage.test.tsx` 重写（design §6.2，R5.1）

- [x] 5.1 mock 结构沿用现有（`@non/ui` 的 `useToast` / `useConfirm`、`api/client` 的 `createAgent` / `updateAgent` / `deleteAgent`，`createAgent` / `updateAgent` 的 mock 返回一个 Agent 对象）。`renderPage` 包 `TooltipProvider`（头部 `IconButton` 可能用 `tooltip`）。
- [x] 5.2 按 design §6.2 的表格逐条写；行用 `screen.getByRole('button', { name: /reviewer/ })`（行 button 的 accessible name 是两行文本），列表顺序用 `within(screen.getByRole('list', { name: 'agent 列表' })).getAllByRole('button')`。
- [x] 5.3 折叠用例：`beforeEach` 里 `window.localStorage.setItem('nontica.sidebar.agents', JSON.stringify({ width: 280, collapsed: true }))`（`useSidebarState` 初次读取 `readPref`）→ 断言 `getByRole('button', { name: '展开列表' })` 且其旁边有 `aria-label="新建 agent"` 的按钮（折叠条上），点击展开后侧栏 `getByTestId('sidebar-panel')` 可见。`afterEach` 清掉这个 key，避免污染其他用例。

验证：`pnpm -C desktop test -- src/renderer/src/features/agents && pnpm -C desktop exec tsc --noEmit`

## 步骤 6 — `App.test.tsx` 接线检查（R5.3）

- [x] 6.1 `grep -n "agents" desktop/src/renderer/src/App.test.tsx`：若已有切到 Agents 视图的断言（按行 / 表格），改成新骨架（侧栏列表 + 表单）；没有就加一条最小接线用例：点击 AppRail「Agents」→ 出现 `aria-label="agent 列表"` 且右侧表单有「名称」字段。spec §App-level wiring 的教训：跨 list → detail 的选择要有测试穿过这条边。
- [x] 6.2 `pnpm -C desktop test` 全量。

## 步骤 7 — spec 同步（design §5，R5.4）

- [x] 7.1 `.trellis/spec/frontend/component-guidelines.md`：按 design §5 的 1–6 条逐条改（Layout skeleton、Where components live、Settings forms 改名与重写、System agents、Agent ⇄ project binding、新增 Agents master-detail 小节）。
- [x] 7.2 `.trellis/spec/frontend/state-management.md`：§Event → store mapping 表加 `ui:agent_deleted | removeAgent(id) | also clears selectedAgentId…`；`setCurrentWorkspace` 清空列表加 `selectedAgentId`；一句话说明 `agentSelection` 独立 revision key 的原因。
- [x] 7.3 `.trellis/spec/frontend/index.md` Pre-Development Checklist：加一条「改 Agents 页 / 设置表单？读 Component Guidelines §Agents master-detail 与 §Settings form」。
- [x] 7.4 `grep -rn "AgentDialog\|single-column page (Agents)" .trellis/spec/` 应为 0。

## 步骤 8 — 收尾

- [x] 8.1 `grep -rn "AgentDialog" desktop/ .trellis/spec/ README.md`（README 若提到 Agents 页是表格 / 弹窗，一并改）。
- [x] 8.2 全量：`pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test && pnpm -C desktop build`（build 确认 renderer ESM / main + preload `.cjs` 不受影响）。
- [ ] 8.3 手动过一遍 AC1–AC7（`pnpm -C desktop dev`）：拖宽 / 折叠 / 新建 / 编辑保存 / 放弃 / 删除 / 空态 / 工作区 agent 禁用态。

## 风险与回滚点

| 风险 | 位置 | 缓解 |
|---|---|---|
| 12-08 的未提交改动在搬迁中丢失 | 步骤 2.1 / 3.5 | 搬迁用 `git mv` + 复制粘贴，不重写；搬完 `git diff 12-08` 的 4 个文件确认 `projectId` / `NO_PROJECT` 相关行都在 |
| `bump('agentSelection')` 类型错误 | 步骤 1.1 | `revs` 与 `reset()` 两张表都要加 |
| 行 accessible name 与预期不符（测试选择器） | 步骤 5.2 | 两行文本无分隔符拼接；先用 `getByRole('button', { name: /reviewer/ })` 正则匹配，不写全名 |
| 名称 span 的 `text-fg` 压过选中态 `text-accent` | 步骤 4.3 | 名称 span 不写 `text-fg`，在未选中时由行的 `hover:text-fg` / 默认 `text-fg-muted`… 若 muted 太淡则条件加 `text-fg`（仅未选中） |
| 新建后闪回首行 | 步骤 4.6 | `upsertAgent(response)` 先于 `selectAgent` |
| spec 文字与代码漂移 | 步骤 7 | `grep AgentDialog` 为 0 作为门槛 |

回滚：步骤 1–4 是一次原子提交（页面才能工作）；在此之前任一步失败直接 `git checkout -- desktop/src/renderer/src` 回到起点，无持久化残留。

## 开工前检查（`task.py start` 之前）

- [x] `prd.md` 已过收敛（无 Open Questions、无重复事实）
- [x] `design.md` 与 `implement.md` 用户已评审
- [x] `implement.jsonl` / `check.jsonl` 有真实条目
- [x] 12-08 的未提交改动处置已确认（提交 or 本任务一起带走）

## 实施记录（2026-12-09）

- 步骤 1–6 由 `acp_delegate` 的 `worker` 一次完成；步骤 7（spec）由主会话完成。
- **与计划的两处出入（评审后修订）**：
  1. `deleting` 从页面级 state 下沉为 `AgentForm` 局部 state，`onDelete` 改为 `(agent) => Promise<void>`。原因：页面级 flag 在删除 A 在途时切到 B 会禁掉 B 的按钮（reviewer 实证）。
  2. `AgentForm` 增加 `alive` ref：卸载后到达的保存 / 删除结果不再 setState、不再 `onSaved`（`.catch` 的 toast 除外——全局反馈）。原因：保存在途时用户点「新建」开始输入，响应回来会卸载新建表单、丢输入（reviewer 实证）。
  - 两处都已回写 `design.md` §2.2 / §2.6 / §3.3 / §7 与 spec。
- 步骤 6.1 走的是「改旧断言」分支：`App.test.tsx` 已有一条 view-switch 用例依赖 `getByRole('row')`，改成新骨架断言即可，未新增用例。
- grep 门槛 `AgentDialog` 为 0；另外三处措辞变体（`PanelHeader.tsx` 注释、`ProjectList.tsx` 注释、`backend/quality-guidelines.md:155`）是 reviewer 两轮补全的，已改。
- 最终：`tsc` 0 错；vitest **757 passed / 7 skipped**（基线 736，+21）；`build` 产物形状不变（main / preload `.cjs`）。
- 8.3 手动 AC（`pnpm -C desktop dev` 过一遍拖宽 / 折叠 / 视觉）留给用户。

