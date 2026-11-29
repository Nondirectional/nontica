# Agent 聊天：对话实体 + pi 会话续聊 + 桌面端对话页

## Goal

参考 multica 为 nontica 增加 Agent 聊天功能：新增 conversation 实体（归属于 project），多轮消息复用同一 pi session 续聊，桌面端提供对话列表与聊天页，复用现有 task 状态机与消息流；对话中的 Agent 可通过工具创建 / 运行 issue。

## Requirements

### 已确认决策（2026-11-29 brainstorm，D 编号沿用）

- **D1 运行模型 = 每条消息一个 task（会话文件复用）**。对话中的一条消息 = 在该对话下创建一个普通 task（prompt = 消息）；daemon 以 `--session <对话级 session 文件>` 启动 pi，等 `agent_settled` 后进程正常退出。完全复用现有 task 状态机、claim、消息上报、outbox、取消、orphan recovery。常驻 pi 进程（multica 风格）不做，留作后续迭代。
- **D2 对话创建时固定 agent**。`conversation.agent_id NOT NULL`；切换 agent = 新开一个对话，不在原对话内换人（pi session 内含前一个 agent 的 system prompt / 工具集，中途换会上下文错乱）。
- **D3 issue 从对话中产生（chat → issue 是主要路径）**。实现为 **Agent 工具**：daemon 给对话内的 pi 注入一个生成的 pi extension，注册 `create_issue` 与 `run_issue` 两个工具，后端复用现有 `CreateIssue` / `CreateIssueRun` handler。不选「用户手动从消息建 issue」作为 MVP。
- **D4 issue 执行不继承对话上下文**。issue 的 run 仍是独立 task + 独立 session 文件（现状）；由工具创建的 issue 在 description 末尾自动附带一行「来源：对话 <conversation id>」，桌面端 issue 详情据此渲染跳回对话的链接。
- **D5 Agent 拥有两个 issue 工具**：`create_issue(title, description?, context_files?)` 创建（status=open，继承对话的 project / agent）；`run_issue(issue_id)` 派发运行（= `POST /issues/{id}/runs`，prompt = issue title + description）。**不设限**（用户选 A）：`run_issue` 与用户手动点「运行」完全等价，不校验 issue 来源；保护依赖现有机制：`max_concurrent_tasks`、取消、runtime 离线排队、用户随时可关闭对话。
- **D6（原 Q7，现已决定）对话归属于 project**。`conversation.project_id NOT NULL`；对话的 cwd = `project.root_path`（派生，不接受 `cwd` 键，与 task / issue 一致）；对话的 workspace = project 的 workspace。路由挂在 `/api/workspaces/{workspace_id}/conversations…`。

### 本轮补充决策（2026-11-30，workspace/project 落地后）

- **D7 对话同一时刻最多一个活动 task**。对话内消息按顺序执行：若上一条消息的 task 仍处于 queued / dispatched / running，再发一条消息 → `409 conversation is busy`。不做「排队到对话队列」（可以用 task 的 `steer` 把补充说明送进正在跑的 turn，与现在 task 行为一致）。原因：同一个 pi session 文件不能被两个进程同时打开（`tryLockPiSessionFile` 会直接失败），排队会让「第 2 条消息在第 1 条结束后自动开跑」成为隐式行为，用户难以预期。
- **D8 session 文件路径由 daemon 本地决定，server 只存「对话 id」**。daemon 用 `~/.nontica/pi-sessions/conversation-<conversation_id>.jsonl`（普通 task 仍是 `<task_id>.jsonl`）。server 不需要知道路径；`task.session_id` 照旧存 daemon 回报的路径（便于排查）。重试 task（`CreateRetryTask`）复制 `conversation_id`，所以重试也落在同一个 session 文件上。
- **D9 issue 工具通过 server 的 human API 调用，鉴权用 human token**。daemon 进程本身没有 human token（只有 daemon_token），所以：桌面端 supervisor 在 `renderDaemonYaml` 中额外写入 `human_token`；CLI 部署时由用户在 daemon config 里配 `human_token`。未配置时 daemon 跳过工具注入（对话仍可用，只是没有 issue 工具），并在对话首条 system 提示里说明。不新增 daemon 专用 token —— 避免两套鉴权。
- **D10 对话内的 task 不进入「任务」列表的默认视图**。`task.conversation_id IS NOT NULL` 的任务在桌面端「任务」页与 `nontica task list` 默认隐藏（加 `--all` / 查询参数 `include_conversations=1` 才显示），避免聊天把任务列表刷屏。issue 的 run 不受影响。
- **D11 删除对话 = 软删除（归档）**。`conversation.archived_at`；删除前若有活动 task → 409。归档后不出现在列表、不能发消息，但 transcript 仍可通过 API 读取。不级联删除 task / task_message（保留审计）。
- **D12 消息流复用现有 `ui:messages` 与 `ui:subscribe`**。对话页 = 把对话下所有 task 的 transcript 按时间拼接。首次打开对话：REST `GET /conversations/{id}/messages?after=<task_id>:<seq>` 拉取全量回放（服务端按 task 创建顺序拼接）；实时：对当前对话的「活动 task」`ui:subscribe`（现有机制）。不新增 conversation 级 WS 事件。

## Constraints

- pi 1.6.1：`--session <path>` 续聊成立；但 stdin EOF 会在请求进行中 abort，daemon 必须保持 stdin 打开直到 `agent_settled`（现状已如此）。session 文件已有 flock 互斥（`tryLockPiSessionFile`）。
- 对话内 task 的 `source` 仍为 `api`（CLI 发消息也用 `api`）—— 不新增 source 值，避免 claim / 统计逻辑改动。
- 对话内 task 的 prompt 文件：`brief.md` = 用户消息；`agent-instruction.md`、`project-instruction.md` 照旧每轮追加（pi `--append-system-prompt` 每次进程启动都会追加到系统提示，而 session 文件里的历史 user/assistant 消息不受影响；system prompt 不写入 session 文件 —— 实测 pi 1.6.1 的 session 只存消息）。
- 工具扩展只在**对话内 task** 上注入（`ClaimedTask.ConversationID != ""`），普通 task / issue run 不受影响。
- 不改 pi 本身；不引入常驻进程。

## Acceptance Criteria

- [ ] **AC1 数据层**：迁移 009 新建 `conversation(id, workspace_id, project_id, agent_id, title, archived_at, created_at, updated_at)`，`task.conversation_id UUID NULL REFERENCES conversation(id) ON DELETE SET NULL`（软删除下实际不会触发）+ 索引 `idx_task_conversation (conversation_id, created_at)`；一致性触发器：conversation 的 project 必须属于同一 workspace；task 的 conversation 必须属于同一 project。
- [ ] **AC2 对话 CRUD**：`POST /api/workspaces/{wid}/conversations {project_id, agent_id?, title?}`（agent 省略 → project 默认 agent → Nino，与 task 相同优先级）；`GET …/conversations`（不含 archived，支持 `?project_id=`）；`PATCH …/conversations/{id} {title}`；`DELETE …/conversations/{id}` → 归档，活动 task 存在时 409；跨 workspace → 404。标题默认 = 首条消息前 40 字。
- [ ] **AC3 发消息**：`POST …/conversations/{id}/messages {prompt}` → 在同一事务里创建 task（agent = conversation.agent_id，cwd/project/workspace 来自 conversation，`conversation_id` = 对话 id），返回 201 + task DTO（含 `conversation_id`）。对话忙 → 409 `conversation is busy`。prompt 为空 → 400。
- [ ] **AC4 续聊生效**：同一对话连续两条消息，第二条的 pi 进程用 `--session <conversation 文件>` 启动，模型能复述第一条消息的内容（集成测试：fake backend 断言 SessionPath；手动 e2e 验证记忆）。
- [ ] **AC5 消息回放**：`GET …/conversations/{id}/messages` 返回按 task 创建顺序拼接的 transcript（每条带 `task_id, seq, type, …`），支持 `after=<task_id>:<seq>` 增量。
- [ ] **AC6 issue 工具**：对话内 task 的 pi 进程加载生成的扩展，注册 `create_issue` / `run_issue`；`create_issue` 调 `POST /api/workspaces/{wid}/issues`（description 末尾附「来源：对话 <id>」），`run_issue` 调 `POST …/issues/{id}/runs`。工具失败时返回 `isError` 文本，不让 pi 进程崩溃。未配置 human_token → 不注入，task 照常运行。
- [ ] **AC7 隔离与守卫**：跨 workspace 的 conversation id → 404；删除 agent 时若有未归档对话引用它 → 409（与 agent 的 active task 守卫同一处）；删除 project 时 conversation 随之级联删除（project 已有 active task 守卫，conversation 无独立状态无需额外守卫）。
- [ ] **AC8 桌面端**：新增「对话」视图（AppRail 项）：左侧对话列表（按项目筛选）+「新对话」（选 project、agent、标题）；右侧聊天页：消息气泡（user 左 / assistant 右，工具调用折叠显示）+ 输入框（Enter 发送，Shift+Enter 换行，对话忙时禁用并显示状态）；「任务」页默认隐藏对话内任务。
- [ ] **AC9 CLI**：`nontica conversation list|create|show|send|archive`；`nontica task list` 默认隐藏对话内任务，`--all` 显示。
- [ ] **AC10 文档**：README 增加「对话」小节（概念、API 表、CLI、human_token 配置说明）。
- [ ] **AC11 门禁**：Go vet / golangci-lint / `-race` 测试全过；desktop tsc + vitest 全过；specs 更新（backend：conversation 实体与工具扩展注入；frontend：对话页模式）。

## Notes

- 注入通道现状：`writeMCPExtension`（`internal/daemon/mcp_extension.go`）已经证明「生成 ESM 扩展 + `-e <file>`」在 `--no-extensions` 下仍能加载；issue 工具扩展走同一条通道，但**不需要** `-e builtin:mcp`（它只注册 tool，不连 MCP）。
- pi `registerTool` 签名（extensions/trellis/index.ts:1868）：`pi.registerTool({ name, label, description, parameters, execute: async (id, input, signal?, onUpdate?, ctx?) => ({ content:[{type:"text",text}], details }) })`。
- 实测（pi 1.6.1）：`--session` 续聊语义成立；stdin EOF 会 abort 在途请求。
- 现状：`task.session_id` 存 daemon 本地路径；server 不知情。
- 现状：issue 创建入口只有桌面端 `NewIssueDialog` + CLI；`CreateIssue` 仅 title 必填。
- 现状：`SteerTask` 只对 running task 生效（409 `task is not running`）。
