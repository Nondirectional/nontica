# Codex 5/7 · 桌面端、CLI 与 API 的运行时体验 设计

[阶段需求](prd.md) · [共用契约](../../../12-17-codex-runtime/design.md)

## 模块边界与取舍

Go DTO 与 shared/protocol.ts 同步。运行时标签区分设备和引擎。引擎来自服务端有效配置，表单只提供明确选择，不能通过拼接 Pi 模型前缀推断 Codex 模型。拟提供 agent create --provider、runtime list、Nino 设置和会话重开入口。

## 数据流与接口

配置 → daemon 注册 → REST/WS 运行时和模型 → Agent 表单 → 服务端校验 → 入队快照 → 实际运行时与权限展示。重新连接以快照和序号恢复，不添加桌面轮询。

## 兼容和回退

关闭新建 Codex 入口，保留历史查询和旧 Pi 配置，继续提供已有任务的查看、取消和重试诊断。

## 验证

- 纯 Codex、仅 Pi、同机双引擎三种配置可用，旧版设置不丢失。同名模型不会跨引擎混选。自定义模型和推理强度不兼容有明确错误。
- CLI 和桌面分别创建普通 Agent、切换 Nino、发送带附件消息、插话和取消。历史缺失可以显式重开，队列等待能看到原机。
- WS 断线恢复、切换工作区、实时清空模型列表不会残留旧选项或重复事件。旧客户端省略新字段不意外变更引擎。

验证命令和分片见 [阶段计划](prd.md#plan)。现状依据见 desktop/src/main/supervisor.ts:74，desktop/src/main/config-merge.ts:39，desktop/src/renderer/src/features/agents/AgentForm.tsx:141，desktop/src/renderer/src/features/agents/model-options.ts:58，internal/protocol/messages.go:167。
