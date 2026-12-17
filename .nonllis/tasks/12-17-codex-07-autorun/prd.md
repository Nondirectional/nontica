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

- [ ] 自动任务只有在启用窗口且有预算时入队。手工接续、自动接续同一 Issue 时验证两种策略不互相污染，拒绝或中断可收敛。
- [ ] 自动派生任务和重试保持自动策略与预算，不能借高权限队列合并、插话、换引擎或 MCP 将操作升级为人工执行。
- [ ] 旧 Pi 协议、纯 Codex、双引擎、原机离线、重启与降级均有证据。独立测试库未跳过关键测试，前后端检查、文档和独立评审完成。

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
