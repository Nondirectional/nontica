# Codex 运行时整体设计

[父任务 PRD 与阶段入口](prd.md) · 本文描述拟实施的契约，字段名以各阶段最终协议为准。

## 1. 结构与部署

```text
Desktop / CLI / API
        │ HTTP + WS
Server  ├─ Agent、Nino、会话归属、权限来源、Issue 与调度预算
        └─ Postgres 队列、claim、终态和回放
        │ daemon 主动注册、领取及上报
Daemon  ├─ 共享执行槽位、进程回收、事件适配、outbox
        ├─ Pi Backend ─────── pi --mode rpc
        └─ Codex Backend ──── codex app-server --listen stdio://
              两端按 Run 接入同一套 nontica MCP 服务实现
```

每项运行拥有独立子进程组，保留既有超时和终止路径。代价是每次初始化。持久化会话独立于进程寿命。RPC 编解码、进程托管和 Backend 分层，以便以后根据实际冷启动数据再决定是否常驻。桌面不直连执行机，不新增监听端口。

拟在 daemon 配置中支持 `providers: [pi, codex]` 和 `codex_executable`。缺省等同原 Pi 配置，显式只选 Codex 时不探测或等待 Pi。缺少单个后端时其余后端继续工作。运行时只报告版本、状态、能力和模型元数据，账号凭据留在执行机。模型列表成功不等同账号已就绪，实际请求失败须能区分认证、配额和网络。

## 2. 持久化和调度契约

| 实体 | 拟增加或保留的事实 | 不变量 |
|---|---|---|
| Agent | provider、按引擎兼容的模型、推理强度和运行时绑定 | 普通 Agent 不改引擎，Nino 切换仅改变后续新会话默认值 |
| Runtime | 沿用 daemon_id 与 provider 唯一键，附带就绪状态、模型修订和能力 | 未上报模型与已清空模型可区别，旧请求缺 provider 按 Pi |
| Conversation / Issue × Agent | 有效引擎、会话代际、原 runtime、引擎专属引用及持久化状态 | 续接看会话已保存的事实，不能用 Nino 当前默认值覆盖 |
| Task | 入队有效引擎、兼容配置、会话代际、来源和权限类别、发起 Run | 与实际派发 runtime 分开，重试复制原约束，保留原 claim CAS |
| 辅助功能 | 按引擎区分工具模型及目录缓存 | 旧工具模型归 Pi，按引擎和机器校验，切换工作区清空临时缓存 |

普通任务根据 Agent 解析有效设置。已有会话先解析固定引擎，再应用兼容的同引擎模型选择。任务入队时固化本次执行配置，补齐所有入口，包括评论、自动推进和重试。新建、合并、插话都检查引擎、代际及权限是否兼容。相关现状见 pkg/db/queries/conversation.sql:5、internal/handler/conversation.go:547、internal/handler/daemon.go:428-440 和 pkg/db/queries/task.sql:186。

服务端先按有效引擎匹配，再校验绑定机器、可恢复原机、上线状态、新鲜度、能力和容量。只对实际可领取行执行 claim。daemon 先拿共享执行槽位，按 runtime 轮转领取，启动时复核实际 backend。保留每个 Issue × Agent 同时一项运行、每个对话单活的规则。旧端缺新能力只能走兼容路径，不能仅依靠版本号推断支持。上线顺序为数据库与服务端、daemon、客户端。

## 3. 会话恢复

- 独立任务可使用临时线程。对话和 Issue 使用持久化线程。首次领取通过事务绑定执行机，后续在同一执行环境按 threadId 恢复。Pi 的本地路径和 Issue 文件名继续走原校验逻辑，绝不当作 Codex ID。
- Nino 改引擎时保留旧对话和已有 Issue 会话的引擎、模型与绑定。切换后新开的对话及新 Issue 会话用新默认值。没有可靠机器信息的历史 Pi 数据保留原行为，不随意回填某台机器。
- 首次启动先有候选引用，再确认已有实际历史。仅取得 threadId 后崩溃不能断言已有可恢复对话。能证明未提交输入可重建空线程。执行结果不明时先核对历史，禁止盲目重执行。首轮已执行但不可恢复须给出明确诊断。
- 引用变化按 task、claim 和会话代际可靠上报，处理完成、失败、中断、重启和迟到终态。已确认历史不可恢复时，保留历史消息，等待用户显式重开。手动重开校验无活跃任务，递增代际，旧报告不得覆盖新引用。原机离线不会丢弃会话或消耗重试次数。
- 原机绑定指同一 daemon runtime 及其可访问的 Codex 存储。换账号、改变 CODEX_HOME 或外部删除历史不保证可恢复，归入可诊断的恢复失败。

## 4. App Server 事件与权限

依据 [Codex App Server 协议](https://developers.openai.com/codex/app-server/) 和 [审批与安全说明](https://learn.chatgpt.com/docs/agent-approvals-security)，同时用目标 CLI 的生成 schema 和协议样本核验字段。已在本机 0.178.0 验证部分流程，该版本不直接作为最低版本限制。

| 步骤 | 处理 |
|---|---|
| 启动及恢复 | initialize、initialized、thread/start 或 thread/resume。传递 cwd 和本轮权限，原生项目约定与 developerInstructions 叠加 |
| 运行 | turn/start 提供文本、受支持图片、模型和 effort。按本轮重新设置权限。实际 userMessage 事件用于确认输入，不能用发送端拼造用户消息 |
| 事件 | 按 threadId、turnId、itemId 定位，文本增量逐次转发。工具开始和结束成对，完整项只作缺失补偿。上下文采样和累计用量分开 |
| 控制 | turn/steer 要求目标 expectedTurnId，区分已接收和已消费。turn/interrupt 后等终态，超时走进程组清理。反向请求有界应答 |
| 收尾 | turn/completed 的 completed、failed、interrupted 结合本地取消、超时和清理证据映射。持续读到 EOF，先清理再确认取消，终态进现有 outbox |

| 发起场景 | Codex 策略 | 验收行为 |
|---|---|---|
| 明确由人发起的执行 | approvalPolicy=never，sandbox=danger-full-access | 明示执行机账户权限与网络风险。无需审批，不额外绕过主机、组织策略或 Hook 信任 |
| 闲时运行及其派生 | approvalPolicy=never，sandbox=workspace-write | 工作区可写，不默认开放额外网络，越权操作受拒且不挂起 |
| 标题和建议 | 临时、只读、无业务凭据或执行工具 | 不借用主会话权限。若版本无法隔离则停止辅助调用并保留主结果 |

thread/start 与 resume 的 sandbox 使用短横线枚举，turn/start 的 sandboxPolicy 使用对应对象类型。权限随本轮下发并验证有效值，禁止仅靠进程参数或历史默认值。来源不明、能力不匹配或强制策略不允许时报告冲突，不能自动提升权限。模拟请求验证权限映射，不以破坏性命令测试 YOLO。

## 5. MCP 工具与身份

拟由同一 nontica 二进制提供 stdio MCP 子命令，按 Run 启动实例。保留 Pi 的自有配置和扩展发现，Pi 通过注册适配接入，Codex 通过本次进程的临时配置接入。不得污染全局配置或重复注册原 JS 工具。当前 Pi 工具定义作为兼容基线，覆盖 nontica_create_issue、nontica_run_issue 和 nontica_api 的所有 action。

- 新服务使用独立的 Run 身份，服务端从已启动的任务核验 daemon、claim、workspace、项目、Agent、有效期和允许操作。工具参数不能覆盖权限或工作区。避免把长期令牌、用户凭据或临时授权写入 argv、日志、简报或可回放事件。
- 现状是旧 Pi 在子进程环境接收人工令牌，人工 API 在本地还可能免鉴权（internal/daemon/daemon.go:796-829，internal/middleware/human_auth.go:8-28）。仅凭旧 bearer 或请求体 source 无法证明操作者是真人。混合部署需先停止旧工具注入、更新对应 daemon 并隔离旧凭据，再启用能产生高权限执行的工具链。旧 Pi 的注册、任务与终态协议仍保留。验收必须覆盖旧工具与人工端身份不可区分的场景，不以客户端自报来源作为授权。
- 管理工具的工作区边界与文件沙箱分别执行。保持原有项目作用域及删除确认语义。自动调用必须在服务端带入源 Run 身份和预算，不能借评论合并、插话、重试或切换目标变成人工权限。目标不能执行相同约束时明确拒绝。辅助调用不获得 nontica 工具。
- YOLO 可访问执行用户的其他文件及网络，进程级配置清理不能为同一系统账号提供安全隔离。将执行机视为受信任环境。对无人值守任务还要检查额外 MCP、扩展和网络能力，不能把文件沙箱视为业务 API 授权。

## 6. 客户端和辅助体验

- Go DTO、CLI 输出、桌面 TypeScript、WS 帧及缓存同步更新。显式展示设备、引擎、权限、就绪状态和等待原因。创建时的模型筛选、对话覆盖、Issue 发言和服务端校验使用同一有效引擎。旧客户端未提交新字段不得重置引擎。
- 使用 skills/list 在目标 cwd 探测 Codex 技能。目录缓存按引擎、机器、Agent、工作区与项目分离，选择时传递可核验的技能标识。保留现有 Pi 命令行为。
- 标题和建议各自遵循原工作区工具模型、Agent 开关及用户改名保护。后台调用失败走现有兜底，不延长或改写主任务终态。原有 UI 实时更新使用 REST 首屏及 WS 增量，新增载荷以实际 hub 帧测试。

## 7. 发布与回退

按父 PRD 阶段推进。P1 在模拟后端验证领取保护，P2–P3 在隔离环境验证执行和恢复，P4 完成工具凭据迁移，P5–P6 验证客户端，P7 最后开放闲时调度。任何阶段失败都先停止对应新增入口，处理在途任务并保留 outbox、会话和事件。已有新数据时优先回退功能开关，不能直接删除字段或丢弃历史。

协议探测覆盖模拟模型完成、中断、steer 被接受、重启续接及空线程异常。真实模型与 MCP 双客户端联调、数据库迁移、三端端到端、旧协议及独立评审仍属于实施验收，当前未执行。
