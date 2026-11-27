# pi 启动参数改为自动发现：--approve + 去掉 --no-skills

## Goal

daemon 启动 pi 时**一律信任工作目录**并放开了 skills 自动发现：用户级与仓库级的 skills 都能被 agent 用上，仓库自带的 `.pi/settings.json` / `prompts` / `SYSTEM.md` 随信任生效；`--no-extensions` / `--no-mcp` 保留，仓库 extensions 与 MCP 仍不加载。

用户价值：此前 nontica 派发的任务以 `--no-skills --no-approve` 启动 pi，用户在 `~/.pi/agent/skills/`、仓库 `.agents/skills/` 里配好的 skills 对任务一概不生效；现在「在 pi CLI 里能用的 skills，nontica 里也能用」。

## Background（已确认事实）

- 当前 argv（`internal/agent/pi.go:131`）：`--mode rpc --session <path> --no-extensions --no-approve --no-skills --no-mcp [--model] [--thinking] [--append-system-prompt ...]`；`TestPiArgs`（`internal/agent/pi_test.go`）固定断言这串顺序。
- pi v1.6.1 信任决策顺序（`dist/main.js:655-658`）：显式 `--approve/--no-approve` > `trustStore.get(cwd)`（交互模式留下的 `~/.pi/agent/trust.json`）> 仓库无受信资源则视为受信 > 否则 RPC 下不受信。
- 受信任门控的仓库资源（`docs/security.md:35-55`）：`.pi/settings.json`、`.pi/mcp.json`、`.pi/extensions|skills|prompts|themes`、`.pi/SYSTEM.md` / `APPEND_SYSTEM.md`、cwd 及祖先的 `.agents/skills`。
- skills 来源（`dist/core/resource-loader.js:441-443`）：`cliEnabledSkills`（settings 启用）+ `enabledSkills`（自动发现，受 `--no-skills` 控制）+ `additionalSkillPaths`（`--skill`，不受 `--no-skills` 影响）。
- `--no-extensions` / `--no-mcp` 与项目信任**各自独立**：`noExtensions` 直接从 extensionPaths 过滤（`resource-loader.js:426`），`--no-mcp` 是 `disabledBuiltinExtensions: ["mcp"]`（`main.js:697`），两者不因 `--approve` 而放开。
- 决策演变（2026-11-27 对话）：先质疑「为什么要 `--no-skills`」→ 认为「用户级应保留」→ 用户明确「仓库和用户级的都自动发现」→ 用户明确「一律信任」。这推翻了 `11-27-pi-capabilities/research/advice.md` A（继承真实环境但 skills 关掉）/ E（固定 `--no-approve`）两节的结论。

## Scope Decision（用户已确认，2026-11-27）

| 决策 | 结论 |
|---|---|
| 项目信任 | **一律 `--approve`**。不做 daemon 配置项、不做 `project_trust` 开关、不依赖 trust store |
| skills 自动发现 | 去掉 `--no-skills`。用户级 `~/.pi/agent/skills/`、`~/.agents/skills/` 与仓库级 `.pi/skills`、`.agents/skills` 全部生效 |
| extensions / MCP | `--no-extensions --no-mcp` **保留**。本任务不放开仓库 `.pi/extensions`（pi 进程内执行 JS）与 `.pi/mcp.json`（任意命令）；MCP 下发仍是 v2 议题 |
| server 配置 skills 下发 | **从 v1.5 移除**。自动发现之后 `--skill <dir>` 只剩「跨 daemon 机一致」一个价值，当前单机不需要；agent 表 `skills` 列继续闲置 |

## Requirements

- R1 `buildPiArgs` 固定输出 `--approve`，不再输出 `--no-skills` 与 `--no-approve`；`--no-extensions` / `--no-mcp` 保留；其余顺序（`--mode rpc` → session → 四个开关 → `--model` → `--thinking` → `--append-system-prompt` → `ExtraArgs`）不变。
- R2 `ExecOptions` 不新增配置项；`--approve` 与 v1 的 `--no-*` 一样不可通过 agent / daemon 配置关闭。
- R3 更新 `TestPiArgs` 两处期望值与 `internal/agent/pi.go` 顶部 flag 注释。
- R4 更新 `README.md` 架构段的 pi 启动参数说明，并在「已知限制（首期）」里把「daemon 固定以 `--no-skills --no-mcp` 启动 pi … skills 下发待后续版本」改写为：skills 自动发现已生效、`--approve` 的含义与副作用、extensions / MCP 仍关。
- R5 更新 `.trellis/spec/backend/quality-guidelines.md:95` 的 `buildPiArgs` 条目：新顺序、`--approve` 的理由（一律信任）、保留 `--no-extensions --no-mcp` 的理由。
- R6 在 `11-27-pi-capabilities/research/advice.md` E 节顶部加修订注记：结论已被本任务推翻，指向本 PRD。

## Acceptance Criteria

- [x] AC1 argv：`buildPiArgs` 输出含 `--approve`，不含 `--no-skills`、`--no-approve`；`--no-extensions`、`--no-mcp` 仍在；`TestPiArgs` 通过。
- [~] AC2 行为（真机）：在 `~/.pi/agent/skills/` 放一个含 `SKILL.md` 的测试 skill，用一个 `.agents/skills/` 里也放了 skill 的 git 仓库作为 `cwd` 提交任务，pi 的 system prompt / 消息流中能看到两处 skill 都被列出；同一仓库 `.pi/mcp.json` 里声明一个不存在的命令，任务启动不报 MCP 连接错误。
  - 2026-11-27 实测：用一次性 git 仓库（`.agents/skills/nontica-probe-repo/SKILL.md` + `.pi/mcp.json` 声明 `/nonexistent/nontica-probe-mcp`）+ `PI_CODING_AGENT_DIR` 指向只含 `skills/nontica-probe-user` 的临时 agent 目录，以 nontica 的 argv `pi --mode rpc --no-session --no-extensions --approve --no-mcp` 启动：system prompt `<available_skills>` 列出 `nontica-probe-repo`、`nontica-probe-user`（另有 `~/.agents/skills` 的 `archify`、`autoglm-browser-agent`，证明 `~/.agents/skills` 不受 `PI_CODING_AGENT_DIR` 影响、同样自动发现）；stderr 为空，无 MCP 连接错误。**模型回复未取到**：隔离 agent 目录下默认模型 `openai/gpt-6.2-sol` 的 API key 无效（`OpenAI API error (401) … invalid_api_key`），RPC 流在 `turn_start` 后即结束、无 error 事件——与 journal-1.md:329 记录的「真 pi 在隔离 HOME 下报 provider_auth」同一现象，属测试环境限制，不影响 skill 发现与 MCP 隔离两项结论。
- [x] AC3 文档：README、backend spec、advice.md 注记三处与 R4–R6 一致；`grep -rn "no-skills\|no-approve" --include=*.go --include=*.md .` 仅剩 advice.md 的历史记录与 PRD 背景。
- [x] AC4 回归：`go build ./... && go vet ./... && go test ./... && make lint` 全绿。

## Out of Scope

- 仓库 `.pi/extensions` / MCP 的放开（另一个决定，风险级别不同）。
- `--skill <dir>` server 配置下发（已从 v1.5 移除）。
- daemon 级 `project_trust` 配置项。
- 任何 UI 改动。
