# Review 1 — 12-10-projects-master-detail（项目页 master-detail）

> 评审对象：工作区未提交改动（`git status` 14 路径）。方法：逐文件读 diff + 顺着调用链读 store / hooks / 先例
> （AgentsPage / AgentForm）；**变异测试**（在 `/tmp` 副本上逐条删除被测代码并运行 vitest，验证「删掉它命名的代码就会变红」）。
> 仓库文件未做任何修改；`tsc --noEmit` 0 错误；`projects/` + `realtime.test.ts` 4 文件 114 用例全绿。
> 注：任务描述说 spec 尚未改，但评审时 `.nonllis/spec/frontend/{component-guidelines,state-management,hook-guidelines,index}.md`
> 已在工作区被同步（mtime 19:47），因此第 3 类改为「评审已写入的 spec 是否准确」。

严重级别：**blocker**（必须修才能提交）/ **should-fix**（提交前应修）/ **nit** / **ok**（明确核过，无问题）。

---

## 1. 正确性

### 1.1 keyed-remount 重灌 — ok
- `ProjectsPage.tsx:185-194`：`<ProjectForm key="new" …>` / `<ProjectForm key={selected.id} …>`，与 `AgentsPage.tsx:185-196` 同形。
- `ProjectForm.tsx:52-53`：`useState(() => formFromProject(project))` / `useState(initial)`，只在挂载读 prop；全文件无 `useEffect`（`grep -n useEffect ProjectForm.tsx` 为空）。
- `ProjectForm.tsx:60-62`：`savedFiles` 初值 `project?.context_files ?? []` 同样只在挂载读。**ok**。

### 1.2 保存成功后的重基线化（PRD R3.4）— ok，逐项核过
`ProjectForm.tsx:151-165` 的 `.then`：
- `formFromProject(responded)` → `setInitial` + `setForm`（:153-155）✓
- `setSavedFiles(responded.context_files ?? [])`（:159）✓
- `setFilesTouched(false)`（:160）✓、`files.reset()`（:161）✓
- 顺序：全部在 `toast` / `onSaved` 之前，同步 setState，一次 batch。✓
- 漏掉的 state 排查：`submitting` 由 `.finally` 复位（:172-174）；`deleting` 与保存无关；`files.dragOver` 由 drop/leave 自管；
  `useContextAttachments` 内部只有 `attachments` / `attachmentBodies` / `dragOver`，`reset()` 覆盖前两者（`useContextAttachments.ts:101-104`）。**没有漏掉的 state。**
- 变异验证：M4（不重置 `filesTouched`）、M5（不 `files.reset()`）、M6（不重灌 `savedFiles`）、M7（不重灌 initial/form）→ 各 1–2 例变红。✓

### 1.3 `useAlive` 守卫位置 — ok，与 AgentForm 同形
- `.then` 首行 `if (!alive.current) return`（`ProjectForm.tsx:150`）↔ `AgentForm.tsx:147`。
- `.finally` 内 `if (alive.current) setSubmitting(false)`（`ProjectForm.tsx:173`）↔ `AgentForm.tsx:168`。
- `.catch` 的 `toast.error` **不守卫**（`ProjectForm.tsx:167-169`）↔ `AgentForm.tsx:164-166`。
- `handleDelete` 的 `.finally` 守卫（`ProjectForm.tsx:178-180`）↔ `AgentForm.tsx:184-186`。
- 变异验证：M1（去 `.then` 守卫）→ `ProjectsPage.test`「a save response that lands after the user switched to 新建 is dropped」变红 ✓；M3（给 `.catch` 加守卫）→「a 4xx that lands after the user left the row still toasts」变红 ✓。
- M2（去 `.finally` 守卫）无变化红——这是 spec §Alive guard 明说的「不可测」类（卸载后 setState 静默 no-op），**不是缺陷**，靠 review 保形。

### 1.4 `ProjectsPage.handleSaved` 顺序 — ok
`ProjectsPage.tsx:122-126`：`setCreating(false)` → `upsertProject(project)` → `selectProject(project.id)`；create 与 edit 共用（edit 也 upsert，PRD D4）。
- M11（去掉 upsert）→「create: … upserts + selects the response row」+「edit: the response is upserted into the store so a later switch back uses the new baseline」2 例变红 ✓。
- M10（先 select 后 upsert）无变化红：`selectProject` 与 `upsertProject` 在同一同步事件回调里，React 18 自动批处理下只渲染一次，**顺序在 jsdom 里不可观察**，也与 `AgentsPage.test` 现状一致（那边同样没有顺序用例）。**ok**（顺序正确，靠注释 + review 保形）。

### 1.5 store — ok，含对任务描述里那个疑问的回答
- `selectProject` 只 bump `projectSelection`（`realtime.ts:588-592`）；M19（改 bump `'projects'`）→ `realtime.test.ts`「…bumps only projectSelection」变红 ✓。
- `removeProject` 清选中并 bump `'projectSelection'`（`realtime.ts:844, 862-863`）；M21 → 变红 ✓。
- **`setCurrentWorkspace` 的 bump 列表**：HEAD 版本是 `'tasks','task','messages','followup','agents','issues',…`
  （`git show HEAD:…realtime.ts` 第 500 行），**原本就没有 `agentSelection`**；本次 diff 新增了 `'agentSelection','projectSelection'` 两个键（`realtime.ts:511`）。
  结论：先例里确实「不一致」，本次**顺手把 agent 的也补齐了**，是对的方向。M23/M24（去掉 bump 列表里的 selection 键）都不变红——
  功能上无影响（`getSelected*` 直读 state，任何 `revisionBump()` 都让 `useSyncExternalStore` 重读），
  spec `state-management.md` 新增段已如实写明这一点。**ok**，但这是一处**超出 PRD 的微小顺带改动**（见第 4 类）。
- `applySnapshot` 不碰选中（`realtime.ts:538-546`）；M25 → 变红 ✓。
- `reset()` 的 `revs` 表补键（`realtime.ts:959`）✓；`initialState`（:230）✓。

### 1.6 上下文文件数据契约 — ok，完整保留
- 编辑态：`...(filesTouched ? { context_files: contextFiles } : {})`（`ProjectForm.tsx:143`），与 HEAD `ProjectDialog.tsx:157` 逐字相同；M8（无条件发）→ 3 例变红 ✓。
- 创建态：`...(contextFiles.length > 0 ? { context_files } : {})`（`ProjectForm.tsx:136`）同 HEAD（旧代码多一个永假的 `contextFiles !== undefined &&`，删掉无行为差异）。
- `canSubmit` / `dirty`（`ProjectForm.tsx:118-123`）同 HEAD 的 `canSubmit`，新增 `dirty` 供「放弃更改」使用。
- 提示文案与条件 `!creating && !filesTouched && savedFiles.length > 0`（`ProjectForm.tsx:317-321`）同 HEAD 的 `editing && …`。
- onDrop 置 `filesTouched`（`ProjectForm.tsx:273-277`）：旧代码有一段 `const before = …; void before` 的死代码，本次清掉，行为不变。
- `diffProjectForm`（`project-form.ts:29-37`）与 HEAD `ProjectDialog.tsx:59-66` 逐字相同。

### 1.7 字段与文案对等（PRD R3.1）— 一处 nit
- 字段 id 六个全部保留（`ProjectForm.tsx:238, 249, 273, 289, 305` + dropzone `:264`）。✓
- 文案逐字相同，唯一有意差异：根目录 hint 追加「任务与 issue 的 cwd 来自项目根目录」（PRD R3.8 要求）。✓
- **nit** `ProjectForm.tsx:288`：指令 `Textarea rows={5}` → `rows={10}`。PRD R3.1 写「字段与现 ProjectDialog 完全一致…全部文案不变」，
  `rows` 不算文案，但属于未声明的视觉改动（与 `AgentForm.tsx:333` 的 `rows={10}` 对齐，可解释）。请在 PRD 或提交说明里记一句，或改回 5。

---

## 2. 测试

### 2.1 变异测试汇总（26 条变异 / 114 用例）

| 变异 | 结果 | 判定 |
|---|---|---|
| M1 去 `.then` 守卫 | 1 红 | ✓ |
| M2 去 `.finally` 守卫 | 全绿 | 不可测类（spec 明示），ok |
| M3 给 `.catch` 加守卫 | 1 红 | ✓ |
| M4–M7 重基线化四项 | 各 1–2 红 | ✓ |
| M8 无条件发 `context_files` | 3 红 | ✓ data-loss 守卫有效 |
| M9 去 onDrop 的 `setFilesTouched` | 全绿 | **既有缺口**：全仓库无 `fireEvent.drop` 用例（旧弹窗也没有），非本次回归 → should-fix（见 2.4） |
| M10 先 select 后 upsert | 全绿 | jsdom 不可观察，ok |
| M11 去 upsert | 2 红 | ✓ |
| M12 新建态仍高亮 | 2 红 | ✓ |
| M13 `selectRow` 不退出新建态 | 全绿 | **可测但未测**（见下）→ should-fix |
| M14 去首行回落 | 12 红 | ✓ |
| M15 去 `title` | 1 红 | ✓ |
| M16 去 `aria-current` | 5 红 | ✓ |
| M17 `remove()` 立即落定（无请求期间禁用） | 全绿 | **should-fix**（见 2.3） |
| M18 去 409 toast | 1 红 | ✓ |
| M19 selectProject bump `'projects'` | 1 红 | ✓ |
| M20 selectProject 不 bump | 3 红 | ✓ |
| M21 removeProject 不清选中 | 1 红 | ✓ |
| M22 setCurrentWorkspace 不清选中 | 1 红 | ✓ |
| M23/M24 bump 列表去 selection 键 | 全绿 | 功能上无影响，ok（spec 已说明） |
| M25 applySnapshot 清选中 | 1 红 | ✓ |
| M26 selectProject 不去重 | 全绿 | nit（去重只是省一次渲染） |

### 2.2 伪用例排查（「卸载后 setState」类）— ok
- `ProjectsPage.test.tsx:262-282`「a save response that lands after the user switched to 新建 is dropped」：断言的是**仍存活的父组件**状态
  （`heading '新建项目'` 仍在、名称输入框 `half-typed` 保留、行无 `aria-current`）——是真用例，M1 变红证实。
- `:284-296`「a 4xx that lands after the user left the row still toasts」：断言 toast 例外，M3 变红证实。
- `ProjectForm.test.tsx` 里**没有**卸载类用例。✓

### 2.3 should-fix：删除请求期间禁用态没有页面级用例
- `ProjectForm.test.tsx:268-290` 用 `onDelete` 桩验证了**表单**这一侧的 `disabled` / 复位；但 `ProjectsPage.remove` 必须**返回请求的 Promise**（PRD R6.1）
  这条接线没有用例：M17 把 `remove` 改成 `void confirm(…)` + `return Promise.resolve()` 后 114 例全绿。
- 先例 `AgentsPage.test.tsx:446-474`「delete: the in-flight disable is local to the row — switching rows keeps the other delete button enabled」
  用 `deleteAgentMock.mockReturnValueOnce(new Promise(…))` 挂起请求并断言按钮 `toBeDisabled()`。建议在 `ProjectsPage.test.tsx` 的 delete 组里补同形一例
  （断言「删除项目 shop」在请求挂起期间 disabled、切到另一行后另一行的删除按钮 enabled、落定后复位）。

### 2.4 should-fix：新建态下点击行 → 退出新建态，可测但未测
- `ProjectsPage.tsx:129-132` `selectRow` 里的 `setCreating(false)` 是「新建态点行直接切到该行」的唯一保护；PRD R7.1 没列这条，
  但我已用探针用例（在 `/tmp` 副本上，已删除）验证它在 jsdom 下**可观察**：点击行后 `heading '新建项目'` 消失、`heading 'zzz'` 出现；M13 下该用例变红。
- 建议：`ProjectsPage.test.tsx`「create: cancel returns to the previously selected row」之后加一例「create: clicking a row while creating leaves the create form and selects that row」。

### 2.5 拖放路径（M9）— 既有缺口，建议顺带补
- `grep -rn "fireEvent.drop" desktop/src --include="*.test.tsx"` 为空：`onDrop` → `filesTouched` 这条分支（含「全是重复也算动过」的注释承诺）从未被测过。
- `bridge.pathForDroppedFile` 桩已在两个测试文件里就位，补一例成本很低（`fireEvent.drop(dropzone, { dataTransfer: { files: [File] } })` → 断言列表出现 + 「已保存…」提示消失 + 保存时 `context_files` 在 wire 上）。

### 2.6 R7.1 逐项覆盖 — ok（除上述两处补充）
两侧空态 ✓(:148) / 行内容 ✓(:157, :166) / title ✓(:172) / 选中态与回落 ✓(:195, :322) / 新建→创建→自动选中 ✓(:241) / 取消回到原行 ✓(:231) /
编辑 diff + toast + 4xx ✓(:251, :284) / 放弃更改 ✓(:298) / 卸载后到达的保存被丢弃 ✓(:262) / 卸载后 4xx 仍 toast ✓(:284) /
删除确认 ✓(:306) / 取消 ✓(:316) / 409 ✓(:324) / 帧到达后回落 ✓(:332) / 折叠条含新建 ✓(:348) / 无 table 无 dialog ✓(:364)。

### 2.7 原 9 个 wire 契约用例迁移 — ok，9/9
| 旧 `ProjectDialog.test.tsx` | 新 `ProjectForm.test.tsx` |
|---|---|
| :107 untouched keeps 保存 disabled + 提示 | :113（并加断言「放弃更改」disabled、未 PATCH）|
| :113 renaming sends only name（data-loss）| :121 |
| :126 relative root_path inline error | :131 |
| :136 root_path row shrink / nowrap | :139 |
| :147 touching the picker replaces the list | :147 |
| :165 add-then-remove-all → `[]` | :165 |
| :181 clearing default agent → `""` | :181 |
| :197 create requires name + abs path, sends full form | :293（并加 `onSaved` 断言）|
| :219 create duplicate root_path error | :323 |
断言语义逐条等价或更强。✓

### 2.8 `realtime.test.ts` 新增 3 例 — ok
M19/M20/M21/M22/M25 各自命中对应用例；无伪用例。

---

## 3. spec 同步（评审已写入的 spec）

> 陈旧陈述清单已无意义（工作区 spec 已更新）。以下是对**已写入内容**的核对。

- **ok** `component-guidelines.md:63`「every data view is master-detail now; there is no single-column … page left」— 与代码一致。
- **ok** `component-guidelines.md:270-310` §Projects master-detail：keyed remount、`useAlive` 位置、edit 也 upsert 的理由、context-file 契约与保存后重基线化、无逐文件移除（D1）、无 `StatusDot`（D2）、无页面本地排序（D5）——全部与 `ProjectsPage.tsx` / `ProjectForm.tsx` 核对无误。
- **ok** `component-guidelines.md:545-551`：`ProjectDialog` / `ProjectList` 两条已改写；`defaultAgentLabel` 三态描述与 `project-list.ts:15-19` 一致。
- **ok** `component-guidelines.md:13`：`ProjectDialog.tsx` root_path row 的 pattern 引用已改为 `ProjectForm.tsx`。
- **ok** `state-management.md:29`（`ui:project_deleted` 行）、`:33`（`setCurrentWorkspace` 清 `selectedProjectId`）、`:177-191`（Project selection + 「新增 selection 的四个落点」清单 + 与 settings 模块选择的对比）。
- **ok** `hook-guidelines.md:7`：`useSelectedProjectId` 已登记。
- **ok** `frontend/index.md:15` checklist 新条目；`:25` 用例数改为「61 files / 817 tests」——与我本地跑的 `projects/` 4 文件 114 例 + 任务描述的 817 总数一致。
- **nit** `component-guidelines.md:310` 与 `:268` 都写「Known limit (PRD out of scope): switching rows with unsaved edits discards them without a prompt.」——重复无害。
- **nit（待确认）** `state-management.md:177` 说 Project selection「mirror the agent selection exactly」，但同一段后面又说 `setCurrentWorkspace` 的 bump 列表本次才补上 `agentSelection`——
  读者可能误以为 agent 那边一直是对的。可加半句「(the `agentSelection` key was added to that bump list in 12-10 as well)」。
- **nit** 新 `Textarea rows={10}`（见 1.7）未在 spec §Projects master-detail 的「Validation / copy / field ids are unchanged from the dialog」里提及；若保留 10，补一句。

---

## 4. 范围纪律

### 4.1 超出 PRD 的改动
- **should-fix（提交计划层面）** `desktop/electron.vite.config.ts:46-49`：新增 `server: { port: 5173, strictPort: true }`——与本任务无关，不在 PRD / 改动清单里。
  不是代码缺陷，但会混进本任务的提交批次；建议拆成单独提交或从本批次移出。
- **nit** `realtime.ts:511`：`setCurrentWorkspace` bump 列表顺带补了 `'agentSelection'`（见 1.5）。合理，但属于 agent 侧的顺带修正；请在提交说明里点一句。
- **nit** `ProjectForm.tsx:288` `rows={10}`（见 1.7）。
- 「指令」Badge 残留：**已确认无残留**——`ProjectForm.tsx` 里 `Badge` 未被 import（`:24`），表单头部只有 `h2` + 按钮组（`:191-225`）。✓

### 4.2 PRD R1–R7 逐条对照
- R1.1 ✓（`ProjectsPage.tsx:109` key、`:170` SidebarPanel、`:179` 右列 class 逐字匹配）R1.2 ✓（`:180`）R1.3 ✓（`:160-164` 同一 `newProjectAction` 传两处）
  R1.4 ✓（无 `Table*` / `AppDialog` import；说明文字与 Disclosure 已随 `ProjectList.tsx` 删除）R1.5 ✓（`App.tsx:47`）
- R2.1 ✓（`:48-62`）R2.2 ✓（无 `StatusDot` import）R2.3 ✓（`project-list.ts:22-32`）R2.4 ✓（无本地 sort）R2.5 ✓（`:42-46`）
  R2.6 ✓（`project-list.ts:15-19` + `ProjectsPage.tsx:104`）
- R3.1 ✓（除 1.7 nit）R3.2 ✓（`:191-225`，`h-12` / `h2` / 放弃 / 保存 / 分隔 / 删除；`:228` 独立滚动 + `max-w-3xl`）R3.3 ✓（`:124-126` + `:172`）
  R3.4 ✓（1.2 / 1.6）R3.5 ✓ R3.6 ✓（`:118-123` + `:212`）R3.7 ✓（`:85` + `:196-206`）R3.8 ✓（`:269`）
- R4.1 ✓ R4.2 ✓ R4.3 ✓（`:109-112`）R4.4 ✓（`:102`）
- R5.1 ✓（1.3）
- R6.1 ✓（代码）/ 测试见 2.3 R6.2 ✓（无本地 `removeProject` 调用；`:135-153`）
- R7.1 ✓（+2.3 / 2.4 建议）R7.2 ✓（2.7）R7.3 ✓ R7.4 ✓（本地复跑：tsc 0 错误；114/114）R7.5 ✓（第 3 类）

---

## 5. 跨层影响

- **ok** `App.tsx:47` 导入改为 `./features/projects/ProjectsPage`；`:466-467` `view === 'projects'` 分支不变；`MainCanvas` 是 `flex` 行容器（`MainCanvas.tsx:11`），`SidebarPanel | content column` 布局成立。
- **should-fix** `App.test.tsx`：12-09 为 Agents 页加了 rail → 页面的 wiring 断言（`App.test.tsx:201-222`：点「Agents」tab →
  `list 'agent 列表'` 出现、`getByLabelText(/^名称/)` 为 reviewer、无 `row`、「新建 agent」存在），**12-10 对 Projects 页没有对应用例**
  （`:254` 仍只断言 tab 顺序含「项目」）。`state-management.md` Rules of thumb 要求「When you add a store-driven cross-component interaction,
  extend that file rather than only testing the leaf component」。建议补一例「switches to the Projects page: list + embedded form, no table」，
  需要 `snapshot()` helper（`App.test.tsx:172-186`）加 `projects?: Project[]` 透传。
  注意 `App.test.tsx:209` 的 `getByLabelText(/^名称/)` 在 Issues 默认页不会撞到项目表单（只有切到 projects 才渲染）。
- **ok** 残留引用（`grep -rn "ProjectDialog\|ProjectList\b"` 全仓库）：代码侧仅 `ProjectsPage.tsx:68,168` 的**内部** `function ProjectList`（与被删文件同名但未导出，与 `AgentList` 先例一致）
  以及 `ProjectForm.test.tsx:2` / `project-form.ts:1` 的历史注释；`NewConversationDialog.test.tsx:13` 的注释引用了旧测试名——nit，可改为「ProjectForm tests」。
  `.nonllis/tasks/12-07-android-client/prd.md:23` 是历史任务文档，不改。spec 已全部更新（第 3 类）。
- **nit（待确认）** `ProjectsPage.tsx:68` 内部组件名 `ProjectList` 与已删除的页面文件同名——阅读 diff 时容易混淆；可改名 `ProjectSidebarList` 或 `ProjectRows`，非必须。

---

## 总体结论

**无阻断问题。** 实现与 PRD R1–R7 / D1–D5 逐条对得上，与 AgentsPage / AgentForm 先例同构；store 改动最小且正确；26 条变异里所有「应当变红」的断言都变红，
没有伪用例；spec 已同步且与代码核对无误。

进入 spec 同步与提交阶段之前建议先修三处 should-fix：
1. **`App.test.tsx` 补 Projects 页的 rail → 页面 wiring 用例**（跨层一致性，spec 明文要求）；
2. **`ProjectsPage.test.tsx` 补两例**：「删除请求挂起期间按钮 disabled、切行后另一行 enabled」（M17）与「新建态点击行退出新建态」（M13）；
3. **把 `desktop/electron.vite.config.ts` 的 `strictPort` 改动从本任务提交批次里拆出去**（范围外夹带）。

nit：`rows={10}` 要么改回 5、要么在 PRD / spec 记一句；`NewConversationDialog.test.tsx:13` 注释里的旧测试名。
