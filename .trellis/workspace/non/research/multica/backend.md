# Multica 后端（Go）设计与概念调研

## 1. 进程与入口

| 入口 | 作用 |
|---|---|
| `cmd/server` | 主 API/WS 进程。`main.go:328` 手工组装依赖（pgx pool、Redis、Bus、Hub、daemonHub、relay、scheduler），`router.go`（150KB）定义全部路由，`shutdown.go` 优雅关停 |
| `cmd/multica` | CLI（cobra），同时是**本地 daemon 宿主**（`cmd_daemon.go` 100KB），按域拆命令：issue/project/agent/skill/autopilot/inbox/runtime/workflow/doc/repo |
| `cmd/maintenance` | 独立维护端口与维护任务（`maintenance.NewServer`） |
| `cmd/qoder-runtime` | 云托管 `qoder_cloud` runtime 的桥接器（配置来自 `config.example.json`） |
| `cmd/migrate` | 迁移执行器（含并发索引、索引退役、重编号等专项测试） |

- Module：`github.com/multica-ai/multica/server`，`go 1.26.9`。
- 直接依赖：chi/v5、pgx/v5、go-redis/v9、gorilla/websocket、golang-jwt/v5、uuid+ulid、cobra、robfig/cron、prometheus、openai-go、aws-sdk（S3/SecretsManager）、resend、slack-go、goldmark。
- 代码生成：`sqlc.yaml` 两个 sql 块——开源 `pkg/db/queries/ → pkg/db/generated`，商业 `ee/projectfolder → ee/projectfolder/folderdb`（注释明示：开源包永不编译商业代码）。

## 2. 分层与依赖方向

规模信号：`internal/handler` 706 文件/28 万行，`service` 187/6 万，`daemon` 218/8.5 万，`realtime`/`daemonws`/`scheduler`/`inbox` 各数千行。

```
cmd/server ──▶ handler ──▶ service ──▶ pkg/db(generated, sqlc) ──▶ Postgres
                  │            │
                  │            ├─▶ events.Bus（进程内同步总线）
                  │            └─▶ realtime.Broadcaster / inbox
                  ├─▶ middleware(auth/daemon_auth/workspace/ratelimit)
                  └─▶ pkg/publicapi, internal/extension
```

- `internal/database` 只有 `redis.go`（连接工厂），DB 访问全在 sqlc 生成层；`dbreader` 做读写分离（replica 池、熔断、回退主库）。
- `dispatch` 仅 105 行，是**准入/跳过原因词表**（`dispatch/reason.go`），真正派发在 `service.TaskService`——刻意做成叶子包，让 service 与 handler 共用枚举不漂移。
- `issuestatus`（状态目录）、`issueworkflow`（项目工作流）、`issueguard/issueposition/issueproperty` 把 issue 的横切语义拆成小包。

**一次 HTTP 请求**：chi 全局中间件（RequestID→ClientMetadata→RequestLogger→metrics→Recoverer→PluginSurfaceHostBoundary→CSP→CORS）→ `middleware.Auth`（Bearer PAT/JWT 或 HttpOnly cookie+CSRF）→ `RequireWorkspaceMember/Role`（按 URL 参数）→ handler → service（事务 + 行锁）→ sqlc → `bus.Publish` → `cmd/server/listeners.go` 里注册的监听器 → `Hub.BroadcastToScope` 或 Redis relay → WS。

**一次 WS 事件**：`events.Event{Type,WorkspaceID,Actor,Payload,TaskID,ChatSessionOwnerID…}` → 出站前剥离内部字段（`listeners.go` 的 `internalOnlyPayloadKeys`，避免把 `prev_description` 全量广播给整个 workspace）→ 按 scope 路由（workspace / user / workspace_member / task / chat / daemon_runtime）→ Hub room 或 Redis Stream。

## 3. 数据模型

**191 张表，779 个迁移**（1558 个 up/down 文件；早期命名 001–010 可见演进：init→agent_config→task_context→runtime_loop→daemon_pairing→workspace_context→结构化 skills→验证码）。

核心实体（字段要点）：

| 实体 | 要点 |
|---|---|
| `user` / `workspace` / `member` | member 唯一 (workspace,user)，role ∈ owner/admin/member/**guest**（699 迁移）；`workspace_invitation`（041）pending/accepted/expired，7 天过期 |
| `project` | 归属 workspace，可挂 `workflow_id`、私有可见性、project_member |
| `issue` | `status TEXT`（存 issue_status.key）、priority、`assignee_type ∈ member/agent/squad` + assignee_id、parent_issue_id、`stage`、position(浮点排序)、metadata JSONB、duplicate_of |
| `issue_status`（332） | 每 workspace 一套：key/category/color/is_system/position；7 内置 key 即 category 规范值 |
| `issue_workflow`（573） | 命名工作流，`steps JSONB`（有序 + 每步 handler/instructions）、initial_status_key、is_default |
| `agent` / `agent_runtime` | agent 绑定 runtime、max_concurrent_tasks、visibility private/workspace；runtime 有 provider、daemon_id、status、last_seen_at、owner_id、shared_with |
| `agent_task_queue` | 执行单元（下文状态机） |
| `comment` / `attachment` / `issue_reaction` / `issue_subscriber` / `issue_unread` | 协作面 |
| `inbox_item` | recipient(member/agent)、type、severity、read/archived、snoozed_until |
| `autopilot` / `_trigger` / `_run` | 自动化三件套 |
| `skill` / `_version` / `_file`、`squad`/`squad_member`、`chat_session`/`chat_message` | 能力与协作 |
| `task_usage*`、`runtime_usage`、`client_usage_daily` | 用量（原始 + hourly/daily 汇总 + dirty 表） |
| `plugin_*`(20+)、`channel_*`、`vcs_*`/`github_*` | 扩展与集成 |

```
user ──< member >── workspace ──< project ──< issue >── issue_status(目录)
                        │                     │  └──< issue_workflow(可选)
                        ├──< agent >── agent_runtime
                        │       └──< agent_task_queue >── issue / chat_session / doc / autopilot_run
                        ├──< inbox_item(recipient=member|agent)
                        ├──< autopilot >── trigger / run
                        └──< squad >── squad_member
```

**建模约定**：早期表（001）有 FK；新表基本**不加外键**（workspace_id 视为应用层关系），理由是跨域删除、分片与回填自由，清理靠应用代码 + 可重跑 backfill（仓库有 10+ 个 `*backfill` 包）。代价是孤儿行，需要 invariant-check 迁移兜底。

## 4. 认证与多租户

- **登录**：邮箱验证码（`/auth/send-code`、`/auth/verify-code`，`verification_code` 表带 attempts，IP 限流 5/min）+ Google OAuth（`/auth/google`）。JWT HS256，HttpOnly cookie 或 Bearer；**滑动续期**：剩余寿命不足一半即重签，`sid` claim 绑定 CSRF，无服务端 session 表（`auth/session.go` 注释明确“简化换放弃撤销”）。
- **令牌家族**（`auth/jwt.go`）：`mul_` PAT（存 SHA-256，Redis 缓存 + last_used_at 节流）、`mdt_` daemon token（绑 workspace+daemon_id+过期）、`mat_` 任务级 token（服务端绑定 agent+task，并写 `X-Actor-Source: task_token`）、`mcn_` 云 PAT（转发 Cloud Fleet 校验）。
- **workspace 选择优先级**（`middleware/workspace.go`）：task-token 绑定 > context > `X-Workspace-Slug` > `?workspace_slug` > `X-Workspace-ID` > `?workspace_id`；task token 时忽略一切客户端选择，防横向扩权。
- **角色**：owner/admin/member/guest，路由级 `RequireWorkspaceRole`；guest 是受限 member（699）。
- **daemon**：CLI 登录后以用户凭据注册 runtime 并领取 `mdt_`；`daemon_pairing_session`（005，pending/approved/claimed/expired）仍在 schema 但当前代码已不走配对表，改为“注册 + 用户/令牌归属围栏”（`UpsertAgentRuntime` 的 owner fence，防同 workspace 成员抢占他人 runtime）。

## 5. Issue / Task 生命周期

**Issue 状态**：`issue.status` 存目录 key。7 内置 `backlog/todo/in_progress/in_review/blocked/done/cancelled` 映射 4 个生命周期类别 `unstarted/started/done/closed`；自定义状态只能继承 category 的通用行为，**不继承** review、parking、失败回收等特例（`issuestatus/issuestatus.go`）。

**stage vs workflow**：
- `stage` 是同一 parent 下子 issue 的**有序屏障组**：最低未完成 stage 全部终态才唤醒 parent（`migrations/123`）。
- `workflow` 是项目级流水线：项目可用 `workflow_id` 选一套状态顺序+交接人（agent/squad/member/project_lead/creator），进入某列即改 assignee 并按 instructions 起 run；`todo/done/cancelled` 必有，`backlog/blocked` 可选且位置固定。
- **没有服务端“提交评审”动作**：agent 自己执行 `multica issue status <id> in_review` 完成交付；服务端只做校验、workflow handoff、wakeup（`handler/issue.go:4483` 起）。这是“人和 agent 同一看板”的关键：状态机对人机是同一套写接口。

**Task 状态机**（`agent_task_queue`）：

```
queued ──claim──▶ dispatched ──start──▶ running ──▶ completed / failed
  │  └─ fire_at 未到 ─▶ deferred          └─ 本地目录被占 ─▶ waiting_local_directory
  └────────────────────── cancelled（任意非终态）
```

- claim：`pkg/db/queries/agent.sql:822 ClaimAgentTask`，`FOR UPDATE SKIP LOCKED`，条件含 runtime 在线且 `last_seen_at` 未过期、agent 当前绑定的 runtime 一致、**同一 (issue, agent) 无活跃任务**（chat 按 session、doc 按 doc、quick-create 按“四 FK 皆空”互斥）。
- 容量：`LockRuntimeClaimCapacity` 用 `pg_advisory_xact_lock(runtime_id||':runtime_claim_capacity')`，与 cap 更新串行（`runtime.sql:736`）。
- 租约/超时：`prepare_lease_expires_at`、`dispatched_at` CAS 防旧 handler 回滚新 claim；派发响应丢失则 `ReclaimStaleDispatchedTask*` **重投**而不是判失败；runtime 超时离线 → `FailTasksForOfflineRuntimes`（`failure_reason='runtime_offline'`），另有重连宽限。
- 重试（055）：`attempt/max_attempts`（默认 2，设 1 关闭）、`parent_task_id` 记录重试血缘、`failure_reason ∈ agent_error/timeout/runtime_offline/runtime_recovery/manual`，只有特定 reason 自动开子任务；`delegated` 失败会回收到协调者。
- 失败兜底：issue 卡在 `in_progress` 且无活跃 task → 自动退回 `todo`（`service/task.go:6680` 附近，仅对内置 in_progress 生效）。

## 6. 事件与实时

- `internal/events/bus.go`：**进程内同步** pub/sub，按 type 注册 + SubscribeAll 全局；listener panic 被 recover，一个坏监听器不拖垮其余。**不是 outbox**：没有事件表，Publish 在发布请求的 goroutine 上执行，因此监听器必须快；会外呼的插件 hook 被丢进 worker pool（router.go 注释明说“第三方服务器不能出现在建 issue 的关键路径上”）。真正的 outbox 只出现在需要至少一次跨系统投递的业务（`seat_capacity_outbox`）。
- 两套词汇：WS/内部用 `protocol` 的 `issue:created`；跨插件/唤醒的业务事实用 `pkg/eventcontract` 的 `issue.created`，`TaskEvent()` 把持久化状态翻译成公开事件。
- WS 协议：`GET /api/ws?workspace_id=|workspace_slug=`；连接后**首帧** `{"type":"auth","token":...}`；房间 = `scopeType:scopeID`，scope ∈ workspace/user/task/chat/workspace_member/daemon_runtime/wecom_outbound。workspace+user 连接即自动加入；task/chat 订阅需 `ScopeAuthorizer` 查库授权；支持 `subscribe/unsubscribe/ping`，60s pong 超时，入站 64KB 上限。
- 多节点：`realtime/redis_relay.go` + `sharded_stream_relay.go`。每个 scope 一条 Redis Stream，**0→1 订阅者时启动 reader、归零时停止**；默认 8 分片、MAXLEN 2000、启动回放 5 分钟、ULID event_id 去重 128 条；模式 `sharded|dual|legacy` 支持灰度双写。
- 私有性分层：chat 事件只给 creator；成员私有事件走 `workspace_member:ws:user`；私有项目事件按项目成员过滤。

## 7. 调度与自动化

- **scheduler**（`internal/scheduler/spec.go`）：把 `sys_cron_executions` 当分布式锁+审计表，唯一键 `(job_name, scope_kind, scope_id, plan_time)`，每个副本都 tick、赢者执行；JobSpec 声明 cadence、catch-up（`latest_only` / `every_plan`）、重试、stale-lease 抢占、心跳。已注册：usage 汇总、autopilot 定时派发、issue wakeup、child-done sweep、chat wakeup、plugin hook、search index 清理。
- **dispatch**：`service.TaskService.Enqueue*` 决定 run 落到哪个 runtime，用 `dispatch.ReasonCode` 返回稳定原因（queued/coalesced/deferred/steered/runtime_offline/agent_runtime_required/…）。设计要点：原因在**阻塞分支**产生并原样透传，不从错误字符串反推；code 可本地化且“枚举安全”（不泄露私有 agent 是否存在）。
- **autopilot**：`autopilot` + `trigger(kind=schedule|webhook|api)` + `run`；`execution_mode=create_issue|run_only`，`concurrency_policy=skip|queue|replace`；cron 由 scheduler 计算 next_run_at，webhook 走 `/api/webhooks/autopilots/{token}`（token 即凭证，workspace 从 trigger 行取，绝不读 header）。
- **squad**：`leader_id` 必须是 agent；handoff 模式 `leader`（一切回 leader 决策）或 `direct`（成员间 @ 交接，leader 只处理异常），direct 有固定护栏 3 轮 / 每日 20 次；leader 收到 briefing，且只有“issue 确实指派给该 squad”时才拥有 parent 状态权（`handler/daemon.go:3370` 注释解释为何不能放宽）。
- **wakeup**：issue_wakeup/chat_wakeup 是“条件订阅”（等待某 issue done/in_review/blocked 或字段变化），由 scheduler 周期求值后并入被唤醒 run 的输入。

## 8. 集成与扩展

- `internal/integrations/{slack,lark,dingtalk,wecom,weixin,telegram,vcs,composio,ghsnapshot,channel}`：每渠道独立子包，覆盖安装、用户绑定、inbound 去重、outbound、卡片、typing/已读气泡；`channel_*` 表是通用化后的统一层。
- `internal/connectedapps`：Composio + Remote MCP 的“外部应用”目录、策略、配额、token 网关（`/api/apps/mcp`，用任务级 token 而非会话）。
- `pkg/publicapi/v1`：稳定 v1 契约 = `Operations` 能力账本（method/path/credential/scope/risk/audit/rate-limit）+ 内嵌 `openapi.yaml`，测试强制两者一致；BasePath `/v1`，目前由 Plugin API 消费。
- `pkg/plugincontract`：manifest/bundle/capabilities；`plugin_*` 表 + hook 调度 + secretbox 加密 + surface token。
- `internal/extension`：商业包从 `init()` 注册 workspace 路由与“项目事件”类型，开源构建不链接即完全无副作用。

## 9. 值得借鉴的设计决策与坑

1. **无外键**：换来删除/回填/分片自由，代价是孤儿行与“必须记得清理”。落地时配套：invariant-check 迁移、可重跑 backfill、应用层级联。
2. **并发索引规范**：新表先建表（不带内联 PK）→ 单独迁移 `CREATE UNIQUE INDEX CONCURRENTLY` → 再迁移 `ADD PRIMARY KEY USING INDEX`（332/333/334、573/574/575）。`CREATE INDEX CONCURRENTLY` 必须独占一个迁移。
3. **行锁顺序与锁型**：claim 取 agent 行 → runtime advisory lock，避免与 teardown（runtime 行 → agent 行）形成环；`LockAgentRuntimeForClaimDelivery` 用 `FOR NO KEY UPDATE` 而非 `FOR UPDATE`，因为任务插入会对 runtime 取 `FOR KEY SHARE`，否则死锁（代码注释记录了 MUL-9501 事故）。
4. **状态词表与原因词表分离**：状态是持久化事实，reason 是决策解释；两者都不从人类可读字符串反推。
5. **capability 握手而非版本号**：daemon 用 `X-Client-Capabilities`（rpc-v1、claim-poll-hints-v1、local-worktree-v1…）声明能力，因为“老 daemon 会静默跳过字段并在原地执行”。
6. **至少一次 + 幂等**：实时用 Redis Stream 回放 + event_id 去重；插件 hook、webhook 投递各自有 attempts/next_retry_at。
7. **反面教材**：779 个迁移、191 张表、一张 task 表承载 issue/chat/doc/quick-create/autopilot 五种来源，是长期演进叠加的结果，不要照抄。

## 10. 从零重实现的建议

**MVP 必须有**：`user / workspace / member(role) / project / issue / issue_status(先固定 7 个内置) / comment / agent / agent_runtime / task / inbox(最简) / PAT + daemon token / events + WS`。纵向流程：登录 → 建 workspace/project → 建 issue → 指派 agent → task `queued` → daemon claim → `running` → `completed` → issue 状态流转（`in_progress → in_review → done`）。

**可以后置**：workflow 与 stage、squad、autopilot、chat/doc 两种新任务来源、plugin/publicapi、多渠道集成、用量计量、guest 与私有项目、云 runtime、Redis 多节点 relay（单节点先用内存 Hub）。

**顺序建议**：先做“单 workspace、单 runtime、单 agent、只有 issue 来源”的纵向切片，把状态机 + claim 的并发正确性（串行化、租约、重投、失败原因）打磨好；再抽象多租户 header 与多来源任务。Multica 的复杂度绝大部分来自“后加的来源共用同一张 task 表”，这一点在自研时应当用显式的 `task_source` 抽象提前隔离。
