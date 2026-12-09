# 评审报告：Agent 绑定到项目（12-08）完工检查

> 评审员：reviewer 子代理（只读）。结论 PASS-with-nits；主会话已逐条处置，处置结果见每条末尾的「→ 处置」。

## 1. 结论

**PASS-with-nits**。核心路径（三态 SQL、推导块、删项目重播、workspace 隔离、AC5–AC9 / AC4 的测试钉住）全部正确，无阻断问题。发现 1 处本次 diff **新引入**的静默吞字段缺陷（N1）和 1 处 PRD / design 契约与实现相反的文档偏差（N2），均已修复。

## 2. 必须修复（blocking）

无。

## 3. 建议修复（按优先级）

### N1（已修）`internal/handler/agent.go` `updateAgentParams` — `""` 分支早退吞掉同一 body 里的其他字段

- **事实**（主会话用探针测试钉死）：
  - `{"project_id":"","model":""}` → 两者都生效（model 在 project 之前处理，**不受影响**）。
  - `{"runtime_id":"","project_id":""}` → `unsetRuntime=true, unsetProject=false`：**project 静默不解绑**（200 但列没变）。runtime 分支在 HEAD 上就 `return params, nil`，之前无害只因它曾是最后一个分支；project 分支加入后它开始吞字段。
  - `{"project_id":null}` → nil 指针 → 视为「键不出现」。
- **修法**：两处 `""` 分支改为置标志后不返回（`if/else` 结构）。
- **测试**：`TestAgentProjectBinding` 新增「先绑 runtime + project，再一次 PATCH `{"runtime_id":"","","project_id":""}`，读两列都为 NULL」与「`{"project_id":null,"name":…}` → 列不变且 name 生效」。变异验证：旧代码下新用例失败 `combined unbind: project_id=e3cdf3e1-… runtime_id=, want both NULL`，修复后通过。

### N2（已修，按实现为准）JSON `null` 的语义与 PRD R2.2 / design §3.2 相反

- 实现：`*string` 把 `null` 解成 nil → 不改。无调用方发 `null`（desktop 只发 `''`/id；CLI 发 `''`；工具 `null` 不进 body），所以是契约文档问题。
- **处置**：PRD R2.2 / AC3、design §3.2 表与 §8 取舍表改为「`null` = 不改；解绑只能发 `""`」；README PATCH 行补「（或 `null`）不改」。

### N3（已修）`NewConversationDialog.test.tsx` 「恢复手选项目」用例无判别力

- 手选 `p2`、agent 也绑 `p2`，切回后断言 `p2`——删掉恢复逻辑照样绿。
- **处置**：加第三个项目 `p3`，手选 `p3` → 选 agent（变 `p2`）→ 切回 Nino → 断言 `p3`。变异验证：去掉 `manualProjectId` 恢复后用例失败 `expected 'p1' to be 'p3'`。

### N4（已修）`prompt_files.go:47` 工作区对话简报写「缺省为当前对话所在项目」

- 工作区对话没有当前项目，模型可能推断出不存在的项目；JS schema 是准确的（`a workspace-level conversation leaves it unbound`）。
- **处置**：projectless 变体改为「本次对话不属于任何项目，不传则不绑定；要用就先 list_projects 拿 project_id」。项目对话变体保留原文。

### N5（不改）`cmd/nontica/agent.go` `agent update` 无字段时多一次只读 workspace 请求

- `errNoAgentUpdateFields` 仍在 PATCH 之前返回，不会发 PATCH；多出的只是一次无害的 `GET /api/workspaces…`（或读 env 时零请求）。收益太小，不改。

### N6（已修）`nontica-issue-tools.js` `fetchProjectNames` 把失败结果也缓存

- `/projects` 失败时空 Map 被缓存，本次 run 内不再重试。
- **处置**：`projectNamesCache = names` 移入 `try` 末尾，只缓存成功结果。缓存不跨 workspace（一个 pi 进程 = 一个 run = 一个 workspace），reviewer 确认 A6 的担心不成立。

### N7（已修）`NewConversationDialog.tsx` 提交成功后 `manualProjectId` 不重置

- `ConversationsPage` 常驻挂载，下次打开时残留上一次的手选值，让「选绑定 agent → 切回」恢复到上一次会话的手选。
- **处置**：`.then` 里补 `setManualProjectId('')`，与 `setAgentId('')` 对称。`projectId` 本身沿用 HEAD 现状。

### N8（已修）README agents 行未提 `project_id must be a UUID`

- **处置**：POST 与 PATCH 两行补「非 UUID → 400 `project_id must be a UUID`」。

### N9（不改）`AgentDialog.tsx` create 分支恒发 `project_id: ''`

- 与 `runtime_id: form.runtimeId` 同款；服务端 `""` 与缺省同义，行为正确、测试已钉。

## 4. 评审门四条

| # | 条目 | 结论 | 证据 |
|---|---|---|---|
| 1 | 推导块与重播顺序各由一个测试钉住 | ✓ | `TestCreateConversationAgentProject`（400 + `ListConversations` 前后计数不变）；`TestDeleteProjectRebindsAgents`（`fakeNotifier.seq`：agent 帧 seq < project_deleted seq） |
| 2 | `""` 解绑有读列断言 | ✓ | `agent_test.go` `row.ProjectID.Valid → Fatal`；修复后另有组合解绑读两列 |
| 3 | 三个对话框测试覆盖自动带出 + 切回恢复 | ✓（N3 修复后） | `NewConversationDialog.test.tsx`：自动带出 + 提交体、切回缺省（`p2→p1`）、切回手选（`p2→p3`，变异验证有效） |
| 4 | README / `prompt_files.go` 与实际一致 | ✓（N2 / N4 / N8 修复后） | 四条 400 文案 Go ↔ README 逐字一致；`null` 语义已声明；projectless 简报不再提「当前项目」 |

## 5. AC1–AC15 对照

| AC | 结论 | 证据 |
|---|---|---|
| AC1 迁移往返 / sqlc 无 diff | ✓ | 真实 nontica 库 `schema_migrations=017`，`agent_project_id_fkey confdeltype=n`（SET NULL），`idx_agent_project` 存在；主会话复跑 `migrate-down → migrate` 停在 017；`make sqlc` 重跑无额外 diff |
| AC2 create 绑定 / 400 / `""` | ✓ | `TestAgentProjectBinding`：响应 + 读列；未知 UUID、跨 workspace、`not-a-uuid` 三种 400 |
| AC3 PATCH 三态 / Nino 400 | ✓ | 改绑读列、`""` 读列、缺键不动、`null` 不改、组合解绑读两列、Nino 400 且列仍 NULL |
| AC4 删项目解绑 | ✓ | `TestDeleteProjectRebindsAgents`：行仍在、列 NULL、帧 `ProjectID==nil`、agent 帧先于 project_deleted |
| AC5 只给 agent_id → 201、project==P | ✓ | `TestCreateConversationAgentProject` 第 1 段 |
| AC6 显式一致 → 201 | ✓ | 同上第 2 段 |
| AC7 显式冲突 → 400 不留痕 | ✓ | 同上第 3 段 |
| AC8 未绑定 / Nino 行为不变 | ✓ | 同上第 4 段 + 回归套件全绿 |
| AC9 带出对话的 turn cwd / project | ✓ | 同上第 5 段：`claimedTask.Cwd == RootPath`、`ProjectID`、列值 |
| AC10 Agents 页项目列 / AgentDialog | ✓ | `AgentsPage.test.tsx`、`AgentDialog.test.tsx`（create 带 id、解绑发 `''`、未改动不含键、Nino disabled） |
| AC11 选绑定 agent 自动带出并落在该项目 | ✓ | `NewConversationDialog.test.tsx`：值 + hint + 提交体 |
| AC12 切回 Nino 不被改写 | ✓ | 缺省恢复 + 手选恢复（N3 修复后有判别力） |
| AC13 vitest 全绿且有新用例 | ✓ | 52 files / 704 passed；`tsc --noEmit` 0 |
| AC14 工具 create / list | ✓ | `TestAssetsIssueToolsNodeAgentProjectBinding`（7 条子断言） |
| AC15 CLI | ✓ | `TestBuildAgentUpdateBodyProjectExplicitEmpty / Unchanged / OnlyIsAField`、`TestConversationCreateAutoBoundReportsProject` |

## 6. 合并后全量门禁（主会话复跑，真实 nontica 库 127.0.0.1:5434）

```
go build ./... && go vet ./... && gofmt -l（空）                     OK
go test ./... -count=1 -p 1                                          10 包全绿
go test ./internal/handler/ -race -run <三个新测试>                   ok
golangci-lint：handler 1 / daemon 11 / cmd 0 / pkg 0                  = HEAD 基线，增量 0
pnpm -C desktop exec tsc --noEmit                                    0 errors
pnpm -C desktop test                                                 704 passed / 7 skipped（门控的集成测试）
make migrate-down && make migrate                                    停在 017
```

## 7. 范围外发现（不在本任务修）

- `internal/service` `TestClaimTasksForRuntimes_Concurrent` 在多包并行打同一个库时偶发 `claimed 2 tasks, want exactly 1`；`-p 1`、单包 15 次、HEAD 基线 25 次均全绿，该包零改动。属于既有的跨包测试隔离问题（多个包的 `seedAgentRuntime` 同时写 `agent_runtime` 时的 advisory lock 竞争窗口）。
- **假绿陷阱**：本机 5433 是另一个项目（erp）的 Postgres，`nontica` 角色不存在；`DATABASE_URL` 指向它时 `newTestPool` 连不上 → 所有 handler 测试 `t.Skip` → `go test` 仍报 `ok`。跑 handler 测试前务必确认 `TEST_DATABASE_URL` / `DATABASE_URL` 指向真正的 nontica 库（当前为 `127.0.0.1:5434` 的 `nontica-postgres-tmp`；erp 释放 5433 后 `docker start nontica-postgres` 并删临时容器）。
- 多 agent 并行写同一工作区时**不要用 `git stash`**：本次一个 worker 的 stash 卷入了并行者未提交的文件，恢复后暂存区留下了中间版本（`MM`），需以工作区为准重新 `git add`。
