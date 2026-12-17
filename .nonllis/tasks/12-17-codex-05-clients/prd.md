# Codex 5/7 · 桌面端、CLI 与 API 的运行时体验

[父任务](../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../12-17-codex-runtime/design.md)

## Goal

从 Desktop、CLI 和 API 配置及使用两种引擎，用户能识别实际执行环境、权限和阻塞原因。

## Requirements

- R1 桌面托管 daemon 和独立 daemon 使用一致的显式启用规则，保留旧配置。Agent 先选引擎，再选择同引擎机器、模型和支持的推理强度。模型可留空以继承运行时默认值。
- R2 CLI 创建 Agent、查看运行时、配置 Nino、重新开始会话与 API、桌面功能一致。所有入口显示历史会话的实际引擎。展示 YOLO 执行机权限、自动任务策略和离线原因。
- R3 保持桌面 REST 写入与 WS 增量回放约定，补齐模型清空、工具记录、附件、错误、取消和插话的跨层契约。

现状依据见 desktop/src/main/supervisor.ts:74，desktop/src/main/config-merge.ts:39，desktop/src/renderer/src/features/agents/AgentForm.tsx:141，desktop/src/renderer/src/features/agents/model-options.ts:58，internal/protocol/messages.go:167。

## Acceptance Criteria

- [ ] 纯 Codex、仅 Pi、同机双引擎三种配置可用，旧版设置不丢失。同名模型不会跨引擎混选。自定义模型和推理强度不兼容有明确错误。
- [ ] CLI 和桌面分别创建普通 Agent、切换 Nino、发送带附件消息、插话和取消。历史缺失可以显式重开，队列等待能看到原机。
- [ ] WS 断线恢复、切换工作区、实时清空模型列表不会残留旧选项或重复事件。旧客户端省略新字段不意外变更引擎。

## Plan

依赖阶段 1–3 的服务端契约。与阶段 4 可并行开发，联调共用工具时二者都需就绪。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 5.1 | API、CLI 创建、列表及 Nino 设置 | `go test ./cmd/nontica/... ./internal/...` |
| 5.2 | CLI 手动重开、离线提示及接口集成 | `go test -count=1 ./cmd/nontica ./internal/handler` |
| 5.3 | 托管配置、主进程和设置页 | `pnpm -C desktop exec tsc --noEmit` |
| 5.4 | 模型筛选、表单校验和历史引擎展示 | `pnpm -C desktop test && pnpm -C desktop exec tsc --noEmit` |
| 5.5 | WS 镜像、事件回放、权限状态与重开操作 | `go test -count=1 ./internal/handler ./internal/uiws && pnpm -C desktop test` |
| 5.6 | 构建桌面与跨平台 CLI 检查 | `pnpm -C desktop build && CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。
