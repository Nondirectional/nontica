# 删除 agent：DELETE /api/agents/{id} + CLI `agent delete` + 桌面端删除入口

## Goal

给 agent 一个明确的删除语义：**只允许删除"空闲"的 agent**（没有任何非终态任务），默认 agent（`name = 'default'`）不可删；删除后桌面端经 `ui:agent_deleted` 即时移除该行。CLI 提供 `nontica agent delete <id>`，桌面 Agents 页每行加删除按钮（二次确认）。

## Background

- server 目前没有 DELETE：`cmd/server/main.go:133-136` 只挂了 `POST /api/agents`、`PATCH /api/agents/{id}`、`GET /api/agents`。
- `task.agent_id UUID NOT NULL` **没有外键**（`pkg/db/migrations/001_init.up.sql:40`），历史任务保留 `agent_id`；`buildClaimedTasks`（`internal/handler/daemon.go:301`）在 claim 时 `GetAgent` 取 model / instruction，`ClaimNextTask` 的 EXISTS 子查询（`pkg/db/queries/task.sql:20`）要求 agent 行存在才可被领取——**若 agent 有 queued 任务时被删，这些任务将永远不会被领取**（既不失败也不执行），这是必须用 409 挡住的根因。
- `resolveAgent`（`internal/handler/task.go:136`）在 agent_id 为空时按 `name = 'default'` 查找、不存在则自动创建——删掉 default 后下一个不带 agent_id 的请求会静默重建，行为倒退；因此 default 直接拒绝。
- `Notifier` 接口（`internal/handler/notifier.go:23`）只有 upsert 类方法；UI 事件词表 `internal/protocol/messages.go:27-34`；桌面 `ws.ts:181` 的 `handleFrame` switch 按事件分发；`realtimeStore` 没有 delete 方法。
- `NotifyRetryQueued`（`notifier.go:64`）与 `daemon.go:555` 已对 `GetAgent` 返回 `ErrNoRows` 做了容错（agent 被删后重试入队仍可广播），无需改动。

## Requirements

- R1 **SQL**：`DeleteAgent :exec`（`DELETE FROM agent WHERE id = $1`）；`CountActiveTasksByAgent :one`（`status IN ('queued','dispatched','running')`）。不加外键、不级联删任务（历史任务继续回显 agent_id，详情页已不显示 agent 名）。
- R2 **server** `DELETE /api/agents/{id}` → `204`：
  - id 非 UUID → 400 `id must be a UUID`；
  - 不存在 → 404 `agent not found`；
  - `name = 'default'` → 409 `the default agent cannot be deleted`；
  - 有非终态任务 → 409 `agent has N active task(s); cancel or wait for them first`（N 为实际数量）；
  - 成功后 `Notifier.NotifyAgentDeleted(id)` 广播 `ui:agent_deleted`，payload `{id}`。
- R3 **协议**：`protocol.EventUIAgentDeleted = "ui:agent_deleted"`，`AgentDeletedPayload{ID string json:"id"}`；`Notifier` 接口加 `NotifyAgentDeleted(id string)`，`noopNotifier` 与 `HubNotifier` 实现。
- R4 **CLI**：`nontica agent delete <id>`，成功打印 `agent <id> deleted`；409 / 404 文案原样透出（client 已做）。`--force` **不做**（有活跃任务时不允许绕过，否则任务卡死）。
- R5 **桌面端**：
  - `shared/protocol.ts`：`EventUIAgentDeleted`、`UIAgentDeletedPayload{id}`、`UIServerFrame` 加分支；
  - `realtimeStore.removeAgent(id)` + `bump('agents')`；`ws.ts` handleFrame 加 case；
  - `HumanApi.deleteAgent(id)`；
  - `AgentsPage` 每行末尾加 `IconButton`（垃圾桶 icon；`@non/ui` 图标库里取 `IconTrash`，没有就用 `IconX`）→ `useConfirm`（`title: '删除 agent？'`, `description: '删除后历史任务仍保留；该 agent 不能再领取新任务。'`, `danger: true`）→ `deleteAgent` → toast「agent 已删除」；失败 toast 服务端文案；
  - default 行不显示删除按钮（服务端也会 409，UI 直接隐藏避免误点）；
  - 行点击打开编辑、按钮点击删除：按钮 `onClick` 需 `stopPropagation`。
- R6 **测试**：
  - Go：`TestDeleteAgent`（200 路径 204 + DB 无行；404；default 409；有 queued 任务 409 含 "1 active task"；cancelled / completed / failed 任务不阻塞；广播 `ui:agent_deleted` 经 `uiws` hub 测试 helper 断言）；
  - 桌面：`realtime.test.ts` 加 `removeAgent`；`AgentsPage.test.tsx` 加「有删除按钮 → confirm → deleteAgent 调用」「default 行无按钮」「409 → toast」。
- R7 **文档**：README API 表加 `DELETE /api/agents/{id}`、CLI 用法加 `agent delete`；spec `database-guidelines.md` 补「agent 与 task 无外键：删除前必须检查活跃任务」。

## Decisions

| # | 决策 |
|---|---|
| D1 | **409 而非级联取消**：删 agent 时顺手 cancel 它的 queued 任务看似方便，但 dispatched/running 的任务要等 daemon ack，语义复杂且不可逆；让用户先显式 cancel（CLI / 桌面已有）更安全。 |
| D2 | **default 不可删**：`resolveAgent` 的自动创建逻辑意味着删了也会被重建，UI 上会出现"删了又回来"的怪象；明确拒绝更诚实。 |
| D3 | **不软删除**：agent 没有 `deleted_at`，加列 + 所有查询过滤 `deleted_at IS NULL` 的成本高于收益；历史任务只存 id，详情页已不 join agent。 |
| D4 | **`ui:agent_deleted` 独立事件**而非在 `ui:agent` 里塞 `deleted: true`：upsert 语义是"替换该 id"，删除是"移除该 id"，混用会让 `upsertAgent` 需要特判。 |

## Acceptance Criteria

- [x] AC1 `DELETE /api/agents/{id}`：空闲 agent → 204 且行消失；default → 409；有 queued 任务 → 409 且文案含数量；不存在 → 404；非 UUID → 400。
- [x] AC2 删除后 UI WS 收到 `{"type":"ui:agent_deleted","payload":{"id":"…"}}`。
- [x] AC3 `nontica agent delete <id>` 输出 `agent <id> deleted`；对 default 返回 `server returned 409: the default agent cannot be deleted`。
- [x] AC4 桌面端点击删除 → confirm → 行消失（store 移除）；default 行无删除按钮；409 时 toast 含服务端文案。
- [x] AC5 `go test ./... -race`、golangci-lint 0、tsc、vitest 全过；README / spec 更新。

## Out of Scope

- 批量删除、软删除 / 回收站。
- 删除 agent 时级联取消任务。
