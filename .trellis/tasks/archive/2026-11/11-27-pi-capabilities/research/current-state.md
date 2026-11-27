# nontica 现状取证报告：agent 指令 / skills / 上下文文件 / MCP 支持

> 只读调查，2026-11-27。所有行号基于 main 分支当前工作区。
> 目的：为「让 agent 不再是裸 pi，支持 agent 指令（system prompt）、skills、上下文文件、MCP 配置」做规划前取证。

---

## 1. agent 数据模型与全链路

**结论**：`agent` 表只有 6 个业务字段（name/provider/model/thinking_level/runtime_id/max_concurrent_tasks），没有任何指令、skills、context、MCP 相关列。claim 响应里 daemon 只能拿到 task 字段 + 从 agent 合并出的 model/thinking_level，没有 agent 原始行。pi 启动参数固定为 `--mode rpc --no-extensions [--session|--no-session] [--model] [--thinking]`，无任何指令注入通道。

### 1.1 agent 表字段（pkg/db/migrations/001_init.up.sql:13-22）

```sql
CREATE TABLE agent (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT 'pi' CHECK (provider IN ('pi')),
    model TEXT,
    thinking_level TEXT,
    runtime_id UUID,                       -- bound runtime; NULL = any online runtime
    max_concurrent_tasks INT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

无外键（全库约定，见文件头注释 :1-10）；完整性由应用层保证。

### 1.2 全部 agent 查询（pkg/db/queries/agent.sql）

| 查询 | 行号 | 说明 |
|---|---|---|
| `CreateAgent :one` | :4-7 | INSERT (name, provider, model, thinking_level, runtime_id, max_concurrent_tasks) RETURNING * |
| `GetAgent :one` | :9-10 | by id |
| `GetAgentByName :one` | :12-13 | `ORDER BY created_at ASC LIMIT 1`（default agent 解析用） |
| `ListAgents :many` | :15-16 | `ORDER BY created_at DESC` |
| `UpdateAgent :one` | :18-25 | **已存在**，`COALESCE(sqlc.narg(...))` 部分更新 name/model/thinking_level/runtime_id/max_concurrent_tasks + `updated_at = now()` |

注意：`UpdateAgent` 只有 SQL 层定义，**无任何 Go 调用方**（grep 'UpdateAgent' 仅命中 generated 与 agent.sql 本身）——HTTP/CLI 均未暴露 update。

### 1.3 生成结构体（pkg/db/generated/models.go:11-21）

```go
type Agent struct {
    ID                 pgtype.UUID
    Name               string
    Provider           string
    Model              pgtype.Text
    ThinkingLevel      pgtype.Text
    RuntimeID          pgtype.UUID
    MaxConcurrentTasks int32
    CreatedAt          pgtype.Timestamptz
    UpdatedAt          pgtype.Timestamptz
}
```

CRUD 参数结构见 pkg/db/generated/agent.sql.go：
- `CreateAgentParams`（:17-24）：Name string / Provider string / Model, ThinkingLevel pgtype.Text / RuntimeID pgtype.UUID / MaxConcurrentTasks int32
- `UpdateAgentParams`（:152-160 附近）：全部 pgtype（narg 映射），含 ID

### 1.4 协议消息：claim 响应里 daemon 能拿到的 agent 字段（internal/protocol/messages.go:150-161）

```go
type ClaimedTask struct {
    ID            string `json:"id"`
    AgentID       string `json:"agent_id"`
    RuntimeID     string `json:"runtime_id"`
    Status        string `json:"status"`
    Priority      int32  `json:"priority"`
    Prompt        string `json:"prompt"`
    Cwd           string `json:"cwd"`
    Model         string `json:"model,omitempty"`
    ThinkingLevel string `json:"thinking_level,omitempty"`
    DispatchedAt  string `json:"dispatched_at"`
}
```

**daemon 看不到 agent 行本身**：agent 的 model/thinking_level 被服务端合并进 ClaimedTask 后，name、runtime 绑定策略等其余 agent 字段全部不下发。若要下发指令/skills/MCP 配置，需扩展此结构（或在 claim/start 阶段加新字段）。

### 1.5 claim handler 如何填充 agent 信息（internal/handler/daemon.go:294-330 `buildClaimedTasks`）

- 按 task.AgentID 用 `h.DB.GetAgent` 懒加载并按 agent 缓存（:296-306）；
- 合并规则：task 覆盖 agent（:308-315）：

```go
model := agent.Model.String
if task.Model.Valid { model = task.Model.String }
thinking := agent.ThinkingLevel.String
if task.ThinkingLevel.Valid { thinking = task.ThinkingLevel.String }
```

- 只填 ClaimedTask 的 ID/AgentID/RuntimeID/Status/Priority/Prompt/Cwd/Model/ThinkingLevel/DispatchedAt（:316-327）。

### 1.6 ExecOptions 与 pi 启动参数

`agent.ExecOptions`（internal/agent/agent.go:81-102）：

```go
type ExecOptions struct {
    Cwd           string
    Model         string
    ThinkingLevel string
    SessionPath   string            // 空 → --no-session
    Timeout       time.Duration     // 0 = 无 deadline
    IdleWatchdogTimeout time.Duration // 0 = 2h 默认（defaultPiIdleWatchdog, pi.go:33）
    EnableTaskSupplement bool       // 仅为接口对齐，RPC 模式恒可用
    ExtraArgs     []string          // 追加在 daemon 自有 flag 之后
    ExecutablePath string           // 空 = PATH 里的 "pi"
    Logger        *slog.Logger
}
```

pi argv 拼装（internal/agent/pi.go:106-134 `buildPiArgs`）：

```go
args := []string{"--mode", "rpc"}
// SessionPath 有 → --session <path>；无 → --no-session
args = append(args, "--no-extensions")           // pi.go:125，硬编码
if model != ""  { args = append(args, "--model", model) }
if thinking != "" { args = append(args, "--thinking", thinking) }
args = append(args, opts.ExtraArgs...)           // pi.go:132
```

关键事实：
- prompt 不进 argv，走 stdin 的 `{"type":"prompt","message":...}` RPC 命令（pi.go:419-421 写入）。
- `--no-extensions` 硬编码（pi.go:110-111 注释：首版不做用户扩展）。
- daemon 侧 ExecOptions 填充点：internal/daemon/daemon.go:616-624（Cwd=env.WorkDir、Model/ThinkingLevel=task 合并值、SessionPath=~/.nontica/pi-sessions/<task-id>.jsonl、Timeout=cfg.AgentTimeout、ExecutablePath=cfg.PiExecutable）。**ExtraArgs / IdleWatchdogTimeout / EnableTaskSupplement 未被 daemon 使用**。

pi 子进程其余启动细节（internal/agent/pi.go:160-246）：
- `cmd.Dir = opts.Cwd`（:209）；`cmd.Env = os.Environ()`（:211）——完整继承 daemon 进程环境，**没有任何 PI_* 定制，也不单独传 HOME**（HOME 随 os.Environ() 天然存在）。
- stdin/stdout 为 pipe（:220/:225），stderr 经 `newLogWriter(logger, "[pi:stderr] ")` 转 slog Debug（:243-246）；`configureProcessGroup(cmd)`（:212）建进程组便于强杀。

---

## 2. agent 的创建入口

**结论**：HTTP 只有 `POST/GET /api/agents`（创建+列表），没有 PATCH/PUT update 路由；CLI 只有 `agent create` / `agent list`。UI 推送仅有创建时的 `ui:agent` upsert。

### 2.1 CLI 子命令（cmd/nontica/agent.go）

- `newAgentCmd`（:10-14）：挂 create、list 两个子命令。
- `agent create <name>`（:16-49）：flags `--model`、`--thinking`、`--runtime`（runtime id）、`--max-concurrent`；POST /api/agents，body 为 `{name, model, thinking_level, runtime_id, max_concurrent_tasks?}`。
- `agent list`（:51-73）：GET /api/agents，表格输出 ID/NAME/MODEL/THINK/RUNTIME/MAX。

### 2.2 HTTP 路由（cmd/server/main.go:133-135）

```go
r.Post("/api/agents", h.CreateAgent)
r.Get("/api/agents", h.ListAgents)
r.Get("/api/runtimes", h.ListRuntimes)
```

（agent 属于 :119 起 HumanAuth 组；daemon 路由在 :147 起 `/api/daemon`。）

### 2.3 CreateAgent 请求体（internal/handler/agent.go:9-15）

```go
type createAgentRequest struct {
    Name               string `json:"name"`
    Model              string `json:"model"`
    ThinkingLevel      string `json:"thinking_level"`
    RuntimeID          string `json:"runtime_id"`
    MaxConcurrentTasks int    `json:"max_concurrent_tasks"`
}
```

- 校验：name 必填（:23-25）、max_concurrent 非负且 0→1（:26-32）、runtime_id 存在性检查（:41-52）。
- **没有 UpdateAgent HTTP handler**：grep 全仓库仅 sqlc 层存在 UpdateAgent（见 1.2）。
- 响应 DTO `agentResponse`（internal/handler/handler.go:157-168）：id/name/provider/model/thinking_level/runtime_id/max_concurrent_tasks/created_at/updated_at，snake_case JSON tags（sqlc emit_json_tags:false，DTO 显式映射，见 handler.go:153-156 注释）。

### 2.4 默认 agent（internal/handler/task.go:17, 105-146 `resolveAgent`）

CreateTask 不带 agent_id 时落到名为 `"default"` 的 agent（GetAgentByName），首次使用时自动创建（:136-141，Provider "pi"、MaxConcurrentTasks 1）。

### 2.5 uiws agent 推送

- internal/handler/notifier.go:31 接口 `NotifyAgentUpserted(a agentResponse)`；:42 noop；:256-262 HubNotifier 实现广播 `protocol.EventUIAgent`（"ui:agent"，internal/protocol/messages.go:31）帧，payload 即 agentResponse。
- 触发点：internal/handler/agent.go:68（CreateAgent 成功后）。
- snapshot：`UISnapshotPayload.Agents []json.RawMessage`（internal/protocol/messages.go:54-58）；填充于 internal/handler/ui_ws.go:45-78（ListAgents → newAgentResponse → agentRows）。
- 无 agent 删除事件。

---

## 3. 桌面端 agent 相关

**结论**：桌面端没有 agent 管理/编辑 UI。agent 只在 NewTaskDialog 里作为下拉选择器出现；agent 数据流 = HTTP listAgents（一次）+ ws `ui:snapshot`/`ui:agent`（持续），但 listAgents 目前无组件调用（仅 ws 流在喂数据）。

### 3.1 类型（desktop/src/shared/protocol.ts:11-21）

```ts
export interface Agent {
  id: string
  name: string
  provider: string
  model?: string | null
  thinking_level?: string | null
  runtime_id?: string | null
  max_concurrent_tasks: number
  created_at: string
  updated_at: string
}
```

ws 帧联合类型含 `{ type: typeof EventUIAgent; payload: Agent }`（protocol.ts:108）；snapshot 含 agents（:89）。shared/types.ts 无 agent 内容（只有 IPC/进程托管类型）。

### 3.2 API client（desktop/src/renderer/src/api/client.ts:114-117）

```ts
async listAgents(): Promise<Agent[]> {
  const body = await this.request<{ agents: Agent[] }>('/api/agents')
  return body.agents
}
```

无 createAgent/updateAgent。**grep 显示 listAgents() 目前没有任何调用方**（组件全靠 ws snapshot）。

### 3.3 store 与 hooks（desktop/src/renderer/src/store/realtime.ts, hooks.ts）

- `state.agents: Map<string, Agent>`（realtime.ts:59）、`getAgents`（:133）、`applySnapshot` 重建 map（:178-193）、`upsertAgent`（:210-215，对应 ui:agent）。
- `useAgents(): Agent[]`（hooks.ts:27-29，useSyncExternalStore）。

### 3.4 NewTaskDialog agent 选择器（desktop/src/renderer/src/features/tasks/NewTaskDialog.tsx）

- :25 `const agents = useAgents()`；:29 `agentId` state；
- :132-145（约）`<FormField label="Agent" hint="留空则由调度器选择">` + Select，option 为 `agents.map(agent => <SelectItem value={agent.id}>{agent.name}</SelectItem>)`；
- 提交走 `getApi().createTask({ prompt, cwd, agent_id: agentId, model, thinking_level })`（:60-66）。

### 3.5 无 agent 列表/编辑页面

features/ 只有 `connection/`（连接设置）与 `tasks/`（任务）两目录；desktop/src/main/* 无 agent 相关代码。搜索 'agent' 命中的其余文件均为任务功能消费 agent_id 字段。

---

## 4. execenv：工作目录准备

**结论**：git 仓库 cwd → 每任务一个 worktree（`<workspaces_root>/<task-id>`，分支 `nontica/<task-id>`）；非 git 目录原地运行；worktree 创建失败降级为原地运行。会往 workdir 写一个文件：AGENTS.md（仅在不存在时）。

证据（internal/execenv/prepare.go）：

- `Environment{WorkDir, RepoDir, IsWorktree, Branch}`（:19-24）。
- `Prepare`（:32-86）：
  - cwd/root 空 → 报错；`os.MkdirAll(root, 0o755)`（:39-41）。
  - `isGitWorkTree`（:117-120，`git rev-parse --is-inside-work-tree`）为 false → 直接 `&Environment{WorkDir: cwd}` 原地跑（:43-45）。
  - workDir 路径规则：`filepath.Join(root, task.ID)`（:54）；分支 `nontica/<task-id>`（:55）。root 即 daemon cfg.WorkspacesRoot（默认 ~/.nontica/workspaces，internal/daemon/config.go:58-63）。
  - 重试复用：workDir 已是 worktree → 直接复用（:58-60）；存在但非 worktree → 警告并回退原 cwd（:61-65）；`worktree add -b` 报 already exists → attach 已有分支（:67-71）；任何失败 → 降级原 cwd（:72-76）。
- **写文件**：成功建 worktree 后 `ensureAgentsFile(workDir, task.Prompt)`（:80-82）：
  - 只写 worktree 场景；非 git 原地运行**不写**。
  - 已有 AGENTS.md 一律不覆盖（"operator-provided AGENTS.md always wins"，:130-137）。
  - 内容（:139-144）：`# nontica task brief` + "Work only inside this directory…report the result" + `## Task\n\n<prompt>`。
- `Cleanup`（:90-114）：任务结束后 `git worktree remove --force(×2)` + `git branch -D nontica/<task-id>`，best-effort。**worktree 是临时的：任务结束即删，agent 对目录的持久修改（如写入 skills/context 文件）会随 worktree 消失**。

---

## 5. 现有「指令/skills/mcp/context」痕迹

**结论**：全仓库仅有两处相关痕迹：execenv 写 AGENTS.md 任务简报、README 一行已知限制。无 system_prompt / skill / mcp / context_file 任何实现。

grep -i 'system_prompt\|systemPrompt\|instruction\|skill\|mcp\|context_file\|AGENTS.md\|append-system'（范围 internal/ cmd/ pkg/ desktop/src README.md，排除 *_test.go）逐条：

| 位置 | 内容 |
|---|---|
| internal/execenv/prepare.go:21 | `const agentsFileName = "AGENTS.md"` |
| internal/execenv/prepare.go:81 | `slog.Warn("write task AGENTS.md failed", ...)` |
| internal/execenv/prepare.go:130-133 | `ensureAgentsFile` 注释 + 函数定义（任务简报，操作者的 AGENTS.md 优先） |
| README.md:235 | 「仅支持 pi；无 skills 下发、MCP broker、worktree GC。」（已知限制一节） |

desktop/src、cmd/、pkg/ 零命中。`PI_*` 变量在 Go 代码中零引用；无 `--append-system-prompt` 类参数拼接。

---

## 6. pi 进程环境与 daemon 配置

**结论**：pi 完整继承 daemon 进程 env（os.Environ()），cwd 设为 workdir，未注入任何 PI_* 或 HOME 定制。daemon config 已有 pi_executable / workspaces_root 等字段，但没有 skills/MCP/指令相关配置。

### 6.1 pi 子进程环境（internal/agent/pi.go）

- `cmd.Env = os.Environ()`（:211）——继承全部环境变量；grep 'PI_' 在 internal/ cmd/ pkg/ 无命中，daemon 未设置任何 PI_* 变量（pi 自身会读用户 ~/.pi 下的配置，nontica 不干预）。
- `cmd.Dir = opts.Cwd`（:209）= execenv 给出的 WorkDir。
- stdin：pipe，写入 RPC JSON（初始 prompt 命令 + steer + extension dialog 应答；pi.go:419-421, pi_supplement.go）。
- stdout：pipe → `newAgentStreamScanner` 逐行解析 JSONL 事件（pi.go:493 起）。
- stderr：pipe → slog Debug（前缀 `[pi:stderr]`，:85-99, :243-246）。
- 进程组：`configureProcessGroup(cmd)`（:212；proc_unix.go/proc_windows.go），取消时 SIGTERM→2s→SIGKILL（piTerminateGrace，:29-30）。

### 6.2 daemon Config（internal/daemon/config.go:26-39）

```go
type Config struct {
    ServerURL          string        `yaml:"server_url"`
    DaemonToken        string        `yaml:"daemon_token"`
    MaxConcurrent      int           `yaml:"max_concurrent"`      // 默认 4
    WorkspacesRoot     string        `yaml:"workspaces_root"`     // 默认 ~/.nontica/workspaces
    PollInterval       time.Duration `yaml:"poll_interval"`       // 5s
    HeartbeatInterval  time.Duration `yaml:"heartbeat_interval"`  // 15s
    CancelPollInterval time.Duration `yaml:"cancel_poll_interval"`// 5s
    AgentTimeout       time.Duration `yaml:"agent_timeout"`
    PiExecutable       string        `yaml:"pi_executable"`       // 默认 "pi"
    DeviceName         string        `yaml:"device_name"`         // 默认 hostname
}
```

- 配置路径 `~/.nontica/config.yaml`（DefaultConfigPath :47-53）；env 覆盖 `NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN`（:88-93）。
- 归一化在 daemon.New（internal/daemon/daemon.go:88-110 normalizedConfig）。
- 无 pi 之外的任何 provider；无 skills/mcp/context 字段。

### 6.3 会话文件位置

`~/.nontica/pi-sessions/<task-id>.jsonl`（internal/daemon/daemon.go:611-613，homeDir 见 internal/daemon/client.go:333-338），启动前 `ensurePiSessionFile` 预创建（pi.go:136-144）并加文件锁防并发复用。

---

## 7. 现有迁移/查询模式

**结论**：迁移是 `embed.FS` 内嵌 SQL + 文件名序号排序执行，版本即文件名（去 .up.sql 后缀），记录在 schema_migrations 表；sqlc schema 指向 001_init.up.sql 单文件——**新增列有两条路：改 001（开发期重置库）或新增 002 文件；sqlc schema 配置需同步**。

### 7.1 迁移执行（pkg/db/migrations/migrations.go + cmd/migrate/main.go）

- migrations.go:9-10：`//go:embed *.sql` + `var FS embed.FS`，二进制内嵌。
- cmd/migrate/main.go：
  - `schema_migrations(version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ)`（:53-56）。
  - up：读目录所有 `*.up.sql`，`sort.Strings(versions)` 文件名字典序（:160-176 embeddedVersions），逐个在事务内执行 + 写版本记录（:78-99，inTx :135-152 保证多语句原子）。
  - down：回滚字典序最新的一个，执行同名 `.down.sql`（:101-126）。
  - 幂等：applied 集合跳过已应用版本（:79-81）。
- 版本号规则：`NNN_name.up.sql` / `NNN_name.down.sql` 成对；当前仅 001_init。
- server 二进制也可跑迁移（desktop 本机托管模式走 supervisor；README:59-60 展示 CLI 用法）。

### 7.2 sqlc（sqlc.yaml）

```yaml
version: "2"
sql:
  - engine: "postgresql"
    schema: "pkg/db/migrations/001_init.up.sql"   # 只指向 001！
    queries: "pkg/db/queries"
    gen:
      go:
        package: "db"
        out: "pkg/db/generated"
        sql_package: "pgx/v5"
        emit_json_tags: false
        emit_pointers_for_null_types: false
        emit_empty_slices: true
        overrides: timestamptz→pgtype.Timestamptz, uuid→pgtype.UUID, jsonb/json→[]byte
```

**注意**：schema 固定 001_init.up.sql；若走「新增 002 迁移文件」路线，sqlc 看不到 002 里的 DDL，需要把 schema 改成目录或把 ALTER 并入 schema 视图（多文件 schema 支持 `schema: "pkg/db/migrations"` 目录形式，需验证 sqlc 对成对 down 文件的容忍度——down.sql 与 up.sql 同目录时 sqlc 可能报重复定义，现行惯例是待规划确认项）。

### 7.3 Makefile（Makefile:60-70）

```make
sqlc:
	sqlc generate
migrate:
	$(GO) run ./cmd/migrate
migrate-down:
	$(GO) run ./cmd/migrate -down
```

另：build-server / build-cli / build-migrate（:28-38），desktop 构建把 nontica-migrate 一并拷进 desktop/bin（:38）。

### 7.4 新增列的现有惯例参考

- DTO 手写映射：sqlc 不产 JSON tag，handler.go:153-156 注释明确「每端点显式映射 snake_case」；新列需同步改 `agentResponse`（handler.go:157-168）+ `newAgentResponse`（:170-181）。
- 桌面端契约同步点：desktop/src/shared/protocol.ts `Agent` 接口（:11-21，文件头注明「Every field is copied from the Go response DTOs…the JSON tags are the contract」）。
- ws 推送契约：internal/protocol/messages.go（`ui:agent` 帧）与 desktop/src/renderer/src/realtime/ws.ts:200（`store.upsertAgent(frame.payload)`）。

---

## 8. 对规划的启示（仅事实约束）

1. agent 表无任何指令/skills/context/MCP 列；claim 协议 `ClaimedTask`（internal/protocol/messages.go:150-161）也不携带 agent 行，链路上三处（SQL→DTO→wire）都需同步扩展。
2. `UpdateAgent` SQL 已存在但无 HTTP/CLI 入口；新增编辑能力时 handler、路由（cmd/server/main.go:133-135）、CLI（cmd/nontica/agent.go）、client.ts（仅 listAgents）都是空白。
3. `buildPiArgs` 硬编码 `--no-extensions`（internal/agent/pi.go:125）；pi 本身的 extensions/skills/MCP 生态当前被主动关闭，放开与否是显式决策点。
4. pi env 是 `os.Environ()` 原样继承（internal/agent/pi.go:211）：daemon 机上用户级 ~/.pi 配置（含用户自己的 MCP/技能）会直接生效，nontica 侧「受控下发」与「用户本机配置」会叠加，需考虑隔离手段（如 PI_* 环境变量或专用配置目录）。
5. execenv 只往 worktree 写一个 AGENTS.md 简报（internal/execenv/prepare.go:130-144），且只在 git worktree 场景写；非 git 原地运行场景目前无任何注入通道。
6. worktree 是一次性的：`Cleanup` 强删 worktree + 分支（prepare.go:90-114），任何落在 workdir 的持久化产物（预置 skills 文件、context 副本）都会随任务结束消失——下发物要么可重建、要么换位置。
7. daemon config（internal/daemon/config.go:26-39）只有 pi_executable/workspaces_root 等运行参数，无 skills/MCP 相关字段；下发配置若走 daemon 侧文件，需要新增配置与落盘逻辑。
8. 迁移体系为内嵌 SQL + 文件名排序（cmd/migrate/main.go:160-176）；sqlc.yaml 的 schema 固定指向 001_init.up.sql，新增列时 sqlc schema 来源与迁移文件策略需一并决定。
9. ui:agent 推送只在创建时发一次（internal/handler/agent.go:68），update 后 UI 不会自动刷新；snapshot 是全量 ListAgents（internal/handler/ui_ws.go:45-48）。
10. 桌面端 agent 唯一消费点是 NewTaskDialog 下拉（desktop/src/renderer/src/features/tasks/NewTaskDialog.tsx:132-145），无 agent 管理 UI；数据链 store/realtime.ts `upsertAgent`(:210) 已能接住 ui:agent 帧，扩展字段后 UI 可直接消费。
