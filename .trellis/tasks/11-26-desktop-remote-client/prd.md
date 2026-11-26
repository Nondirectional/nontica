# Desktop 远程客户端模式：连接远程 nontica server 而不托管本地进程

父任务：`.trellis/tasks/11-26-remote-control/`（D1–D5 见其 prd）。前置：`11-26-server-expose`（server 非回环强制 token 的行为）。

## Goal

让另一台 ZeroTier 设备上的 nontica Electron 以「远程客户端」身份工作：只填 server 地址与 human token，不启动 migrate / server / daemon 任何本地进程，任务列表、消息流、新建、取消、插话全部可用；与本机托管模式可随时切换。

## Background（已核实，commit b7e125f）

- **URL 全部写死回环**：`desktop/src/main/supervisor-logic.ts:188-197` `buildWsUrl(port, humanToken)` = `ws://127.0.0.1:${port}/api/ws`（token 非空追加 `?token=`）、`buildHttpUrl(port)` = `http://127.0.0.1:${port}`；`SupervisorStatus.wsUrl/httpUrl` 由此生成（`desktop/src/shared/types.ts`）。
- **renderer 取址路径**：`desktop/src/renderer/src/api/client.ts:77-83` `getApi()` 单例，`baseUrl` = `window.nontica.getStatus().httpUrl`；`HumanApi.request` 只发 `content-type`，**不带 Authorization**（token 只在 WS URL 里）。
- **WS 客户端**：`desktop/src/renderer/src/realtime/ws.ts` `RealtimeClient`（指数退避 1s→30s + 抖动；`serverChanged()` 在 status 变 running/degraded 时由 `connectRealtime(url, store)` 触发重连；首帧 `ui:snapshot` 后对选中任务 `ui:subscribe{after_seq}` 续传；`ui:ping`→`ui:pong`）。`connectRealtime` 在仓库里**没有任何调用方**（仅 `ws.test.ts`）——WS 实际连接目前是断的（见 Open Questions Q1）。
- **CSP**：`desktop/src/renderer/index.html:6-7` `connect-src 'self' ws://127.0.0.1:* ws://localhost:* http://127.0.0.1:* http://localhost:*`；`.trellis/spec/frontend/directory-structure.md:53` 规定「新增远程 origin 必须显式加进去」。
- **IPC sender 白名单**：`desktop/src/main/ipc.ts:15-29` `senderAllowed` 只放行 `file://` / `ELECTRON_RENDERER_URL` / 回环 origin——远程模式不影响（页面仍从 `file://` 加载）。
- **配置**：`desktop/src/main/config-merge.ts` `DesktopConfig {database_url, port, daemon_token, human_token, max_concurrent, pi_executable}`（子任务 A 会加 `bind_addr`）；`~/.nontica/desktop.json` 0600。
- **UI**：`desktop/src/renderer/src/App.tsx` 头部 = runtime 在线态 + 服务状态 Badge + WS 态 + 「重启服务」(仅 degraded/db-unreachable) + 「日志」；无设置页（README 已知限制：改配置请手编 `desktop.json`）。`@non/ui` 有 `NavItem/PageHeader/Input/FormField/Select/AppDialog/Badge/StatusDot/Banner`。
- **进程**：`desktop/src/main/index.ts:48-82` `new Supervisor(...)` → `registerIpc` → `createTray` → `createWindow` → `supervisor.start(...)`。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | **模式是配置而非启动参数**：`desktop.json` 新增 `mode: "local" \| "remote"`（默认 local，旧文件行为不变） | 设计选择 |
| D2 | 远程模式 **不创建子进程**，但保留 `SupervisorStatus` 这条 IPC 契约——新增 `mode` 字段，远程态下 `state="remote"`、`wsUrl/httpUrl` 指向远程 | 最小化 renderer 改动 |
| D3 | HTTP 请求带 `Authorization: Bearer <human_token>`（非空时）；WS 继续 `?token=`（浏览器 WebSocket 无法带 header） | 父任务 D3 |
| D4 | token 只存 `~/.nontica/desktop.json`（0600），渲染层经 `getConfig()` 只见 `has_human_token`，**永不下发明文**（`wsUrl` 含 token 是 electron-ui 既有契约，本任务不新增第二条明文通道） | 沿用 A 的脱敏口径 |
| D5 | CSP `connect-src` **不在 meta 里放开**；由 main 在运行期按配置的远程 origin 注入，覆盖 `index.html` 的 meta | 设计选择（见 design §6） |
| D6 | 设置页首期只做「连接」一屏：模式切换、server 地址、human token、连接测试；本机托管的字段仍手编文件 | 控制范围 |

## Requirements

### R1 配置与模式（main）

- `DesktopConfig` 新增 `mode`（`"local" | "remote"`，默认 `"local"`）、`remote_url`（string，默认 `""`）；`human_token` 复用。
- `parseConfigPatch`：`mode` 必须是两值之一；`remote_url` 非空时须是合法 `http(s)://host[:port]`（无 userinfo / path / query / fragment）；合并后 `mode="remote"` 且 `remote_url` 为空 → null。
- 保存后需要「重新连接」才生效：`saveConfig` 返回新配置，renderer 提示「已保存，重新连接后生效」并提供按钮（调 `window.nontica.restart()`，remote 下等价 reconnect）。

### R2 SupervisorStatus 扩展（shared/types.ts）

- 新增 `mode: "local" | "remote"`；`SupervisorState` 新增 `"remote"`（语义：远程客户端模式，不托管进程）。
- 远程态下：`state="remote"`、`reason=null`、`serverOwned=false`、`wsUrl`/`httpUrl` 由 `remote_url` + token 推导、`message=""`。

### R3 连接管理与鉴权（main + renderer）

- main 新增 `remote.ts`（纯函数）：`buildRemoteUrls(remoteUrl, token) → {httpUrl, wsUrl}`（`http→ws`、`https→wss`、末尾去 `/`、WS 追加 `/api/ws[?token=]`）、`tokenFromWsUrl(wsUrl)`、`hostLabel(httpUrl)`。
- `Supervisor.start()`：remote → 跳过 `startInner`（含 `resolveBinaries`），直接 emit `remote` 状态；`stop()`/`killAll()`/`restart()`/`saveConfig()` 在 remote 下为 no-op / 仅 emit。
- renderer `HumanApi`：`request` 在 token 非空时加 `Authorization` 头；token 来自 `tokenFromWsUrl(status.wsUrl)`（不新增 IPC）。
- `connectRealtime(status.wsUrl, store)` 在 `App.tsx` 挂载时调用（修复当前无调用方的问题，见 Q1）；`RealtimeClient` 增加 `retarget(url)`，`wsUrl` 变化时切换。

### R4 连接状态与错误提示（renderer）

- 头部：远程模式下「服务」Badge 显示「远程：<host>」；WS 态照常。
- 连接失败（WS 从未 open 且进入重连；或 HTTP 401）→ Banner 提示「无法连接到 <url>」/「token 无效（401）」+「打开连接设置」按钮。
- 远程模式下隐藏「重启服务」按钮与「日志」抽屉（无本地进程）。

### R5 连接设置页（renderer，`features/connection/ConnectionSettings.tsx`）

- 字段：模式（Select：本机托管 / 远程客户端）、server 地址（Input，占位 `http://10.147.17.1:8080`）、human token（password Input，仅显示是否已设置；留空 = 不改）、「测试连接」（`GET /api/health` + `GET /api/runtimes` 带 Authorization → ok / unauthorized / unreachable 三态）、「保存」。
- 保存 → `window.nontica.saveConfig(patch)` → 成功提示 + 「重新连接」。
- 入口：头部齿轮按钮（两种模式都显示）。

### R6 CSP（main）

- `index.html` meta CSP 的 `connect-src` 去掉回环枚举；由 `session.defaultSession.webRequest.onHeadersReceived` 对页面响应注入 CSP（`connect-src 'self' <httpUrl> <wsUrl 的 origin>`）；remote 切换后重新注入。
- 若 Electron 对 `file://` 不触发 `onHeadersReceived`（实现时验证），退回方案：meta CSP 写 `connect-src 'self' ws://*:* http://*:* https://*:* wss://*:*`，并在 design §9 记录取舍（页面只从 `file://` 加载自身脚本，CSP 主要防 XSS 后外联；放开 connect-src 的风险可接受但需写明）。

### R7 托盘

- 远程模式下托盘「重启服务」改为「重新连接」；「退出」不变。

## Acceptance Criteria

- [ ] AC1 `desktop.json` 无 `mode` 字段 → 启动行为与现在完全一致（本机托管）；`mode="remote"` + `remote_url` → 不出现 migrate/server/daemon 子进程（`ps` 无 `nontica-server` / `nontica daemon`），头部显示「远程：<host>」。
- [ ] AC2 远程模式连接目标机（A 完成后）：列表出现任务、点开任务实时追加消息、`Ctrl+R` 后续传完整（复用 electron-ui 的 AC5–AC7 口径）。
- [ ] AC3 远程模式下新建 / 取消 / 插话成功（HTTP 带 Authorization）；目标机 daemon 执行。
- [ ] AC4 token 错误：WS 被拒（401）或 `GET /api/runtimes` 401 → Banner「token 无效」+ 打开设置入口；不出现无限 toast。
- [ ] AC5 server 不可达：WS 一直 `reconnecting`，头部显示「重连中」，Banner「无法连接到 <url>」；恢复后自动连上并收到 snapshot。
- [ ] AC6 连接设置页：切换模式 / 填地址 / 填 token / 测试连接三态 / 保存 → 提示「重新连接后生效」→ 点「重新连接」后新地址生效（`wsUrl` 变化，WS 重连）。
- [ ] AC7 本机托管 ↔ 远程来回切换：Supervisor 正常走 start/stop（状态机不卡死，`canTransition` 不抛「非法状态转移」），local 回来后子进程被重新拉起。
- [ ] AC8 质量门：`pnpm -C desktop exec tsc --noEmit` 0 错误；`pnpm -C desktop test` 全绿（新增 `remote.test.ts`、`config-merge.test.ts` 补 mode/remote_url、`ConnectionSettings` 组件测试）；`pnpm -C desktop build` 通过；`NONTICA_ACCEPT=1` 集成测试现有 7 例全过（local 模式回归）。
- [ ] AC9 README「桌面应用」章节：两种模式说明、`desktop.json` 新字段、ZeroTier 场景示例。

## Out of Scope

- 多个远程 profile / 切换历史。
- TLS 证书校验策略（https 公网证书默认校验；自签走 `NODE_EXTRA_CA_CERTS`，不做 UI）。
- Web / CLI 控制端。
- 目标机侧的任何改动（由 A / A' 负责）。

## Open Questions

- **Q1（实现前必须确认）**：`connectRealtime` 在 HEAD 没有调用方，渲染层 WS 当前是否真的没连？electron-ui 的 AC5「WS 实时」验收用的是「Go WS 客户端 + 真实 server」——即 server 侧推送被验证了，renderer 侧只有 ws 单测，**renderer 可能从未真正建立过 WS**。B 的 R3 最后一条就是把它接上；这也会让 electron-ui 的 AC6/7/8/10/11「未真机点验」首次得到检验。若实际已通过别的路径连接（实现时用 DevTools Network 证实），则删除本条。
