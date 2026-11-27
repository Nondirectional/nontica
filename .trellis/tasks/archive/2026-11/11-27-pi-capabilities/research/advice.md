# 顾问意见：agent 指令 / skills / 上下文文件 / MCP 下发（v1 切法）

> 只读顾问，2026-11-27。行号引用：`current-state.md`（CS）、`pi-capabilities.md`（PC）、README，以及本轮对 pi v1.6.1 `dist/` 的补充取证（下文标 `dist:`）。
> 本机实测环境：`~/.pi/agent/` 下有 `models.json`（自定义 provider `magpie`，含 `apiKey`、15 个模型）、`settings.json`（`defaultProvider: magpie`、`defaultModel: group/main-group`）、`auth.json`（内容为 `{}`）、`mcp.json`、`skills/`、`extensions/`、`trust.json`。

## A. 隔离模型与凭据

**结论：不要用 `PI_CODING_AGENT_DIR` 做「每 agent 全量隔离」；v1 保持 `os.Environ()` 继承 + 真实 `~/.pi/agent`，所有下发物走显式 CLI flag（`--append-system-prompt` / `--skill`），MCP 用 `-e` 显式扩展注入。**

凭据路径取证（已按要求实际验证）：
- `dist/config.js:505-515`：`getAgentDir()` = `process.env.PI_CODING_AGENT_DIR`（有则 `expandTildePath`）否则 `~/.pi/agent`；`getAuthPath()` = `join(getAgentDir(),"auth.json")`。**没有任何「凭据仍从真实 HOME 读」的回退分支。**
- 凭据解析链：`dist/core/model-runtime.js:80-82` `ModelRuntime.create` → `DefaultAuthStorage.create(options.authPath)`，`authPath` 缺省 = `join(getAgentDir(),"auth.json")`，`modelsPath` 缺省 = `join(getAgentDir(),"models.json")`；RPC 入口 `dist/main.js:510` 取 `agentDir = getAgentDir()` 后传入 `createAgentSessionServices`（`dist/core/agent-session-services.js:55-58`：`authPath: join(agentDir,"auth.json")`）。即 **auth.json 与 models.json 都随 `PI_CODING_AGENT_DIR` 走**。
- 实测 `cd /tmp && PI_CODING_AGENT_DIR=/tmp/nontica-probe-agentdir pi --version` → 输出 `1.6.1`、exit 0、**不创建目录**（`--version` 是 `isPlainRuntimeMetadataCommand` 早退，`dist/main.js:94`）。
- 实测 `PI_CODING_AGENT_DIR=/tmp/nontica-probe-agentdir pi --list-models` → 目录被创建，含 `auth.json`（`{}`，0600）与 `models-store.json`（`{}`，0600），输出 "No models available"；对照真实目录 16 行模型列表。→ **隔离目录 = 零凭据、零自定义 provider。**
- 实测仅 symlink `auth.json`（真实文件本身是 `{}`）仍 "No models available"：本机的凭据与模型目录其实在 `models.json` 的 `provider.magpie.apiKey` + `settings.json` 的 `defaultProvider`。凭据优先级（`docs/models.md:23`）：`--api-key` > `auth.json` > `models.json.apiKey` > provider 环境变量。
- `--api-key` 要求同时给 `--model`（`dist/main.js:734-740`），是内存态 runtime key（`RuntimeCredentials.setRuntimeApiKey`，`dist/core/runtime-credentials.js:10`），不落盘。

候选解法与风险：
1. **继承真实环境（推荐 v1）**：无凭据迁移工作；与 README「daemon 用真实 HOME 调用 pi，凭据读取方式与 CLI 一致」的承诺一致。代价：用户本机 `~/.pi/agent` 的 `mcp.json`/`skills`/`extensions` 会叠加（extensions 已被 `--no-extensions` 关掉；skills 需加 `--no-skills`；MCP 见 F）。对单人 v1 这是「特性」而非缺陷：用户在 `pi` CLI 里能跑的，nontica 里就能跑。
2. **symlink/copy `auth.json` + `models.json` + `settings.json` 到每-agent 目录**：隔离了 mcp/skills/extensions，但要复制 3 个文件、处理 OAuth refresh 回写（`auth.json` 会被 pi 改写，`dist/core/auth-storage.js:50` 用 lockfile 锁**解析后的真实文件**，多任务并发共用同一 auth.json 的 OAuth refresh 竞争已由 pi 处理）、`settings.json` 含 UI 偏好会一起被复制。`PI_CODING_AGENT_DIR` 下 `shouldRunFirstTimeSetup` 被跳过（`dist/cli/startup-ui.js:121`），自定义 provider 不复制就静默 "No models available" → 任务直接失败。复杂度高、易错，v2 再考虑。
3. **API key 环境变量 / `--api-key`**：仅适用于有官方 env 变量的 provider；自定义 provider（本机 `magpie`）没有 env 名，且 `models.json` 里的自定义 endpoint 本身就必须被读到。只能作为 v2 「agent 级凭据」的补充，不能作为隔离基础。

## B. 下发通道

**结论：instruction → `--append-system-prompt <file>` 合理（可重复、text|path、不替换默认工具说明段，PC A1）；skills → `--skill <dir>` 合理且**必须配 `--no-skills`** 才是「受控下发」；MCP → **不要**写 `<agent-dir>/mcp.json`（那正是 A 中被放弃的隔离目录），改为 daemon 侧显式 `-e <telemetry+mcp>.ts` 扩展或 v1 直接 `--no-mcp`。**

- `--skill` 不受 `--no-skills` 影响（PC B4/B5），所以 `--no-skills --skill <dir>` 组合 = 只加载 daemon 下发的 skills，用户 `~/.pi/agent/skills` 与仓库 `.agents/skills`（后者受信任门控）都不进。注意 skills 目录应在 **worktree 之外**（如 `~/.nontica/agents/<id>/skills/`），否则随 worktree 一起被删（CS §4 Cleanup）。
- 「上下文文件」候选语义：
  1. **agent 级常驻指令文件**（= `<agent-dir>/AGENTS.md` 的 nontica 托管版）：内容进 `project_context` 段、对所有任务生效。与 instruction 的区别只是「文件 vs 文本」，功能重叠 → **不单列**，并入 instruction（允许 instruction 字段引用多个文件、按序拼接后走 `--append-system-prompt`）。
  2. **任务级附加资料**（reference docs，agent 执行时按需 read）：应作为 **任务字段**（`task.context_files[]`，server 落盘/daemon 拉取后放进 worktree 内如 `.nontica/context/`），不是 agent 字段。v1 不做，v2 作为 task 附件。
  3. **仓库级上下文**（repo 自带 AGENTS.md）：不是 nontica 下发的，pi 自己发现（cwd 及全部祖先、不受信任门控，PC A2）；nontica 只需决定是否 `--no-context-files`（见 D/E）。
  - 推荐：v1 把「上下文文件」定义为 **1 的子集（agent 指令可附文件）**，并在 PRD 明确 2 留给 v2 的 task 附件；不要在 v1 发明「daemon 把文件拷进 worktree 根」的第三种通道，因为那会与仓库 AGENTS.md 冲突（D）。

## C. 配置存储位置

**结论：存 server 数据库（agent 表加列），daemon 在 claim 时随 `ClaimedTask` 带回；v1 接受「变更不热更新、新任务生效」。**

- 多 runtime 差异：server 库是唯一真相源，任何 daemon 机领到任务都能拿到同一份配置；daemon 本地文件（`~/.nontica/agents/<id>/`）需要「配置如何在多台 daemon 机之间同步」的第二套分发协议，且与 `runtime_id` 绑定 agent 的现状冲突（agent 可绑任意 runtime，CS §1.1 `runtime_id NULL = any`）。
- 「扩展 ClaimedTask」vs「另行 `GET /api/daemon/agents/<id>/config`」：
  - 扩展 ClaimedTask（推荐）：一次往返、原子（配置与任务同代际）、daemon 无新 client 方法；缺点是 claim 响应变大（skills 是目录不是文本，仍需物化路径）、协议版本耦合。
  - 另行 GET：claim 保持瘦身、配置可缓存（带 `config_version` ETag）；多一次往返、需处理「配置取不到时任务是 fail 还是重试」。
  - 混合建议：**ClaimedTask 带 `AgentConfig`（instruction 文本 + skill 列表 + mcp 列表的 JSON）**，skills 的**文件内容**不进协议（v1 skills 用 `source: git|local-path`，由 daemon 自己 `git clone`/拷贝到 `~/.nontica/agents/<id>/skills/<name>`），这样 claim 响应仍是 KB 级。
- 热更新：pi 运行期**没有**改 system prompt / 加载 skill / 增删 MCP 的 RPC 命令（PC D8），热更新只能「重启 pi」= 杀掉运行中任务，不可接受。**「新任务生效」是 pi 能力边界决定的，不是偷懒**，v1 可直接写进 PRD；`updated_at` 已存在（CS §1.1），UI 显示「下次任务生效」即可。

## D. 指令优先级

**结论：四层从高到低 = 任务 prompt（user message）> daemon 下发的 agent 指令（`--append-system-prompt` = system prompt 末尾 `addendum`）> execenv 任务简报 > 仓库 AGENTS.md / pi 默认 preamble。其中「execenv 简报」与「仓库 AGENTS.md」的现存互斥是缺陷，应改为简报走 `--append-system-prompt`，不再写 worktree 文件。**

- pi 的 system prompt 装配（PC A1，`dist/core/system-prompt.js:70-109`）：`preamble`（默认 coding-assistant 段；若 `--system-prompt` 则整体替换）→ … → `project_context`（AGENTS.md/CLAUDE.md 渲染段，按 [agent 目录, 最远祖先 … 最近父目录, cwd] 顺序）→ `addendum`（`--append-system-prompt`）在最末。所以 `--append-system-prompt` 在上下文文件**之后**，位置上最靠近对话、模型权重最高。
- **现存缺陷确认**：`ensureAgentsFile` 在 worktree 已有 `AGENTS.md` 时直接 `return nil`（`internal/execenv/prepare.go:132-134`），"Work only inside this directory / report the result" 这段简报对该任务**完全不进上下文**；而且 pi 同目录候选顺序 `AGENTS.override.md > AGENTS.md > … > CLAUDE.md`（PC A2），即便写 `CLAUDE.md` 也会被仓库的 `AGENTS.md` 压掉。另一个附带问题：简报里嵌了完整 prompt（`prepare.go:139-144`），而 prompt 本身又作为 user message 走 RPC `prompt` 命令（CS §1.6），**重复一份**。
- 修法（推荐）：删除写文件逻辑，把 "You are an agent scheduled by nontica…report the result" 作为 daemon 固定的一段 `--append-system-prompt`（文本，不落盘），**排在 agent 指令之前**；任务 prompt 只走 user message。这样同时修掉「非 git 原地运行场景无注入通道」（CS §8 第 5 条）。备选：写 `AGENTS.override.md`（同目录最高优先级）—— 但会遮蔽仓库 `AGENTS.md`，语义更差，不推荐。

## E. 项目信任决策

> **2026-11-27 修订**：本节结论已被推翻。用户决定「一律信任」：daemon 固定传 `--approve`，并去掉 `--no-skills`（用户级 + 仓库级 skills 都自动发现）；`--no-extensions --no-mcp` 保留（与信任独立）。B 节「`--skill <dir>` 必须配 `--no-skills`」的受控下发随之从 v1.5 移除。见 `.trellis/tasks/11-27-pi-auto-discover/prd.md`。以下为历史记录。

**结论：daemon 固定传 `--no-approve`。**

- 理由：`--approve` 会让仓库自带的 `.pi/mcp.json`、`.pi/extensions/`、`.pi/settings.json`、`.pi/SYSTEM.md`、`.agents/skills` 以 **daemon 用户权限**执行任意命令（PC F，`docs/security.md:57`："Project trust does not limit what tool calls can access"），而 worktree 内容来自任务 `cwd` 指向的仓库，可能是任何克隆；RPC 模式无审批 UI，操作者只能在工具已执行后 steer/取消。v1 单人无 RBAC 不构成放行理由——单人也会 `git clone` 陌生仓库。
- `--no-approve` 的代价只是「仓库自带 `.pi/skills|mcp|extensions` 不生效」，这正是 B 里「受控下发」想要的效果；AGENTS.md 不受影响（不 gate，PC A2）。
- 显式传而非省略：省略时走 `defaultProjectTrust`（默认 ask → RPC 下等同 skip），但用户 `settings.json` 若设 `always` 就会静默放行（`docs/security.md:77-82`）。显式 `--no-approve` 消除这个不确定性。v2 若需要「受信仓库白名单」，再在 server 侧按 repo URL 配置并转成 `--approve`。

## F. MCP 安全边界（PRD 条款建议）

1. **定义权**：MCP server 只能由 agent 配置（server 库，人类 API 写）定义；仓库 `.pi/mcp.json` 永不生效（E 的 `--no-approve`）；用户级 `~/.pi/agent/mcp.json` 在 v1 通过 `--no-mcp` 关闭，v2 通过 daemon 扩展 `pi.registerMcpServer` 显式注册（PC C7）。
2. **凭据可见性**：MCP `env`/`headers` 中的密钥以 `${VAR}` 引用 daemon 机环境变量，**明文不进 server 库**；需要明文时标注「存于 server 库，所有能访问 human API 的人可见」（v1 单人可接受，但 PRD 必须写明）。工具子进程会继承 pi 的 `PI_*` 标记变量（PC E10），daemon 不额外注入 `DAEMON_TOKEN`。
3. **执行风险**：stdio server 以 daemon 用户权限运行、无沙箱；PRD 写明「启用 MCP = 允许该 agent 在 daemon 机上执行配置中声明的任意命令」。bash 工具本身已同等权限，MCP 不扩大权限面，但**增加了远程 prompt 注入触达新进程的路径**。
4. **开关**：`mcp_enabled` 默认 `false`；`mcp.json` 条目支持 pi 原生 `enabled:false`，可保留配置不连接。
5. **审计**：v1 最少记录——任务消息流已有 `tool_use/tool_result`（`mcp__<server>__<tool>` 命名可辨，PC C6），再加 daemon 日志一行「agent X 加载 N 个 MCP server（名字列表，不含 env）」；配置变更写入 server 日志（who/when），不建专门审计表。
6. **失败语义**：MCP 连接非阻塞、失败不阻塞启动（PC C7）→ 任务不会因 MCP 挂掉而 fail，但模型调用工具时会报错；PRD 写明这是预期行为。

## G. 范围裁剪

**结论：v1 = 指令 + D 的简报修复 + 显式 `--no-skills`/`--no-approve`；skills 进 v1.5（仅 `local-path` 来源）；「上下文文件」并入指令；MCP 推 v2。B 不含桌面端 UI，UI 归 C。**

- 最小可用 v1 切法：
  1. agent 表加 `instructions TEXT`（迁移 `002`，并把 `sqlc.yaml` schema 改为目录或合并 schema 视图，CS §7.2）；
  2. `ClaimedTask` 加 `Instructions string`，`buildClaimedTasks` 填充（`internal/handler/daemon.go:294-330`）；
  3. `ExecOptions` 加 `SystemPromptAppend []string`，`buildPiArgs` 追加 `--append-system-prompt <tmpfile>`（每个任务写 0600 临时文件，结束即删，因 flag 值若恰好等于某个已存在路径会被当文件读，PC A1）；
  4. 加 `--no-skills --no-approve --no-mcp`，删 `ensureAgentsFile`，简报文本走 `--append-system-prompt`；
  5. 补 `PATCH /api/agents/{id}`（`UpdateAgent` SQL 已存在无调用方，CS §1.2）+ `ui:agent` 广播（`upsertAgent` 已能接住，CS §3.3）。
- 理由：指令是 PRD Goal 的核心价值（"这个 agent 专门做 X，遵守 Y"），改动面全在 Go 侧、无新协议概念；D 的缺陷修复是顺手的、且修的是「任务简报丢失」这种正确性问题；三个 `--no-*` flag 是把当前「隐式继承用户环境」变成「显式受控」的最小动作，也是 F/E 的前置。
- skills 放 v1.5 而非 v1：需要「skills 来源（git/path）、物化目录、版本与清理」三件事，且 UI 要上传/选择目录；放 v2 会与 MCP 的「能力包」概念一起膨胀，所以单独切 v1.5。
- MCP 放 v2：涉及凭据存储、注册通道（daemon 扩展 `-e`）、安全条款（F），且 pi 侧 `--no-extensions` 下 MCP 需要确认 `-e builtin:mcp` 的行为（PC D9 提到 `pi -ne -e builtin:mcp` 可保留内置 MCP），验证成本最高。
- **C（agent 配置页 UI）与 B 的关系**：B 是后端能力（存储 + 协议 + 下发），C 是消费 B 的 UI；B 先以 CLI/HTTP 可用（`nontica agent create/update --instructions`、`PATCH /api/agents/{id}`）即可独立验收，C 的 PRD 应依赖 B 的字段契约（`instructions`、后续 `skills[]`、`mcp_servers[]`）。若 C 与 B 并行，契约先在 B 的 design.md 定稿。

## 推荐方案一览

| 决策点 | 推荐 | 备选 | 风险 |
|---|---|---|---|
| A 隔离 | 继承 `os.Environ()`，不用 `PI_CODING_AGENT_DIR`；下发全走 CLI flag | symlink `auth.json`+`models.json`+`settings.json` 到每-agent 目录 | 备选方案下自定义 provider/默认模型漏复制 → "No models available" 静默失败；OAuth refresh 回写共享文件 |
| B 指令通道 | `--append-system-prompt <0600 临时文件>`（固定简报 + agent 指令） | 写 `AGENTS.override.md` 到 worktree | 备选会遮蔽仓库 AGENTS.md；flag 值若等于已存在路径会被当文件读 |
| B skills 通道 | `--no-skills` + `--skill <dir>`（目录在 worktree 外） | 用户级 `~/.pi/agent/skills` 自动发现 | 后者不可控、与「受控下发」相悖 |
| B 上下文文件 | 定义为「agent 指令可附文件」，不单列；任务级资料留 v2 task 附件 | daemon 拷文件进 worktree 根 | 与仓库 AGENTS.md 冲突；worktree 一次性 |
| B MCP 通道 | v1 `--no-mcp`；v2 daemon 扩展 `-e` + `pi.registerMcpServer` | 写 `<agent-dir>/mcp.json` | 后者依赖被放弃的隔离目录；仓库 `.pi/mcp.json` 需 `--approve` 才生效，已否决 |
| C 存储 | server 库 agent 表加列 | daemon 本地文件 | 本地文件在多 runtime 下需第二套同步；与 `runtime_id` 可空绑定冲突 |
| C 下发 | 扩展 `ClaimedTask`（instruction 文本 + skill/mcp 列表 JSON，skill 内容不进协议） | `GET /api/daemon/agents/<id>/config` + ETag | 后者多一次往返、需定义取不到配置时 fail/重试语义 |
| C 热更新 | v1 = 新任务生效（pi 运行期无改 prompt/资源命令） | 重启 pi 热更新 | 重启 = 杀运行中任务，不可接受 |
| D 优先级 | prompt(user) > `--append-system-prompt`(简报, agent 指令) > 仓库 AGENTS.md(project_context) > 默认 preamble；删 `ensureAgentsFile` | 保留写文件，改写 `AGENTS.override.md` | 现状：仓库有 AGENTS.md 时简报完全丢失，且 prompt 重复一份 |
| E 信任 | 固定 `--no-approve` | 省略 flag 依赖 `defaultProjectTrust` | 省略时用户 settings `always` 会静默放行仓库 `.pi/*` 任意命令 |
| F MCP 边界 | 见 F 六条（agent 定义、`${VAR}` 引凭据、`mcp_enabled` 默认 false、daemon 日志记加载列表、失败不阻塞） | 明文存库 + 专门审计表 | 单人 v1 过重；但 PRD 必须写明明文可见范围 |
| G 范围 | v1：指令 + 简报修复 + `--no-skills/--no-approve/--no-mcp` + PATCH API；v1.5：skills(local-path)；v2：MCP + task 附件 | v1 一并做 skills | skills 需来源/物化/清理三件事，拖慢 v1；UI 归 C，B 以 CLI/HTTP 先验收 |
