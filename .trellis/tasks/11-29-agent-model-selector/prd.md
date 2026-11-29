# agent 模型选择器：daemon 探测 pi 模型列表并上报，桌面端下拉选择

## Goal

把 Agent 对话框与新建任务对话框里的"模型"字段从**手动输入**改为**可搜索下拉选择**：由 daemon 主动探测执行机上的 pi 可用模型列表并上报 server，server 存到 runtime 上并通过既有的 `ui:runtime` 通道推到桌面端，用户在 UI 里按 runtime 选择模型，不再需要记住 `provider/id`。

## Background

- 现状"模型"字段全链路都是自由文本：
  - `desktop/src/renderer/src/features/agents/AgentDialog.tsx`：`<Input id="agent-model" …placeholder="openai/gpt-5"/>`，hint 为 `provider/id；留空继承 runtime 默认`。
  - `desktop/src/renderer/src/features/tasks/NewTaskDialog.tsx:214-221`：任务级覆盖同样是 `Input`。
  - 服务端 `agent.model TEXT` / `task.model TEXT` 不做任何校验，daemon 侧 `internal/agent/pi.go:150` 原样作为 `--model <selector>` 传给 pi。
  - 写错一个字符任务就会在启动 pi 时失败，且用户需要知道每个 runtime 上到底装了哪些 provider、配了哪些 key。
- pi 原生支持枚举模型：`pi --mode rpc` 发送 `{"type":"get_available_models"}` 返回结构化 JSON（pi `docs/rpc-commands.md` §get_available_models），本机实测 56 个模型、0.4s 返回。
  - `pi --list-models` 只输出给人看的表格，没有 JSON 开关，不走它。
- 可用模型取决于**执行机**上的 pi 配置（API key、自定义 provider、`~/.pi/agent/models.json`），不同机器不同，所以列表必须由 daemon 探测、跟 runtime 绑定，server 无法统一枚举。

## Requirements

**R1 daemon 探测模型列表**

- daemon 通过 `pi --mode rpc --no-session --offline --no-extensions` 发送 `get_available_models`，解析出每个模型的 `id` / `name` / `provider` / `api` / `reasoning` / `contextWindow` / `maxTokens` / `input`。
- 探测在以下时机执行：daemon 启动注册成功后立刻一次；之后每隔 `models_refresh_interval`（默认 `5m`，yaml 键 `models_refresh_interval`）一次；runtime 在 server 侧消失触发 `reregister` 后立刻一次。
- 探测失败（pi 不存在、超时、输出无法解析）只记录 Warn 日志并保留上一次成功的列表，**不得**清空已上报的模型列表。
- 探测不 block 任务执行：探测进程与任务进程互不影响，探测有 30s 超时。

**R2 上报 server**

- HTTP heartbeat 请求体新增可选字段 `models`（`DaemonHeartbeatRequestPayload.Models`，`omitempty`），daemon 仅在列表相对上次成功上报发生变化时携带（JSON 字节相等即视为未变化）。
- WS 心跳不变，仍只带 `runtime_id`。
- server `DaemonHeartbeat` 收到非空 `models` 时写入 `agent_runtime.models`，然后走既有的 `notifyRuntimeHeartbeat` 推送。
- `runtimeResponse` 新增 `models` 数组（始终存在，无数据时为 `[]`），随 `ui:runtime` 事件与 `ui:snapshot` 全量快照自动到达桌面端。

**R3 存储**

- 迁移 `005_runtime_models`：`agent_runtime` 新增 `models JSONB NOT NULL DEFAULT '[]'`；down 为 `DROP COLUMN IF EXISTS models`。
- sqlc 重新生成，`AgentRuntime.Models` 类型为 `[]byte`；新增查询 `UpdateRuntimeModels`。

**R4 server 侧校验**

- `POST /api/agents`：当 `runtime_id` 非空且该 runtime 的 `models` 非空时，`model` 非空则必须在列表内（匹配 `provider/id`），否则 400 `model must be one of the runtime's available models`。
- `PATCH /api/agents/{id}`：仅当 `model` 或 `runtime_id` 在本次请求中发生变化时校验；校验用的 `runtime_id` 取请求值，未传则取当前值；runtime 无模型信息时跳过校验（兼容旧 daemon / 探测失败）。
- `POST /api/tasks` 不加服务端校验（CLI / 外部调用方可能传任意 selector）。

**R5 桌面端选择器**

- `shared/protocol.ts`：`Runtime` 新增 `models?: RuntimeModel[]`，并导出 `RuntimeModel` 类型（字段与 Go `protocol.RuntimeModel` 一致）。
- 新增纯函数模块 `features/agents/model-options.ts`：
  - 给定 `runtimes` 与 `runtimeId`，返回按 `provider/id` 去重的选项列表；`runtimeId` 非空时只取该 runtime 的模型；为空时取**所有在线 runtime** 的并集，并在多于一个在线 runtime 时在标签中标注来源 runtime（`runtimeLabel`）。
  - 提供 `INHERIT_MODEL` 哨兵值（`'__inherit__'`）代表"留空"（`@non/ui` `Select` 会忽略 `value=""` 的选项，无法用空串做清除项）。
  - 提供 `modelSelector(m)` 返回 `provider/id`。
- `AgentDialog`：模型字段改为 `<Select searchable>`，第一项"继承 runtime 默认"（值 `INHERIT_MODEL`，对应 `form.model = ''`）；选项标签 `id · name · 上下文`；切换 runtime 时若当前 model 不属于新 runtime 则清空；当前值不在列表中时保留为一个"当前值（不在列表中）"选项；runtime 未上报模型（列表为空）时 Select 禁用并提示"runtime 未上报模型列表"。
- `NewTaskDialog`：模型字段同样改为 searchable Select，第一项"跟随 agent"（值 `INHERIT_MODEL`）；未选 agent 时列出所有在线 runtime 的并集；选中 agent 后，选项来源为该 agent 的 `runtime_id`（若未绑定 runtime 则仍为全部在线 runtime 的并集）。
- 两个对话框的提交 payload 不变（`model: ''` 仍表示留空 / 清除）。

## Decisions

| # | 决策 | 理由 |
|---|------|------|
| D1 | 列表由 **daemon** 探测而非 server | 可用模型取决于执行机上的 pi 配置，列表必须跟着 runtime 走；server 没有 pi 环境 |
| D2 | 只走 **HTTP heartbeat** 携带 `models`，WS 心跳不变 | HTTP 心跳本来就每 15s 并行在跑；服务端只需改 `DaemonHeartbeat` 一处，避免两条路径重复持久化 |
| D3 | 探测结果与上次上报做 **JSON 字节比对**，相同则不带 `models` | 心跳每 15s 一次，56 个模型的数组若每次都传既浪费带宽也会触发无意义的 `ui:runtime` 广播 |
| D4 | 探测失败 **保留旧列表** 而非清空 | pi 临时不可用不应让 UI 瞬间失去所有选项；任务执行本身也会因 pi 不可用而失败，日志可见 |
| D5 | server 校验只在 runtime **有模型信息** 时生效 | 旧 daemon / 探测失败时不能把用户锁死；校验是防手误不是权限控制 |
| D6 | 用哨兵值 `INHERIT_MODEL` 而非空串做"留空"选项 | `@non/ui` `Select` 两条提交路径都会忽略 `''`，空串选项永远选不中 |
| D7 | `POST /api/tasks` 不做服务端模型校验 | CLI 与外部调用方可能传 pi 支持的 glob / fuzzy selector，服务端无法枚举 |

## Acceptance Criteria

- [x] AC1 daemon 启动后 30s 内，`GET /api/runtimes`（或 `ui:snapshot`）中对应 runtime 的 `models` 数组非空（本机 pi 可用时），且每个元素含 `id` / `name` / `provider` / `reasoning` / `context_window` / `max_tokens`。
- [x] AC2 修改 pi 配置（增删 provider）后，最多 `models_refresh_interval` + 一次心跳周期内，runtime 的 `models` 随之更新；列表无变化时抓包/日志看不到重复的 `models` 字段。
- [x] AC3 pi 不可用（`pi_executable` 指向不存在的路径）时 daemon 日志出现 `probe models failed` Warn，但 **已注册的 runtime 不会被注销**、上次上报的 `models` 保持不变。
- [x] AC4 heartbeat 请求体不带 `models` 时，server 不修改 `agent_runtime.models`（旧 daemon 行为不变）。
- [x] AC5 `POST /api/agents` 绑定 runtime 且 `model` 不在该 runtime 模型列表内 → 400 `model must be one of the runtime's available models`；`model` 为空或 runtime 无模型信息 → 正常创建。
- [x] AC6 Agent 对话框模型字段为可搜索下拉（`role="combobox"`），含"继承 runtime 默认"项；输入关键字可过滤；选择后保存，`ui:agent` 回传的 `model` 等于所选 `provider/id`。
- [x] AC7 Agent 对话框切换 runtime 后，不属于新 runtime 的已选模型被清空并显示"继承 runtime 默认"。
- [x] AC8 Agent 已有一个不在列表中的 `model` 时打开对话框，该值显示为"当前值（不在列表中）"且未被自动改写。
- [x] AC9 新建任务对话框模型字段为可搜索下拉，含"跟随 agent"项；选中 agent 后选项来源切换为该 agent 的 runtime。
- [x] AC10 `make sqlc` 后 `pkg/db/generated` diff 只包含 `models` 列与 `UpdateRuntimeModels`；`go vet ./...`、`go test -race ./...`、桌面端 `vitest` 全部通过。
- [x] AC11 `005_runtime_models` up/down 可重复执行（`IF (NOT) EXISTS`），`make migrate-down` 后再 `make migrate` 不报错。

## Out of Scope

- 根据 `reasoning=false` 自动隐藏 thinking 等级选项（pi 会自行 clamp，本次只把 `reasoning` 带到 UI 数据里）。
- 多 runtime 之间模型列表的"差异视图"或推荐排序。
- 在 UI 上手动触发"刷新模型列表"按钮（daemon 自动刷新已足够）。
- `POST /api/tasks` 的服务端模型校验（见 D7）。
- 模型价格（`cost`）展示。
