# pi coding agent 能力取证报告（daemon 集成依据）

- 调查对象：本机安装的 pi coding agent **v1.6.1**（`/home/non/.nvm/versions/node/v22.23.2/bin/pi`）
- 文档根：`/home/non/.nvm/versions/node/v22.23.2/lib/node_modules/@earendil-works/pi-coding-agent/docs/`（下文简称 `docs/…`）
- 源码根：同包 `dist/`（下文简称 `dist/…`）；关键结论均经「文档 + `pi --help` 实机输出 + dist 源码」三方交叉验证
- 取证日期：2026-11-27；所有行为以 v1.6.1 为准

---

## A. System prompt

**结论：`--system-prompt` 是整体替换（参数为纯文本或已存在的文件路径，二选一自动判定）；`--append-system-prompt` 是追加且可重复（同样支持 text|path）；两者读文件的行为与 `--no-context-files` 完全无关（后者只控制 AGENTS.md/CLAUDE.md 发现）；上下文文件是独立的 `project_context` 段，与 replace/append 互不吞并。**

### A1. `--system-prompt` / `--append-system-prompt` 精确语义

文档证据：
- `docs/cli.md:202` 附近选项表：
  - `--system-prompt <text>`：*"Replaces the default system prompt with text or the contents of an existing file"*（替换默认 system prompt，值为文本或已存在文件路径）。
  - `--append-system-prompt <text|path>`：*"Appends text or an existing file to the system prompt and is repeatable"*（可重复追加）。
- `pi --help`（v1.6.1 实机，`dist/cli/args.js:297-298`）：
  ```
  --system-prompt <text>         System prompt (default: coding assistant prompt)
  --append-system-prompt <text>  Append text or file contents to the system prompt (can be used multiple times)
  ```

源码证据（text|path 判定逻辑）：
- `dist/bundle/chunks/chunk-ORY5MLDF.js` 内 `resolvePromptInput(input, description)`：
  ```js
  if (existsSync(input)) try { return stripBom(readFileSync(input,"utf-8")) }
  catch (error) { console.error(`Warning: Could not read ${description} file ${input}: ${error}`); return input }
  return input
  ```
  即：**路径存在 → 读文件（去 BOM）；读取失败 → 打警告并把原字符串当文本；不存在 → 原样当文本**。该函数同时服务 `--system-prompt` 与 `--append-system-prompt` 的每个条目。
- `dist/cli/args.js:70-78`：args 层只存原始字符串（append 为数组，可重复），文件解析在加载期。

替换/追加的装配逻辑（`dist/core/system-prompt.js:70-109` `buildSystemPromptSections`）：
- `if (customPrompt) promptSections.preamble = customPrompt` —— 有 custom prompt 时整个 preamble 被替换（默认 coding-assistant preamble、tools/rules/docs 等默认段不再进入 preamble 位置）；
- `if (appendSystemPrompt) promptSections.addendum = appendSystemPrompt` —— 追加段位于末尾；
- `if (contextFiles.length > 0) promptSections.project_context = renderProjectContext(contextFiles)` —— AGENTS.md/CLAUDE.md 内容渲染为**独立段**。

`--no-context-files` 影响：**不影响**。`-nc/--no-context-files`（`docs/cli.md`：*"Disables AGENTS.md and CLAUDE.md discovery and loading"*）只作用于 context files 的发现（源码 `resource-loader` 的 `noContextFiles` 仅控制 `agentsFiles`），`--system-prompt`/`--append-system-prompt` 的文件读取走 `resolvePromptInput`，与其无任何交互。

补充（agent 目录同功能文件）：
- `<agent-dir>/SYSTEM.md`：*"Replaces Pi's default system prompt"*；`<agent-dir>/APPEND_SYSTEM.md`：追加（`docs/configuration.md:19-20`）。
- 项目级 `.pi/SYSTEM.md` / `.pi/APPEND_SYSTEM.md`（`docs/configuration.md:32-33`）：**信任后**才加载，且 *"the trusted project file takes precedence over the corresponding agent-directory file. Files with the same name are not combined"*（`docs/configuration.md:39`）。
- 源码发现顺序（`chunk-ORY5MLDF.js` `discoverSystemPromptFile/discoverAppendSystemPromptFile`）：`cwd/.pi/SYSTEM.md`（需 `isProjectTrusted()` 且存在）→ 否则 `agentDir/SYSTEM.md` → 都没有则用内置默认 prompt。

### A2. AGENTS.md / CLAUDE.md 上下文文件发现规则

**结论：从 agent 目录 + 工作目录及其全部祖先目录逐级发现；同目录候选顺序 `AGENTS.override.md > AGENTS.md > AGENTS.MD > CLAUDE.md > CLAUDE.MD`，每级只取第一个存在的；context file 发现不需要项目信任，`--no-context-files` 可整体关闭；git worktree 有影子规避逻辑。**

文档证据：
- `docs/configuration.md:43`：*"Context files are separate from project `.pi` configuration. Pi loads them from the agent directory, the working directory, and its parent directories. A context file applies whenever Pi runs in its directory or anywhere below it."*
- `docs/configuration.md:45`：*"An `AGENTS.override.md` replaces `AGENTS.md` or `CLAUDE.md` only in the same directory. It does not suppress context files from the agent directory or other directories."*
- `docs/configuration.md:47`：*"Context-file discovery does not require project trust."*
- `docs/security.md:57`：*"Context files such as `AGENTS.override.md`, `AGENTS.md`, and `CLAUDE.md` load regardless of project trust unless you disable context loading."*

源码证据（`chunk-ORY5MLDF.js`）：
- `loadContextFileFromDir(dir)` 候选数组：`["AGENTS.override.md","AGENTS.md","AGENTS.MD","CLAUDE.md","CLAUDE.MD"]`，取第一个存在的普通文件。
- `loadProjectContextFiles({cwd, agentDir})`：先取 agent 目录文件，再从 cwd 沿 `dirname` 一路上溯到文件系统根，每目录取一个文件并 `ancestorContextFiles.unshift(...)` —— 最终注入顺序为 **[agent 目录文件, 最远祖先 … 最近父目录, cwd 文件]**（越靠近 cwd 越后注入、权重越靠后）。
- `findShadowedContextFile(cwd)`：git worktree 场景下，若 cwd 是 worktree 且主仓库根存在同名上下文文件，则跳过主仓库那份（worktree 自己的生效）。

`--approve` / `--no-approve` 与信任的关系见 F 节；要点：**context files 的加载不受信任门控**，`--approve` 只 gate `.pi/` 下的受保护资源与 `.agents/skills`。

### A3. system prompt 替换变量

**结论：不支持。`--system-prompt`/`--append-system-prompt`/SYSTEM.md/APPEND_SYSTEM.md 的内容不做任何 `{cwd}`、`{date}`、`{git}` 之类的变量替换；`cwd` 是 system prompt 的独立段，由 pi 自动注入。**

证据：
- `dist/core/system-prompt.js:70-109`：`promptSections.preamble = customPrompt`、`promptSections.addendum = appendSystemPrompt`、`promptSections.cwd = cwd.replace(/\\/g, "/")` —— 全程无插值调用。
- 模板变量（`$1`、`$@`、`${1:-default}` 等，`docs/prompt-templates.md`）**只适用 prompt 模板（/template 展开）**，不适用 system prompt。
- daemon 需要按任务注入动态内容（日期、仓库路径等）时，必须自行拼好文本再传 `--append-system-prompt`。

---

## B. Skills

**结论：skill = 含 SKILL.md 的目录（可递归发现）或单个 .md 文件；启动时只把 name/description/path 注入 system prompt，模型按需读全文；`--skill <path>` 可重复且不受 `--no-skills` 影响；print/RPC 模式照常加载；`/skill:name` 强制加载（RPC prompt/steer 中也会展开）。**

### B4. docs/skills.md 要点

- 规范：*"Pi implements the Agent Skills specification (agentskills.io). Most invalid fields produce warnings rather than stopping startup."*（`docs/skills.md:7`）
- 注入机制原文（`docs/skills.md:43-45`）：
  > "At startup, Pi scans configured skill locations and adds each skill's name, description, and path to the system prompt. It does not add the full instructions. When a task matches, the model reads `SKILL.md` and follows its instructions."
  即**只靠 description 路由**，全文由 agent 命中后用 read 工具读取。强制加载用 `/skill:name`，其后参数作为 user request 追加（`docs/skills.md:47-50`）。
- 位置与优先级（`docs/skills.md:59-63`）：
  - 默认位置：用户级 `<agent-dir>/skills/`、项目级 `cwd/.pi/skills/`（源码 `dist/core/skills.js:334-336`）；
  - 另支持 Agent Skills 标准位置 `~/.agents/skills/` 与 `.agents/skills/`；项目 `.agents/skills/` 从 working directory 沿祖先上溯，**到仓库根为止**；
  - 同名冲突：保留先发现者并报 collision（源码 `loadSkills` 的 skillMap 逻辑）；symlink 按 realpath 去重。
  - 补充：`<agent-dir>/skills`（用户级）优先于项目级仅因加载顺序在前；显式 `--skill` 路径在默认位置之后合并，同名时先到先得。
- frontmatter 字段（`docs/skills.md` 字段表）：`name`（命令/显示名，限小写字母数字连字符、≤64 字符、禁首尾/连续连字符）、`description`（≤1024，必填，无则不加载）、`license`、`compatibility`、`metadata`、`allowed-tools`（实验性）、`disable-model-invocation: true`（只能显式 `/skill:name` 调用，不进 prompt 注入）。
- 编辑后需 `/reload`（`docs/skills.md:89`）。
- `--no-skills`（`docs/cli.md:204-205`）：*"Disables discovered and configured skills. Explicit `--skill` paths still load."* 源码确认（`dist/core/resource-loader.js:441-443`）：`noSkills` 时仍 `mergePaths(cliEnabledSkills, additionalSkillPaths)` —— **显式 `--skill` 不受影响**。
- RPC/print 模式：skills 与其它资源一样在启动时加载（CLI 选项照常生效，`docs/rpc.md:18`）；`get_commands` 返回中 skills 以 `source:"skill"`、名前缀 `skill:` 出现；prompt/steer 中的 `/skill:name` 会在发送/入队前展开（`docs/rpc-commands.md` prompt/steer 节）。

### B5. 显式加载（daemon 写临时目录 + `--skill` 传入）

**结论：`--skill` 接受目录或单个 `.md` 文件；目录内 SKILL.md 会递归发现（含子目录），不必强制在目录根；单文件必须以 `.md` 结尾；不存在路径只告警不阻塞。**

源码证据（`dist/core/skills.js:316-400` `loadSkills`）：
- `stats.isDirectory()` → `loadSkillsFromDirInternal(resolvedPath, source, true)`：目录直接含 `SKILL.md` 即加载并停止下探（`skills.js:135-155`）；否则递归子目录找 `SKILL.md`（`skills.js:160-193`），同时**目录根层的普通 `.md` 文件也作为 standalone skill 加载**（`includeRootFiles=true`）。
- `stats.isFile() && resolvedPath.endsWith(".md")` → 单文件加载；否则告警 *"skill path is not a markdown file"*；不存在 → *"skill path does not exist"*。
- standalone `.md`（非 SKILL.md 命名）无有效 `description` 则静默不加载；SKILL.md frontmatter 解析失败告警并不加载。
- ignore 规则的作用范围（源码 `dist/core/skills.js:12,37-56`）：`IGNORE_FILE_NAMES = [".gitignore", ".ignore", ".fdignore"]`，且扫描以传入目录为 root 重新开始 —— **只有传入 skill 目录内部（子树）的 ignore 文件会生效，父目录（如所在项目）的 `.gitignore` 不影响显式 `--skill` 路径**；此风险只针对默认位置的自动发现。另外跳过 `.` 开头目录与 `node_modules`。

---

## C. MCP

**结论：配置在用户级 `~/.pi/agent/mcp.json` 与项目级 `.pi/mcp.json`（仅信任项目后读取），顶层 `{"mcpServers":{...}}`；server 在会话启动时后台连接，失败不阻塞启动；`pi mcp add/remove/list/login/logout` 可在无会话时管理；`--no-mcp` 单次运行禁用内置 MCP。**

### C6. 配置文件与 JSON 结构（docs/mcp.md）

- 位置（`docs/mcp.md:32`）：*"Pi reads user-level servers from `~/.pi/agent/mcp.json` and project servers from `.pi/mcp.json`. Project configuration is read only after project trust is granted. A project entry replaces a user-level entry with the same name."*（`docs/cli.md:356`：*"Project `.pi/mcp.json` files are only read for projects that are already trusted."*）
- JSON 结构（`docs/mcp.md:55-79`）：
  - 顶层 `{"mcpServers": { "<name>": {...} }}`；
  - stdio：`command`（单个可执行，非 shell 串）、`args`、`env`、`cwd`（相对值相对会话目录解析；`command`/`args`/`cwd` 支持 `~/` 前缀）；
  - HTTP：`url`、`headers`、`oauth`；**SSE transport 不支持**（`"sse"` 被拒绝，`docs/mcp.md:78-79`）；
  - `type` 可选（`stdio`/`http`/`streamable-http`，有 `command` 即 stdio、有 `url` 即 streamable HTTP）；
  - 通用：`timeout`（每请求秒数，默认 60，进度通知会重置）、`enabled:false`、`exposure`/`toolExposure`（codemode 默认 / deferred / direct / hidden 四档）、`description`（列入 system prompt 的 server 说明段）；
  - env/headers 值支持 `${VAR}` 与 `!command`（整值展开）；
  - 非法条目报告并跳过，不阻塞其它 server；server 名限 `[A-Za-z0-9_-]`，工具名 `mcp__<server>__<tool>`；仅 `-`/`_` 差异的两个名视为同名（第二个被拒）。
- `pi mcp` 子命令（实机 `pi mcp --help` + `docs/cli.md:347-356`）：
  - `pi mcp add <server> [opts] -- <command> [args...]`（`--env KEY=VALUE` 可重复、`--cwd`、`--header`、`--bearer-token-env-var`、`--oauth-*`、`--exposure`、`--description`）
  - `pi mcp add <server> --url <url>`；`pi mcp remove <server>`；`pi mcp list [--json]`（连接全部启用 server 并打印状态/工具/错误，失败 exit 1）；`pi mcp login/logout <server> [-l] [--timeout <seconds>]`
  - 默认写 `~/.pi/agent/mcp.json`；`-l/--local` 写当前目录 `.pi/mcp.json`。

### C7. RPC 模式下 MCP 行为

- 连接时机（`docs/mcp.md:100` 原文）：
  > "Pi connects every enabled server in the background when a session starts. A server's tools appear once it connects; … The first prompt waits up to 10 seconds only for servers with `direct` tools … HTTP network errors and transient statuses (408, 429, and 5xx) are retried twice. A dropped connection is shown as disconnected and reconnects on the next call."
  **启动非阻塞**：后台连接；仅当模型要用 `direct` 工具时首条 prompt 最多等 10 秒；codemode 脚本调用时按需等待对应 server。
- 超时：每请求 `timeout`（默认 60s，进度通知重置）。
- `--no-mcp`（`docs/cli.md:201`）：*"Disables the built-in MCP support for this run: no servers connect, and there are no MCP tools or /mcp."* 也可 settings `"extensions": ["-builtin:mcp"]` 永久禁用；装了替换内置 MCP 的扩展（如 pi-mcp-adapter）时 pi 不读 mcp.json（`docs/mcp.md:268`）。
- RPC 协议层面：**没有**任何 MCP 相关命令或事件（见 D 节命令全表）；工具执行统一走 `tool_execution_start/update/end` 事件（`docs/json.md:100-108`）。工具结果 >20KB 截断、全文落临时文件（`docs/mcp.md:234`）。日志在 `~/.pi/agent/mcp.log`（>5MB 轮转 `.1`）。
- 扩展可 `pi.registerMcpServer(name, config)` 动态注册 server（`docs/mcp.md` 扩展章节）——这是 daemon 运行期注入 MCP 的唯一通道。

---

## D. RPC 模式

**结论：CLI 启动参数完整决定 RPC 会话形态；运行期命令集固定（32 个），没有改 system prompt / 加载 skill / 增删 MCP 的命令；steer = 在当前 assistant 回合的工具调用执行完、下一次 LLM 调用前投递的插队 user 消息。**

### D8. 启动参数与运行期命令

- 启动：`pi --mode rpc`（常配 `--no-session`）；*"Normal CLI options still select the working folder, model, tools, resources, and session behavior"*（`docs/rpc.md:18`）——即 A/B/C 节的全部 flags 在 RPC 下同样生效。RPC 拒绝 `@file` 参数，prompt 走 `prompt` 命令。
- 协议：stdout JSONL（严格按 LF 分帧，文档警告不要用按 `\n` 以外分行符的 readline）；诊断走 stderr；响应可带 `id` 关联；要等 `agent_settled` 事件才算平息（`docs/rpc.md:69-71`）。
- **命令全表**（`dist/modes/rpc/rpc-types.d.ts` 实测枚举 + `docs/rpc-commands.md`）：
  `prompt, steer, follow_up, abort, clear_queue, new_session, switch_session, fork, clone, get_fork_messages, get_entries, get_tree, get_messages, get_last_assistant_text, get_state, get_commands, get_session_stats, export_html, set_session_name, set_model, cycle_model, get_available_models, set_thinking_level, cycle_thinking_level, get_available_thinking_levels, set_steering_mode, set_follow_up_mode, compact, set_auto_compaction, set_auto_retry, abort_retry, bash, abort_bash`
  —— **确认不存在**：改 system prompt、加载 skill、增删 MCP server 的运行期命令。这些只能在进程启动前通过 CLI 参数/配置文件/环境变量定型。
- `get_state` 返回：model、thinkingLevel、isStreaming、isCompacting、steeringMode、followUpMode、sessionFile、sessionId、sessionName、autoCompactionEnabled、messageCount、pendingMessageCount 等。
- steer 语义确认（`docs/rpc-commands.md` steer 节原文）：
  > "Queue a steering message while the agent is running. It is delivered **after the current assistant turn finishes executing its tool calls, before the next LLM call**."
  disposition：`handled`（扩展输入处理器消费）或 `queued`；不保证仍留在队列。`follow_up` 则等 agent 完全停止后才投递。流式中 `prompt` 需带 `streamingBehavior: "steer"|"followUp"`，否则报错。扩展命令 `/name` 在 steer 中不允许（用 prompt）；`/skill:name` 与 `/template` 会被展开。
- bash 命令输出默认作为 UserMessage（`` Ran `cmd` ``+output）在下一条 prompt 前注入上下文（`excludeFromContext` 可排除）。

### D9. 扩展概览（docs/extensions.md）

- `--no-extensions`（`docs/cli.md:198-199`）：*"Disables discovered, configured, and built-in extensions. **Explicit `-e` paths still load**, so `pi -ne -e builtin:mcp` keeps only the built-in MCP support."* —— 文档与 help（*"explicit -e paths still work"*）一致。源码同样把 `-e` 路径计入 `cliEnabledExtensions`，不受 `noExtensions` 影响。
- 扩展位置（`docs/extensions.md:74-88`）：`~/.pi/agent/extensions/*.ts|*.js`（全局，含 `*/index.ts` 子目录与 `package.json` 的 `pi.extensions` manifest 三种布局）、`.pi/extensions/...`（项目级，信任后加载）；发现只深入一层；settings 的 `extensions`/`packages` 数组可追加路径（支持 `npm:`/`git:` 包源）。
- **daemon 注入统一扩展的最小做法**：写**一个 `.ts`（或 `.js`）文件**（`export default function (pi: ExtensionAPI) { ... }`，见 `docs/extensions.md:70-100` Quick Start），每次启动加 `-e /abs/path/telemetry.ts`。文件无需放进任何约定目录（`-e` 是显式路径）；可配合 `--no-extensions` 达到「只加载 daemon 自己的扩展」的干净环境。
- RPC 下的自定义上报通道：扩展内 `pi.appendEntry(customType, data)`（`docs/extensions.md:1683-1689`）→ RPC 事件流出现 `entry_appended`（`docs/json.md:122`：*"An extension appended a custom session entry through `pi.appendEntry()`"*）。`pi.sendMessage` 则注入 LLM 上下文。扩展 handler 抛错会产生 `extension_error` 事件（`docs/json.md:190-193`）。注意 `ctx.ui.custom()` 在 RPC 下返回 undefined（`docs/rpc-extension-ui.md:16,25`），TUI 专属 UI 不可用。
- 扩展生命周期：factory 返回 Promise 会在启动继续前 await（`docs/extensions.md:213`）；`session_start`（reason: startup/reload/new/resume/fork）与 `session_shutdown`（quit/reload/new/resume/fork）事件可用于会话级资源管理（`docs/extensions.md:378-393`）；`resources_discover` 事件可追加 skill/prompt/theme 路径（`docs/extensions.md:450`）。

---

## E. 环境变量与目录

**结论：`PI_CODING_AGENT_DIR` 可以把整个 agent 配置根（settings/mcp.json/skills/extensions/SYSTEM.md/会话默认位置/trust.json 等全部）重定向到任意目录 —— 这是 daemon 给每个任务/agent 独立配置目录的官方开关；没有审批类环境变量，审批只靠 `--approve/--no-approve` 与 `defaultProjectTrust` 设置。**

### E10. 相关 `PI_*` 变量清单（docs/environment-variables.md）

| 变量 | 作用 | 出处 |
|---|---|---|
| `PI_CODING_AGENT_DIR` | **覆盖配置目录**（默认 `~/.pi/agent`）；SDK 侧对应 `agentDir` 选项 | `docs/environment-variables.md:81`、`docs/configuration.md:9` |
| `PI_CODING_AGENT_SESSION_DIR` | 覆盖会话存储目录；被 `--session-dir` 覆盖（sessionDir 设置又被它覆盖） | environment-variables 表 |
| `PI_PACKAGE_DIR` | 包目录覆盖 | 同上 |
| `PI_OFFLINE` | 禁自动网络活动（含模型目录刷新）；等价 `--offline` | `docs/environment-variables.md:84` |
| `PI_SKIP_VERSION_CHECK` | 禁 pi.dev 版本检查（离线场景配套） | 同上 |
| `PI_SELF_UPDATE_COMMAND` / `PI_TELEMETRY` / `PI_CODEMODE_MAX_WORKERS` / `PI_CACHE_RETENTION` | 自更新命令 / 遥测 / codemode worker 数（默认 2，每 worker 256MB）/ 缓存保留 | 同上 |
| `AI_AGENT=pi`、`PI_CODING_AGENT=true` | pi 自身在 CLI/RPC 入口设置的进程标记，供子进程识别宿主（SDK 嵌入不自动设） | `docs/environment-variables.md:5` 附近 |
| `PI_SESSION_ID` / `PI_SESSION_FILE` / `PI_PROVIDER` / `PI_MODEL` / `PI_REASONING_LEVEL` | 注入 bash 工具子进程环境（每次命令开始时解析；不注入用户 `!`/`!!` 命令） | `docs/environment-variables.md:26-27` |
| `HTTP_PROXY`/`HTTPS_PROXY`、`VISUAL`/`EDITOR` 及 `PI_CLEAR_ON_SHRINK` 等显示类 | 常规终端/代理控制 | 同表 |

**不存在** `PI_ALLOW_*`、`PI_SKIP_APPROVAL` 之类审批环境变量；审批控制面只有：CLI `--approve/--no-approve`、扩展 `project_trust` 事件、`~/.pi/agent/trust.json` 已存决定、全局设置 `defaultProjectTrust`。

### 项目本地 `.pi` 目录发现规则（docs/configuration.md + security.md）

- 项目配置固定位于**工作目录**（即进程 cwd）下 `.pi/`，*"loads after project trust is granted. The only exception is `sessionDir`, which Pi reads before resolving trust"*（`docs/configuration.md:3`）。**没有**沿目录树向上搜索 `.pi/` 的逻辑（与 context files 不同）。
- `.pi/` 下可加载：`settings.json`、`mcp.json`、`SYSTEM.md`、`APPEND_SYSTEM.md`、`extensions/`、`skills/`、`prompts/`、`themes/`（`docs/configuration.md:32-34`）；哪些条目受信任门控见 F 节（裸 `.pi` 目录本身不触发信任判定，`docs/security.md:45`）。
- 另有 Agent Skills 标准位置 `.agents/skills/`（cwd 及祖先，止于仓库根）与用户级 `~/.agents/skills/`（始终视为受信任用户资源，`dist/core/trust-manager.js:152-175`）。
- 会话目录判定顺序：`--session-dir` > `PI_CODING_AGENT_SESSION_DIR` > settings `sessionDir`（相对路径相对工作目录解析；此项信任前读取）。

### 隔离方案要点

把 `PI_CODING_AGENT_DIR` 指向 daemon 为某任务生成的目录，即可获得完全隔离的：settings.json、mcp.json、skills/、extensions/、SYSTEM.md、APPEND_SYSTEM.md、AGENTS.md（用户级上下文）、trust.json、会话存储。注意该目录**内部会**按「agent 目录 = 用户级」语义整体加载（不受项目信任门控）。

---

## F. 安全

**结论：pi 以启动用户全部权限运行、无内置沙箱，默认逐个审批工具调用；`--tools` 整体替换/`+/-` 增删、`--exclude-tools` 最后生效；项目信任（trust）gate 的是 `.pi/` 下受保护资源与项目 `.agents/skills`，RPC 等非交互模式无信任提示，必须用 `--approve/--no-approve` 显式表态。**

docs/security.md 全文要点：

- 权限模型：*"Pi runs with the full permissions of the OS user who starts it"*；工具调用默认逐个审批；无内置沙箱，隔离靠容器/专用用户（另有 `docs/containerization.md`）。prompt injection 风险有专节声明；*"Project trust does not limit what tool calls can access or affect"*（信任 ≠ 工具权限）。
- 工具白名单（`docs/cli.md:122-128`）：
  - `--tools <list>`：纯名称列表 = **整体替换**默认选择（默认 `read,bash,edit,write`）；`+name/-name` 条目 = 在默认选择上增删；`*` 通配；MCP 工具默认保留，除非条目以 `mcp__` 开头；
  - `--exclude-tools`：最后生效的黑名单（可含 MCP 工具）；
  - `--no-built-in-tools`：仅关内置工具；`--no-tools`：全关（扩展/自定义/MCP 也没了）。
- YOLO/自动批准：安全文档未提供“全跳过审批”的官方开关；实际宽松化途径是容器/权限门扩展（`tool_call` handler 可 block）。本文不展开。
- 项目信任（trust）：
  - 保护对象：`.pi/settings.json`、`.pi/mcp.json`、`.pi/extensions|skills|prompts|themes`、`.pi/SYSTEM.md`、`.pi/APPEND_SYSTEM.md`，以及 cwd 或祖先目录的项目 `.agents/skills`（源码确认：`dist/core/trust-manager.js:152-175`，`~/.agents/skills` 始终视为用户资源不参与判定）；**裸 `.pi` 目录不触发信任判定**（`docs/security.md:45`）。
  - 决定顺序（`docs/security.md:61-65`）：① CLI `--approve`/`--no-approve`（最优先）→ ② 扩展 `project_trust` 事件（首个返回 yes/no 者拥有决定权）→ ③ 已保存决定 `~/.pi/agent/trust.json`（按当前目录或最近父目录取最近的决定）→ ④ 全局 `defaultProjectTrust` 设置（默认 `"ask"`；**只能设在 agent 目录 settings**，`docs/settings.md`）。
  - 非交互模式（`docs/security.md:77-82` 原文）：
    > "Print, JSON, and RPC modes cannot show the built-in trust prompt. If no command-line override, extension, or saved decision applies: `defaultProjectTrust: "always"` loads protected project resources. `"ask"` or `"never"` skips them. **Use `--approve` or `--no-approve` when an automated run needs an explicit one-time decision.**"
  - context files（AGENTS.md 等）**不受信任门控**，拒绝信任也照常加载（`docs/security.md:57`）——daemon 必须把工作目录当作不可信输入对待。
  - `sessionDir` 在信任判定前读取（不可被 `--no-approve` 撤回）。

---

## 对 daemon 集成的启示

1. **每-agent 配置隔离是官方能力**：`PI_CODING_AGENT_DIR=<任务目录>` 一刀切重定向全部用户级配置（settings/mcp.json/skills/extensions/SYSTEM.md/trust.json），daemon 无需碰真实 `~/.pi`。
2. system prompt 定制走 `--append-system-prompt`（可重复、支持文件路径）最安全；`--system-prompt` 是**替换**默认 prompt（连默认工具说明段一起换掉），仅在要完全接管时用。
3. `--append-system-prompt` 内容**不做变量替换**；日期/cwd/仓库等动态信息要 daemon 自己拼好再传。
4. AGENTS.md/CLAUDE.md 从 cwd 及**全部祖先**加载、且**不受信任门控、不受 `--no-approve` 影响**：daemon 选择任务工作目录时要意识到祖先链上的上下文文件会混入；`--no-context-files` 可整体关闭。
5. skill 按需注入：启动只注入 name/description/path，全文由模型自行 read —— daemon 只需保证 SKILL.md 目录可被进程读到；用 `--skill <dir-or-.md>` 显式下发，**不受 `--no-skills` 影响，也不受所在项目 `.gitignore` 影响**（ignore 规则只看传入目录子树内的 `.gitignore/.ignore/.fdignore`，见 B5）；只需避免目录内部自带 ignore 文件误伤内容。
6. `/skill:name` 在 RPC 的 prompt/steer/follow_up 中都会展开 —— daemon 可以用普通 prompt 文本强制加载某个 skill。
7. MCP server 配置是**启动期定型**：要么预写 `<agent-dir>/mcp.json`（配合 PI_CODING_AGENT_DIR 天然隔离），要么用项目 `.pi/mcp.json` + `--approve`；**运行期没有任何增删 MCP 的 RPC 命令**。启动是非阻塞后台连接，失败不阻塞会话。
8. SSE transport 不支持；远程 server 用 streamable HTTP（`url`），本地用 stdio（`command/args/env/cwd`）。
9. RPC 运行期可调的只有：model、thinking level、steering/followUp 模式、auto-compaction、auto-retry、会话切换/fork/compact —— daemon 的运行期控制面以此为准，改 prompt/资源必须重启进程。
10. steer 语义 = 当前回合工具执行完、下次 LLM 调用前插队（等效下一条 user 消息但更及时）；`follow_up` = 完全停止后追加；判平息要等 `agent_settled` 事件而非 prompt 响应。
11. 统一扩展（事件上报等）最小做法：一个 `.ts` 文件 + 每次启动 `-e /abs/path.ts`；`--no-extensions` 下 `-e` 依然生效，可营造“只有 daemon 扩展”的干净环境；自定义数据经 `pi.appendEntry` → RPC `entry_appended` 事件回传 daemon。
12. 非交互模式（RPC/print）**没有信任提示**：若工作目录含受保护项目资源且无已存决定，`--approve`（信任）或 `--no-approve`（忽略）必须二选一显式给出，否则按 `defaultProjectTrust`（默认 ask → 跳过）处理。
