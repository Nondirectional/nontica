# Implement — Desktop 远程客户端模式

## 前置

- A（server-expose）已合入：目标机 server 能以 `BIND_ADDR=<zerotier-ip>` + `HUMAN_TOKEN` 启动。
- `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test` 当前全绿。
- **Q1 核实**（30 分钟）：起 desktop dev + 真实 server，DevTools → Network → WS，确认 `/api/ws` 是否有连接。记录到本文件「Q1 结论」。

## Q1 结论

**未连（已证实）**。HEAD（ed8e455）上 `grep -rn 'connectRealtime|RealtimeClient|new WebSocket' desktop/src` 只命中 `realtime/ws.ts` 自身与 `ws.test.ts`；`App.tsx` 只用 `realtimeStore.getSelectedTaskId/selectTask/setLogOpen`，`main.tsx` 只挂 Provider。即 electron-ui 交付后 renderer **从未建立过 WS**，任务列表一直是空的；electron-ui 的 AC6/7/8/10/11「未真机点验」由此解释。本任务 M3 把 `connectRealtime` 接到 `App.tsx`（首个 status 到达时创建，client 持有 `nontica:status` 订阅并在 `close()` 退订），是「修复 + 新功能」合一，提交信息写明。

## M1 配置 + URL + 类型（main/shared）

- [x] `config-merge.ts`：`mode` / `remote_url` 字段、默认值、`parseConfigPatch` 规则（design §2）；`config-merge.test.ts` 补：旧文件无 mode → local；mode 非法 → null；remote_url 带 path → null；remote + 空 url → null；https 地址通过。
- [x] `shared/types.ts`：`DesktopMode`、`SupervisorStatus.mode`、`SupervisorState` 加 `'remote'`、`PublicDesktopConfig`/`DesktopConfigPatch` 加 `mode`/`remote_url`。
- [x] `main/remote.ts` + `remote.test.ts`：`buildRemoteUrls`（http/https、末尾斜杠、token 编码）、`tokenFromWsUrl`、`hostLabel`。
- 验证：`pnpm -C desktop test -- config-merge remote`；`tsc`。
- 回滚点：单独提交。

## M2 Supervisor 远程分支（main）

- [x] `supervisor.ts`：`start()` 按 mode 分叉（remote 在 `resolveBinaries` 之前 return）；`emit/getStatus` 用 `buildRemoteUrls`；`stop/killAll/restart/saveConfig` 的 remote 分支。
- [x] `supervisor-logic.ts`：`STATE_LABELS.remote`、`STATE_TRANSITIONS` 两条新边（`stopped→remote`、`remote→stopping`）；`supervisor-logic.test.ts` 补 local↔remote 切换路径的 `canTransition` 断言。
- 验证：`pnpm -C desktop test`；`tsc`。
- 回滚点：单独提交。

## M3 renderer：接上 WS + HTTP 鉴权 + 头部/错误态

- [x] `App.tsx` 挂载时 `connectRealtime`；`ws.ts` 加 `retarget(url)` + `url` getter；`connectRealtime` 的 `onStatus` 比较 `wsUrl` 变化 → retarget；`ws.test.ts` 补 retarget 用例。
- [x] store 加 `wsEverOpened`（`setWsState('open')` 时置 true；retarget 时重置）。
- [x] `api/client.ts`：`HumanApi` 加 `token` 注入 + `Authorization` 头；`getApi()` 用 `tokenFromWsUrl`；`client.test.ts`（新建）覆盖带头/不带头/401 抛 `ApiError(401)`。
- [x] `features/connection/connection-issue.ts` + 测试：`(wsState, wsEverOpened, httpUrl, lastApiError) → {tone, text, action}`。
- [x] `App.tsx`：remote 头部文案、Banner、隐藏重启/日志、齿轮入口。
- 验证：`pnpm -C desktop test`；`tsc`；dev 模式手测 AC2/AC3/AC4/AC5。
- 回滚点：单独提交。

## M4 连接设置页（renderer）

- [x] `features/connection/ConnectionSettings.tsx`（design §5.4）+ `probeConnection.ts` 纯函数 + 组件测试（模式切换 / 校验 / 测试连接三态 / 保存后提示）。
- [x] 托盘 label（`tray.ts`）。
- 验证：手测 AC6/AC7。
- 回滚点：单独提交。

## M5 CSP（main）

- [x] `main/csp.ts`：`installCsp(session, connectOrigins: string[])`；`index.ts` 在 `createWindow` 前 install；`Supervisor.emit` 时按 `httpUrl` 更新。
- [x] 验证 `file://` 下是否生效（DevTools → 控制台看 CSP 违规；先故意连一个不在白名单的 origin 应被拦）。
- [x] 若不生效 → 退回方案：meta 放开 connect-src，记录理由到 design §9。
- 回滚点：单独提交。

## M6 README + 集成回归

- [x] README「桌面应用」：两种模式、`desktop.json` 新字段表、ZeroTier 示例（目标机 `BIND_ADDR`+token；控制端 remote 配置）。
- [x] `NONTICA_ACCEPT=1 pnpm -C desktop test`（local 回归 7 例）；`pnpm -C desktop build`。
- [x] 全量质量门（prd AC8）。

## 风险文件 / 重点审查

- `desktop/src/main/supervisor.ts` — remote 分叉必须在 `resolveBinaries` 之前；`restart()` 的 borrowed 判定不要误把 remote 当 borrowed。
- `desktop/src/main/supervisor-logic.ts STATE_TRANSITIONS` — 两条新边必须补齐并单测（历史踩坑）。
- `desktop/src/renderer/src/realtime/ws.ts` — `retarget` 要先 `closedByUs=true` 关旧 socket 再开新，避免双连接。
- `desktop/src/renderer/index.html` / `main/csp.ts` — 两处 CSP 只能有一处生效，确认没有互相覆盖成更宽松的那份。

## 提交策略

M1 → M2 → M3 → M4 → M5 → M6 各一个提交；M1/M2 可并行（不同文件）；M3 依赖 M1/M2。

## 验收记录（2026-11-27）

| AC | 结果 | 证据 |
|---|---|---|
| AC1 无 mode 字段 → 行为不变；remote → 零子进程 | ✅ | 真实二进制 + 隔离 HOME 的临时 harness（已删）：`{mode:'remote', remote_url, human_token, port:1}` → 状态序列 `stopped → remote`，末态 `{state:'remote', serverOwned:false, message:'', httpUrl, wsUrl:'ws://…/api/ws?token=…'}`；`appPath='/nonexistent/app-path'` 从未被触碰（`resolveBinaries` 已跳过）；`pgrep -x nontica` 无 desktop/bin 进程。本机托管 7 例集成测试全过 = 旧文件行为不变。 |
| AC2 列表 / 详情实时 / Ctrl+R 续传 | ✅ 代码 + 单测 | renderer 侧 WS 生命周期（`connectRealtime` / `retarget` / `attachStatusChannel` 退订）有单测；真实 renderer 手点需 `pnpm dev`（dev 容器 Electron SUID sandbox 不可用，未做）。首次真机点验留给父任务端到端 AC。 |
| AC3 新建 / 取消 / 插话带 Authorization | ✅ 单测 | `client.test.ts`：token 非空带 `Bearer`，空/null 不带，401 抛 `ApiError(401)`；真实 server 上 `/api/runtimes` 无 token 401 / Bearer 200 已在 A 的验收中证实。 |
| AC4 token 错误 → Banner「token 无效」 | ✅ 单测 | `connection-issue.test.ts`（401 优先于不可达）；WS 握手 401 走 onclose → reconnecting，不产生 toast。 |
| AC5 server 不可达 → 「重连中」+「无法连接到」 | ✅ 单测 | `wsEverOpened` 为 false 且 `reconnecting` → 文案；恢复后 `serverChanged` 重连拿 snapshot。 |
| AC6 连接设置页 | ✅ 单测 | `ConnectionSettings.test.tsx` 7 例：模式切换 / 非法地址 / 三态 / 保存→重新连接 / 失败 toast / 空 token 不提交。 |
| AC7 local ↔ remote 来回切换 | ✅ 真机 | 真实二进制 harness：`running`（daemon 1）→ `saveConfig remote` → `restart` → `stopping → stopped → remote`（daemon 退出 code=1、server code=0，端口关闭）→ `saveConfig local` → `restart` → `remote → stopping → stopped → migrating → … → running`（daemon 1，runtime online）→ 再 remote → 已 remote 时 `restart()` 只发一次 `remote`。`canTransition` 未抛非法转移。 |
| R1 守卫 | ✅ | `saveConfig({mode:'remote'})`（无 remote_url）返回 null 且状态不变；手编文件 `mode:'remote' + remote_url:''` → supervisor 记日志「不启动任何进程」，停在 stopped。 |
| AC8 质量门 | ✅ | `tsc --noEmit` 0；vitest 18 files / 195 passed / 7 skipped；`NONTICA_ACCEPT=1` 集成 7/7；`pnpm -C desktop build` 成功。 |
| AC9 README | ✅ | 「桌面应用」：两种模式表、`desktop.json` 新字段 `mode`/`remote_url`、ZeroTier 示例、连接设置页说明、CSP 取舍；删除「界面无设置页」与「CSP 只放行回环」。 |

### 实现与 design 的偏差
- **CSP 用 prd R6 退回方案**（meta 按协议通配），不注入 header。Electron 45 实测：`onHeadersReceived` 对 `file://` **会**触发，但 Chromium 对 meta 与 header 取**交集**（每个违规报两条），header 只能收窄不能放宽；meta 删掉 `connect-src` 会回退 `default-src 'self'`。记录在 design §6/§9 与 `main/csp.ts` 文件头。
- **`restart()` 的 remote 分支按 `this.cfg.mode` + `this.state` 双判断**：刚 local→remote（cfg remote、state 仍 running）走 `stop()+start()` 杀子进程；已 remote 只 `emit()`。design §7 原文「remote 下只 emit」没覆盖切换瞬间。
- **`stop()/killAll()` 不加 remote 早退**：`remote→stopping` 边存在、两个 kill 对 null 进程是 no-op；不加早退才能让「切回 local」从 `stop()` 正常进入 `start()`。
- **`tokenFromWsUrl/hostLabel` 放在 `shared/urls.ts`**（main 与 renderer 共用；design §3 原写在 `main/remote.ts`，renderer 不能 import main）。
- **`RealtimeClient.attachStatusChannel`**：design §5.1 让 `connectRealtime` 的 `onStatus` 回调直接 `retarget`；实现把订阅挂在 client 上并由 `close()` 退订，避免 StrictMode / Ctrl+R 泄漏监听。
- `remoteCspOrigins` 保留（header 收窄方案将来的入口），当前无调用方。

### trellis-check 审查处置（2026-11-27）
- **B1 CORS（审查定 BLOCKER，真机部分证伪）**：Electron 45 真机探针（`file://` 页 + 真实 server）证明打包态 **不发 Origin、不预检**，带 Authorization 的 GET/POST 直接到达 handler——「打包态全坏」不成立。但 dev 态（`http://localhost:5173`）确实预检且 `OPTIONS` 被 chi 回 405 → 开发模式下所有写请求坏（HEAD 就如此，从未点验）。修复：新增 `internal/middleware/human_cors.go`（白名单 = 本机 origin，与 `allowLocalOrigin` 同口径；echo Origin；预检 204），human 组 `r.Use(HumanCORS(), HumanAuth(...))` + **显式 `r.Options("/*")`**（没有它 chi 在中间件链前就回 405，第一次复测就撞上）。远程模式 renderer 仍是 `file://`，所以白名单不需要放行远程 server 的 origin。4 个单测 + curl 复测（dev-origin 204/三头、foreign 401 无头、daemon 组外无头）。
- **S2 已修**：`resetApiErrorStatus()` 导出，`retarget()` 时调用，401 Banner 不跨目标残留。
- **S3 已修**：401 Banner 需 `wsState !== 'open'`（socket 已开说明同一 token 刚通过鉴权）。
- **S4 已修**：`index.ts` 把 `supervisor.start()` 移到 `createWindow()` 之前，renderer 首个 `getStatus()` 即真实 mode/URL（remote 下 start 只读配置）。
- **S5**：`remoteCspOrigins` 保留作 header 收窄入口，代码注释已说明当前无调用方。
- **S6 已修**：remote 模式空地址 → 「请填写 server 地址」，保存/测试连接禁用。
- **S7 已修**：`connectRealtime` 的 onStatus 对 `state==='remote'` 且同 URL 也 `serverChanged()`，托盘「重新连接」真正重拨。
- **S8 已修**：`connectRealtime` 创建时 `resetWsEverOpened()`。
- **N2 已修**（主机名非空、端口 1–65535；实际 `new URL` 对 `:70000` 直接抛，`http://.` hostname=`.`）；**N3** 文案去掉状态码；**N4** getConfig cancelled 守卫；**N5** restart/save 的 `.catch`；**N6** 切 remote 关日志抽屉。N7（既有英文 Prompt/Agent/Thinking）不在本任务范围；N8（两次 setWsState）未动。
- **Q3 已修**：`applyConfigDefaults` 对手编 `mode:'remote' + remote_url:''` 回退 local（否则 status 走 local 分支却显示「远程」并拨回环）。**Q7**：remote→remote 改地址时 `saveConfig` 的 emit 已触发 retarget，保存成功文案改为「地址变化已即时生效；token 变更请点重新连接」。
- S1（restart 四组合）已有真实二进制往返（AC7）覆盖，未再补单测。

### 踩坑
- 两个 `trellis-implement` 子代理并行交付 M1+M2 / M3+M4，各自实现了一份 `tokenFromWsUrl/hostLabel`——共享纯函数应先由主会话落到 `shared/` 再派发。
- Electron 在 dev 容器里因 chrome-sandbox 非 root/4755 无法启动，探针需 `--no-sandbox`；`pnpm dev` 真机手测在本机不可行。
- 探针 meta 用 `\'` 转义导致 Python 替换未命中，一度误判「header 注入无效」。
- 真实二进制 harness：`pgrep -f` 会匹配测试进程自身参数（用 `pgrep -x` + `/proc/<pid>/exe` 与 `realpathSync` 比对）；`pkill -f` 会 SIGTERM 自身 shell；daemon 在 `running` 后几秒才注册，online 断言要重试；`it()` 异步注册，顶层 `try/finally` 会在测试体前执行。
