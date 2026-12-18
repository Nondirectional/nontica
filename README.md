# nontica

一个最小可运行的 **pi agent 调度器**：server 维护任务队列与状态机，daemon 在用户机器上以 RPC 模式驱动 [`pi`](https://github.com/earendil-works/pi-coding-agent) 子进程，支持流式事件落库、取消与插话。

> **基于 multica**：本项目的 daemon/provider 机制、任务状态机、claim 事务与线协议均移植自
> [multica](https://github.com/multica-ai/multica)（Copyright Index Labs (Hong Kong) Limited，
> Apache 2.0 + Multica License）。移植文件保留原版权头。详见 [LICENSE](LICENSE)。

## 架构

```
┌─────────────┐  HTTP (human API + daemon API)   ┌──────────────────┐
│  nontica CLI│ ────────────────────────────────▶│   cmd/server     │
│ task/agent  │                                  │ chi + sqlc + pgx │
└─────────────┘                                  │ WS hub (daemon)  │
                                                 └───────┬──────────┘
                                                         │ Postgres
┌────────────────────────────────────────────────────────┴─────────────┐
│ nontica daemon（用户机器）                                             │
│  register → WS(唤醒/心跳) + HTTP 心跳 + HTTP claim 轮询               │
│  → slot-before-claim → cwd 原地启动 pi --mode rpc 子进程              │
│  → messages / complete | fail / cancel-ack（终态先落 outbox 再上报）  │
└──────────────────────────────────────────────────────────────────────┘
```

核心机制（均来自 multica；这些约定已沉淀进 `.nonllis/spec/backend/database-guidelines.md` 与 `.nonllis/spec/backend/quality-guidelines.md`，原始设计文档见 git 历史中已归档任务 `11-26-pi-scheduler-mvp/design.md`）：

- **任务不下推**：WS 只发 content-free 唤醒（`daemon:task_available` / `task_cancelled` / `task_supplement_available`），daemon 反手用 `POST /api/daemon/tasks/claim` 批量领取；WS 断开时 HTTP 轮询（`poll_interval`，默认 5s）兜底。
- **claim 事务**：`FOR UPDATE SKIP LOCKED` + runtime 在线/新鲜度 + agent/runtime 双层容量 + `pg_advisory_xact_lock(runtime_id)` 串行化；`dispatched_at` 作为 claim 代际，`start` 时 CAS 校验（过期 → 409 `task claim is stale`）。
- **取消两阶段**：`cancel` 只写 `cancel_requested_at`，daemon 中断任务并确认清理后 `cancel-ack` 才置 `cancelled`。
- **终态 outbox**：daemon 把 complete/fail/cancel-ack 先写 `~/.nontica/workspaces/.pending-terminal-reports/`，再重试至 2xx；重启后重放。
- **进程组**：`Setpgid` + `SIGTERM` → 2s 宽限 → `SIGKILL` 整组；pi 结束后校验进程组无残留，否则任务判 `cleanup_unconfirmed`。
- **pi RPC** 使用 `pi --mode rpc --session <path> --approve`。所有 Pi Agent 统一继承 Pi 的 MCP 和扩展，斜杠命令刷新也使用同一配置。获授权的对话轮与 Issue Run 通过静态扩展 `nontica-mcp.js` 注册本次运行的 MCP 服务；任务简报与 agent 指令各经一个 `--append-system-prompt <tmpfile>` 注入（0600，任务结束即删）；prompt 走 stdin 的 `prompt` 命令；等 `agent_settled` 才算结束；`steer` 插话、`abort` 取消；stdout 必须持续读（否则 EPIPE 杀死 pi）。`--approve` 让任务目录所在仓库被一律信任：用户级 `~/.pi/agent/skills/`、`~/.agents/skills/` 与仓库级 `.pi/skills`、`.agents/skills` 自动发现，仓库 `.pi/settings.json`、`.pi/prompts`、`SYSTEM.md` / `APPEND_SYSTEM.md` 随之生效。

## 快速开始

前置：Go 1.26+、Docker（Postgres）、本机已安装 `pi` 并配好模型（`pi --list-models`）。

```bash
export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin

make dev-up          # 启动 Postgres（localhost:5433）
make migrate         # 建表
make build-cli       # bin/nontica

# 终端 1：server
DAEMON_TOKEN=dev-token PORT=8080 make run-server

# 终端 2：daemon（首次会在 ~/.nontica/daemon.id 生成机器 ID）
cat > /tmp/nontica.yaml <<'EOF'
server_url: http://localhost:8080
daemon_token: dev-token
max_concurrent: 2
EOF
./bin/nontica daemon start --foreground --config /tmp/nontica.yaml

# 想让 daemon 后台常驻（不占终端、登录即启动）：
mkdir -p ~/.nontica && cp /tmp/nontica.yaml ~/.nontica/config.yaml
./bin/nontica daemon autostart enable --config ~/.nontica/config.yaml   # 写 systemd user unit（无 systemd 则 XDG；macOS 为 LaunchAgent）
./bin/nontica daemon autostart start                                   # 仅 systemd：现在就拉起（之后 kill -9 也会自动重启）
./bin/nontica daemon autostart status --json                           # present / enabled / managed / mechanism / location / command
./bin/nontica daemon autostart disable                                 # 卸载注册；不会停止正在运行的 daemon
# 升级 daemon（已用 autostart 常驻的 linux 机器）：make deploy-daemon —— 编译 → 上传 DAEMON_HOST → 备份 → restart → 等 daemon registered
# 回滚：ROLLBACK=previous make deploy-daemon。升级不要重跑 autostart enable（会重写 unit 的 PATH）

# 终端 3：提交任务（先有 workspace 和 project，任务才有所属的目录）
./bin/nontica workspace create personal
./bin/nontica project create --name shop --root-path ~/proj/shop --default-agent reviewer --instruction-file AGENTS.md
./bin/nontica runtime list
./bin/nontica --version                                           # nontica <x.y.z|dev> (commit <sha>)；nontica-server / nontica-migrate 同格式
./bin/nontica agent delete <id>                                  # 空闲 agent 才能删；工作区 agent（Nino）/ 有活跃任务 → 409 文案原样报错
./bin/nontica agent create reviewer --model gpt-x --project shop          # --project <id|名称|root_path> 绑定到项目（缺省不绑定；需 server 已应用迁移 017）
./bin/nontica agent update reviewer --project other                       # 改绑到另一个项目
./bin/nontica agent update reviewer --project ""                          # 解绑回工作区级
./bin/nontica agent list                                                  # PROJECT 列显示所属项目（未绑定 "-"；需 server 已应用迁移 017）
./bin/nontica task create "在当前目录创建 hello.txt，然后只回复 DONE" --project shop
./bin/nontica task create "按 notes.md 的要求重构 parser" --project ~/proj/shop --context notes.md --context docs/style.md   # 附加上下文文件，agent 启动前落到 <root_path>/.nontica/context/<task-id>/
./bin/nontica task list
./bin/nontica task list --project shop                           # 只看某个 project 下的任务
./bin/nontica task list --all                                   # 也列出对话轮次（默认隐藏）
./bin/nontica task logs <task-id> --follow
./bin/nontica task steer <task-id> "改为创建 world.txt"
./bin/nontica task cancel <task-id>
./bin/nontica task archive <task-id>                             # 删除 = 归档（仅终态 completed/failed/cancelled，否则 409）
./bin/nontica task restore <task-id>                             # 恢复归档任务
./bin/nontica task list --archived                              # 只看已归档任务（archived_at 倒序）；默认列出全部
./bin/nontica task list --issue <issue-id>                     # 只看某个 issue 下的 run
# task = run（一次 agent 执行）。日常用 issue comment add / conversation send 即可；task create / steer / cancel 是高级入口

# issue：一个话题。人写需求、agent 汇报、系统记状态，全都在同一条评论时间线上；在 issue 下发言 = 让 agent 接着推进一次（一个 run / task）
./bin/nontica issue create "给支付模块补单测" --description "覆盖率到 80%，别改业务代码" --project shop   # --description 就是首条评论，agent 会读到它
./bin/nontica issue create "修登录偶发 500" --description-file notes.md --agent reviewer --context logs.txt --project ~/proj/shop
./bin/nontica issue comment add <issue-id> "先列出缺口，再逐个补"              # 发言即起一个 run：继承 issue 的 agent / context 文件，固定跑在 issue 的 project 目录
./bin/nontica issue comment add <issue-id> "顺便看看退费路径" --agent reviewer   # 指定别的 agent 发言 = 另一条并行的 run；同一 agent 的 run 在 issue 内串行
./bin/nontica issue comment add <issue-id> "/note 先不动，等上游合并"            # 以 /note 开头只记录、不起 run（--no-notify 同义）
./bin/nontica issue comment list <issue-id> --tail 20                     # 只看评论时间线
./bin/nontica issue list [--status open|in_progress|in_review|done]
./bin/nontica issue show <issue-id>                                      # 评论时间线 + 每条发言带出的 run
./bin/nontica issue close <issue-id>                                     # in_review → done
./bin/nontica issue reopen <issue-id>                                    # in_progress|in_review|done → open（无活跃 run 时）
./bin/nontica issue update <issue-id> --auto-run | --no-auto-run         # 选择加入 / 退出闲时自动推进；也支持 --title / --description
./bin/nontica issue list                                 # AUTO 列标记 auto_run=true 的 issue
# issue 的状态跟着 run 走：有 run 在跑 = in_progress；run 完成且没有别的活跃 run = in_review（在 in_review 上发言会重新起跑）；
# run 失败 / 被取消且没有别的活跃 run = open（回到队列）。每个 run 结束都会在时间线上留一条 run 结果 / 错误 / 已取消评论。
# 同一 agent 在同一 issue 内的 run 串行：run 还在排队时发言会合并进它的 prompt（coalesced）；run 正在跑时发言会作为 supplement 注入（steered）；
# run 已派发但 pi 尚未起来时发言、或发言给了别的 agent，则新起一个 run。自动推进（auto run）从不吸收评论，只会新起 run。

# conversation：在一个 project 里和 agent 多轮聊天；每条消息 = 一个 task 轮次，按会话固定的引擎续聊
./bin/nontica conversation create --project shop --title "梳理登录流程"   # agent 创建时固定（缺省：project 默认 agent → Nino）
./bin/nontica conversation create "工作区聊天"                              # 不带 --project = 工作区对话：不属于任何项目，在 ~/.nontica/workspaces/<workspace_id>/ 下进行
./bin/nontica conversation send <conversation-id> "先读 auth/ 目录，总结登录流程"
./bin/nontica conversation send <conversation-id> "把第二步拆成一个 issue 并运行它"   # agent 有 nontica_create_issue / nontica_run_issue / nontica_api（action：create_project / list_projects / update_project / delete_project / create_agent / list_agents / update_agent / delete_agent / list_issues / update_issue / get_task）工具（需服务端授予本次运行 MCP 权限）；nontica_run_issue = 以当前 run 的 agent 在目标 issue 上留一条评论并起 run（与目标 issue 上同 agent 的其它 run 串行，不同 agent 并行），创建的
./bin/nontica conversation show <conversation-id>                # 按轮次回放全部消息
./bin/nontica conversation list [--project shop]
./bin/nontica conversation archive <conversation-id>             # 删除 = 归档；有活跃轮次 → 409
./bin/nontica conversation restore <conversation-id>            # 恢复归档对话
./bin/nontica conversation list --archived                      # 只看已归档对话；默认只列活跃对话

# 多个 workspace 时用 --workspace <id|name>（或 NONTICA_WORKSPACE）指定；只有一个时自动选用
./bin/nontica workspace list
./bin/nontica project list [--workspace personal]
./bin/nontica project update shop --default-agent "" --instruction-file docs/CONVENTIONS.md   # --default-agent "" 清除
./bin/nontica project delete shop                                # 级联删除其 task / issue / 消息；有活跃任务 → 409
./bin/nontica workspace delete personal                         # 级联删除 project / agent / task / issue / 消息；有活跃任务 → 409
```

## 概念：workspace 与 project

- **workspace**：一个人的隔离空间——agent 池、project、task / issue 都归它所有。server 启动**不会**预建 workspace；首次使用先 `workspace create`（桌面端首次打开会引导创建）。MVP 可多开、可切换，但**不是安全边界**：`HUMAN_TOKEN` 仍是 server 级静态 token，没有成员 / 邀请 / 按 workspace 的鉴权。
- **project**：workspace 下的一个代码目录（`root_path`），承载项目级默认配置：`default_agent_id`、`instruction`（agent 指令之后、任务简报之前注入 pi 的 system prompt）、`context_files`（写到 `<root_path>/.nontica/context/` 根目录，每次覆盖同名；任务级上下文文件写在同一根目录下的 `<task-id>/` 子目录，两级不再互相覆盖）。同一 workspace 内 `root_path` 唯一。
- **task / issue 必须属于一个 project**，`cwd` 不再由用户填写，恒等于 `project.root_path`（server 端派生；请求体里出现 `cwd` 键一律 400）。agent 的选取顺序：显式 `agent_id` → `project.default_agent_id` → 该 workspace 的 Nino（没有则懒创建）。`root_path` 的**存在性不在创建时校验**（server 与 CLI 都只检查绝对路径），目录不存在时由 daemon 在任务启动前以 `project root_path does not exist on this runtime` 失败。
- **agent 可绑定项目（`project_id`，可空）**：绑定的 agent 在新建对话时只给 `agent_id` 就会自动带出项目（显式给不一致的 `project_id` → 400 `agent belongs to another project`）；工作区 agent（Nino）永不绑定；删除项目时绑定在该项目上的 agent 解绑保留（`ON DELETE SET NULL`）。
- 删除为级联：删 workspace 删掉它的 project / agent（含 Nino）/ task / issue / 消息；删 project 删掉它的 task / issue / 消息。任一处还有 queued / dispatched / running 的任务时 409，先取消。
- daemon runtime（`agent_runtime`）全局共享，不按 workspace 划分；`/api/daemon/*` 路由不变。

`issue` 的状态流：`open` →（任一 run 被领取）→ `in_progress` →（所有 run 结束且最后一次成功）→ `in_review` →（人工）→ `done`；当没有活跃 run 且最新一轮失败或取消时，`in_progress` 会回到 `open`。`in_progress → open` 现在也是一个人工转移（无活跃 run 时，否则 409 `issue has active runs`），用来把失败的 issue 还回队列。删 issue 只解除 run 的关联（`issue_id` 置空），run 本身保留。

**闲时自动推进（idle auto-run）**：workspace 级配置 `auto_run_config`（`PATCH /api/workspaces/{id}`，字段 `enabled` / `timezone` / `max_in_flight`（1–10，缺省 2）/ `busy` 忙时区间；键出现 = 整体替换，非法 → 400，空 `{}` = 关闭）。server 每 30s tick 一次：闲时（配置时区下不在任何 busy 区间）按 `created_at` 升序为 `auto_run=true` 且 `open` 的 issue 入队 `source='auto'` 的 run，在途自动 run 数（含重试）少于 `max_in_flight` 才补；入队即把 issue 推进到 `in_progress`。自动 run 的简报带「无人值守」段（不等人、自己拿主意）；Codex 自动任务取消或失败且没有后续重试时，会关闭该 Issue 的自动推进。检查时间线与原机状态后，可用 `issue update <issue-id> --auto-run` 重新启用。CLI：`issue update --auto-run|--no-auto-run`；桌面端 workspace 切换器里有「闲时推进设置」。时区用 IANA 名称（如 `Asia/Shanghai`），数据库内嵌在二进制里，不依赖宿主/容器的 tzdata。

- **conversation（对话）**：project 内（或 project 之外的**工作区层**——工作区还没有任何项目时，直接和 Nino 聊、让它帮忙建第一个项目）的一串被记住的 task 轮次。每条消息 = 一个普通 task（`conversation_id` 指向对话），Pi 轮次共用会话文件（`~/.nontica/pi-sessions/conversation-<id>.jsonl`），Codex 轮次在原机恢复同一代的线程。agent 在创建时固定；`cwd` 恒为 project 的 `root_path`（工作区对话：`~/.nontica/workspaces/<workspace_id>/`，由 daemon 在首轮运行前创建，server 用 `NONTICA_WORKSPACES_ROOT` 可改，无 HOME 且未配置该变量时发送消息会 503）。同一时刻只允许一个活跃轮次（上一条还在 queued / running 时再发 → 409 `conversation is busy`），不做隐式排队。`GET .../tasks` 默认隐藏对话轮次，可传 `include_conversations=1` 或用 CLI `task list --all` 查看。WS 快照用单独的 `active_turns` 恢复活跃轮次，常规 `tasks` 仍只含非对话任务。对话 task 的 agent 会额外获得工具：`nontica_create_issue`（在本 project 建 issue，描述末尾自动附「来源：对话 <id>」；仅 project 内对话，工作区对话没有 project 可挂）、`nontica_run_issue`（以当前 run 的 agent 在目标 issue 上留一条评论——等同于该 issue 的默认 agent 之外有人在 issue 下发言：与目标 issue 上同 agent 的其它 run 串行，不同 agent 并行；同一 agent 正在跑时评论作为 supplement 注入当前 run，不会另起；返回 run id，可用 `nontica_api` 的 `get_task` 查询该 run 的进度与结果）和 `nontica_api`（本工作区的项目 / agent / issue / run 管理，用 `action` 选一个操作：`create_project`（在本工作区新建项目：`name` + 绝对路径 `root_path`，可选 `instruction`；默认 agent 为当前对话的 agent；目录可以尚不存在；**不会**把当前对话切到新项目，要在新项目下干活请新开对话）、`list_projects`（只读，列出本工作区所有项目 `id — name — root_path`，当前项目标 `(current)`）、`update_project`（按 `project_id` 改 `name` / `root_path` / `instruction`，只传出现的字段，`instruction: ""` 清除指令；不含 default agent / 上下文文件）、`delete_project`（按 `project_id` 删除项目，**级联删除**它下面的全部 task / issue / 对话 / 消息且不可恢复；仍有 queued / running 任务时 409 `project has active tasks`；工作区对话也能用）、`create_agent`（在本工作区新建 agent：`name`，可选 `model` / `thinking_level` / `instruction` / `max_concurrent_tasks` / `followup_suggestions`；可选 `provider` 指定 pi 或 codex，默认 pi。新 agent 不绑定 runtime，可调度到同引擎的在线 runtime；runtime 绑定、skills 与旧版 MCP / 扩展配置**不可**通过该工具设置）、`list_agents`（只读，列出本工作区所有 agent `id — name — model=… thinking=… max=…`，工作区内置 agent 标 `(workspace agent)`，当前 agent 标 `(current)`，未设置的字段显示 `(default)`）、`update_agent`（按 `agent_id` 改 `name` / `model` / `thinking_level` / `instruction` / `max_concurrent_tasks` / `followup_suggestions`，只传出现的字段，`model` / `thinking_level` / `instruction` 传 `""` 清除；`thinking_level` 只接受 off / minimal / low / medium / high / xhigh）、`delete_agent`（按 `agent_id` 删除 agent，**不可恢复**，仍有活跃任务或未归档对话时服务端 409）、`list_issues`（只读，列出 issue，默认只列当前项目的——工作区对话没有项目时列整个工作区——可按 `status` 过滤，支持 `limit` / `offset`；每行 `id — [status] title — auto_run=on|off`）、`update_issue`（按 `issue_id` 改 `title` / `description` / `status` / `default_agent_id` / `auto_run`，只传出现的字段；`cwd` 由 project 派生，不可改；服务端不允许的状态流转返回 409）、`get_task`（只读，按 `task_id`（即 `nontica_run_issue` 返回的 run id）查询一次 run 的状态与结果：运行中只回报状态，终态带最终输出，超长输出截断到 4000 字符并指向 issue 上的 run_result 评论）），通过本次运行的 MCP 通道访问工作区。删除 = 归档（`archived=true`，列表隐藏、不能再发消息）；有活跃轮次时 409。

## API

人类 API（`HUMAN_TOKEN` 非空时需要 `Authorization: Bearer`；默认为空 = 不鉴权，此时 server 只允许监听回环地址）：

| 方法/路径 | 说明 |
|---|---|
所有 workspace 相关路由都在 `/api/workspaces/{workspace_id}/…` 下（下表记作 `…/`）；`{workspace_id}` 不是 UUID → 400 `invalid workspace id`，不存在 → 404 `workspace not found`，子资源不属于该 workspace → 404（不泄露存在性）。顶层 `/api/tasks` / `/api/issues` / `/api/agents` / `/api/runtimes` / `/api/ws` 已移除（404）。

| 方法/路径 | 说明 |
|---|---|
| `GET /api/workspaces` / `POST /api/workspaces {name}` | 列表 / 创建（`name` 非空、trim、唯一 → 重复 409 `workspace name already exists`）；server 启动不预建 workspace |
| `GET/PATCH/DELETE /api/workspaces/{id}` | 详情 / 改名 / 删除。`PATCH` 支持 `auto_run_config`（闲时自动推进配置；键出现即整体替换，非法 → 400，空 `{}` = 关闭）。删除级联到 project / agent（含 Nino）/ task / issue / 消息，并全局广播 `ui:workspace_deleted`；有 queued / dispatched / running 任务 → 409 `workspace has active tasks` |
| `GET/POST .../projects` `{name, root_path, default_agent_id?, instruction?, context_files?}` | 列表 / 创建。`root_path` 须为绝对路径（`filepath.Clean`、去尾斜杠）但**不检查目录存在**；同 workspace 重复 → 409 `project root_path already exists`；`default_agent_id` 须属于本 workspace → 否则 400。`context_files` 形状与限制同 task |
| `GET/PATCH/DELETE .../projects/{id}` | 详情 / 部分更新 / 删除。PATCH：不出现 = 不改；`default_agent_id: ""` 清除；`context_files` 键出现即整体替换（`[]` 清空）。删除级联到 task / issue / 消息，全局广播 `ui:project_deleted`；有活跃任务 → 409 `project has active tasks`。创建 / 更新成功全局广播 `ui:project` |
| `GET/POST .../agents` `{name, provider?, model?, thinking_level?, runtime_id?, max_concurrent_tasks?, instruction?, project_id?}` | 列表（Nino 置顶）/ 建 agent（归属当前 workspace）。`provider` 选 `pi`（默认）或 `codex`，普通 Agent 创建后不可更改，绑定的 runtime 必须同引擎。Codex 模型在任务入队时固定，使用裸 ID。Pi 沿用 `provider/id`。`model`/`thinking_level` 留空用对应引擎的默认值；`instruction` 为 agent 指令（system prompt 追加段，随每个任务传给对应引擎）；`project_id?` 可选绑定到本项目内的某个项目（须属于本 workspace，否则 400 `project not found`；非 UUID → 400 `project_id must be a UUID`；省略 / `null` / `""` = 不绑定） |
| `PATCH/DELETE .../agents/{id}` | `PATCH {name?, provider?, model?, thinking_level?, runtime_id?, max_concurrent_tasks?, instruction?, project_id?}`：字段全部可选，不出现 = 不改；`instruction: ""` 清空指令；`runtime_id: ""` 解绑 runtime；`project_id` 三态——键不出现（或 `null`）不改、`""` 解绑、非空改绑（须属于本 workspace，否则 400 `project not found`，非 UUID → 400 `project_id must be a UUID`；对工作区 agent Nino 发非空 `project_id` → 400 `the workspace agent cannot be bound to a project`，发 `""` 幂等放行）；成功返回更新后的 agent 并广播 `ui:agent`。`DELETE` → 204 并广播 `ui:agent_deleted`：只能删「空闲」agent——工作区 agent（`system_key='nino'`，默认名 Nino）不可删 → 409 `workspace agent cannot be deleted`（无 `agent_id` 的任务会自动用到它）；有 queued / dispatched / running 任务时 409（这些任务之后永远不会被领取，先 cancel）。删除同时把它从所有 project 的 `default_agent_id` 上摘掉；历史任务保留 `agent_id` |
| `POST .../agents/nino` | 幂等 bootstrap 本 workspace 的 Nino（首次 201 + 广播 `ui:agent`，已存在 200）；每个 workspace 各有一个 |
| `GET .../runtimes` | runtime 列表（runtime 全局共享，挂在 workspace 下只是路径一致） |
| `POST .../tasks` `{project_id, prompt, agent_id?, model?, thinking_level?, priority?, context_files?}` | 入队。`project_id` 必填；server 派生 `cwd = project.root_path`、`workspace_id`；`agent_id` 缺省取 `project.default_agent_id`，再退回本 workspace 的 Nino（懒创建）；请求体出现 `cwd` 键 → 400 `cwd is derived from project; send project_id instead`。`context_files: [{path, content_base64, kind?}]` 为任务级上下文文件（`path` 相对；≤ 20 个，文件单个 ≤ 1 MiB、合计 ≤ 8 MiB，图片单个 ≤ 5 MiB、每任务 ≤ 8 张、合计 ≤ 32 MiB；图片不占 8 MiB 文件预算）。`kind: "image"` 表示该条目同时作为多模态图片送给模型（服务端与 daemon 各按魔数校验一次，只接受 png / jpeg / webp / gif）；缺省或 `"file"` 为普通文件。daemon 在 agent 启动前写到 `<cwd>/.nontica/context/<task-id>/`（project 级的写到 `<cwd>/.nontica/context/` 根目录），响应只回 `[{path, size, kind}]` |
| `GET .../tasks?status=&agent_id=&issue_id=&project_id=&archived=&include_conversations=1` / `GET .../tasks/{id}` | 查询（只含本 workspace）；task 响应含 `workspace_id` / `project_id` 与 `issue_id` / `conversation_id`（不存在时省略）。对话轮次默认隐藏。`archived` 三态：缺省列全部；`archived=0` 仅活跃；`archived=1` 仅已归档（`archived_at` 倒序）；其他值 → 400 |
| `POST .../conversations` `{project_id?, agent_id?, title?}` / `GET .../conversations?project_id=&archived=` | 建对话（`project_id` 省略 / `null` = 工作区对话，响应 `project_id: null`；只给 `agent_id` 且该 agent 绑定了项目 → 项目自动带出，响应 `project_id` 反映真实结果；显式 `project_id` 与 agent 绑定的项目不一致 → 400 `agent belongs to another project`；`agent_id` 缺省取 project 默认 agent（工作区对话跳过这一级），再退回 Nino，创建后固定）/ 列表（`updated_at` 倒序；带 `project_id` 过滤时不含工作区对话；`archived` 缺省或 `=0` 仅列活跃，`=1` 仅列已归档（`archived_at` 倒序））。创建、改名、发消息、归档、恢复都会广播 `ui:conversation {conversation}` |
| `GET/PATCH/DELETE .../conversations/{id}` | 详情 / 改标题（非空、≤ 200 字）/ 归档（→ 204；已归档幂等；有活跃轮次 → 409 `conversation has active tasks`） |
| `POST .../conversations/{id}/restore` | 恢复归档对话（→ 200 + 对话 JSON 并广播 `ui:conversation`；未归档或不存在 → 404） |
| `POST .../conversations/{id}/messages` `{prompt, model?, thinking_level?, context_files?, codex_skill?}` | 发一条消息 = 入队下一轮 task（响应即 task；`cwd` / `project_id` / `agent_id` 由对话决定，不在请求体里；工作区对话的 task `project_id` 为 null、`cwd` 为工作区目录）。`context_files` 形状与限额同 `POST .../tasks`（图片 `kind: "image"` 直接作为多模态图片送给模型，文件落到 `<cwd>/.nontica/context/<task-id>/` 供 agent 读取）；不传时请求体与不支持附件前完全一致。已归档 → 409 `conversation is archived`；上一轮未结束 → 409 `conversation is busy`。标题为空时用第一条消息自动命名（首行前 40 字） |
| `GET .../conversations/{id}/messages?after=<task_id>:<seq>` | 按轮次顺序回放全部消息（`{conversation_id, tasks:[{task_id, status, messages}], truncated, next_after}`）；单次上限 5000 行，超出时 `truncated=true`，带 `next_after` 续取 |
| `GET .../commands?agent_id=&project_id=` | 按工作区、Agent、项目、实际目录、引擎和执行机读取命令或技能。可传 `provider`、`runtime_id` 和 `conversation_id` 或 `issue_id`，历史会话按原归属解析。返回 `{provider, commands, runtime_id, cwd, fetched_at, pi_version}`。未探测返回 `null`，探测完成但无可选项返回空列表。 |
| `POST .../commands/refresh` | 请求体字段同上，返回 `202 {request_id, dispatched}`。结果由 `ui:commands` 推送。绑定或已有原机时只联系该机，未绑定时 Codex 逐机定向，Pi 保留广播。服务端决定目录，过期报告不能覆盖最近请求。 |
| `POST .../issues` `{title, project_id, description?, default_agent_id?, context_files?, auto_run?}` | 建 issue（`open`）；`project_id` 必填、`cwd` 派生；`description` 就是首条评论（agent 会读到；闲时自动推进的 prompt 也是它）；`auto_run: true` 把 issue 选择加入闲时自动推进 |
| `POST .../issues/{id}/comments` `{body, agent_id?, notify?, model?, thinking_level?, parent_id?, codex_skill?}` | 在 issue 下发言：`dispatch=queued`（新起 run，缺省字段继承 issue 的 `default_agent_id` / `context_files`，固定跑在 issue 的 project 目录）/ `coalesced`（同一 agent 的 run 还在排队，正文追加进它的 prompt）/ `steered`（同一 agent 的 run 正在跑，作为 supplement 注入）/ `none`（`/note` 前缀或 `notify:false`）；响应为评论，`run` 字段带出关联的 task |
| `POST .../issues/{id}/runs` | **已下线（404）**：改用 `/comments`；`issue run` 命令是 `issue comment add` 的别名 |
| `GET .../issues?status=` / `GET .../issues/{id}` / `GET .../issues/{id}/comments?limit=` | 列表 / 详情（详情含 `comments` 与 `runs`，均按创建顺序；run 带 `trigger_comment_id` / `coalesced_comment_ids`）/ 分页评论 |
| `PATCH .../issues/{id}` `{title?, description?, default_agent_id?, status?, auto_run?}` | 改 issue；`status` 只允许人工转移 `in_review→done|open`、`done→open`、`in_progress→open`（无活跃 run 时，否则 409 `issue has active runs`），其余 409；`auto_run` 选择加入 / 退出闲时自动推进；成功广播 `ui:issue` |
| `DELETE .../issues/{id}` | 删除 → 204 并广播 `ui:issue_deleted`；有 queued/dispatched/running 的 run 时 409；已结束的 run 保留，`issue_id` 置空 |
| `GET .../tasks/{id}/messages?after_seq=` | 事件流（text / thinking / tool_use / tool_result / status / error） |
| `DELETE .../tasks/{id}` | 归档（→ 204 并广播 `ui:task`；仅终态 completed / failed / cancelled，否则 409 `task is not terminal; cancel it first`；已归档幂等 204） |
| `POST .../tasks/{id}/restore` | 恢复归档任务（→ 200 + 任务 JSON 并广播 `ui:task`；未归档或不存在 → 404） |
| `POST .../tasks/{id}/cancel` | 取消 |
| `POST .../tasks/{id}/steer` `{message}` | 插话（任务须 running） |
| `GET .../ws` | 人类侧实时推送（WebSocket，按 workspace）：连接后先收 `ui:snapshot {workspace_id, tasks, active_turns, runtimes, agents, issues, projects}`，之后收 `ui:task` / `ui:messages` / `ui:runtime` / `ui:agent` / `ui:issue` / `ui:conversation` / `ui:context_usage` / `ui:commands` 增量（只推本 workspace 的事件；对话列表不在 snapshot 里，桌面端用 REST 拉取后靠 `ui:conversation` 增量维护）；`ui:workspace` / `ui:workspace_deleted` / `ui:project` / `ui:project_deleted` 为全局广播（切换器需要看到别的 workspace 的增删）。上行仅 `ui:subscribe {task_id, after_seq}`（task 不属于本 workspace → 回放为空）与 `ui:pong` |

`…/ws` 的鉴权同上，但浏览器 `WebSocket` 不能带 header，所以也接受 `?token=`（与 header 等价）。握手前校验 Origin：只放行回环地址、`file://`（打包后的桌面应用）与无 Origin 的非浏览器客户端。桌面应用的全部实时数据都来自这条通道，**不做 HTTP 轮询**。

daemon API（`Authorization: Bearer <DAEMON_TOKEN>`）与 WS 协议见 `internal/protocol/messages.go`。daemon 的每个请求都带 `X-Client-Version`（nontica 自身版本，`x.y.z` 或 `dev`）；server 配置了 `NONTICA_MIN_DAEMON_VERSION` 时低于它的版本在**所有** `/api/daemon/*` 路由上得到 **426 Upgrade Required**（`{"error":"daemon version <v> is too old; minimum is <min>"}` + `Retry-After: 60` + `X-Nontica-Min-Daemon-Version`），`dev` 与不上报版本的旧 daemon 永远放行。注册体多一个 `daemon_version` 字段落库（`GET .../runtimes` 的 `daemon_version`，CLI `runtime list` 的 `DAEMON` 列）；心跳 ack 多一个 `latest_daemon_version`（来自 `NONTICA_LATEST_DAEMON_VERSION`，为空则不出现）。斜杠命令目录（12-13-composer-slash-commands）走一对「WS 下行 + HTTP 上报」：server 用 `daemon:request_commands {request_id, runtime_id?, agent_id, project_id?, cwd, agent:{skills, extensions_inherit_pi, mcp_enabled, mcp_servers?, mcp_inherit_pi}}` 让 daemon 探测（`runtime_id` 为空 = 任一在线 runtime 都可应答；agent 配置随帧下发，三个开关固定开启，不下发自定义服务器，daemon 不回查），daemon 用 `POST /api/daemon/runtime-commands` 报送 `{daemon_id, request_id, runtime_id, agent_id, project_id?, cwd, commands, pi_version?}`（`daemon_id` 用来校验 runtime 归属，不对 → 404 `runtime not found`）；成功 204。这条上报是**装饰性**的：失败只打 debug 日志，不重试、不进终态 outbox，老 server 的 404 等于「本版本没有该功能」。

| 方法/路径 | 说明 |
|---|---|
| `GET /api/health` | **无鉴权**、带 CORS。db 可达 → 200 `{"status":"ok","service":"nontica","version":"<v>","min_client_version":"…","latest_client_version":"…"}`（后两个来自 `NONTICA_MIN_CLIENT_VERSION` / `NONTICA_LATEST_CLIENT_VERSION`，未配置时**键不出现**；`service` 是身份键，desktop 本机托管模式靠它判定「端口上的是 nontica」而不是靠排除法）；db 不可达 → 503 `{"error":"database unavailable"}`。部署脚本与 desktop 远程模式都探这个端点

## 配置

server（环境变量）：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `DATABASE_URL` | – | Postgres DSN，`make` 中默认指向本地 compose |
| `BIND_ADDR` | `127.0.0.1` | HTTP 监听地址。**非回环地址（含 `0.0.0.0`、`::`、`localhost`）时必须设置 `HUMAN_TOKEN`，否则拒绝启动**；要监听回环请填 `127.0.0.1` / `::1`，不要填 `localhost` |
| `PORT` | `8080` | HTTP 端口 |
| `DAEMON_TOKEN` | – | daemon Bearer token（必填，否则 daemon API 一律 401） |
| `HUMAN_TOKEN` | – | 人类 API 的 Bearer token（空 = 不鉴权，仅回环监听时允许） |
| `RUNTIME_STALE_SECONDS` | `150` | 心跳超过该值判定 runtime 离线；运行中任务的僵尸回收也以此为「runtime 已失效」的阈值（与 `RUNNING_STALE_SECONDS` 取较大者） |
| `RUNTIME_RECONNECT_GRACE_SECONDS` | `900` | runtime 离线超过该值才回收其在跑任务（`failed(runtime_offline)` + 重试）；网络抖动（ZeroTier / 广域网）场景保持默认即可 |
| `RUNNING_STALE_SECONDS` | `150` | 运行中任务超过该值没有心跳视为僵尸并回收（daemon 真正挂掉时的回收时延） |
| `NONTICA_MIN_DAEMON_VERSION` | – | **版本闸门**：低于此版本的 daemon 调 `/api/daemon/*` 一律 426；留空 = 不检查。非空必须是严格 `x.y.z`（否则拒绝启动）。`dev` 构建与不上报版本的旧 daemon 永远放行 |
| `NONTICA_LATEST_DAEMON_VERSION` | – | 随心跳 ack 下发 `latest_daemon_version`；更旧的 daemon 打一条「有新版本」日志。留空 = 不下发 |
| `NONTICA_MIN_CLIENT_VERSION` | – | 随 `GET /api/health` 下发 `min_client_version`；desktop 远程模式低于它时显示「桌面端过旧」横幅（只提示不拒绝）。留空 = 不下发 |
| `NONTICA_LATEST_CLIENT_VERSION` | – | 同一通道的 `latest_client_version`，预留给桌面端自动更新 |

daemon（`~/.nontica/config.yaml`，CLI 可用 `NONTICA_SERVER_URL` / `NONTICA_DAEMON_TOKEN` 覆盖）：

| 键 | 默认值 | 说明 |
|---|---|---|
| `server_url` | – | server 地址（必填） |
| `daemon_token` | – | 与 server `DAEMON_TOKEN` 一致（必填） |
| `human_token` | – | 仅兼容旧配置，daemon 已停用该凭据。升级后请从 daemon 配置删除此项 |
| `providers` | `[pi]` | 显式选择 `[pi]`、`[codex]` 或 `[pi, codex]`，不根据本机 CLI 自动启用 |
| `codex_executable` | `codex` | 启动 Codex App Server 的 CLI 路径 |
| `max_concurrent` | `4` | 本 daemon 的所有引擎共享的并发槽位 |
| `workspaces_root` | `~/.nontica/workspaces` | daemon 本地状态根目录（终态 outbox、日志）；不再承载 worktree |
| `poll_interval` | `5s` | HTTP claim 兜底轮询间隔 |
| `heartbeat_interval` | `15s` | 心跳间隔 |
| `cancel_poll_interval` | `5s` | 取消状态轮询间隔（WS 唤醒会立即补查） |
| `models_refresh_interval` | `5m` | 重新探测 pi 模型列表的间隔 |
| `agent_timeout` | `0` | 单任务上限，0 = 不限 |
| `pi_executable` | `pi` | pi 可执行文件路径 |

**Codex 任务和持久会话**　先执行迁移至 026、升级 server、设置不同且非空的 `HUMAN_TOKEN` 和 `DAEMON_TOKEN`，再在 daemon 配置中设置 `providers: [codex]` 或 `providers: [pi, codex]`。用运行 daemon 的系统账户配置好 Codex，使用需要 OpenAI 认证的服务时先完成 `codex login`。daemon 会检查账号并分页获取模型，目录经心跳确认后才领取任务。退出登录会在下次探测时清空可用目录，日志提示 `codex login required`。

**人工任务使用 YOLO。** 每个任务在自己的工作目录启动独立的 `codex app-server --listen stdio://` 进程。从桌面、API 和 CLI 人工发起的 Codex 任务使用 `never` 和 `danger-full-access`，可直接以执行机账户的权限读写文件、运行命令和访问网络。只把它开放给可信用户和项目。主机及组织策略仍然有效，实际权限不符时任务会报错。

独立人工任务使用临时线程，对话和 Issue 使用持久线程。模型填目录里的裸 ID 或留空，图片要求实际选中的模型声明支持图片。续接沿用该会话的引擎、代际和原执行机。每一轮按本次任务的来源选择权限，手工接续自动任务时也一样。

**启用闲时 Codex**

1. 先停用闲时调度，排空使用旧凭据的进程，按下方说明清理并轮换凭据。备份数据库、执行机上的会话存储及待上报终态。先用 `make migrate` 升至 `026_codex_auto`，再依次升级 server、daemon、桌面和 CLI。旧 Pi 配置保持有效。
2. 运行 `./bin/nontica runtime list` 确认引擎、设备和模型。Codex 自动任务需要 daemon 在注册和每次领取时都声明 `codex-app-server-v1`、`codex-sessions-v1` 和 `codex-auto-v1`。重新注册后等待下一次模型上报。旧进程即便复用同一个 daemon ID 也不能接手自动任务。
3. 在桌面「闲时推进设置」中设置时区、忙时和在途上限，给目标 Issue 选好默认 Agent，用 `./bin/nontica issue update <issue-id> --auto-run` 加入。检查已有的自动推进标记，最后再启用工作区调度。例如以下工作区 PATCH 配置允许上海时间工作日 09:00 至 18:00 以外的时间自动入队，最多同时两项。

```json
{"auto_run_config":{"enabled":true,"timezone":"Asia/Shanghai","max_in_flight":2,"busy":[{"days":[1,2,3,4,5],"start":"09:00","end":"18:00"}]}}
```

自动轮次采用 `never` 和 `workspace-write`，命令不开放网络、额外写目录、系统临时目录或 `TMPDIR` 写权限。启动时关闭网页搜索、应用、插件和钩子。若仍发现已启用的外部 MCP、通知命令或其他不兼容配置，任务会在提交输入前失败。请为自动任务使用精简的 Codex 配置，检查项目和执行账号各自的配置。需要人工批准的操作会被拒绝。沙箱限制本轮的命令，模型服务通信和内置 MCP 由受信任的执行进程处理。应为无人值守任务准备独立的受信任系统账号和项目目录，避免在目录中存放密钥。自动轮次写入的文件和对话历史会保留，恢复人工 YOLO 前请检查变更和上下文。

调度、受限委派与自动重试共用同一个工作区预算。窗口结束、关闭调度或撤销 Issue 的自动推进都不会取消已入队的任务。要停止这些任务，请逐一取消。失败后若窗口关闭、预算已满或输入可能已提交，不会再自动补发。自动任务拒绝直接插话，人工评论单独排队。遇到无可用目标时检查服务端 `auto-run enqueue` 日志、引擎能力、模型和绑定。原机离线时保留队列，恢复相同的 daemon 身份和 Codex 存储后继续，其他设备不会接管。历史丢失时按下文「查询和恢复」手动重开。

**回退**　先关闭工作区调度或撤销对应 Issue 的自动推进，保存原有忙时配置。等待在途任务结束或取消并确认终态，检查 daemon 的 `.pending-terminal-reports` 已送达。保留数据库、原机历史和支持引擎路由的 server，将 daemon 改为 `providers: [pi]` 后重启。确认 Pi 心跳正常，再用测试 Issue 验证领取、运行及结果回写。若仍有离线队列，先恢复原机或显式取消。026 的降级迁移会拒绝遗留的活动 Codex 自动任务。不要为回退删除会话、任务或事件。

**桌面配置**　在「设置 → 连接」的本机托管模式填写独立的 human token，选择 Pi、Codex 或两者。按需填写 Codex 可执行文件路径，保存后点「重新连接」。远程模式只控制目标服务器，执行引擎在目标机上配置。切换到新远程地址时须重新填写该站点的令牌，切回本机时留空会恢复本机令牌。点击顶栏「运行时」查看设备、引擎、版本、阻塞原因与模型目录。新建 Agent 时先选引擎，再选执行机、模型和推理强度。普通 Agent 的引擎创建后固定。Nino 切换引擎后先保存，再编辑恢复的配置。

**CLI 操作**　设置 `NONTICA_HUMAN_TOKEN` 为目标服务的人工令牌。显式 `--token` 优先，旧环境变量 `NONTICA_DAEMON_TOKEN` 仅作兼容回退。请勿将人工令牌写入 daemon 配置。以下命令使用当前工作区。

```sh
./bin/nontica runtime list
./bin/nontica agent create coder --provider codex
./bin/nontica agent update coder --runtime <runtime-id> --model <model-id> --thinking <level>
./bin/nontica agent nino --provider codex
# 只切换引擎会恢复该引擎上次的配置。若要同时解除绑定并使用默认模型和档位，可改用
# ./bin/nontica agent nino --provider codex --runtime "" --model "" --thinking ""
./bin/nontica agent nino
./bin/nontica conversation create --agent coder --project shop --title "分析截图"
./bin/nontica conversation send <conversation-id> "对照说明分析" --context notes.md --image screen.png
./bin/nontica task list --all
./bin/nontica task steer <task-id> "先列出复现步骤"
./bin/nontica task cancel <task-id>
./bin/nontica conversation session show <conversation-id>
./bin/nontica issue session show <issue-id> --agent coder
# 确认需要从空上下文开始时，使用 show 返回的代际
./bin/nontica conversation session restart <conversation-id> --generation <generation>
./bin/nontica issue session restart <issue-id> --agent coder --generation <generation>
```

以 `runtime list` 返回的同引擎模型和档位为准。`thinking_levels` 为 `[]` 时只能使用默认档位，旧目录缺失该字段表示未知。执行机离线时查看会话的原机和绑定，不会自动转移 Codex 历史。桌面对话和 Issue 中的会话也可在空闲时确认重开。

**Codex 技能**　请先升级 server、daemon 和桌面端。通过输入框的命令菜单刷新技能，在空闲的对话或 Issue 中选中技能后输入任务。Pi 继续使用原有斜杠命令。Codex 从执行机的 `skills/list` 读取已启用技能，并在同一个 App Server 中再次核验后作为原生 `skill` 输入发送。

API 在对话消息或触发新运行的 Issue 评论中传入 `codex_skill: {name, path, runtime_id}`，三个值取自同一次目录结果。技能需要支持 `codex-skills-v1` 的 daemon，且只能在来源机器上执行。目录更新后如技能不可用，请刷新并重新选择。运行中的插话和仅记录评论不能附带技能。已有技能任务或 Codex 工具模型时，025 会阻止有损的数据库降级。

**Pi 与 Codex 共用的 MCP 工具（P4）**

- 服务端需设置不同且非空的 `HUMAN_TOKEN` 和 `DAEMON_TOKEN`。如果人类 API 免鉴权或两种凭据相同，服务端关闭内置工具并拒绝 Codex 新任务、领取、启动及插话投递。即使只监听回环地址，本机进程也能向免鉴权 API 提交任务。启用前请检查并清理来源不明的排队任务。工作区对话不能建 Issue。独立任务和辅助调用不注入 nontica 工具。
- 升级时先停用旧工具并排空、更新所有 daemon，清除旧 daemon 配置中的 `human_token` 和环境中的 `NONTICA_HUMAN_TOKEN`，轮换曾交给旧工具的人工令牌，再启用高权限执行。旧工具和人工客户端持有同一 bearer 时，服务端无法区分两者。回退前先关闭高权限入口、隔离旧凭据。桌面客户端登录仍使用人工令牌。
- 获授权的对话和 Issue Run 会自动启动随二进制分发的 `nontica mcp`。Pi 使用注册扩展，Codex 使用本进程临时配置。简报会注明本次服务名 `nontica_<编号>`，避免与原生配置中的 `nontica` 冲突。人工轮次继续使用其他原生 MCP、扩展和用户配置。已获授权的 Codex 运行在首次启动和续聊时都要先发现本次工具，初始化失败会在提交输入前报错。工具名称可能带客户端前缀。
- 每次运行使用独立的本机通道和短期密钥，daemon 代为请求 `POST /api/daemon/tasks/{id}/mcp`。服务端核验运行状态、领取记录、运行时心跳、会话代际和工作区归属。取消、结束或换代会使旧授权失效。YOLO 下同一系统账号仍能读取自己的文件和访问网络，请隔离不可信工作负载。
- 人工运行可调用三个工具。创建 Agent 时可传 `provider`，默认 `pi`，创建后工具不能切换引擎。删除 Agent 或项目需先向用户确认再传 `confirm: true`。自动运行的 `nontica_api` 仅开放 `list_agents`、`list_projects`、`list_issues` 和 `get_task`。Pi 自动运行仅能查询。Codex 自动运行还可通过 `nontica_run_issue` 委派给同项目中使用相同默认 Agent、已选择自动推进且无活跃任务的开放 Issue。目标必须能按 Codex 自动策略运行。委派另起一轮，时间线标明委派 Agent 和来源任务。服务端会拒绝跨引擎、并入人工队列、插话或绕过预算。

**切换 Nino**　新旧工作区均可通过 `POST /api/workspaces/{wid}/agents/nino` 取得 Nino，再向 `PATCH /api/workspaces/{wid}/agents/{id}` 发送 `{"provider":"codex"}` 或 `{"provider":"pi"}`。切换会恢复目标引擎上次保存的模型、推理强度和绑定。首次使用目标引擎时这些字段为空。可同次指定 `model`、`thinking_level`、`runtime_id`，空字符串清除相应设置。新对话、新的 Issue 与 Agent 组合及新独立任务沿用新设置。已有会话和排队、运行、重试中的任务保留原配置。

**查询和恢复**　以下路径相对 `/api/workspaces/{wid}`。用 `GET` 查询状态，在同一路径追加 `/restart` 并用 `POST` 发送当前代际，例如 `{"generation":1}`，可手动重开 Codex 会话。

| 会话 | 路径 |
|---|---|
| 对话 | `/conversations/{id}/session` |
| Issue 的单个 Agent | `/issues/{id}/sessions/{agent_id}` |

首次领取后会话绑定原机。`blocked_reason` 为 `original_runtime_offline` 时，任务留在队列，请在原机用原有 daemon 身份和 Codex 存储重新上线。没有提交过输入的候选线程可以重建。已提交输入的任务不会自动重复执行，下一轮先核对历史。历史丢失时返回 `session_unrecoverable`，请检查 `CODEX_HOME` 和账号，再决定是否重开。重开要求没有排队或执行中的任务，代际不匹配、会话忙或 Pi 会话均返回 409。重开会保留旧消息，清除原机和线程引用，保留显式配置的机器绑定，并将代际加一。

可在装有 Codex CLI 的 Unix 主机上运行 `NONTICA_CODEX_INTEGRATION=1 go test -race -count=1 ./internal/agent -run TestCodexLocalIntegration`。测试使用独立 HOME 和本地模拟的 Responses 服务，不需要登录或付费模型。

## 桌面应用

`desktop/` 是一个 Electron 应用（React 19 + [`@non/ui`](https://github.com/Nondirectional/non-ui-kit) + Tailwind v4），
所有任务 / 消息 / runtime / project 状态都经 `GET /api/workspaces/{id}/ws` 推送，界面不做轮询。窗口没有系统标题栏：顶栏（40px，可拖动窗口）直接兼任标题栏，系统的最小化 / 最大化 / 关闭按钮叠在它右端并跟随明暗主题，关闭窗口仍是隐藏到托盘。首次打开 server 里没有 workspace 时显示「创建你的第一个 workspace」引导页；之后顶栏左侧有 workspace 切换器（列出 / 新建 / 切换，选中的 id 存 `localStorage`，切换即重连 WS 并清空当前选中项）。右上「Issues | 对话 | 项目 | Agents」切换主视图（首开默认落在 Issues；独立的「任务」视图已退役——run 只在 issue 时间线里发起和查看，`POST /api/tasks` 与 CLI `task` 命令仍可用于脚本 / 排障）：「项目」页列出本 workspace 的 project（名称 / 路径 / 默认 agent / 上下文文件数），新建 / 编辑对话框含 `root_path`（本机托管 server 时会对不存在的目录给出提示，但不阻止保存）、默认 agent、instruction 与上下文文件；新建 issue 对话框里是必选的「项目」下拉，不再有 cwd 输入框。Issues 页把「人写的需求单」和它下面的多次 run 放在一起（左列表按状态筛选，右侧评论时间线：评论即发起 run，`RunBlock` 就地展开 transcript、用量表与重试链，`in_review` 时验收 / 打回）；issue 的状态由 server 根据 run 推导（open → in_progress → in_review → done），界面只提供人工转移按钮。Agents 页可新建 / 编辑 agent（名称、指令、默认模型、thinking、绑定 runtime、并发上限、agent 级 skills、后续建议）并删除空闲 agent，保存后由 `ui:agent` / `ui:agent_deleted` 推送即时刷新。新建 issue 对话框可附带「上下文文件」（文件选择器多选或拖放；单个 ≤ 1 MiB、最多 20 个），任务开始前写到 `<root_path>/.nontica/context/<task-id>/`，与 CLI `task create --context` 落盘规则一致。两种连接模式（右上「连接设置」随时切换）：

| 模式 | `desktop.json` | 行为 |
|---|---|---|
| **本机托管**（默认） | `"mode": "local"` | 把 server 与 daemon 作为子进程托管起来：关窗口只是隐藏到托盘，托盘「退出」才停服务。 |
| **远程客户端** | `"mode": "remote"` + `"remote_url"` | 只填 server 地址与 `human_token`，**不启动任何本地进程**（也不需要 Go 二进制）；头部显示「远程：<host>」。目标机用 `daemon autostart` 常驻 daemon。 |

远程模式适合「一台目标机干活，另一台设备（ZeroTier / 局域网）上控制」：目标机 `nontica daemon autostart enable` + 以 `BIND_ADDR=<ZeroTier IP> HUMAN_TOKEN=<token>` 起 server；控制端 `desktop.json` 写 `{"mode":"remote","remote_url":"http://<ZeroTier IP>:8080","human_token":"<token>"}`（或从连接设置页填），HTTP 请求自动带 `Authorization: Bearer`，WS 走 `?token=`。同一台机器上既用 `autostart` 又在 desktop 开本机托管会抢任务（同一个 `daemon.id`），请二选一。

### 前置

- Postgres（不内嵌）。本地没有的话一行起一个：

  ```bash
  docker run -d --name nontica-postgres -p 5433:5432 -e POSTGRES_USER=nontica -e POSTGRES_PASSWORD=nontica -e POSTGRES_DB=nontica postgres:17
  ```

- Node 22 + pnpm；开发模式还需要 Go（打包用的二进制由 Go 构建）。
- 本机已安装 `pi` 并配好模型（daemon 用真实 HOME 调用 pi，凭据读取方式与 CLI 一致）。

### 构建与运行

```bash
make build-desktop        # desktop/bin/{nontica-server,nontica,nontica-migrate}
pnpm -C desktop install    # 首次
pnpm -C desktop dev         # 开发模式（热更新），二进制从 desktop/bin/ 读取
pnpm -C desktop build       # tsc 之外的产物构建：out/{main,preload,renderer}
pnpm -C desktop dist        # 打包 → desktop/release/nontica-<version>.AppImage（Linux）
```

`pnpm -C desktop typecheck` 与 `pnpm -C desktop test`（vitest）是提交前的质量门。
打包态的三个二进制位于 `resources/bin/`（electron-builder `extraResources`）；应用自身不触发 Go 构建。

### 首次启动

1. 应用在 `~/.nontica/desktop.json` 生成默认配置（权限 0600）：

   | 键 | 默认值 | 说明 |
   |---|---|---|
   | `database_url` | `""` | 空 → 回退环境变量 `DATABASE_URL` |
   | `mode` | `"local"` | `local` 本机托管 / `remote` 远程客户端（仅连接 `remote_url`，不启动进程） |
   | `remote_url` | `""` | 远程模式必填：`http(s)://host[:port]`，不带路径 / 查询串 |
   | `bind_addr` | `127.0.0.1` | 本机托管时 server 的监听地址；填 ZeroTier / 局域网 IP 并设置 `human_token` 后，其它设备即可远程访问（`0.0.0.0` 时本机仍连 `127.0.0.1`；填具体 IP 时本机界面也连该 IP） |
   | `port` | `8080` | 本机托管时 server 的端口 |
   | `daemon_token` | 随机生成 | 应用与 server/daemon 之间的 Bearer token |
   | `human_token` | `""` | 本机托管：空 = `/api/*` 不鉴权（仅 `bind_addr` 为回环时允许）；远程模式：目标机 server 的 `HUMAN_TOKEN` |
   | `max_concurrent` | `4` | daemon 并发槽位 |
   | `providers` | `["pi"]` | 本机启用的引擎，可选 `["codex"]` 或 `["pi","codex"]`。显式非法列表暂停托管 daemon，需重新选择 |
   | `pi_executable` | `pi` | pi 可执行文件路径 |
   | `codex_executable` | `codex` | Codex CLI 路径 |

2. 依次执行：`nontica-migrate`（迁移）→ 探测 `<bind_addr>:<port>/api/health`（通配地址时探测 `127.0.0.1`；具体 IP 时直接探测该 IP）→
   - 已有 nontica server 在跑：**直接复用**，不再拉起第二个；
   - 端口被别的程序占用：状态「异常（端口被占用）」；
   - 否则自己拉起 `nontica-server`，等 health 通过（≤ 15s）。
3. 拉起 `nontica daemon start --foreground`（配置写在 `~/.nontica/desktop-daemon.yaml`）。若已用 `nontica daemon autostart enable` 常驻 daemon，请改用远程客户端模式连接，不要在 desktop 里再开托管（同一 `daemon.id` 会抢任务）。

连不上数据库时界面显示「数据库不可达」并给出上面的 Docker 命令；改好 `database_url` 后点「重启服务」。
server / daemon 的 stdout+stderr 逐行追加到 `~/.nontica/desktop.log`，界面右上「日志」可看尾部（远程模式没有本地进程，故不显示「重启服务」与「日志」）。
连接设置页可切换模式、填 server 地址与 human token、「测试连接」（正常 / token 无效 / 不可达三态）；保存后需点「重新连接」生效。远程模式下连不上会显示「无法连接到 <地址>」，token 错误会显示「token 无效（401）」，两者都带「打开连接设置」入口。

在「设置 → 模型」中给当前工作区分别选择 Pi 和 Codex 工具模型，选项来自同引擎在线机器。`PATCH /api/workspaces/{id}` 分别保存 `tool_model`（Pi 的 `provider/id`）和 `codex_tool_model`（Codex 原生模型 ID）。省略或传 `null` 保持原值，传空字符串仅清除对应引擎。

首轮发送时先用消息首行作为标题。完成后，执行机只用该引擎的工具模型生成一次标题。没有配置、原机缺少模型、生成失败或用户已经改名时保留原标题。后续提问建议使用本轮对话模型，按 Agent 的 `followup_suggestions` 开关生成，最多三条。生成时只截取截至该轮的对话内容。Codex 在原机目录中无法确认本轮模型时会跳过建议。辅助调用独立于主线程，失败不重试，也不改动主任务状态。

**Codex 自动标题与建议的限制**　执行机的 Codex 配置须明确选择自定义 `model_provider`，对应的 `[model_providers.<名称>]` 需使用 `wire_api = "responses"` 和无需凭据的 `base_url`（HTTPS 或本机回环 HTTP），并支持非流式 Responses。辅助请求会把生成标题或建议所需的对话片段发给该服务，请仅配置可信服务。daemon 从独立目录读取 Codex 配置，直接发送禁用工具、关闭存储的请求，不复用主会话和登录凭据。仅使用个人 Codex 登录、需要 API 密钥或无法确认隔离时会跳过生成，保留首行标题和任务结果。

### 已知限制

- 复用已有 server 时不校验其 `DAEMON_TOKEN` 是否与本机一致；不一致时 daemon 注册 401，状态「异常」，看日志即可定位。
- 消息流只渲染最近 500 条（向上可继续加载），超长任务可能有卡顿；没有虚拟列表。
- 只保证 Linux AppImage；mac / win 的 electron-builder 目标为空。
- 连接设置页只管「连接」（模式 / 地址 / human token）；`database_url`、`bind_addr`、`port`、`max_concurrent`、`pi_executable` 仍需手编 `~/.nontica/desktop.json`。只支持一个远程地址，不做 profile 切换历史。
- 工具模型只作用于保存之后开始的新会话首轮；已存在的会话与进行中的 turn 不会被改写，也不会批量补生成标题。
- 界面 CSP 的 `connect-src` 按协议放行（`http(s)://*:*`、`ws(s)://*:*`），因为 Electron 的 `file://` 页面上 meta CSP 无法在运行期收窄（header 注入只能与之取交集）；脚本来源仍是 `'self'`，真正的边界是 server 的 `HUMAN_TOKEN`。
- `bind_addr` 为非回环地址而 `human_token` 为空时，托管的 server 会按上文规则拒绝启动，界面显示「异常（server 退出）」，看日志可见 `set HUMAN_TOKEN` 提示。

## 版本与兼容性

**版本号的唯一来源是 git tag**，格式 `x.y.z`（不带 `v`）。三个 Go 二进制（`nontica` / `nontica-server` / `nontica-migrate`）与 desktop 的 Electron 壳都从同一个 tag 取值，编译 / 打包时注入（`make` 的 `VERSION` 变量、`desktop/scripts/set-version.mjs`）。规则很简单：**HEAD 恰好在 tag 上且工作区干净 → 那个 tag；其他一切 → `dev`**。`dev` 不是合法版本号，闸门把它当「未知」而非「过旧」，所以开发构建永远不会被拒绝，也不会触发「有新版本」提示。

- `nontica --version` / `nontica-server --version` / `nontica-migrate --version` 输出 `nontica[-server|-migrate] <v> (commit <sha>)`，**不依赖** `DATABASE_URL`，容器与 runtime 上都能直接核对。
- `git describe --dirty` 只看**已跟踪文件**的修改：在 tag 上但有新建未提交文件仍会被当成发布构建——打 tag 前 `git status` 必须全空。
- desktop 打包（`pnpm -C desktop dist`）会先把版本写进 `package.json`（electron-builder 用它命名产物），打包结束无论成败都还原成占位 `0.1.0`；打包前机械核对内嵌的 `nontica-server --version` 与 `package.json` 一致，不等则拒打包。开发模式（`pnpm dev`）下横幅比较用的是构建期注入的 `dev`，不是运行时的 `app.getVersion()`（那个永远是 `0.1.0` 占位）。

**三端怎么对齐**：server 是兼容性的裁决点，通过四个可选 env（见「配置」）表达「最低 / 最新」；daemon 通过每个请求的 `X-Client-Version` 头被检查，客户端（desktop 远程模式）通过 `GET /api/health` 看到最低版本要求。兼容矩阵：

| 组合 | 行为 |
|---|---|
| 新 server + 旧 daemon（发 `dev`、无 `daemon_version`） | 放行 + 每 60s 一条 warn；runtime 列表 `DAEMON` 列为 `-`；ack 里多出的 `latest_daemon_version` 被旧 daemon 忽略 |
| 旧 server + 新 daemon | 旧 server 忽略 `daemon_version` 字段；ack 无 `latest_daemon_version` → daemon 不提示 |
| 新 server（min=`0.2.0`）+ 新 daemon `0.1.0` | **426**；daemon 打一条 Error 后每 60s 重试注册，**不退出**（否则 systemd `Restart=on-failure` 会拉起形成风暴）；server 每分钟一条 warn |
| 新 server（min=`0.2.0`）+ `dev` daemon | 放行（开发构建连生产 server 是你应当知道的事，日志里有 warn） |
| 新 desktop + 旧 server（本机托管，复用已有 server） | health 无 `service` 键 → 走旧判定 → `{"status":"ok"}` → 识别为 nontica |
| **旧 desktop + 新 server（本机托管，同一台机器）** | 旧 desktop 的排除法判定看到 health 带了 `version` 键 → **误判为「端口被占用」**。这是本任务唯一已知回退，触发条件窄（先用 CLI `make run-server` 起了新 server，再开旧 desktop），换成新 AppImage 即解 |

**上线顺序**（拧紧 `NONTICA_MIN_DAEMON_VERSION` 之前必须走完）：① 在发布 commit 上打 tag → ② **先** `make deploy-daemon` 升所有 runtime → ③ **再** `make deploy` 升 server → ④ 此时 min 仍为空，什么都不拦 → ⑤ 未来要弃用旧 daemon 时才在 `.env` 设 min 并 `make deploy`。

## 开发

```bash
make build        # go build ./...
make test         # go test ./...（service 包的 claim 测试需要 DATABASE_URL）
make lint         # golangci-lint
make sqlc         # 由 pkg/db/queries 生成 pkg/db/generated
make migrate / migrate-down
make dev-up / dev-down
make build-desktop / desktop-dev / desktop-dist   # 桌面应用
pnpm -C desktop typecheck && pnpm -C desktop test  # 桌面应用质量门

./scripts/dev.sh ui        # 一键：重编二进制 + 重启桌面端（含托管的 server / daemon），等就绪后打印状态
./scripts/dev.sh status    # 进程 / 端口 / 健康检查 / Postgres
./scripts/dev.sh log       # 跟踪 ~/.nontica/desktop.log（log server | daemon | ui 过滤）
./scripts/dev.sh test|check|sqlc|migrate|db-up   # 其余见 --help
```

脚本会自动补 PATH（Go、pnpm）并导出 `DATABASE_URL`；改了 Go 代码后 `./scripts/dev.sh ui` 即可，界面右上「重启服务」只重启进程、不重新编译。

## 目录

```
cmd/server           HTTP server（人类 API + daemon API + WS hub 装配 + runtime sweeper）
cmd/nontica          CLI：daemon start / daemon autostart / workspace / project / task / issue / agent / runtime
cmd/migrate          编号 SQL 迁移执行器
internal/handler     HTTP handlers（含 /api/daemon/ws）
internal/service     claim 事务、fail + retry
internal/daemonws    daemon WS hub（按 runtime 路由唤醒、心跳 ack、慢客户端逐出）
internal/daemon      daemon 主循环、HTTP/WS 客户端、终态 outbox
internal/agent       pi backend（RPC 模式、进程组清理、turn error 宽限、steer）
internal/protocol    daemon ↔ server 线协议
internal/middleware  daemon token 认证
internal/config      env 配置
pkg/db/migrations    001_init.up/down.sql
pkg/db/queries       sqlc 查询
pkg/db/generated     sqlc 生成代码（入库）
deploy/docker-compose.yml
```

## 已知限制（首期）

- daemon 收到 `runtime_gone` 会自动重新注册（1 分钟节流），无需重启；只有配置缺失 / `daemon.id` 损坏才会退出，交给 systemd `Restart=on-failure`（5 次 / 2 分钟限流）。
- `daemon autostart` 注册的 daemon 与 desktop「本机托管」模式拉起的 daemon 共用 `~/.nontica/daemon.id`：两者连同一个 server 会抢任务，请二选一（desktop 远程客户端模式下不拉本地 daemon，天然不冲突）。
- `~/.nontica/daemon.log` 无轮转；autostart 模式下 stderr 另有一份进 systemd journal（`journalctl --user -u nontica-daemon`），macOS 进 `~/.nontica/daemon.err.log`；Windows 不支持 autostart。
- 开机即启动（无人登录）需要 `loginctl enable-linger $USER`，enable 只提示不代做。
- daemon 自身 SIGTERM 导致的 abort 归为 `agent_error`，不自动重试。
- 插话的 WS 唤醒是「尽力而为」：路由到具体任务时毫秒级拉取；WS 断开或服务端无法路由时退回 30s 轮询兜底。
- workspace 是命名空间而非安全边界：可多开、可切换，但 token 仍是 server 级静态值，无按 workspace 的鉴权 / 成员 / 邀请，无 JWT / 多租户。
- 仅支持 pi 作为执行后端。
- issue 评论模型：`issue run` 已下线为 `issue comment add` 的隐藏别名，`POST …/issues/{id}/runs` 返回 404（提示改用 `/comments`）；一个 issue 内同一 agent 的 run 串行，不同 agent 可并行；评论不能编辑 / 删除 / @mention / 带附件（issue 的 `--description` 改动会同步首条评论正文）；时间线不做线程树（`parent_id` 仅用于把 run 结果挂到触发它的评论下）。
- 对话（conversation）首期限制：工具面共三个工具——`nontica_create_issue`、`nontica_run_issue`、`nontica_api`（`action`：`create_project` / `list_projects` / `update_project` / `delete_project` / `create_agent` / `list_agents` / `update_agent` / `delete_agent` / `list_issues` / `update_issue` / `get_task`）；工作区对话（无 project）不注入 `nontica_create_issue`，只有 `nontica_run_issue` 与 `nontica_api` 两个（不能建 issue，issue 必须属于某个 project）；工作区对话不能事后绑定项目，要用某个项目就在它下面新开对话；`nontica_create_issue` 不带附件 / 上下文文件；`nontica_run_issue` 必须带 `issue_id`，`prompt` 可选（缺省用 issue 标题 + 描述拼成评论正文）；在 issue 自己的 run 里调用 `nontica_run_issue` 指向本 issue 会被拒绝（isError 结果，提示在最终回复里说），不会递归起 run；`create_project` action 不带上下文文件、不创建目录（目录由用户自建），`root_path` 重复时为 409；`update_project` action 只改 name / root_path / instruction，不含 default agent / 上下文文件；`delete_project` action 级联删除且不可恢复，有活跃任务时 409；`create_agent` / `update_agent` 只能设置 name / model / thinking_level / instruction / max_concurrent_tasks / followup_suggestions / project_id（`create_agent` 还可指定 `provider`，缺省绑定当前对话所在项目，工作区对话不绑定；`update_agent` 的 `project_id` 传 `""` 解绑），runtime 绑定、skills、旧版 MCP / 扩展字段传入即报错（isError，不发请求）；`delete_agent` 不可恢复，有活跃任务或未归档对话时 409；`list_issues` 默认只列当前项目的 issue（工作区对话列整个工作区），`update_issue` 的 `cwd` 不可改；`get_task` 只读，终态 run 的输出超过 4000 字符会被截断（完整报告在 issue 的 run_result 评论里）；三个工具均需要服务端授权（缺失时简报告知 Agent）；对话的 pi session 文件只增不减，超长对话请归档后新建；归档只隐藏不删除，其 task 行与消息保留；对话轮次不进入任务列表（`task list --all` 可见；`task list` 默认仍列出归档行，`--archived` 只看归档行）。
- 任务在 project 的 `root_path` 原地执行（`cwd` 由 server 派生，不可指定）：应用不建、不删 git worktree 与分支（v1 的自动 worktree 已移除）。同一仓库并发任务会互相干扰；需要隔离请另建一个 `root_path` 指向已建好 worktree 的 project，或在 agent 指令里让 agent 自己开。
- agent 指令（system prompt 追加段）已支持：建 / 改 agent 时带 `instruction`（`POST /api/agents` / `PATCH /api/agents/{id}`，CLI 对应 `--instruction` / `--instruction-file`），daemon 每个任务以 `--append-system-prompt` 注入。
- agent 配置变更（含指令）只对新领取的任务生效，运行中任务不受影响。
- 任务上下文文件写在 `<cwd>/.nontica/context/<task-id>/`（项目级的写在同一根目录 `<cwd>/.nontica/context/`），任务结束后不清理；每个任务只重置自己的子目录，同一 cwd 下别的任务的附件不会被删。应用不会改 `.gitignore`，请自行把 `.nontica/` 加入 `.gitignore` 或全局 excludes。
- daemon 启动 Pi 时使用 `--approve`，会信任任务所在仓库。所有 Agent 都会加载运行用户和项目的 Skills、Pi 扩展（含 hooks）、内置扩展及 settings 中的 `packages`。项目的 `.pi/settings.json` 可能触发 `npm install`。扩展代码和 MCP 启动命令会以运行用户的权限执行，请只在可信项目中使用。
- MCP 服务器由 Pi 从运行用户的 `~/.pi/agent/mcp.json` 和项目的 `.pi/mcp.json` 加载。升级后，旧 Agent 无需重新保存，下次领取任务时即按此规则运行。原先只在 nontica 里配置的服务器仍保留在数据库中，系统不再连接或自动迁移它们。若要继续使用，请在 Pi 中配置这些服务器，并从 CLI 脚本中移除原来的 `--mcp`、`--mcp-enabled`、`--mcp-inherit-pi`、`--extensions-inherit-pi` 及相应的关闭参数。

## License

Apache 2.0，附 multica 归属声明。见 [LICENSE](LICENSE)。
