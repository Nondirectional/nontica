# Multica 守护进程 / 运行时 / 智能体驱动机制调研报告

> 只读调研，未修改任何文件。行号引用来自当前工作副本。

## 1. daemon 是什么

`multica` 是单二进制 CLI + 守护进程（`server/cmd/multica/cmd_daemon.go`）。安装：`brew install multica-ai/tap/multica` / `make build` / `multica setup`。启动：`multica daemon start [--foreground] [--profile <n>]`。

**身份**：机器级 UUID 存在 `~/.multica/daemon.id`，跨 profile 共享（`server/internal/daemon/identity.go`），因此同一台机器上的 Desktop 守护进程与 CLI 守护进程注册成同一 runtime；`device_name` 默认 hostname。**没有配对码流程**——走 `multica login` 浏览器 OAuth 换 90 天 PAT(`mul_`)，headless 用 `--token`；daemon 另持有运行时级 `mdt_` token，Cloud 节点用 `mcn_`。服务端 `agent_runtime` 行是 (机器, provider) 组合，按 workspace 各注册一条（`apps/docs/content/docs/daemon-runtimes.zh.mdx`）。

**WebSocket**：`ws(s)://<server>/api/daemon/ws?runtime_ids=a,b`，头带 `Authorization: Bearer`、`X-Client-Platform/Version/OS/Capabilities`（`server/internal/daemon/wakeup.go:539`、`~100-140`）。握手 10s、读上限 64MB、pongWait 60s、写超时 10s；重连 1s 起指数退避封顶 30s + ±20% 抖动，runtime 集合变化立即重连。心跳每 15s 每 runtime 一条 `daemon:heartbeat`（服务端 `daemonws/hub.go` 反向 ping）。断开即恢复 30s HTTP 轮询；健康 WS 时 claim 轮询拉长到 ~2m40s。

**多 profile**：各自 config/state/health port（默认 19514，被占用则回退 loopback 并写 `daemon.port`）/workspaces root。**autostart** 只由 `daemon autostart enable` 注册（LaunchAgent / systemd user unit / XDG / Windows Run 项），注册命令是 `daemon start --foreground`。**日志**：`daemon.log`（+`daemon.err.log`、`daemon.pid`），轮转 20MB×5/30d，`daemon logs` 先打印解析出的绝对路径。另有「跟随被替换的二进制重启」与 GitHub 自更新（busy 时排队），agent CLI 升级只重探版本、不重启。

## 2. WebSocket 协议（`server/pkg/protocol` + `internal/daemonws`）

信封固定两字段：

```json
{"type": "daemon:task_available", "payload": { ... }}
```

| 方向 | 类型 | 字段要点 |
|---|---|---|
| S→D | `daemon:task_available` | `runtime_id`, `task_id?` — **无任务内容**，纯唤醒 |
| S→D | `daemon:task_supplement_available` | `runtime_id`, `task_id`（插话可领） |
| S→D | `daemon:pending_work` | `runtime_id`, `kind`(model_list/local_skills/environment_command) |
| S→D | `daemon:runtime_profiles_changed` / `workspaces_changed` | 仅提示重新拉取 |
| S→D | `daemon:heartbeat_ack` | `status`, `server_capabilities[]`, `pending_update/model_list/local_skills`, `runtime_gone` |
| S→D | `daemon:rpc_response` | `request_id`, `status`(HTTP 语义), `body`/`error` |
| D→S | `daemon:heartbeat` | `runtime_id`, `supports_batch_import`, `supports_queued_update` |
| D→S | `daemon:rpc_request` | `request_id`, `method`(如 `tasks.claim`), `body`, `timeout_ms` |

关键设计：**任务不下推**。WS 只送"有活"的唤醒，daemon 反手用 `POST /api/daemon/tasks/claim`（或 WS RPC `tasks.claim`）批量领，请求 `{daemon_id, runtime_ids[], max_tasks, force_recheck_ids[]}`，一次最多 32 条。取消**也不推送**：daemon 每 5s 轮询 `GET /api/daemon/tasks/{id}/status`（`daemon.go:6028`），重连时用 reconcile 广播立刻补一次。RPC 还有一条硬规则：帧已发出但连接断开 → 返回 `errWSRPCUncertain`，**禁止** HTTP 兜底重领（`wsrpc.go`），否则双领。

文字时序（issue 分配给 agent → in_review）：

```
用户分配给 agent
  └ server: 插 agent_task_queue(queued) + 发 task:queued
      └ hub.NotifyTaskAvailable(runtime)
          └ daemon: 被唤醒 → batch claim (dispatched, 记 dispatched_at 代际)
              └ execenv.Prepare 建 workdir(可能 worktree) → POST /start 带 capabilities(→running)
                  └ 拉起 CLI 子进程; 流式 messages / progress / usage 上报
                      └ 结束: POST /complete 或 /fail（终态回调落盘重放）
                          └ server: task 终态 + task:completed + 评论 reconcile + 唤醒 follow-up
                              └ agent 在 brief 指示下执行 `multica issue status <id> in_review`
```

注意：**run 结束不会自动把 issue 挪到 in_review**。这是 brief 里写死的规则，由 agent 自己调 CLI（`execenv/runtime_config_sections.go:739`："你交付了 issue 要求的东西、等待验收 → `in_review`；`done` 留给人类"）。

## 3. 一次 run 的执行细节

- **目录**：`~/multica_workspaces/<ws>/issue-<slug>-<id尾>/`，含 `output/`、`logs/`、`.gc_meta.json`、`.task_owner`、`.task_lock`（flock 判活）。worktree 模式下 workdir 是一次性 `git worktree`，分支名形如 `agent/j/mul-6881`，隐藏 ref 记录分支归属（`execenv/local_worktree.go`）。GC：issue done/cancelled 24h 全删、完成任务 14d、无 meta 孤儿 72h、产物目录 12h、`.repos` 30d，重型 `git gc` 只在空闲时跑。
- **仓库**：`.repos/` 裸克隆共享对象库，任务用 worktree 挂载；agent 按需 `multica repo checkout <url>`。
- **环境变量**（`daemon.go:186`）：`MULTICA_TOKEN`(任务级 `mat_`)、`MULTICA_TASK_ID/WORKSPACE_ID/AGENT_ID/AGENT_NAME`、`MULTICA_SERVER_URL`、`MULTICA_DAEMON_PORT`、`MULTICA_TASK_SLOT`、任务私有 `TMPDIR/TMP/TEMP`（Windows 例外，避免 MSYS `/tmp` 被删）。
- **配置注入**：system prompt/brief 写成 workdir 里的 `CLAUDE.md` / `AGENTS.md` / `CODEBUDDY.md` / `QWEN.md`（`execenv/runtime_config.go:InjectRuntimeConfig`），只有少数 provider 用 inline `SystemPrompt`；model/thinking level 走 CLI flag；Claude 固定 `--permission-mode bypassPermissions --disallowedTools AskUserQuestion`。
- **子进程**：提示词走 **stdin**（避免 argv 被 shell 重切词），stdout 逐行解析。Claude：`-p --output-format stream-json --input-format stream-json --verbose --include-partial-messages`；Codex：`app-server --listen stdio://`（JSON-RPC，非 headless）；OpenCode：`run --format json --dangerously-skip-permissions --dir`；Pi：`-p --mode json`（插话时换 `--mode rpc`）；Cursor：`-p --output-format stream-json --yolo --workspace`。
- **解析**：各 backend 把输出行转成 `agent.Message{Type: text|thinking|tool-use|tool-result|status|error, Tool, CallID, Input, Output}`，daemon 批量 `ReportTaskMessages`（`seq` 单调，`output_truncated` 是三态：缺省=未知）。
- **超时/取消**：`--agent-timeout`（默认 0=不限）+ idle watchdog 2h + tool watchdog + Codex 语义静止超时；取消 = ctx cancel → 进程组 `SIGTERM` → 宽限 → `SIGKILL`（`pkg/agent/claude_process.go:165`、`internal/daemon/processtree`，Windows 用 Job Object）。
- **产物**：分支 + worktree 就是交付物（diff 用 `git diff base..branch`）；PR 由 agent 自己 `gh` 创建，协议里 `TaskCompletedPayload.pr_url` 回传，链接关联主要靠 GitHub 集成的 `pull_request:linked` 事件。

## 4. pkg/agent 的 provider 抽象

```go
type Backend interface {
    Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error)
}
type Session struct {
    Messages <-chan Message; Result <-chan Result
    Supplement func(ctx, text) error; SupplementReady func() bool
    ToolActivity func() (int32, time.Duration); TerminalObserved func() bool
}
```

`ExecOptions` 巨大且以注释为契约（Cwd/Model/SystemPrompt/ResumeSessionID/TaskToken/McpConfig/ThinkingLevel/IdleWatchdogTimeout…）。`SupportedTypes` 恰好 31 项（`agent.go:443`）。代表差异：

| Provider | 启动 | 输出协议 | 会话恢复 | 插话 |
|---|---|---|---|---|
| Claude Code | `-p --input/output-format stream-json` | 官方 stream-json，含 partial | `--resume` | ✓(≥2.1.110，hook 注入) |
| Codex | `app-server --listen stdio://` | JSON-RPC（initialize/thread/turn） | `thread/resume` | ✓(≥0.100.0) |
| Cursor Agent | `-p --output-format stream-json --yolo` | stream-json | `--resume` | ✓(≥2026.10.14) |
| Pi | `-p --mode json`（插话→`--mode rpc`） | JSON 行 | `--session <file>`（**文件路径**，绑机器） | ✓(≥1.4.0) |
| OpenCode | `run --format json` | JSON 行 | ✓ | ✗ |

`resumeRejectionUndetectable`（`agent.go:500`）显式列出"分不清拒绝续接还是普通失败"的 backend（cursor/opencode/copilot…），fail-closed。

## 5. 失败分类、重试、结算、用量

- **分类**（`pkg/taskfailure/failure.go`）：平台侧 `queued_expired / runtime_offline / runtime_recovery / timeout / cleanup_unconfirmed / api_invalid_request / skill_bundle_unavailable / environment_prepare_failed / local_directory_missing`…；agent 侧统一 `agent_error.*` 前缀（provider_auth/quota/capacity/5xx/network、process_failure、empty_output、context_overflow、model_not_found、missing_executable、unknown），`IsAgentError()` 靠前缀而非枚举。`Classify`（`classify.go:124`）是**子串+正则**分类器，HTTP 码带字母数字边界（避免 hex id 里的 `429` 误判）。
- **重试**（`internal/service/task.go:5806`）：白名单只有 `runtime_offline / runtime_recovery / timeout / codex_semantic_inactivity / provider_network / skill_bundle_unavailable`；还需 `attempt < max_attempts`、非 autopilot/triage、有 issue/chat/doc。`provider_network` 上限抬到 3；`runtime_offline` 的重试以 `deferred + fire_at` 落地，等健康心跳再提升。
- **结算**：终态回调先写 `<workspacesRoot>/.pending-terminal-reports/v1` 的持久队列（`terminal_report_queue.go`），按调度重试 → 服务端 2xx 后 ack 删除；4xx 永久拒绝进 quarantine。daemon 重启会 replay。
- **用量**：`ReportTaskUsage{usage[], snapshot}`（`handler/daemon.go:5693`）按 `(task, provider, model)` upsert；`snapshot=true` 是运行中累计快照，**只覆盖不计量**，只有终态才 `RecordLLMUsage`；`TokenUsage{input/output/cache_read/cache_write/cost_usd_ticks}`，`cost_usd_ticks` 是 provider 自报的 1e-10 USD 定点（打不平按 token×单价重算的折扣规则）。成功后只广播 `task:usage` 做缓存失效，不广播数值。

## 6. cloudruntime vs qoderruntime

- `internal/cloudruntime/client.go`：出站 HTTP 客户端 + `handler/cloud_runtime.go` 反代到**独立的 multica-cloud Fleet/Gateway**（`/api/v1/nodes` provision/terminate/status/reboot）。云主机上跑的还是**同一个 daemon**，只是用节点级 `mcn_` PAT。定位是"机器供给层"，不是新协议。
- `internal/qoderruntime/bridge.go`：服务端内嵌的**托管 daemon**（`DaemonID = "qoder-managed-<ws>"`），用**完全相同的 claim/start/complete HTTP 协议**领任务，然后在 Qoder Cloud 建远程 session、轮询、续接、交付；provider 名 `qoder_cloud`，并发上限 10，带 journal 与 GitHub App 短时 token。
- 差别只在"谁执行"：本地 daemon 在用户机器上跑用户自己的 CLI；两者共享任务协议与状态机。

## 7. Skills 与远程 MCP

- **skillbundle**（`pkg/skillbundle/hash.go`）：`Skill{ID, Source(workspace|builtin|plugin), Name, Description, Content, Files[]}` → `Manifest{Hash, SizeBytes, FileCount, Files[{Path,SHA256,Size}]}`，hash 对 v1+元数据+按路径排序的文件做 sha256。claim 只带 ref/hash，daemon 用 `ResolveTaskSkillBundles` 下载（带 TransferStats 计量），本地 `SkillBundleCache` 按 `(workspace, hash)` 落盘校验，再写进各 provider 原生目录（`.claude/skills/`、`$CODEX_HOME/skills/`…）。
- **remotemcp**：远程 MCP server 定义存在服务端；claim 下发 `remote_mcp_connections` + 一次性 `remote_mcp_daemon_token`；daemon 起 **本地 broker**（每连接一个 loopback HTTP server，256 calls / 8 并发 / 1MB 上限，`daemon/remote_mcp_broker.go`），对 CLI 表现为本地 MCP，凭据由 broker 用 daemon token 向服务端换取——**真实凭据永不进入 agent 环境**。`pkg/remotemcp` 提供 Discover/会话/OAuth 与 SSRF 防护（仅 public https + host allowlist）。

## 8. 从零重实现的建议

**协议最小集**：`register` → `heartbeat`(带能力位) → `claim`(批量、返回 dispatched_at 代际) → `start`(带 capabilities) → `messages/progress/usage` → `complete|fail`(+ `cancel-ack`)，外加一条 content-free WS 唤醒 + 30s 轮询兜底。两条经验：能力协商用**能力字符串**而非版本号（缺字段会让旧 daemon 静默降级成破坏性行为，`protocol/messages.go` 的注释讲得很清楚）；claim 的"已发送但结果未知"必须显式建模，不许跨传输重试。

**先支持**：Claude Code（stream-json 最规范）→ Codex（app-server）→ OpenCode（`run --format json` 最省事）；Pi/Cursor 次之，ACP 家族（Hermes/Kiro/Grok/Qoder）最后做，抽象成本高。

**必踩的坑**：① 进程组——`Setpgid`，`SIGTERM`→宽限→`SIGKILL` 打整组，否则孙进程继续写 stdout 造成 EPIPE 假死和僵尸；② 提示词走 stdin、**不要关 stdin**（stream-json 会话靠它续），否则 CLI 立刻退出；③ 日志/工具输出必须显式标注"是否被截断"（三态），否则前端把不完整当完整；④ 断线重连幂等：唤醒可丢可重、claim 有代际校验、终态回调先落盘再重试；⑤ 时钟——idle watchdog 必须用"清醒时钟"，排除主机睡眠，否则一觉醒来全量超时；⑥ 路径竞态——GC 与 prepare 之间要有进程内 active-root guard + 文件锁，且 workdir 名要带 id 随机尾段（前缀相同会误删兄弟任务）；⑦ workspace 为空必须拒绝启动，否则 CLI 回落到用户全局配置、操作串 workspace；⑧ 在 workspaces root 放 marker，让 CLI 在 env 被 sandbox 抹掉时 fail-closed 而不是用用户 PAT。