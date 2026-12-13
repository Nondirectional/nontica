# design：对话/issue 输入框的上下文使用率圆环

> 触发 design.md 的三条都命中：新增 WS 帧与 daemon→server 上报接口、DB schema 变更（列 + 新表）、跨 ≥3 模块取舍（daemon / server / DB / renderer / `@non-ui`）。

## 1. 方案总览

```
pi --mode rpc ──get_session_stats──▶ internal/agent/pi.go（解析 response）
        ▲                                   │
        └── 采样触发：首个 agent_start / 每次 turn_end（settled 前 flush）
                                            ▼
        daemon：POST /api/daemon/context-usage（best-effort，非 outbox）
                                            ▼
   server：upsert（conversation 列 / issue_context_usage 行）+ 广播 ui:context_usage
                                            ▼
   renderer：realtimeStore.contextUsage{ byConversation, byIssueAgent }
                                            ▼
   ConversationView / IssueDetail → <ChatComposer accessory={<ContextRing/>}/>
```

每个对话轮次是一个 task，daemon 单起一个 pi 子进程（`internal/agent/pi.go:156-162`）；会话文件 `conversation-<id>.jsonl`（`internal/daemon/daemon.go:1605-1610`）与 issue 的 `IssueSessionPath`（`internal/daemon/daemon.go:884-885,1290-1293`）都在下一轮被恢复，所以**采样值在 idle 期间依然等于当前上下文占用**，落库不等于存过期数据。

## 2. 模块边界与改动清单

| # | 模块 | 改动 | 关键约束 |
|---|---|---|---|
| 1 | `internal/agent` | `ExecOptions` 增加 `OnContextUsage func(ContextUsage)` 回调；在**首个 `agent_start`** 与每次 `turn_end` 后向 pi 写 `get_session_stats`，解析 `response`（`command == "get_session_stats"`）。复用现有通用命令写入 `internal/agent/pi_supplement.go:139-157` | 命令与 `steer` 走同一条 stdin 通道，必须按 `command` 字段匹配 response；写命令必须在 goroutine 上（stdout reader 不得阻塞），且 `agent_settled` 关 stdin 前要 flush 在飞采样（`piContextSampleFlushGrace`）；采样失败只丢一次采样，绝不改变 task 状态 |
| 2 | `internal/daemon` | 收到回调 → `POST /api/daemon/tasks/{id}/context_usage`（body 只带 `tokens` / `context_window`；任务身份由 server 从 task 行读），回调里 `go` 派发 + `context.WithoutCancel` | **best-effort**：404/409/5xx 全部丢弃 + debug 日志，不进 outbox、不重试、不影响终态（理由见 §5.4） |
| 3 | `internal/protocol` | 新请求类型 `ReportTaskContextUsageRequest`；新帧常量 `EventUIContextUsage = "ui:context_usage"` + payload 结构（`internal/protocol/messages.go:33-57` 常量区） | 帧名与 Go/TS 两侧字符串必须逐字一致 |
| 4 | `internal/handler` | 新 route（`POST /api/daemon/tasks/{id}/context_usage`）+ upsert + `notify` 广播；`Conversation` DTO 与 `IssueDetail` DTO 带采样；`ui:snapshot` **不新增**（见 §5.5） | 广播按 workspace 定向，不能全 workspace 广发无关帧 |
| 5 | `pkg/db` | 迁移 `021_context_usage`：`conversation` 加 `context_tokens BIGINT` / `context_window BIGINT` / `context_sampled_at TIMESTAMPTZ`（全部可空）；新表 `issue_context_usage(issue_id, agent_id, …)`；`pkg/db/queries` 加 upsert / 查询；`make sqlc` | 无回填：老行 NULL = 未知 → 占位；`sampled_at` 由 server `now()` 生成（不信 daemon 时钟），渲染层按 `sampled_at` 去旧 |
| 6 | `desktop/src/shared` | `UIServerFrame` 加帧分支（`desktop/src/shared/protocol.ts:423-439`）；`Conversation` 加 `context_usage?`；`IssueDetail` 加 `context_usage?: IssueContextUsage[]`；常量 `EventUIContextUsage` | 新字段一律可选：老 server 不带 ≠ 0%（消费方按 undefined → 占位） |
| 7 | `desktop/src/renderer` | store 一张 `contextUsage: Map<key, sample>`（`conversationUsageKey` / `issueUsageKey`）+ `ws.ts` 帧分支（含 shape + workspace guard）+ `components/ContextRing.tsx` + `ConversationView`、`IssueDetail` 通过 kit `accessory` 接入 | 选择器必须稳定（`useSyncExternalStore`，见 hook-guidelines）；`sampled_at` 按瞬时比较去旧（不能比字符串）；`tokens: null` 覆盖旧值；issue 侧的 key 用 `IssueDetail.tsx:208-221` 现成的 agent 解析结果 |
| 8 | `non-ui-kit-react`（外部仓库） | `ChatComposerProps.accessory?: ReactNode`，渲染在内层 `relative`、`ComposerActionButton` 之前；`pr-12` 按有无 accessory 查表切到 `pr-20`；补 kit 单测 | **不动 `pb-10`**（`CHROME_PX` 写死，`ChatComposer.tsx:43-45`）；不传 accessory 时行/类数必须与现状逐字一致（快照式断言） |
| 9 | `desktop/package.json` | `@non/ui` commit pin 换新 hash + `pnpm -C desktop install` | source-direct 包，`optimizeDeps` 已在位，换 pin 不需要别的配置 |

## 3. 契约

### 3.1 DB

```sql
-- 021_context_usage.up.sql
ALTER TABLE conversation
    ADD COLUMN context_tokens       BIGINT,
    ADD COLUMN context_window       BIGINT,
    ADD COLUMN context_sampled_at   TIMESTAMPTZ;

CREATE TABLE issue_context_usage (
    issue_id            UUID NOT NULL REFERENCES issue(id) ON DELETE CASCADE,
    agent_id            UUID NOT NULL,          -- FK-free，同 task.agent_id 的既有约定
    context_tokens      BIGINT,
    context_window      BIGINT,
    context_sampled_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (issue_id, agent_id)
);
```

`context_tokens` / `context_window` 可空：compaction 后到下一轮 assistant 之前 pi 返回 `null`，此时**也要落库覆盖**（同 `sampled_at`），让 UI 显示 `--` 而不是把已失效的旧数当实时值。

### 3.2 daemon → server

```
POST /api/daemon/tasks/{task_id}/context_usage        (daemon auth，best-effort)
{ "tokens": 123456 | null, "context_window": 200000 | null }

→ 200 { "stored": true|false }   // false：普通 task，没有 composer 可画
```

任务身份（`conversation_id` / `issue_id` / `agent_id` / `workspace_id`）由 server 从 task 行读，客户端传不了也伪造不了。

### 3.3 WS 帧

```ts
export const EventUIContextUsage = 'ui:context_usage'
export interface UIContextUsagePayload {
  /** 工作区守卫：与 ui:comment 同一规则，切换工作区时丢弃迟到帧 */
  workspace_id: string
  conversation_id?: string
  issue_id?: string
  agent_id: string
  task_id: string
  /** compaction 后为 null：UI 显示占位 */
  tokens: number | null
  context_window: number | null
  sampled_at: string
}
```

`percent` 不入契约，由 renderer 算（`tokens / context_window * 100`，`context_window` 为 0/null 时为 null）——避免三处各算一遍还各舍各的。

### 3.4 REST

- `Conversation` 增 `context_usage?: { tokens: number | null; context_window: number | null; sampled_at: string }`
- `IssueDetail` 增 `context_usage?: { agent_id: string; tokens: number | null; context_window: number | null; sampled_at: string }[]`

### 3.5 kit

```ts
export interface ChatComposerProps {
  /** 框内右下角、发送按钮左侧的附属内容（如上下文圆环）；渲染在按钮之前 */
  accessory?: ReactNode
}
```

## 4. 数据流细节

1. **采样触发**：首个 `agent_start`（run 启动、会话已恢复）→ 每次 `turn_end`；`agent_settled` 前 flush 在飞的采样写（否则 pi 退出会吞掉最后一轮的请求）。`agent_settled` 本身不采样：pi 报 settled 后 `pi.go` 的循环立刻 `closeStdin()`，另写会与关闭竞争，而最后一个 `turn_end` 已是终态估算。每次拿到值就回调一次（server 侧 upsert，重复广播无害）。
2. **去重**：renderer 只接受 `sampled_at` 不早于本地值的帧；issue 侧按 `(issue_id, agent_id)` 分键。
3. **首屏**：对话页 `GET /conversations/{id}/messages` 与 issue 页 `GET /api/issues/{id}` 已各自在打开时请求一次，采样字段搭这趟车，不新增请求。
4. **stale 判定**：不做过期逻辑——idle 期间上下文不变，落库值即当前值；唯一的无效态是 compaction 后的 `null`，由 3.1 的覆盖规则表达。

## 5. 关键取舍

1. **分子取 `get_session_stats`**，不取 `turn_end.message.usage` 累加值：后者是整轮计费 token（`internal/agent/pi.go:552-570`、`internal/agent/agent.go:56-64`），语义上远大于上下文占用，做百分比是错的。
2. **分母取 pi 返回的 `contextWindow`**：对话轮次 `task.model` 常为 null（`internal/handler/conversation.go:554-558`），前端用 `agent.model → RuntimeModel.context_window` 反推会在「继承 runtime」时断链（`AgentsPage.tsx:66`）。
3. **不引入定时采样**：`turn_end` 是 pi 唯一「assistant 消息已落定」的边界；`message_update` 的尾部估算是流式过程中会抖的近似值。
4. **上报走独立 best-effort 路由**，不搭 `report messages` 的 flush 通道（`internal/daemon/daemon.go:1034-1092`）：采样与消息流是两个语义，搭车会让「消息 flush 失败重试」连带出「采样要不要补发」的耦合；独立路由失败即丢，最坏后果是 UI 少一次刷新（下一次 turn_end 会补上），不值得进 outbox 那套终态可靠性机制（`quality-guidelines.md:61-64` 的 426/409 规则也不适用）。
5. **不做 `ui:snapshot` 新增**：snapshot 已显式排除 conversation turn（`internal/handler/ui_ws.go:62-65`），首屏靠 REST；重连期间最多等到下一次采样帧，代价可接受，换的是 snapshot 结构不膨胀。
6. **kit 加插槽而非 nontica 侧 style 覆盖**：`@non-ui` 的 `cn` 不做 tailwind-merge、并明文禁止消费者覆盖内距（`src/cn.ts:1-11`），侧路覆盖会成为永久例外。
7. **issue 侧按 `(issue, agent)` 存**：同一 issue 可能被多个 agent 跑，每条会话是独立 `IssueSessionPath`；只存一个「issue 级」值会在切换 agent 时显示别人的上下文。

## 6. 兼容性

| 组合 | 行为 |
|---|---|
| 新 daemon + 老 server | 新路由 404 → daemon 丢弃 + 限流日志；功能退化为「无圆环」，任务本身不受影响。发布时如要硬保证，按既有闸门抬 `NONTICA_MIN_DAEMON_VERSION` |
| 老 daemon + 新 server | 没有任何采样上报 → 全部占位 `--`；`context_*` 列为 NULL |
| 采样上报失败 | daemon 每样本一条 `Debug` 日志后丢弃（不重试、不进 outbox）：老 server 404 等于「本版本没这个功能」 |
| 老客户端 + 新 server | `realtime/ws.ts:340` 对未知帧 `default: break`；新增 DTO 字段可选，老客户端忽略 |
| 迁移 | 只加可空列 + 新表，无回填、无 destructive 变更，`migrate-down` 对称删除 |

## 7. 验证计划

- **Go（daemon/agent）**：假 pi 在收到 `get_session_stats` 后回 `response`，断言：首个 `agent_start` 与每次 `turn_end` 各触发一次、`command` 匹配不串台、`null` 值被如实上报、`turn_end → agent_end → agent_settled` 一个 burst 时最后一轮采样仍送达（`TestPiContextSampleSurvivesSettledBurst`，`-count=50` 稳）、上报失败不改变 task 终态。
- **Go（server）**：handler 单测——upsert 幂等、更旧的 `sampled_at` 不覆盖、conversation 与 issue 两条落点、广播帧内容与定向、DTO 带出新字段；DB 用例走 `DATABASE_URL` 并确认真的跑起来（`backend/index.md` §Quality Check）。
- **desktop**：`ContextRing` 单测（0% / 中途 / 100% / `null` / 小容器退化）；`ConversationView` 用例（无采样 → 占位；帧到达 → 有值；compaction null → 回到占位）；`IssueDetail` 用例（切换 agent → 环跟着换；「仅记录」评论不改变值）；`ws.test.ts` 加未知/新帧分支。
- **kit**：`ChatComposer.test.tsx` 加 accessory 用例 + 「不传 accessory 时与现状等价」的断言。
- **手工**：真实 pi 跑一轮对话，圆环数值与 pi TUI 同一会话的可见值比对（无显示环境时按 `quality-guidelines.md` 的约定不得声称通过）。
