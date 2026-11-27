# pi 能力解锁：agent 指令 / skills / 上下文文件 / MCP 下发

## Goal

让 nontica 的 agent 不再是「裸 pi」：每个 agent 可以配置**指令（system prompt）**、**skills**、**上下文文件**与 **MCP server**，由 daemon 在任务执行时下发到 pi 进程，使同一个 agent 在不同任务中具备稳定的行为约束与可复用的能力包。

用户价值：当前 agent 只有 model + thinking_level 两个可配项，任何行为要求都必须写进每个任务的 prompt；无法表达「这个 agent 专门做 X，遵守 Y 规范，会用 Z 工具」。

## Background（已确认事实）

- agent 表（`pkg/db/migrations/001_init.up.sql:13-22`）只有 `name / provider / model / thinking_level / runtime_id / max_concurrent_tasks`；`UpdateAgent` SQL（`pkg/db/queries/agent.sql:18-25`）已存在但全仓库无调用方。
- claim 响应 `ClaimedTask`（`internal/protocol/messages.go:150-161`）只带合并后的 model / thinking_level，不带 agent 行。
- pi 启动参数硬编码 `--mode rpc --session <path> --no-extensions [--model] [--thinking]`（`internal/agent/pi.go:106-134`）；子进程 `cmd.Env = os.Environ()`（`internal/agent/pi.go:211`）。
- **现存缺陷**：`internal/execenv/prepare.go:130-144` 的 `ensureAgentsFile` 在 worktree 已有 `AGENTS.md` 时 `return nil`，任务简报完全不进上下文；且简报内嵌完整 prompt，而 prompt 又作为 user message 发送（双份）。非 git 目录场景不写简报。
- pi v1.6.1（取证见 `research/pi-capabilities.md`）：
  - `--system-prompt` 是**整体替换**默认 prompt；`--append-system-prompt <text|file>` 是追加、可重复，装配在 system prompt 最末（`dist/core/system-prompt.js:70-109`）。
  - flag 值若恰好等于一个已存在的路径会被当文件读（`resolvePromptInput`）。
  - AGENTS.md / CLAUDE.md 从 agent 目录 + cwd 及全部祖先发现，**不受信任门控**。
  - RPC 运行期命令（prompt / steer / set_model / …）中**没有**改 system prompt / 加载 skill / 增删 MCP 的命令；这些只能在进程启动时定型。
  - 凭据路径随 `PI_CODING_AGENT_DIR` 变、无回退（`dist/config.js:510-516`）；本机真实凭据是 `~/.pi/agent/models.json` 的自定义 provider，不是 `auth.json`。
  - 省略 `--approve/--no-approve` 时，用户 settings 的 `defaultProjectTrust=always` 会让仓库自带 `.pi/*` 静默生效。
  - skills 启动时只注入 name / description / path，模型按需读全文；`--skill <path>` 可重复，且不受 `--no-skills` 影响。
  - MCP 配置在 `~/.pi/agent/mcp.json`（用户级）与 `<cwd>/.pi/mcp.json`（项目级，需信任）；后台连接、失败不阻塞启动；`--no-mcp` 禁用。

## Scope Decision（用户已确认，2026-11-27）

全部按推荐方案：

| 决策 | 结论 |
|---|---|
| Q1 skills / MCP 的 v1 范围 | v1 只做**指令** + 安全默认；skills / MCP 只建列、留接口，不实现加载 |
| Q2 「上下文文件」语义 | 不单列；定义为「agent 指令可附带引用的文件」，v1 不做 |
| Q3 桌面端 | 不做；CLI + HTTP 先行，agent 配置页归任务 C |

## Requirements

### R1 agent 指令（instruction）

- R1.1 agent 新增 `instruction` 字段（TEXT，可空）。语义为 system prompt 追加段，每个任务启动时注入 pi，对所有任务生效。
- R1.2 通过 `PATCH /api/agents/{id}` 可创建后修改；`POST /api/agents` 创建时可直接带 `instruction`。
- R1.3 CLI `nontica agent create --instruction <text>` 与 `nontica agent update <id> --instruction <text>`；支持 `--instruction-file <path>` 读文件。
- R1.4 daemon 在启动 pi 时把指令作为一个 `--append-system-prompt <file>` 传入，文件为 0600 的临时文件，任务结束清理。
- R1.5 指令为空时不传该 flag。

### R2 任务简报修复

- R2.1 删除 `ensureAgentsFile`：不再往 worktree 写 `AGENTS.md`。
- R2.2 任务简报（nontica 固定的几句话 + 任务 prompt）由 daemon 作为另一个 `--append-system-prompt <file>` 注入，排在 agent 指令**之前**。
- R2.3 简报对 git 与非 git 场景一视同仁。
- R2.4 用户 prompt 仍作为 user message 通过 RPC `prompt` 命令发送（不变）。

### R3 安全默认

- R3.1 pi 启动参数固定追加 `--no-approve`、`--no-skills`、`--no-mcp`。
- R3.2 三个 flag 不可通过 agent 配置关闭（v1）。

### R4 为 v2 预留的列

- R4.1 agent 表新增 `skills JSONB`（可空，默认 NULL）、`mcp JSONB`（可空）、`mcp_enabled BOOLEAN NOT NULL DEFAULT false`。
- R4.2 v1 的 API / CLI / claim 协议**不读写**这三列（不暴露），只为迁移一次到位。

### R5 协议与广播

- R5.1 `ClaimedTask` 新增 `agent_instruction string`（omitempty）。
- R5.2 `PATCH /api/agents/{id}` 成功后广播 `ui:agent`（与创建一致）。
- R5.3 `GET /api/agents` 与 `ui:agent` 载荷包含 `instruction`。

## Acceptance Criteria

- [x] AC1 迁移：`go run ./cmd/migrate` 在已有 001 的库上幂等应用 002；`agent` 表多出 `instruction / skills / mcp / mcp_enabled` 四列；`sqlc generate` 在 schema 包含 002 后成功。
- [x] AC2 API：`POST /api/agents` 接受 `instruction`；`PATCH /api/agents/{id}` 可单独修改 `instruction`、`model`、`thinking_level`、`runtime_id`、`max_concurrent_tasks`、`name` 中任意子集，未传字段保持不变；`GET /api/agents` 返回 `instruction`。
- [x] AC3 CLI：`nontica agent update <id> --instruction "..."` 成功；`--instruction-file` 读文件；`nontica agent list` 显示是否有指令（如 `INSTR` 列显示 `yes/-`）。
- [x] AC4 下发：agent 有指令时，pi argv 含 `--append-system-prompt <tmpfile>` 且 `--no-approve --no-skills --no-mcp` 三个 flag 均存在；指令为空时无 `--append-system-prompt`。
- [x] AC5 简报：worktree 内不再生成 `AGENTS.md`；非 git cwd 的任务也能收到简报。
- [x] AC6 临时文件：任务结束（成功 / 失败 / 取消）后临时 prompt 文件被删除。
- [x] AC7 广播：PATCH 成功后 WS 收到 `ui:agent`，载荷与 GET 返回一致。
- [x] AC8 回归：`go build ./... && go vet ./... && go test ./...` 全绿；现有 RPC 往返测试不破。

## Out of Scope

- skills 实际加载（`--skill`）、skill 来源与存储设计
- MCP 连接、凭据模型、审计日志
- 桌面端 agent 配置页（任务 C）
- 任务级附件 / 「上下文文件」上传
- 运行中任务热更新 agent 配置（pi 能力边界，新任务生效即可）
- `PI_CODING_AGENT_DIR` 隔离、per-task 凭据
- 工具白名单（`--tools` / `--exclude-tools`）

## Open Questions

无（三个产品决策已确认）。
