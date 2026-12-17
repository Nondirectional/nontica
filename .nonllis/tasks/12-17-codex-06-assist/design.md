# Codex 6/7 · Codex 技能目录、会话标题与后续建议 设计

[阶段需求](prd.md) · [共用契约](../12-17-codex-runtime/design.md)

## 模块边界与取舍

原 Pi 命令目录继续使用原有语义。Codex 技能条目带引擎和来源，使用执行机重新核验后的技能引用。技能选择按支持的输入类型传输。工作区工具模型按引擎保存，旧 selector 归 Pi。

## 数据流与接口

刷新请求 → daemon 在有效 cwd 探测 → 校验来源后缓存和 WS 推送 → 选择后随任务发送。完成事件另行触发独立的标题或建议请求，按原先结果校验、限时和可丢失上报规则处理。

## 兼容和回退

停用 Codex 辅助调用并清除对应目录缓存，保留用户标题、历史建议和 Pi 原有工具模型。

## 验证

- 同一项目切换引擎、切换工作区或重连后，不展示另一端的技能。手动刷新后可选择技能并从输入样本验证它被调用。
- 仅 Codex 环境配置工具模型可生成首轮标题，用户改名不会被覆盖。后续建议可开关，空结果、错误输出和超时均可回退。
- 辅助模型调用不包含 nontica 管理工具、主线程 ID 或长期凭据。失败不会触发主任务重试或终态 outbox。

验证命令和分片见 [阶段计划](prd.md#plan)。现状依据见 internal/daemon/commands.go:164，internal/daemon/title.go:66-96，internal/daemon/followup.go:62-66、114-122，pkg/db/migrations/019_workspace_tool_model.up.sql:5，pkg/db/queries/runtime.sql:70。
