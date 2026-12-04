# PRD: 优化 nontica 临时扩展注入（静态化 + 工具分层 + 凭据治理）

状态：planning 完成（三件套齐备：prd / design / implement，等 review 后 `task.py start`）

## 背景

daemon 每次任务运行前用 Go 字符串模板渲染两个临时 ESM 扩展写入 `/tmp`（0600），经 `-e` 植入 `pi --mode rpc` 子进程：

- **issue/project 工具扩展**：`internal/daemon/issue_tool_extension.go`（工具 `run_issue` / `create_project` / `list_projects` / `update_project` / `delete_project`，project 内运行追加 `create_issue`）
- **MCP 服务器扩展**：`internal/daemon/mcp_extension.go`（`pi.registerMcpServer(...)`，配合 `-e builtin:mcp`）

完整调研见 `research/pi-runtime-tool-injection.md`。

## 痛点（调研确认）

| # | 痛点 | 证据 |
|---|---|---|
| P1 | ~300 行 JS 混在 Go 字符串常量里，无 lint / 语法高亮 / 类型检查 | `issue_tool_extension.go:111-428` |
| P2 | 临时文件含明文 human token / MCP 凭据；`defer remove` 是 best-effort，daemon SIGKILL 后 `/tmp/nontica-*` 残留且无孤儿清扫 | `issue_tool_extension.go:85`、`daemon.go:688-741` |
| P3 | 6 个工具全量 `direct` 注册，每 turn 占用模型工具表 token | `daemon.go:710-741` |
| P4 | 工具名无 `nontica_` 前缀，开「继承 Pi 扩展」时第三方同名工具静默覆盖 | `agent-session.js:3010-3040` 覆盖机制 |
| P5 | README 启动参数一节未提 issue 工具扩展也会 `-e` 注入 | `README.md:33` |

## 已确认的技术事实

- pi `ToolExposure = "direct" | "model-only" | "codemode" | "deferred" | "hidden"`（pi `dist/core/extensions/types.d.ts:420`）
- pi 内置 `builtin:tool-search` 扩展可按需发现 `codemode`/`deferred` 工具（BM25 检索 → 声明激活），平时不占工具表（`dist/extensions/tool-search/tool.js:216-217`）
- pi 扩展工厂形态：`export default function (pi) {...}`，加载链 `resource-loader.js:426` → `loader.js:512-545`
- `--append-system-prompt` 值若为存在的文件路径则读文件，否则当字面文本 → nontica 指令一律走 0600 临时文件
- issue 工具注入条件：`(ConversationID != "" || IssueID != "") && HumanToken != ""`（`daemon.go:666`）；无 token 时 brief 告知模型无工具
- nontica 生成 MCP 扩展时强制 `exposure: "direct"`，与 pi `mcp.json` 缺省 `codemode` 不同（`mcp_extension.go:96-103`，有意语义覆盖）

## 用户已同意的方向（2026-12-04 讨论）

1. 扩展 JS 静态化：抽成 `go:embed` 独立 `.js` 文件，可 lint / 高亮 / node 测试跑真文件
2. 凭据走 env：`NONTICA_TOKEN` 等环境变量注入 pi 进程，不再渲染进 `/tmp` 文件
3. 工具分层（已定案，见 Q2/Q4）：`nontica_run_issue` / `nontica_create_issue` 保持独立 `direct`（高频）；低频管理类合并为单工具 `nontica_api`（action 分发）
4. 工具名加 `nontica_` 前缀防冲突
5. 补 README `-e` 注入说明
6. skill 化一期不做（工具描述写清后边际收益小，未来流程指导复杂化再评估）

## 需求（草案，随问答细化）

- R1 静态扩展：issue 工具扩展 JS 从 Go 字符串迁移到 `go:embed` 的 `.js` 文件；保留 node 语法级测试
- R2 凭据治理：human token 与 MCP server 凭据（headers/env）改经环境变量注入 pi 进程；`/tmp` 不再出现明文凭据。MCP 扩展改为「静态 `nontica-mcp.js` + `NONTICA_MCP_SERVERS` env 传 JSON 配置」（Q1 决议：纳入）
- R3 工具分层：`nontica_run_issue` / `nontica_create_issue` 独立 `direct`；低频四工具（create/list/update/delete_project）合并为 `nontica_api`（Q2/Q4 决议）
- R4 命名：工具加 `nontica_` 前缀，同步更新引用旧名的 prompt 文案
- R5 文档：README 补 issue 工具扩展 `-e` 注入说明

## 验收标准（草案）

- AC1 `internal/daemon/` 不再有内嵌 JS 运行时字符串；扩展 JS 为独立文件，node 测试直接运行该文件
- AC2 全链路 grep：daemon 写入 `/tmp` 的文件内容不含明文 token / MCP 凭据
- AC3 pi 启动 argv 与工具暴露面符合 Q2 决议；`internal/agent/pi_test.go` 黄金断言同步更新并通过
- AC4 brief / prompt 文案与新工具名一致；现有 issue 对话功能回归通过（手动或既有测试）
- AC5 README 更新

## 范围外

- skill 化（一期）
- pi 侧（上游 pi-coding-agent）任何改动
- follow-up 建议运行（`followup.go` 的 `--no-tools` 路径，不注入工具）

## 开放问题

（无——产品层问题已全部决议，技术细节见 design.md）

## 已决议

- Q1【范围】MCP 扩展纳入：静态 loader.js + `NONTICA_MCP_SERVERS` env 传 JSON（2026-12-04）
- Q2【工具形态】选方案 A：低频管理类合并为单工具 `nontica_api`（action 分发），不用 deferred+tool-search（理由：不依赖未验证的 BM25 中文检索、调用一跳直达、无人值守场景行为最可控）（2026-12-04）
- Q4【命名/归属】`run_issue` → `nontica_run_issue`；`create_issue` → `nontica_create_issue`（用户明确为高频，保持独立 direct，不并入）；合并工具 `nontica_api`，action 枚举：`create_project` / `list_projects` / `update_project` / `delete_project`（2026-12-04）
- Q3【兼容】旧工具名引用面已查实：仅 `prompt_files.go:39,45,47` 三处 brief 文案 + `prompt_files.go:62`、`daemon.go:711-712`、`config.go:54` 注释 + desktop 3 处注释（`ConversationsPage.tsx:35`、`ConversationList.test.tsx:126`、`main/config.ts:94`），改名同步成本可控，随 R4 一并处理

## 决策依据存档（Q2）

- `tool_search` 工具本身 `exposure: "model-only"` + `defaultActive: false`，需 `--tools +tool_search` 增量激活（pi `extensions/tool-search/index.js:11`、`docs/cli.md:132`）；`+name` 形式不替换默认 read/bash/edit/write
- `tool_search` 命中后 `setActiveTools` 激活，下一次 model call 才声明（pi `extensions/tool-search/tool.js:227-240`）
- ⚠️ BM25 对中文描述的检索质量未验证——deferred 方案的可靠性依赖它
