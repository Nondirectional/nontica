# 步骤 5（桌面端）实现报告 — agent 绑定到项目

实现者：worker 子代理（frontend）· 日期 2026-12-08 · 分支 main（未提交）

## 1. 改动文件清单

| 文件 | 改动摘要 |
|---|---|
| `desktop/src/shared/protocol.ts` | `Agent` 接口新增 `project_id?: string \| null`（注释：所属项目；工作区 agent 永不绑定；服务端 omitempty 省略键）。 |
| `desktop/src/renderer/src/api/client.ts` | `CreateAgentInput` 新增 `project_id?: string`（''/缺省 = 不绑定）；`UpdateAgentInput` 新增 `project_id?: string`（注释：'' = 解绑，键不出现 = 不改）。`createAgent` 本就 `JSON.stringify(input)` 直传、`updateAgent` 直传 diff，无方法体改动。 |
| `desktop/src/renderer/src/features/agents/AgentDialog.tsx` | 新增导出哨兵 `NO_PROJECT = '__none__'`（kit Select 在 Radix 路径吞掉 ''，与 `agent-select.ts` 的 `NO_AGENT` 同模式）；`FormState` 加 `projectId`（'' = 不绑定）；`emptyForm`/`formFromAgent` 补该字段（`agent.project_id ?? ''`）；`diffAgentForm` 差异时写 `patch.project_id`（'' = 解绑）；组件内 `useCurrentProjects()` 取项目列表；「名称」之后新增「所属项目」`FormField` + 非 searchable kit `Select`（「不绑定（整个工作区可用）」+ 各项目名）；`agent?.system_key` 时 `disabled` + hint「工作区 agent 不绑定项目」；create 分支带 `project_id: form.projectId`。 |
| `desktop/src/renderer/src/features/agents/AgentsPage.tsx` | `useCurrentProjects()` + `useMemo` 建 `projectById: Map<string, Project>`；「名称」列后新增「项目」列，单元格 `agent.project_id ? (projectById.get(...)?.name ?? '—') : '—'`；未绑定不加徽章（「工作区」徽章专指 Nino）。 |
| `desktop/src/renderer/src/features/conversations/NewConversationDialog.tsx` | 新增 `manualProjectId` 状态（'' = 未手选）；项目 Select 的 `onValueChange` 同时写 `projectId` 与 `manualProjectId`；新增 `handleAgentChange`：选绑定 agent → `setProjectId(agent.project_id)`，选未绑定/Nino → 恢复 `manualProjectId ?? projects[0]?.id ?? WORKSPACE_LEVEL`（现有「`projectId === ''` 时设缺省」effect 未动、不冲突）；`agentLabel()` 给绑定 agent 的选项加 ` · 项目名`（查不到项目名退化用 id）；项目 hint 在「agent 带出且字段值等于它」时显示「已由 agent「X」带出；对话将在该项目下进行」，其余分支保持原文案；提交体恒发 `project_id`（WORKSPACE_LEVEL → null）+ `agent_id`（原有逻辑，确认未改）。 |
| `desktop/src/renderer/src/features/agents/AgentDialog.test.tsx` | 新增 project binding describe：create 选项目 → `createAgent` 收到 `project_id: '<id>'`；编辑已绑定 agent 改「不绑定」→ `updateAgent` 收到 `{ project_id: '' }`；只改名称 → patch 不含 `project_id` 键；Nino 编辑时 Select disabled + hint；普通 agent 默认「不绑定」；`diffAgentForm` 纯函数用例补改绑/解绑两分支；既有 create 全字段用例补 `project_id: ''`。 |
| `desktop/src/renderer/src/features/agents/AgentsPage.test.tsx` | 新增用例：绑定 agent 行显示项目名；未绑定普通 agent 与 Nino 行显示 `—`；store 查不到已删项目时退化 `—`。fixture 的 `rt` 由 const 改为工厂函数（避免快照测试互相污染）。 |
| `desktop/src/renderer/src/features/conversations/NewConversationDialog.test.tsx` | 新增 4 个用例（agent stub 工厂加 `over: Partial<Agent>`、新增 agentSelect 访问器）：(a) 选绑定 agent → 项目 Select 值变为该项目 + hint「已由 agent…」+ 提交体 `project_id` 等于带出值；(b) 再切回 Nino → 项目回到缺省首个项目；(c) 手选过项目再切回 → 恢复手选值（AC12）；(d) 工作区对话下选绑定 agent → 项目变为该 agent 的项目，提交体随之。 |
| `desktop/src/renderer/src/api/client.test.ts` | 新增 2 个用例：`createAgent` 把 `project_id` 原样透传进 POST body；`updateAgent` 透传 `{project_id: ''}`（解绑）且不带该键时不出现 `project_id`。 |

## 2. 验证输出（实际运行结果）

`pnpm -C desktop exec tsc --noEmit`：

```
TypeScript: No errors found
tsc-exit=0
```

`pnpm -C desktop exec vitest run`（= `pnpm test`）全量：

```
 Test Files  52 passed | 1 skipped (53)
      Tests  704 passed | 7 skipped (711)
   Duration  8.63s
```

（1 skipped = `supervisor.integration.test.ts`，需 `NONTICA_ACCEPT=1` 门控，属预期。）

本次改动直接涉及的 4 个测试文件合计：

```
 Test Files  4 passed (4)
      Tests  90 passed (90)
```

回归确认：`realtime.test.ts`（67 passed）、`realtime/ws.test.ts`（31 passed）均绿，未受影响。

## 3. 与 design.md §4 的偏差及原因

1. **§4.4 hint 文案**：design 写「已由 agent「X」带出；要与 agent 所属项目一致」，实现为「已由 agent「X」带出；对话将在该项目下进行」。原因：任务派发指令明确给定后者措辞，且它描述了用户关心的结果（对话落点）而非实现约束（400 规则）。
2. **§4.4 的「绑定 agent 时项目字段仍可编辑」**：保留（kit Select 未 disabled），用户改选其他项目时服务端按 R3.3 返回 400 `agent belongs to another project`，由现有 `toast.error(err.message)` 原样显示——与 design 一致，无代码偏差，此处仅记录确认过该行为。
3. **NewConversationDialog 测试里 agent 选项文案 `名称 · 项目名` 的 DOM 断言**：该文件的 kit Select 被 stub（`@testing-library` 不渲染 children），文案无法在 stub 模式断言；已用真实 kit Select 的临时 repro 测试验证「不指定 / coder · blog / Nino」三个选项按预期渲染后删除该临时文件。文案逻辑（`agentLabel`）本身在组件里实现，值链路 + hint 由本文件用例覆盖。
4. **AgentsPage.test 的 `rt` fixture**：由模块级 const 改为工厂函数。原因：新增的项目列测试与其余快照测试共用 store，工厂避免跨用例共享引用被误改；不影响断言语义。

无其他偏差：§4.1 / §4.2 / §4.3 / §4.4 状态与提交体语义逐条落实（含 `manualProjectId`、切回 Nino 恢复原选择、恒发 `project_id`）。

## 4. 需要后端 / 其他实现者注意的点

- **服务端 omitempty 契约**：`agentResponse.ProjectID` 用 `*string + omitempty`；前端按 `project_id?: string | null` 同时兼容「键省略」与「null」。Go 侧若改成显式 null 也能工作，但请保持两者之一，不要改成 `""`。
- **PATCH 三态**：前端在 `projectId` 变化时恒发送 `project_id`（含 `''` = 解绑）。后端 `updateAgentRequest.ProjectID *string` 必须把「键缺失（nil）」与「`""`（解绑）」区分开；`null` 与 `""` 同义（design §3.2）。
- **POST conversations**：前端**恒显式发送** `project_id`（工作区对话发 `null`），所以后端的「自动带出」路径（R3.2）在桌面端不会触发；但 400 `agent belongs to another project` 路径（R3.3）必须实现——前端允许用户改选不一致的项目并依赖该 400 的报错文案做 toast。错误信息请保持原文，前端 `toast.error(err.message)` 直接展示给用户。
- **工作区 agent 400**：`the workspace agent cannot be bound to a project` —— 前端已在 UI 层禁用该字段，正常操作流不会触发；CLI / `nontica_api` 工具仍可能触发，文案保持稳定。
- **删项目重播（design §3.5）**：前端 `realtime.ts` 未做任何改动，完全依赖服务端在 `ui:project_deleted` 之前重播受影响 agent 的 `ui:agent` 帧（ProjectID 置空）。若该顺序颠倒，Agents 页会短暂显示已删项目名（查不到时显示 `—`，可接受的退化，已由测试钉住）。
- **kit Select 哨兵**：AgentDialog 新增了本文件的 `NO_PROJECT = '__none__'`（任务指令允许的选择）。`features/tasks/context-attachments.ts` 已有同名常量 `__no_project__`（语义不同：那是「未选择」态），两者互不影响；如后续要统一，建议收敛到 `agent-select.ts` 同级的一个共享模块。
- **electron.vite.config.ts / Go 侧改动不是本次产生的**：工作区里 `M desktop/electron.vite.config.ts` 与 `internal/**` 的改动来自并行的后端实现者（步骤 1–4），前端步骤未触碰。
