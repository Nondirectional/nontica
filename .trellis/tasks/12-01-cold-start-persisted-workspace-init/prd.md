# 修复冷启动时已持久化的 workspace 选中态未初始化（无 socket、HTTP client 无 workspace）

## Goal

桌面端**冷启动**（重启应用）且 localStorage 已持久化一个**仍然有效**的 workspace id 时，应用应直接进入该 workspace：顶栏下拉列表显示它为选中态、任务列表显示它的数据、其他页面可用、socket 正常连通、HTTP client 指向它。

用户价值：这是每次打开应用的第一屏。现状是「看起来在工作区里，但除了任务列表以外什么都用不了」，且重选同一 workspace 无反应，用户必须切到别的 workspace 再切回来才能恢复。

## Background（已核实，2026-12-01）

**现象**（用户报告）：重启应用 → 下拉列表没有工作区被选中 → 任务菜单显示「工作」的列表 → 切到其他菜单提示「未选择 workspace」 → 选「工作」无任何反应 → 选「个人」有反应，之后切换恢复正常。

**持久化数据正确**：localStorage `nontica.workspace_id` = `f07ba146…`（「工作」，Electron Local Storage leveldb 实测），数据库 `workspace` 表有「工作」「个人」两行，id 不 stale。

**根因**：启动时 `RealtimeStore` 构造函数就从 localStorage 读出 id，`useCurrentWorkspaceId()` 从第一帧起就是非空值，所以 `App.tsx` 里 **`[workspaceId]` effect 在冷启动时只在 mount 跑一次、此后不再重跑**（它只在 id 变化时重跑；id 从未变过）。该 effect 是下列三件事的**唯一**入口，而它们全都被绑在「id 变化」这个错误的触发条件上：

| 缺失项 | 后果 | 锚点 |
|---|---|---|
| `realtimeStore.subscribe(handleSnapshot)` 只在 mount 注册一次 | （本场景不致命，但它也是 selection 兜底路径） | `App.tsx:160-171` |
| `getStatus().then((s) => { setStatus(s); sync(s) })` 只在 mount 跑一次 | 首次 `sync` 时 `status` 还是 `null`（status 比 effect 晚到），拨号落空；只剩 `onStatus` 推送路径（见下） | `App.tsx:196-199` |
| **HTTP client 对齐不在任何路径上** | Effect B 不调 `setWorkspaceId`；Effect A 只在 id 失效 / 无选中时才走 `switchWorkspace`。持久化 id 有效时两者都不触发 → 真正的「未选择 workspace」来源 | `App.tsx:126-136`, `ws.ts:363-379` |

socket 最终能连上「工作」（任务列表有数据）是因为 `onStatus` 推送触发 `sync()`，而此时 store 里 id 已存在——但这是**后到的、不保证顺序的**路径，不是设计路径。日志印证：`09:38:45.244 listening` → `09:38:45.856` 才有第一个 `ui websocket connected`，中间 600ms 正是 supervisor `starting-server → waiting-health → starting-daemon → running` 的推送窗口。

> **审查修正（2026-12-01，reviewer S2 + 突变验证）**：原文写「一次都不运行」在机制上不准确——每个 effect 在 mount 都会跑一次，旧 Effect B 也不例外。把旧 `App.tsx` 换回去跑新测试：`connectRealtime` 断言仍通过（socket 确实在 mount 那一次拨出去了），失败的只是 `getApi().getWorkspaceId()`（得到 `'ws-new'`，即前一个 onboarding 用例泄漏的单例值）。所以**用户看到的「未选择 workspace」全部来自 HTTP client 对齐缺失 + `getCurrentWorkspace` 缓存不失效**，与 socket 无关。App.test 冷启动用例的真正回归守卫是对齐 / `aria-current` 断言，`connectRealtime` 断言只是附带。

**叠加的三个放大器**（即使 effect 跑了也会出问题）：

1. **`getCurrentWorkspace` 缓存不随列表到达失效**：`getSnapshot('currentWorkspace', 'currentWorkspace', …)` 只盯 `currentWorkspace` revision；Effect A 里 `upsertWorkspace` 只 bump `workspaces`，`setCurrentWorkspace` 同值 early-return（`realtime.ts:347-350`）不 bump → 缓存里留着启动时算出的 `null`，顶栏标签「选择 workspace」、列表无勾选。锚点：`realtime.ts:327-333`、`realtime.ts:349-352`。
2. **HTTP client 从未被同步**：`getApi()` 单例 `workspaceId` 初始 `null`，只有 `switchWorkspace()` 会 `setWorkspaceId`（`ws.ts:363-379`）。冷启动无任何路径调用它：Effect B 不调它，Effect A 只在 id 失效 / 无选中时才切（`App.tsx:126-136`）。→ 所有 `wsPath()` 抛 `ApiError('未选择 workspace', 0)`（`client.ts:210-215`）。
3. **重选同 id 无反应**：`WorkspaceSwitcher` 的 `isCurrent = ws.id === current?.id`，`current` 是缓存的 `null` → 点击「工作」调 `onSwitch('工作')` → `switchWorkspace` → `store.setCurrentWorkspace('工作')` 同值 **early-return，不 bump** → 不重渲染。`api.setWorkspaceId` 虽被调用但 UI 不动，用户感知「没反应」。锚点：`WorkspaceSwitcher.tsx:84`、`realtime.ts:349-352`。

**选「个人」为何恢复**：id 不同 → `setCurrentWorkspace` 正常走完 → bump `currentWorkspace`（缓存失效）→ `setWorkspaceId('个人')` → `useCurrentWorkspaceId` 变化 → Effect B **首次**真正运行，注册订阅 + 首次 sync。此后切回「工作」一切正常，因为机制已就位。

**前次修复（`0c23b0c`，2026-11-30「每次启动都没有默认的工作区」）的隐含假设**是「选择会从 null → id 变化一次」，所以把兜底放在了 Effect B / `handleSnapshot`；但持久化 id 有效时 id 从来不是 null，该假设不成立。本任务不推翻那次修复（stale id 场景仍需要），而是补齐「id 一开始就有效」这条路径。

**附带发现**（独立缺陷，纳入本任务）：`connectRealtime` 的 status 监听对**每个** `running` 推送都 `client.serverChanged()`（close + 立即重拨，`ws.ts:338-343`）。supervisor 在冷启动 / 重启服务时会连续推送多次 `running`（日志 `09:38:45.856 connected`、`09:39:21.238 disconnected → .247 connected`、`09:39:22.687 → .694`，间隔 7–9ms 即握手级别），每次都踢掉正在握手的 socket。这不致命（会重连）但浪费连接、拖慢首屏、并在服务端制造 connected/disconnected 噪音。

## Decisions

| # | 决策 | 状态 |
|---|---|---|
| D1 | 修法选「拆分 Effect B」：把 **status 订阅 + 首次 sync + `handleSnapshot` 注册**挪进一个以 `[status?.httpUrl]`（或等价「服务就绪」信号）为 key 的 effect，保证 id 不变时也至少运行一次；socket 本身仍按 `[workspaceId]` 生命周期管理（关闭旧 / 拨新的） | 已确认（用户 2026-12-01） |
| D2 | `getCurrentWorkspace` 缓存改为同时校验 `currentWorkspace` **和** `workspaces` 两个 revision（或 upsert/remove 时一并 bump `currentWorkspace`）；`setCurrentWorkspace` 同值时仍 early-return，但 `switchWorkspace` 保证 `api.setWorkspaceId` 无条件执行（已是现状，保持） | 已确认（用户） |
| D3 | `connectRealtime` status 监听改为**边沿触发**（`wsUrl` 变化或 state 从非 live 跃迁为 live 才 `serverChanged()`）；远程「重新连接」因 supervisor 只重发同 state（已核实 `supervisor.ts:284-289`），改走显式 `requestRealtimeRedial()` → `client.retarget(currentUrl)` 通道；不改 IPC 契约 | 已确认（用户） |
| D4 | 在当前 `main` 分支实现；`desktop/electron.vite.config.ts` 的 `strictPort` 未提交改动与本任务无关，提交时不纳入 | 已确认（用户） |
| D5 | `switchWorkspace` 签名/语义不变，仍返回 `null`（App 通过 effect 响应 store bump）；OnboardingPage / WorkspaceSwitcher / ws.ts 的调用方不改 | 已确认 |

## Requirements

### R1 冷启动时 id 已有效也必须完成初始化（App.tsx）

- 新增/重构一个 effect（下称 **Effect C**），在 `status?.httpUrl` 就绪后**无条件运行一次**：
  - 调 `window.nontica.getStatus()` → `setStatus` → 对当前 selection 调 `sync`；
  - `window.nontica.onStatus(…)` 注册并返回 unsubscribe（StrictMode 安全）；
  - `realtimeStore.subscribe(handleSnapshot)` 注册并返回 unsubscribe。
- Effect B（`[workspaceId]`）保留为 **纯 socket 生命周期**：id 变化 → 关旧 client → 若 status 已就绪则拨新 client；cleanup 只关 client。它不再负责 status 订阅与首次 sync。
- 约束：不得出现两个 `onStatus` 订阅（Effect C 是唯一订阅点）；`clientRef` 仍是单一引用；`closed`/`cancelled` 守卫保留。
- Effect C 运行时若 `workspaceId === null`（onboarding / stale 被清），`sync` 不拨号（与现状一致）。

### R2 HTTP client 的 workspaceId 必须与 store 对齐

- Effect C 运行（或 Effect A 列表到达）时，若 `store.getCurrentWorkspaceId() !== null && getApi().getWorkspaceId() !== store.getCurrentWorkspaceId()` → `getApi().setWorkspaceId(id)`。
- 实现位置建议放在 `switchWorkspace` 的对齐逻辑旁或 Effect C 内，但**不**要求通过 `switchWorkspace` 触发重渲染（同 id 不需要重渲染，只需要 client 对齐）。

### R3 `getCurrentWorkspace` 缓存随 workspace 列表变化失效

- `realtime.ts` 的 `getCurrentWorkspace`：缓存命中条件改为 `currentWorkspace` 与 `workspaces` 两个 revision 都一致（实现方式不限：getSnapshot 支持多 kind，或 `upsertWorkspace` / `removeWorkspace` 时一并 bump `currentWorkspace`）。
- 结果：列表到达后 `useCurrentWorkspace()` 返回正确行 → 顶栏标签 / 勾选态 / `isCurrent` 立即正确。

### R4 `serverChanged` 边沿触发（ws.ts）+ 显式重拨通道

- `connectRealtime` 的 status 监听改为**边沿触发**：仅当 `status.wsUrl !== statusBaseWsUrl`（retarget）或 `state` 从非 live 跃迁为 live（`{running, degraded, remote}`）时重拨；连续同 state 推送不再重拨。
- **已核实**远程模式「重新连接」只重发同 state（`supervisor.ts:284-289`），边沿触发会静默打断它。因此新增显式重拨通道：`realtime/ws.ts` 导出 `requestRealtimeRedial()`（模块级 listener 注册/触发），`ConnectionSettings` 的「重新连接」在 `window.nontica.restart()` resolve 后调用；App 在 Effect C 内注册 handler → `clientRef.current?.retarget(workspaceWsUrl(statusRef.current.wsUrl, store))`（复用 `retarget` 的全部副作用：重置 ever-opened / 清 nino 守卫 / 清 API 错误）。
- 不改 `SupervisorStatus` IPC 契约（选项 B 否决，见 design §4）。

### R5 测试

- `App.test.tsx`：
  - **冷启动用例**（核心回归）：`realtimeStore.reset()` → `setCurrentWorkspace(WID)`（模拟持久化）→ 列表返回含 WID → 渲染 → 断言：`connectRealtime` 被以 WID 的 URL 调用；`getApi().getWorkspaceId() === WID`；顶栏按钮文案含 `main`；`[data-workspace-id=WID]` 有 `aria-current`。
  - **重选同 id 用例**：上述状态后点击顶栏 → 点 WID 行 → 不抛错、标签仍为 `main`、`getApi().getWorkspaceId() === WID`（可选：`connectRealtime` 调用次数不增加）。
  - 现有 stale-id / onboarding / 切换用例全部保持通过。
- `realtime.test.ts`：`getCurrentWorkspace` 在 `upsertWorkspace` 之后返回新行而不需要 `setCurrentWorkspace`（突变验证：只改回旧缓存条件时该用例失败）。
- `ws.test.ts`：`connectRealtime` 的 status 监听对**连续两次** `running` 推送只触发一次 `serverChanged`；对 `stopped → running` 跃迁触发一次；对 `wsUrl` 变化 retarget 不变；`requestRealtimeRedial()` 触发注册的 handler。
- `ConnectionSettings.test.tsx`：「重新连接」点击 → `restart()` resolve 后 `requestRealtimeRedial()` 被调一次（mock）。

### R6 spec 更新

- `component-guidelines.md` §App shell：补「持久化 id 有效时的冷启动路径：Effect C 无条件初始化，Effect B 只管 socket 生命周期」；修正「`[workspaceId]` effect 注册 handleSnapshot」的描述。
- `state-management.md` §Workspaces：`getCurrentWorkspace` 缓存失效条件改为双 revision；补「`switchWorkspace` 同 id 不 bump 但 `api.setWorkspaceId` 仍执行」。
- `hook-guidelines.md` §WS client lifecycle：status 监听边沿触发规则。

## Acceptance Criteria

- [x] AC1 冷启动（localStorage 有有效 id）→ 顶栏下拉显示该 workspace 为选中（标签 + 勾选），无需任何手动切换。（App.test 冷启动用例；真机由用户复核）
- [x] AC2 冷启动后切到 Issues / 对话 / 项目 / Agents 任一页面，不再出现「未选择 workspace」。（App.test 断言 `getApi().getWorkspaceId() === WID`；真机复核）
- [x] AC3 冷启动后重选同一 workspace 不会无响应：不抛错、状态不变、HTTP client 保持对齐。（App.test 重选同 id 用例）
- [x] AC4 stale id / 全新安装 onboarding / 顶栏切换 三条既有路径不回归。（既有 App.test 用例全绿）
- [x] AC5 supervisor 连续推送多个 `running` 时，socket 只重拨一次；服务端日志不再出现握手级别（<50ms）的 connected/disconnected 抖动。（ws.test 边沿触发用例；真机 `~/.nontica/desktop.log` 复核）
- [x] AC5b 远程模式「重新连接」按钮仍能触发重拨（显式 `retarget` 路径），token 变更后生效。（ConnectionSettings.test 用例）
- [x] AC6 质量门：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿。
- [x] AC7 spec 三处按 R6 更新；不改协议 / Go 端 / preload。

## Out of Scope

- `desktop/electron.vite.config.ts` 的 `strictPort: 5173` 本地开发改动（用户未提交、与本任务无关）。
- supervisor 推送状态的去重 / 节流（main 侧）；本任务只在渲染层做边沿触发。
- `SupervisorStatus` 增加 seq / 实例标识（IPC 契约变更，design §4 选项 B 否决）。
- OnboardingPage 直接调 `setCurrentWorkspace + setWorkspaceId` 而非 `switchWorkspace` 的统一（行为正确，留作后续清理）。
- 多窗口 / 多 renderer 同时持有 `getApi()` 单例的场景。

## Notes

- 复杂任务：需要 `design.md` + `implement.md`（App.tsx effect 结构调整 + store 缓存语义 + ws 边沿触发三处联动）。
- 相关前序任务：`11-30` 的 `0c23b0c`（stale id 路径修复，保持不动）。
- 实现阶段不动 git；提交时只纳入本任务文件（D4）。
