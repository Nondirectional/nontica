# 简化 Agent 配置并固定启用 MCP 与 Pi 扩展继承

## Goal

所有 Agent 启动时统一继承 Pi 的 MCP 和扩展，用户无需在 nontica 里逐个配置。

## Requirements

- 移除桌面端新建、编辑表单中的「MCP 服务器」「启用 MCP」「继承 Pi MCP」「继承 Pi 扩展」，一并移除对应校验和提交逻辑。保留 Skills、后续建议等其余设置（desktop/src/renderer/src/features/agents/AgentForm.tsx:363，agent-form.ts:99）。
- 移除 CLI 中对应的 Agent 配置参数。服务端固定三个开关为开启，旧客户端提交的关闭值不能改变结果。新建、存量、工作区内置 Agent 均适用，无需重新保存（cmd/nontica/agent.go:250、353，internal/handler/agent.go:93、220，internal/handler/nino.go:44）。
- MCP 服务器交由 Pi 的用户级与项目级配置管理。保留数据库中的旧自定义列表，不再下发、连接或自动迁移。任务执行和斜杠命令刷新使用相同的继承规则（internal/handler/daemon.go:506，internal/handler/commands.go:369）。
- 更新说明和测试，明确运行用户和受信任项目的扩展及其 hooks 会随 Pi 加载。保持 Pi 的信任策略、nontica 自带工具和非 Agent 探测行为不变，不编辑用户的 Pi 配置。

## Acceptance Criteria

- [x] 桌面端新建和编辑均无这四项，保存时不提交对应字段。含旧 MCP 数据的 Agent 仍能正常编辑其他配置。
- [x] CLI 创建及更新命令不再提供上述选项。Agent API 及实时推送反映固定开启状态，旧请求无法关闭继承或添加生效的自定义服务器。
- [x] 新建、存量（含历史关闭值和自定义服务器）及内置 Agent 的任务和命令刷新均允许 Pi 加载 MCP 与扩展，不注入旧服务器配置。
- [x] 验证 Skills、后续建议和内置工具不受影响，运行前后端相关测试与项目质量检查。

## Plan

每片预计 15–40 分钟，前三片并行，按范围默认一次本地工作提交，不推送。

- 服务端统一有效值，覆盖旧请求、旧数据、内置 Agent 和两类快照。用测试库执行 `go test -count=1 -v ./internal/handler`。
- 桌面端移除四项配置并回归新建与编辑。执行 `pnpm -C desktop exec tsc --noEmit` 与 `pnpm -C desktop test`。
- CLI 清理参数和列表列，验证 `go test ./cmd/nontica/` 和 Darwin、Windows 交叉 vet。
- 对照实际 Pi 启动参数和说明，验证 `go test ./internal/agent ./internal/daemon`，更新使用说明。
- 集成验证 `go build ./... && go vet ./... && golangci-lint run ./...`、测试库下 `go test -race -count=1 -p 1 ./...`、`pnpm -C desktop build` 和独立评审。
