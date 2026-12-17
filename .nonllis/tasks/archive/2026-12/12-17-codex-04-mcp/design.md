# Codex 4/7 · Pi 与 Codex 共用 nontica MCP Server 设计

[阶段需求](prd.md) · [共用契约](../../../12-17-codex-runtime/design.md)

## 模块边界与取舍

共用服务实现和工具定义，每次运行独立启动实例，避免不同任务共享可变身份。拟用 nontica mcp 子命令，复用现有 Go 业务逻辑与受控接口。先用当前 Pi 工具冻结兼容样本，再逐项替换。

## 数据流与接口

daemon 建立限于本次 Run 的授权 → Pi 注册适配或 Codex 进程级临时配置 → MCP tools/list 与 tools/call → 校验服务端任务归属 → 调用对应业务操作。服务端派生目标 workspace 及触发来源。自动来源不得借其他 Agent、合并评论或直接 API 变成人工动作。

## 兼容和回退

先停用新工具注入，不得双重注册。只在已停用高权限 Codex 入口且旧凭据隔离要求满足时回退旧 Pi 工具。Codex 工具不可用时简报明确说明，其他原生 MCP 配置不受影响。

## 验证

- 在两个客户端下对同一契约样本逐项比较工具发现、输入校验、完整 action 集和副作用。项目外不提供建 Issue 工具。同名工具只出现一次。
- 越工作区、伪造来源、过期 Run 和无权删除均被拒绝。自动触发子任务无法换成人工权限。核对日志、任务记录和配置无明文长期令牌。
- 在隔离测试库和临时目录验证删除与级联，无生产数据操作。关闭 Run 后服务与短期授权均失效。

验证命令和分片见 [阶段计划](prd.md#plan)。现状依据见 internal/daemon/assets/nontica-issue-tools.js:5、492、611、685，internal/daemon/assets/nontica-mcp.js:18，internal/daemon/daemon.go:796，internal/handler/comment.go:243。
