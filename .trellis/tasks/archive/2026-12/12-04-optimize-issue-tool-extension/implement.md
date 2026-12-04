# Implement: 优化 nontica 临时扩展注入（静态化 + 工具分层 + 凭据治理）

任务：`.trellis/tasks/12-04-optimize-issue-tool-extension` · 状态：planning

## 前置

- 设计依据：`design.md`（本目录）；背景调研：`research/pi-runtime-tool-injection.md`
- 涉测文件现状：`internal/daemon/issue_tool_extension_node_test.go`（node 直跑生成 JS 的既有基建，改造后继续用）；`internal/agent/pi_test.go:348-415`（argv 黄金断言）

## 执行清单（按依赖序）

### Step 1 — 静态资产：`internal/daemon/assets/nontica-issue-tools.js`（纯新增）
- 平移 `issue_tool_extension.go:111-428` 的运行时（`callServer`、`runIssue`、`createProject`、`listProjects`、`updateProject`、`deleteProject`、自引用守卫、isError 处理）
- 配置改读 `process.env.NONTICA_*`（变量表见 design.md §2.2）；必填缺失（`NONTICA_SERVER_URL`/`NONTICA_TOKEN`）→ 工厂函数 throw
- 注册 `nontica_run_issue`（参数同旧 `run_issue`）、`nontica_create_issue`（仅 `NONTICA_PROJECT_ID` 非空时注册，参数同旧 `create_issue`）
- 注册 `nontica_api`：`{action: "create_project"|"list_projects"|"update_project"|"delete_project", ...payload}`，per-action 校验函数（错误文案含期望字段）
- 验证：`node --check` 语法通过；本步不接线，编译不受影响

### Step 2 — 静态资产：`internal/daemon/assets/nontica-mcp.js`（纯新增）
- `JSON.parse(process.env.NONTICA_MCP_SERVERS || "[]")` → 逐条 `pi.registerMcpServer(entry.name, entry.config)`；`exposure` 缺省填 `"direct"`（平移 `mcp_extension.go:96-103` 行为与注释）
- 验证：`node --check`；空/非法 JSON → throw

### Step 3 — 解包器：`internal/daemon/extension_assets.go`（纯新增）
- `//go:embed assets/nontica-issue-tools.js assets/nontica-mcp.js`
- `ensureIssueToolExtensionPath(logger)` / `ensureMCPExtensionPath(logger)`：目标 `~/.nontica/extensions/`；字节一致跳过，否则 `tmp+rename` 原子替换；`sync.Mutex` 防并发；daemon 启动预热 + handleTask lazy retry
- 验证：`go test ./internal/daemon/ -run TestEnsure`（新增单测：首次写、幂等跳过、内容变化替换）

### Step 4 — env 通道：`internal/agent/`
- `agent.go` `ExecOptions` 新增 `Env []string`（注释：追加到 pi 进程 os.Environ() 之上）
- `pi.go:276` `cmd.Env = append(os.Environ(), opts.Env...)`
- 验证：`go test ./internal/agent/`

### Step 5 — 编排改造：`internal/daemon/daemon.go:688-741`
- 删 `writeMCPExtension` / `writeIssueToolExtension` 调用与 `defer remove*`
- 改为：ensure 固定路径 → `env` 组装（8 个 NONTICA_* 标量 + 有 MCP 时 `NONTICA_MCP_SERVERS=<json>`）→ 塞进 `executeTaskAttempt` 的 `ExecOptions`（`daemon.go:1166-1188`）
- `issueToolsEnabled` 闸门与无 token brief 分支保留不动
- 验证：`go build ./...`；新增 env 组装单测（issueToolsEnabled×project 有无×MCP 有无的组合断言）

### Step 6 — 删除旧渲染层
- 删 `internal/daemon/issue_tool_extension.go` 的常量与 `writeIssueToolExtension` / `issueToolConfigScript` / `jsString` / `removeIssueToolExtension`
- 删 `internal/daemon/mcp_extension.go` 的对应物（`mcpServerEntryJSON` / `mcpTransport` 平移逻辑进 Step 2 的 Go 侧序列化：daemon 组 env 时把 `protocol.MCPServerConfig` 序列化为 `[{name, config}]` JSON）
- 验证：`go build ./...` 全绿；`grep -rn "jsString\|MkdirTemp.*nontica-" internal/` 无残留

### Step 7 — 文案与注释同步
- `prompt_files.go:39,45,47` brief：新工具名 + `nontica_api` 一句话用法
- 注释 5 处（`prompt_files.go:62`、`daemon.go:711-712`、`config.go:54` 等）+ desktop 3 处注释（`ConversationsPage.tsx:35`、`ConversationList.test.tsx:126`、`main/config.ts:94`）
- 验证：grep 旧工具名仅允许出现在任务/研究文档

### Step 8 — 测试改造
- `issue_tool_extension_node_test.go` 重写：node 直跑 embed 文件——工厂加载冒烟（env 齐全 → 3 工具注册）、必填 env 缺失 → throw、`nontica_api` 4 action 分发与校验错误、`create_issue` 条件注册（有/无 `NONTICA_PROJECT_ID`）
- MCP loader node 测试：env JSON → registerMcpServer 冒烟 + exposure 缺省 direct + 非法 JSON throw
- `pi_test.go:348-415` 黄金断言：`-e` 路径改固定解包路径期望；新增 `Env` 字段不进 argv 断言（env 不影响 argv）
- 验证：`go test ./...`

### Step 9 — README：`README.md:33` 段落
- 补 issue 工具扩展 `-e` 注入 + env 凭据机制（`NONTICA_*` 不落盘）+ `~/.nontica/extensions/` 说明
- 验证：通读段落与代码一致

## 验收命令（全部步骤完成后）

```bash
go build ./... && go vet ./...
go test ./...
grep -rn "nontica-issue-tools-\|nontica-mcp-\|jsString" internal/ cmd/   # 无渲染残留
# AC2 抽查：确认 daemon 无任何把 token/HumanToken 写入文件的路径
grep -rn "WriteFile" internal/daemon/ | grep -v "_test\|prompt_files\|session\|outbox\|pending-terminal"
```

## 风险文件 / 回滚点

| 文件 | 风险 | 回滚锚 |
|---|---|---|
| `internal/daemon/daemon.go` | 编排主干，改动集中 :688-741 + :1166-1188 | Step 5 独立 commit |
| `internal/agent/pi.go` | env 注入点 :276，错改会影响所有任务 | Step 4 独立 commit |
| `internal/daemon/assets/*.js` | 模型直接消费的工具语义 | Step 1/2 与测试同 commit |

建议提交切分：Step 1-4（基建+通道，不改行为）→ Step 5-6（切换链路）→ Step 7-9（文案+测试+文档）。任一步失败可独立 revert，不影响已合入部分。

## task.py start 前检查

- [ ] PRD 收敛 pass 完成（无重复事实、无已答复 open question）
- [ ] implement.jsonl / check.jsonl 至少各 1 条真实条目（本任务为 sub-agent 派发模式）
- [ ] 用户 review 三件套并同意 start
