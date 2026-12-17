# Codex 1/7 · 多运行时注册、模型隔离与任务调度

[父任务](../../../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../../../12-17-codex-runtime/design.md)

## Goal

同一 daemon 可按配置承载多个引擎，确保任务由正确的执行端领取。

## Requirements

- R1 配置可显式选择 pi、codex 或二者。旧配置只开启 Pi。工具缺失仅影响对应引擎，禁止自动启用碰巧安装的 CLI。
- R2 扩展 Agent 和 runtime 注册契约，区分执行引擎和模型供应商。普通 Agent 创建后引擎不可改。快照记录入队时的有效引擎，重试继承。先在测试中接入模拟后端。
- R3 注册、模型探测、待上报版本、心跳和失效按 runtime 分离。按任务引擎、绑定、在线状态和能力过滤，保留总并发与原有 CAS。

现状依据见 pkg/db/migrations/001_init.up.sql:16、35，pkg/db/queries/task.sql:72-114、186-204，internal/handler/daemon.go:39-48，internal/daemon/daemon.go:204、287、486、591。

## Acceptance Criteria

- [x] 阶段 7 开放前，调度器跳过目标为 Codex 的闲时自动任务，不占用预算，不影响 Pi。旧 daemon 不支持的新能力不能仅按版本号推断。

- [x] 旧请求和存量行按 Pi 处理，拒绝未知类型和错误绑定。旧端无法领取 Codex。配置仅 Codex 时不等待 Pi。
- [x] 两个引擎各有模型变化，丢失一个心跳后不会错发或丢失另一个列表。并发领取与重试不串引擎，总运行数不超 daemon 槽位。
- [x] 新服务端接旧 Pi daemon 可用。旧服务端不支持 Codex 时有明确诊断且不破坏 Pi 注册。

## Plan

本阶段无前置任务，为后续阶段确定路由契约。下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 1.1 | 迁移、回填、sqlc 生成，校验旧行 | `make sqlc && go test -count=1 ./internal/handler ./internal/service` |
| 1.2 | Agent 创建、绑定校验与注册白名单 | `go test -race -count=1 ./internal/handler` |
| 1.3 | 入队、重试及 claim 匹配，验证并发和缺字段 | `go test -race -count=1 -v ./internal/service ./internal/handler` |
| 1.4 | daemon 配置、按引擎注入 Backend 与独立启停 | `go test -race ./internal/daemon` |
| 1.5 | 心跳、模型分区、共享槽位与混合版本测试 | `go test -race ./internal/daemon` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。


## 验收记录

2026-12-17，五个分片均通过。迁移 022 的存量任务升级为 Pi，纯 Pi 可回滚，存在 Codex 任务历史、Agent 或 runtime 时分别拒绝回滚。旧版与新版 daemon / server 二进制双向组合测试均完成模拟 Pi 任务。旧 daemon 未领取更高优先级的 Codex 任务。

全仓竞态测试 399 个顶层用例通过，只有可选的真实 Pi 集成测试跳过。全量 lint 与原分支 13 项相同，增量为零。两位独立评审复审通过。Codex 仅在测试中注入模拟后端，真实执行见 P2。
