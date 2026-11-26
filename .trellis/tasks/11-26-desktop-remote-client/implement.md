# Implement — Desktop 远程客户端模式

## 前置

- A（server-expose）已合入：目标机 server 能以 `BIND_ADDR=<zerotier-ip>` + `HUMAN_TOKEN` 启动。
- `pnpm -C desktop exec tsc --noEmit`、`pnpm -C desktop test` 当前全绿。
- **Q1 核实**（30 分钟）：起 desktop dev + 真实 server，DevTools → Network → WS，确认 `/api/ws` 是否有连接。记录到本文件「Q1 结论」。

## Q1 结论

（实现时填写：已连 / 未连 + 证据）

## M1 配置 + URL + 类型（main/shared）

- [ ] `config-merge.ts`：`mode` / `remote_url` 字段、默认值、`parseConfigPatch` 规则（design §2）；`config-merge.test.ts` 补：旧文件无 mode → local；mode 非法 → null；remote_url 带 path → null；remote + 空 url → null；https 地址通过。
- [ ] `shared/types.ts`：`DesktopMode`、`SupervisorStatus.mode`、`SupervisorState` 加 `'remote'`、`PublicDesktopConfig`/`DesktopConfigPatch` 加 `mode`/`remote_url`。
- [ ] `main/remote.ts` + `remote.test.ts`：`buildRemoteUrls`（http/https、末尾斜杠、token 编码）、`tokenFromWsUrl`、`hostLabel`。
- 验证：`pnpm -C desktop test -- config-merge remote`；`tsc`。
- 回滚点：单独提交。

## M2 Supervisor 远程分支（main）

- [ ] `supervisor.ts`：`start()` 按 mode 分叉（remote 在 `resolveBinaries` 之前 return）；`emit/getStatus` 用 `buildRemoteUrls`；`stop/killAll/restart/saveConfig` 的 remote 分支。
- [ ] `supervisor-logic.ts`：`STATE_LABELS.remote`、`STATE_TRANSITIONS` 两条新边（`stopped→remote`、`remote→stopping`）；`supervisor-logic.test.ts` 补 local↔remote 切换路径的 `canTransition` 断言。
- 验证：`pnpm -C desktop test`；`tsc`。
- 回滚点：单独提交。

## M3 renderer：接上 WS + HTTP 鉴权 + 头部/错误态

- [ ] `App.tsx` 挂载时 `connectRealtime`；`ws.ts` 加 `retarget(url)` + `url` getter；`connectRealtime` 的 `onStatus` 比较 `wsUrl` 变化 → retarget；`ws.test.ts` 补 retarget 用例。
- [ ] store 加 `wsEverOpened`（`setWsState('open')` 时置 true；retarget 时重置）。
- [ ] `api/client.ts`：`HumanApi` 加 `token` 注入 + `Authorization` 头；`getApi()` 用 `tokenFromWsUrl`；`client.test.ts`（新建）覆盖带头/不带头/401 抛 `ApiError(401)`。
- [ ] `features/connection/connection-issue.ts` + 测试：`(wsState, wsEverOpened, httpUrl, lastApiError) → {tone, text, action}`。
- [ ] `App.tsx`：remote 头部文案、Banner、隐藏重启/日志、齿轮入口。
- 验证：`pnpm -C desktop test`；`tsc`；dev 模式手测 AC2/AC3/AC4/AC5。
- 回滚点：单独提交。

## M4 连接设置页（renderer）

- [ ] `features/connection/ConnectionSettings.tsx`（design §5.4）+ `probeConnection.ts` 纯函数 + 组件测试（模式切换 / 校验 / 测试连接三态 / 保存后提示）。
- [ ] 托盘 label（`tray.ts`）。
- 验证：手测 AC6/AC7。
- 回滚点：单独提交。

## M5 CSP（main）

- [ ] `main/csp.ts`：`installCsp(session, connectOrigins: string[])`；`index.ts` 在 `createWindow` 前 install；`Supervisor.emit` 时按 `httpUrl` 更新。
- [ ] 验证 `file://` 下是否生效（DevTools → 控制台看 CSP 违规；先故意连一个不在白名单的 origin 应被拦）。
- [ ] 若不生效 → 退回方案：meta 放开 connect-src，记录理由到 design §9。
- 回滚点：单独提交。

## M6 README + 集成回归

- [ ] README「桌面应用」：两种模式、`desktop.json` 新字段表、ZeroTier 示例（目标机 `BIND_ADDR`+token；控制端 remote 配置）。
- [ ] `NONTICA_ACCEPT=1 pnpm -C desktop test`（local 回归 7 例）；`pnpm -C desktop build`。
- [ ] 全量质量门（prd AC8）。

## 风险文件 / 重点审查

- `desktop/src/main/supervisor.ts` — remote 分叉必须在 `resolveBinaries` 之前；`restart()` 的 borrowed 判定不要误把 remote 当 borrowed。
- `desktop/src/main/supervisor-logic.ts STATE_TRANSITIONS` — 两条新边必须补齐并单测（历史踩坑）。
- `desktop/src/renderer/src/realtime/ws.ts` — `retarget` 要先 `closedByUs=true` 关旧 socket 再开新，避免双连接。
- `desktop/src/renderer/index.html` / `main/csp.ts` — 两处 CSP 只能有一处生效，确认没有互相覆盖成更宽松的那份。

## 提交策略

M1 → M2 → M3 → M4 → M5 → M6 各一个提交；M1/M2 可并行（不同文件）；M3 依赖 M1/M2。
