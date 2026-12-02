# 对话工具：update_project / delete_project

## Goal

对话 agent 通过 nontica-issue-tools 扩展只能 `create_project`，无法修改项目指令、改名、改目录或删除项目。补上 `update_project` 和 `delete_project` 两个工具，让用户在对话里说「把这个项目的指令改成 …」「把那个项目删掉」就能完成，并同步 brief 文案、测试、README 与 spec。

## Background（已确认的事实）

- 服务端契约已齐全，无需改动：
  - `PATCH /api/workspaces/{wid}/projects/{id}` — `internal/handler/project.go:215` `UpdateProject`。请求体全指针语义：`name`、`root_path`、`default_agent_id`（`""` = 清空）、`instruction`（`""` = 替换为空，即清除）、`context_files`（出现即整体替换，`[]` 清空）。`root_path` 重复 → 409 `project root_path already exists`。返回更新后的 project 对象。
  - `DELETE /api/workspaces/{wid}/projects/{id}` — `internal/handler/project.go:291` `DeleteProject`。有 queued/dispatched/running task → 409 `project has active tasks`；成功 204，FK 级联删除项目的 task / issue / 消息。
  - 路由：`internal/handler/ui_ws_test.go:295-299`（List / Create / Get / Patch / Delete 均已挂载）。
  - 项目属于其他 workspace → 404 `project not found`（`loadProjectInWorkspace`，不泄漏存在性）。
- CLI 已有 `nontica project update <id|name|root_path>` / `project delete`（`cmd/nontica/project.go:265` / `:324`），按 name / root_path 解析在 `cmd/nontica/workspace_resolve.go:89` `resolveProjectRef`。
- 扩展现状：`internal/daemon/issue_tool_extension.go`
  - `issueToolRuntimeSource`（`:102-249`）只有 `callServer` / `createIssue` / `runIssue` / `createProject` 四个函数，注册 `run_issue`、`create_project`，`create_issue` 单独放在 `issueToolCreateIssueSource`（`:253`），仅 `cfg.ProjectID != ""` 时追加（`issueToolExtensionBody` `:258`）。
  - `callServer`（`:107`）已处理 `204 → null`，`!res.ok` 时抛出含服务端原文的 `Error('nontica server returned <status>: <text>')`；工具 `execute` 统一 catch 成 `isError: true` 的文本结果。
  - 所有工具结果为纯文本，禁止 `/#/` 链接（desktop 无 hash 路由）。
- brief 文案：`internal/daemon/prompt_files.go:33` `conversationBriefTools`（project 内对话，列 create_issue / run_issue / create_project）、`:41` `conversationBriefProjectlessTools`（工作区对话，只列 create_project / run_issue）。测试 `prompt_files_test.go:150-217` 用 `strings.Contains` 断言这两段常量整体出现。
- 注入开关：`internal/daemon/daemon.go:662` `issueToolsEnabled = task.ConversationID != "" && HumanToken != ""`，两个新工具沿用同一开关，不新增配置。
- 文档锚点：`README.md:97`、`:122`、`:186`、`:317`；`.trellis/spec/backend/quality-guidelines.md:155`。

## Requirements

- **R1 `update_project` 工具**：参数 `project_id`（必填，UUID）、`name`、`root_path`、`instruction`（均可选，只传出现的字段；`instruction: ""` 清除指令）。调用 `PATCH`，返回更新后的名称 / 目录 / 指令摘要。不暴露 `default_agent_id` / `context_files`（保持最小面，与 `create_project` 对称）。
- **R2 `delete_project` 工具**：参数 `project_id`（必填）。调用 `DELETE`，成功返回已删除确认；409 / 404 原文透出。描述里必须写明：**级联删除项目下全部 task / issue / 对话 / 转录且不可恢复，调用前须向用户确认**。
  - 决定（不禁止当前项目）：工具层**不做**「禁止删除当前对话所属项目」的特判，server 是唯一事实源。依据：`conversation.project_id` 为 `ON DELETE CASCADE`（`pkg/db/migrations/009_conversation.up.sql:17`），`DeleteProject` 只用 `CountActiveTasksByProject`（`pkg/db/queries/project.sql:56-62`）挡活跃 task、不检查对话——agent 在本轮内删当前项目时自己就是 running task，**必然 409**，不存在「删到一半对话消失」；工作区对话删含对话的项目是预期行为，靠描述里的「先确认并说明后果」覆盖。pi 会话文件 `~/.nontica/pi-sessions/conversation-<id>.jsonl` 不在 DB，级联后留在磁盘（与界面删除一致）。
- **R3 `list_projects` 工具**（已决定加）：无参数，`GET /api/workspaces/{wid}/projects`，每行一条 `id — name — root_path`（当前对话的 project 标 `(current)`）。只读，是 `update_project` / `delete_project` 获取 `project_id` 的途径；两个写工具的描述写明「先 `list_projects` 找 id，再向用户确认」。
- **R4 注册范围**：三个新工具以 `project_id` 为参数（或无参数）、不依赖当前对话的 project，因此 project 内对话与工作区对话**都注册**；`issueToolExtensionBody` 的分支逻辑不变。
- **R5 brief 文案**：两条工具说明补上 `list_projects` / `update_project`（改名 / 目录 / 指令）与 `delete_project`（不可恢复，先确认），并在 `conversationBriefNoTools` 的「无法操作」清单中加上「修改 / 删除项目」。
- **R6 测试**：`issue_tool_extension_test.go` 断言新工具名、`GET`/`PATCH`/`DELETE` 端点、`project_id` 必填校验、工作区对话也含三工具；`prompt_files_test.go` 现有断言保持通过（常量整体匹配，改文案不需改断言）。
- **R7 文档**：README 四处与 spec 第 155 行的工具清单同步为六个工具，并注明删除的级联 / 409 语义。

## Acceptance Criteria

- [ ] `issueToolExtensionBody` 输出包含 `name: 'list_projects'`、`name: 'update_project'` 与 `name: 'delete_project'`，且 `cfg.ProjectID == ""` 时同样包含（`TestIssueToolExtensionProjectless` 扩展覆盖）。
- [ ] `list_projects` 的 `execute` 发 `GET …/projects`，把 `{projects: [...]}` 渲染为每行一条；工作区无项目时返回明确的「没有项目」文本而非空串。
- [ ] `update_project` 的 `execute` 在 `project_id` 为空时返回 `isError` 且文本含 `project_id is required`；请求发往 `PATCH …/projects/<id>`，body 只含出现的字段。
- [ ] `delete_project` 的 `execute` 在 `project_id` 为空时同上；请求发往 `DELETE …/projects/<id>`；`callServer` 对 204 返回 `null` 时工具仍返回成功文本。
- [ ] 两个工具描述中包含「确认」字样（delete）且无 `/#/` 链接。
- [ ] `conversationBriefTools` 与 `conversationBriefProjectlessTools` 均提及 `list_projects`、`update_project` 与 `delete_project`；`conversationBriefNoTools` 提及修改 / 删除项目。
- [ ] `go build ./... && go vet ./internal/daemon/... && go test ./internal/daemon/... ./internal/handler/...` 通过。
- [ ] README 与 spec 的工具清单已更新，与扩展实际注册的工具一致。

## Out of Scope

- 不改服务端 API、数据库、CLI。
- 不为 `update_project` 增加 `default_agent_id` / `context_files` 参数（需要时由 CLI / 界面操作）。
- 不做服务端侧的按名称解析（agent 用 `list_projects` 拿到 id 后交给写工具）。
- 不新增 daemon 配置项。
- 工作区里未提交的 `desktop/electron.vite.config.ts`（dev server 固定端口 5173）与本任务无关，不纳入。
