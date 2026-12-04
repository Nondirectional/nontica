# Design: 优化 nontica 临时扩展注入（静态化 + 工具分层 + 凭据治理）

任务：`.trellis/tasks/12-04-optimize-issue-tool-extension` · 状态：planning

## 0. 现状 → 目标（一句话）

**现状**：daemon 每次任务用 Go 字符串模板把 ~300 行 JS（含明文 token / MCP 凭据）渲染进 `/tmp/nontica-*`，经 `-e` 植入 pi。
**目标**：扩展 JS 变为 `go:embed` 静态资产（一次解包、可 lint、node 直测），全部动态配置（含凭据）改经环境变量注入 pi 进程，工具面收敛为 `nontica_run_issue` / `nontica_create_issue` / `nontica_api`。

## 1. 架构与边界

```
改造前（写盘链路，每任务一次）：
  handleTask → writeIssueToolExtension(Go 模板+token) → /tmp/nontica-issue-tools-*/nontica-issue-tools.js
            → writeMCPExtension(Go 模板+server JSON)   → /tmp/nontica-mcp-*/nontica-mcp.js
            → defer remove*（best-effort）→ argv -e <tmp 路径>

改造后（静态链路，daemon 生命周期一次 + 每任务 env）：
  ensureUnpacked: go:embed assets → ~/.nontica/extensions/nontica-issue-tools.js / nontica-mcp.js
                   （幂等：字节一致跳过；变化则 tmp+rename 原子替换；文件 0644——无凭据）
  handleTask → 组装 NONTICA_* env + argv -e <固定路径>
  pi.go:276  → cmd.Env = os.Environ() + opts.Env
  扩展 JS    → process.env 读取配置 → pi.registerTool / pi.registerMcpServer
```

边界不变的部分（明确不做）：
- prompt 文件（brief / agent / project instruction）继续走 0600 临时文件 + defer remove——内容是任务简报非凭据，机制已达标
- `internal/agent` 的 RPC 协议层（session lock、进程组、steer/abort）不动
- pi 上游零改动

## 2. 组件设计

### 2.1 静态资产 `internal/daemon/assets/`

| 文件 | 内容 |
|---|---|
| `nontica-issue-tools.js` | `export default function (pi) {...}`：注册 `nontica_run_issue`、`nontica_create_issue`（仅当 `NONTICA_PROJECT_ID` 非空）、`nontica_api`；HTTP 运行时沿用现有 `callServer`（`AbortSignal.timeout(15000)`、Bearer、服务端错误 → `isError:true`） |
| `nontica-mcp.js` | `export default function (pi) {...}`：`JSON.parse(process.env.NONTICA_MCP_SERVERS || "[]")` → 逐条 `pi.registerMcpServer(entry.name, entry.config)`；格式非法时 throw（扩展加载失败，任务 fail，日志可见） |

现有 `issue_tool_extension.go:111-428` 的运行时函数（`callServer`/`runIssue`/`createProject`/...）整体平移进资产文件；`jsString` 渲染层与 header/footer 常量删除。

### 2.2 env 契约（daemon → pi 进程）

| 变量 | 来源 | 空值语义 |
|---|---|---|
| `NONTICA_SERVER_URL` | `cfg.ServerURL`（JS 侧 trim 尾 `/`） | 必填，空则扩展 throw |
| `NONTICA_TOKEN` | `cfg.HumanToken` | 空 = 不注入扩展（沿用现有闸门） |
| `NONTICA_WORKSPACE_ID` / `NONTICA_PROJECT_ID` / `NONTICA_PROJECT_ROOT` | task 字段 | project 空串 → `nontica_create_issue` 不注册 |
| `NONTICA_CONVERSATION_ID` / `NONTICA_ISSUE_ID` / `NONTICA_TASK_ID` / `NONTICA_AGENT_ID` | task 字段 | `NONTICA_ISSUE_ID` 非空 → run_issue 自引用守卫生效 |
| `NONTICA_MCP_SERVERS` | `task.AgentMCPServers` JSON（Go 侧序列化） | 空串 = 不加载 mcp 扩展 |

- 通道：`ExecOptions` 新增 `Env []string`（`internal/agent/agent.go`），`pi.go:276` 改 `cmd.Env = append(os.Environ(), opts.Env...)`。agent 层保持通用（不硬编码 NONTICA_*），变量名归属 daemon 层。
- 安全性论证：env 泄露面为 `/proc/<pid>/environ`（同 uid），pi 本就是 daemon 用户的子进程、token 本就在其可达范围；对比现状（`/tmp` 持久文件、SIGKILL 残留无清扫、macOS 休眠落盘）严格改善。

### 2.3 工具面（Q2/Q4 决议）

| 工具 | exposure | 参数 | 旧行为映射 |
|---|---|---|---|
| `nontica_run_issue` | direct（独立注册） | `{issue_id, prompt?}` | 原 `run_issue` 原样 |
| `nontica_create_issue` | direct（独立注册，`NONTICA_PROJECT_ID` 非空时） | 原 `create_issue` 参数 | 原「project 内运行才渲染」内移为 JS 条件注册 |
| `nontica_api` | direct（独立注册） | `{action: enum[create_project/list_projects/update_project/delete_project], ...payload}` | 4 个独立工具合并；`payload` 为宽松 object，JS 内 per-action 独立校验函数（缺字段/类型错 → 明确错误文案，不 throw） |

`nontica_api` 的 action 误选兜底：description 里写清各 action 的一句话语义；校验错误信息含期望字段列表。

### 2.4 解包器 `internal/daemon/extension_assets.go`（新）

- 路径：`~/.nontica/extensions/`（与 `config.go:82,91` 的 `~/.nontica/` 约定一致）
- `ensureIssueToolExtensionPath(logger) (string, error)` / `ensureMCPExtensionPath(...)`：读 embed → 字节比对已存在文件 → 一致跳过 / 不一致 `tmp+rename` 原子替换；`sync.Mutex` 防并发（多 slot 并发任务）
- 时机：daemon 启动时预热一次（失败仅 warn），`handleTask` 需要时 lazy retry（预热失败不应阻止后续任务）
- 每任务不再有 `defer remove*`——扩展文件常驻，内容无凭据

### 2.5 argv 变化（`internal/agent/pi.go` buildPiArgs）

- `MCPExtensionPath` 语义不变（非空 → `-e builtin:mcp -e <path>`），但 path 由 `/tmp/...` 变为固定解包路径
- `ExtensionPaths` 同理（issue tools 走这里，固定路径）
- argv 形态与顺序不变 → `pi_test.go` 黄金断言只改路径期望值

### 2.6 编排变化（`internal/daemon/daemon.go:666-741`）

- `issueToolsEnabled` 闸门保留（决定 -e 与 NONTICA_* env；无 token 时 brief 照旧告知无工具）
- `writeMCPExtension` 段替换为：`mcpExtPath = ensureMCPExtensionPath()` + `env` 追加 `NONTICA_MCP_SERVERS=<json>`
- `writeIssueToolExtension` 段替换为：`issueToolPath = ensureIssueToolExtensionPath()` + env 追加 8 个 NONTICA_* 标量
- 删除：`issue_tool_extension.go`、`mcp_extension.go` 的渲染函数族 + `defer remove*` + `jsString`

## 3. 数据流（一条 issue 对话 turn，改造后）

```
claim → handleTask
  brief 决策: issueToolsEnabled = (ConversationID||IssueID) && HumanToken
  → writePromptFiles（不变）
  → ensureIssueToolExtensionPath → -e ~/.nontica/extensions/nontica-issue-tools.js
      env: NONTICA_SERVER_URL/TOKEN/WORKSPACE_ID/PROJECT_ID/PROJECT_ROOT/
            CONVERSATION_ID/ISSUE_ID/TASK_ID/AGENT_ID
  → [有 agent MCP] ensureMCPExtensionPath → -e builtin:mcp -e ~/.nontica/extensions/nontica-mcp.js
      env: NONTICA_MCP_SERVERS=<json>
  → ExecOptions{ExtensionPaths, MCPExtensionPath, Env, ...}
  → pi 进程: 扩展加载 → process.env 读取 → registerTool×3 (+registerMcpServer×N)
```

## 4. 兼容性与迁移

- **工具改名**：每次任务都是新 pi 进程，无旧会话兼容负担；进行中 run 恢复时模型自适应新工具表
- **brief 文案**：`prompt_files.go:39,45,47` 同步新名 + `nontica_api` 用法一句话；注释 5 处 + desktop 3 处顺带更新
- **残留清理**：旧 `/tmp/nontica-*` 交系统清扫（无凭据新机制后该问题消失）
- **`exposure:"direct"` 语义覆盖保留**：`nontica-mcp.js` 里 `entry.config.exposure || "direct"`（平移 `mcp_extension.go:96-103` 行为与注释）

## 5. 权衡记录

| 决策 | 备选 | 选择理由 |
|---|---|---|
| MCP 配置走 env 单条 JSON | 静态 loader 读 JSON 文件 | 文件仍落盘含凭据，违背 P2 目标；20 server 上限 × env ~128KB/条 容量足够 |
| 解包到 `~/.nontica/extensions` 常驻 | 每任务写 /tmp | 无 per-task IO、无残留清理需求；内容无凭据，常驻无害 |
| `nontica_api` 手写 per-action 校验 | zod/TypeBox 结构化 union | pi 扩展内无现成 schema 工具链；4 action 参数简单，手写校验函数 + 明确报错即可 |
| `create_issue` JS 内条件注册 | daemon 条件渲染（现状） | 静态化后渲染层消失；条件注册逻辑内移一处，行为不变 |
| env 注入而非 argv 传配置 | `--define`/`-e` 内联配置 | argv 会出现在 `ps` 输出（更宽泄露面）；env 是标准做法 |

## 6. 回滚

单 commit 还原即可：渲染函数族在 git 历史；`~/.nontica/extensions/` 两个静态文件残留无害（无凭据），可手动删。无 DB/协议变更，daemon+server 可独立回滚。

## 7. 风险与缓解

| 风险 | 缓解 |
|---|---|
| env 变量名拼错 → 扩展静默读空 | JS 侧对必填变量做存在性检查并 throw（任务 fail 日志可见，而非静默 401） |
| `nontica_api` action 误选 | description 一句话语义 + 校验错误含期望字段 |
| 并发任务下解包竞态 | ensure 函数 mutex + 原子 rename |
| BM25/中文检索（未选方案） | 已规避（选 A） |
