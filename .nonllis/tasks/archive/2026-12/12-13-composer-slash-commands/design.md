# Design：输入框斜杠命令（12-13-composer-slash-commands）

> 契约与取舍。需求见同目录 `prd.md`。

## 1. 为什么目录必须由 daemon 探测

pi 的 command 目录由三处决定：runtime 用户的 `~/.pi/agent/prompts|skills|extensions`、任务目录的 `.pi/prompts|skills|extensions`（`--approve` 后生效）、以及该 agent 的 `skills` / `extensions_inherit_pi` / MCP 配置（`internal/agent/pi.go buildPiArgs`）。三者在 **daemon 机器**上，desktop 与 server 都看不到；`agent.skills` 存的是 runtime 机器上的绝对路径，名字只能由 daemon 解析。因此唯一正确的数据源是「在 daemon 上、以与真跑任务相同的 argv、在项目 cwd 下起一个 pi，问 `get_commands`」。

pi 的 RPC `prompt` 本身会展开 `/template` 与 `/skill:x`，所以执行侧零改动：列表里有，用户输入后 pi 就能跑。

## 2. 数据流

```
desktop 选中对话 / issue（或点「刷新」）
  │  POST /api/workspaces/{wid}/commands/refresh {agent_id, project_id}
  ▼
server  校验 agent ∈ workspace → 解析 runtime：
        agent.runtime_id 有值且 runtime online → 定向该 runtime
        否则（未绑定 / 离线）→ 广播给**全部在线 daemon**（runtime 无 workspace 归属，W3；
                                    任一先到；每台机器一个 1–3s 探测，5 分钟节流）
  │  daemon:request_commands {request_id, runtime_id, agent_id, project_id, cwd, agent{…快照}}
  ▼
daemon  wakeup.go 事件分支 → ListCommands(ctx, pi, ExecOptions{Cwd, Skills, …})   ← buildPiArgs，--no-session
  │  POST /api/daemon/runtime-commands {request_id, runtime_id, agent_id, project_id, cwd, commands, pi_version}
  ▼
server  UPSERT runtime_commands → ui:commands {workspace_id, agent_id, project_id, runtime_id, cwd, commands, pi_version, fetched_at}
  ▼
desktop ws.ts → store.commandsByKey[key] → ComposerCommandMenu
```

首屏：`GET /api/workspaces/{wid}/commands?agent_id=&project_id=` 读缓存；帧到达覆盖。

## 3. 契约

### 3.1 `CommandInfo`（Go ↔ TS 逐字段）

| 字段 | Go | TS | 说明 |
|---|---|---|---|
| name | `Name string` | `name: string` | 不含前导 `/`；skill 为 `skill:<name>`；重名扩展命令 pi 会给 `review:1` |
| description | `Description string` | `description?: string` | 扩展命令可空 |
| source | `Source string` | `source: 'extension' \| 'prompt' \| 'skill'` | |
| path | `Path string` | `path: string` | `sourceInfo.path` |
| scope | `Scope string` | `scope: 'user' \| 'project' \| 'temporary'` | `sourceInfo.scope` |
| origin | `Origin string` | `origin: 'top-level' \| 'package'` | `sourceInfo.origin`；UI 标签 user / project 由 scope 决定 |

`sourceInfo.baseDir` 不上报（UI 不用）。daemon 对 pi 返回的未知 `source` / `scope` 值**原样透传**，TS 侧以 `string` 兜底而非 union 收窄失败——与 `IssueStatus` 的 exhaustiveness gate 不同，这是外部系统（pi）的枚举，nontica 不控制其增长。

### 3.2 `daemon:request_commands` payload

```go
type DaemonRequestCommandsPayload struct {
    RequestID string `json:"request_id"`
    RuntimeID string `json:"runtime_id"`           // 空 = 任何在线 runtime 都可应答
    AgentID   string `json:"agent_id"`
    ProjectID string `json:"project_id,omitempty"` // 空 = 工作区层对话，cwd = 工作区目录
    Cwd       string `json:"cwd"`
    Agent     CommandAgentSnapshot `json:"agent"`
}
type CommandAgentSnapshot struct {
    Skills              []string          `json:"skills"`
    ExtensionsInheritPi bool              `json:"extensions_inherit_pi"`
    MCPEnabled          bool              `json:"mcp_enabled"`
    MCPServers          []MCPServerConfig `json:"mcp_servers,omitempty"`
    MCPInheritPi        bool              `json:"mcp_inherit_pi"`
}
```

agent 配置随帧下发（快照），daemon 不回查 server——与 `ClaimedTask` 装 agent 字段的方式一致（`handler/daemon.go:505-509`），避免探测路径再开一条读接口。

### 3.3 `ui:commands` payload

```go
type UICommandsPayload struct {
    WorkspaceID string        `json:"workspace_id"`
    AgentID     string        `json:"agent_id"`
    ProjectID   string        `json:"project_id,omitempty"`
    RuntimeID   string        `json:"runtime_id"`
    Cwd         string        `json:"cwd"`
    Commands    []CommandInfo `json:"commands"`
    PiVersion   string        `json:"pi_version,omitempty"`
    FetchedAt   string        `json:"fetched_at"`   // RFC3339
}
```

### 3.4 HTTP

| 方法 / 路径 | 请求 | 响应 | 错误 |
|---|---|---|---|
| `GET /api/workspaces/{wid}/commands?agent_id=&project_id=` | — | `{commands, fetched_at, runtime_id, pi_version, cwd}` 或 `null`（从未探测） | 400 缺 `agent_id`；404 agent ∉ workspace |
| `POST /api/workspaces/{wid}/commands/refresh` | `{agent_id, project_id?}` | `202 {request_id, dispatched: n}` | 400 / 404 同上；`dispatched=0`（无在线 runtime）仍 202，desktop 15 s 回落 |
| `POST /api/daemon/runtime-commands` | `ReportRuntimeCommandsRequest` | `204` | 401 / 404 runtime 不属于该 daemon / 400 |

`refresh` 不等待探测结果（探测 1–3 s，HTTP 不能挂），结果只经 `ui:commands` 回来；这是「HTTP 写、WS 读」的既有分工（state-management D2）。

**广播范围是全部在线 daemon，不是「本 workspace」**：`agent_runtime` 没有 `workspace_id`（spec §Workspace scoping，W3「runtimes are global」），一个 daemon 也可以服务多个 workspace 的 agent，所以 server 和 daemon 都无法按 workspace 过滤——这个概念在系统里不存在。代价是未绑定 runtime 的 agent 刷新时每台在线机器起一个探测；单人使用、机器数个位数，加上 5 分钟节流，可接受。`dispatched` 因此是全局在线 runtime 数，仅作「有没有人可能应答」的指示。

## 4. 存储

```sql
CREATE TABLE IF NOT EXISTS runtime_commands (
    runtime_id  UUID NOT NULL REFERENCES agent_runtime(id) ON DELETE CASCADE,
    agent_id    UUID NOT NULL,                 -- FK-free，同 issue_context_usage 约定
    project_id  UUID,                          -- NULL = 工作区层
    cwd         TEXT NOT NULL,
    commands    JSONB NOT NULL DEFAULT '[]',
    pi_version  TEXT NOT NULL DEFAULT '',
    fetched_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (runtime_id, agent_id, project_id, cwd)
);
```

- 主键含 `cwd`：同一项目 `root_path` 改了就是新的一份；旧份留着不影响（读按 agent + project 取 `fetched_at` 最新一行）。
- `runtime_id` FK `ON DELETE CASCADE`：runtime 注销即清，不需要显式 `DeleteRuntimeCommandsByRuntime`（PRD R3.2 的该查询**取消**）。
- `GET /commands` 取该 agent + project 下 `fetched_at` 最新的一行；agent 未绑定 runtime 时多 daemon 各有一行，最新者胜。
- 表按 workspace 隔离的方式：读接口经 `agent_id ∈ workspace` 校验已足够（agent 归属唯一 workspace）。

## 5. daemon 探测

### 5.1 argv

`buildPiArgs(ExecOptions{SessionPath:"", Cwd, Skills, MCPExtensionPath, ExtensionPaths, InheritPiMCP, InheritPiExtensions})` + `--offline`（探测不该刷模型目录）。与真跑任务的差异只有：`--no-session`、无 `--append-system-prompt`（system prompt 不影响 command 目录）、无 `--model` / `--thinking`。

### 5.2 进程生命周期

复用 `pi_models.go` 的骨架：`exec.CommandContext` + 进程组 kill（`configureProbeProcessGroup` / `killProbeProcessGroup`）、`WaitDelay`、stderr 逐行 → `logger.Debug("[pi:commands] …")`、ctx 超时后关闭管道。超时 **20 s**（比 models 探测宽：首次要加载扩展与 skills）。

发 `{"id":"cmds","type":"get_commands"}`，读 stdout 直到 `type=response && command=get_commands`；`success:false` → error；其余帧（扩展的 `extension_ui_request` 等）忽略。

### 5.3 并发

**合并而非排队**：一个 `commandsProbe` 单例保存「正在探测的键」；到达的请求若与进行中的键 `(agent_id, project_id)` 相同则**忽略**（结果会以 `ui:commands` 广播，两个请求方都能收到）；不同则串行排队（切片 + mutex，上限 8，超出丢最旧并 debug 日志）。不并发起多个 pi：探测与真跑任务抢同一台机器的资源。

### 5.4 失败语义

全部 best-effort：`logger.Debug`，不上报失败、不重试。desktop 的 `loading` 由 15 s 超时回落（D7）。

## 6. desktop store

```ts
interface CommandCatalog { commands: CommandInfo[]; fetchedAt: string; runtimeId: string; piVersion: string; loading: boolean }
// store
commandsByKey: Map<string, CommandCatalog>       // 键 = conversationUsageKey(id) | issueUsageKey(issueId, agentId)
setCommandCatalog(key, catalog: {commands, fetchedAt, runtimeId, piVersion}): void   // fetched_at 旧的丢弃
setCommandLoading(key, loading: boolean): void
// hooks
useCommandCatalog(key): CommandCatalog | null
```

- `ui:commands` 路由：`agent_id + project_id` → 找出所有匹配的对话（`conversations` 中 `agent_id` 相同且 `project_id` 相同）与 issue（`issues` 中 `default_agent_id` 相同，或用户在 composer 里选了该 agent——composer 选择不在 store，因此 **issue 键在 `IssueDetail` 请求时按 `nextAgentId` 直接写入对应键**；帧到达时 server 广播的 `agent_id` 与之匹配即可覆盖）。为简化：帧处理遍历 `conversations` 与 `issues` 两个 map 生成候选键集合，逐键写入。
- 15 s 回落：`requestCommands(key)` 记一个 `setTimeout`，帧到达时清除；超时只 `setCommandLoading(key, false)`。
- 节流 5 分钟：`lastRequestedAt: Map<key, number>`，模块级（不进 store，不是服务端数据）；「刷新命令」强制绕过。
- `setCurrentWorkspace` / `reset` 清空 `commandsByKey` 与 `lastRequestedAt`；`applySnapshot` 不清。

## 7. 补全 UI

### 7.1 触发判定 `parseSlashCommand(value, caret)`

```
行首 := caret 前最近的 '\n' 之后只有 [ \t]*，随后是 '/'
片段 := 从 '/' 到下一个空白或行尾
触发 := 行首 && 片段以 caret 所在位置结尾或 caret 在片段内 && 片段长度 ≥ 1
```

`/Users/x`（行中）、`foo /bar`（行中）不触发；第二行行首 `/rev|` 触发，`start` 指向该行的 `/`。

### 7.2 列表

`filterCommands(builtin ∪ catalog.commands, query)`：去重（内置 `/note` 与 pi 模板 `note` 同名时内置优先）；排序 内置 → prompt → skill → extension，组内按 name；`query` 对 `skill:review` 同时匹配整体与前缀。

三态：`loading && catalog === null` →「正在读取命令…」；`catalog !== null` → 列表 + 标题行「命令 · 上次读取 3 分钟前」（< 1 分钟不显示）；`!loading && catalog === null` → 仅内置 + 一行「未能读取 pi 命令」+ 刷新。

### 7.3 键盘（capture 阶段）

| 键 | 动作 |
|---|---|
| ↑ / ↓ | 移动 active，`aria-activedescendant` 跟随 |
| Tab / Enter | 补全：`applyCompletion` → `/name `，光标在尾空格后；关闭菜单 |
| Esc | 关闭，不 `stopPropagation`，焦点留输入框 |
| 其它 | 不截获，菜单随 `onValueChange` 重新判定 |

## 8. 兼容性

| 组合 | 行为 |
|---|---|
| 新 desktop + 旧 server | `GET /commands` 404、`POST /commands/refresh` 404 → desktop 捕获后只显示内置命令，不 toast，console 一次 debug |
| 新 server + 旧 daemon | 未知事件被忽略 → 无帧 → desktop 15 s 回落缓存 / 内置（AC7） |
| 旧 desktop + 新 server | 未知 `ui:commands` 帧按现有 `default` 分支忽略 |
| 新 daemon + 旧 server | daemon 只在收到 `daemon:request_commands` 时上报，旧 server 不发 → 无动作；`ReportRuntimeCommands` 404 不会发生 |

不抬 `NONTICA_MIN_DAEMON_VERSION`：功能是渐进增强，没有它系统仍完整可用。

## 9. 取舍记录

- **探测 vs 任务中顺带上报**：任务中上报零额外进程，但「新对话第一条消息就想用 `/xxx`」不满足 → 选探测 + 缓存。
- **desktop 读本地文件**：本地模式下勉强可行，远程模式失效，违背「服务端数据只走 store」 → 否决。
- **复用 `pi_models.go` 的硬编码 argv**：与真跑任务参数不一致，列表会不准（少 skills / 扩展命令） → 走 `buildPiArgs`。
- **`refresh` 同步等结果**：探测 1–3 s 且 daemon 可能离线，HTTP 不能挂 → 202 + 帧。
- **内置 `/note` 与 pi 模板同名**：内置优先，因其有服务端语义（不触发 run）。
- **扩展命令置灰而非过滤**：用户需要知道它存在；置灰只在 busy 时（steer 不接受），非 busy 时可正常用。
