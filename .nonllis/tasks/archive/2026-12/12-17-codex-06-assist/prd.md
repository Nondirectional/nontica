# Codex 6/7 · Codex 技能目录、会话标题与后续建议

[父任务](../../../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../../../12-17-codex-runtime/design.md)

## Goal

为 Codex 提供技能选择、自动标题和后续提问建议，保持主任务结果与辅助调用相互独立。

## Requirements

- R1 使用目标引擎的原生目录，按 workspace、Agent、项目、引擎和 runtime 隔离缓存。Codex 使用 skills/list，选中的技能必须实际随对应输入发出，不套用 Pi 的斜杠文本协议。
- R2 工作区工具模型可区分引擎，原 Pi 值保留。Codex 标题遵守首轮和用户改名保护，后续建议沿用 Agent 开关和结果校验。无法解析或超时时保留原兜底。
- R3 辅助调用独立短生命周期，不复用主线程，不注入管理工具凭据、YOLO 或可执行工具。无法保证隔离时给出诊断并跳过该辅助调用，不改变任务终态。

现状依据见 internal/daemon/commands.go:164，internal/daemon/title.go:66-96，internal/daemon/followup.go:62-66、114-122，pkg/db/migrations/019_workspace_tool_model.up.sql:5，pkg/db/queries/runtime.sql:70。

## Acceptance Criteria

- [x] 同一项目切换引擎、切换工作区或重连后，不展示另一端的技能。手动刷新后可选择技能并从输入样本验证它被调用。
- [x] 仅 Codex 环境配置工具模型可生成首轮标题，用户改名不会被覆盖。后续建议可开关，空结果、错误输出和超时均可回退。
- [x] 辅助模型调用不包含 nontica 管理工具、主线程 ID 或长期凭据。失败不会触发主任务重试或终态 outbox。

## Plan

依赖阶段 2、3、5。使用阶段 4 的凭据隔离约定。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 6.1 | 模型配置兼容和目录缓存分区 | `make sqlc && go test -count=1 ./internal/handler ./internal/service` |
| 6.2 | 双端技能探测、上报与 stale 结果丢弃 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| 6.3 | 技能选择、输入映射与工作区切换 | `go test -count=1 ./internal/handler ./internal/uiws && pnpm -C desktop test` |
| 6.4 | 只读隔离的辅助调用与工具暴露检查 | `go test -race ./internal/agent ./internal/daemon` |
| 6.5 | 标题与建议的模型路由、回退验证 | `go test -race -count=1 ./internal/handler ./internal/daemon` |
| 6.6 | 桌面设置及实时验收 | `pnpm -C desktop test && pnpm -C desktop exec tsc --noEmit` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。

## 验收记录

- 在独立 PostgreSQL 数据库迁移至 025。验证空库降级、已有工具模型时拒绝降级、同会话技能重试与新输入并发领取、历史目录与旧 Pi 回报。
- 临时 HOME 与 CODEX_HOME 下运行真实 Codex 0.178.0、server、daemon 和本地模拟 Responses 服务。项目与无项目首次探测均能选取技能，模型请求包含技能正文。桌面通过组件、状态、WS 和托管进程测试，未手动操作 Electron。
- 主任务携带 10 个工具，标题、建议各 0 个，无认证头或主线程引用。带模拟密钥的提供方只收到主请求。阻塞首轮标题后改名、关闭建议并完成第二轮，恢复后首轮建议不含第二轮消息，手动标题不变。
- 仅支持无需认证的显式自定义 Responses 服务。仅有个人登录或隔离条件未知时跳过辅助生成。未使用个人凭据、远程付费服务或生产数据库。
