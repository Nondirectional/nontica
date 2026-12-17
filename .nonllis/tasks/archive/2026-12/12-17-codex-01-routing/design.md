# Codex 1/7 · 多运行时注册、模型隔离与任务调度 设计

[阶段需求](prd.md) · [共用契约](../../../12-17-codex-runtime/design.md)

## 模块边界与取舍

引擎枚举 pi / codex 与模型 id 独立。新增字段先由 server 兼容读取，旧请求缺省 pi。路由使用 task 的有效引擎，绑定 runtime 必须同时匹配这个引擎。数据库对旧行回填 Pi，并为后续会话归属留出独立字段。

## 数据流与接口

配置 → 每个引擎独立 probe → 注册 (daemon_id, provider) → runtime_id 索引的模型缓存和心跳 → 共用 slot 池 → claim 事务 → 对应 Backend。按 runtime 轮转，避免单个忙引擎耗尽领取机会。Codex 真实可用性由阶段 2 接通，未具备能力不接生产任务。

## 实施细节

- Codex 在入队时保存任务覆盖或 Agent 默认模型。两者都未指定时保留空值，让后端选择。领取、重试、组装响应都使用这份快照。Pi 的模型解析保持不变。
- 注册和领取分别要求 `codex-app-server-v1`。只有收到当前模型列表的 HTTP 心跳确认后，Codex 才参与轮转。若领取途中目录改变，启动前复核失败走既有 `runtime_recovery` 重试预算。
- 非空模型列表表示替换，省略列表表示未变，显式清空以 `models_changed: true` 标记。WebSocket 保持订阅全部在线运行时，方便在暂停领取时处理在途任务的取消。

## 兼容和回退

暂停 Codex 领取，排空在途任务后保留新增列，继续以旧 Pi 配置运行。数据库已有 Codex 数据时不可直接降级到只接受 Pi 的约束。

## 验证

- 旧请求和存量行按 Pi 处理，拒绝未知类型和错误绑定。旧端无法领取 Codex。配置仅 Codex 时不等待 Pi。
- 两个引擎各有模型变化，丢失一个心跳后不会错发或丢失另一个列表。并发领取与重试不串引擎，总运行数不超 daemon 槽位。
- 新服务端接旧 Pi daemon 可用。旧服务端不支持 Codex 时有明确诊断且不破坏 Pi 注册。

验证命令和分片见 [阶段计划](prd.md#plan)。现状依据见 pkg/db/migrations/001_init.up.sql:16、35，pkg/db/queries/task.sql:72-114、186-204，internal/handler/daemon.go:39-48，internal/daemon/daemon.go:204、287、486、591。
