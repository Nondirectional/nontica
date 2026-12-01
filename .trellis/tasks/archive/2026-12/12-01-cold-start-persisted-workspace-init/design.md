# Design：冷启动已持久化 workspace 的初始化路径

## 1. 问题边界

三个模块、四个缺陷点，彼此独立但现象叠加：

```
App.tsx            Effect B 以 [workspaceId] 为 key，id 不变则不跑  →  首次 sync / onStatus 订阅 / handleSnapshot 注册全部缺失
realtime.ts        getCurrentWorkspace 缓存只盯 currentWorkspace rev →  列表到达后仍返回启动时的 null
client.ts/ws.ts    getApi() 单例 workspaceId 只在 switchWorkspace 里写 →  冷启动永远 null → 未选择 workspace
ws.ts              status 监听对每个 running 推送都 serverChanged()   →  握手级别反复踢 socket
```

## 2. 目标结构（App.tsx）

### 2.1 Effect 拆分

| Effect | key | 职责 | cleanup |
|---|---|---|---|
| A（现有） | `[status?.httpUrl]` | `listWorkspaces` → upsert → 对账选择（stale 清空 / 无选中取首个） | `cancelled` |
| **C（新）** | `[status?.httpUrl]`（见 §2.3 讨论） | ① `getStatus` → `setStatus` + `sync`；② `onStatus` 订阅（唯一）；③ `subscribe(handleSnapshot)`；④ **HTTP client 对齐**（R2） | unsubscribe ×2，`closed=true` |
| B（收窄） | `[workspaceId]` | 纯 socket 生命周期：若 `statusRef.current` 就绪且 `workspaceId !== null` → `connectForWorkspace`；否则若 client 存在则 close | `clientRef.current?.close()` |

`sync` / `connectForWorkspace` 提升为组件内用 `useCallback`/ref 共享的函数（或放进 Effect C 闭包、由 `syncRef` 暴露给 Effect B），依赖 `statusRef.current` 而不是 `status` 闭包，保证 Effect B 在 status 先到 / 后到两种顺序下都正确。

### 2.2 时序（冷启动，id 有效）

```
render#0   status=null, workspaceId=WID(localStorage)
  Effect A: getStatus→listWorkspaces（异步）
  Effect C: getStatus→setStatus→sync  (异步)
  Effect B: statusRef=null → 跳过（不拨号）
onStatus(starting-server/waiting-health/…)  Effect C 内 setStatus
getStatus resolve → setStatus(s) → sync(s) → wid=WID → connectForWorkspace(s, WID)  ← 首次拨号（设计路径）
onStatus(running) ×N                         Effect C 内 sync：client.url 已是目标 → return（不重拨）
Effect A resolve → upsert 行 → selected=WID 在列表中 → 保留；getApi().setWorkspaceId(WID)（R2，幂等）
  → getCurrentWorkspace 缓存因 workspaces rev 变化失效 → 标签/勾选正确（R3）
```

StrictMode 双调用：Effect C 第一次运行的 cleanup 执行 `offSnapshot()` + `unsubscribe()` + `closed=true`，第二次重新注册；Effect B 同理关闭首个 client。与现有守卫一致，不新增 listener 泄漏点。

### 2.3 Effect C 的 key 为什么是 `[status?.httpUrl]`

- 需要在 status 就绪时**至少跑一次**，且在服务 URL 变化（本地↔远程切换、端口变化）时重新走 `getStatus`；
- 不用 `[]`：远程模式切换后 `httpUrl` 变化，`getStatus` 的首次答案需要刷新；
- 不用 `[workspaceId]`：那正是缺陷本身；
- `onStatus` 订阅内部已经处理 `wsUrl` 变化（retarget），所以 Effect C 在 `httpUrl` 变化时重建订阅是安全且必要的（旧订阅 cleanup）。

**已知代价**：Effect C 会因 `httpUrl` 变化重跑，`getStatus` 多调一次——可接受（IPC 本地、幂等）。

### 2.4 `sync` 的重入与 B/C 交互

- Effect B 运行时若 `statusRef.current === null`（status 还没到），什么都不做；Effect C 的 `getStatus` resolve 后调 `sync` → 用 `clientRef.current?.url !== target` 判断是否需要重拨 → 首次拨号。
- Effect B 运行时若 `statusRef.current` 已就绪（用户切换 workspace）：直接 `connectForWorkspace(statusRef.current, workspaceId)`，不等 Effect C（Effect C 不会因 workspaceId 变化重跑）。
- `connectForWorkspace` 现有的「同 URL 保留活 socket」判断保留，是防重拨的第一道闸；R4 的边沿触发是第二道。

## 3. store 变更（realtime.ts）

### 3.1 `getCurrentWorkspace` 双 revision 缓存

`getSnapshot` 当前接受单 `kind`。两种实现：

- **方案 a（推荐）**：`getSnapshot` 增加可选多 kind（`kinds: K | K[]`），hit 条件为所有 kind 的 rev 都相等；`getCurrentWorkspace` 传 `['currentWorkspace', 'workspaces']`。改动最小、语义明确、其他 getter 不受影响。
- 方案 b：`upsertWorkspace` / `removeWorkspace` 额外 bump `currentWorkspace`。副作用：`useCurrentWorkspaceId` 的订阅者也会收到通知（它返回原始 id，引用不变，React 不会重渲染，但多一次 listener 调用）。

选 a。

### 3.2 `setCurrentWorkspace` 同值 early-return

保持现状（`writeStoredWorkspaceId` → 比较 → 相同 return）。`switchWorkspace` 里 `api.setWorkspaceId(workspaceId)` 在 `store.setCurrentWorkspace` **之后**无条件执行，已满足 R2 的「同 id 也对齐」。无需改动；design 只记录这一契约（R6 写入 spec）。

## 4. ws.ts 边沿触发（R4）

**已核实的约束（O1 收口）**：远程模式的「重新连接」= `ConnectionSettings` 调 `window.nontica.restart()` → `Supervisor.restart()` 在已是 `remote` 时**只 `this.emit()` 重发同一个 state**（`supervisor.ts:284-289`，注释原文「re-emit so the renderer picks up the current remote URLs and reconnects」）。渲染层唯一的重拨入口就是 status 监听里的 `serverChanged()`。因此**纯 state 边沿触发会静默打断这条路径**。

`SupervisorStatus`（`shared/types.ts`）没有 seq / 实例标识字段，渲染层无法区分「同 state 重复推送」是噪音还是用户意图。两个选项：

- **选项 A（采用）：把「重拨」意图显式化，渲染层持有重拨开关。** `connectRealtime` 返回的 client 暴露一个 `requestRedial()`（或直接复用现有 `retarget(currentUrl)` —— 它内部就是 `serverChanged()` + 重置 ever-opened + 清 API 错误）。`ConnectionSettings` 的「重新连接」按钮在 `window.nontica.restart()` resolve 后，通过一个小的事件总线 / store 字段（例如 `realtimeStore` 增加一个 `redialRevision` 计数器，或模块级 `requestRealtimeRedial()`）通知 App → `clientRef.current?.retarget(workspaceWsUrl(status.wsUrl, store))`。status 监听则改为纯边沿触发：连续同 state 推送不再重拨。
- 选项 B（否决）：给 `SupervisorStatus` 加 `seq`，渲染层「seq 变化 + state 为 live」即重拨。等于回到「每次推送都重拨」，只是多绕一圈；且改 IPC 契约需要动 main + preload + 类型，超出本任务边界。

**最终规则**（ws.ts）：

```ts
let liveSeen = false
client.attachStatusChannel((status) => {
  if (status.wsUrl !== statusBaseWsUrl) { statusBaseWsUrl = status.wsUrl; client.retarget(workspaceWsUrl(status.wsUrl, store)); liveSeen = true; return }
  const live = status.state === 'running' || status.state === 'degraded' || status.state === 'remote'
  if (live && !liveSeen) { liveSeen = true; client.serverChanged(); return }
  if (!live) liveSeen = false
})
```

- 冷启动 `starting-server → waiting-health → starting-daemon → running`：只在最后一个跃迁重拨一次。
- 服务崩溃重启 `running → degraded → migrating → … → running`：`degraded` 是 live，`running→degraded` 不触发（都 live），但 `migrating` 等非 live 把 `liveSeen` 清掉，到 `running` 再跃迁一次。即重启服务场景重拨 1 次（回来时）；挂掉的瞬间由 socket 自身 `onclose` 回退处理（现有退避逻辑）。这是**期望行为**，且比现状少一次无意义重拨。
- 远程「重新连接」：supervisor 重发同 state → 边沿触发不重拨 → **由显式 `retarget` 路径完成重拨**（选项 A）。

**显式重拨通道的落点**：优先复用 `retarget(currentUrl)`（它已包含 `resetWsEverOpened` / 清 `ninoBootstrapping` / `resetApiErrorStatus`，正是「重新连接」想要的全部副作用）。通知机制用模块级函数 `requestRealtimeRedial()`（`realtime/ws.ts` 导出，内部持一个 listener），App 在 Effect C 里注册 `() => clientRef.current?.retarget(workspaceWsUrl(statusRef.current.wsUrl, store))`。不放进 `RealtimeStore`（它是服务端数据 store，UI 意图不该污染它）。

## 5. 测试设计

- **App.test 冷启动用例**：`reset()` → `upsertWorkspace(WID 行)` → `setCurrentWorkspace(WID)` → fetch 返回含 WID 的列表 → `renderApp()` → `waitFor(connectRealtime toHaveBeenCalledWith('ws://…/api/workspaces/<WID>/ws', store))` → `expect(getApi().getWorkspaceId()).toBe(WID)` → 顶栏按钮文案含 `main`。
  - 注意：`App.test` 把 `switchWorkspace` mock 成只调 `store.setCurrentWorkspace`，**不会**调 `api.setWorkspaceId`——所以 R2 的断言必须依赖 Effect C 内的对齐，而不是 `switchWorkspace`。这正是把对齐放在 App 层的好处（测试可观测）。
- **重选同 id 用例**：上述状态后 `fireEvent.click(顶栏)` → `click [data-workspace-id=WID]` → `getApi().getWorkspaceId()` 仍为 WID，无 throw，标签仍 `main`。
- **realtime.test**：`reset()` → `setCurrentWorkspace('ws-x')` → `getCurrentWorkspace() === null` → `upsertWorkspace(ws-x)` → `getCurrentWorkspace()?.id === 'ws-x'`。
- **ws.test 边沿触发**：用 `env.opts(url)` 的 fake `onStatus` 捕获回调，连续 push `{state:'running'}` ×2 → `socketFactory` 只被调 1 次（或 `serverChanged` spy 只 1 次）；push `{state:'stopped'}` 再 `{state:'running'}` → 再 +1；push `wsUrl` 变化 → retarget 路径不变。

## 6. 已收口的开放项

- O1 ✅ 远程「重新连接」确实只重发同 state（`supervisor.ts:284-289`）。采用 §4 选项 A：status 监听纯边沿触发 + `ConnectionSettings` 在 `restart()` resolve 后调 `requestRealtimeRedial()` 走显式 `retarget`。
- O2 ✅ `status.message` Banner 依赖 `status` state——Effect C 的 `setStatus` 频率与现状一致（每个推送一次），不影响。

## 7. 回滚

三处改动互相独立，可单独 revert：
- App.tsx effect 拆分 → 恢复单 Effect B（回到 `0c23b0c` 形态）；
- store 双 revision → 恢复单 kind；
- ws 边沿触发 → 恢复无条件 `serverChanged`。
