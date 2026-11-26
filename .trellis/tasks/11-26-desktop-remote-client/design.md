# Design — Desktop 远程客户端模式

## 1. 总体

远程模式 = **同一个 renderer、另一组 URL、零本地进程**。

```
desktop.json ─load─▶ Supervisor ─emit SupervisorStatus{mode, state:"remote", wsUrl, httpUrl}─▶ renderer
   │                        │
   │ mode=local              │ mode=remote
   ▼                        ▼
startInner(): migrate→server→daemon     (no children; URLs only)
   │                        │
   └── status 变化 ──▶ connectRealtime(status.wsUrl) / HumanApi(status.httpUrl, token from wsUrl)
```

## 2. 配置（`desktop/src/main/config-merge.ts` + `shared/types.ts`）

```ts
export type DesktopMode = 'local' | 'remote'
export interface DesktopConfig { …; mode: DesktopMode; remote_url: string }
const DEFAULTS = { …, mode: 'local', remote_url: '' }
```

`applyConfigDefaults`：`mode` 非法值回退 `local`；`remote_url` 非字符串回退空。
`parseConfigPatch` 新规则：
- `mode`：必须 `'local' | 'remote'`。
- `remote_url`：string；空允许（local 模式）；非空必须 `new URL()` 成功、protocol ∈ {http:, https:}、无 username/password、无 path（或仅 `/`）、无 search/hash。
- 合并后的 next：`mode === 'remote' && remote_url === ''` → null。
`sanitizeConfig` 透传 `mode`、`remote_url`。

## 3. URL 构造（`desktop/src/main/remote.ts`，纯函数）

```ts
export function buildRemoteUrls(remoteUrl: string, humanToken: string): { httpUrl: string; wsUrl: string } {
  const u = new URL(remoteUrl)
  const wsProtocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
  const httpUrl = u.origin                          // 末尾无斜杠
  const base = wsProtocol + '//' + u.host + '/api/ws'
  return { httpUrl, wsUrl: humanToken ? base + '?token=' + encodeURIComponent(humanToken) : base }
}
export function tokenFromWsUrl(wsUrl: string): string | null   // 读 ?token=，供 HTTP Authorization
export function hostLabel(httpUrl: string): string              // "10.147.17.1:8080"，头部展示
```

## 4. Supervisor（`desktop/src/main/supervisor.ts`）

- `start()` 开头：`const cfg = await loadDesktopConfig(); if (cfg.mode === 'remote') { this.cfg = cfg; this.serverOwned = false; this.setState('remote'); return }`——必须在 `resolveBinaries` 之前（远程控制端机器上可能根本没有 Go 二进制）。
- `emit()/getStatus()`：`mode === 'remote'` 时 `wsUrl/httpUrl` 用 `buildRemoteUrls`；否则沿用 `buildWsUrl/buildHttpUrl`。
- `stop()/killAll()`：remote 下直接 return（无子进程）。
- `restart()`：remote 下只 `emit()`（触发 renderer 重连），不走 stop/start。
- `saveConfig()`：remote 下不写 daemon yaml。
- `SupervisorStatus` 新增 `mode`；`SupervisorState` 新增 `'remote'`；`STATE_LABELS.remote = '远程连接'`；`STATE_TRANSITIONS.remote = ['stopping']`，`stopped` 的出边加 `'remote'`；`remote` 不出现在其他状态的出边里。

## 5. renderer

### 5.1 接上 WS（修复 Q1）

`App.tsx` 挂载时：
```ts
const client = connectRealtime(status.wsUrl, realtimeStore)   // status 来自 getStatus()
return () => client.close()
```
`connectRealtime` 内部已在 `onStatus` 时 `serverChanged()`；URL 变化（切换远程地址）时需要用新 URL——`RealtimeClient` 增加 `retarget(url)`：更新 `opts.url` + `serverChanged()`。`connectRealtime` 的 `onStatus` 回调里比较 `status.wsUrl !== client.url` → `retarget`。

### 5.2 HTTP 鉴权（`api/client.ts`）

```ts
export class HumanApi {
  constructor(private readonly baseUrl: () => string | Promise<string>, private readonly token: () => string | Promise<string | null>) {}
  private async request(...) {
    const token = await this.token()
    headers: { 'content-type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}), ... }
  }
}
getApi(): HumanApi — baseUrl = status.httpUrl; token = tokenFromWsUrl(status.wsUrl)
```

token 已随 `wsUrl` 下发（electron-ui 既有契约），这里不新增明文通道。

### 5.3 头部与 Banner（`App.tsx`）

- `status.mode === 'remote'` → 服务 Badge 文案 `远程：${hostLabel(status.httpUrl)}`，variant 由 WS 态决定（open→success，其他→warning）。
- 连接错误判定（新增纯函数 `features/connection/connection-issue.ts`）：
  - WS 处于 reconnecting 且从未 open 过（`RealtimeClient` 暴露 `everOpened` → store 加 `wsEverOpened`）→ 「无法连接到 <httpUrl>」；
  - 最近一次 HTTP `ApiError.status === 401` → 「token 无效」；
  - Banner 带「打开连接设置」按钮。
- remote 下不渲染「重启服务」与「日志」。

### 5.4 连接设置页（`features/connection/ConnectionSettings.tsx`）

- `AppDialog`（`@non/ui`）：模式 `Select` → 地址 `Input` → token `Input[type=password]`（占位「已设置，留空保持不变」；空字符串且 `has_human_token` 为 true 时不提交该字段）→「测试连接」（`probeConnection(httpUrl, token): Promise<'ok' | 'unauthorized' | 'unreachable'>`，直接 `fetch` `/api/health` 与 `/api/runtimes`，不经 `HumanApi` 单例）→「保存」→ 成功后提示「重新连接后生效」并显示「重新连接」按钮（调 `window.nontica.restart()`，remote 下等价 reconnect）。
- 入口：头部齿轮按钮（`Button variant="ghost" size="sm"`）。
- 所有文案中文。

## 6. CSP（`desktop/src/main/csp.ts`）

首选：`session.defaultSession.webRequest.onHeadersReceived((details, cb) => { if (details.responseHeaders) { 设置 Content-Security-Policy 头 } })`，值 = `meta CSP 去掉 connect-src 后 + connect-src 'self' ${httpUrl} ${wsOrigin}`。验证点：`file://` 加载是否触发 `onHeadersReceived`——需实测；若不触发，退回方案（prd R6 第二条）：meta 里放开 `connect-src` 到任意 origin。两种方案都要在本文件 §9 记录最终选择与理由。

## 7. 模式切换的状态机

```
restart():  // 两种模式统一入口
  if (mode === 'remote') { emit(); return }          // renderer 收到新 wsUrl → retarget
  else 现有逻辑（stop + start）
```
- remote → local：`saveConfig` 后用户点「重新连接」→ `restart()` → 此时 `this.cfg.mode === 'local'` → 走 stop()+start()：`stop()` 在 remote 下 `setState('stopping')`（`remote → stopping` 已在出边表）→ `stopped` → `start()` → `resolveBinaries` → … → running。
- local → remote：`restart()` → `stop()`（杀子进程，`running → stopping → stopped`）→ `start()` → mode=remote → `setState('remote')`（`stopped → remote` 已在出边表）。
- `canTransition` 单测覆盖这两条路径（electron-ui 曾因漏边卡死，见其 prd AC 记录）。

## 8. 托盘（`tray.ts`）

「重启服务」label 在 remote 下改「重新连接」，动作都是 `restartServices()`。

## 9. 取舍

- 不把 token 放进新的 IPC 通道：token 已在 `wsUrl`，再开一条只会多一个明文出口。
- 不用 `?token=` 给 HTTP：server 的 `HumanAuth`（非 WS）只认 header，改 server 不在本任务范围。
- CSP 优先运行期注入：保留最小权限；退回方案的风险论证见 prd R6。（实现后在此记录最终选择。）

## 10. 兼容与回滚

- 旧 `desktop.json` 无 `mode` → local，行为不变。
- 纯新增 + 接上原本未接的 WS 调用：若 Q1 证实 renderer 此前从未连过 WS，本任务是「修复 + 新功能」合一，提交信息要写明。
- 回滚 = revert；配置文件新字段对旧版本是未知字段，会被 `applyConfigDefaults` 忽略。
