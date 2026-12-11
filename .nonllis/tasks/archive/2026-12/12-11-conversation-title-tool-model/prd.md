# 配置页支持工具模型（自动生成会话标题）

## Goal

在设置页新增「工具模型」配置：配置后，对话首轮的会话标题由该模型生成；未配置（或生成失败）时沿用现有的「首行截断」兜底逻辑。

## 现状（已确认事实）

- 会话标题目前是纯字符串函数：`internal/handler/conversation.go:767-780` 的 `autoTitle`，取首条用户消息第一行、折叠空白、截断到 `conversationAutoTitleRunes = 40` 字符（`conversation.go:29-32`），空则「新对话」。
- 写入点：`CreateConversationMessage`（`internal/handler/conversation.go:567-580`）在事务里，仅当 `conv.Title == ""`（即首轮、用户没手动改名）时写 autoTitle；之后 `notifyConversationUpserted` 把新标题推给 UI。
- 用户重命名走 `UpdateConversation`（`conversation.go:333-360`），只改 `title`，表里没有任何「标题是自动生成还是用户设的」标记（`pkg/db/migrations/009_conversation.up.sql:14-23`）。
- 服务端不调用模型：同类需求「后续提问建议」由 daemon 侧一次性 `pi` run 生成、上报（`internal/daemon/followup.go:104-160`、`internal/daemon/daemon.go:929-947`，服务端只提供 excerpt `internal/handler/followup.go:63-141` 并校验落库）。一次性 run 用 `agent.ExecOptions{Model: task.Model, ThinkingLevel: "off", SessionPath: "", ExtraArgs: followupPiArgs(含 --no-tools/--no-skills/--no-prompt-templates)}`。
- 当前 turn 的模型来自 claim 下发：`internal/handler/daemon.go:352-450`（task 覆盖 agent 默认）、`internal/protocol/messages.go:330-390`（`ClaimedTask.Model` / `AgentFollowupSuggestions` 等 claim 期字段）。
- 设置页是一个模块注册表：`desktop/src/renderer/src/features/settings/SettingsPage.tsx:39-42` 的 `SECTIONS`（现有「通用」「连接」），新增设置项的唯一入口。
- 模型选择器可复用：`desktop/src/renderer/src/features/agents/model-options.ts`（`modelOptions(runtimes, runtimeId)`、`INHERIT_MODEL` 留空语义、`provider/id` 选择器），runtime 模型列表由 daemon 探测上报（`internal/daemon/pi_models.go`）。
- workspace 级配置已有先例：`workspace.auto_run_config` JSONB + 整值替换的 PATCH（`internal/handler/workspace.go:155-207`、`pkg/db/queries/workspace.sql`、`desktop/src/renderer/src/features/autorun/IdleAutoRunDialog.tsx`）。
- 设置页目前刻意不依赖 workspace：`SettingsPage.tsx:20-24` 明确写「设置只读写 window.nontica 的 desktop config，不依赖 workspace」，可在未选 workspace / token 失效时进入自救。

## Requirements

- 设置页新增一个「模型」模块（`SECTIONS` 加一项），内含「工具模型」选择：从在线 runtime 的模型列表选一个 `provider/id`，可留空。
- 留空 = 完全保持现有行为（首行截断），服务端不新增任何模型调用。
- 工具模型是 **workspace 级**配置：存在服务端 DB（`workspace` 新增列），读写走 workspace API，claim 时随 `ClaimedTask` 下发给 daemon；同一 workspace 下所有会话共用这一个工具模型。
- 设置页该模块在无可用 workspace（未选 workspace / token 失效）时只显示禁用态与说明，不阻塞进入设置页。
- 工具模型**只服务会话标题**（D4）：followup 建议生成继续用当下 turn 的模型（`internal/daemon/followup.go` 的 `Model: task.Model` 不变）。
- 配置变更只影响**之后开始的首轮** turn：不回溯已存在的会话，也不为已在跑的 turn 生成标题。
- 设置页保存后下一个 claim 即生效（daemon 每次 claim 读最新的 `workspace.tool_model`）。
- 首轮用户消息仍立即得到标题（不产生「等标题」的空窗）：发送时写现有 `autoTitle` 并标记为待生成，模型标题生成成功后覆盖。
- 生成时机（D2）：首轮 turn **完成**后由 daemon 发起一次会话无关的轻量 `pi` run（复用 followup 的收尾编排点 `internal/daemon/daemon.go:929-947`，不占 task 槽、串行不抢资源）。turn 失败/取消时不生成，只留兜底标题。
- 用户手动重命名过的会话，模型标题不得覆盖。
- 模型标题生成失败 / 上报失败 / 超时 / 工具模型在该 runtime 不可用：均静默保留兜底标题，不重试，不影响 turn 本身状态。
- 标题长度上限与现有校验一致（1–40 字符），换行、引号、Markdown 修饰需清洗。

## Acceptance Criteria

- [x] 设置页出现「模型」模块，可将工具模型设为某个 `provider/id` 并保存，重进设置页能读回；可清空恢复默认。
- [x] 工具模型不影响 followup 建议：同一 turn 的建议生成仍使用该 turn 的模型（daemon 测试断言 `ExecOptions.Model`）。
- [x] 工具模型为空时，新建对话的首轮标题与当前 `autoTitle` 输出逐字符一致（现有测试不变通过）。
- [x] 工具模型非空时，首轮 turn 完成（completed）后会话标题被模型生成的标题覆盖，并通过 `ui:*` 帧推送到已打开的客户端。
- [x] 模型标题生成失败（pi 退出非 0 / 输出不合规 / 超时）时，标题保持兜底值，turn 状态仍为 completed。
- [x] 配置一个该 runtime 模型列表里不存在的 `provider/id` 时：turn 正常 completed，标题保持兜底值，daemon 日志各一条可见 warn，不重试。
- [x] 首轮发送后用户手动改名：后续模型标题上报不覆盖（服务端以条件 UPDATE 拒绝，且有测试覆盖）。
- [x] 已有的 conversation / workspace 相关测试全部通过；新增迁移在 `migrate up` / `down` 双向可用。

## Plan（可选）

详见 `design.md` 的分批：① DB 迁移 + queries + sqlc + workspace API；② conversation `title_state` 状态机 + daemon 上报端点 + claim 下发；③ daemon 一次性 `pi` run；④ 前端设置模块。每批一个 commit。

## 范围外

- 不回溯旧会话，不为已存在的会话补生成标题。
- 不做「重新生成标题」按钮，不标识「AI 生成」。
- 工具模型不接管 followup 建议（D4），也不用于其它一次性 run。
- 不做全局（跨 workspace）默认值。

## Decisions（可选）

- **D1 工具模型落在 workspace 级服务端配置**（问题 1 选 A）：`workspace` 新增列，PATCH 读写，claim 下发。理由：标题属于 workspace 内的 conversation，与 `auto_run_config` 同一套语义，多设备多 workspace 各自配置、跨设备一致，桌面端不需要为远端 daemon 另造配置通道。代价：设置页「不依赖 workspace」的自救约束被局部打破——该模块在无 workspace 时降级为禁用态。
- **D2 生成时机 = 首轮 turn 完成后**（T1）：复用 followup 的收尾编排点。理由：实现最省、与建议生成同一套并发/进程/关闭纪律，不抢首轮主 run 的资源。代价：标题在 turn 结束后才变（首轮长跑时是一次可见的标题更新）；turn 失败/取消不生成。
- **D3 工具模型在执行 runtime 不可用时跳过（R1）**：daemon 用最近一次模型探测结果（`internal/daemon/pi_models.go` 的 `d.modelsJSON`）校验，不在列表就 warn 并返回，不拿 `task.Model` 代替。理由：用户配的就是这一个模型，不得悄悄换成其他模型。代价：那台机器上配置等于未生效，只能靠日志发现；设置页只做「当前无在线 runtime 提供该模型」的软提示，不拦保存（也挡不住跨机器差异）。
- **D5 评审后的两处收口**（reviewer 12-11）：① 首轮 turn 未 completed（failed/cancelled）时，`touchConversationByTask` 把 `title_state` 由 `pending` 收敛为 `user`——否则该状态永久悬挂且误导后续排查；兜底标题保留，用户可见行为不变。② 上报端点额外校验「task 是该会话最早的 task」（409），不只依赖 claim 下发。claim 侧读取 workspace 失败降级为「本轮不带标题字段 + warn日志」，不再让整批 claim 500。
- **D4 工具模型只接标题（S1）**：followup 建议仍用 `task.Model`。理由：范围最小，建议生成需要读懂助手回复，用会话主模型更合理。代价：「工具模型」暂时不是一个通用小模型位，若后续要接 followup 需再改一次。
