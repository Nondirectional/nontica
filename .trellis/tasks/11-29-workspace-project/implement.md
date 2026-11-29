# Implement：workspace / project 两层实体

对应 `prd.md`（W1–W9 / R1–R20 / AC1–AC11）与 `design.md`。按阶段推进，每个阶段结束跑一次「阶段验证」再进下一阶段；任何阶段失败先修复再前进，不跨阶段堆叠未验证改动。

## 0. 前置

- [ ] 读 `.trellis/spec/backend/quality-guidelines.md`、`database-guidelines.md`、`.trellis/spec/frontend/*`（implement.jsonl 已列）。
- [ ] 确认本地 PG 可用：`make dev-up`（或已有实例），`DATABASE_URL` 可连接。
- [ ] 基线：`go build ./... && go test -race ./... `（DB 测试无 `DATABASE_URL` 时 skip 属正常）。

## 1. 数据层（AC1）

- [ ] 1.1 写 `pkg/db/migrations/008_workspace_project.up.sql`（design §1.1–1.4：TRUNCATE → 建 workspace / project → ALTER agent / task / issue → 索引 → 触发器）。down 只回滚结构。
- [ ] 1.2 `make migrate-down`（回滚到 007）→ `make migrate`，确认 008 在空库上顺序执行通过。
- [ ] 1.3 写 `pkg/db/queries/workspace.sql`、`project.sql`；改 `agent.sql` / `task.sql` / `issue.sql`（design §3.1 表）。
- [ ] 1.4 `make sqlc`；`go build ./...` 通过（此时 handler 层会编译失败——先在 handler 中补 `workspace_id` / `project_id` 的临时占位，阶段 2 再替换）。

**验证**：`make sqlc && go build ./... && go test -race ./pkg/... ./internal/daemon/...`

## 2. 服务端（AC2–AC7）

### 2.1 workspace / project handler
- [ ] 2.1.1 `internal/handler/workspace.go`：`requireWorkspace` 中间件（chi `URLParam` → UUID → `GetWorkspace` → 404 → ctx 注入）；`ListWorkspaces`、`CreateWorkspace`、`GetWorkspace`、`UpdateWorkspace`、`DeleteWorkspace`（`CountActiveTasksByWorkspace` > 0 → 409；`WithTx` 删 + 清理）。
- [ ] 2.1.2 `internal/handler/project.go`：CRUD；`root_path` 校验（`filepath.IsAbs` + `Clean` + 去尾斜杠，**不** `os.Stat`）；`default_agent_id` 必须同 workspace；`DeleteProject` 活跃任务 → 409。
- [ ] 2.1.3 `handler.go`：`newWorkspaceResponse` / `newProjectResponse`；`newTaskResponse` / `newAgentResponse` / `newIssueResponse` 加 `workspace_id` / `project_id`。

### 2.2 task / issue 派生
- [ ] 2.2.1 `task.go` `CreateTask`：body 含 `cwd` → 400；`project_id` 必填 → 读 project（404）→ `resolveAgentForTask`（design §2.3）→ 同事务插入（cwd = root_path，workspace_id = project.workspace_id）。
- [ ] 2.2.2 `issue.go` `CreateIssue` / `UpdateIssue` / `CreateIssueRun`：去 cwd；`CreateIssueRun` 继承 issue 的 project_id；`UpdateIssue` 的 `default_agent_id` 需同 workspace。
- [ ] 2.2.3 `agent.go`：`ListAgents(wid)` Nino 置顶；`CreateAgent` 注入 wid；`UpdateAgent` / `DeleteAgent` 校验 ∈ wid；`DeleteAgent` 先 `ClearDefaultAgent`；`BootstrapNino` 改为 `POST /api/workspaces/{wid}/agents/nino`，按 `(wid, 'nino')` 幂等。
- [ ] 2.2.4 所有 `GetTask` / `ListTaskMessages` / `CancelTask` / `SteerTask` / `GetIssue` / `UpdateIssue` / `DeleteIssue` / `UpdateAgent` / `DeleteAgent`：校验资源 `workspace_id == wid`，否则 404。

### 2.3 daemon 协议与 claim
- [ ] 2.3.1 `internal/protocol/messages.go`：`ClaimedTask` 加 `ProjectInstruction`、`ProjectContextFiles`。
- [ ] 2.3.2 `internal/handler/daemon.go` `buildClaimedTasks`：批量 `ListProjectsByIDs`，填充新字段。
- [ ] 2.3.3 `cmd/server/main.go`：路由按 design §2.1 重排；删除顶层 `/api/agents|tasks|issues|runtimes|ws`。

### 2.4 WS 过滤
- [ ] 2.4.1 `internal/uiws/hub.go`：`client.workspaceID`；`SnapshotFunc(ctx, wid)`；`SubscribeHandler(ctx, wid, taskID, afterSeq)`；`BroadcastToWorkspace(wid, msg)`；新增 `SetWorkspaceID` 来源（`HandleWebSocket` 从 ctx 取）。
- [ ] 2.4.2 `internal/handler/ui_ws.go`：`buildSnapshot(ctx, wid)`；`handleUISubscribe` 校验 task ∈ wid。
- [ ] 2.4.3 `internal/handler/notifier.go`：所有 `Notify*` 调 `BroadcastToWorkspace(row.WorkspaceID, …)`；新增 `NotifyWorkspaceUpserted/Deleted`、`NotifyProjectUpserted/Deleted`（全局广播）。

### 2.5 测试
- [ ] 2.5.1 `internal/handler/workspace_test.go`、`project_test.go`（新）。
- [ ] 2.5.2 扩 `task_test.go`、`issue_test.go`、`agent_test.go`、`ui_ws_test.go`、`daemon_test.go`（若存在）。

**验证**：`go vet ./... && go test -race ./internal/... ./cmd/...`（带 `DATABASE_URL`）

## 3. Daemon（AC5）

- [ ] 3.1 `internal/daemon/prompt_files.go`：`ProjectInstruction` 非空时追加 `project-instruction.md`（顺序 brief → agent → project）；`taskContextFilesSection` 标注 `(project)` / `(task)`。
- [ ] 3.2 `internal/daemon/context_files.go`：`mergeContextFiles`（任务级覆盖项目级同 path）。
- [ ] 3.3 `internal/daemon/daemon.go` `handleTask` 开头：`os.Stat(workDir)` 不存在 → fail `project root_path does not exist on this runtime: <path>`。
- [ ] 3.4 测试：`prompt_files_test.go`、`context_files_test.go`、`daemon_test.go` 扩。

**验证**：`go test -race ./internal/daemon/...`

## 4. 桌面端（AC8）

- [ ] 4.1 `shared/protocol.ts`：`Workspace`、`Project`、新事件类型；`api/client.ts`：`workspaceId` + 路径前缀 + workspace/project CRUD。
- [ ] 4.2 `store/realtime.ts`：`workspaces` / `currentWorkspaceId`（localStorage）/ `projects` / `AppView + 'projects'`；snapshot 按 wid 丢弃；切换时重连 WS 与清理。
- [ ] 4.3 `components/shell/WorkspaceSwitcher.tsx` + `features/workspace/OnboardingPage.tsx`。
- [ ] 4.4 `features/projects/ProjectList.tsx` + `ProjectDialog.tsx`（复用 ContextFilePicker；本地 server 时 `pathExists` 提示）。
- [ ] 4.5 `CreateTaskDialog` / `CreateIssueDialog`：cwd 输入 → `ProjectSelect`（必填）；`TaskDetail` / `IssueDetail` 显示项目。
- [ ] 4.6 `App.tsx`：AppRail 加「项目」入口，挂载切换器与引导页。
- [ ] 4.7 vitest：`WorkspaceSwitcher`、`OnboardingPage`、`ProjectDialog`、`realtime.test.ts`、`CreateTaskDialog`。

**验证**：`cd desktop && pnpm typecheck && pnpm test && pnpm lint`（若无 lint 脚本则 `pnpm typecheck && pnpm test`）

## 5. CLI（AC9）

- [ ] 5.1 `cmd/nontica/main.go`：全局 `--workspace` / `NONTICA_WORKSPACE`；`resolveWorkspace`；单 workspace 自动选用 / 多 workspace 报错列候选（R20）。
- [ ] 5.2 `workspace` / `project` 子命令。
- [ ] 5.3 `task create` / `issue create` 改 `--project`，移除 `--cwd`；其余子命令透传 `--workspace`。

**验证**：`make build-cli && ./bin/nontica task list`（对本地 server 手测）

## 6. 收尾（AC10 / AC11）

- [ ] 6.1 README：API 路径表、CLI help、`.nontica` 目录说明、workspace/project 概念段。
- [ ] 6.2 全量：`make sqlc && make vet && go test -race ./... && cd desktop && pnpm typecheck && pnpm test`。
- [ ] 6.3 端到端手测脚本：建 workspace → 建 project → 建 task（验证 cwd 派生 / Nino lazy）→ 桌面端切换隔离 → 删 project 409 场景。
- [ ] 6.4 `trellis-check`（dispatch `trellis-check` 子代理，按 check.jsonl）。
- [ ] 6.5 更新 `.trellis/spec/backend/database-guidelines.md`（FK/CASCADE 约定变化：task→project 现在有 FK 且 CASCADE；`(workspace_id, system_key)` 唯一）与 `quality-guidelines.md`（workspace 过滤规则、cwd 派生规则、WS 按 wid 广播）。

## 回滚点

- 阶段 1 后：`make migrate-down`（回到 007）。
- 阶段 2–5：按阶段 commit，`git revert` 单阶段。
- 任一阶段验证失败：停在当前阶段修复，不进入下一阶段。

## 审查门

- 阶段 1 结束：schema 评审（FK / CASCADE / 触发器是否与 design 一致）。
- 阶段 2 结束：API 行为评审（错误码表 §2.4）。
- 阶段 4 结束：桌面端交互评审（切换 / 引导 / 项目选择器）。
