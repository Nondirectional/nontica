# Design — 工作区默认 Agent（Nino）

## 1. 总体

```
┌──────────── server ────────────────────────────────────────────────┐   ┌──────── desktop ───────────────────────────────┐
│ agent.system_key TEXT NULL  (部分唯一索引)                          │   │ shared/protocol.ts  Agent.system_key?: string  │
│   NinoSystemKey / NinoName / NinoInstruction  (handler 常量)         │   │ realtime/ws.ts                               │
│                                                                    │   │   EventUISnapshot → applySnapshot             │
│ POST /api/agents/nino   (幂等: 200 已存在 / 201 新建 + ui:agent)     │◄──│   快照无 system_key==='nino' → POST /api/agents/nino │
│ DELETE /api/agents/{id}  system_key!='' → 409                       │   │                                              │
│ PATCH /api/agents/{id}  Nino 改 name → 400                          │   │ AgentsPage: Nino 固定第一行 +「工作区」badge    │
│ GET  /api/agents        ORDER BY (system_key IS NULL), created_at   │   │ AgentDialog: name disabled                    │
│                                                            DESC    │   │ NewTaskDialog / NewIssueDialog: 默认选 Nino   │
│ resolveAgent: system_key='nino' → 无则用常量创建                     │   │ IssueDetail composer: 「继承 issue（Nino）」    │
└────────────────────────────────────────────────────────────────────┘   └──────────────────────────────────────────────────┘
```

两层职责：

- **server** 拥有 Nino 的身份与默认值：`system_key` 是身份，名字 / 指令是服务端常量但允许用户改；保证"任何时刻最多一条 `system_key='nino'`"，并在被用到时懒创建。
- **desktop** 只负责"让 Nino 存在并可见"：连上 WS 拿到快照后若没有 Nino 就调 bootstrap；列表置顶 + 标识；新建入口默认选中它。桌面端不做 onboarding、不做 chat 入口（D3 / D4 不做）。

## 2. 数据层

### 2.1 迁移 `007_agent_system_key`

`pkg/db/migrations/007_agent_system_key.up.sql`

```sql
-- agent.system_key: identity of a server-owned agent. NULL for user agents.
-- A partial unique index keeps at most one row per system key. It is an
-- index (like agent_pkey), so it does not break the no-FK convention.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS system_key TEXT;
-- Existing installs: the row that resolveAgent used to auto-create by name
-- becomes Nino. Only the oldest duplicate gets the key; the name is kept.
UPDATE agent SET system_key = 'nino'
WHERE id = (SELECT id FROM agent WHERE name = 'default' ORDER BY created_at ASC LIMIT 1)
  AND system_key IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS agent_system_key_key
  ON agent (system_key) WHERE system_key IS NOT NULL;
```

`pkg/db/migrations/007_agent_system_key.down.sql`

```sql
DROP INDEX IF EXISTS agent_system_key_key;
ALTER TABLE agent DROP COLUMN IF EXISTS system_key;
```

### 2.2 sqlc 查询（`pkg/db/queries/agent.sql`）

- `CreateAgent`：INSERT 列表加 `system_key`，参数 `@system_key`（`pgtype.Text`，用户 agent 传零值 = NULL）。
- 新增 `GetAgentBySystemKey :one`：`SELECT * FROM agent WHERE system_key = @system_key;`（唯一索引保证至多一行，ErrNoRows = 不存在）。
- `ListAgents`：`SELECT * FROM agent ORDER BY (system_key IS NULL), created_at DESC;`。
- `UpdateAgent` / `DeleteAgent` 不改：system_key 不可通过 PATCH 改，也不需要删除路径。

### 2.3 生成代码

`make sqlc` 后 `pkg/db/generated/models.go` 的 `Agent` 多出 `SystemKey pgtype.Text`，`agent.sql.go` 的 `CreateAgentParams` 同样多 `SystemKey pgtype.Text`。所有现有 `db.CreateAgentParams{...}` 调用点（handler / 测试 / seed）零值即 NULL，不受影响。

## 3. 后端 handler

### 3.1 常量（新文件 `internal/handler/nino.go`）

```go
// Nino is the workspace agent: every task without an explicit agent_id
// resolves to it. Identity is the system_key column (mirrors multica's
// mika), never the display name.
const (
	NinoSystemKey = "nino"
	NinoName      = "Nino"
	// NinoInstruction is the default instruction; the user may edit it later
	// (PATCH instruction is allowed on Nino).
	NinoInstruction = "你是 Nino，这个工作区的默认智能体。用户没有指定 agent 的任务都会交给你。\n" +
		"- 用简体中文回复。\n" +
		"- 优先遵守任务目录里的 AGENTS.md / 项目约定。\n" +
		"- 遇到需求不明确时先提问，不要猜。"
)
```

### 3.2 DTO（`internal/handler/handler.go`）

`agentResponse` 加 `SystemKey string \`json:"system_key,omitempty"\``；`newAgentResponse` 填 `SystemKey: a.SystemKey.String`。`ui:agent` / `ui:snapshot` 复用同一结构体，自动带上。

### 3.3 `ensureNino` + `POST /api/agents/nino`

```go
// ensureNino returns the workspace agent, creating it from the server
// constants when missing. created reports whether this call inserted the row.
func (h *Handler) ensureNino(ctx context.Context) (db.Agent, bool, error) {
	existing, err := h.DB.GetAgentBySystemKey(ctx, pgtype.Text{String: NinoSystemKey, Valid: true})
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.Agent{}, false, err
	}
	agent, err := h.DB.CreateAgent(ctx, db.CreateAgentParams{
		SystemKey:          pgtype.Text{String: NinoSystemKey, Valid: true},
		Name:               NinoName,
		Provider:           "pi",
		MaxConcurrentTasks: 1,
		Instruction:        pgtype.Text{String: NinoInstruction, Valid: true},
	})
	if err != nil {
		// Two clients bootstrapping at once: the partial unique index made
		// the loser's INSERT fail; return the winner's row.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return h.DB.GetAgentBySystemKey(ctx, pgtype.Text{String: NinoSystemKey, Valid: true})
		}
		return db.Agent{}, false, err
	}
	return agent, true, nil
}

// BootstrapNino is idempotent: 200 with the existing row, or 201 after
// creating it. ui:agent is broadcast only when a row was created.
func (h *Handler) BootstrapNino(w http.ResponseWriter, r *http.Request) {
	agent, created, err := h.ensureNino(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create workspace agent")
		return
	}
	if created {
		h.Notifier.NotifyAgentUpserted(newAgentResponse(agent))
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, newAgentResponse(agent))
}
```

路由：`cmd/server/main.go` 在 `r.Post("/api/agents", h.CreateAgent)` 后加 `r.Post("/api/agents/nino", h.BootstrapNino)`（与 `PATCH/DELETE /api/agents/{id}` 方法不同，chi 不冲突）。`newUIHandler`（`ui_ws_test.go:159-185`）同样加 `r.Post("/api/agents/nino", h.BootstrapNino)` 与 `r.Get("/api/agents", h.ListAgents)`。

### 3.4 `resolveAgent`（`internal/handler/task.go:114-153`）

无 agent_id 分支改为 `agent, _, err := h.ensureNino(ctx)`，ErrNoRows 之外的错误 → 500 "failed to create workspace agent"。删除 `defaultAgentName` 常量与 `GetAgentByName` 调用；`GetAgentByName` 查询本身也删除（无其他调用点）。

### 3.5 DeleteAgent（`internal/handler/agent_delete.go`）

`agent.Name == "default"` → `agent.SystemKey.Valid`，文案 `"the default agent cannot be deleted"` → `"workspace agent cannot be deleted"`（API 错误文案保持英文，与现有 handler 一致；UI 文案才是简体中文）。函数头注释同步改。

### 3.6 UpdateAgent name 守卫（`internal/handler/agent.go:236-`）

现在 `UpdateAgent` 只在 model / runtime 变化时才 `GetAgent`。改为：`updateAgentParams` 成功后立刻 `GetAgent`（任何 PATCH 都需要当前行），ErrNoRows → 404；若 `params.Name.Valid && current.SystemKey.Valid && params.Name.String != current.Name` → 400 `"the workspace agent cannot be renamed"`。后面的 runtime / model 校验复用这个 `current`，删掉条件加载分支（`needsCurrentModel || needsCurrentRuntime` 内的 `GetAgent`）。

### 3.7 文案与安全

- `POST /api/agents` / `PATCH /api/agents/{id}` 请求结构体不含 `system_key` 字段，`decodeJSON` 未启用 `DisallowUnknownFields`，客户端传了也被忽略——无法自设身份。
- 普通用户 agent 改名为 `Nino` / `default` 都允许：身份跟 key 不跟名字（AC2 的老行 name 仍是 `default`）。

## 4. CLI（`cmd/nontica/agent.go`）

- `agentView` 加 `SystemKey string \`json:"system_key"\``；`agent list` 输出加一列 `KEY`（普通 agent 显示 `-`，Nino 显示 `nino`）。
- `newAgentDeleteCmd` Long 文案："the workspace agent (system_key nino) is protected" 替换 "default" 描述。
- `resolveAgentID`（`cmd/nontica/task.go:419`）不改：仍按 UUID 或 name 匹配；`task create` 不带 `--agent` 时服务端落到 Nino。

## 5. 桌面端（desktop）

### 5.1 协议与 API（`desktop/src/shared/protocol.ts`、`api/client.ts`）

- `Agent` 加 `/** 身份：服务端拥有的 agent（目前只有工作区 agent 'nino'），普通 agent 省略。 */ system_key?: string`。
- `client.ts` 新增 `bootstrapNino(): Promise<Agent>` = `POST /api/agents/nino`；`deleteAgent` 注释改为 "409 for the workspace agent"。

### 5.2 bootstrap 挂钩（`desktop/src/renderer/src/realtime/ws.ts:184-190`）

`case EventUISnapshot:` 在 `applySnapshot` 之后：

```ts
if (!this.opts.store.getAgents().some((a) => a.system_key === 'nino')) {
  void getApi().bootstrapNino().then((agent) => this.opts.store.upsertAgent(agent)).catch(() => {})
}
```

加实例字段 `private ninoBootstrapping = false` 防止重连抖动时重复请求；失败静默（下次重连快照仍缺 Nino 时再试）。`ws.ts` 已 import `resetApiErrorStatus` 来自 `../api/client`，引入 `getApi` 无新依赖方向。bootstrap 返回的 agent 直接 `upsertAgent`（服务端已广播 `ui:agent`，本地 upsert 是幂等的）。

### 5.3 Agents 页（`features/agents/AgentsPage.tsx`）

- `:40` 排序改为：`system_key` 非空的排最前（目前只有 Nino），其余按 `name.localeCompare`。`isSystemAgent = !!agent.system_key`。
- `:117` badge 条件 `agent.name === 'default'` → `agent.system_key`，文案「默认」→「工作区」。
- `:148` 删除按钮条件 `agent.name !== 'default'` → `!agent.system_key`。
- 页头说明文案加一句：工作区 agent 处理所有未指定 agent 的任务。

### 5.4 AgentDialog（`features/agents/AgentDialog.tsx`）

- `agent?.system_key` 时名称 `Input` 加 `disabled`，hint「工作区 agent 不可改名」；`FormField` 的 `required` 不变。
- `diffAgentForm` 不改：name 未变则不会出现在 patch 里；即使出现也被服务端 400 兜底。

### 5.5 新建入口默认选中 Nino

- `NewTaskDialog.tsx:45` `agentId` 初始值改为 `useMemo`/`useEffect`：当 `agentId === ''` 且 agents 中出现 Nino 时自动选中（快照可能在对话框打开后才到）。提交成功后重置为 Nino 的 id（而不是 ''）。
- `NewIssueDialog.tsx:41` 同理，经 `agentIdToSelect`。
- `IssueDetail.tsx` 不改 composer 逻辑（'' = 继承 issue）；issue 未设 default_agent_id 且无 run 时服务端 `resolveAgent` 落到 Nino，`defaultAgentName ?? '调度器选择'` 文案改为 `?? 'Nino（工作区）'`——更准确的做法是把 `defaultAgentName` 的回退查到 Nino：`issue.default_agent_id ? … : agentsById.get(ninoId)?.name ?? '调度器选择'`。
- 三个对话框的 hint「留空则由调度器选择」→「留空则交给工作区 agent（Nino）」。

## 6. 测试

### 6.1 Go（`internal/handler`）

- `nino_test.go`（DB）：
  - `TestBootstrapNinoIdempotent`：空表 POST → 201，再 POST → 200，id 相同；`GetAgentBySystemKey` 仅一行；`notifier.agents` 只收到 1 次 upsert（fakeNotifier 字段名以实际为准）。
  - `TestCreateTaskWithoutAgentFallsToNino`：POST /api/tasks 无 agent_id → task.agent_id == nino.id；agent 的 name / instruction 等于常量。
  - `TestListAgentsPutsNinoFirst`：先建 Nino，再建两个普通 agent，`GET /api/agents` 第一条 `system_key == "nino"`。
  - `TestNinoGuards`：DELETE → 409 含 "workspace agent cannot be deleted"；PATCH `{name:"x"}` → 400 含 "cannot be renamed"；PATCH `{instruction:"y"}` → 200 且 instruction 更新。
- `agent_delete_test.go:33` 子测试改为创建 `SystemKey: nino` 的行并断言新文案。
- 全部 DB 测试遵循 `newTestPool` 的 skip 规则。

### 6.2 桌面端（vitest）

- `AgentsPage.test.tsx`：`agent({ id:'a-def', name:'default' })` → `agent({ id:'a-nino', name:'Nino', system_key:'nino' })`，断言「工作区」badge、无删除按钮；新增用例：Nino 与 `aaa`、`zzz` 同时存在时 Nino 在第一行。
- `AgentDialog.test.tsx`：编辑 system agent 时 name 输入框 `disabled`；编辑普通 agent 时可编辑。
- `NewTaskDialog.test.tsx` / `NewIssueDialog.test.tsx`：agents 含 Nino 时对话框打开默认选中 Nino；不含时仍为「不指定」。现有断言 `agent_id: ''`（`NewTaskDialog.test.tsx:183`）需按新默认调整。
- `ws.test.ts`：快照含 Nino → 不调 `bootstrapNino`；快照不含 → 调一次并把返回 agent upsert；连续两次快照只调一次。
- `realtime.test.ts` 不改（`system_key` 透传）。

## 7. 兼容与回滚

- 旧库：007 回填最早一条 `default` → `system_key='nino'`，name 不变（AC2）；`nontica agent list` 的 KEY 列让它可识别。
- 客户端旧版 desktop 对新 server：忽略 `system_key`，按旧逻辑显示——不会出错，只是没有置顶 / badge。
- 回滚：`make migrate-down`（down 删索引 + 列）；代码 `git checkout` 对应目录；`resolveAgent` 退回按名创建前，需确认没有任务引用了 Nino 行。
