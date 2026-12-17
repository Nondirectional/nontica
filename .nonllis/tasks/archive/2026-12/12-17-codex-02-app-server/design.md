# Codex 2/7 · Codex App Server 单次执行与权限控制 设计

[阶段需求](prd.md) · [共用契约](../../../12-17-codex-runtime/design.md)

## 模块边界与取舍

实现独立 RPC 客户端和 Backend，复用 Session 的消息、结果与控制接口。RPC reader 只解码和派发，HTTP 上报不能阻塞它。按请求 ID 区分响应，按 threadId、turnId 和 itemId 关联事件。

## 数据流与接口

initialize → initialized → thread/start 或 resume → turn/start → item 事件 → turn/completed → 清理 → outbox。steer 携带 expectedTurnId，interrupt 携带 turnId。根据终态、取消意图及清理结果确定报告。反向请求必须有界回应。

## 兼容和回退

停止新 Codex Run，排空并清理已有进程，保留会话引用和未送达终态。Pi Backend 可独立运行。

## 验证

- 模拟协议覆盖乱序响应、未知反向请求、超长输出、EOF、取消竞态、超时及单次终态。模型目录可读但无账号时能给出独立诊断。
- 同机两任务，取消一项仅结束目标进程组。文本增量和最终回复不重复，插话只能投给该轮，处理失败可见。
- 录制模拟请求核对人工、自动与未知来源策略。自动恢复人工线程后也不继承 YOLO。无真实凭据的测试不调用付费模型。

验证命令和分片见 [阶段计划](prd.md#plan)。现状依据见 internal/agent/agent.go:93-202，internal/daemon/daemon.go:1308、1386，internal/protocol/messages.go:296-364。协议依据见父设计。
