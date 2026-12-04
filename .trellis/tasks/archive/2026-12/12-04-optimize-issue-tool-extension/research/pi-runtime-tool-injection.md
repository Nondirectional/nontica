已加载 Trellis SessionStart 上下文 ✓（本次为纯只读调研，不创建 Trellis 任务、不修改任何文件；如需沉淀成任务请告知）。

开始调研。调研完成。以下是报告。

---

# nontica「内置工具」植入 pi 运行时的完整链路调研

## 一、概念澄清：「内置工具」到底指什么

**nontica 代码库里不存在名为 "builtin tool" 的自有概念**（全仓 grep `内置工具` / `builtin tool` / `BuiltinTool` 只命中一条历史研究文档）。用户语境中的「内置工具」实际可能指向三个不同层次，必须先区分：

| 层次 | 指代 | 谁负责 | nontica 的干预方式 |
|---|---|---|---|
| **A. pi 核心内置工具** | `read` / `bash` / `edit` / `write` / `grep` / `find` / `ls` / `powershell` | pi 自身，硬编码 | **完全不干预**。默认全部可用（默认激活 `read/bash/edit/write`）。唯一的例外是 follow-up 建议的一次性运行用 `--no-tools` 全关 |
| **B. pi 内置扩展（builtin extensions）** | `builtin:mcp` / `builtin:codemode` / `builtin:tool-search` / `builtin:llama.cpp` | pi 自身，注册为 `builtin:<name>` 伪路径 | nontica 用 `-e builtin:mcp` **显式启用 MCP 连接器**（因为 `--no-extensions` 会连内置扩展一起禁掉） |
| **C. nontica 运行时生成的临时扩展** | 两个 `.js` 文件：MCP 服务器扩展 + issue/project 工具扩展 | **nontica 自己生成**，通过 `-e <tmpfile>` 植入 pi | 这才是「nontica 往 pi 里植入工具」的真正机制 |

**如果问的是「nontica 给 agent 提供的自有工具」**（`create_issue` / `run_issue` / `create_project` / `list_projects` / `update_project` / `delete_project`），答案是 **C 中的 issue-tool 扩展**——它不是 pi 的一部分，而是 daemon 每次运行前用 Go 字符串模板渲染出来的 ESM 模块，靠 `pi.registerTool()` 注入。

MCP 工具（`mcp__<server>__<tool>`）则是 **C + B 的组合**：nontica 生成扩展调 `pi.registerMcpServer()`，由 `builtin:mcp` 连接并把工具注册进来。

---

## 二、端到端植入链路（文字版）

```
┌─ 配置源 ────────────────────────────────────────────────┐
│ DB: agent 表列 mcp(JSONB) / mcp_enabled /               │
│              mcp_inherit_pi / extensions_inherit_pi     │
│ CLI: nontica agent create/update --mcp ...              │
└──────────────────────┬──────────────────────────────────┘
                       │ handler 校验 + 落库
                       ▼
┌─ server claim ──────────────────────────────────────────┐
│ GET /daemon/.../claim → 组装 protocol.ClaimedTask       │
│   AgentMCPServers / AgentMCPEnabled /                   │
│   AgentMCPInheritPi / AgentExtensionsInheritPi          │
└──────────────────────┬──────────────────────────────────┘
                       │ HTTP JSON over daemon 轮询
                       ▼
┌─ daemon handleTask ─────────────────────────────────────┐
│ ① writePromptFiles      → /tmp/nontica-prompt-*/        │
│                              brief.md                   │
│                              agent-instruction.md       │
│                              project-instruction.md     │  (0600)
│ ② writeMCPExtension     → /tmp/nontica-mcp-*/           │
│                              nontica-mcp.js     (0600)  │
│ ③ writeIssueToolExtension → /tmp/nontica-issue-tools-*/ │
│                              nontica-issue-tools.js(0600)│
│         三者均 defer remove*(任务结束删目录)             │
└──────────────────────┬──────────────────────────────────┘
                       │ agent.ExecOptions
                       ▼
┌─ agent.buildPiArgs ─────────────────────────────────────┐
│ pi --mode rpc --session <path>                          │
│    [--no-extensions]  ← InheritPiExtensions 时省略       │
│    --approve                                             │
│    ┌ MCP 四选一：                                        │
│    │  默认                → --no-mcp                     │
│    │  有自定义 MCP 扩展   → -e builtin:mcp -e <mcp.js>   │
│    │  仅继承 Pi MCP       → -e builtin:mcp（或省略）     │
│    │  继承 MCP+扩展       → （什么都不加）               │
│    -e <nontica-issue-tools.js>   ← ExtensionPaths        │
│    [--skill ...] [--model ...] [--thinking ...]          │
│    --append-system-prompt brief.md                       │
│    --append-system-prompt agent-instruction.md           │
│    --append-system-prompt project-instruction.md         │
│    [ExtraArgs...]                                        │
│ prompt 本体走 stdin 的 "prompt" 命令，不在 argv          │
└──────────────────────┬──────────────────────────────────┘
                       ▼
┌─ pi 进程内 ─────────────────────────────────────────────┐
│ cli/args.js 解析 flags                                  │
│ main.js: noExtensions → resourceLoaderOptions.noExtensions│
│          noMcp        → disabledBuiltinExtensions:["mcp"]│
│ DefaultResourceLoader.reload()                          │
│   extensionPaths = noExtensions ? 仅 CLI -e 列表 : 合并   │
│                  → 过滤掉被 disabled 的 builtin:<name>   │
│ loadExtensionPaths()                                    │
│   · 普通路径 → jiti.import() 加载 ESM 模块               │
│   · builtin: 路径 → 从 builtInExtensions Map 取 factory  │
│ initializeExtension(): factory(load.api)                │
│   → 扩展模块的 default export 收到 ExtensionAPI          │
│      pi.registerTool(...)      → extension.tools        │
│      pi.registerMcpServer(...) → 交给 builtin:mcp        │
│ AgentSession._buildRuntime()                            │
│   createAllToolDefinitions() = 8 个核心内置工具          │
│   + ExtensionRunner.getAllRegisteredTools()              │
│   → _refreshToolRegistry() 合并进同一张工具表            │
│   exposure 默认 "direct" → 注册即激活 → 声明给模型       │
│ builtin:mcp 连接后 pi.registerTool(mcp__srv__tool)      │
└─────────────────────────────────────────────────────────┘
```

---

## 三、关键代码位置清单

### 3.1 配置源（server 侧）

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/internal/handler/agent.go:30-46` | `createAgentRequest` 的 `MCPServers` / `MCPEnabled` / `MCPInheritPi` / `ExtensionsInheritPi` 字段与注释 |
| `/Users/non/Projects/nontica/internal/handler/agent.go:440-462` | `validateAgentMCPServers()`，上限 `maxAgentMCPServers = 20` |
| `/Users/non/Projects/nontica/internal/handler/handler.go:229-241` | `agentResponse` 回给 UI/CLI 的同名字段 |
| `/Users/non/Projects/nontica/internal/protocol/messages.go:305-306` | `mcpNameRe = ^[A-Za-z0-9_-]+$`、`MCPServerConfig.Validate()` |
| `/Users/non/Projects/nontica/internal/protocol/messages.go:334-347` | `ClaimedTask` 的 4 个 MCP/扩展字段（含语义注释） |
| `/Users/non/Projects/nontica/pkg/db/generated/agent.sql.go:31-33` | `agent` 表 INSERT，含 `mcp` / `mcp_enabled` / `mcp_inherit_pi` / `extensions_inherit_pi` |
| `/Users/non/Projects/nontica/desktop/src/renderer/src/features/agents/AgentCapabilities.tsx:456` | UI 上「继承 Pi 扩展」的说明文案 |

### 3.2 CLI 入口

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/cmd/nontica/agent.go:168-185` | `mcp_inherit_pi` / `extensions_inherit_pi` / `mcp_enabled` 写进请求 body |
| `/Users/non/Projects/nontica/cmd/nontica/agent.go:231, 318` | `--extensions-inherit-pi` flag 定义 |
| `/Users/non/Projects/nontica/cmd/nontica/agent.go:285-291` | 子命令级 flag → body 映射 |
| `/Users/non/Projects/nontica/cmd/nontica/task.go:506-508` | task 视图里回显这三个开关 |

### 3.3 server → daemon 的 claim 组装

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/internal/handler/daemon.go:397-423` | `ClaimedTask` 全量组装 |
| `/Users/non/Projects/nontica/internal/handler/daemon.go:416-419` | **关键四行**：`AgentMCPServers: decodeAgentMCP(agent.Mcp)` / `AgentMCPEnabled` / `AgentMCPInheritPi` / `AgentExtensionsInheritPi` |

### 3.4 daemon 编排（核心）

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:609` | `func (d *Daemon) handleTask(ctx, task)` 起点 |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:666` | `issueToolsEnabled := (ConversationID != "" \|\| IssueID != "") && HumanToken != ""` |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:667-686` | `writePromptFiles(...)` + `defer removePromptFiles(...)` |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:688-708` | MCP 闸门 `task.AgentMCPEnabled && len(servers) > 0` → `writeMCPExtension` + `defer removeMCPExtension`（:708） |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:710-741` | issue-tool 扩展生成 + `defer removeIssueToolExtension`（:741） |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:1166-1188` | `executeTaskAttempt()`，把三个路径塞进 `agent.ExecOptions` |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:1179-1184` | `AppendSystemPrompts` / `MCPExtensionPath` / `ExtensionPaths` / `InheritPiMCP` / `InheritPiExtensions` |
| `/Users/non/Projects/nontica/internal/daemon/daemon.go:1515-1524` | `extensionPaths(paths ...string)` 过滤空串 |
| `/Users/non/Projects/nontica/internal/daemon/config.go:51-56` | `PiExecutable` / `HumanToken` 配置项 |

### 3.5 临时文件生成

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/internal/daemon/prompt_files.go:83-118` | `writePromptFiles()`：`nontica-prompt-*` 目录，0600 |
| `/Users/non/Projects/nontica/internal/daemon/prompt_files.go:125-163` | `taskBrief()`：调度任务 / 对话 / issue / 无人值守 / 无项目 五种前言组合 |
| `/Users/non/Projects/nontica/internal/daemon/prompt_files.go:165-180` | `taskContextFilesSection()`：context 文件清单 |
| `/Users/non/Projects/nontica/internal/daemon/prompt_files.go:193-203` | `removePromptFiles()` |
| `/Users/non/Projects/nontica/internal/daemon/mcp_extension.go:18-23` | `mcpExtensionHeader` 模板头 |
| `/Users/non/Projects/nontica/internal/daemon/mcp_extension.go:42-70` | `writeMCPExtension()`：`nontica-mcp-*/nontica-mcp.js` |
| `/Users/non/Projects/nontica/internal/daemon/mcp_extension.go:75-117` | `mcpServerEntryJSON()`：字段映射 + **`exposure` 默认 `"direct"`** |
| `/Users/non/Projects/nontica/internal/daemon/mcp_extension.go:119-127` | `mcpTransport()`：`streamable-http` → pi 的 `http` |
| `/Users/non/Projects/nontica/internal/daemon/mcp_extension.go:132-144` | `removeMCPExtension()` |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:17-24` | `issueToolExtensionHeader` |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:47-60` | `writeIssueToolExtension()`：`nontica-issue-tools-*/nontica-issue-tools.js` |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:83-100` | `issueToolConfigScript()`：把 server URL / token / id 渲染成 JS 常量（全 JSON 字面量，防注入） |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:111-404` | `issueToolRuntimeSource`：工具实现 + 5 个 `pi.registerTool` |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:406-428` | `issueToolCreateIssueSource`：`create_issue`（仅 project 内运行才追加） |
| `/Users/non/Projects/nontica/internal/daemon/issue_tool_extension.go:430-440` | `issueToolExtensionBody()`：拼装顺序 header → config → runtime → (create_issue) → footer |
| `/Users/non/Projects/nontica/internal/daemon/followup.go:216` | `nontica-followup-*` 临时指令文件（唯一不注入工具的一类） |

### 3.6 pi argv 组装

| 位置 | 内容 |
|---|---|
| `/Users/non/Projects/nontica/internal/agent/agent.go:78-131` | `ExecOptions` 全字段（含每个开关的语义注释） |
| `/Users/non/Projects/nontica/internal/agent/pi.go:106-149` | `buildPiArgs` 的决策文档注释 |
| `/Users/non/Projects/nontica/internal/agent/pi.go:150-197` | **`buildPiArgs()` 本体** |
| `/Users/non/Projects/nontica/internal/agent/pi.go:157-158` | `--no-extensions`（`!InheritPiExtensions`） |
| `/Users/non/Projects/nontica/internal/agent/pi.go:161-172` | MCP 四选一分支（162 = 自定义扩展；170 = 仅继承） |
| `/Users/non/Projects/nontica/internal/agent/pi.go:175-179` | `ExtensionPaths` → `-e` |
| `/Users/non/Projects/nontica/internal/agent/pi.go:191-196` | `AppendSystemPrompts` → 重复 `--append-system-prompt` |
| `/Users/non/Projects/nontica/internal/agent/pi_test.go:348-415` | argv 顺序的黄金断言（6 个用例覆盖全部分支） |
| `/Users/non/Projects/nontica/internal/daemon/pi_models.go:104` | 模型探测用 `--mode rpc --no-session --offline --no-extensions`（不加载任何扩展） |

---

## 四、临时扩展模板内容与生命周期

### 4.1 MCP 扩展

**落盘路径**：`os.MkdirTemp("", "nontica-mcp-")` → `<tmp>/nontica-mcp.js`，权限 `0600`（`mcp_extension.go:46-48, 63`）

**渲染结果**（伪示例）：

```js
// Generated by nontica for one task run. Registers the agent's MCP servers
// through the ExtensionAPI; nothing here is user-authored.
export default function (pi) {
	pi.registerMcpServer("github", {"command":"npx","args":["-y","@modelcontextprotocol/server-github"],"env":{...},"exposure":"direct"});
	pi.registerMcpServer("docs", {"type":"http","url":"https://...","headers":{...},"exposure":"direct","timeout":30});
}
```

要点（`mcp_extension.go:18-23, 52-62, 75-117`）：
- pi 扩展是 ESM/TS 模块，**default export 是工厂函数 `function (pi)`**，没有全局 `pi`。
- `MCPServerConfig.Name` 不作为 pi 字段传入，而是 `registerMcpServer` 的第一个参数。
- 其余字段用 `json.Marshal` 渲染成 JSON 字面量直接当 JS 表达式（Go 默认转义 U+2028/U+2029，所以安全）。
- **`exposure` 缺省时 nontica 强制填 `"direct"`**（`mcp_extension.go:96-103`），而 pi 的默认是 `codemode`（工具不声明给模型、只能被 codemode 脚本调用）。这是 nontica 有意的语义覆盖。

**生命周期**：`handleTask` 内 `writeMCPExtension`（:695）→ `defer removeMCPExtension`（:708）删整个临时目录。渲染中途失败会 `cleanupTempMCPDir`（:56, :65）。best-effort，残留交给系统清扫。

### 4.2 issue/project 工具扩展

**落盘路径**：`os.MkdirTemp("", "nontica-issue-tools-")` → `<tmp>/nontica-issue-tools.js`，权限 `0600`（`issue_tool_extension.go:48-50, 54`）

**渲染结果骨架**：

```js
// Generated by nontica for one conversation turn or issue run. Registers run_issue,
// create_project, list_projects, update_project and delete_project (and
// create_issue when the run has a project), which call the nontica
// server's human API exactly as the user would from the desktop app; nothing
// here is user-authored.
export default function (pi) {
const server = "http://127.0.0.1:8080";
const token = "...";
const workspaceId = "...";
const projectId = "...";
const projectRoot = "/abs/path";
const conversationId = "...";
const currentIssueId = "...";
const currentTaskId = "...";
const agentId = "...";

// ---- issueToolRuntimeSource（issue_tool_extension.go:111+）----
const requestTimeoutMs = 15000;
async function callServer(path, init) { /* fetch + AbortSignal.timeout + Bearer */ }
async function createIssue(input) { ... }
async function runIssue(input)    { ... }   // 含自引用守卫
async function createProject(input) { ... }
async function listProjects()       { ... }
async function updateProject(input) { ... }
async function deleteProject(input) { ... }

pi.registerTool({ name: 'run_issue',      ... });   // :292
pi.registerTool({ name: 'create_project', ... });   // :317
pi.registerTool({ name: 'list_projects',  ... });   // :340
pi.registerTool({ name: 'update_project', ... });   // :357
pi.registerTool({ name: 'delete_project', ... });   // :380

// ---- issueToolCreateIssueSource（仅 projectId != "" 时追加，:406-428）----
pi.registerTool({ name: 'create_issue',   ... });
}
```

设计要点：
- **所有工具不设 `exposure`**，走 pi 默认 `direct` + `defaultActive: true`（`types.d.ts:502-523`），所以注册即对模型可见。
- 每次 HTTP 调用 `AbortSignal.timeout(15000)` 兜底——pi 没有 per-tool 超时。
- 服务端错误 → `isError: true` 的 tool result，而不是 JS throw，让模型看到服务端原话。
- `run_issue` 对「本 run 所属 issue」返回 `{__error, isError:true}` 做自引用守卫（`issue_tool_extension.go:169-176`）。
- **注入条件是 `human_token` 非空**（`daemon.go:666`）；没有 token 就根本不注入，brief 里改用 `conversationBriefNoTools` 告知模型「没有这些工具、请让用户手动操作」（`prompt_files.go:42-43`）。这是「不告诉模型一个会 401 的工具」的刻意设计。

**生命周期**：`daemon.go:718` 创建 → `daemon.go:741` `defer removeIssueToolExtension`。

### 4.3 prompt 文件

**落盘路径**：`os.MkdirTemp("", "nontica-prompt-")` → `brief.md` / `agent-instruction.md` / `project-instruction.md`，全 0600（`prompt_files.go:84-118`）。

顺序即优先级：brief → agent instruction → project instruction。pi 按 argv 顺序拼接 `--append-system-prompt`，靠后的更靠近用户消息，所以 project（比 agent 默认更具体）在冲突时胜出（`prompt_files.go:105-110` 的注释）。

---

## 五、pi 侧工具注册机制

### 5.1 核心内置工具的定义位置

```
/Users/non/.nvm/versions/node/v24.11.1/lib/node_modules/@earendil-works/pi-coding-agent/dist/core/tools/
├── index.js / index.d.ts      createAllToolDefinitions / allToolNames
├── read.js  bash.js  edit.js  write.js  grep.js  find.js  ls.js  powershell.js
└── tool-definition-wrapper.js
```

- `dist/core/tools/index.d.ts`：`type ToolName = "read" | "bash" | "edit" | "write" | "grep" | "find" | "ls" | "powershell"`
- `dist/core/settings-manager.js:35`：`DEFAULT_TOOL_NAMES = ["read", "bash", "edit", "write"]`
- `dist/core/agent-session.js:3104-3114`：`_buildRuntime()` 里 `createAllToolDefinitions(this._cwd, {...})` 造出全部 8 个；`_buildRuntime` 内的 `defaultActiveToolNames` 也是硬编码的 `["read","bash","edit","write"]`。

**nontica 从不触碰这一层**：不传 `--tools` / `--exclude-tools` / `--no-tools` / `--no-built-in-tools`（唯一例外是 `followup.go:64` 的 `--no-tools`，把 follow-up 建议运行彻底工具化归零）。

### 5.2 内置扩展的注册

```
dist/extensions/index.js:4-12
export const builtInExtensions = [
  { name: "llama.cpp",   factory: llamaExtension,     builtin: true },
  { name: "codemode",    factory: codemodeExtension,  replaceable: true, builtin: true },
  { name: "tool-search", factory: toolSearchExtension,replaceable: true, builtin: true },
  { name: "mcp",         factory: mcpExtension,       replaceable: true, builtin: true },
];
```

加载路径 `dist/core/resource-loader.js`：
- `:265` 构造期把 `builtin: true` 的条目收进 `builtinExtensions` Map。
- `:426-427` **关键**：`extensionPaths = (noExtensions ? cliEnabledExtensions : merge(...)).filter(未被 disabledBuiltinExtensions 禁用的 builtin 路径)`。这一行同时解释了两件事：
  1. `--no-extensions` 会把加载列表缩到「只有显式 `-e`」，**内置扩展也一起没了** → 所以 nontica 必须显式 `-e builtin:mcp`；
  2. `--no-mcp` 只是把 `"mcp"` 塞进 `disabledBuiltinExtensions`，并不影响其他内置扩展。
- `:548-566` `loadExtensionPaths()`：普通路径走磁盘加载，`builtin:` 前缀路径从 Map 取 factory 走 `loadExtensionFromFactory`。

`--no-mcp` 的实现映射在 `dist/main.js:710`：`disabledBuiltinExtensions: parsed.noMcp ? ["mcp"] : undefined`。
`--no-tools` / `--no-built-in-tools` 在 `dist/main.js:467-472` 映射为 `options.noTools = "all" | "builtin"`，最终落到 `dist/core/sdk.js:148-157` 的工具名白名单。

### 5.3 扩展模块如何变成工具

```
dist/core/extensions/loader.js:512    const module = await jiti.import(path, { default: true })
dist/core/extensions/loader.js:513-516 factory 必须是 function
dist/core/extensions/loader.js:539-545 initializeExtension(): await factory(load.api)
                                     ↑ 这就是 nontica 生成的 `export default function (pi) {...}`
```

注册后：
```
dist/core/agent-session.js:3010-3040  _refreshToolRegistry()
  registeredTools = extensionRunner.getAllRegisteredTools()
  baseTools       = _baseToolDefinitions（8 个核心工具，source: "builtin"）
  → 合并进同一张 definitionRegistry，自定义工具按名字覆盖同名内置工具
dist/core/agent-session.js:1235-1237  _getToolExposure(): definition.exposure ?? "direct"
dist/core/extensions/types.d.ts:502-523  exposure 默认 "direct"，defaultActive 默认 true
```

MCP 工具的特殊路径：
```
dist/extensions/mcp/index.js:281-340  registerTools(connection)
  工具命名 mcp__<server>__<tool>（冲突时加 hash 后缀）
  exposure = getMcpToolExposure(entry.config, tool.name)
  pi.registerTool(definition)
  服务端撤销的工具用 exposure:"hidden" 重新注册（工具无法注销）
```

### 5.4 `--append-system-prompt` 的文件语义

`dist/core/resource-loader.js:114-126` `resolvePromptInput()`：**如果参数值是一个存在的路径，就读文件内容；否则当作字面文本**。这正是 `followup.go:67-71` 注释里警告的坑——nontica 因此坚持所有指令都走 0600 临时文件，绝不把文本直接塞进 argv。

---

## 六、pi 文档交叉印证

| 文档位置 | 内容 |
|---|---|
| `docs/cli.md:199` | `-e` 可加载 `builtin:mcp` 这类内置扩展，可重复 |
| `docs/cli.md:201` | `--no-extensions` 禁用发现/配置/内置扩展，**但显式 `-e` 仍加载**，所以 `pi -ne -e builtin:mcp` 只保留内置 MCP |
| `docs/settings.md:167` | 内置扩展全名 `builtin:mcp` / `builtin:llama.cpp` / `builtin:codemode` / `builtin:tool-search`；`--no-extensions` 也会禁用它们 |
| `docs/sdk.md:112` | `builtin: true` 条目不是 inline extension，而是提供 `builtin:<name>` 的代码；**它在项目信任解析之后才加载，因此无法处理 `project_trust` 事件** |
| `docs/extensions.md:1582-1600` | `pi.registerTool()` 在扩展加载期与启动后都可用 |
| `docs/extensions.md:1938-1951` | `source: "builtin"` 的工具来源标注规则 |
| `docs/mcp.md:295` | `--no-mcp` 单次运行禁用内置 MCP；`-builtin:mcp` 永久禁用 |
| `.trellis/tasks/archive/2026-11/11-27-pi-capabilities/research/pi-capabilities.md:134, 159, 210` | 历史调研已覆盖 `--no-mcp` / `--no-extensions` / `--no-built-in-tools` 的语义，与当前代码一致 |

---

## 七、不确定 / 值得进一步确认的点

1. **README 的参数说明不完整**：`README.md:33` 详细描述了 MCP 扩展与 `--append-system-prompt`，但**没有提到 issue/project 工具扩展也会以 `-e /tmp/nontica-issue-tools-*/nontica-issue-tools.js` 出现**。工具本身在 `README.md:107, 134, 199` 有描述，但启动参数一节缺这一条。若要修文档，这是首要缺口。

2. **模板不是独立文件，无法直接 lint/预览**：两个扩展的 JS 全是 Go 里的原始字符串常量（`issue_tool_extension.go:111-428` 约 300 行 JS 混在 Go 文件中）。测试 `issue_tool_extension_node_test.go`（367 行）用 node 真跑生成结果来兜底，但没有 `go:embed` 的 `.js` 模板文件，编辑器无法对模板做 JS 语法高亮/类型检查。

3. **MCP 扩展的 `exposure` 覆盖是有意的语义偏离**：pi 的 `mcp.json` 条目缺省 `exposure` 是 `codemode`，nontica 强制改成 `direct`（`mcp_extension.go:96-103`）。这意味着同一个 server 配在 `~/.pi/agent/mcp.json` 里（继承模式）和在 nontica agent 配置里（生成扩展模式）**对模型的可见性不同**。这是设计决定，但值得在 spec 里显式记一笔。

4. **`--approve` 与内置扩展的加载时序**：`docs/sdk.md:112` 说 `builtin:` 扩展在项目信任解析之后加载，无法处理 `project_trust` 事件。nontica 恒传 `--approve`（`pi.go:159`），所以信任自动通过，这条限制不触发——但如果将来改成可配置信任，`-e builtin:mcp` 的行为需要重新验证。

5. **issue 工具与 MCP 工具的命名冲突未处理**：两者都通过 `pi.registerTool` 进入同一张 registry，同名会按 `_refreshToolRegistry` 的顺序覆盖。nontica 没有做冲突检测（既不与内置 8 个工具比，也不与 MCP 的 `mcp__*` 比）。理论上用户在 agent MCP 配置里起名叫 `run_issue` 的 server 不会撞（MCP 工具必带 `mcp__` 前缀），但如果用户开了「继承 Pi 扩展」装了注册同名工具的第三方扩展，就会静默覆盖。

6. **临时目录清理是 best-effort**：三处 `defer remove*` 都在 `handleTask` 返回时执行。如果 daemon 被 `SIGKILL`，`/tmp/nontica-*/` 会残留——其中 **`nontica-mcp-*.js` 和 `nontica-issue-tools-*.js` 都含有明文的 human token / MCP 凭据**（`issue_tool_extension.go:85` 的 `const token = ...`）。代码注释里只说「交给系统清扫」，没有主动的孤儿目录扫描。这是一个值得提给安全 review 的点。

7. **`internal/daemon/pi_models.go` 的探测调用**用 `--no-extensions` 且无 session，不会加载任何注入内容——确认过，但它也不传 `--approve`，与真实任务运行的 flag 集合不同。若将来模型探测依赖项目级配置，会出现偏差。