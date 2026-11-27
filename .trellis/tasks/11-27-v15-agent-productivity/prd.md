# v1.5：让 agent 真正能干活——任务附件、agent 配置页、可观测性、worktree 保留

## Goal

v1（pi-scheduler-mvp）到 v1.1（pi-capabilities）解决了「任务能跑、能控制、能配指令」；v1.5 解决「agent 干完活之后」的事：它改的代码不会丢、用户给它塞资料不用手拷、agent 配置不用敲 CLI、任务失败/耗时/用量一眼能看懂。

父任务：持有需求集、子任务映射与跨子任务验收；本身不是实施目标。

## Background

- 现状（HEAD 830911f）：`execenv.Cleanup`（`internal/execenv/prepare.go:81-113`）在任务结束后立刻 `git worktree remove --force` + `branch -D nontica/<task-id>`，agent 产生的改动**全部丢弃**；非 git cwd 则原地改。
- `task.result` JSONB 里已经存了 `TaskResult{output, session_id, work_dir, usage[]}`（`internal/protocol/messages.go:216-223`），但桌面端详情页只把 `result` 当一个 JSON 折叠（`TaskDetail.tsx:122-128`），`failure_reason` 没有任何展示。
- `classifyExecuteFailure`（`internal/daemon/daemon.go:1139-1158`）已区分 `provider_network / provider_auth / provider_quota / agent_error / timeout`，但 server 重试白名单只有 `runtime_offline / runtime_recovery / timeout / provider_network`（`internal/service/task.go:34-39`）。
- server 在 steer 时已 `NotifyTaskSupplement`（`internal/handler/task.go:346`），daemon `readTaskWakeupMessages`（`internal/daemon/wakeup.go:284-310`）只处理 `task_available / task_cancelled / heartbeat_ack`，**没接 `task_supplement_available`**，插话靠 5s 轮询（README 已知限制）。
- 桌面端 agent 只有只读列表；`instruction` / `model` / `thinking_level` / `runtime_id` / `max_concurrent_tasks` 的修改要走 `nontica agent update` 或 `PATCH /api/agents/{id}`。
- 决策演变（2026-11-27）：原计划 v1.5 含 skills 下发（`advice.md` G 节），经讨论改为「自动发现 + 一律 `--approve`」（任务 `11-27-pi-auto-discover`），**skills 下发从 v1.5 移除**；agent 表 `skills` 列继续闲置，多 daemon 机一致性需求出现时再议。

## Decisions（用户已确认，2026-11-27）

| # | 决策 |
|---|---|
| D1 | v1.5 不做 issue / project / inbox / workspace 层；单用户产品，等有「人机交接」需求再引入轻量 `in_review` 态 |
| D2 | MCP 继续留 v2；extensions / MCP 仍以 `--no-extensions --no-mcp` 关闭 |
| D3 | skills 下发移出 v1.5（见 Background 最后一条） |
| D4 | 拆 4 个子任务（A–D），A 与 C 是 Go 侧、B 是桌面端、D 是 Go 侧 + 一个产品决策；互不阻塞，可并行 |

## Requirements（跨子任务汇总，细节在各子任务 prd）

- R1 **任务级上下文文件**（A）：`POST /api/tasks` 与 `nontica task create` 可附带文件列表；daemon claim 后把它们落进 `<work_dir>/.nontica/context/`，任务简报里列出清单；CLI 用路径，HTTP 用 multipart 或 base64（子任务 design 决定）。
- R2 **agent 配置页**（B）：桌面端可新建 / 编辑 agent 的 `name / instruction / model / thinking_level / runtime_id / max_concurrent_tasks`，消费现有 `POST/PATCH /api/agents`；保存后 WS `ui:agent` 自动刷新列表。
- R3 **可观测性**（C）：
  - C1 详情页把 `failure_reason` 分级展示（重试中 / 配置错误 / 用量耗尽 / 网络或 runtime / agent 自身错误），`provider_auth / provider_quota` 给出「不会自动重试」的明确提示。
  - C2 详情页展示 `result.usage`（按 model 汇总 input / output / cache_read / cache_write）。
  - C3 daemon 接上 `daemon:task_supplement_available`，插话即时送达（去掉 5s 延迟）。
  - C4 重试白名单是否纳入 `provider_quota`（退避后重试）留子任务讨论；默认**不改**。
- R4 **worktree 保留策略**（D）：任务结束后**不再删除分支** `nontica/<task-id>`；worktree 目录按可配置时长保留（daemon 配置 `worktree_retention`，默认如 `24h`），到期由 daemon 启动时与周期性 GC 清理；任务详情页显示分支名与「改动是否还在」。`completed` 与 `failed/cancelled` 是否区别对待由子任务决定。
- R5 README / spec 跟随各子任务更新。

## Acceptance Criteria（父任务级：端到端）

- [ ] AC1 提交一个带 2 个附件文件的任务到 git 仓库 cwd → agent 在 worktree `.nontica/context/` 下读到这两个文件 → 完成后 `git branch --list 'nontica/*'` 能看到该任务分支，`git log` 含 agent 的提交（或工作区改动可见）。
- [ ] AC2 桌面端新建 agent、填 instruction、绑 runtime → 不重启任何进程 → 下一个任务带上指令（消息流里 agent 行为符合指令）。
- [ ] AC3 任务详情页：一个因 API key 错误失败的任务显示「配置错误，不会自动重试」；一个成功任务显示 token 用量。
- [ ] AC4 运行中任务，桌面端 steer → 1s 内消息流出现 user 消息（不再是 5s 轮询延迟）。
- [ ] AC5 daemon 重启后，超过保留期的 worktree 被清理，未超期的保留；分支不受影响。
- [ ] AC6 四个子任务各自归档，README / backend / frontend spec 同步更新。

## Task Map

| 子任务 | 交付物 | 独立验收 | 依赖 |
|---|---|---|---|
| A `task-context-files` | task 表 `context_files JSONB`、`POST /api/tasks` 与 CLI 扩展、`ClaimedTask.context_files`、daemon 落盘 `.nontica/context/`、简报列清单 | 带附件任务 → worktree 内文件存在且 agent 读到 | 无（协议字段加在 `ClaimedTask`，与 pi-auto-discover 不冲突） |
| B `desktop-agent-settings` | agent 新建 / 编辑对话框、instruction 多行编辑、runtime 下拉、保存后 `ui:agent` 刷新 | 桌面端建 agent → `GET /api/agents` 出现；改 instruction → 新任务生效 | 无（消费已有 API） |
| C `task-observability` | 详情页 failure_reason 分级 + usage 展示；daemon `readTaskWakeupMessages` 接 supplement 唤醒 | AC3 + AC4 | 无 |
| D `worktree-retention` | daemon 配置 `worktree_retention`；`execenv.Cleanup` 改为保留分支 + 延时删 worktree；启动 + 周期 GC；任务响应带 `branch`；详情页显示 | AC1 后半 + AC5 | 建议在 A 之后（A 也要动 `ClaimedTask` 与 `execenv`） |

## Out of Scope（v1.5）

- skills 下发、MCP、extensions 放开、多 provider。
- issue / project / inbox / 评论 / 看板 / 多租户。
- 运行中任务热更新 agent 配置（pi 能力边界）。
- worktree 改动的自动 PR / commit 归档到主分支（D 只负责「不丢」，怎么合回去是人来做）。
