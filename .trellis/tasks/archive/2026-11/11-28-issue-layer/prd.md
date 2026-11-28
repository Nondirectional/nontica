# issue 层：人写需求单，task 变成 issue 下的一次 run

> 状态：**R1–R7 全部实施**（R1–R4 server + CLI 提交 `3e6223a`；R5–R7 桌面端见后续提交）。决策：D3 失败保持 `in_progress`，D4 description 不进 prompt。

## Goal

在 `task` 之上加一层 `issue`：人用自然语言写「要做什么」，agent 跑出来的每次 `task` 都挂在这个 issue 下。一个 issue 对应多次 run（首次执行、失败重试、看完结果再 follow-up、换个 agent 再试），issue 自身有一条面向人的状态流 `open → in_progress → in_review → done`（可 `reopen`）。

这层解决的不是调度问题（task 状态机已经够用），而是**人机交接**：现在任务跑完就结束了，没有「结果等人看、看完了再说下一步」的地方；follow-up 也只能重新建一个毫不相关的 task，丢掉上下文。

## 现状锚点（HEAD `93588dc`）

- `task` 表（`pkg/db/migrations/001_init.up.sql:38-63`）：`status IN ('queued','dispatched','running','completed','failed','cancelled')`，已有 `parent_task_id`（只用于 `CreateRetryTask`，`pkg/db/queries/task.sql:130-142`，复制 prompt/cwd/model/attempt+1/context_files）、`source IN ('api','cli')`、`context_files JSONB`。**没有 issue_id**。
- 与 multica 的差异（`11-26-pi-scheduler-mvp/design.md:38`）：MVP 时明确不做 issue；`11-27-v15-agent-productivity/prd.md` D1：「等有『人机交接』需求再引入轻量 `in_review` 态」——本 PRD 就是那个时点。
- UI 事件：`ui:snapshot`（整体替换 tasks/runtimes/agents 三个 Map，`realtime.ts:192`）、`ui:task`（upsert）、`ui:agent` / `ui:agent_deleted`。桌面端 `AppView = 'tasks' | 'agents'`（`realtime.ts:71`），主导航在 `App.tsx:214`。详情页 `TaskDetail.tsx` 消费单个 task。
- agent 级 skills / MCP / instruction 刚接通（`11-28-agent-capabilities`），issue 可以直接复用 agent 配置，不需要自己存 model / mcp。
- `cancel_requested_at` 两阶段取消、终态 outbox、claim 事务都不受本层影响。

## 概念映射（multica → nontica）

| multica | nontica 现状 | 本 PRD |
|---|---|---|
| Issue（需求单，人写，状态流） | 无 | 新 `issue` 表 |
| Issue 下的 task run | `task`（顶层） | `task.issue_id` 可空外键；无 issue 的 task 保持原样（API/CLI 直接建的「一次性」任务） |
| assignee | `task.agent_id`（每次 run 各自指定） | `issue.default_agent_id`（可空，新建 run 时的默认值，run 可覆盖） |
| Issue 描述 / 评论 | `task.prompt` | `issue.title + issue.description`（Markdown）；评论 **不做**，follow-up 的 prompt 就是下一轮 |
| in_review | 无 | `issue.status`，由 task 终态自动推导（见状态机） |

## Requirements

### R1 数据模型（迁移 `004_issue`）

```sql
CREATE TABLE issue (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'open'
        CHECK (status IN ('open','in_progress','in_review','done')),
    default_agent_id UUID,              -- 新建 run 时的默认 agent；NULL → default agent
    cwd TEXT NOT NULL,                  -- 与 task.cwd 同义；issue 下所有 run 共享
    context_files JSONB NOT NULL DEFAULT '[]',  -- 复用 task.context_files 的 {path, content_base64} 形状
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE task ADD COLUMN issue_id UUID REFERENCES issue(id) ON DELETE SET NULL;
CREATE INDEX idx_issue_status ON issue (status, updated_at DESC);
CREATE INDEX idx_task_issue ON task (issue_id, created_at);
```

- `ON DELETE SET NULL`：删 issue 不删历史 run（与 `agent_delete` 对 task 的处理一致——task → agent 无外键，历史任务保留 `agent_id`）。
- `context_files` 从 issue 复制到每个新 run（和 `CreateRetryTask` 一样的 INSERT … SELECT），issue 是「资料包」的归属处，task 只是一次使用。
- `description` 是 Markdown，**不进 system prompt**：prompt 仍是用户每次写的话；description 是人看的需求说明。agent 需要背景时用 follow-up prompt 或 context_files（D4）。

### R2 API

- `POST /api/issues` `{title, description?, default_agent_id?, cwd, context_files?}` → 201 issue（status `open`）。
- `POST /api/issues/{id}/runs` `{prompt, agent_id?, model?, thinking_level?, context_files?}` → 201 task：`issue_id` 写入，`cwd` / `context_files` 缺省继承 issue，`agent_id` 缺省用 `default_agent_id`，issue 状态 → `in_progress`。这是「首次执行」和「follow-up」共用的入口。
- `GET /api/issues?status=` / `GET /api/issues/{id}`（含 `runs: task[]` 摘要，按 created_at）。
- `PATCH /api/issues/{id}` `{title?, description?, default_agent_id?, status?}`：`status` 只允许人改 `in_review → done | open`（reopen）、`done → open`；其它转移由系统推导（见状态机），手工指定返回 409。
- `DELETE /api/issues/{id}`：204，`task.issue_id` 置空；运行中的 run 不动（它们本来就是独立任务）。
- `POST /api/tasks`（旧入口）不变；返回的 task 多一个 `issue_id?`。`taskResponse` 加 `IssueID *string json:"issue_id,omitempty"`。
- WS：`ui:issue`（upsert）+ `ui:snapshot` 增加 `issues: Issue[]`。不新增 `ui:issue_deleted`——复用 `ui:agent_deleted` 的模式（单独事件、payload `{id}`），原因同 `realtime.ts:231` 注释：upsert 语义是替换，删除必须显式。

### R3 状态机

```
            ┌──────────────── run 进入 dispatched/running ───────────────┐
            │                                                              ▼
  open ─────┼────► in_progress ── run 终态 completed ──► in_review ──(人)──► done
    ▲       │            │                                              │
    │       │            │ run 终态 failed/cancelled                     │
    │       │            ▼                                              │
    │  (人 reopen)   in_progress（不动；失败不是 issue 的状态）          │
    │                    │                                              │
    └────────────────────┴────────────── (人 reopen) ◄───────────────────┘
```

- **系统转移**（只由 task 状态变化触发，在 `CompleteTask` / `FailTask` / `cancel-ack` 之后、同一请求内 UPDATE）：
  - issue 下任一 run 进入 `dispatched` 或 `running`，且 issue 是 `open` → `in_progress`；
  - issue 下**所有** run 都到终态，且**最后一个**（按 `completed_at`）是 `completed` → `in_review`；
  - 最后一个是 `failed` / `cancelled` → **保持 `in_progress`**（agent 没交出可审的东西，人得决定重跑还是改需求）。这一条是和 multica 最大的差异：multica 失败会回 `open`，这里保持 `in_progress` 是因为「有 run 在等人的下一步」。
- **人工转移**：`in_review → done`（验收）、`in_review → open`（打回）、`done → open`（reopen）。`open → in_progress` 只能由系统触发。
- 转移写在 `internal/service/issue.go` `advanceIssueStatus(ctx, tx, issueID)`，和 task 终态写入同一事务；重复终态上报（幂等 replay）不重复推进（先比当前 status）。

### R4 CLI

- `nontica issue create <title> --desc <md|--desc-file> --agent <id|name> --cwd <dir> [--context <path>…]`
- `nontica issue run <id> <prompt | --prompt-file>`（= `POST /runs`）
- `nontica issue list [--status <s>]` / `show <id>`（含 run 列表与每个 run 的 status / failure_reason / usage 汇总）
- `nontica issue close <id>` / `reopen <id>`
- `nontica task list --issue <id>` 过滤。

### R5 桌面端

- 主导航加第三个 tab「Issues」（`AppView = 'tasks' | 'agents' | 'issues'`），`IssuesPage`：左侧列表（status 分组 / 筛选，标题 + 最近 run 状态 + 相对时间），右侧 `IssueDetail`：
  - 标题 / description（渲染 Markdown）/ 状态 badge / 默认 agent / cwd；
  - run 时间线：每个 run 一行（序号、状态、耗时、usage 合计、failure_reason 分级复用 `failure-reason.ts`），点击展开 transcript（复用 `TaskDetail` 的消息流，`store.messagesByTask` 已按 task 存）；
  - 底部输入框「继续 / follow-up」：发 `POST /runs`，默认 agent 继承 issue，可临时切换 agent（下拉复用 AgentsPage 数据）；
  - 状态操作按钮按状态显示：`in_review` → 「验收完成」「打回」；`done` → 「重新打开」。
- 新建：`NewIssueDialog`，字段同 CLI；「上下文文件」区块复用 `NewTaskDialog` 的 `context-attachments.ts` 与 IPC。
- `TaskDetail` 顶部若 `issue_id` 非空显示所属 issue 标题链接。
- `TasksPage` 不变（run 仍出现在任务列表里，这是「所有 run」视图）。

### R6 测试

- Go：状态机表驱动测试（open→in_progress、全部终态+最后 completed→in_review、最后 failed→保持、人工转移越权 409、幂等 replay 不推进）；`POST /runs` 继承 cwd/context_files/agent；删 issue 后 `task.issue_id` 为 NULL 且 task 仍可读；`ui:issue` 广播。
- CLI：`issue run` body 构造；`--context` 复用 `readContextFiles`。
- 桌面端：`IssuesPage` 渲染分组与 badge；`IssueDetail` 时间线；follow-up 提交 payload；状态按钮按状态出现；`realtime` store `issues` Map 的 snapshot / upsert / remove。

### R7 文档

- README：「Issues」一节（概念 + 与 task 的关系 + 截图位）；CLI 速查。
- spec：`database-guidelines.md`（issue 表、`issue_id` 外键、ON DELETE 语义）；`state-management.md`（第五个 Map + `ui:issue` / `ui:issue_deleted`）；`component-guidelines.md`（主从布局：列表 + 详情 + 行内输入）。

## Decisions（待拍板）

| # | 决策 | 备选与否决理由 |
|---|---|---|
| D1 | **issue 是独立表，不是 task 的 `parent_task_id` 复用** | 复用 parent 链会把「重试」和「follow-up」混在一起：重试是同一 prompt 的 attempt+1，follow-up 是新 prompt；且 parent 链没有标题/描述/状态可挂。 |
| D2 | **`task.issue_id` 可空，`POST /api/tasks` 不动** | 一次性任务（脚本、测试、e2e）不需要 issue；强制挂 issue 会让 CLI/自动化多一步。两种入口并存。 |
| D3 | **失败不回 `open`，保持 `in_progress`** | multica 失败回 open 等人重新指派；nontica 是单用户，失败后人的动作是「再 run 一次」或「改需求」，两者都在 in_progress 下直接可做，回 open 会丢失「已有 run 在等」的语义。 |
| D4 | **`description` 不进 prompt** | 进 prompt 等于每次 run 都把需求文档塞给 agent，和「prompt 是人说的话」冲突；需要背景就走 context_files（已有落盘 + brief 列表机制）或 follow-up 时贴。**备选**：`POST /runs` 加 `include_description: bool`（默认 false）作为显式开关——如果你觉得多数场景都想带，就改成默认 true。 |
| D5 | **run 继承 issue 的 cwd / context_files，但 run 可覆盖** | context_files 继承是因为「资料包」属于 issue；可覆盖是因为某次 run 可能只需要子集。cwd 可覆盖是为了 worktree 场景（用户自己开 worktree 后指向它，与 `11-27-no-worktree` 的「应用零介入 git」一致）。 |
| D6 | **不做评论 / 不做 issue 级 MCP / skills** | 评论用 follow-up prompt 替代；MCP/skills 已经在 agent 上，issue 只选 agent。 |
| D7 | **状态推导放在 server（task 终态事务内），不放在 daemon** | daemon 只认 task；issue 是 UI 概念。放 server 保证 `CompleteTask` 幂等 replay 时不会乱推。 |
| D8 | **删 issue 置空 `task.issue_id`，不删 run** | 与 agent 删除一致：历史 run 保留可查；运行中的 run 不受影响。 |
| D9 | **默认 agent 存在 issue 上（`default_agent_id`），不强制每个 run 指定** | follow-up 时「换个 agent 再试」是核心场景，所以 run 可覆盖；但 issue 级默认值让 UI 只需一个下拉。 |

## Acceptance Criteria（实施后）

- [ ] AC1 CLI：`issue create` → `issue run` → daemon 领取的 task `issue_id` 正确、`cwd` / `context_files` 继承；issue `open → in_progress`；run 完成 → `in_review`；`issue close` → `done`；`reopen` → `open`。
- [ ] AC2 失败路径：run `failed` → issue 保持 `in_progress`；再 run 一次成功 → `in_review`。
- [ ] AC3 两个 run 并发（同 issue）：第一个完成、第二个失败 → 最终按**最后完成的**那个判定；全部终态前不进 `in_review`。
- [x] AC4 桌面端 Issues tab：列表分组、详情时间线含 usage 与 failure_reason 分级、follow-up 输入框提交后新 run 出现在时间线（经 `ui:task` + `ui:issue`）。（`IssuesPage.test.tsx` / `IssueDetail.test.tsx`）
- [ ] AC5 `POST /api/tasks` 不带 issue 的行为与现在完全一致（现有 e2e 不改）。
- [x] AC6 删除 issue 后历史 run 仍可在 TasksPage 打开，`issue_id` 为空。（`ui:issue_deleted` → `removeIssue`，task 行的 `issue_id` 变 null 后 TaskDetail 不再显示 Issue 链接）
- [x] AC7 README / spec 更新；`go test ./...`、桌面 tsc / vitest / build 全绿。

## Out of Scope

- issue 评论 / @mention / 通知；issue 模板；多 issue 批量操作。
- issue 级的定时 / 自动重跑（autopilot）。
- 跨 issue 的依赖图。
- description 进 prompt 的自动拼接（见 D4 备选）。

## 待你拍板的问题

1. **D4**：`description` 要不要默认进 prompt？我倾向不进（保持 prompt 纯净），但如果你平时写 issue 就是在写给 agent 看的，改成默认带更顺手。
2. **D3**：失败保持 `in_progress` vs 回 `open`——取决于你把 `open` 理解为「还没开始」还是「等人处理」。
3. **范围**：R5 桌面端整页是最大的一块（估 1 天）；要不要先做 R1–R4（server + CLI，半天）验证状态机手感，再决定 UI 形态？
