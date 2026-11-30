# 任务详情消息流不回放历史：选中任务时发 ui:subscribe

## Goal

桌面端任务详情页点开任意历史任务时，消息流应回放该任务的全部历史消息。现状是空的（「暂无消息」）——数据在 DB 里完好，前端从未请求过。

用户价值：回看任务过程与结果是任务详情页的核心用途；当前只能看到实时运行中的任务消息，跑完再点开就是空白。

## Background（已核实）

**现象**：应用启动后点开任意已完成任务，消息流显示「暂无消息」；运行中的任务能实时看到消息。

**数据层完好**（2026-11-30 实测本地 DB）：43 个任务（completed 39 / failed 4）共 79,560 条 `task_message`，无一任务为 0 行。

**根因**（纯前端数据流缺陷）：

- `MessageStream` 的唯一数据源是 `useMessages(taskId)` → `realtimeStore.getMessages()`，而 `messagesByTask` 只靠 WS `ui:messages` 帧填充（`desktop/src/renderer/src/store/realtime.ts:627` `appendMessages`）。
- 客户端只在**一处**发送 `ui:subscribe{task_id, after_seq}` 回放请求：`desktop/src/renderer/src/realtime/ws.ts:219`，**且只在收到 `ui:snapshot`（连接/重连）时触发**，对象是"当时恰好已选中"的任务。
- 点击任务列表触发的 `realtimeStore.selectTask(id)`（`store/realtime.ts:413`）只改 `selectedTaskId` 并 `bump('task')`，**不订阅、不拉取**。`App.tsx:349` 的 `onSelect` 直接调它，别处无补拉。
- 实时消息不依赖订阅：daemon 落库后 `HubNotifier.NotifyTaskMessages` → `BroadcastToWorkspace`（`internal/handler/notifier.go:293`）推给 workspace 下所有连接——所以直播正常、回看为空。

**缺陷自 `6853371 feat(desktop): Electron 壳与进程托管 + 实时数据层` 起存在**，与同日未提交的 `11-30-activity-rollup-result-split` 改动无关（后者只换渲染层）。

**规范早已要求但代码缺失**：`.trellis/spec/frontend/hook-guidelines.md` §WS client lifecycle 写着「when the selected task changes, call `client.subscribe(taskId, lastSeq)` from the effect that tracks selection」——从未实现。本任务就是把它落地。

**服务端语义**（决定方案安全性）：`ui:subscribe` 是**无状态一次性回放**——`internal/uiws/hub.go:464` `handleSubscribeFrame` 读 `seq > after_seq` 行、按 2000 行分片推 `ui:messages`，不登记任何订阅状态；`internal/handler/ui_ws.go:156` `handleUISubscribe` 幂等，跨 workspace / 不存在的 task 返回空数组不报错。因此客户端重复发 subscribe 无副作用，`mergeMessages`（`store/realtime.ts:48`）按 seq 去重覆盖回放与直播重叠。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | 修法选 A（复用 WS 回放），不新增 REST 拉取路径 | 已确认（用户） |
| D2 | 订阅入口放在 `App.tsx` 跟踪 `selectedTaskId` 的 effect 中（`clientRef.current.subscribe(id, lastSeq)`）；`ws.ts` 不感知 store 选中态、不加 listener，仅记录最近一次 `subscribe()` 的 task id 供重连回放 | 已确认（用户） |
| D3 | 备选「`RealtimeClient` 自己 `store.subscribe` 监听 bump」被否：多一个需管 StrictMode 解注册的 listener，且 `ws.test.ts` 的「snapshot 后恰好 1 帧」精确断言要重排 | 已确认 |
| D4 | 在当前分支 `feat/agent-inherit-pi-resources` 上实现（不切分支、不 stash 另一任务的 57 个未提交改动）；Phase 3.4 用 `git add -p` 只暂存本任务的 hunk，提交只含 `App.tsx` 新 effect、`App.test.tsx` 新用例、`ws.ts`、`ws.test.ts`、`hook-guidelines.md`、本任务目录 | 已确认（用户） |

## Requirements

### R1 选中任务变更时发起回放订阅

- `App.tsx` 新增 effect：deps `[selectedTaskId]`（`useSelectedTaskId()`，不得用裸 getter，见 state-management.md），`selectedTaskId !== null && clientRef.current !== null` 时调 `client.subscribe(selectedTaskId, realtimeStore.lastSeq(selectedTaskId))`。
- `lastSeq` 为 0（本地无缓存）→ `after_seq=0` → 全量回放；本地已有部分行（重连场景）→ 只补缺的。
- 取消选中（`null`）不发任何帧（服务端无订阅状态，无需取消）。

### R2 WS 客户端重连后的回放目标改为显式跟踪

- `RealtimeClient` 记录最近一次 `subscribe()` 的 task id（私有字段）；`EventUISnapshot` 分支回放时优先用它，为空则回退现有 `store.getSelectedTaskId()` 逻辑。
- 原因：effect 依赖 `selectedTaskId` 变化，但 `clientRef.current` 是 ref——任务在**socket 建立前**被选中时（启动竞态），effect 跑的时候 client 还是 `null`，之后 snapshot 到来时必须能从 client 侧找到要回放的目标。现有 `getSelectedTaskId()` 回退已覆盖这一场景，显式字段让它与 R1 共用同一来源、不再依赖 store 的隐式状态。

### R3 测试

- `realtime/ws.test.ts`：
  - `selectTask` 后调 `client.subscribe` → 发出 `ui:subscribe{task_id, after_seq: 0}`（无缓存全量）。
  - 本地已有 seq ≤ 3 → `after_seq: 3`（增量）。
  - `subscribe()` 过的 task 在下一次 snapshot 时仍被回放（显式跟踪）。
- `App.test.tsx`：选中任务变化时 `connectRealtime` 返回的 mock client 收到 `subscribe(id, lastSeq)`；未选中不发。
- 突变验证：去掉 R1 effect 后新用例必须失败。

## Acceptance Criteria

- [x] AC1 启动应用 → 点开任意已完成任务 → 消息流显示完整历史（user 气泡 → 执行过程 → 结果），不再是「暂无消息」。（单测覆盖：App.test `subscribe(id, 0)` on selectTask；真机 GUI 路径待用户手动复核——headless 环境无法验证）
- [x] AC2 切换到另一个任务 → 该任务历史回放；切回第一个 → 不重复、不丢行（seq 去重）。（`mergeMessages` 按 seq 去重已有单测；effect 每次 selection 变化都发 subscribe）
- [x] AC3 运行中任务的实时消息推送不回归；断线重连后当前任务仍按 `lastSeq` 增量补齐。（ws.test 'snapshot replaces the store and re-subscribes the open task' 保持通过 + 新增显式跟踪用例）
- [x] AC4 对话页直播轮（`ConversationView` 用 `useMessages(activeId)`）不回归。（turn 回放逻辑未动；ConversationView.test 全绿）
- [x] AC5 `pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿，含 R3 新用例。（tsc 0；vitest 516 passed / 7 skipped / 0 failed；暂存区版本独立验证 514 passed）
- [x] AC6 无新增 `ipcRenderer`；不改协议 / Go 端；spec `hook-guidelines.md` 该条标记为已实现并引用任务。（grep ipcRenderer = 0；Go/protocol/store 无改动；hook-guidelines + state-management 已更新）

## Out of Scope

- REST 拉取路径 / 加载态 / 错误态 UI（WS 回放无 HTTP 状态可展示；回放为空与服务端不可达由现有连接横幅覆盖）。
- 回放分页（`ui:subscribe` 一次回放全部，服务端按 2000 行分片；任务级消息量远小于对话级 5000 行上限，`MessageStream` 已有 500 行本地窗口）。
- daemon 上报粒度 / store / 协议 / DB。
- IssueDetail 的 run 消息流（复用 `MessageStream`，同样受益；不单独加测）。

## Notes

- 轻量任务：PRD-only。改动面：`App.tsx`（+1 effect）、`realtime/ws.ts`（+1 字段）、两个测试文件、spec 一处。
- 实现阶段不动 git；提交隔离方式见 D4。
