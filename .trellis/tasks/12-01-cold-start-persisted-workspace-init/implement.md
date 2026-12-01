# Implement：冷启动已持久化 workspace 的初始化路径

## 执行顺序（每步独立可验证，前后依赖已标注）

### Step 0 · 基线
- [x] `pnpm -C desktop exec tsc --noEmit` 与 `pnpm -C desktop test` 先跑一遍，记录基线数字（预期全绿）。
- [x] 确认工作区只有 `desktop/electron.vite.config.ts` 一处未提交改动（D4：不纳入本任务）。

### Step 1 · store：`getCurrentWorkspace` 双 revision 缓存（R3）
- 文件：`desktop/src/renderer/src/store/realtime.ts`
- [x] `getSnapshot` 支持多 kind（`kind: K | readonly K[]`，hit 条件：所有 kind 的 rev 相等）。
- [x] `getCurrentWorkspace` 传 `['currentWorkspace', 'workspaces']`。
- [x] 不改 `setCurrentWorkspace` 同值 early-return（design §3.2）。
- [x] 测试 `realtime.test.ts`：`reset()` → `setCurrentWorkspace('ws-x')` → `getCurrentWorkspace() === null` → `upsertWorkspace(ws-x)` → `getCurrentWorkspace()?.id === 'ws-x'`。突变验证：恢复单 kind 该用例必须失败。

### Step 2 · ws.ts：边沿触发 + 显式重拨通道（R4）
- 文件：`desktop/src/renderer/src/realtime/ws.ts`
- [x] `connectRealtime` 的 status 监听按 design §4「最终规则」改为 `liveSeen` 边沿触发。
- [x] 新增模块级 `requestRealtimeRedial()` / `onRealtimeRedial(handler): () => void`（或等价命名），单订阅者语义即可（App 是唯一注册方），但注册必须可取消（StrictMode）。
- [x] 测试 `ws.test.ts`（用 `env.opts(url)` 的 fake `onStatus` 捕获回调）：连续两次 `running` → `socketFactory` 调用次数只 +1；`stopped → running` → 再 +1；`wsUrl` 变化 → retarget 路径不变；`requestRealtimeRedial()` → 注册 handler 被调一次。

### Step 3 · App.tsx：Effect 拆分（R1 + R2）
- 文件：`desktop/src/renderer/src/App.tsx`
- [x] 新增 **Effect C**，key `[status?.httpUrl]`：`getStatus` → `setStatus` + `sync`；`onStatus` 订阅（唯一）；`subscribe(handleSnapshot)`；**HTTP client 对齐**：`const id = store.getCurrentWorkspaceId(); if (id !== null && getApi().getWorkspaceId() !== id) getApi().setWorkspaceId(id)`；注册 `onRealtimeRedial(() => clientRef.current?.retarget(workspaceWsUrl(statusRef.current.wsUrl, store)))`。cleanup：`offSnapshot` / `unsubscribe` / `offRedial` / `closed = true`。
- [x] **Effect B** 收窄为纯 socket 生命周期（`[workspaceId]`）：`statusRef.current` 就绪且 `workspaceId !== null` → `connectForWorkspace`；否则 client 存在则 close。移除其中的 `getStatus` / `onStatus` / `subscribe` 代码。
- [x] `sync` / `connectForWorkspace` 需要被 C 和 B 共用：抽成组件内稳定函数（依赖 `statusRef.current`、`clientRef.current`、`realtimeStore`、`closed` ref），或放进 Effect C 闭包并通过 `syncRef` 暴露。**禁止**在 Effect B 里重新订阅 status。
- [x] 保留所有现有守卫（`cancelled` / `closed` / `closedByUs`），保留 `connectForWorkspace` 的「同 URL 保留活 socket」判断。
- [x] Effect A（列表对账）不动；它调 `switchWorkspace` 的两条路径保持。

### Step 4 · ConnectionSettings：重新连接走显式通道（R4）
- 文件：`desktop/src/renderer/src/features/connection/ConnectionSettings.tsx`
- [x] 「重新连接」按钮的 `window.nontica.restart()` resolve 后调 `requestRealtimeRedial()`（`.catch` 分支不调）。
- [x] 测试 `ConnectionSettings.test.tsx`：mock `requestRealtimeRedial`，点击 → `restart` resolve 后被调一次；`restart` reject 时不调。

### Step 5 · App.test.tsx 回归用例（R5）
- 文件：`desktop/src/renderer/src/App.test.tsx`
- [x] **冷启动用例**：`reset()` → `upsertWorkspace(WID 行)` → `setCurrentWorkspace(WID)` → fetch 返回含 WID 的列表 → `renderApp()` → `waitFor(connectRealtime toHaveBeenCalledWith('ws://127.0.0.1:18080/api/workspaces/<WID>/ws', realtimeStore))` → `expect(getApi().getWorkspaceId()).toBe(WID)` → 顶栏按钮文案含 `main`。
- [x] **重选同 id 用例**：上述状态后点击顶栏 → 点击 `[data-workspace-id=WID]` → `getApi().getWorkspaceId()` 仍为 WID、标签仍 `main`、无 throw。
- [x] 既有用例（stale id / onboarding / 首个 workspace / 顶栏切换 / selection→subscribe）全部保持通过。注意 `App.test` 的 `switchWorkspace` mock 不调 `api.setWorkspaceId`，所以 R2 断言依赖 Effect C 的对齐逻辑——这是刻意的可观测点。
- [x] 若 mock 的 `connectRealtime` 返回值缺少 `retarget`，在 `connectSpies.connectRealtime` 的默认返回里补 `retarget: vi.fn()`。

### Step 6 · 质量门 + spec 更新（R6 + AC6）
- [x] `pnpm -C desktop exec tsc --noEmit` → 0 错误。
- [x] `pnpm -C desktop test` → 全绿。
- [x] spec 更新：
  - `component-guidelines.md` §App shell：补「持久化 id 有效时的冷启动路径：Effect C 无条件初始化（status 订阅 + 首次 sync + handleSnapshot + HTTP client 对齐），Effect B 只管 socket 生命周期」；修正「`[workspaceId]` effect 注册 handleSnapshot」的旧描述。
  - `state-management.md` §Workspaces：`getCurrentWorkspace` 缓存失效条件改为双 revision；补「`switchWorkspace` 同 id 不 bump 但 `api.setWorkspaceId` 仍执行；冷启动由 App Effect C 对齐」。
  - `hook-guidelines.md` §WS client lifecycle：status 监听边沿触发规则 + 显式 `requestRealtimeRedial` 通道；修正「created once per app, in App.tsx's mount effect」描述为 Effect C/B 分工。

### Step 7 · 真机复核（用户）
- [ ] 重启应用（非 reload）：顶栏直接显示「工作」为选中；切 Issues/对话/项目/Agents 无「未选择 workspace」；重选「工作」不异常。
- [ ] `~/.nontica/desktop.log` 冷启动窗口内 `ui websocket connected` 只出现一次（或不再有 <50ms 的 connected/disconnected 抖动）。

## 验证命令汇总
```bash
pnpm -C desktop exec tsc --noEmit
pnpm -C desktop test
# 单文件
pnpm -C desktop exec vitest run src/renderer/src/App.test.tsx
pnpm -C desktop exec vitest run src/renderer/src/store/realtime.test.ts
pnpm -C desktop exec vitest run src/renderer/src/realtime/ws.test.ts
pnpm -C desktop exec vitest run src/renderer/src/features/connection/ConnectionSettings.test.tsx
```

## 风险文件 / 回滚点
| 文件 | 风险 | 回滚 |
|---|---|---|
| `App.tsx` | effect 拆分后 StrictMode 双调用可能残留 listener / client | 恢复到 `0c23b0c` 形态的单 Effect B |
| `realtime.ts` | `getSnapshot` 签名变更影响其他 getter | 只改 `getCurrentWorkspace` 一处调用；其他 getter 传单 kind 行为不变 |
| `ws.ts` | 边沿触发漏掉某条重拨路径 | 恢复无条件 `serverChanged`；保留 `requestRealtimeRedial` 不伤害任何东西 |
| `ConnectionSettings.tsx` | `restart()` resolve 时机早于 supervisor emit | `retarget` 幂等（同 URL 下 `serverChanged` 只是重拨一次），可接受 |

## review gate（task.py start 前）
- [ ] PRD 收敛：无重复事实、无遗留 TBD、所有锚点保留。
- [ ] design §4 选项 A 与 PRD R4 一致。
- [ ] implement.jsonl / check.jsonl 各含至少一条真实 spec 条目。
