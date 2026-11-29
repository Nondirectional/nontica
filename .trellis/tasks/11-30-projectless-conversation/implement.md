# Implement — Project-less conversations (workspace chat)

执行顺序：0 前置 → 1 数据层 → 2 服务端 → **gate A** → 3 daemon → 4 桌面端 → **gate B** → 5 CLI → 6 收尾。每阶段末跑该层的测试；回滚点 = 每个阶段一个 commit（或暂存区）。

## 环境

```
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin:$HOME/.nvm/versions/node/v24.11.1/bin
export DATABASE_URL='postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable'
psql → docker exec nontica-postgres psql -U nontica -d nontica -Atc "…"
```

## 0. 前置

- [x] 0.1 `task.py current` 指向本任务；`git status` 干净（除 pi harness 文件）。
- [x] 0.2 确认 009 是当前最高迁移：`SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1`。

## 1. 数据层

- [x] 1.1 新建 `pkg/db/migrations/010_projectless_conversation.up.sql` / `.down.sql`（design §1.1）：DROP NOT NULL ×2；重建 3 个 trigger 函数（`task_project_workspace_check`、`assert_conversation_project_workspace`、`assert_task_conversation_project`）带 NULL 放行；down 先检查无工作区对话再 SET NOT NULL 并还原 009 版函数。
- [x] 1.2 `pkg/db/queries/task.sql`：`CreateTask` 的 `@project_id` → `sqlc.narg('project_id')`。
- [x] 1.3 `make sqlc`；确认 `CreateConversationParams.ProjectID` 为 `pgtype.UUID`（本来就是）且 `conversationResponse` 转换处需要 `.Valid` 分支。
- [x] 1.4 迁移往返：`make migrate-down` ×1（=009 down）→ `make migrate`（010 重新应用）→ `make migrate-down` → 010 down（此时无 NULL 行，应成功）→ `make migrate`。
- [x] 1.5 Go 测试 `internal/handler/conversation_test.go` 增 `TestProjectlessTriggerSemantics`：直接 SQL 插 (a) conversation NULL + task NULL → OK；(b) conversation 有 project + task NULL → 报错 `task conversation_id does not belong to task project_id`；(c) 反向同样报错。

## 2. 服务端

- [x] 2.1 `internal/handler/conversation.go`：`createConversationRequest.ProjectID string`（空 = 无项目）；`conversationResponse.ProjectID *string`；`newConversationResponse` 用 `uuidStringPtr`；`CreateConversation` 分支（design §2.3）。
- [x] 2.2 `internal/handler/task.go`：`resolveAgentForTask(..., project *db.Project)`；`if project != nil && project.DefaultAgentID.Valid`。更新调用方 CreateTask / CreateIssueRun / CreateConversation。
- [x] 2.3 `internal/handler/conversation.go` `SendMessage`：`conv.ProjectID.Valid` → project cwd；否则 `workspaceCwd(ws.ID)`。新增 `workspaceCwd` + `workspacesRoot()`（env `NONTICA_WORKSPACES_ROOT` 覆盖，默认 `$HOME/.nontica/workspaces`），放在 `internal/handler/paths.go`。
- [x] 2.4 `CreateTask` 参数 `ProjectID: conv.ProjectID`（Invalid → NULL）。`buildClaimedTasks` 已对 Invalid 跳过 project 填充，确认 `Cwd` 不受影响。
- [x] 2.5 `internal/handler/conversation_test.go`：
  - `TestCreateConversationProjectless`（201、project_id null、agent = Nino；带不存在 project 仍 404）
  - `TestSendMessageProjectlessCwd`（task.cwd = `workspacesRoot()/<wid>`、project_id NULL）
  - `TestListConversationsExcludesProjectlessUnderFilter`
  - 适配现有用例里的 `ProjectID` 比较（`.Valid`）。
- [x] 2.6 更新 fakeNotifier / 其它测试夹具中 `conversationResponse{ProjectID: …}` 的构造。
- [x] 2.7 `cmd/server/router_test.go` 无需改；跑 `go test ./internal/handler/...`。

**Gate A**：`gofmt -l`、`go build ./... && go vet ./...`、`golangci-lint run ./...`、`go test -race -count=1 ./...` 全绿。提交 `feat(conversation): nullable project_id, workspace cwd`。

## 3. daemon

- [x] 3.1 `internal/daemon/daemon.go` handleTask：`os.Stat` 之前，`if task.ProjectID == "" { os.MkdirAll(workDir, 0o755) }`，失败 → `agent_error` "create workspace dir: …"。
- [x] 3.2 `internal/daemon/prompt_files.go`：`briefOptions.projectless bool`；`taskBrief` 三分支（projectless+tools / projectless+noTools / 现有两个）；常量 `conversationBriefProjectlessTools` / `conversationBriefProjectlessNoTools`。
- [x] 3.3 `internal/daemon/issue_tool_extension.go`：`writeIssueToolExtension` 按 `cfg.ProjectID != ""` 决定是否拼接 `create_issue` 注册块（把三段注册块拆成独立 const）。
- [x] 3.4 测试：`prompt_files_test.go` 增 projectless 两分支；`issue_tool_extension_test.go` 增「ProjectID 空时源码不含 `name: 'create_issue'`，含 `create_project` 和 `run_issue`」；`handle_task_cwd_test.go` 增「projectless + 目录不存在 → 被创建，不失败」。
- [x] 3.5 `go test ./internal/daemon/...`。

## 4. 桌面端

- [x] 4.1 `shared/protocol.ts`：`Conversation.project_id: string | null`、`Task.project_id: string | null`。
- [x] 4.2 `api/client.ts`：`createConversation` 接受 `project_id: string | null`；body 发 null。
- [x] 4.3 `NewConversationDialog.tsx`：下拉首项「工作区对话（不选项目）」；无 project 时默认选它且「创建」可用；hint 文案；`handleSubmit` 发 `project_id: null`。更新其测试（若有）+ 新增「无 project 可创建、body project_id null」。
- [x] 4.4 `ConversationList.tsx`：badge `project_id === null ? '工作区' : '对话'`。
- [x] 4.5 `ConversationView.tsx`：`project_id === null` → badge「工作区对话」。
- [x] 4.6 修 tsc 报出的所有 `project_id` 类型消费者（TaskDetail / IssueDetail 已用 `?? null`；MessageStream / transcript 不涉及）。
- [x] 4.7 `pnpm exec tsc --noEmit` + `pnpm exec vitest run`。

**Gate B**：desktop 全绿。提交 `feat(desktop): project-less conversations`。

## 5. CLI

- [x] 5.1 `cmd/nontica/conversation.go`：`create` 的 `--project` 可选（不带 → 不发字段）；`list` 的 PROJECT 列 `-`；`ProjectID *string`。
- [x] 5.2 `go vet ./cmd/nontica/`、`CGO_ENABLED=0 GOOS=darwin|windows go vet ./cmd/nontica/`。

## 6. 收尾

- [x] 6.1 README（对话概念段、CLI 用法、daemon human_token 行、首期限制）+ spec（backend quality-guidelines / error-handling、frontend component-guidelines）。
- [x] 6.2 全量 gate（Go + desktop）。
- [x] 6.3 `make build-desktop` + 重启 Electron，e2e：无 project 的 workspace → 新建工作区对话 → 发「你好」→ 回复；发「帮我建个项目 …」→ 项目页出现。
- [x] 6.4 dispatch `trellis-check`。
- [x] 6.5 更新 implement.md 勾选 + 实际结果。

回滚：每个阶段一个 commit；迁移 010 down 拒绝有工作区对话的库（先归档/删除）。

## 实际结果（2026-11-30）

- 提交：3d4a809（迁移 010 + server）、8dd49c0 + 84efc85（daemon）、892b83d（desktop）、9b15661（CLI）、以及本文件所在的收尾提交（README / spec / review 修复 / 补测）。
- 迁移往返：down ×2 → 007，up → 008/009/010，down 回滚 010（is_nullable 恢复 NO），up 再次 010。010 down 同时检查 conversation 与 task 的 NULL 行（比 design 更严）。
- Gate A / 全量 gate：gofmt、build+vet、golangci-lint 0 issues、`CGO_ENABLED=0 GOOS=darwin|windows go vet`、`go test -race -count=1 ./...` 10 包全绿；desktop tsc 0 错误、vitest 39 文件 / 481 通过 / 7 skipped。
- e2e（桌面端本机托管，空库）：无项目的 workspace → `POST conversations` 不带 project_id → 201 `project_id: null`；发「你好」→ task cwd = `~/.nontica/workspaces/<wid>`，daemon 自动建目录，pi 回复「收到」；第二轮「帮我新建项目 demo-e2e …」→ `create_project` 工具成功，项目出现在项目页，agent 提示到新项目下新开对话；session 文件跨轮累积。之后 archive → delete project → delete workspace 全 204，库清空。
- 与 design 的偏差（已接受）：工具扩展用独立 const `issueToolCreateIssueSource` 按需拼接（`createIssue` helper 仍留在 runtime source，未用时不注册）；`execRecorder` 测试夹具增加 cwd / sessionPath 记录；桌面端 sentinel `WORKSPACE_LEVEL` 定义在 NewConversationDialog 内（与 `NO_AGENT` / `NO_PROJECT` 同一模式）；CLI `conversation create [title]` 接受位置参数标题（与 `--title` 互斥）。
- trellis-check 的 SHOULD-FIX（CLI 双行输出、title 覆盖）与 NIT #3–#6 已修；#7（`workspacesRoot()` 无 HOME 时回退相对路径，daemon 侧则报错）属极端场景，留作后续。
- 既有 flaky：`internal/service` `TestClaimTasksForRuntimes_RespectsAgentCap`（first/second 的 created_at 相同导致 `ORDER BY created_at ASC` 平局），与本任务无关，未改。
