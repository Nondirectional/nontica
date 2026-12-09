# 步骤 6 + 7 实施报告：`nontica_api` 工具与 CLI（12-08-agent-project-binding）

执行者：worker 子代理（主会话派发）。范围：implement.md 步骤 6（`nontica_api`）与步骤 7（CLI）。
未触碰 `internal/handler/`、`pkg/db/`、`desktop/`、`.trellis/`（本报告除外）；工作区里 handler / desktop / pkg/db 的已暂存改动来自并行的另两位实现者。

## 1. 改动文件清单

| 文件 | 改动摘要 |
|---|---|
| `internal/daemon/assets/nontica-issue-tools.js` | `agentBodyFromInput` 接受 `project_id`（`''` 进 body 表示解绑，null/undefined 不进）；`createAgent` 显式引用优先、缺省继承当前 run 的项目（工作区对话不绑定，`delete body.project_id` 保证请求不含键），返回文案按服务端返回的 `project_id` 措辞（`(project <id>)` / `(workspace-level)`）；新增 `fetchProjectNames()`（一次 GET `/projects` 建 id→name Map，失败返回空 Map，模块级缓存最多发一次请求）；`listAgents` 行尾追加 `— project <name>`（查不到名字退化显示 id），未绑定行不含 project 字样；`updateAgent` 的 nothing-to-update 文案加 `project_id`，回执新增 `; project unbound` / `; project <id>`；`validateInput` 两个 case 加 `isStringOrNull('project_id')`；工具 schema 的 `project_id` 参数与 `nontica_api` description 同步语义 |
| `internal/daemon/prompt_files.go` | `conversationBriefTools` 与 `conversationBriefProjectlessTools` 两段文案的 `create_agent` / `list_agents` / `update_agent` 子句按 6.6 更新（详见 §4） |
| `internal/daemon/assets_issue_tools_node_test.go` | 新增 `TestAssetsIssueToolsNodeAgentProjectBinding`（7 条子断言，见 §2）；既有 `TestAssetsIssueToolsNodeAgentActions` 因行为变化同步两处期望：create body 增加 `"project_id": "pr-1"`（缺省继承当前项目）、`list_agents` 断言变为两次 GET（agents + projects 标注请求） |
| `cmd/nontica/task.go` | `agentView` 增加 `ProjectID *string`（json `project_id`，nil = 工作区级） |
| `cmd/nontica/agent.go` | `agentUpdateFlags` 加 `project`；`buildAgentUpdateBody` 在 `flags.Changed("project")` 时写 `body["project_id"] = f.project`（保持纯函数，不解析）；`newAgentUpdateCmd` 的 RunE 把 `resolveWorkspaceRef` 提到 `buildAgentUpdateBody` 之前，`--project` 非空时 `resolveProjectRef` 后覆盖 id；`newAgentCreateCmd` 加 `--project <id|name|root_path>` flag（缺省不进 body），输出按服务端返回追加 `(project <id>)`；`agent list` 先 `GET .../projects` 一次建 Map，表头 NAME 后加 `PROJECT`（`%-16s`），行内名字查不到用 `shortID`、未绑定 `-`，原 FOLLOWUP 列保留 |
| `cmd/nontica/agent_test.go` | `newUpdateFlagSetForTest` 加 `--project`；新增 `TestBuildAgentUpdateBodyProjectExplicitEmpty` / `TestBuildAgentUpdateBodyProjectUnchanged` / `TestBuildAgentUpdateBodyProjectOnlyIsAField` |
| `cmd/nontica/conversation.go` | `conversation create` 输出新增自动带出分支：未传 `--project` 但服务端返回的 `c.ProjectID` 非空 → 打印 `(project auto-bound from agent)`；显式 `--project` 分支保持原样 |
| `cmd/nontica/conversation_test.go` | fake 的 POST /conversations 改为按请求体回显 `project_id`（真实服务端语义：缺省 = null）；新增 `TestConversationCreateAutoBoundReportsProject` 钉住自动带出输出 |
| `README.md` | 概念段、CLI 示例、API 表 3 行、已知限制段（详见 §4） |

## 2. 验证命令实际输出

```
$ export PATH=$PATH:$HOME/go/bin:/usr/local/go/bin

$ go build ./... && go vet ./...
OK (no output = clean)

$ go test ./cmd/nontica/ -count=1
ok  	nontica/cmd/nontica	0.230s          # 63 passed

$ go test ./internal/daemon/ -count=1
ok  	nontica/internal/daemon	2.480s          # 136 passed（node 在 PATH，node harness 真实执行）

$ golangci-lint run ./cmd/...
0 issues.   (exit=0)

$ golangci-lint run ./internal/daemon/...
exit=1, 11 条 shadow 报警 —— 与 HEAD 基线完全一致（增量 0）：
  4 条在 assets_issue_tools_node_test.go（既有用例的 r := 遮蔽，本次只在既有用例体内改了期望值/加了新测试，
    新测试自身的 r 用的都是复用赋值或独立作用域，无新增报警）
  7 条在 extension_assets.go / extension_assets_test.go（本次未触碰的文件）
  对照方法：git worktree add /tmp/nontica-baseline HEAD → 同命令跑基线，diff 两个输出集合，仅行号漂移。

$ CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/
darwin OK

$ CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/
windows OK

$ gofmt -l ./cmd/nontica ./internal/daemon
(empty = clean)
```

新测试覆盖的任务要求（AC14 / R5、AC15 / R6）：

- `NONTICA_PROJECT_ID=pr-1` 下 `create_agent {name}` → 请求体 `project_id == "pr-1"`，文案 `(project pr-1)`。
- `NONTICA_PROJECT_ID` 为空 → 请求体**不含** `project_id` 键，文案 `(workspace-level)`（显式 `''` 同样不含键）。
- 显式 `project_id: ' X '` → 请求体为 trim 后的 `'X'`（覆盖缺省）。
- `update_agent {agent_id, project_id: ''}` → PATCH 体恰为 `{"project_id": ""}`，回执含 `; project unbound`。
- `update_agent {agent_id, project_id: 123}` → `update_agent: project_id must be a string`，零 fetch。
- `list_agents`：`/projects` 返回 `[{id:'p1', name:'Alpha'}]`，绑定行含 `— project Alpha`，未绑定行不含 `project`，且恰好多发一次 GET `/projects`。
- CLI：`--project ""` → `body["project_id"] == ""`；不带 flag → 无键；只带 `--project x` 不报 `errNoAgentUpdateFields`；`conversation create --agent` 在服务端返回 project 时打印 `project auto-bound from agent`，工作区对话回归用例（`TestConversationCreateProjectless`）继续通过。

## 3. 与 design.md §5/§6 的偏差

1. **§5 create_agent 的 `''` 处理**：design 只写「`project_id` 非空才放进 body」。实现上 `agentBodyFromInput` 对 create/update 统一把显式 `''` 放进 body（update 的 PATCH 解绑语义必需，见主任务 6.1），因此 `createAgent` 在 `bound === ''` 时显式 `delete body.project_id`。效果与 design 等价（create 的缺省 / `''` 都表现为请求不含键），且不破坏白名单 helper 的 PATCH 语义；有测试钉住两条路径。
2. **§5 update_agent 回执**：design 未要求回执变化；实现为 `update_agent` 回执加了 `; project unbound` / `; project <id>`。原因：该文件既有约定是「回执必须描述本次调用做了什么」（`model cleared` 等同款），不报 project 变化模型无法确认请求效果。属文件内既有约定的自然延伸。
3. **§6 agent update RunE 条件**：design 写「若 `f.project != ""` 则 resolveProjectRef」；实现为 `flags.Changed("project") && flags.project != ""` 双条件。`Changed` 判断是防御性的（该分支里 `f.project` 必然非空才解析），与 design 行为一致，仅更明确。
4. **§6 agent list 表头**：主任务文本只要求「NAME 后加 PROJECT 列」；实现保留原 FOLLOWUP 列（第一次实现时误删，已恢复并核对表头/行参数一一对应）。任务范围是「新增列」，非「替换列」。
5. **§6 conversation create 输出**：任务写「输出追加 `(project auto-bound from agent)`」；实现把整行输出为 `conversation <id> created (project auto-bound from agent) (agent <id>)`，以保持与既有两行输出（`in project %s` / `at workspace level`）相同的句式，信息量一致。
6. **既有测试期望同步**：`TestAssetsIssueToolsNodeAgentActions` 的 create body 期望与 `list_agents` 调用数断言随行为变化更新（缺省绑定 + 标注多发一次请求），这是行为变更的直接后果，design 未列出但不可避免。

## 4. 文案最终版本

### prompt_files.go 两段 diff（节选，省略未变部分）

```diff
--- a/internal/daemon/prompt_files.go
+++ b/internal/daemon/prompt_files.go
@@ conversationBriefTools（与 conversationBriefProjectlessTools 同句式）
-…；create_agent — 在本工作区新建一个 agent：名称，可附模型 / thinking 等级 / 指令 / 并发数 / 是否给后续建议；
- 新 agent 未绑定 runtime，可在任意在线 runtime 上运行；list_agents — 列出本工作区所有 agent，拿到 agent_id；
- update_agent — 改某个 agent 的名称 / 模型 / thinking 等级 / 指令 / 并发数 / 后续建议开关，需要 agent_id，
- 空字符串清除模型 / thinking / 指令；…
+…；create_agent — 在本工作区新建一个 agent：名称，可附 project_id 绑定到项目（缺省为当前对话所在项目），
+ 也可附模型 / thinking 等级 / 指令 / 并发数 / 是否给后续建议；新 agent 未绑定 runtime，可在任意在线 runtime
+ 上运行；list_agents — 列出本工作区所有 agent，拿到 agent_id，绑定项目的 agent 标注所属项目；update_agent —
+ 改某个 agent 的名称 / 模型 / thinking 等级 / 指令 / 并发数 / 后续建议开关 / 所属项目，需要 agent_id，
+ 空字符串清除模型 / thinking / 指令，project_id 传空字符串解绑；…
```

两段（`conversationBriefTools`、`conversationBriefProjectlessTools`）的 agent 子句完全一致，仅 `list_issues` 起之后按各自原样保留。既有 `TestConversationBriefMentionsProjectTools` 的子串断言全部继续命中，无快照测试需要改期望。

### JS 工具 schema `project_id` 参数（最终版）

```
project_id: { type: 'string', description: 'update_project / delete_project: project id (UUID) from a
list_projects call. list_issues: only issues of this project (defaults to the current project).
create_agent: bind the new agent to this project (defaults to the current conversation\'s project;
a workspace-level conversation leaves it unbound). update_agent: rebind to this project id; an empty
string unbinds.' }
```

### README diff 摘要

- **概念段（§workspace 与 project）**：新增一条「**agent 可绑定项目（`project_id`，可空）**：绑定的 agent 在新建对话时只给 `agent_id` 就会自动带出项目（显式给不一致的 `project_id` → 400 `agent belongs to another project`）；工作区 agent（Nino）永不绑定；删除项目时绑定在该项目上的 agent 解绑保留（`ON DELETE SET NULL`）。」
- **CLI 示例区**：`agent delete` 行后新增 4 行示例——`agent create reviewer --model gpt-x --project shop`（注明缺省不绑定、需 server 已应用迁移 017）、`agent update reviewer --project other`（改绑）、`agent update reviewer --project ""`（解绑回工作区级）、`agent list`（注明 PROJECT 列、未绑定 `-`、需迁移 017）。
- **API 表**：`GET/POST .../agents` 请求体加 `project_id?`，说明「须属于本 workspace，否则 400 `project not found`；省略 / `""` = 不绑定」；`PATCH/DELETE .../agents/{id}` 的 PATCH 字段加 `project_id?`，说明三态（键不出现不改 / `""` 解绑 / 非空改绑）与对工作区 agent 的 400 `the workspace agent cannot be bound to a project`（`""` 幂等放行）；`POST .../conversations` 补「只给 `agent_id` 且该 agent 绑定了项目 → 项目自动带出，响应 `project_id` 反映真实结果；显式 `project_id` 与 agent 绑定的项目不一致 → 400 `agent belongs to another project`」。
- **已知限制段**：nontica_api 白名单句子更新为「`create_agent` / `update_agent` 只能设置 … / followup_suggestions / project_id（`create_agent` 缺省绑定当前对话所在项目，工作区对话不绑定；`update_agent` 的 `project_id` 传 `""` 解绑）」。
