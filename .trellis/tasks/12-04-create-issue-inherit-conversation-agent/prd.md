# create_issue 工具创建的 issue 未继承对话 agent

## 背景

从对话中通过 agent 工具 `create_issue` 创建 issue 时，issue 总是被分配给工作区 agent（Nino），
即使当前对话的目标 agent 是其他 agent。

## 根因

`internal/daemon/issue_tool_extension.go` 中生成的 `createIssue` JS 函数，POST 到
`/api/workspaces/{ws}/issues` 的请求体只有 `project_id / title / description`，**没有
`default_agent_id`**。服务端 `CreateIssue`（`internal/handler/issue.go`）在未带该字段时写入 NULL，
后续运行按回退链 `issue.default_agent_id → project.default_agent_id → 工作区 agent` 解析
（`internal/handler/comment.go` `resolveCommentAgent`），因此落到项目默认 / 工作区 agent。

对话的 agent 在创建时固定在 `conversation.agent_id`，daemon 已把它注入扩展配置
（`const agentId = ...`，`internal/daemon/daemon.go:718-728`），`run_issue` / `create_project` 已在用。

## 需求

- R1：`create_issue` 工具创建 issue 时，请求体必须携带 `default_agent_id: agentId`（发起对话 / run 的 agent）。
- R2：`create_project` 行为不变（已带 `default_agent_id: agentId`）。
- R3：不改动服务端 handler 的校验与回退逻辑。

## 约束

- 只改 `internal/daemon/issue_tool_extension.go` 的 `createIssue` 函数与对应测试，不做顺带重构。
- 遵循 `.trellis/spec/backend/` 规范。

## 验收标准

- AC1：生成的扩展源码中，`createIssue` 的请求体包含 `default_agent_id: agentId,`。
- AC2：`go test ./internal/daemon/...` 通过。
- AC3：手动验证：与一个非 Nino 的 agent 对话，让它 `create_issue`，新 issue 的详情页显示的 agent 为该对话 agent。
