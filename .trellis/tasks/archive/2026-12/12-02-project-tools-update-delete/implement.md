# Implement: 对话工具 list_projects / update_project / delete_project

轻量任务（单 Go 文件 JS 模板 + brief 文案 + 测试 + 文档），无 `design.md`；契约与决策见 `prd.md` Background / R1–R4。行号锚点以 commit `a294920` 为准。

## 顺序清单

### 1. `internal/daemon/issue_tool_extension.go` — 运行时源码

- [x] 在 `createProject` 之后（`issueToolRuntimeSource` 内，约 `:205`）新增三个函数：
  - `listProjects()`：`callServer('/api/workspaces/' + workspaceId + '/projects', { method: 'GET' })` → 读 `res.projects`；为空返回 `'No projects in this workspace yet.'`；否则每行 `id + ' — ' + name + ' — ' + root_path`，`id === projectId` 时追加 `' (current)'`。
  - `updateProject(input)`：`project_id` trim 后为空 → `throw new Error('project_id is required')`；`body` **只放进出现的字段**（`name`、`root_path`、`instruction` 用 `input.x !== undefined` 判断，`instruction: ''` 必须进入 body 以清除）；`method: 'PATCH'`；返回 `'Updated project ' + project.id + ' ("' + project.name + '", root ' + project.root_path + ')'` + 指令是否为空的提示。
  - `deleteProject(input)`：同样校验 `project_id`；`method: 'DELETE'`；`callServer` 对 204 返回 `null`，故成功文本不用响应体：`'Deleted project ' + id + '.'`。
- [x] 新增三个 `pi.registerTool` 块，放在 `create_project` 块之后：
  - `list_projects`：`parameters: { type: 'object', properties: {} }`，无 required。
  - `update_project`：`required: ['project_id']`；描述写明先 `list_projects` 找 id、再向用户确认要改什么。
  - `delete_project`：`required: ['project_id']`；描述必须含「**不可恢复**、级联删除项目下全部 task / issue / 对话」与「调用前必须向用户确认」，并提示 409 = 仍有活跃任务。
  - 三个 `execute` 沿用现有 `try/catch → isError` 模式。
- [x] 更新文件头部 `issueToolExtensionHeader` 的注释（列出新工具名）。
- [x] **不**改 `issueToolExtensionBody` 的分支（三个新工具不依赖 `cfg.ProjectID`）。

### 2. `internal/daemon/prompt_files.go` — brief 文案

- [x] `conversationBriefTools`（`:33`）：工具清单补 `list_projects`、`update_project`、`delete_project`；触发词补「改项目 / 删项目」。
- [x] `conversationBriefProjectlessTools`（`:41`）：同样补三工具（措辞与上一条一致，去掉 create_issue）。
- [x] `conversationBriefNoTools`（`:35`）：「无法操作」清单加上「修改 / 删除项目」。
- [x] 同步 `:28-31` 的注释（工具数从 3 变 6 / 工作区对话 2 变 5）。

### 3. 测试

- [x] `internal/daemon/issue_tool_extension_test.go`
  - `TestWriteIssueToolExtension` 的 `want` 列表加 `name: 'list_projects',`、`name: 'update_project',`、`name: 'delete_project',`、`method: 'PATCH'`、`method: 'DELETE'`、`'project_id is required'`、`不可恢复`。
  - `TestIssueToolExtensionProjectless`：project-less 断言改为含 `list_projects` / `update_project` / `delete_project`；with-project 断言加三工具。注释更新（不再是「only create_project + run_issue」）。
  - 新增 `TestIssueToolExtensionNoHashLinks`（若已有 `/#/` 断言则复用）：对含三工具的 body 断言 `!strings.Contains(src, "/#/")`。
- [x] `internal/daemon/prompt_files_test.go`：现有断言为常量整体匹配，**预期不改即通过**；运行确认。可加一条 `strings.Contains(brief, "delete_project")` 的显式断言。

### 4. 文档

- [x] `README.md:97`：注释改为 `create_issue / run_issue / create_project / list_projects / update_project / delete_project`。
- [x] `README.md:122`：工具清单句补三工具，并写明 `update_project` 只改 name / root_path / instruction、`delete_project` 级联且 409 语义。
- [x] `README.md:186`：`human_token` 说明里的工具清单同步。
- [x] `README.md:317`：首期限制里「工作区对话只有 `create_project` / `run_issue` 两个工具」改为「`create_project` / `list_projects` / `update_project` / `delete_project` / `run_issue`，不能建 issue」；补一句 `update_project` 不含 default agent / 上下文文件。
- [x] `.trellis/spec/backend/quality-guidelines.md:155`：工具清单改为六个；projectless 规则改为「只缺 `create_issue`」；补 `list_projects` 渲染格式、`update_project` 只传出现字段、`delete_project` 204 → 文本、无工具层特判（server 409 自然挡住自删）。

## 验证命令

```bash
go build ./... && go vet ./internal/daemon/... && go test -count=1 ./internal/daemon/...
# 完整门禁（Phase 2.2）：
golangci-lint run ./... && go test -race -count=1 ./internal/daemon/... ./internal/handler/...
```

说明：`internal/daemon` 的测试不依赖 DB；`internal/handler` 的 DB 测试在没有 `DATABASE_URL` 时跳过，本任务不改 handler，跑它是为了确认没有意外波及。

## 风险与回滚点

- 风险点只有一个：JS 模板是 Go 原始字符串，**反引号**不能出现在新增的 JS 里（现有代码全用单引号，保持一致）。
- `instruction: ''` 的语义依赖 `input.instruction !== undefined`；若模型传 `null`，`String(null || '')` 会得到 `''`——与「清除」一致，可接受，但 body 判断要用 `!== undefined && !== null` 以免误清。
- 回滚：三个改动文件互相独立（扩展 / brief / 文档），任一出问题单独 `git checkout -- <file>` 即可；没有迁移、没有 API 变更。

## 实施记录（2026-12-02）

- reviewer 审查（无阻断）后调整 `updateProject`：三个可选字段都不进 body 时抛 `nothing to update: pass name, root_path or instruction`（不发出空 PATCH）；`name` / `root_path` trim 后为空直接拒绝；成功文本的指令提示改为只描述本次调用（`; instruction cleared` / `; instruction updated`），不再从响应行反推（原来只改名会误报「Instruction: cleared」）。`null` 对所有字段都视为「未传」。
- `listProjects` 对缺字段的行用 `String(p.name || '')` 防御；`input` 为 `undefined` 时 `(input && input.project_id) || ''` 保证报 `project_id is required` 而非 JS TypeError。
- 新增 `internal/daemon/issue_tool_extension_node_test.go`（`TestIssueToolProjectToolsRuntime`）：用 node 真实加载生成的扩展（mock fetch + mock pi），15 组用例覆盖方法 / 路径 / body 只含出现字段 / 空 body 拒绝 / 204 → 文本 / 409 原文 / undefined 输入。node 缺失时 skip（与 `TestPiExecuteIntegration` 的惯例一致）。该测试首次运行即抓到成功文本多一个句点的拼接 bug。
- README.md:122 补回 `run_issue` 与 `create_project` 之间丢失的 `、`。
- 门禁：`go build ./... && go vet ./... && golangci-lint run ./...` 0 issues；`go test -race -count=1 ./internal/daemon/... ./internal/handler/...` 134 passed。
