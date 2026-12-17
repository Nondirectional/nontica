# Codex 3/7 · 会话恢复、Nino 切换与历史兼容

[父任务](../../../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../../../12-17-codex-runtime/design.md)

## Goal

切换 Nino 或重启 daemon 后仍能在正确的机器和引擎上继续原有会话。

## Requirements

- R1 新旧工作区可选择 Nino 引擎。新会话使用新设置，历史对话、已有 Issue × Agent 会话、排队任务与重试保留原引擎和兼容配置。保留普通 Agent 引擎不可变约束。
- R2 会话维度为 conversation 或 Issue × Agent。保存引擎、运行时、恢复引用及代际。Pi 保留 JSONL 校验。Codex Thread 跨进程续接，首次建立后绑定原机。
- R3 离线维持排队并展示具体原因。历史确实丢失时明确失败并提供手动新开，保留原历史。没有持久化轮次的空线程与已有历史分别处理。

现状依据见 internal/handler/nino.go:48，internal/handler/daemon.go:428-440、480-515，internal/daemon/daemon.go:1664，internal/handler/comment.go:243-250、481。

## Acceptance Criteria

- [x] Nino 从 Pi 切至 Codex 再切回，在途任务不受影响。原对话保持 Pi，新对话使用 Codex。模型和绑定不会从另一引擎串入。
- [x] 两台机器先后在线时，已有 Codex 会话只在原机恢复。不同 Agent 的 Issue 线程不互串。无旧机器证据时不伪造归属。
- [x] 模拟终态重放、迟到事件和手动重开，旧代际无法覆盖新引用。丢失已确认历史不自动换机或静默新建。

## Plan

依赖阶段 1 和 2。交付会话、重新开始和 Nino 设置的服务端接口。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 3.1 | 会话归属、代际、历史回填迁移 | `make sqlc && go test -count=1 ./internal/handler ./internal/service` |
| 3.2 | Nino 选择、旧对话配置和任务快照 | `go test -race -count=1 ./internal/handler` |
| 3.3 | 原机调度、离线原因、重试和并发锁 | `go test -race -count=1 -v ./internal/service ./internal/handler` |
| 3.4 | 线程落盘确认、失败及中断续接、幂等上报 | `go test -race ./internal/agent ./internal/daemon` |
| 3.5 | 手动重开接口、迟到报告与历史回放测试 | `go test -race -count=1 ./internal/handler` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。
