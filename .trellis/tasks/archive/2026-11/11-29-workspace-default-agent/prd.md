# 工作区默认 Agent（system_key 身份 + 幂等 bootstrap + UI 标识）

## Goal

参考 multica 的 Mika：给 agent 表加 `system_key` 身份列，工作区默认 agent（**Nino**，`system_key='nino'`）由服务端常量定义、幂等 bootstrap、不可删除；`resolveAgent` 改按 `system_key` 解析；桌面端 Agents 页 / 新建任务 / issue 默认选中并标识工作区 agent。

## Background

- 现状是"隐式默认 agent"，完全靠 `name == "default"` 硬编码：
  - `internal/handler/task.go:18` `const defaultAgentName = "default"`；`resolveAgent`（task.go:114-153）按名字查找，找不到就 `CreateAgent{Name: "default", Provider: "pi", MaxConcurrentTasks: 1}`。
  - `internal/handler/agent_delete.go:37` `if agent.Name == "default"` → 409。
  - 前端 `AgentsPage.tsx:117/148` 按名字显示「默认」徽章 / 隐藏删除按钮；`AgentDialog.tsx` 允许改名。
  - CLI `cmd/nontica/agent.go:364` 帮助文案提到 "default" agent is protected。
- 问题：改名保护即失效；没有工作区 agent 的人设 / 指令；用户看不到"这个工作区属于谁"。
- multica 做法：Mika 由 `system_key === "mika"` 识别，名字 / 人设 / 指令是服务端常量，`POST /api/agents/mika` 幂等创建，前端 bootstrap。

## Decisions（规划中确认）

- D1 `system_key` 的值用角色名 `'nino'`（学 multica 的 `'mika'`），不用 `'workspace'`。**已确认（m00080）**。
- D2 显示名 `Nino`；默认指令如下（已确认，m00101「可以直接用这版吧」）：

  ```text
  你是 Nino，这个工作区的默认智能体。用户没有指定 agent 的任务都会交给你。
  - 用简体中文回复。
  - 优先遵守任务目录里的 AGENTS.md / 项目约定。
  - 遇到需求不明确时先提问，不要猜。
  ```

  理由：nontica 没有"协调其他 agent"的调度能力，不能照搬 Mika 的「帮你安排任务和协调智能体」人设；这版只承诺它真能做的事，用户随时可在 Agent 编辑器改（R6 允许改 instruction）。
- D3 是否做 onboarding 开场对话：**MVP 不做，已确认（m00106「同意先不做」）**。
- D4 是否为 Nino 做专门的 chat 入口：**MVP 不做，已确认（m00106）**。将来若做 chat / onboarding 另开任务。

## Requirements

### 后端

- R1 迁移 007：`agent.system_key TEXT NULL` + 部分唯一索引 `agent_system_key_key ON agent (system_key) WHERE system_key IS NOT NULL`；回填 `UPDATE agent SET system_key='nino' WHERE name='default' AND system_key IS NULL`（若存在多条同名只更新最早一条，其余不动）。
- R2 服务端常量 `NinoSystemKey = "nino"`、`NinoName = "Nino"`、`NinoInstruction`（值见 D2）。`POST/PATCH /api/agents` 请求体不含 `system_key` 字段，客户端无法自设或篡改。
- R3 `POST /api/agents/nino`：幂等——已存在返回 200 + 现有行，不存在则用常量创建并返回 201；两条路径都在写入后广播 `ui:agent`（仅新建时广播）。
- R4 `GET /api/agents` / `ui:agent` / `ui:snapshot` 的 agent 对象带 `system_key`（空则省略，`omitempty`）。
- R5 `DELETE /api/agents/{id}` 对 `system_key != ''` 返回 409「工作区 agent 不可删除」。
- R6 `PATCH /api/agents/{id}` 对 Nino 拒绝改 `name`（请求 `name` 与当前名不同 → 400）；允许改 instruction / model / thinking / runtime / max_concurrent / skills / mcp / mcp_inherit_pi。
- R7 `resolveAgent`（无 agent_id 时）按 `system_key='nino'` 查找，找不到时用 Nino 常量创建（带名字 / 指令），不再按名字查找；`defaultAgentName` / `GetAgentByName` 的默认解析路径删除。
- R8 `GET /api/agents` 排序：Nino 永远排第一（`ORDER BY (system_key IS NULL), created_at DESC`）。
- R9 CLI：`nontica agent list` 受 R8 影响自然把 Nino 排第一；`agent delete` 对 Nino 返回的 409 文案可读；`agent.go:364` 帮助文案改为按 system_key 描述。

### 前端（desktop）

- R10 `shared/protocol.ts` 的 `Agent` 增加 `system_key?: string`（镜像后端 DTO）。
- R11 Agents 页列表：Nino 固定第一行 +「工作区」badge；点击行打开编辑器，编辑器里 name 字段只读（其余可改）。
- R12 新建任务 / 新建 issue / issue run 的 Agent 下拉默认选中 Nino（不再默认「不指定」）；仍保留「不指定」选项，语义 = 交给 Nino（服务端 resolveAgent 会落到 Nino）。

## Non-goals（MVP）

- 不做 onboarding 开场对话、不做专门 chat 入口（D3 / D4 已确认）。
- 不改任务 / issue 的数据模型；不新增表。

## Acceptance Criteria

- [x] AC1 全新数据库、agent 表为空：`POST /api/tasks`（不带 agent_id）→ 任务落到 Nino 上，agent 的 `system_key='nino'`，name / instruction 等于服务端常量。
- [x] AC2 已有旧 `default` agent 的库跑完迁移 007：该 agent `system_key='nino'`，`name` 仍为 `default`（身份跟着 key 走，不强制改名）。
- [x] AC3 `POST /api/agents/nino` 连调两次：第一次 201、第二次 200，返回同一个 id；库里只有一条 `system_key='nino'`。
- [x] AC4 `DELETE /api/agents/{nino_id}` → 409；`PATCH /api/agents/{nino_id}` `{name:"x"}` → 400；`PATCH {instruction:"..."}` → 200。
- [x] AC5 `GET /api/agents` 第一条永远是 Nino（含存在更晚创建的普通 agent 的情况）。
- [x] AC6 桌面端 Agents 页：Nino 在第一行并带「工作区」badge；编辑器 name 输入框为 disabled。
- [x] AC7 桌面端新建任务 / 新建 issue 对话框打开时 Agent 下拉默认选中 Nino；issue 详情 composer 默认「继承 issue（Nino）」。
- [x] AC8 `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`、`go test ./...`、`golangci-lint run ./...` 全绿。

## 约束

- Agent instruction 契约不变：仅通过 `--append-system-prompt <file>` 注入，顺序 task brief → agent instruction；配置只影响新 claim 的任务（见 `.trellis/spec/backend/quality-guidelines.md` §Agent instruction & task brief delivery）。
- 无外键、无 CHECK 约定的例外：`system_key` 的部分唯一索引是索引不是 FK，符合 `001_init.up.sql` 的约定。
- UI 文案简体中文。

## Open Questions

- 客户端 bootstrap 时机：桌面端连上 WS 拿到快照后，若快照里没有 `system_key='nino'` 的 agent 则调用 `POST /api/agents/nino`（学 multica）；服务端 `resolveAgent` 仍保留懒创建兜底（CLI 单独使用时也能工作）。→ 设计细节放到 design.md。
