# 桌面端 agent 配置页：新建 / 编辑 name、instruction、model、thinking_level、runtime、并发

## Goal

v1.5 子任务 B：桌面端新增「Agents」视图，列出全部 agent（name、model、thinking、绑定 runtime、并发上限、是否默认），支持新建与编辑（name、instruction、model、thinking_level、runtime 绑定 / 解绑、max_concurrent_tasks）。变更后无需刷新：`ui:agent` 已经由 server 广播，store 已有 `upsertAgent`。

## Background

- server 接口已齐全：`POST /api/agents`（`createAgentRequest{Name,Model,ThinkingLevel,RuntimeID,MaxConcurrentTasks,Instruction}`，`internal/handler/agent.go:14`）、`PATCH /api/agents/{id}`（`updateAgentRequest` 全指针，nil = 不改，空串 = 清空 / 解绑 runtime，`:78`）、`GET /api/agents`。**没有 DELETE**（PRD 不引入）。
- 桌面端已有 `Agent` / `Runtime` 类型（`desktop/src/shared/protocol.ts`）、`realtimeStore.agents` + `upsertAgent`、`useAgents()` / `useRuntimes()`（`store/hooks.ts:23-27`），但 `HumanApi` 只有 `listAgents()`，没有任何 agent UI。
- `App.tsx` 目前只有 header + `SplitPane(TaskList, TaskDetail)` + `NewTaskDialog` + `ConnectionSettings` + `LogDrawer`。
- 11-27-pi-capabilities 已把 instruction / skills / mcp 定义为 agent 字段；桌面端是 v1.5 唯一缺的入口（CLI `nontica agent create/update` 已有）。

## Requirements

- R1 **导航**：header 右侧在「连接设置」左侧加一个分段切换「任务 | Agents」（`IconButton` 风格的 Button group，或 `@non/ui` 现有的 tabs 组件——若无则用两个 `variant="ghost"` Button + `aria-pressed`）。当前视图存 `realtimeStore.view`（`'tasks' | 'agents'`，默认 tasks），切换不卸载 WS。
- R2 **AgentsPage**：表格（`@/ui` Table）列：名称（默认 agent 加 `Badge`「默认」）、模型、thinking、runtime（device_name + status `StatusDot`；未绑定 → 「任意在线 runtime」灰字）、并发、更新时间（relative-time）。空列表 → `EmptyState`「还没有 agent」。右上「新建 agent」按钮。
- R3 **AgentDialog（新建 / 编辑二合一）**：字段 name（必填）、instruction（`Textarea`，monospace，hint「每次任务都以 `--append-system-prompt` 注入」）、model（Input，空 = 继承 runtime 默认）、thinking_level（`Select`：继承 / off / minimal / low / medium / high / xhigh）、runtime（`Select`：任意在线 runtime + 按 `device_name` 列出的在线 runtime；离线 runtime 也列出但标「离线」）、max_concurrent_tasks（Input type=number，min 1，默认 1）。
  - 新建：`POST` 后 toast「agent 已创建」并关闭；
  - 编辑：只发送改动字段的 PATCH（空串 = 清空 model / thinking / instruction、解绑 runtime），toast「agent 已保存」；
  - 服务端 4xx 文案直接 toast（ApiError.message）。
- R4 **校验**：name 去空格后非空；max_concurrent 为 ≥ 1 的整数；提交按钮在 name 为空时 disabled。
- R5 **乐观更新策略**：不做本地乐观写，依赖 `ui:agent` 广播（`NotifyAgentUpserted` 在 Create/Update 时已调用）；但 dialog 关闭前 `await` 响应，失败则保留表单。
- R6 **测试**：`AgentsPage.test.tsx`（列表渲染、默认 badge、未绑定 runtime 文案、空态）；`AgentDialog.test.tsx`（新建 payload、编辑只发改动字段、清空 model 发送空串、解绑 runtime 发送空串、name 空不提交、4xx toast）。
- R7 README 截图说明 / 功能列表加「Agents 配置页」；spec `component-guidelines.md` 补「表单对话框：新建 / 编辑二合一 + 只发 diff 的 PATCH」约定。

## Decisions

| # | 决策 |
|---|---|
| D1 | **视图切换而非路由**：桌面端没有 router，`view` 放 store（与 `logOpen` 同级），App 按 view 渲染 `SplitPane` 或 `AgentsPage`。 |
| D2 | **不引入 DELETE**：server 没有，agent 被 task 引用（FK），删除语义未定义；留 v2。 |
| D3 | **PATCH 只发 diff**：`updateAgentRequest` 全指针语义下，发送未改字段会把「继承」误写成具体值（如 thinking 空 → 清空）；dialog 维护 `initial` 快照并 `diff`。 |
| D4 | thinking 选项固定列表 off/minimal/low/medium/high/xhigh（与 pi `--thinking` 一致），首项「继承 runtime 默认」= 空串。 |
| D5 | runtime 下拉同时列在线 / 离线 runtime，离线标灰，避免已绑定的离线 runtime 在编辑时「消失」。 |

## Acceptance Criteria

- [x] AC1 header 出现「任务 | Agents」切换，切换到 Agents 显示表格，切回任务保持选中任务不变。
- [x] AC2 表格列与 R2 一致，默认 agent 有「默认」Badge，未绑定 runtime 显示「任意在线 runtime」。
- [x] AC3 新建 agent：填 name + instruction + max_concurrent=2 → `createAgent` 收到 `{name, instruction, max_concurrent_tasks: 2, ...}`，无 model/thinking/runtime 时不带该键或为空串。
- [x] AC4 编辑 agent：只改 model → PATCH body 仅 `{model}`；把 model 清空 → `{model: ''}`；解绑 runtime → `{runtime_id: ''}`。
- [x] AC5 name 空 / max_concurrent < 1 时提交 disabled。
- [x] AC6 服务端 400 → toast error 含服务端文案，dialog 不关闭。
- [x] AC7 `tsc` + `vitest` 通过；README / spec 更新。

## Out of Scope

- 删除 agent、agent 级 skills / mcp 编辑（CLI 已有，v2 再上桌面端）。
- 任务创建对话框里选 agent（NewTaskDialog 现状不变）。
