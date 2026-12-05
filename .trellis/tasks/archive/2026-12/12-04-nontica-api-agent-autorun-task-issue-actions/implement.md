# Implement: nontica_api 扩展 agent / task / issue 管理 actions

任务：`.trellis/tasks/12-04-nontica-api-agent-autorun-task-issue-actions` · 状态：planning

## 前置

- 设计：`design.md`；HTTP 契约与 JS 惯例：`research/human-api-contracts.md`（worker prompt 内联所需片段，不要求读全文）
- 现有资产：`internal/daemon/assets/nontica-issue-tools.js`（342 行）；node harness：`internal/daemon/assets_issue_tools_node_test.go`
- 上一任务确立的派发方式：分阶段 worker，prompt 内联规格，worker 不 commit，主会话验收提交

## 阶段划分（3 个 worker，顺序执行）

### Worker A — server 侧：`ListIssues` 加 `project_id`（Step 1-2）

**Step 1** 查询与生成
- `pkg/db/queries/issue.sql` `ListIssues` 加一行 `AND (sqlc.narg('project_id')::uuid IS NULL OR project_id = sqlc.narg('project_id')::uuid)`（照搬 `task.sql:39` 同形）
- `export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin && sqlc generate`；确认 `ListIssuesParams` 多出 `ProjectID pgtype.UUID`
- 验证：`go build ./...`

**Step 2** handler + 测试
- `internal/handler/issue.go` `ListIssues`：`status` 分支之后加 `project_id` 解析，非法 → 400 `project_id must be a UUID`（照搬 `task.go:272-277`）
- `internal/handler/issue_test.go` 加 `TestListIssuesProjectFilter`：两个 project 各建 issue，断言 `?project_id=A` 只回 A 的；非法 UUID → 400；不传 = 全量（旧行为）
- 验证：`go test ./internal/handler/ -run TestListIssues -count=1`（DB 测试无 `DATABASE_URL` 会 skip，需本机 `make dev-up` 起库；起不来则说明并交给主会话跑）

### Worker B — JS 资产：+7 action 与 run_issue 增强（Step 3-5）

**Step 3** `nontica_run_issue` 文案带 task_id（design §2.1）
**Step 4** 新增 7 个业务函数 + 校验分支（design §2.2）：
- `createAgent` / `listAgents` / `updateAgent` / `deleteAgent`：body 构造函数**显式列举白名单键**；`agentBodyFromInput` 对越界键（`mcp` / `mcp_enabled` / `mcp_inherit_pi` / `extensions_inherit_pi` / `skills` / `runtime_id`）抛错
- `listIssues`：project 内运行且未传 `project_id` → 默认当前 project；三种空结果文案
- `updateIssue`：只发出现的字段；`auto_run` 布尔
- `getTask`：design §3 形状；`truncateOutput(text, 4000)`
- `nonticaApiValidationError` 加 7 个分支；default 分支列出 11 个 action
**Step 5** `nontica_api` 的 description / enum / properties 更新（四组分段）
- 验证：`node --check`；`go test ./internal/daemon/ -run TestAssets -count=1`（旧用例必须零回归）

### Worker C — 测试与文案（Step 6-8）

**Step 6** node harness 扩展（`assets_issue_tools_node_test.go`）：
- run_issue 四种 dispatch 文案（含 task_id；`run` 缺席降级）
- 4 个 agent action：method/URL/body 断言；白名单越界键 → isError；PATCH 空串清除语义；list 渲染缺席字段 `(default)`
- `list_issues`：默认带当前 project_id；显式传参覆盖；三种空结果文案
- `update_issue`：只发出现字段；`auto_run` 布尔；409 迁移错误透传
- `get_task`：非终态短文案；completed 带 output；4000 截断 + 标注；failed 带 failure_reason/error
- 校验：每个新 action 的必填项缺失 → isError 且零 fetch
**Step 7** brief 文案（`prompt_files.go:39 / :47`）+ `prompt_files_test.go` 断言
**Step 8** README 工具说明段同步（:107 / :134 / :331 一带）+ desktop 注释若有引用
- 验证：`go test ./... -count=1`；旧工具名/旧 action 集合 grep

## 验收命令（全部完成后）

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin
go build ./... && go vet ./... && go test ./... -count=1
node --check internal/daemon/assets/nontica-issue-tools.js
# AC2：白名单外字段在 schema 与 body 构造里都不出现
grep -n "runtime_id\|mcp_enabled\|extensions_inherit_pi" internal/daemon/assets/nontica-issue-tools.js   # 只允许出现在越界报错文案里
# sqlc 生成物已提交
git status --short pkg/db/generated/
```

## 风险文件 / 回滚点

| 文件 | 风险 | 回滚锚 |
|---|---|---|
| `pkg/db/queries/issue.sql` + generated | 改动面小但波及两个调用方 | Worker A 独立 commit |
| `assets/nontica-issue-tools.js` | 11 action 的校验与分发逻辑集中 | Worker B 与测试同 commit |
| `prompt_files.go` | brief 变长（约 +300 字）影响每 turn token | Worker C 独立 commit，可单独回滚 |

commit 切分：A（server 过滤）→ B+C（资产 + 测试 + 文案）→ docs（spec）。

## task.py start 前检查

- [ ] PRD 收敛 pass 完成
- [ ] implement.jsonl / check.jsonl 至少各 1 条真实条目
- [ ] 用户 review 三件套并同意 start
