# PRD — Project-less conversations (workspace chat)

## 背景

对话（conversation）目前**必须**属于一个 project（`conversation.project_id NOT NULL`，turn task 的 `cwd = project.root_path`）。一个刚建的 workspace 没有任何 project 时，「对话」页只能新建项目，无法直接和 Nino 聊天——而「还没有项目」恰恰是最需要 Nino 帮忙的时候（让它帮忙建项目、问问题、做规划）。

用户诉求（m02574）：「对话应该支持没有任何项目的对话，就是用于还没有任何项目的时候」。

## 目标

- workspace 里没有 project 时也能新建对话并多轮聊天
- 这种对话里 Nino 可以用 `create_project` 帮用户建项目（闭环：工作区对话 → 建项目 → 到新项目下开对话）
- 已有的项目内对话行为、API、CLI 不变

## 需求

### R1 数据模型
- `conversation.project_id` 可空；`task.project_id` 可空（只有对话 turn task 会为空）。FK 保留。
- `project_id IS NULL` 的对话 = **工作区对话**。
- 两个一致性 trigger 放行 NULL：conversation 的 project/workspace 一致性检查在 `project_id IS NULL` 时直接通过；task 的「conversation 与 task 的 project 一致」改为「两者相等 **或都为 NULL**」。

### R2 工作目录
- 工作区对话的 turn task 的 `cwd` = `~/.nontica/workspaces/<workspace_id>/`（daemon 现有 `WorkspacesRoot` 之下，按 workspace 分目录）。
- 这个目录由 daemon 在启动 pi 之前 `MkdirAll`（仅对 `project_id IS NULL` 的 task），所以用户无需提前创建。
- 非 projectless task 的 `os.Stat` 保护（目录不存在 → agent_error）保持不变。

### R3 API
- `POST /api/workspaces/{wid}/conversations`：`project_id` 可省略或为 `null`/空串 → 创建工作区对话；传了则行为不变（必须存在于本 workspace，否则 404）。
- 对话 DTO 的 `project_id` 为 `null` 表示工作区对话。
- `GET …/conversations?project_id=<id>` 过滤不变；工作区对话只在不过滤时出现（它不属于任何 project）。
- `SendMessage` / 回放 / 归档对工作区对话与普通对话完全一致。
- agent 解析：`project_id IS NULL` 时跳过「project 默认 agent」这一级（没有 project），其余优先级不变（显式 agent → Nino）。

### R4 daemon 行为
- 工作区对话的 turn：简报前缀额外说明「当前对话不属于任何项目，工作目录是工作区默认目录；用户想建项目时用 create_project，建好后提示到新项目下新开对话」。
- 工具集：`create_project` + `run_issue`（issue 永远属于某个 project，用 issue_id 引用即可）；**不注册 `create_issue`**（它必须带 project_id）。
- 没有 `human_token` 时和现在一样不注入任何工具，简报说明。

### R5 桌面端
- 新建对话对话框：「项目」不再必填。有一个明确的「工作区对话（不选项目）」选项；没有 project 时默认选中它，提交按钮可用。
- 对话列表的 badge 对工作区对话显示「工作区」。
- 对话视图顶部的项目 badge 显示「工作区对话」。
- 其它页面（任务 / issue / 项目）不变：任务和 issue 仍然必须有 project。

### R6 CLI
- `nontica conversation create` 的 `--project` 变为可选；不带 `--project` 创建工作区对话。
- `conversation list` 的 PROJECT 列对工作区对话显示 `-`。

### R7 文档
- README「概念：对话」段落与 CLI 用法、daemon `human_token` 行、首期限制补充工作区对话。
- spec：backend quality-guidelines（trigger NULL 规则、cwd 回退、工具集）、error-handling（新 400 文案）、frontend component-guidelines（对话框选项）。

## 非目标

- 不让 `create_project` 切换当前对话的项目（设计不变：agent/project 在对话创建时固定）。
- 不给普通任务（非对话）开放无 project。
- 不为工作区对话提供「稍后绑定项目」的编辑功能。
- 不改 `~/.nontica/workspaces/` 现有布局（outbox、日志仍在原位，新增 `<workspace_id>/` 子目录）。

## 约束

- 迁移只放宽约束，不改旧数据；down migration 需处理「存在 NULL 行」的情况（回滚前若有工作区对话则拒绝，提示先归档删除）。
- `cwd` 仍是 server 下发的快照（daemon 不自己推导路径），保持「server 决定 cwd」的现有契约。
- 三个层的 DTO（Go `*string`/`Nullable`、TS `string | null`、CLI）字段名保持 `project_id`。

## 验收标准

- AC1 迁移 010 up/down 可往返；`project_id IS NULL` 的 conversation / task 能插入；trigger 对「都为 NULL」放行、对「一个 NULL 一个非 NULL」拒绝。
- AC2 `POST …/conversations` 不带 project_id → 201，`project_id: null`；带不存在的 project_id → 404（不变）。
- AC3 工作区对话发第一条消息 → task 的 `cwd` = `~/.nontica/workspaces/<wid>/`、`project_id` 为 NULL；daemon 创建该目录并成功运行 pi；第二条消息沿用同一 session（记忆保留）。
- AC4 工作区对话的扩展只注册 `create_project` 和 `run_issue`；让它「建个项目 xxx 路径 yyy」→ 项目出现在项目页（`ui:project`），工具结果提示到新项目下新开对话。
- AC5 桌面端：无 project 的 workspace 能新建工作区对话、聊天、看到回复；列表 badge「工作区」；视图 badge「工作区对话」。
- AC6 CLI：`conversation create "标题"`（无 --project）成功；`list` 显示 `-`。
- AC7 现有测试全部通过；新增测试覆盖 AC1–AC4、AC5 的关键路径；`tsc`、vitest、`go test -race`、golangci-lint 全绿。
- AC8 README / spec 更新。
