# Multica 全景调研总览

> 目的：为「从零重实现一个自己的 Multica（项目：nontica）」提供设计参考。
> 原始调研报告（更细，含 file:line）见同目录：`backend.md`、`daemon-runtime.md`、`frontend.md`、`product-concepts.md`。
> 调研日期：2026-11-26；源码位置：`/home/non/multica`（commit aa1fa4b）。

## 1. Multica 是什么

- **定位**：开源的团队工作区——把任务派给「跑在你自己电脑上的 AI 编码 CLI 智能体」（Claude Code / Codex / Cursor…31 种），agent 像同事一样接手、边做边评论、做完交回 `in_review` 等人验收。可自托管，不绑厂商，不自带模型。
- **目标用户**：多人共用一批 agent、混用多种 CLI、要求代码与凭据不出本机、有定时/重复工作的小团队。
- **明确不做**：① 单人并行 agent + 每任务 diff 查看器/终端（worktree 工具的活）；② 供应商云沙箱 agent；③ 以规划为核心（无 sprint/cycle/roadmap）。
- **规模**：Go 非测试 ≈47.5 万行 + 测试 ≈58.8 万行；TS ≈45 万行；191 张表、779 个迁移；`internal/handler` 706 文件/28 万行；ApiClient 单文件 6.6k 行；`use-realtime-sync.ts` 2258 行。

## 2. 架构与技术栈

```
Web(Next.js 16)  Desktop(Electron)  Mobile(Expo)      ← 前端三端，共享 packages/views
        │ HTTPS + WebSocket
   Go 后端（Chi + sqlc + gorilla/websocket + Redis）  ← 记录与协调
        │ PostgreSQL 17
        │ WebSocket（只做"唤醒"，任务靠 HTTP claim 拉取）
   守护进程 daemon（multica CLI，跑在用户机器上）      ← 执行
        │ 拉起子进程
   Claude Code · Codex · Cursor · Pi · OpenCode …
```

| 层 | 技术 |
|---|---|
| Web | Next.js 16 App Router、React 19.2、TanStack Query 5、Zustand 5、zod 4、Base UI（shadcn base-nova）、Tailwind 4、i18next |
| Desktop | Electron + electron-vite，复用 views，内置 daemon |
| Mobile | Expo SDK 57 / React Native |
| 协同 | Hocuspocus + Yjs（仅 issue 描述与 doc 正文） |
| 后端 | Go 1.26、chi/v5、pgx/v5、sqlc、go-redis、cobra、robfig/cron、JWT HS256 |
| 数据库 | PostgreSQL 17（pgcrypto、pg_trgm） |

Monorepo：pnpm workspace + turbo；包边界 `views -> core + ui`（core 与 ui 互不依赖）；共享包**导出裸 TS**由消费方 `transpilePackages`；`packages/ee` 仅一个功能（project-folders），`go build -tags oss` 可剔除。

## 3. 核心概念词典

| 概念 | 要点 |
|---|---|
| workspace | 最上层隔离边界，有 slug（不可改）、任务前缀（可改）、上下文（注入所有 agent） |
| member / role | owner / admin / member / guest（guest 只见被分享的项目，不能跑 agent） |
| project | 组织 issue；可绑仓库/本地目录资源、可见性、workflow |
| issue | 工作基本单位 `MUL-123`；7 内置状态 backlog/todo/in_progress/in_review/blocked/done/cancelled → 4 类别 unstarted/started/done/closed；负责人多态 `assignee_type ∈ member/agent/squad`；父子 + stage、阻塞、自定义属性、产物、PR、唤醒 |
| agent | 可复用配置：指令、skills、runtime + 模型 + 思考强度、Access、并发上限(默认 6)、env、MCP；**不是常驻进程** |
| runtime / daemon | 一台机器 × 一个工具 = 一条 runtime；心跳 15s，失联约 3min 判离线 |
| run（task） | 一次执行，8 态：deferred / queued / dispatched / waiting_local_directory / running / completed / failed / cancelled；**run 完成 ≠ 任务完成** |
| comment / activity | 评论是触发面（@agent = 一次 run）；时间线交织评论与 agent run |
| inbox | 成员通知中心，按任务聚合成行；"别人的任务默认仅关键更新"；snooze 1h/3h/1d/3d/1w；2000 条上限 |
| chat | 与 agent 的完全私聊，每条消息一轮 run，不自动建任务 |
| squad | 1 名 agent leader + 成员（agent/人）；分配后只唤醒 leader；模式 leader / direct（3 轮往返、24h 20 次护栏） |
| skill | `SKILL.md` + 支持文件（≤1MiB、≤512 文件 ≤8MiB），挂给多个 agent，按 provider 写入 `.claude/skills/`、`$CODEX_HOME/skills/` 等 |
| autopilot | Runbook + 执行方 + 触发器（cron / webhook）+ 模式 `create_issue | run_only`；并发策略 skip/queue/replace；7 天 ≥50 次且失败率 ≥90% 自动暂停 |
| channel | 飞书/Slack/钉钉/企微/Telegram/微信；一个 Bot 绑一个 agent |
| usage | token × 价目表估算费用，`cost_usd_ticks` 为 1e-10 USD 定点 |

## 4. 一次运行的完整链路（最重要的流程）

```
用户把 issue 分配给 agent（或在评论 @agent / chat / autopilot）
  → 服务端校验 Access → agent_task_queue 插入 queued（同一 issue+agent 有活跃任务则跳过）
  → WS 只给 daemon 发 content-free 唤醒 daemon:task_available{runtime_id, task_id?}
  → daemon 批量 claim（POST /api/daemon/tasks/claim，一次 ≤32；SQL: FOR UPDATE SKIP LOCKED + advisory lock 控并发）
      → dispatched（记 dispatched_at 代际，防旧回调回滚新 claim）
  → execenv.Prepare：~/multica_workspaces/<ws>/issue-<slug>-<id尾>/（可为一次性 git worktree，分支 agent/j/mul-6881）
      → 把 brief/system prompt 写成 workdir 里的 CLAUDE.md / AGENTS.md；注入 skills、MCP broker
      → POST /start → running
  → 拉起 CLI 子进程：提示词走 stdin；stdout 逐行解析为 agent.Message{text|thinking|tool-use|tool-result|status|error}
      环境变量 MULTICA_TOKEN(任务级 mat_)、MULTICA_TASK_ID/WORKSPACE_ID/AGENT_ID、MULTICA_SERVER_URL
  → 流式上报 messages / progress / usage（seq 单调，output_truncated 三态）
  → 结束：POST /complete 或 /fail（终态回调先落盘 .pending-terminal-reports 再重放）
  → 服务端：task 终态 + 事件 task:completed + 唤醒 follow-up
  → agent 自己用 CLI 执行 `multica issue status <id> in_review`（brief 规定：交付→in_review，done 留给人）
```

- **run 结束不会自动改 issue 状态**——人和 agent 共用同一套写接口，这是"人机同看板"的关键。
- 失败：平台侧原因（runtime_offline / queued_expired / runtime_recovery / timeout / environment_prepare_failed / local_directory_missing / agent_blocked / api_invalid_request…）+ 工具侧 `agent_error.*`（provider_auth/quota/capacity/5xx/network、context_overflow、process_failure、missing_executable…）；自动重试白名单：runtime_offline / runtime_recovery / timeout / codex_semantic_inactivity / provider_network(≤3) / skill_bundle_unavailable，默认最多 2 次；失败且无活跃任务 → issue 从 in_progress 退回 todo。
- 超时：dispatched 5min；running 无固定上限，靠心跳（15s）判活，重连宽限 `MULTICA_RUNTIME_RECONNECT_GRACE` 默认 3h。
- 取消：不推送，daemon 每 5s 轮询 task status；ctx cancel → 进程组 SIGTERM → 宽限 → SIGKILL。
- 安全边界 = 跑 daemon 的 OS 用户：**不提供文件系统沙箱**（Codex `danger-full-access`、Claude `--permission-mode bypassPermissions`），隔离靠专用用户/容器/VM；每次 run 独立 workdir、独立 `CODEX_HOME`、任务级 token。

## 5. 后端设计要点（`server/`）

- 入口：`cmd/server`（API/WS 主进程，手工组装依赖）、`cmd/multica`（CLI + daemon 宿主）、`cmd/maintenance`、`cmd/qoder-runtime`、`cmd/migrate`。
- 分层：`handler → service → pkg/db(sqlc) → Postgres`；`events.Bus` 是**进程内同步** pub/sub（不是 outbox，监听器必须快，外呼进 worker pool）；`dispatch` 只是原因词表叶子包。
- 认证：邮箱验证码 + Google OAuth；JWT HS256 滑动续期，无服务端 session 表；令牌家族 `mul_` PAT / `mdt_` daemon / `mat_` 任务级 / `mcn_` 云 PAT。
- workspace 选择优先级：task-token 绑定 > context > `X-Workspace-Slug` > `?workspace_slug` > `X-Workspace-ID`；task token 时忽略客户端选择（防横向扩权）。
- claim 并发：`ClaimAgentTask`（`FOR UPDATE SKIP LOCKED`，条件含 runtime 在线、agent 绑定 runtime 一致、同一 (issue,agent) 无活跃任务）；容量用 `pg_advisory_xact_lock(runtime_id||':runtime_claim_capacity')`。
- 实时：WS `GET /api/ws?workspace_id=`，首帧 `{"type":"auth","token"}`；房间 = `scopeType:scopeID`（workspace/user/task/chat/workspace_member/daemon_runtime）；多节点用 Redis Stream relay（每 scope 一条 stream，ULID event_id 去重）。
- scheduler：`sys_cron_executions` 当分布式锁 + 审计表，每副本都 tick、赢者执行。
- 集成：`internal/integrations/{slack,lark,dingtalk,wecom,weixin,telegram,vcs,composio…}`；`pkg/publicapi/v1` 稳定契约 + 内嵌 openapi.yaml；`pkg/plugincontract` 插件机制。
- 约定：**不加外键**（应用层级联 + backfill）；并发索引独占迁移 + `ADD PRIMARY KEY USING INDEX`；行锁顺序 agent → runtime（FOR NO KEY UPDATE，MUL-9501 死锁事故）；状态词表与原因词表分离；daemon 用 `X-Client-Capabilities` 能力字符串而非版本号。

## 6. daemon / provider 适配要点（`pkg/agent`、`pkg/protocol`）

- WS：`wss://<server>/api/daemon/ws?runtime_ids=a,b`，信封 `{"type":"daemon:…","payload":{…}}`；S→D：task_available / task_supplement_available（插话）/ pending_work / runtime_profiles_changed / heartbeat_ack / rpc_response；D→S：heartbeat / rpc_request。
- 硬规则：claim 帧已发出但连接断开 → `errWSRPCUncertain`，**禁止** HTTP 兜底重领（防双领）。
- Backend 接口：`Execute(ctx, prompt, opts ExecOptions) (*Session, error)`，`Session{Messages <-chan Message; Result <-chan Result; Supplement; SupplementReady; ToolActivity; TerminalObserved}`。
- 启动参数差异：Claude `-p --output-format stream-json --input-format stream-json --verbose --include-partial-messages`；Codex `app-server --listen stdio://`（JSON-RPC）；OpenCode `run --format json --dangerously-skip-permissions`；Pi `-p --mode json`（插话 `--mode rpc`）；Cursor `-p --output-format stream-json --yolo`。
- 31 个 provider 中插话仅 8 款（Antigravity/Claude/Codex/Cursor/Grok/Hermes/Kiro/Pi）；不支持 Gemini CLI。
- Skills：`skillbundle` 按 hash 下发，daemon 本地缓存后写进 provider 原生目录；远程 MCP 走本地 broker，真实凭据不进 agent 环境。

## 7. 前端设计要点（`apps/`、`packages/`）

- `packages/core`：无 UI 逻辑（ApiClient、zod schema、Query hooks、Zustand stores、realtime、paths、i18n）；`parseWithFallback`——契约漂移只 warn 不白屏；query key 带 `wsId`，前缀 key 用于 invalidate；QueryClient `staleTime: Infinity`，新鲜度交给 WS；~50-60 个 store，只有 auth/workspace store 可直接调 `api.*`。
- WS 客户端：token 不进 URL，首帧 auth；重连指数退避 1s→30s；`use-realtime-sync.ts` 是"事件 → 缓存"的唯一中枢（~90 种事件，patch 优先、invalidate 兜底，重连全量失效）。
- `packages/views`：`IssueSurface` 五种模式 board/list/table/swimlane/gantt；issue 详情 = 左栏描述 + 时间线（评论与 agent run 交织、虚拟化）+ 右栏区块（properties / execution_log / parent / pull_requests…可排序隐藏）。
- `packages/ui`：Base UI 原语、`--text-*` 角色化排版 token、统一 motion 常量、自绘图标（无图标库）。
- `apps/web`：Next 16 `proxy.ts`（locale、旧 URL 迁移、`/api` `/ws` `/v1` 反代到 Go）；`[workspaceSlug]/layout.tsx` 做 `setCurrentWorkspace`。
- `apps/desktop`：单 router 只挂载 active tab（共享 store + memento）；`daemon-manager` 拉起内置 CLI；electron-updater。
- `apps/collab`：Hocuspocus/Yjs 仅 doc 与 issue 描述；Go 签 HMAC ticket；单副本。
- 工程化：ESLint 边界规则（core 禁 `process.env`/Web Storage/UI 库；views 禁定义 store）、knip、vitest、playwright、8 种语言 i18n。

## 8. 值得继承的理念（从报告提炼）

1. 执行留在用户机器（daemon + 自带 CLI 订阅），平台只做记录与协调。
2. issue 是唯一记录系统，run 是独立生命周期对象；多触发面收敛到同一执行路径。
3. 人机交接契约：agent 交付停 `in_review`，`done` 归人；人和 agent 共用同一套写接口（CLI）。
4. 权限三轴：工作区角色 × agent Access × 项目可见性（私有项目要求触发者与 agent owner 都在名单）。
5. inbox "仅关键更新 + 延后" 作为注意力预算，而非全量活动流。
6. 能力声明字符串而非版本号；"已发送但结果未知"显式建模；终态回调先落盘再重试。
7. `parseWithFallback` + wsId 作用域 query key + 集中式事件→缓存映射。

## 9. 值得重新思考的点

1. 安全模型把沙箱责任完全外推（无 fs 隔离 + bypassPermissions + `custom_env` 明文存服务端）→ 新系统应默认容器化/专用用户运行。
2. 概念拥挤：squad / workflow / wakeup / autopilot / quick-action / channel 六套触发或编排语义重叠 → 可合并为统一 trigger + policy。
3. 状态机过重（7 内置态 + 自定义态 + workflow 列 + 分类）→ 更小核心态 + 标签化阶段。
4. run 的 8 态、3h 重连宽限、多种重试上限是运维复杂度来源 → 先把事件溯源/可观测性做进去。
5. 一张 task 表承载 issue/chat/doc/quick-create/autopilot 五种来源 → 自研时用显式 `task_source` 抽象提前隔离。
6. 779 个迁移、191 张表是长期叠加结果，不要照抄。

## 10. MVP 建议切片

**必须有（纵向切片）**：`user / workspace / member(role) / project / issue / issue_status(固定 7 个) / comment / agent / agent_runtime / task / inbox(最简) / PAT + daemon token / events + WS`。
流程：登录 → 建 workspace/project → 建 issue → 指派 agent → task queued → daemon claim → running → completed → issue `in_progress → in_review → done`（agent 用 CLI 改状态）。

**应该有**：skills、squad、autopilot(cron)、workflow 交接、用量统计、私有项目、PR 关联、chat。

**可后置**：6 个 IM 渠道、25 种唤醒事件、甘特/泳道/表格、协同编辑、EE 目录、云 runtime、移动端、桌面端；provider 先做 Claude Code → Codex → OpenCode（Pi/Cursor 次之，ACP 家族最后）。

**daemon 协议最小集**：`register → heartbeat(能力位) → claim(批量 + 代际) → start(capabilities) → messages/progress/usage → complete|fail(+cancel-ack)` + content-free WS 唤醒 + 30s 轮询兜底。

**daemon 必踩坑**：进程组 `Setpgid` + SIGTERM→SIGKILL 整组；提示词走 stdin 且不关 stdin；日志截断三态标注；断线重连幂等；idle watchdog 用清醒时钟（排除主机睡眠）；GC 与 prepare 的路径竞态（active-root guard + 文件锁 + 随机尾段）；workspace 为空拒绝启动；workspaces root 放 marker 让 CLI fail-closed。

**前端 MVP 页面**：`/login`、`/{ws}/inbox`、`/{ws}/issues`（list + board）、`/{ws}/issues/[id]`（描述 + 时间线 + 右栏 properties/execution_log）、`/{ws}/projects`、`/{ws}/agents`、`/{ws}/runtimes`、`/{ws}/settings`；第二阶段 `/{ws}/chat`、`/{ws}/usage`。
