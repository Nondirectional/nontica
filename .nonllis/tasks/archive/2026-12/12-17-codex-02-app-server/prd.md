# Codex 2/7 · Codex App Server 单次执行与权限控制

[父任务](../../../12-17-codex-runtime/prd.md) · [本阶段设计](design.md) · [整体设计](../../../12-17-codex-runtime/design.md)

## Goal

在只安装 Codex 的 daemon 上运行独立任务，正确控制权限、流式消息及进程生命周期。

## Requirements

- R1 每次 Run 启动独立 codex app-server，通过 stdio 双向 RPC 初始化、请求、通知及错误分派。探测账号状态与分页模型，不能只用 model/list 推断登录状态。
- R2 沿用 cwd、Agent 指令、项目指令、简报、附件及实际使用的模型和推理强度。按模型能力处理图片。映射文字、工具、用量和错误，保持现有消息协议。
- R3 人工任务 YOLO，闲时任务工作区可写且不等审批。来源由服务端确定，恢复和重试重新应用。启动时不得使用全局绕过参数影响其他任务或辅助调用。
- R4 中断、等待确认、超时清理与终态 outbox 保持原有可靠性。不得因 App Server 接受了控制请求就认定已消费或已结束。

现状依据见 internal/agent/agent.go:93-202，internal/daemon/daemon.go:1308、1386，internal/protocol/messages.go:296-364。协议依据见父设计。

## Acceptance Criteria

- [x] 模拟协议覆盖乱序响应、未知反向请求、超长输出、EOF、取消竞态、超时及单次终态。模型目录可读但无账号时能给出独立诊断。
- [x] 同机两任务，取消一项仅结束目标进程组。文本增量和最终回复不重复，插话只能投给该轮，处理失败可见。
- [x] 录制模拟请求核对人工、自动与未知来源策略。自动恢复人工线程后也不继承 YOLO。无真实凭据的测试不调用付费模型。

## Plan

依赖阶段 1 的注册和执行接口。 下列每片预计 30–45 分钟，单片上限 45 分钟。涉及 DB 时先导出指向已迁移独立测试库的 `TEST_DATABASE_URL`，用 `-v` 核实相关用例实际通过，跳过不算通过。

| 分片 | 工作与验收重点 | 验证命令 |
|---|---|---|
| 2.1 | stdio 生命周期、握手、请求 ID 和 reader | `go test -race ./internal/agent` |
| 2.2 | 模型分页、认证状态与运行时探针 | `go test -race ./internal/daemon` |
| 2.3 | 任务输入、附件、指令、策略映射 | `go test -race ./internal/agent ./internal/daemon` |
| 2.4 | 事件增量、工具聚合、结果和用量 | `go test -race ./internal/agent` |
| 2.5 | 插话和中断确认、EOF、超时及进程回收 | `go test -race ./internal/agent` |
| 2.6 | 接入 daemon 终态与并行任务测试 | `go test -race ./internal/agent ./internal/daemon` |

阶段交付须检查上面的可观察行为，记录验证结果并完成独立评审。阶段范围及兼容边界遵循父 PRD。
