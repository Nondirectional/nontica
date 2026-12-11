# design.md — 工具模型生成会话标题（12-11-conversation-title-tool-model）

配套 `prd.md`（D1 workspace 级配置、D2 turn 完成后生成、D3 runtime 不可用则跳过、D4 只接标题）。
本文只记录方案、契约与取舍，不重复需求。

## 1. 数据流总览

```
用户首条消息
  └─ 服务端 CreateConversationMessage（事务，FOR UPDATE 会话行）
       ├─ 现有 autoTitle(prompt) 立刻写入（标题空窗为 0）
       └─ conversation.title_state = 'pending'           [新增]

daemon claim（GET /api/daemon/tasks/claim）
  └─ 服务端判定：title_state='pending' ∧ 本 task 是该会话第一条 ∧ workspace.tool_model 非空
       └─ ClaimedTask{ ToolModel, ConversationNeedsTitle=true }   [新增字段]

首轮 turn 完成（daemon，result=completed）
  └─ go runConversationTitle()   ← 与 followup 同一收尾编排点，串行、不占 task 槽
       ├─ 校验 tool_model 在本机模型列表（pi_models 探测结果），不可用 → warn 返回
       ├─ pi 一次性 run：无 session / 无工具 / 无 skills / thinking off，Model=ToolModel
       ├─ 清洗输出（首行、去 Markdown/引号、折叠空白、≤40 rune）
       └─ POST /api/daemon/tasks/{id}/conversation_title {title}

服务端 ReportConversationTitle
  ├─ 校验 + 条件 UPDATE：... WHERE id=@id AND title_state='pending'
  ├─ 命中 → title_state='auto'，notifyConversationUpserted（UI 自动更新）
  └─ 未命中（用户已改名 / 已生成过）→ 409，daemon 静默丢弃
```

服务端仍然**不调用模型**，与 followup 的分工一致（`internal/handler/followup.go:1-12`）。

## 2. 数据结构变更

### 2.1 迁移（按批次拆成两个文件，各自可独立回滚）

`pkg/db/migrations/019_workspace_tool_model.up.sql`（第 1 批）:

```sql
-- workspace 级工具模型（D1）：NULL = 未配置，会话标题走首行截断兜底。
ALTER TABLE workspace ADD COLUMN IF NOT EXISTS tool_model TEXT;
```

`pkg/db/migrations/020_conversation_title_state.up.sql`（第 2 批）:

```sql
-- 会话标题来源状态机（D2/用户改名不可覆盖）：
--   user    — 用户设定（创建时带标题 / 手动重命名），永不自动覆盖
--   pending — 首轮自动兜底标题，等模型标题来覆盖
--   auto    — 模型生成的标题，不再重新生成
ALTER TABLE conversation ADD COLUMN IF NOT EXISTS title_state TEXT NOT NULL DEFAULT 'user';
ALTER TABLE conversation ADD CONSTRAINT conversation_title_state_check
    CHECK (title_state IN ('user','pending','auto'));
```

down 各自反向：019 `DROP COLUMN IF EXISTS tool_model`；020 **先** `DROP CONSTRAINT IF EXISTS` 再 `DROP COLUMN IF EXISTS title_state`（列上还挂着 CHECK 时直接删列会失败）。**不改写任何既有行**：旧会话默认 `user`，等价于"永不覆盖"，与当前行为一致。

### 2.2 sqlc 查询（`pkg/db/queries/`）

`workspace.sql`
- `UpdateWorkspace` 追加整值替换 + 显式 set 标志（与 `auto_run_config` 同款）：
  `tool_model = CASE WHEN sqlc.arg('set_tool_model')::boolean THEN sqlc.narg('tool_model')::text ELSE tool_model END`
- 读取复用 `GetWorkspace`（claim 侧按 workspace id 去重后批量调用）。

`conversation.sql`
- `UpdateConversationTitle`（用户重命名）→ 同时 `title_state = 'user'`。
- 新增 `SetConversationPendingTitle`：首轮写兜底标题并置 pending。
  `UPDATE conversation SET title = @title, title_state = 'pending', updated_at = now() WHERE id = @id RETURNING *`
- 新增 `SetConversationGeneratedTitle`（幂等、防覆盖）：
  `UPDATE conversation SET title = @title, title_state = 'auto', updated_at = now() WHERE id = @id AND title_state = 'pending' RETURNING *`
- 新增 `ListConversationsTitlePending`（claim 批量）：
  `SELECT * FROM conversation WHERE id = ANY(@ids::uuid[]) AND title_state = 'pending'`
- 新增 `ListFirstTaskIDsByConversation`（claim 批量，判定首轮）：
  `SELECT DISTINCT ON (conversation_id) conversation_id, id FROM task WHERE conversation_id = ANY(@ids::uuid[]) ORDER BY conversation_id, created_at, id`

## 3. 接口契约

### 3.1 人类 API：workspace PATCH

`internal/handler/workspace.go`

```go
type updateWorkspaceRequest struct {
    Name          *string `json:"name"`
    AutoRunConfig *json.RawMessage `json:"auto_run_config"`
    ToolModel     *string `json:"tool_model"`   // 新增：出现即整值替换，空串 = 清空（NULL）
}
```

- 校验（`validateToolModel`）：`strings.TrimSpace`；`""` → `pgtype.Text{Valid:false}`（NULL，`nullableText` + `clear_tool_model` 标志）；非空要求 `≤ 200` 字符、无空白/换行、**第一个** `/` 两边都非空（id 本身可以再含 `/`，如 `openrouter/anthropic/…`），否则 400。
- `newWorkspaceResponse` 增 `tool_model string \`json:"tool_model,omitempty"\``。
- 保存后已有 `NotifyWorkspaceUpserted`，前端 store 自动刷新。

### 3.2 claim 下发（现有 `GET /api/daemon/tasks/claim`）

`internal/protocol/messages.go` 的 `ClaimedTask` 增两个字段：

```go
// ToolModel is the workspace-level utility model used for the one-off session
// title generation; empty when the workspace has none configured.
ToolModel string `json:"tool_model,omitempty"`
// ConversationNeedsTitle is true only on the FIRST turn of a conversation
// whose title is still pending and the workspace has a tool model.
ConversationNeedsTitle bool `json:"conversation_needs_title,omitempty"`
```

`internal/handler/daemon.go:buildClaimedTasks`（`daemon.go:330-470`）追加：
1. 收集 distinct `ConversationID`（仅 `task.ConversationID.Valid`）→ 一次 `ListConversationsTitlePending`。
2. 命中 pending 的会话 id → 一次 `ListFirstTaskIDsByConversation`（`DISTINCT ON (conversation_id) … ORDER BY conversation_id, created_at, id`），得到每个会话的 `firstTaskID`。
3. 判定的 workspace → 懒查 `GetWorkspace`（按 workspace id 缓存），取 `tool_model`；只有真正候选才发生这次查询。
4. 判定：`pending ∧ firstTaskID == task.ID ∧ toolModel != ""` → 两个字段都下发；否则不填。

没有 conversation 任务时前两个查询跳过（`len == 0`），第三个只在候选出现时才发生，热路径零成本。

### 3.3 daemon API：标题上报（新增）

`POST /api/daemon/tasks/{id}/conversation_title`

```go
type ReportConversationTitleRequest struct {
    Title string `json:"title"`
}
type ReportConversationTitleResponse struct {
    ConversationID string `json:"conversation_id"`
    Title          string `json:"title"`
}
```

- 路径：`internal/handler/handler.go` 的 daemon 路由组，紧邻 followup 两条。
- 逻辑（`internal/handler/conversation.go` 新增，参照 `ReportFollowupSuggestions`）：
  1. `pathUUID` → `GetTask`；404。
  2. `task.ConversationID` 无效 → 409。
  3. `sanitizeText` + 取首个 `\n` 之前 + `TrimSpace`；去引号/反引号/`#` 前缀在 daemon 侧做，服务端只做最后兜底清洗；`1..conversationAutoTitleRunes`（40 rune）否则 400。
  4. `SetConversationGeneratedTitle`；`pgx.ErrNoRows` → 409（用户已改名 / 已生成过 / 不是 pending）。
  5. `notifyConversationUpserted(updated)` → 200。
- 不做重试语义：daemon 侧一次失败即丢（与 followup 一致）。

## 4. daemon 侧

### 4.1 新文件 `internal/daemon/title.go`

- 常量：`titleRunTimeout = 45 * time.Second`、`titleReportTimeout = 10 * time.Second`、`titleMaxRunes = 40`。
- `titleInstruction`（写入 0600 临时文件，复用 `writeFollowupInstructionFile` 的目录约定 —— 抽成 `writeTempInstruction(suffix, text)` 由 followup / title 共用）：告诉模型输入是用户第一条消息，输出"一个"不超过 40 字符的会话标题，使用对话语言、单行纯文本、不要引号 / 标点装饰 / Markdown / 解释、不要调用工具。
- `runConversationTitle(ctx, task, workDir, taskLog)`：
  1. `d.hasModel(task.ToolModel)`：解码 `d.modelsJSON`（`pi_models.go`，加 `modelsMu`），比较 `provider/id`；不可用 → `taskLog.Warn("tool model unavailable; skipping title")` 返回（D3，不回退）。
  2. 写 instruction 文件；`backend.Execute`：`Model: task.ToolModel`、`ThinkingLevel:"off"`、`SessionPath:""`、`ExtraArgs: helperPiArgs`（即现 `followupPiArgs` 改名共用：`--no-approve --no-skills --no-prompt-templates --no-tools`）、`Timeout: titleRunTimeout`、`ExecutablePath: d.cfg.PiExecutable`。
  3. `trackTaskProcess(task.ID+":title")` / `untrackTaskProcess`；`consumeFollowupSession`（改名 `consumeHelperSession`）排空消息拿终态 Result。
  4. `normalizeTitle(output)`：trim → 取首行 → 去行首 `#`、包裹引号/反引号/《》 → 折叠空白 → 截 40 rune；空或 `Status != completed` → 放弃。
  5. `ReportConversationTitle`，`context.WithoutCancel` + 10s。
- 日志：只记 `duration_ms` / 结果长度，不记标题文本（与 followup 不记用户内容一致）。

### 4.2 编排点

`internal/daemon/daemon.go:929-947` 已有 followup 分支，同处并列：

```go
if result.Status == agent.StatusCompleted && task.ConversationNeedsTitle && task.ToolModel != "" {
    // 同一个 daemon lifetime ctx / taskWG / trackTaskProcess 纪律
    go d.runConversationTitle(followupCtx, task, workDir, taskLog)
}
```

即：与 followup 串行或任意顺序并发都安全，两者都不改 turn 状态、都不占 `activeTasks`。

### 4.3 client

`internal/daemon/client.go` 增 `ReportConversationTitle(ctx, taskID, req)`，语义注释同 `ReportFollowupSuggestions`（404/409 是死路，不重试）。

## 5. 前端

### 5.1 契约类型

- `desktop/src/shared/protocol.ts`：`Workspace` 增 `tool_model?: string | null`（`omitempty`；`undefined === ""` 都表示未配置）。
- `desktop/src/renderer/src/api/client.ts`：`UpdateWorkspaceInput` 增 `tool_model?: string`。

### 5.2 设置页新模块

- `desktop/src/renderer/src/features/settings/SettingsPage.tsx:39-42` 的 `SECTIONS` 追加：
  `{ key: 'model', title: '模型', icon: <IconSparkle size={16} />, render: () => <ModelPanel /> }`（图标名以 `@non/ui` 实际导出为准；`desktop/node_modules/@non/ui/src/icons.tsx` 有 `IconSparkle`）。
- 新文件 `features/settings/ModelPanel.tsx`，结构照 `GeneralPanel`（h-12 标题行 + 可滚动字段区）而**不是** `ConnectionPanel`（无 probe）：
  - 数据：`useCurrentWorkspace()`、`useRuntimes()`；选项 `modelOptions(runtimes, '')`（在线 runtime 并集、重名带设备名），留空用 `INHERIT_MODEL` 哨兵（`features/agents/model-options.ts`）。
  - 表单：`FormField label="工具模型" hint="用于自动生成新会话的标题；留空则用首条消息首行截断"` + `Select`；当前值不在选项里时补一条“当前值，不在列表中”（同 `AgentForm.tsx:311-313`）。
  - 软提示（不拦保存）：`workspace.tool_model` 非空且**没有任何在线 runtime** 提供它 → 一行 warning 文案。
  - 无当前 workspace（`useCurrentWorkspace()` 为 null）→ 字段与保存按钮禁用 + 说明"先选择一个工作区"。这是对 `SettingsPage.tsx:20-24`「设置不依赖 workspace」的**局部**例外：模块本身不请求任何 workspace 数据，只是读 store 里已有的选中项。
  - 保存：`client.updateWorkspace(ws.id, { tool_model })`（空串发送 = 清空）；`useToast` 成功/失败；按钮 `disabled` 于未改动/保存中。保存后由 `ui:workspace_upserted` 帧刷新 store，面板从 store 读值。
  - 文案注明「作用于当前工作区」。

## 6. 兼容性

| 组合 | 行为 |
|---|---|
| 旧服务端 + 新桌面端 | `decodeJSON` 不 strict（`internal/handler/handler.go:134-141`），PATCH 的 `tool_model` 被忽略：保存看似成功、重进读到空。与当年新增 `auto_run_config` 同款，可接受。 |
| 新服务端 + 旧桌面端 | `tool_model` 为 `omitempty`；旧 UI 不渲染、不影响其它字段。 |
| 旧 daemon + 新服务端 | claim 里 `tool_model` / `conversation_needs_title` 被旧 daemon 的 json 解码忽略 → 不生成，标题保持兜底（功能退化但无错误）。 |
| 新 daemon + 旧服务端 | claim 不会带 `conversation_needs_title` → 不跑；即使跑了，上报端点 404 被静默丢弃。 |
| 旧数据 | `title_state` 默认 `'user'`，`tool_model` NULL → 行为与现在逐字节一致。 |

## 7. 关键取舍

- **为什么状态放在 conversation 而不是比字符串**：现有代码用 `title == ""` 当"未命名"，用户改名后无法与自动标题区分；模型上报必须能判定"能不能覆盖"。三态字符串比两个布尔清晰，且 `pending` 天然表达"等生成"。
- **为什么在服务端算"首轮"而不是 daemon**：daemon 不该理解会话的标题语义；服务端已在 claim 时批量读 conversation（成本同上），且能保证只有首轮那一个 task 带 `needs_title`，避免第二轮重复跑一次性 run。
- **为什么标题输入只用第一条用户消息**：T1（完成后）时也能拿到助手回复，但标题应描述用户意图；少一次上下文收集与更大的 prompt。
- **为什么先写兜底标题再覆盖**：发送即需标题（侧栏排序、列表展示），等模型结果会出现空标题窗口；`title_state='pending'` 让"暂时兜底、待覆盖"的状态可判定。
- **复用 followup 的 pi 一次性通道**（`helperPiArgs`、`consumeHelperSession`、instruction 临时文件、`trackTaskProcess`、`taskWG`）：两个功能的风险面完全一致（无 session、无工具、失败静默、shutdown 可杀），复制实现会分叉纪律。

## 8. 实施分批（每批一个 commit，可独立验证）

1. **DB + workspace API**：迁移 019（仅 workspace 列）、`workspace.sql`、`make sqlc`、`internal/handler/workspace.go`、`shared/protocol.ts` workspace 类型、`client.ts` 入参。验证：`go test ./internal/handler/ -run Workspace`、迁移 up/down。
2. **标题状态机 + 端点 + claim**：迁移里的 `conversation.title_state`、conversation 查询、`CreateConversationMessage` 首轮改 `SetConversationPendingTitle`、`UpdateConversation` 写 `user`、`ReportConversationTitle` + 路由、claim 三个批量查询与 `ClaimedTask` 两字段、protocol DTO。验证：handler 测试（覆盖 / 拒绝 / 下发）。
3. **daemon 一次性 run**：`title.go`、`helperPiArgs` 改名、`client.ReportConversationTitle`、编排点、daemon 测试（仿 `internal/daemon/daemon_followup_test.go`）。
4. **前端设置模块**：`protocol.ts` / `client.ts`、`ModelPanel.tsx`、`SECTIONS`、测试（保存 body 形状、留空清空、无 workspace 禁用、软提示）。

## 9. 验证命令

```bash
make sqlc
go build ./... && go vet ./... && golangci-lint run ./...
DATABASE_URL=postgres://... go test -race -count=1 ./...          # 确认 DB 用例真跑（非 SKIP）
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test && pnpm -C desktop build
```

手工：设置页配置工具模型 → 新建对话发一条消息 → 首轮 turn 完成后标题变为模型标题（侧栏同步）；首轮发送后立刻手动改名 → 标题不再被覆盖；清空配置 → 新对话标题恢复首行截断。

## 10. 风险与回滚

- 首轮 turn 很长时标题跳变是可见的（D2 已接受）；可后续把时机挪到 turn 开始（T2）。
- 模型输出不合规：清洗 + 40 rune 上限 + 服务端再校验，最坏情况放弃、保留兜底。
- 每次首轮多一次 `pi` 进程（已完成 turn 后）：用便宜工具模型，成本由配置者控制。
- 回滚：每批独立；第 1 批只有新增列与 PATCH 字段，rollback 只需 down 迁移；第 2/3/4 批回滚后标题回到首行截断。
