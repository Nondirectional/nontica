# 执行计划

## 前置

- [x] 读 `.trellis/spec/backend/database-guidelines.md`（已读，本块记录要点）
- [x] 读 `.trellis/spec/frontend/` 相关规范（已读）

## 顺序清单

### Step 1 服务端 SQL + handler

1. [x] `pkg/db/queries/conversation.sql`：新增 `ListConversationTasksDesc`
2. [x] `pkg/db/queries/task_message.sql`：新增 `ListTaskMessagesDesc`（`@after_seq IS NULL` 分支 + `LIMIT @max_rows`）
3. [x] `make sqlc` 重生成，检查 diff 只含两个新查询
4. [x] `internal/handler/conversation.go`：重写 `ConversationMessages` 装填为 tail 优先（新→旧遍历、多拉一行判定截断、反转成正序输出）
5. [x] `go build ./... && go vet ./...`

### Step 2 服务端测试

6. [x] `internal/handler/conversation_test.go`：重写 `TestConversationMessagesReplay` 为 tail 语义（默认尾部窗口、truncated+next_after、续拉更旧、恰好装满/5001 行/跨 task 截断边界、404/400/空会话）

### Step 3 前端

7. [x] `ConversationView.tsx`：新增 `olderCursor/loadingOlder` 状态 + mergeTurns 辅助 + 顶部「加载更早消息」按钮 + refetch merge 语义
8. [x] `ConversationView.test.tsx`：新增分页测试（复用现有 mock 基建）

### Step 4 CLI

9. [x] `cmd/nontica/conversation.go show`：truncated 循环续拉

### Step 5 质量门

10. [x] `golangci-lint run`（或项目等效 lint 命令）
11. [x] `DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./...`
12. [x] `pnpm -C desktop exec tsc --noEmit`
13. [x] `pnpm -C desktop test`
14. [x] `pnpm -C desktop build`（如惯例要求）

### Step 6 spec 更新

15. [x] `.trellis/spec/backend/database-guidelines.md`：重写转录重放段（tail 优先 + DESC 查询 + 向旧分页）
16. [x] `.trellis/spec/frontend/state-management.md`：重写 replay 段（分页加载更早消息）

### Step 7 收尾

17. [x] journal 记录
18. [x] commit（单 commit：SQL + generated + handler + 测试 + 前端 + CLI + spec）
19. [x] task.py archive

## 验证命令

```bash
go build ./... && go vet ./...
golangci-lint run
DATABASE_URL=postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable go test -race -count=1 ./...
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
```

## 回滚点

- 每个 Step 独立可回退；整体单 commit revert。

## 审查门

- Step 2 完成后：tail 语义测试全绿才进入前端。
- Step 5 全绿才进入 spec/commit。
