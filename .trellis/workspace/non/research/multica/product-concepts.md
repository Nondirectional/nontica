# Multica 产品概念与用户流程调研

## 1. 定位与边界

**一句话**：一个源码可见的团队工作区——把任务派给「跑在你自己电脑上的 AI 编码 CLI 智能体」，像同事一样接手、汇报、交回审查（`README.zh.md`）。命名取自 Multics 的分时复用：被复用的"用户"既可以是人也可以是机器（`VISION.zh.md`）。

**目标用户**：多人共用同一批智能体、混用多种 CLI、要求代码/凭据不出机器、有重复性工作要定时跑的小团队（2 人 + 一队 agent ≈ 20 人产能）。

**明确不做**（README）：①单人并行 agent + 每任务 diff 查看器/终端（worktree 工具更合适）；②想用供应商云沙箱、不维护在线机器；③以规划为核心（**没有 sprint/cycle/roadmap**）。

## 2. 核心概念词典

| 概念 | 定义与关键属性 | 关系 |
|---|---|---|
| workspace | 最上层隔离边界：成员/任务/项目/agent/skill/运行记录都在其中；有 slug（不可改）、任务前缀（可改）、**上下文**（注入所有 agent） | 容器 |
| member/role | `owner`/`admin`/`member`/访客(guest)；访客只见被分享的项目，不能跑 agent | 与 agent Access 正交 |
| project | 组织多条任务：状态(planned…)、lead、可见性（工作区/仅成员）、资源（GitHub repo 或本地目录）、工作流 | 含 issue |
| issue | 工作基本单位：`MUL-123`、7 内置状态/4 分类、优先级、负责人（人/agent/squad）、父子+阶段、阻塞关系、自定义属性（≤20）、产物、PR、唤醒 | 触发 run |
| status/workflow | 内置 7 态（backlog/todo/in_progress/in_review/blocked/done/cancelled）+ 自定义状态；项目可选 workflow，定义列顺序与「进入该列交给谁 + 完成后进入/打回退回」 | 约束 issue 流转 |
| assignee | 人（不建 run）/agent（建 run）/squad（先唤醒 leader） | 决定 run 归属 |
| agent | 可复用配置：指令、skills、runtime+模型+思考强度、**Access**、并发上限(默认 6)、env、MCP；不是常驻进程 | 在 runtime 上产生 run |
| runtime/daemon | daemon 跑在一台机器，发现 PATH 中的 CLI，为每个「工作区 × 工具」注册一条 runtime；心跳 15s，失联约 3min 判离线；并发默认 20 | 领取 run |
| run/attempt | 一次执行：8 态（deferred/queued/dispatched/waiting_local_directory/running/completed/failed/cancelled）；**run 完成 ≠ 任务完成** | issue/chat 的子记录 |
| comment/activity | 评论即触发面（@agent = 一次 run）；activity 时间线含系统动作（改状态、PR 关联、squad evaluation） | 上下文载体 |
| inbox | 成员的通知中心，按任务聚合成行；订阅制 | 人侧收口 |
| chat | 与 agent 的**完全私聊**（管理员也不可见），每条消息一轮 run，不自动建任务 | 另一种触发面 |
| squad | 1 名 agent leader + 成员（agent 或人）；分配后只唤醒 leader | 路由层 |
| skill | `SKILL.md` + 支持文件的能力包，挂给多个 agent | 能力复用 |
| autopilot | Runbook + 执行方 + 触发器（cron/webhook）+ 输出模式（建任务/仅运行） | 无人触发 |
| repository/VCS | 工作区级仓库列表 + 项目资源（ref/branch）；GitHub App 读 PR/CI，自托管可接 Forgejo/Gitea/GitLab | 交付闭环 |
| channel | 飞书/Lark、Slack、钉钉、企微、Telegram、微信；一 Bot 绑一 agent | 外部触发面 |
| usage | 按 token × 价目表估算的费用/时长/失败率，按 agent/squad/项目切分 | 观测层 |

## 3. 关键用户流程

**a. 新手路径**（`cloud-quickstart.zh.mdx`）：登录（邮箱码/Google）→ 接入运行时（Desktop 自动注册，或 Web 给出两条命令 `install.sh` + `multica setup`）→ 新建 agent（选 runtime + 起名即最小必填，可「让 AI 帮我写」）→ 建任务并选「创建者=agent」即自动成为负责人 → agent 在自己机器执行、边做边评论 → 默认置 `in_review` → 人验收/合并 PR（全部 PR 合并可按设置自动 `done`）。

**b. 指派后的内部链路**（`how-multica-works.zh.mdx`、`tasks.zh.mdx`、`assigning-issues.zh.mdx`）：校验 Access 与 backlog → 建 run 入队（运行时离线则一直排队，不迁移到别的机器）→ daemon 领取，注入 `MULTICA_TOKEN`(mat_, 24h)、工作目录、skill、MCP → 子进程跑 CLI（无人值守，`bypassPermissions`）→ 进度/评论/状态回写：开始→`in_progress`，交付→`in_review`（绝不直接 `done`）→ 失败按类型自动重试 2–3 次，`in_progress` 回 `todo`；PR 用分支名/标题/`Closes MUL-123` 关联。

**c. Inbox**（`inbox.zh.mdx`）：事件源=分配、@提及、订阅任务的评论/状态/字段变化、运行失败、项目新任务、前置阻塞清零、agent 建任务结果、autopilot 暂停。自动订阅=创建者/新负责人/评论者/被 @ 者。**"只在需要拍板时提醒"**靠两点：别人的任务默认「仅关键更新」（只推 @、参与过的讨论、`in_review/blocked/done`）；`H` 延后（1h/3h/1d/3d/1w/自选）、`E` 归档、`Z` 撤销、2000 条上限、我还处理了任务就自动归档（可配置四档）。

**d. Chat**（`chat.zh.mdx`）：私聊、可挂项目上下文、支持附件与「插话」（8 款工具、需版本）；/new /clear 概念在渠道侧；不自动转任务——你明确要求时 agent 以你的权限用 CLI 建 issue；可创建唤醒做「稍后汇报」。

**e. Autopilot**（`autopilots.zh.mdx`）：Runbook+执行方+cron（5 字段/多时间表/时区）/webhook（幂等键、事件名+actions+最多 20 条 payload conditions、256KiB、签名密钥）；产出=新任务（进入运行队列）或仅运行（无记录，离线即 skip）；投递/运行双历史可重放；7 天内 ≥50 次且失败率 ≥90% 自动暂停。

**f. Squad**（`squads.zh.mdx`）：队长收到三段注入（硬编码 Operating Protocol + 花名册 mention markdown + 小队指令）→ 发派活评论 @ 成员 → `squad activity` 记 evaluation → 停下；成员回复默认回队长，可切「成员直接交接」（3 轮往返/24h 20 次/失败/未点名 则交回）。

**g. Skills**（`skills.zh.mdx`）：手动 / 本地导入 / URL（GitHub、ClawHub、Skills.sh）/ 从运行时快照复制；`skill refresh` 就地更新但保留绑定；`SKILL.md` ≤1MiB、≤512 支持文件 ≤8MiB；按 provider 写入 `.claude/skills/`、`.agents/skills/`、`$CODEX_HOME/skills/` 等；仓库自带 `.agents/skills` 不会被自动登记。执行日志的「上下文回执」区分已送达/未验证/未送达。

**h. 权限与安全**（`agents.zh.mdx`、`members-roles.zh.mdx`、`security.zh.mdx`、`auth-tokens.zh.mdx`）：三条独立轴——工作区角色、agent Access（仅自己/工作区/指定成员，只有 owner 能改）、项目可见性（私有项目要求「触发者 + agent owner 都在名单」）。**安全边界 = 跑 daemon 的 OS 用户**：不提供文件系统沙箱（Codex `danger-full-access`、Claude `bypassPermissions`），隔离要靠专用用户/容器/VM；`custom_env` 与 MCP 配置明文存服务端（读改留审计）；agent 用 `mat_` 令牌，无法冒充人或读别的 agent 环境变量。

**i. 多渠道**（`channels.zh.mdx`）：群聊需 @Bot，私聊不需；首条消息回账号绑定链接；会话按 chat/thread/topic 隔离；`/issue`、`/new`、`/clear`、`/help`；钉钉/企微/Telegram/微信为社区维护，微信仅扫码账号私聊，企微仅文字。

**j. CLI/API**（`cli.zh.mdx`、`CLI_AND_DAEMON.md`）：`issue`（list/get/create/update/edit-description/batch/delete/assign/status/children/runs/rerun-task/blocked/comment 线程读取…）、`project`、`inbox`、`workflow`、`issue-status`、`label`/`property`、`quick-action`、`view`、`agent`/`skill`/`squad`、`autopilot`、`workspace`、`repo checkout`、`daemon`、`runtime`、`env`、`attachment`、`chat`、`config`、`auth/login/setup`、`update`。设计要点：agent 用的就是同一 CLI（`MULTICA_TOKEN` 决定作者身份），评论命令支持 thread/tail/cursor 以控上下文。

## 4. 视图与详情页

任务页 5 种布局：**列表 / 看板 / 表格 / 甘特图 / 泳道**（`issues.zh.mdx`），同一批数据；分组、排序、卡片字段可调；「保存为视图」（仅自己/工作区共享，项目视图受项目权限约束）+ 4 个内置视图（全部、我的工作、执行中、已订阅）；悬浮预览 + `J/K` 切换 + 批量编辑。

Issue 详情 IA：正文（描述/子任务/活动时间线）+ 右侧栏（属性、关系-阻塞/重复、执行日志与花费、产物按版本、Pull requests+CI、唤醒、环境、快捷操作、订阅）。甘特/工作流视图属项目维度。

## 5. 用量与商业化

三种部署形态（README）：Cloud 托管（数据在云、agent 在你机器）、Desktop（内置 daemon）、自托管（`multica setup self-host`，Docker Compose/Helm，日发匿名部署级快照，`DO_NOT_TRACK=1` 关闭）。**组织内自托管免费**（Multica License = Apache 2.0 + 托管服务/商业嵌入/商标附加条件）。

计费维度：产品内只有**估算用量**（token×内置价目表，可按运行时自定义价格，不产生账单）；`EE` 目录极小——`server/ee` + `packages/ee` 目前**只有 project-folders 一个功能**（`server/ee/README.md`、`packages/ee/README.md`，`go build -tags oss` 可剔除），说明商业化主要靠托管与授权，而非功能阉割。

## 6. 31 种 agent CLI 矩阵（`providers.zh.mdx`）

统一维度：检测命令 / 会话恢复 / Multica 托管 MCP / 在 Multica 选模型 / skill 注入路径。

- 全支持四列：Claude Code、Codex、Cursor Agent、OpenCode、Grok、Kimi、Kiro、Pi、Oh-My-Pi、Qoder(CN)、Qwen、CodeArts、CodeBuddy、DeepSeek Harness、Devin、ZCode、Reasonix、Trae、Hermes、Dim 等。
- **无 MCP 托管**：Amp、Factory Droid、Antigravity、Copilot CLI、DevEco、Muse、ZeroClaw。
- **模型由工具自管**：QwenPaw、MiniMax Code、ZeroClaw（Amp 的"模型"实为模式）。
- **无会话恢复**：MiniMax Code。**插话**仅 8 款（Antigravity/Claude/Codex/Cursor/Grok/Hermes/Kiro/Pi，有最低版本）。**不支持 Gemini CLI**。

## 7. 竞品差异（`compare/*.zh.mdx`）

vs Linear/Jira：对方是"规划 + 自带/托管 agent"，Multica 是"执行层 + 你自己的 CLI 与机器"，可并存（用 MCP 让 agent 读写 Linear，无同步）。
vs OpenHands/Devin/Factory：对方造 agent 与云沙箱，Multica 不造 agent、不自带模型、不转售算力；Devin CLI / Droid 反而是其被支持的 provider。
vs Conductor/Claude Squad/Orca/Beads：那些是单人 worktree 工作台，Multica 明确**不做 diff 查看器与按任务终端**，审查放在 PR。

## 8. 从零重实现的建议

**MVP 必须有**：workspace+角色；issue（编号、状态、负责人、评论、活动）；agent 配置（指令/模型/Access）；runtime+daemon（注册、心跳、队列、8 态 run、执行日志）；issue→run 闭环 + `in_review`；inbox（分配/@/失败/订阅 + snooze）；CLI 与 agent 同源；PR 关联。**应该有**：skills、squad、autopilot（cron）、workflow 交接、项目与资源、用量统计、私有项目。**可后置**：6 个 IM 渠道、唤醒的 25 种事件、甘特/泳道、EE 目录、Qoder 远端运行时、31 个 provider（先 3–5 个）。

**最值得继承的 5 个理念**
1. 执行留在用户机器（daemon + 自带 CLI 订阅），平台只做记录与协调——这是与所有"云 agent"产品的结构性差异。
2. `issue` 是唯一记录系统，`run` 是独立生命周期对象：多触发面收敛到同一执行路径。
3. 人机交接契约：默认停在 `in_review`、`done` 归人（或全 PR 合并）。
4. 权限双轴 + 私有项目"双向名单"（触发者与 agent owner 都在名单），比单纯 RBAC 更贴合 agent 代理身份。
5. 收件箱"仅关键更新 + 延后"作为注意力预算机制，而不是全量活动流。

**最值得重新思考的 5 个点**
1. 安全模型把沙箱责任完全外推（无 fs 隔离 + bypassPermissions + `custom_env` 明文），对中小团队几乎必然踩坑；新系统应默认容器化运行。
2. 概念拥挤：squad / workflow / wakeup / autopilot / quick-action / channel 六套"触发或编排"语义重叠，学习成本高，可合并为统一的 trigger + policy。
3. 状态机过重：7 内置态 + 自定义态 + workflow 列 + 分类，还要解释"分类不算状态"，可用更小的核心态 + 标签化阶段。
4. run 的 8 态与 3 小时重连宽限、多种重试上限是运维复杂度来源，应先把可观测性（事件溯源）做进去。
5. 兼容性债务（31 CLI、每家 skill 路径/MCP/插话差异）与历史包袱（任务前缀改名不可逆）应在抽象层用"能力声明"而非版本号判断（文档里 worktree 已这么做，值得推广到全部能力）。
