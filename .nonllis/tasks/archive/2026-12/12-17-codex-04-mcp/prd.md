# Codex 4/7 · Pi 与 Codex 共用 nontica MCP Server

[父任务](../../../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../../../12-17-codex-runtime/design.md)

## Goal

让 Pi 与 Codex 共用一个 nontica MCP Server 实现，提供现有全部业务工具。

## Requirements

- R1 共用一个随 nontica 分发的 stdio MCP 服务实现，逐 Run 绑定上下文。Pi 和 Codex 只保留接入适配，不在用户全局配置中写入服务器。
- R2 完整覆盖 nontica_create_issue、nontica_run_issue、nontica_api 的现有 action、参数、错误、项目边界、创建来源及评论合并行为。新建 Agent 支持显式引擎选择，旧调用兼容。
- R3 业务授权与 Codex 文件沙箱分开。服务端核验 Run、工作区、项目、来源和权限。不可把长期 HUMAN_TOKEN 或 daemon 凭据作为工具实参、模型上下文或日志内容。保留破坏性操作的确认语义。
- R4 自动运行不可借委派转成人工 YOLO。缺少授权时给出明确说明。保留用户自己的 MCP、Pi 扩展和原生配置。

现状依据见 internal/daemon/assets/nontica-issue-tools.js:5、492、611、685，internal/daemon/assets/nontica-mcp.js:18，internal/daemon/daemon.go:796，internal/handler/comment.go:243。

## Acceptance Criteria

- [x] 在两个客户端下对同一契约样本逐项比较工具发现、输入校验、完整 action 集和副作用。项目外不提供建 Issue 工具。同名工具只出现一次。
- [x] 越工作区、伪造来源、过期 Run 和无权删除均被拒绝。自动触发子任务无法换成人工权限。核对日志、任务记录和配置无明文长期令牌。
- [x] 在隔离测试库和临时目录验证删除与级联，无生产数据操作。关闭 Run 后服务与短期授权均失效。

## Plan

依赖阶段 2 的进程注入和阶段 3 的身份、会话契约。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 4.1 | 抽取旧工具清单、边界和契约样本 | `go test -race ./internal/daemon` |
| 4.2 | 实现 stdio MCP 启动、握手、列举和调用分派 | `go test ./cmd/nontica/... ./internal/...` |
| 4.3 | Run 归属、授权、过期和凭据隔离 | `go test -race -count=1 ./internal/handler` |
| 4.4 | 建 Issue、运行、查询与评论合并 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| 4.5 | 项目和 Agent 管理、删除确认与负向测试 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| 4.6 | Pi 接入、继承和旧扩展去重 | `go test -race ./internal/agent ./internal/daemon` |
| 4.7 | Codex 临时接入与双端契约回归 | `go test -race ./internal/agent ./internal/daemon` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。
