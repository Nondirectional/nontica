# 修复对话重放截断：tail 优先 + 游标续拉

## Goal

修复长对话在重放时最新轮次被截断丢失的问题：服务端改为 tail 优先装填，前端 ConversationView 处理 truncated/next_after 并向上分页加载更旧轮次。

## Background

排查结论（2026-11-30 排查报告）：

- 服务端 `internal/handler/conversation.go` 的 `ConversationMessages` 从**最旧** task 开始装填，受 `conversationReplayLimit=5000` 行上限约束，超限时丢弃的是**最新**轮次（`Truncated=true, NextAfter=...`）。
- 前端 `desktop/src/renderer/src/features/conversations/ConversationView.tsx` 重放 effect 只调 `conversationMessages(id)` 不传 `after`，且完全不处理 `truncated / next_after` —— 用户表现为「对话内容轮次非常多时输出不完整」。
- CLI `cmd/nontica/conversation.go show` 打印 truncated 提示但也不续拉。

## Requirements

### R1 服务端 tail 优先重放（方案②）

- `GET /api/conversations/{id}/messages` 默认返回**会话尾部**（最新轮次）优先的窗口，上限仍为 `conversationReplayLimit=5000` 行。
- 截断时 `truncated=true` 且 `next_after` 指向**更旧**方向的可续拉游标；客户端用 `?after=` 继续向更旧方向拉取。
- 全量拉完后 `truncated=false`。
- 响应中 tasks 的返回顺序保持时间正序（旧→新），`messages` 组内 seq 正序不变 —— 只改变**装填方向**，不改展示顺序。
- 游标格式保持 `<task_id>:<seq>` 不变，语义变为「已返回的最早行的位置，从此继续向更旧翻页」。

### R2 前端向上分页

- ConversationView 初次重放后，若 `truncated=true`，在消息列表顶部提供「加载更早消息」入口（复用 MessageStream 的窗口加载交互模式），点击后带 `after=next_after` 续拉更旧轮次并**前向拼接**到已渲染的 turns 列表。
- 多次点击可循环续拉直到 `truncated=false`。
- 直播轮（activeId）跳过重放行、不重复渲染的行为保持不变。
- 轮次开始/结束时的全量重放 refetch 逻辑需兼容已加载的更旧历史（不得把已加载的旧轮次又丢掉）。

### R3 CLI 对齐

- `nontica conversation show` 在 truncated 时自动循环续拉（或至少正确按新语义提示），不再依赖用户手工拼 `?after=`。

## Out of Scope

- daemon 录制时 8192 runes 的 tool_input/tool_output 截断（设计内，UI 已有「已截断」徽章）。
- delta 行合并落库、`conversationReplayLimit` 调值。
- hub.go `maxBackfillRows=2000` 分帧（WS 分帧不丢数据）。
- MessageStream `WINDOW_STEP=500` 渲染窗口（纯客户端展示窗口）。

## Acceptance Criteria

- [x] DB 测试：构造 >5000 行的会话，默认请求返回**最后** 5000 行（含最新轮次），`truncated=true`，`next_after` 指向最早已返回行；带该 `after` 再拉返回更旧行且最终 `truncated=false`。
- [x] DB 测试：小会话（< limit）返回全量，`truncated=false`，无 `next_after`。
- [x] DB 测试：空会话、不存在 conversation、malformed cursor → 各自正确响应（404/400）。
- [x] 前端测试：mock truncated=true 首次响应 + 二次全量响应，点「加载更早消息」后旧轮次出现在顶部且顺序正确；`truncated=false` 后入口消失。
- [x] 前端测试：refetch（activeId 变化）不清空已加载的旧历史。
- [x] CLI：长会话 `show` 输出完整转录（本地手工验证即可，无自动化要求）。
- [x] 质量门全绿：`go build/vet/golangci-lint`、`go test -race`（DATABASE_URL 指向 5433）、`make sqlc` 无 diff、`pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test`。
- [x] spec 更新：`database-guidelines.md` 转录重放段、`state-management.md` replay 段按新语义重写。

## Notes

- 方案选型：报告中的方案②（tail 优先 + 向上分页），用户已授权「用你认为的最优方案」。
- 复杂任务：需要 design.md + implement.md。
