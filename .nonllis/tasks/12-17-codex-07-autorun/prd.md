# Codex 7/7 · 闲时自动推进、混合运行回归与发布验收

[父任务](../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../12-17-codex-runtime/design.md)

## Goal

在不扩大无人值守执行权限的前提下开放 Codex 自动推进，完成 Pi 与 Codex 共存验收。

## Requirements

- R1 复用工作区时区、忙闲区间、Issue 选择和并发预算。闲时 Codex 任务工作区可写，不等待人工。当前任务来源优先于旧 Thread 和本机默认值。
- R2 验证 MCP 派生、重复评论、插话、重试、孤儿恢复和终态重放不丢失约束。无法执行同等限制的目标拒绝接收自动委派，拒绝原因可观察。
- R3 按服务端、daemon、客户端顺序验证旧协议与混合运行。提供显式配置、凭据、YOLO 风险、迁移、恢复及回退文档。

现状依据见 internal/handler/autorun.go:249-287，internal/handler/comment.go:243-269、381，pkg/db/queries/task.sql:186-204，internal/middleware/human_auth.go:8，internal/daemon/daemon.go:796-829。

## Acceptance Criteria

- [x] 自动任务只有在启用窗口且有预算时入队。手工接续、自动接续同一 Issue 时验证两种策略不互相污染，拒绝或中断可收敛。
- [x] 自动派生任务和重试保持自动策略与预算，不能借高权限队列合并、插话、换引擎或 MCP 将操作升级为人工执行。
- [x] 旧 Pi 协议、纯 Codex、双引擎、原机离线、重启与降级均有证据。独立测试库未跳过关键测试，前后端检查、文档和独立评审完成。

## Plan

依赖阶段 1–6。阶段 2 和 4 先验证权限策略，本阶段才开放 Codex 闲时调度。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 7.1 | 闲时筛选、预算和能力校验 | `go test -v -count=1 ./internal/handler ./cmd/server` |
| 7.2 | 验证跨引擎委派、重试、合并与插话负例 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| 7.3 | 模拟机器失联、重启、终态重放与混合版本 | `go test -race -count=1 -v ./internal/service ./internal/handler` |
| 7.4 | 隔离环境的真实 CLI 冒烟与回退手册 | `codex --version && pi --version && make build-cli && ./bin/nontica runtime list` |
| 7.5 | 全量后端回归，核对数据库用例 | `go build ./... && go vet ./... && golangci-lint run ./... && go test -race -count=1 -v ./...` |
| 7.6 | 桌面验收、打包及交付证据 | `pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test && pnpm -C desktop build` |

7.4 的版本和运行时列表检查只验证前置条件。用隔离账号和临时项目，在同一测试 Issue 上依次发人工消息、重启 daemon、由闲时时段触发自动轮次，核验原 Thread、两次实际策略和工具可见性。再让另一台机器上线，检查原机离线时队列等待，恢复后只执行一次。分别保存脱敏终态、执行机及工具结果。纯 Codex 场景须在没有 Pi 可执行文件的环境中另测。只完成模拟测试时明确标出未验证的实机部分。

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。

## 验收记录 · 2026-12-18

### 7.1–7.3 调度、委派和恢复

- 在迁移至 026 的独立 PostgreSQL 上执行。时区、跨日窗口、等待预算锁后重新读时、并发争抢最后一个名额分别由 `TestIsIdleAt`、`TestAutoWindowCheckedAfterBudgetLock`、`TestAutoAdmissionSerializesAcrossIssues` 验证。普通调度、MCP 委派和失败重试共用工作区预算。
- `TestCodexAutoDelegation` 验证同项目、同默认 Agent、已选择自动推进、开放且无活跃任务的目标才能接收独立自动任务。覆盖伪造来源、合并、插话、预算不足、Pi 历史和 Nino 切换。委派正文带 Agent 作者和来源任务，后续调度不能重用该正文作为成员输入。
- `TestDaemonProviderNegotiation` 用旧注册体核对 Pi 默认引擎。`TestDaemonConfigKeepsHumanAndDaemonTokensSeparate`、`TestCredentialDowngradeBlocksExistingCodexInput` 和 `TestCodexAutoDowngradeCannotClaim` 覆盖旧凭据、降级与拒绝领取。旧协议验证使用测试请求，没有另装旧版客户端。
- `TestCodexQueuedAutoOwnsFirstClaimBeforeManualComment` 防止旧机器先抢走同一代会话。`TestCodexCatalogAndSkillDispatch` 验证孤儿恢复期间人工技能和自动重试能依次执行。`TestCodexAutoStopsAfterTerminal` 和终态重放测试覆盖撤销、取消和失败。Codex 自动轮次没有重试子任务时，失败或取消会撤销该 Issue 的自动推进，避免下一次 tick 重放。
- 上下文逐级拒绝目录链接，原子替换文件，核对图片身份与字节。覆盖目录内外的重定向、硬链接、任务清理与错误附件降级。

### 7.4 真实进程与本地模拟模型

在同一台 macOS 机器上启动隔离的 server、两套 daemon 身份和临时项目。使用 Codex CLI 0.178.0 与 Pi 1.10.0。最终演练使用空白 HOME、独立配置、临时双凭据和回环模型端点。A 的 PATH 不含 Pi，`nontica runtime list` 成功并显示 Codex。B 同时注册 Codex `dc93d85c` 和 Pi `e1a9a282`。ID 仅保留前八位。

| 顺序 | 任务 | 运行时 | 实际策略 | 终态 |
|---|---|---|---|---|
| 人工发言 | e18a5fc4 | A · 13b70a98 | never / dangerFullAccess | completed |
| 闲时自动 | e1a65331 | A · 13b70a98 | never / workspaceWrite | completed |
| 人工接续 | cfd0d5d8 | A · 13b70a98 | never / dangerFullAccess | completed |
| 关闭调度，B 改为仅 Pi 后运行独立任务 | 43a633d4 | B · e1a9a282 | Pi 本地模拟模型返回 pong | completed |

- 第一轮后停止 A，B 在线。启用上海时区、预算 1，等待真实调度 tick。自动任务在 A 离线时保持 queued，B 未接管。A 恢复后只执行一次。三轮共用会话 a8bd0423 第 1 代，协议跟踪的 Thread ID 相同，每轮 attempt 均为 1，回环端点共收到三次 Codex 请求。
- 自动轮次的 `networkAccess=false`、`writableRoots=[]`、两项临时目录排除均为 true。恢复人工后网页搜索重新可见。各轮使用正在运行的任务身份直接核对服务端 MCP 目录与调用。人工有三个工具，自动只有查询 API 和受限委派。各轮 `list_projects` 成功，自动 `create_agent` 返回工具错误。未声称模型自主选择或调用了工具。
- `TestCodexPersistentLocalIntegration` 可重复验证三轮恢复和外部 MCP 拒绝。后者未发出第四个模型请求。缺失或 null 的可写目录列表在提交前失败。未以破坏性命令测试沙箱。
- 026 在自动任务活动时拒绝降级，排空后的临时库成功 down 再 up。回退保留会话及服务端数据，具体步骤见 README 的「启用闲时 Codex」和「回退」。
- 早期探索未能确认所有请求都只到回环服务，不能排除接触个人网关，已停止且不计为验收证据。最终验收未使用生产库，未验证远程付费模型、跨物理主机网络或手动操作 Electron。

### 7.5–7.6 回归与构建

- `go build ./...`、`go vet ./...`、darwin 与 windows 的 `CGO_ENABLED=0 go vet ./cmd/nontica`、`git diff --check` 通过。`sqlc generate` 再生成前后校验和一致。
- `NONTICA_CODEX_INTEGRATION=1 go test -race -p 1 -count=1 -v ./...` 通过 13 个包、692 个顶层用例。数据库相关用例零跳过。唯一另行启用的 `TestPiExecuteIntegration` 通过真实 Pi 与隔离回环服务验证。
- `golangci-lint run ./...` 为 0。初次检查有 13 条存量报告。为通过发布检查，对 Pi 扩展落盘与相关测试做局部变量更名，消除变量遮蔽，并用 `strings.Contains` 等价表达一处测试断言。
- `make build-desktop`、桌面 `tsc --noEmit`、Vitest 1193 项和独立托管进程集成套件 9 项均通过。`pnpm -C desktop build` 生成 main 和 preload 的 `.cjs` 及 renderer 产物。未制作签名安装包或部署生产环境。
