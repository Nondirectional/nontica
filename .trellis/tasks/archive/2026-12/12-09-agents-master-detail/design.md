# Design：Agents 页 master-detail（列表 + 内嵌编辑表单）

对应 `prd.md` 的 R1–R5、D1–D2。纯桌面端渲染层改动：不碰 Go 服务端、协议（`shared/protocol.ts`）、HTTP / WS 契约。

## 1. 边界与总览

```
┌─ realtime store ──────────────────────────────┐     ┌─ HTTP ───────────────────────┐
│ agents: Map            ◄── ui:snapshot/ui:agent│     │ POST   …/agents      → Agent │
│ runtimes: Map          ◄── ui:runtime         │     │ PATCH  …/agents/{id} → Agent │
│ projects: Map          ◄── ui:project         │     │ DELETE …/agents/{id} → 204   │
│ selectedAgentId: string | null   ★ 新增       │     └──────────────────────────────┘
└───────────────┬───────────────────────────────┘
                │ useAgents / useRuntimes / useCurrentProjects / useSelectedAgentId
┌───────────────▼──────────────────────────────────────────────────────────────────┐
│ AgentsPage（页面编排：有效选中派生、creating 标志、删除流程、对话框）              │
│ ┌─ SidebarPanel 'nontica.sidebar.agents' ─┐  ┌─ 右侧内容列 ─────────────────────┐ │
│ │ PanelHeader「Agents」 [+ 新建]           │  │ [SidebarCollapsedBar（折叠时）]  │ │
│ │ <ul aria-label="agent 列表">             │  │ AgentForm（★ 由 AgentDialog 抽出）│ │
│ │   <li> → AgentRow（两行式 button）       │  │   sticky 动作条：放弃/保存/删除   │ │
│ │ </ul> | EmptyState                       │  │   字段 …                         │ │
│ └──────────────────────────────────────────┘  │ EmptyState（无选中）             │ │
│                                               └──────────────────────────────────┘ │
└──────────────────────────────────────────────────────────────────────────────────┘
```

不碰：`AgentCapabilities.tsx`（`SkillsField` / `MCPServersEditor` / 四个开关）、`model-options.ts`、`api/client.ts`、`store` 的 agents / runtimes / projects 读写路径、后端。

## 2. 文件与职责

| 文件 | 动作 | 职责 |
|---|---|---|
| `features/agents/AgentDialog.tsx` | **删除** | 其表单逻辑整体迁到 `AgentForm.tsx`；纯 helper（`FormState` / `emptyForm` / `formFromAgent` / `diffAgentForm` / `parseMaxConcurrent` / `NO_PROJECT` / `AGENT_THINKING_LEVELS`）迁到 `agent-form.ts` |
| `features/agents/agent-form.ts` | **新增** | 纯逻辑，无 JSX：`FormState`、`emptyForm`、`formFromAgent`、`diffAgentForm`、`sameList`、`parseMaxConcurrent`、`NO_PROJECT`、`AGENT_THINKING_LEVELS`。原样搬过去，行为不变 |
| `features/agents/AgentForm.tsx` | **新增** | 内嵌表单组件：所有字段 + sticky 动作条；create / edit 由 `mode` 区分；持有 `form` / `initial` / `submitting` 本地状态；提交调用 `onSaved` |
| `features/agents/AgentsPage.tsx` | **重写** | master-detail 编排：侧栏 + 列表 + 右侧内容切换（`creating` → 空白 `AgentForm`；有选中 → 编辑 `AgentForm`；否则 `EmptyState`）；删除流程仍在这里（confirm + `deleteAgent` + toast） |
| `features/agents/AgentsPage.test.tsx` | **重写** | 页面级用例（列表 / 选中 / 空态 / 新建 / 删除 / 折叠） |
| `features/agents/AgentDialog.test.tsx` → `AgentForm.test.tsx` | **迁移** | 表单逻辑用例迁到 `AgentForm`；helper 用例改从 `agent-form` 导入 |
| `store/realtime.ts` | 小改 | `selectedAgentId` + `selectAgent` + `getSelectedAgentId`；`removeAgent` 清选中；`setCurrentWorkspace` / `setServerScope` / `reset` 一并清 |
| `store/hooks.ts` | 小改 | `useSelectedAgentId` |
| `store/realtime.test.ts` | 小改 | 选择字段的 3 条断言（见 §6） |
| `.trellis/spec/frontend/component-guidelines.md` | 更新 | 删 single-column 描述；新增 Agents master-detail 一节；「Settings forms」一节改为指向 `AgentForm` |

### 2.1 为什么删掉 `AgentDialog` 而不是保留两种壳

PRD R3.1 要求右侧就是表单、不再弹窗；`AgentDialog` 的全部价值是「表单 + 提交」，表单搬走后它只剩一个 `AppDialog` 壳，没有调用方。保留它意味着两份表单字段 JSX 要同步（12-08 刚加了「所属项目」，未来加字段必然漂移）。所以：**一份字段 JSX（`AgentForm`），一个调用方（`AgentsPage`）**。

### 2.2 `AgentForm` 的接口

```ts
interface AgentFormProps {
  /** 'create' = 空白表单（agent 为 null）；'edit' = 编辑该 agent。 */
  mode: 'create' | 'edit'
  agent: Agent | null            // edit 时非空
  runtimes: Runtime[]
  /** create 成功：拿到服务端返回的 Agent；edit 成功：拿到更新后的 Agent。 */
  onSaved: (agent: Agent) => void
  /** create 态的「取消」。edit 态没有取消——「放弃更改」是表单内部行为。 */
  onCancel?: () => void
  /** edit 态头部的删除按钮回调；返回请求的 Promise，表单用它维持删除按钮的
   *  禁用态（局部 state，随 key 重挂载隔离——页面级 flag 会在切行后禁掉
   *  别的行的按钮，评审 B2）。确认 / toast / 409 处理都归页面。 */
  onDelete?: (agent: Agent) => Promise<void>
}
```

- 内部状态：`initial: FormState`、`form: FormState`、`submitting: boolean`、`deleting: boolean`（局部）、`alive: MutableRefObject<boolean>`。
- **重灌规则**：`AgentForm` 由父组件 `key={agent.id}`（edit）或 `key="new"`（create）挂载，切换 agent 即重挂载，`useState(() => formFromAgent(agent))` 的初始化就够了——**不需要** `AgentDialog` 那个 `[open, agent]` effect。这是 `IssueDetail` / `ConversationView` 已有的模式（spec §Master-detail pages：keyed so a switch resets state for free）。
- **卸载后到达的请求结果丢弃**（评审 B1）：`alive` ref 在 effect cleanup 置 `false`；`handleSubmit` 的 `.then` / `.finally` 与 `handleDelete` 的复位在 `!alive.current` 时直接 return。否则保存请求在途时用户点「新建」开始输入，响应回来会 `onSaved` → `setCreating(false)` → 新建表单被卸载、输入丢失。`.catch` 的 toast 不受守卫（全局反馈）。
- **保存成功后的基线重置**：`handleSubmit` 成功回调里 `const saved = formFromAgent(response); setInitial(saved); setForm(saved)`，以**服务端响应**为准（服务端可能规范化字段，如 `max_concurrent_tasks`），不以上发表单为准。
- `dirty = mode === 'create' ? true : Object.keys(diffAgentForm(initial, form)).length > 0`。`canSubmit` 与现 `AgentDialog` 完全一致（名称非空 / `maxConcurrent !== null` / `skillError === null` / `mcpError === null` / `!submitting` / `dirty`）。
- 「放弃更改」= `setForm(initial)`；`disabled={!dirty || submitting}`。
- 工作区 agent（`agent?.system_key`）：名称 / 所属项目 `disabled` + 现有 hint；edit 态头部不渲染删除按钮。

### 2.3 头部动作条的布局

```
<div className="sticky top-0 z-10 flex h-12 shrink-0 items-center gap-2 border-b border-border bg-surface pl-4 pr-2.5">
  <h2 className="min-w-0 truncate text-[15px] font-semibold leading-6 text-fg">
    {mode === 'create' ? '新建 agent' : form.name || '（未命名）'}
  </h2>
  {agent?.system_key && <Badge variant="accent">工作区</Badge>}
  <div className="ml-auto flex items-center gap-1">
    {mode === 'edit' ? (
      <>
        <IconButton variant="danger" size="md" aria-label={`删除 agent ${agent.name}`} onClick={…}><IconX /></IconButton>
        <span className="mx-1 h-5 w-px bg-border" aria-hidden />
        <Button variant="ghost" size="sm" disabled={!dirty || submitting} onClick={revert}>放弃更改</Button>
      </>
    ) : (
      <Button variant="ghost" size="sm" onClick={onCancel} disabled={submitting}>取消</Button>
    )}
    <Button variant="primary" size="sm" loading={submitting} disabled={!canSubmit} onClick={handleSubmit}>
      {mode === 'create' ? '创建' : '保存'}
    </Button>
  </div>
</div>
```

- 高度 / 内边距与 `PanelHeader` 完全一致（`h-12 … pl-4 pr-2.5 border-b`），所以侧栏折叠时上面的 `SidebarCollapsedBar`（48px）和它（48px）堆叠后左右两条线对齐。`bg-surface` 是 sticky 的必需品（遮住滚上来的内容）；MainCanvas 本身就是 `bg-surface`，同色不突兀。
- 标题用**表单里的** `form.name`（编辑名称时标题实时跟着变），空时「（未命名）」。
- 删除按钮放在最左（离「保存」最远）并加一条竖分隔，避免误点；`variant="danger"`。
- **不在头部放「未保存」文字提示**：`dirty` 已经通过「保存」可用 / 「放弃更改」可用两个状态表达，再加一行字会挤占 48px 头部。

### 2.4 列表行 `AgentRow`

```tsx
<button
  type="button"
  aria-current={selected ? 'true' : undefined}
  data-agent-selected={selected || undefined}
  className="-my-1 flex w-full flex-col items-stretch gap-0.5 rounded-md px-2 py-1.5 text-left text-xs text-fg-muted hover:bg-surface-hover hover:text-fg aria-current:bg-accent-soft aria-current:text-accent"
  title={agentRowTitle(agent, project, runtime)}   // 多行：名称 / 项目 / 模型 / Thinking / Runtime / 并发 / 更新时间
  onClick={() => onSelect(agent.id)}
>
  <span className="flex min-w-0 items-center gap-1.5">
    <span className="min-w-0 flex-1 truncate text-sm font-medium text-fg">{agent.name}</span>
    {agent.system_key && <Badge variant="accent">工作区</Badge>}
  </span>
  <span className="flex min-w-0 items-center gap-1.5">
    <span className="min-w-0 flex-1 truncate">
      {projectLabel(agent, projectById)} · {agent.model ?? '继承 runtime'}
    </span>
    <StatusDot state={runtime ? (runtime.status === 'online' ? 'on' : 'off') : 'unknown'} label={runtimeLabel(runtime) ?? '任意在线 runtime'} />
  </span>
</button>
```

- `projectLabel`：`agent.project_id ? (projectById.get(agent.project_id)?.name ?? '—') : '工作区级'`（PRD R2.1；项目被删但 `ui:agent` 重播未到的窗口期显示 `—`，与原表格退化一致）。
- `aria-current:` 变体：Tailwind v4 自带 `aria-current` 变体（等价 `[aria-current="true"]`）；但仓库里目前没有任何地方用过它（kit `NavItem` 是直接写属性 + 条件类），且 jsdom 测试断言的是类名存在与否。**采用条件类串**（`selected ? 'bg-accent-soft text-accent' : ''`，和 spec「Light sidebar lists」原文一致），不用变体。
- 第二行右端的 `StatusDot` 带 `sr-only` label；在线 `on`、离线 `off`、未绑定 `unknown`（空心）。离线 runtime 在 `title` 里写「（离线）」，行内不再加文字（窄栏）。
- 行外层 `<li>` 不需要 `group`（本任务没有行尾 hover 动作——删除在表单头部）。
- `agentRowTitle` / `projectLabel` 放 `agent-form.ts` 旁边的 `agent-list.ts`（纯函数，可单测）：输入 `(agent, projectName | null, runtime | null)`，输出多行字符串。

### 2.5 页面编排 `AgentsPage`

```tsx
export function AgentsPage() {
  const agents = useAgents()
  const runtimes = useRuntimes()
  const projects = useCurrentProjects()
  const storeSelectedId = useSelectedAgentId()
  const [creating, setCreating] = useState(false)
  const sidebar = useSidebarState('nontica.sidebar.agents')

  const sorted = useMemo(() => sortAgents(agents), [agents])     // 抽成 agent-list.ts 的 sortAgents
  const projectById = useMemo(…)
  const runtimeById = useMemo(…)

  // 有效选中：store 的 id 仍在列表 → 用它；否则回落到排序后的第一行。
  //   派生，不写回 store（否则删除 / 过滤会悄悄移动用户的选择——同 IssuesPage 的规则）。
  const selected = useMemo(() => {
    const found = storeSelectedId !== null ? sorted.find((a) => a.id === storeSelectedId) : undefined
    return found ?? sorted[0] ?? null
  }, [sorted, storeSelectedId])

  const startCreate = () => setCreating(true)
  const handleSaved = (agent: Agent) => {
    setCreating(false)
    realtimeStore.selectAgent(agent.id)          // create 与 edit 都选中到刚保存的那一行
  }
  // …删除流程同现在（confirm → deleteAgent → toast；成功后 ui:agent_deleted 帧
  //   removeAgent 清选中 → selected 派生回落到第一行）

  return (
    <>
      <SidebarPanel state={sidebar} title="Agents" actions={newAgentAction}>
        <AgentList sorted={sorted} selectedId={creating ? null : selected?.id} projectById runtimeById onSelect={(id) => { setCreating(false); realtimeStore.selectAgent(id) }} />
      </SidebarPanel>
      <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
        {sidebar.hidden && <SidebarCollapsedBar state={sidebar} title="Agents" actions={newAgentAction} />}
        {creating ? (
          <AgentForm key="new" mode="create" agent={null} runtimes={runtimes} onSaved={handleSaved} onCancel={() => setCreating(false)} />
        ) : selected !== null ? (
          <AgentForm key={selected.id} mode="edit" agent={selected} runtimes={runtimes} onSaved={handleSaved} onDelete={remove} />
        ) : (
          <EmptyState title="还没有 agent" description="新建一个 agent 后，任务创建时就可以选择它" action={<Button variant="primary" size="sm" onClick={startCreate}>…新建 agent</Button>} />
        )}
      </div>
    </>
  )
}
```

关键决定：

- **创建态下列表不高亮任何行**（`selectedId = creating ? null : selected?.id`），右侧标题「新建 agent」和列表的「无高亮」互相印证当前在新建。
- **`onDelete` 由页面注入**而不是 `AgentForm` 自己做：确认弹窗 + toast + `ApiError` 处理已在页面里，且删除是「对列表行的操作」，归属页面；`AgentForm` 只负责按钮与请求期间的禁用态。
- 右侧内容列本身不滚动（`overflow-hidden`，承载折叠条），`AgentForm` 内部是 `flex min-h-0 flex-1 flex-col` → 头部 sticky 区 + `div.min-h-0 flex-1.overflow-y-auto` 的字段区（`max-w-3xl` 包一层，`px-4 py-4`）。因为头部在 `AgentForm` 里、滚动容器也在 `AgentForm` 里，sticky 相对的是字段区滚动容器——**其实不需要 sticky**，头部是 flex 列的 `shrink-0` 项，字段区自己滚。这样更稳（不依赖 `top-0` 的包含块），也不需要 `bg-surface` 遮罩。**采用这个：头部 `shrink-0`，字段区独立滚动容器**，§2.3 的类名里去掉 `sticky top-0 z-10 bg-surface`。
- 空态（无 agent）：侧栏 `EmptyState`「还没有 agent」（无 action，窄栏放按钮会挤）+ 右侧 `EmptyState` 带「新建 agent」按钮。两处空态只在「workspace 真的一个 agent 都没有」时出现——注意 `ws.ts:349` 会在无 Nino 时自动 `bootstrapNino()`，所以正常使用下这个状态只在首帧前短暂出现；仍然要正确渲染（PRD AC7）。

### 2.6 store 改动

```ts
// StoreShape
selectedAgentId: string | null        // 初始 null

getSelectedAgentId = (): string | null => this.state.selectedAgentId

selectAgent(agentId: string | null): void {
  if (this.state.selectedAgentId === agentId) return
  this.state = { ...this.state, selectedAgentId: agentId }
  this.bump('agentSelection')       // 独立 key：不让 useAgents() 的订阅者重算（见下）
}
```

- **`bump('agentSelection')` 的副作用**：`useAgents()` 不会重渲染——`bump` 只递增指定的 key，`getAgents` 的缓存键是 `agents` revision，不受影响。实现要点：`bump(...kinds: keyof typeof this.revs)` 是**类型约束**，所以必须把 `agentSelection: 0` 加进 `revs` 初始表（`reset()` 里那张重置表也要加，否则 `revs` 类型不完整）。`getSelectedAgentId` 不走 `getSnapshot` 缓存（直接读 state，同 `getSelectedIssueId`）；`useSyncExternalStore` 在 `getSnapshot` 返回值不变时跳过重渲染，所以只有 `useSelectedAgentId` 的订阅者重渲染。对照：`selectIssue` bump 的是 `'issues'`，每次选 issue 会让全部 `useIssues()` 消费者重新计算——那是我特意避开的既有租粓。
- `removeAgent(id)`：`const selectedAgentId = this.state.selectedAgentId === id ? null : this.state.selectedAgentId`，同 `removeIssue`；bump `'agents'` 与 `'agentSelection'` 一起（一次通知）。
- `setCurrentWorkspace` 的清空块加 `selectedAgentId: null`；`setServerScope` 与 `reset()` 都是 `...initialState` 整体替换，`initialState` 里加上字段即自动覆盖，不需要单独改。
- **`applySnapshot` 不清选择**（和 Issues / 对话一致）；重连后的 snapshot 若不含该 agent，由页面派生回落处理。PRD R4.1 原文「`applySnapshot` 时与其他选择一起重置」据此修正。

## 3. 数据流

### 3.1 编辑保存

```
用户改字段 → AgentForm.setForm → dirty=true → 「保存」可用
  → 点击保存 → handleSubmit：
      patch = diffAgentForm(initial, form)        // 只含有差异的键
      api.updateAgent(agent.id, patch)
        .then(responded => { setInitial(formFromAgent(responded)); setForm(same); onSaved(responded); toast('agent 已保存') })
        .catch(err => toast.error(ApiError.message))   // 表单不动
  → 服务端广播 ui:agent → store.upsertAgent → agents Map 替换
  → AgentsPage 重渲染；selected 通过 id 重新从 sorted 里 find，拿到的是**新对象**
  → AgentForm 的 agent prop 变了，但 key 没变 → 不重挂载 → 表单保留用户刚输入的值（与服务端响应一致）
```

竞态说明：HTTP 响应与 `ui:agent` 帧谁先到都无所谓——表单基线以 HTTP 响应为准，列表行以帧（或响应后的下一次 snapshot）为准，两者内容相同。**不要**在 `agent` prop 变化时用 effect 重灌表单（那会在用户正打字时被一帧 `ui:agent`（比如 runtime 状态变化触发的 agent 重播）冲掉输入）；key-based 重挂载是唯一的重灌时机。

### 3.2 新建

```
点「新建」→ creating=true → 右侧 <AgentForm key="new" mode="create">
  → 填写 → 创建 → api.createAgent(全量)
      .then(created => { toast('agent 已创建'); onSaved(created) })
  → handleSaved：setCreating(false)；realtimeStore.selectAgent(created.id)
  → selected 派生：sorted 里此时**可能还没有**这一行（ui:agent 帧未到）
      → 回落到第一行 → 闪一下别人的表单 ❌
```

这是一个真实的时序坑。解决：`handleSaved` 里在 `selectAgent` 之前先 `realtimeStore.upsertAgent(created)`——用 HTTP 响应立刻把行放进 store（随后到达的 `ui:agent` 帧是同一行的幂等 upsert）。这不是「乐观写」：请求已经成功，写进去的是服务端返回的最终对象，和 `WorkspaceSwitcher` 创建后 `upsertWorkspace` 的既有做法一致（spec §Workspace & project UI：create → upsert locally and switch immediately, must not wait for the frame）。写进 design 并在 spec 里记一条。

### 3.3 删除

```
表单头部「删除」→ 页面的 remove(agent)：confirm → api.deleteAgent(id)
  → 204：toast('agent 已删除')；行由 ui:agent_deleted 帧移除 → removeAgent 清选中 → selected 回落第一行
  → 409：toast.error(服务端原文)，表单不动
```

与现状一致，只是触发点从表格行尾搬到表单头部。「删除进行中」的按钮禁用态是 `AgentForm` 的局部 state（`deleting`），由 `onDelete(agent)` 返回的 Promise 维持——页面的 `remove` 返回请求链的 Promise（取消确认时立即落定；`.catch` 吞掉 rejection，所以永远 resolve），`handleDelete` 在 `.finally` 复位。不用页面级 `deleting` flag：删除 A 在途时切到 B，B 的按钮会被错误禁用（评审 B2，有回归用例）。

## 4. 兼容性与迁移

- 无持久化数据迁移；`localStorage` 新增一个 key `nontica.sidebar.agents`（`{width, collapsed}`，`sidebar-prefs.ts` 的既有格式）。
- `AgentDialog.tsx` / `AgentDialog.test.tsx` 删除；`grep -rn "AgentDialog" desktop/` 实施后应为 0（spec 里的文字引用随 §5 更新）。
- `12-08-agent-project-binding` 的未提交改动（`FormState.projectId` / `NO_PROJECT` / 所属项目 Select / diff 的 `project_id`）随文件搬迁保留，一行逻辑不丢；搬迁后在 `agent-form.ts` / `AgentForm.tsx` 的对应位置保留其注释。
- 工作区 agent 的三条规则（名称禁用 + hint、项目禁用 + hint、无删除）原样保留。
- 回滚：本任务只改渲染层，`git revert` 提交即可；store 新字段无持久化，无残留。

## 5. spec 同步（`.trellis/spec/frontend/component-guidelines.md`）

1. §Styling rules「Layout skeleton」：`a single-column page (Agents) is PanelHeader + scrollable body` → 改为「Agents 页自 12-09-agents-master-detail 起也是 master-detail；单列页只剩 Projects」。
2. §Where components live：`renderer/src/features/agents/` 示例改为 `AgentsPage`, `AgentForm`, `agent-form.ts`。
3. 「Settings forms: one create / edit dialog, diff-only PATCH (`features/agents/AgentDialog.tsx`)」整节改名为「Settings form (`features/agents/AgentForm.tsx`)」，内容更新：
   - 不再是 dialog；`mode: 'create' | 'edit'` + `agent` + `onSaved`；父组件按 `agent.id` key 重挂载，**不用 effect 重灌**（说明 `ui:agent` 帧会冲掉正在输入的内容）。
   - diff-only PATCH / 本地校验 / 4xx 原文 / 成功以**响应**为新基线——保留。
   - Select 哨兵、searchable 约束、runtime 联动清模型——保留（指向 `agent-form.ts` / `model-options.ts`）。
4. §System agents in the UI：`AgentsPage` pins system agents to the top … shows the「工作区」Badge and hides the delete button → 改为列表行 + 表单头部的描述；`AgentDialog disables the name Input` → `AgentForm`。
5. §Agent ⇄ project binding：`AgentsPage shows a「项目」column` → 「列表第二行显示项目名（未绑定为「工作区级」）」。
6. 新增小节「Agents master-detail (`features/agents/AgentsPage.tsx`, since 12-09-agents-master-detail)」：
   - 行形状（两行式 button、`aria-current`、`data-agent-selected`、`title` 多行）、排序 `sortAgents`、`projectLabel` 的 `—` / 工作区级退化。
   - 选择：`selectedAgentId` 在 store（独立 revision key），页面派生有效选中（回落首行、不写回）、`creating` 时列表无高亮、`applySnapshot` 不清选择。
   - 新建成功后 `upsertAgent(response)` + `selectAgent(id)`（不等帧，避免闪回第一行）——引用 `WorkspaceSwitcher` 同款先例。
   - 表单头是 `shrink-0` 行 + 字段区独立滚动（不用 sticky）；删除按钮归页面、确认流程不变。
   - 已知限制：切换行不拦截未保存更改（PRD Out of scope）。
7. `state-management.md` §Event → store mapping 表：`ui:agent_deleted | removeAgent(id) | also clears selectedAgentId if it pointed at the deleted row`；`setCurrentWorkspace` 的清空列表加 `selectedAgentId`。

## 6. 测试设计

### 6.1 `AgentForm.test.tsx`（从 `AgentDialog.test.tsx` 迁移，49 个用例保留）

- 渲染方式从 `<AgentDialog open agent runtimes onOpenChange />` 改为 `<AgentForm mode={agent ? 'edit' : 'create'} agent runtimes onSaved={onSavedMock} onCancel />`。
- 「dialog stays open on 4xx」→「表单仍在、`onSaved` 未被调用」；「success closes the dialog」→「`onSaved` 被以响应 Agent 调用」。
- 其余断言（payload 形状、diff 键集、disabled 条件、runtime 联动、哨兵映射、三个开关 diff）逐条保留。
- 新增：①「保存成功后表单以响应为新基线：再改回原值时保存不可用」②「放弃更改恢复 initial 并禁用自身」③「标题跟随 form.name」④「edit 态 Untouched：保存禁用、放弃禁用」。
- helper 用例改 `import { … } from './agent-form'`。

### 6.2 `AgentsPage.test.tsx`（重写）

行查询用 `within(screen.getByRole('list', { name: 'agent 列表' }))` + `getAllByRole('button')`（每行一个 button）或 `getByRole('button', { name: /reviewer/ })`（行 button 的 accessible name = 两行文本拼接）。

| 用例 | 断言 |
|---|---|
| 无 agent | 两侧空态文案；`queryByRole('table') === null`；`getByRole('button', { name: '新建 agent' })`（右侧空态按钮 + 头部 IconButton，`getAllBy…` 长度 2） |
| 行内容 | reviewer 行文本含 `工作区级 · 继承 runtime`；绑定项目 + 模型的行含 `shop · openai/gpt-5`；项目被删 → `— · …` |
| 工作区徽章 | Nino 行 `getByText('工作区')`；普通行无 |
| runtime 点 | 在线 / 离线 / 未绑定三种 `StatusDot`（`getByRole('status')`? 用 `sr-only` 文案或 `title` 断言）；离线在 `title` 中含「（离线）」 |
| 排序 | 列表 button 顺序：Nino → aaa → zzz |
| 选中态 | 首行 `aria-current="true"` + `data-agent-selected`；点击第二行后切换；右侧标题变为该名称 |
| 新建 | 点头部「新建 agent」→ 标题「新建 agent」、列表无 `aria-current`、「创建」禁用（空名）；填名 + 点创建 → `createAgent` 被调、`onSaved` → 列表出现新行并 `aria-current`、「创建」按钮消失 |
| 新建取消 | 「取消」→ 回到之前选中行 |
| 编辑保存 | 改并发 → 「保存」可用、「放弃更改」可用 → 保存 → `updateAgent(id, { max_concurrent_tasks: 2 })` 仅含该键 → 成功 toast → 保存再次禁用 |
| 放弃 | 改 → 放弃 → 输入框恢复、保存禁用 |
| 4xx | `updateAgent` reject `ApiError(…, 400)` → `toastError` 收到原文、保存仍可用、表单值保留 |
| 删除 | 头部「删除 agent reviewer」→ confirm → `deleteAgent('a-1')`；dismiss → 不调；409 → toast 原文；`removeAgent` 帧后 → 行消失、首行回落为选中（或空态） |
| 工作区 agent | 名称 / 项目 `disabled`、无删除按钮 |
| 折叠 | `sidebar.hidden` 时右侧顶部出现折叠条（含新建按钮）——通过 mock `matchMedia` 让 `isNarrowViewport` 为真，或 `localStorage` 预置 `collapsed: true`；断言 `getByRole('button', { name: '展开列表' })` |

### 6.3 `store/realtime.test.ts`

- `selectAgent` 设置 / `getSelectedAgentId`；`removeAgent` 清选中；`setCurrentWorkspace` 清 `selectedAgentId`（追加到现有「setCurrentWorkspace persists …」用例）。

### 6.4 `agent-list.test.ts`

- `sortAgents`（system 先、名称序）、`projectLabel` 三态、`agentRowTitle` 含各字段与离线标注。

## 7. 取舍记录

- **删 `AgentDialog` 而非并存**：一份字段 JSX，避免未来加字段漂移（§2.1）。
- **key 重挂载 vs effect 重灌**：选 key。effect 会被无关的 `ui:agent` 帧触发并冲掉输入（§3.1）。
- **表单头部不用 sticky**：滚动容器在表单内部，头部是 flex 列的 `shrink-0` 项，天然固定（§2.5）。
- **删除按钮归页面、禁用态归表单**：确认 + toast + 409 处理在页面（列表级操作）；「删除进行中」是表单局部 state，随 key 重挂载隔离，页面级 flag 会在切行后禁掉别的行的按钮（§2.5 / §3.3）。
- **卸载后丢弃在途结果**：保存 / 删除的响应落地时若表单已被 key 重挂载换掉，不再 setState、不再 `onSaved`——否则会把用户拽回旧行或丢掉正在填的新建表单（§2.2）。
- **选择用独立 revision key**：避免每次选行让全部 `useAgents()` 消费者重渲染（§2.6）。
- **新建成功后本地 `upsertAgent`**：否则 `ui:agent` 帧到达前会闪回第一行；有 `WorkspaceSwitcher` 先例，且写入的是服务端最终对象，不是乐观值（§3.2）。
- **`applySnapshot` 不清选择**：与 Issues / 对话一致，页面派生回落足够；重连不应把用户踢回首行（§2.6）。
- **列表不显示 skills / MCP / 继承徽章**：窄栏放不下，右侧表单就是这些配置的全量视图（PRD R2.5）。
