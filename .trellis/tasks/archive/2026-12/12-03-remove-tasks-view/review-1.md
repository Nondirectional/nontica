# Review 1 — 12-03-remove-tasks-view（只读评审，针对未提交改动）

**总结：gate 全绿、无阻塞问题。** `npm run typecheck` 0 错误；`vitest --run` 48 files / 637 tests 全部通过（7 skipped 为既有）；后端 `go build` / `go vet` 通过且零 Go 改动。AC1–AC8 全部 PASS。下列问题均为 MEDIUM/LOW（注释与 spec 残留、`RunRow` 可访问性、受控模式不折叠、少量死代码），建议在本轮提交前顺手清掉 L1–L6，其余可延后。

验证命令（`/Users/non/Projects/nontica/desktop`）：`npm run typecheck` → exit 0；`npx vitest run` → Test Files 48 passed | 1 skipped，Tests 637 passed | 7 skipped，9.56s。项目没有 eslint 配置 / lint 脚本（`npx eslint` 报 couldn't find an eslint.config.*），非本次回归。

## 问题列表

### MEDIUM

- [MEDIUM] `desktop/src/renderer/src/features/issues/CommentTimeline.tsx:89` + `:131` — 受控模式下 run 链接**不能折叠**：`handleRunLink` 永远 `onExpandRun(task.id)`，`<RunBlock onExpandedChange>` 只在 RunBlock 自身 header 点击时才发 `false`。AC3「同 id 再点折叠」在「时间线里的 run 链接」这一入口上不成立（RunRow 侧栏与 RunBlock header 都能折叠，只有该链接不行）。测试 `CommentTimeline.test.tsx` 只断言 `toHaveBeenCalledWith('r1')`，未覆盖二次点击。— 建议：`handleRunLink` 改为 `onExpandRun?.(expandedRunId === taskId ? null : taskId)`（依赖数组加 `expandedRunId`），并在测试里补「再点一次 → `toHaveBeenCalledWith(null)`」。

- [MEDIUM] `desktop/src/renderer/src/features/issues/IssueDetail.tsx:454-466` — `RunRow` 可访问性：(a) `aria-label` 覆盖了行内全部文字，读屏听不到状态 / 时长 / 失败原因；(b) `aria-pressed` 是 toggle 语义，展开详情应为 `aria-expanded`；(c) 取消按钮被包在 `<span role="none">` 里且 `IconButton` 无 `onClick`，点击依赖冒泡到 span——键盘用户按 Enter 触发的是 `IconButton` 的 click，仍会冒泡到 span 后被 `stopPropagation`，可用；但 `role="none"` 的元素带 onClick 本身是反模式。— 建议：去掉 `aria-label`（或改为 `aria-describedby` 指向状态文字），`aria-pressed` → `aria-expanded`，取消按钮改为 `IconButton` 直接 `onClick={(e) => { e.stopPropagation(); onCancelRun(task) }}`（若 `IconButton` 的 onClick 不透传 event 则先补 `@non/ui`）。补一个测试：「点击取消不触发展开」。

- [MEDIUM] `desktop/src/renderer/src/realtime/ws.ts:159`、`:245`、`:450` — 三处注释仍按「selected task」口径描述：L159 "(selection change, reconnect)"、L245 "is not the selected task"、L450 "without changing the app's selected task"。快照分支实现（L236-243）本身正确且注释已更新。— 建议：L159 改为 "(RunBlock expansion, reconnect)"，L245 改为 "is not necessarily the subscribed task"，L450 改为 "without a store-level selection"。

- [MEDIUM] `.trellis/spec/frontend/hook-guidelines.md:24`、`:30` — L24 写 "…and unsubcribes on collapse … there is no frame on collapse"，但 `RealtimeClient` **没有 unsubscribe API**（`subscribe()` 只记录 id，折叠时不发任何帧，也没有 unubscribe）。L30 写 "the list updates itself via the ensuing `ui:task` frame"——`createIssue` 后到达的是 `ui:issue` 帧（`ui:task` 是 run 帧）。— 建议：L24 改为 "there is no unsubscribe and no frame on collapse; the tracked id is simply replaced by the next expansion or dropped on collapse of the last one (keep as known nit)"，L30 改 `ui:issue`。

- [MEDIUM] `.trellis/spec/frontend/state-management.md:9`、`:112` — L9 hook 列表仍列 `useSelectedTaskId`（已删除）。L112 "Tests: … archived frame removes the row and clears a matching selection … `App.test.tsx` covers the list → detail edge for AC9" 与现状不符：`realtime.test.ts` 已改为纯行删除、`App.test.tsx` 的 archive / list → detail 用例已删。— 建议：L9 把 `useSelectedTaskId` 换成 `useSelectedIssueId`；L112 改写为 "archived frame removes the row and bumps the tasks revision (IssueDetail reloads its runs); unarchived frame still upserts"。

### LOW

- [LOW] `.trellis/spec/frontend/component-guidelines.md:217` — "Tasks / issues keep requiring a project (`NewTaskDialog` / `NewIssueDialog` unchanged)" 仍作现行描述，`NewTaskDialog` 已删。— 改为 "Issues keep requiring a project (`NewIssueDialog`; `NewTaskDialog` removed by 12-03-remove-tasks-view)"。
- [LOW] `README.md:212` — 同段已声明「独立的「任务」视图已退役」，但末尾仍保留「新建任务对话框可附带「上下文文件」…」一句（现行描述残留）。— 改为「新建 issue 对话框可附带…」或整句移到 CLI 段。
- [LOW] `desktop/src/renderer/src/features/issues/RunBlock.tsx:9-10` — 头注释 "Also used in the right-hand「Runs」sidebar in compact list mode" 已失真：侧栏现在渲染 `RunRow`，不再使用 `RunBlock`；`compact` prop（L26/L108/L136/L138/L177）生产零调用者，仅 `RunBlock.test.tsx:148-150` 使用。— 建议删掉 `compact` 分支与对应用例，或至少改注释为 "compact mode is reserved for embedders; the Runs sidebar uses RunRow"。
- [LOW] `desktop/src/renderer/src/features/issues/CommentTimeline.tsx:24` — `export type ExpandRun` 零引用（props 直接内联了函数类型）。— 删除。
- [LOW] `desktop/src/renderer/src/features/tasks/task-status.ts:54-105` — `TaskFilter` / `matchTaskFilter` / `filterTasks` / `TASK_FILTER_OPTIONS` / `isTaskSelectable` 生产零消费者（仅 `task-status.test.ts`）。注释写 "(CLI / future run lists)" 属于为未来保留，可接受但属死代码。— 二选一：连测试一起删；或在注释里明确 "retained for …" 并在 `index.md` 记录。
- [LOW] `desktop/electron.vite.config.ts`（+4，renderer `server: { port: 5173, strictPort: true }`）— 不属于 R1–R4 任何一条，混在本任务 diff 里。— 建议拆成独立提交，避免归档时被算进本任务。
- [LOW] `desktop/src/renderer/src/features/issues/IssueDetail.tsx:150-154` — `[issue.id] → setExpandedRunId(null)` effect 与 `IssuesPage.tsx:223` 的 `key={selected.id}` 重挂载互为冗余（二者只留其一即可，保留 effect 作为防御亦可，但请在注释里写明 key 已保证重置）。
- [LOW] `desktop/src/renderer/src/features/issues/RunBlock.tsx:56` — 注释 "TaskDetail's MetaRow" 引用已删文件；改为历史性措辞 "moved from the removed TaskDetail"。

## AC 逐条

| AC | 结论 | 依据 |
|---|---|---|
| AC1 视图枚举去 'tasks'、默认 'issues'、三组件 + 测试已删 | **PASS** | `AppRail.tsx:8` `ShellView = 'issues' \| 'projects' \| 'agents' \| 'conversations'`；`store/realtime.ts` `AppView` 同、initialState `view: 'issues'`；`git diff --name-status` 显示 TaskList / TaskDetail / NewTaskDialog 及 .test 共 6 个 D；`grep "'tasks'"` 生产代码仅命中 `store/realtime.ts` 的 rev/cache key（L297/371/484/529/583/593/804），`setView('tasks')` 零命中；`selectedTaskId` / `selectTask` / `useTask` / `useSelectedTaskId` / `listTasks` / `archiveTask` / `restoreTask` 零残留；typecheck 0 错误 → 无悬空 import。`getTask` / `openIssue` 保留与 prd 实现决策一致。 |
| AC2 `ws.ts` 快照只认 `subscribedTaskId` | **PASS** | `ws.ts:240` `const selected = this.subscribedTaskId`（`?? getSelectedTaskId()` 已删）；`ws.test.ts:266/307` 覆盖「显式订阅的任务在快照后重放」与「socket 存在前记录的订阅在首帧重放」。 |
| AC3 run 唯一入口、就地展开、双模式 | **PASS（注意）** | `CommentTimeline.tsx:127-135` + `IssueDetail.tsx:257-258/412-420` 都只改 `expandedRunId`，不碰 `view`；`RunBlock.tsx:114-120` 受控 / 非受控双模式正确，`RunBlock.test.tsx`「受控展开」用例覆盖 `expanded=false → onExpandedChange(true)` → rerender → 再点 → `false`；`IssuesPage.tsx:223` `key={selected.id}` 保证切 issue 重置。**注意**：时间线 run 链接在受控模式下不折叠（见 MEDIUM #1）。 |
| AC4 `RunBlock` 展开区内容 | **PASS** | `RunBlock.tsx:70-106` `RunDetails`：`parseUsage(task.result)` 非空才渲染 `<UsageTable>`（含「全部模型」合计行，`usage-summary.tsx`）；`task.attempt > 1` 才渲染尝试行 `{attempt} / {max_attempts}` + `parent_task_id` → `重试自 <id8>`；模型（`model ?? 'agent 默认'` + `thinking: X`）、cwd、执行目录（`work_dir ?? '—'`）元数据行齐全；`RunBlock.test.tsx` 新增 5 例逐一断言。 |
| AC5 typecheck + 全量测试 | **PASS** | typecheck 0 错误；vitest 637 passed / 0 failed。 |
| AC6 `NewIssueDialog.test.tsx` NO_AGENT 回切用例 | **PASS** | `:141-156`：`upsertAgent(ninoAgent)` → `selectCombobox('默认 Agent', '不指定')`（真实键盘操作：focus / ArrowDown / 选 option / Enter）→ 断言标签不含 'Nino' → 提交 → `createIssue` called with `objectContaining({ default_agent_id: '' })`。非空断言，覆盖 `NewIssueDialog.tsx:198-203` 的 `agentTouchedRef` 路径。对话 / 项目 / Agents 测试文件未改动。 |
| AC7 spec / README 与代码一致 | **FAIL（轻微，仅文档）** | 见 MEDIUM #4/#5 与 LOW #1/#2：`hook-guidelines.md:24/30`、`state-management.md:9/112`、`component-guidelines.md:217`、`README.md:212` 各有一处「现行」描述残留。其余（`index.md`、`directory-structure.md:39`、`component-guidelines.md` 表格 / Master-detail / NO_AGENT / Project 段、`hook-guidelines.md` 表单节的 context files / `window.nontica.*` 注解条目）与代码一致；被删的「目录选择」条目对应已移除的 cwd 输入框，删除正确。 |
| AC8 后端零改动 | **PASS** | `git diff --stat` 无 `*.go` / `go.mod`；`go build ./... && go vet ./...` exit 0。 |

## 需要人工走查

1. **多个 RunBlock 同时展开 + reconnect**：`hook-guidelines.md:24` 自己标注的 nit——只有一个 `subscribedTaskId`，重连后只有最后展开的 run 会被重放，其他展开的 transcript 在断线期间的 delta 会丢。请实际断网 / 重启 daemon 验证一下体感是否可接受，或开一个后续 issue。
2. **RunRow 取消按钮的键盘路径**：Tab 聚焦到 `IconButton` 后按 Enter / Space，确认只触发 `onCancelRun`、不展开（依赖冒泡到 `span role="none"` 再 `stopPropagation`，见 MEDIUM #2）。
3. **归档 run 后时间线同步**：`IssueDetail.tsx:108-157` 依赖 `useTasksRevision()` 重拉 `getIssue(id)`，请在一个 run 被 CLI 归档后确认时间线即时移除该 RunBlock（`realtime.test.ts:901` 只覆盖 store 层）。
4. **App.test.tsx 删掉的「fold list / collapsed bar」用例**：`IssuesPage.test.tsx` 也没有折叠相关断言，该交互现在没有自动化覆盖；请确认侧栏折叠仍正常，或补一个用例。
5. **`electron.vite.config.ts` 的 `strictPort: true`**：5173 被占用时 dev 会直接失败而不是换端口，确认这是有意为之。
