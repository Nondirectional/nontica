# Design — Electron 桌面 UI（React + @non/ui）

对应 `prd.md` 的 R1–R6、AC1–AC14。本文只记技术设计；执行顺序见 `implement.md`。

## 1. 总体架构

```
┌──────────────────────── Electron ────────────────────────┐
│ main (Node)                                               │
│  ├─ supervisor.ts        进程托管状态机（见 §4）            │
│  ├─ config.ts            ~/.nontica/desktop.json 读写      │
│  ├─ log.ts               ~/.nontica/desktop.log 行缓冲     │
│  ├─ tray.ts              托盘 / 生命周期                    │
│  └─ ipc.ts               contextBridge 白名单 API          │
│ preload (contextBridge)                                  │
│ renderer (React, sandbox, 无 nodeIntegration)              │
│  ├─ api/client.ts        fetch 封装（人类 API）             │
│  ├─ realtime/ws.ts       WS 客户端 + 重连 + subscribe       │
│  ├─ store/               任务/消息/runtime 归约（useSyncExternalStore）│
│  └─ features/tasks/      列表 / 详情 / 消息流 / 新建对话框   │
└───────────────────────────────────────────────────────────┘
          │ spawn + env                │ HTTP / WS (127.0.0.1:port)
          ▼                            ▼
   nontica-server ◄── daemon ──► nontica (CLI) ──► pi --mode rpc
          │
     Postgres（外部，D9）
```

边界原则：

- **main 只管进程与文件**，不理解业务；**renderer 只管业务**，通过 HTTP/WS 访问 server。两者之间只有少量 IPC 通道（§4.4）。
- 所有实时状态以 **WS 事件为唯一事实来源**（D2：零 HTTP 轮询）。HTTP 只用于写操作；读取全部由 `snapshot` + 增量事件覆盖。
- `@non/ui` 组件只做展示；数据层不依赖组件库。

## 2. 后端：人类侧 WS（R1）

### 2.1 端点与鉴权

- `GET /api/ws`。**不能直接复用 `HumanAuth` 中间件**：浏览器 `WebSocket` API 不能带自定义 header，带 token 的场景需支持 `?token=`。实现：`appmw.HumanAuthWS`（先看 `Authorization` header，再回退 `token` query），在 upgrade **之前**完成校验，失败返回普通 401。
- `human_token` 为空时（默认）不鉴权，与现有行为一致。
- **Origin 白名单（实现期补充）**：`HUMAN_TOKEN` 为空时，唯一拦在「任意网页 ↔ 全部任务转录」之间的就是 Origin 检查——跨站 WebSocket 握手不受 CORS 约束，恶意页面可直接连 `ws://127.0.0.1:8080`。因此 `uiws.Hub.CheckOrigin` 只放行 loopback origin（`127.0.0.1` / `localhost` / `*.localhost` / `[::1]`，dev server）、`file://`（打包后 Electron renderer）与无 `Origin` 的非浏览器客户端（CLI / 测试）。原先「无 cookie 故不需 Origin 检查」的威胁模型是错的（审阅发现）。

### 2.2 帧格式

复用 `protocol.Message` 信封（`{"type","payload"}`，`internal/protocol/messages.go:10`），新增人类侧类型常量，用 `ui:` 前缀（与 `daemon:` 命名风格一致、namespace 不混淆）：

| type | 方向 | payload | 何时 |
|---|---|---|---|
| `ui:snapshot` | ↓ | `{tasks, runtimes, agents}` | 连接建立后立即；各为对应 `*Response` 数组 |
| `ui:task` | ↓ | `taskResponse` | 任务行任何变化（客户端按 id upsert） |
| `ui:messages` | ↓ | `{task_id, messages: messageResponse[]}` | 新消息落库 / `subscribe` 补发 |
| `ui:runtime` | ↓ | `runtimeResponse` | runtime 注册 / 上下线 |
| `ui:agent` | ↓ | `agentResponse` | agent 创建（含 CLI 创建的） |
| `ui:ping` / `ui:pong` | 保活 | — | 服务端每 20s ping，客户端回 pong；3 次无回应逐出 |
| `ui:subscribe` | ↑ | `{task_id, after_seq}` | 请求补发 `seq > after_seq` 的历史消息 |

### 2.3 事件源（挂钩点）

原则：**先提交，后通知**；通知失败只记日志，不影响请求结果（沿用 `finalizeClaimDelivery` 的「先持久化后通知」）。

| 事件 | 挂钩位置 | 推送内容 |
|---|---|---|
| `ui:task` | `CreateTask`（`task.go:45`）插入后 | 新任务 |
| `ui:task` | `ClaimTasks`（`daemon.go:230`）claim 成功的每个 task | `dispatched` |
| `ui:task` | `StartTask`（`daemon.go:331`） | `running` |
| `ui:task` | `CancelTask`（`task.go:251`） | `cancel_requested_at` 置位 / `queued` 直接取消 |
| `ui:task` | `AckTaskCancelled`（`daemon.go:527`） | `cancelled` |
| `ui:task` | `CompleteTask` / `FailTask`（`daemon.go:440/482`） | 终态 + 重试产生的子任务（各一帧） |
| `ui:messages` | `ReportTaskMessages`（`daemon.go:377`）落库后 | 新插入的行 |
| `ui:runtime` | `DaemonRegister`（`daemon.go:23`） | 新注册的 runtime |
| `ui:runtime` | `DaemonHeartbeat` / WS 心跳中 status 变化 | online / offline |
| `ui:task` ×N + `ui:runtime` ×M | sweeper（`cmd/server/runtime_sweeper.go`）：`MarkStaleRuntimesOffline` / `FailTasksForOfflineRuntimes` / `ReclaimStaleActiveTasks` / `requeueFailedTasks` | 每个受影响的行各一帧 |
| `ui:agent` | `CreateAgent`（`agent.go:23`） | 新 agent |

实现形态：扩展 `handler.Notifier` 接口（`notifier.go:15`），新增 `NotifyTaskUpserted(task taskResponse)`、`NotifyTaskMessages(taskID string, msgs []messageResponse)`、`NotifyRuntimeUpserted(rt runtimeResponse)`、`NotifyAgentUpserted(a agentResponse)`。sweeper 已持有 `*handler.Handler`，通过新增的导出方法（如 `h.NotifyTasksChanged(ctx, ids ...pgtype.UUID)`，内部重新读行后广播）调用，避免 sweeper 依赖 DTO 细节。

### 2.4 SQL 改动

- `CreateTaskMessages`（`pkg/db/queries/task_message.sql:5`）：`:execrows` → `:many`，末尾加 `RETURNING *`。`ON CONFLICT (id) DO NOTHING` 下冲突行不会返回——重复上报不会二次推送，语义正确。`ReportTaskMessages` 的响应 `created` 改为 `len(rows)`，协议不变。
- 这是唯一的 schema 零改动变更（无新迁移）。

### 2.5 Hub

新增 `internal/uiws`，结构对照 `internal/daemonws/hub.go`（451 行）：
- 客户端集合 + 读写 pump + 每客户端有界发送队列（cap 64）；**队列满即逐出**（at-most-once，客户端重连后靠 `snapshot` + `after_seq` 补齐）。
- 写超时 10s；`ClientCount()` 供健康排查；`Close()` 在 `http.Server.Shutdown` 之前调用（与 daemon hub 同样顺序，`main.go:85-88`）。
- `snapshot` 的顺序保证（实现期修正，比原描述更强）：`register`（持锁进入 `buffering`）→ 调 `SnapshotFunc` 渲染 → 快照 `trySend` → `flushPending`（持锁退出 `buffering`，把渲染期间 `Broadcast` 攒进 `pending` 的帧按序入队）→ 启动 pump。期间广播的帧**既不会丢（进 pending）也不会越序（pump 未启动）**；`buffering` 的读写全部在 `hub.mu` 下，避免 `Broadcast` 在 RLock 下读到零值。回归测试 `TestSnapshotPrecedesFramesBroadcastDuringRender` + 压力测试 `TestSnapshotFirstUnderConcurrentBroadcast`。
- 心跳触发的 `ui:runtime` 经 `Handler.notifyRuntimeHeartbeat` 节流：status 变化立即推，否则 30s 一次（否则每 5s 心跳会给所有 UI 客户端全量广播同一行）。
- `ui:subscribe` 处理：读 `ListTaskMessages(after_seq)`，一次 `ui:messages` 发出；单次上限 2000 行（超出分多帧，按 seq 连续）。

### 2.6 与 daemon hub 的关系

两个 hub、两个端点、互不引用；`Handler` 同时持有两者。daemon 侧协议与行为**零改动**（除 `ReportTaskMessages` 内多一次广播）。

## 3. 渲染进程数据层（R3–R5）

### 3.1 store

单一 `RealtimeStore`（`useSyncExternalStore`），三个 Map：`tasks`、`messagesByTask`、`runtimes`、外加 `agents`。

- `ui:snapshot`：**替换**整个 Map（对账）；之后 `ui:task` / `ui:runtime` / `ui:agent` 按 id upsert。
- `ui:messages`：按 `task_id` 追加，**按 seq 去重排序**（同一 seq 以后到者覆盖前到者，等价幂等）。
- 连接状态 `wsState ∈ connecting | open | reconnecting`，UI 显示。
- 选择器用稳定引用（Map 仅在变更时新建），避免全列表重渲染。

### 3.2 WS 客户端

- `new WebSocket(url)`，`url` 由 main 通过 IPC 提供的 `port` 拼出（`ws://127.0.0.1:${port}/api/ws[?token=]`）。
- 指数退避重连（1s 起 ×2，封顶 30s，±20% 抖动），`open` 后无需手动重订阅：`snapshot` 已包含全量任务；**当前打开的详情页**需补发消息——重连时对「正在查看的 task」发 `ui:subscribe{after_seq: 本地最大 seq}`；若本地无该任务消息则 `after_seq: 0`（全量）。
- 监听 main 的 `server-status` IPC：server 重启 → 主动 `close()` 并重新连接。

### 3.3 消息流渲染

- 虚拟化：首期用 CSS `content-visibility: auto` + 「只渲染最近 N=500 条，向上加载更多」的轻量策略；若实测卡顿再升级 `@non/ui` 提供虚拟列表（D1 允许）。
- Markdown：`react-markdown` + `remark-gfm`；代码高亮 `shiki`（按需加载语言包，首期只注册 js/ts/bash/json/go/python）。
- 工具调用配对：`tool_use` 与同 `call_id` 的 `tool_result` 合并为一个可展开行；未配对的单独渲染。
- 增量渲染：同一条 `text` 若后续 `ui:messages` 带来同 `seq` 的更新（目前 daemon 不会更新已落库行，但 store 层按幂等处理）。

## 4. main 进程：进程托管（R2）

### 4.1 二进制解析

```
resolveBin(name):
  packaged:  join(process.resourcesPath, 'bin', name)
  dev:       join(appRoot, 'desktop', 'bin', name)   // appRoot 由 env NONTICA_REPO 注入或向上查找 go.mod
```
三个二进制：`nontica-server`、`nontica`（CLI/daemon）、`nontica-migrate`。任一缺失 → supervisor 状态 `unavailable`，UI 显示「请运行 make build-desktop」。

### 4.2 配置

`~/.nontica/desktop.json`（0600）：

```json
{
  "database_url": "",          // 空 → 回退 env DATABASE_URL
  "port": 8080,
  "daemon_token": "<首启随机 32B hex>",
  "human_token": "",           // 空 = 不鉴权
  "max_concurrent": 4,
  "pi_executable": "pi"
}
```
渲染进程不可直接读写文件；由 preload 暴露 `getConfig()`（脱敏：不含 token 明文，仅 `has_token` 布尔）与 `saveConfig(partial)`。

### 4.3 启动序列与状态机

状态：`unavailable → stopping → stopped → migrating → starting-server → waiting-health → starting-daemon → running`，异常分支 `degraded`（进程退出）、`db-unreachable`（迁移失败）。

```
start():
  cfg = loadConfig()
  dsn = cfg.database_url || process.env.DATABASE_URL
  if !dsn → state=db-unreachable, reason='no-dsn'
  run migrate: nontica-migrate -dsn dsn   (exit≠0 → db-unreachable)
  probe = GET http://127.0.0.1:${port}/api/health  (timeout 1s)
  # 判据（实现期修正）：nontica 的 Health 只返回 200 {"status":"ok"}，无 version / db 字段
  # （internal/handler/handler.go）。原稿写 db.user_version，是因为本机 8080 上的
  # nginx 反代服务恰好返回 {"status":"ok","version":…,"db":{"user_version":6}}，被误当
  # 成 nontica；照原稿实现会把冒牌货当 nontica 复用。现在：status===200 且 body 恰为
  # {"status":"ok"}（不含 db / version）→ nontica。
  if verdict == 'nontica':
       serverOwned = false      # 复用已有 nontica server（AC3）
  else if verdict == 'foreign' (有响应但非 nontica 形状):
       → state=degraded, reason='port-in-use'; serverOwned=false
  else if TCP 端口有监听但 health 无响应 (portListening):
       → state=degraded, reason='port-in-use'
  else:  # refused
       spawn nontica-server (env: DATABASE_URL, PORT, BIND_ADDR=127.0.0.1, DAEMON_TOKEN, HUMAN_TOKEN)
       serverOwned = true; wait health ≤15s (轮询 250ms，由 main 负责，不是 renderer 轮询)
  spawn nontica daemon start --foreground
       (env: NONTICA_SERVER_URL=http://127.0.0.1:${port}, NONTICA_DAEMON_TOKEN,
             HOME 原样；max_concurrent / pi_executable 通过应用生成的
             ~/.nontica/desktop-daemon.yaml 用 --config 传入，避免 env 不支持)
  on both 'exit' → state=degraded, 记录 exit code
```

- 子进程 `detached: false`，stdout/stderr 以行单位写入 `~/.nontica/desktop.log`，前缀 `[server]` / `[daemon]` / `[migrate]`，同时保留最近 500 行环形缓冲供 IPC `readLog(tail)` 读取。
- `restart()`：按停止顺序（§4.5）后再 `start()`；`serverOwned=false` 时不重启 server，只重启 daemon。
- 优雅关停：daemon 发 `SIGTERM` → 等待 ≤35s（daemon 自身 30s 宽限，AC9 已验证）→ 超时 `SIGKILL`；server `SIGTERM` → ≤10s。Windows 用 `taskkill`（首期只保证 Linux）。

### 4.4 IPC 通道（preload `contextBridge`）

暴露为 `window.nontica`：

| 方法 | 方向 | 用途 |
|---|---|---|
| `getStatus()` / `onStatus(cb)` | main→renderer | 托管状态机、`port`、`wsUrl`、`serverOwned`、`lastError` |
| `restart()` / `quit()` | renderer→main | 托盘同款操作 |
| `selectDirectory(defaultPath)` | renderer→main | `dialog.showOpenDialog({properties:['openDirectory']})` |
| `getConfig()` / `saveConfig(partial)` | 双向 | §4.2（脱敏） |
| `readLog(tail)` | renderer→main | 日志尾部 |

安全：`contextIsolation: true`、`nodeIntegration: false`、`sandbox: true`、preload 只 `contextBridge.exposeInMainWorld`；CSP `default-src 'self'`，WS 连 `ws://127.0.0.1:*`。

### 4.5 生命周期（D7）

- `app.requestSingleInstanceLock()` 失败则退出并聚焦已有实例。
- 窗口 `close` 事件 → `event.preventDefault(); win.hide()`。
- 托盘菜单：显示主窗口 / 重启服务 / 退出。
- 退出：`stop()`（daemon → server）→ `app.quit()`。托盘退出才触发；`before-quit` 做同样清理（系统关机 / `Cmd+Q`）。

## 5. 工程结构（R6）

```
desktop/
  package.json            独立 package（不进 pnpm workspace；无 workspace）
  electron-builder.yml    extraResources: [{from: bin, to: bin}]；linux AppImage 优先
  vite.config.ts          renderer 构建（含 @non/ui 必配 optimizeDeps）
  electron.vite.config.ts main/preload 构建（或 vite-plugin-electron 的多入口）
  src/main/  supervisor.ts config.ts log.ts tray.ts ipc.ts index.ts
  src/preload/index.ts
  src/renderer/
    index.html  main.tsx  index.css
    api/client.ts  realtime/ws.ts  store/realtime.ts
    features/tasks/{TaskList,TaskDetail,MessageStream,NewTaskDialog}.tsx
    components/AppShell.tsx  providers.tsx
  bin/                    gitignore；Makefile build-desktop 产出
  dist/ release/          gitignore
```

- 依赖：`electron`、`electron-builder`、`vite-plugin-electron`、`react`/`react-dom@19`、`@non/ui`、`@tailwindcss/vite`、`@vitejs/plugin-react`、`react-markdown`、`remark-gfm`、`shiki`、`vitest`、`@testing-library/react`。
- `@non/ui` 版本：升级组件库后打 **`v0.6.0`** tag 并**推送到远端**（当前远端无 tag，已核实），nontica 引用 `github:Nondirectional/non-ui-kit#v0.6.0`；本地开发期用 `file:../../non-ui-kit` 且不提交。若最终未改组件库，则引用 `v0.5.0` 并补推 tag。
- Makefile 新增：`build-desktop`（三个 `go build -o desktop/bin/...`）、`desktop-dev`、`desktop-dist`。
- `.gitignore` 追加：`/desktop/bin/`、`/desktop/node_modules/`、`/desktop/dist/`、`/desktop/release/`。

## 6. 兼容与回滚

- 后端改动对 daemon **协议兼容**（无新帧、无字段变更）；`ReportTaskMessages` 响应字段不变。回滚：revert 后端提交即可，daemon 不受影响。
- `desktop/` 是纯增量目录，删除即回滚；Makefile/.gitignore 改动可独立 revert。
- `desktop.json` 缺字段用默认值补齐（读时 merge），不因升级破坏旧配置。

## 7. 已知取舍

- 不做虚拟列表（首期）→ 超长任务（>1000 条消息）可能卡顿，届时升级 @non/ui。
- `ui:subscribe` 补发上限 2000 行/帧：更长历史分帧，客户端按 seq 拼接。
- 复用已有 server 时不校验其 `DAEMON_TOKEN` 与本地配置一致：若不一致 daemon 注册会 401 → 状态 `degraded` + 日志可见；首期接受。
- 仅保证 Linux 打包；mac/win 留 electron-builder 配置壳。
