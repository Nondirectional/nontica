# Implement — Electron 桌面 UI

执行顺序按里程碑推进；每个里程碑结束跑一次「验证」并提交一次，作为回滚点。设计依据见 `design.md`，验收对照 `prd.md` AC1–AC14。

## 前置（M0）

- [ ] Go 工具链可用：`export PATH=$PATH:/usr/local/go/bin:$HOME/go/bin`；`go version`。
- [ ] Node 22 / pnpm 可用；Postgres 容器 `nontica-postgres` 运行（`make dev-up`）。
- [x] **8080 端口**：被 docker 容器 `quant-web`（127.0.0.1:8080→80，nginx）长期占用，其 `/api/health` 形状 `{"status":"ok","version":…,"db":{"connected":true,"user_version":6}}`——**正是它被误当成 nontica health 的来源**（nontica 真实 health 只有 `{"status":"ok"}`）。不停它；验收统一用 `desktop.json` 的 `port: 18080`，并把 8080 作为 AC3「端口被占用」的反例。
- [ ] `@non/ui` 依赖策略确定：先以 `file:../../non-ui-kit` 开发（不提交该行），收尾时切到 tag（见 M4）。

## M1 后端：人类侧 WS（R1）

范围：`internal/protocol`、`internal/uiws`（新）、`internal/handler`、`internal/middleware`、`pkg/db/queries`、`cmd/server`。

- [x] 1.1 `protocol/messages.go`：新增 `ui:*` 常量与 payload 结构（`UISnapshotPayload`、`UIMessagesPayload`、`UISubscribePayload`）。
- [x] 1.2 SQL：`CreateTaskMessages` → `:many` + `RETURNING *`；`make sqlc`；`ReportTaskMessages` 用 `len(rows)` 并广播 `ui:messages`。
- [x] 1.3 `internal/uiws/hub.go`：对照 `daemonws/hub.go` 实现客户端集合、有界队列（cap 64）、写超时 10s、ping/pong、`Close()`、`ClientCount()`；上行只处理 `ui:subscribe` / `ui:pong`。
- [x] 1.4 `handler.Notifier` 扩展 4 个方法 + noop 实现；新增 `h.NotifyTasksChanged(ctx, ids...)` / `h.NotifyRuntimesChanged(ctx, ids...)` 供 sweeper 使用（读行后广播）。
- [x] 1.5 挂钩点逐一接入（对照 design §2.3 表格，**逐行勾**）：CreateTask / ClaimTasks / StartTask / CancelTask / AckTaskCancelled / CompleteTask / FailTask（含重试子任务）/ ReportTaskMessages / DaemonRegister / DaemonHeartbeat + WS 心跳 status 变化 / sweeper 四处 / CreateAgent。**实现修正**：WS 心跳 `handleWSHeartbeat` 原先丢弃 `TouchRuntimeHeartbeat` 返回行、不推送 → 已补上；心跳触发的 `ui:runtime` 经 `notifyRuntimeHeartbeat` 节流（status 变化立即推，否则 30s 一次），避免每 5s 全量广播。
- [x] 1.6 `appmw.HumanAuthWS`（header 优先、`?token=` 回退，upgrade 前校验）；路由 `GET /api/ws`；`main.go` 在 `srv.Shutdown` 前 `uiHub.Close()`；`Handler` 持有 `UIHub`，连接时同步发 `ui:snapshot`（tasks 最近 500 + runtimes + agents）。**实现修正**：快照与增量的竞态——原先「upgrade 前读 DB、upgrade 后注册」存在丢失窗口，改为「注册（进入 buffering）→ 渲染快照入队 → flush 期间攒下的广播 → 启动 pump」，保证 snapshot 永远是首帧且其后增量不丢（回归测试 `TestSnapshotPrecedesFramesBroadcastDuringRender`）。
- [x] 1.7 测试：`uiws` hub 单测（注册/逐出/广播/close）；`handler` 钩子测试（CreateTask 后收到 `ui:task`；ReportTaskMessages 重复上报不二次推；subscribe 补发 seq 正确）；`HumanAuthWS` 鉴权测试。（共 20 个测试：uiws 8 / handler 7 / middleware 5；三个包不再是无测试。）

验证：
```bash
go build ./... && go vet ./... && golangci-lint run ./...
DATABASE_URL='postgres://nontica:nontica@localhost:5433/nontica?sslmode=disable' go test -race -count=1 ./...
# 手动：wscat/浏览器连 ws://127.0.0.1:8080/api/ws，CLI 建任务 → 收到 ui:task
```
回滚点：M1 独立提交；daemon 协议零变更，revert 不影响 daemon。

## M2 壳与进程托管（R2）

范围：`desktop/`（新）、`Makefile`、`.gitignore`。

- [x] 2.1 Makefile：`build-server` / `build-migrate` / `build-desktop`（产出 `desktop/bin/{nontica-server,nontica,nontica-migrate}`）；`.gitignore` 追加 `/desktop/{bin,node_modules,dist,release}/`。
- [x] 2.2 `desktop/` 脚手架：package.json、TS 配置、vite + electron 构建（main/preload/renderer 三入口）、`index.html` 防白闪、`index.css`（`@non/ui` 必配三项，见其 README）、`providers.tsx`（Confirm/Toast/Tooltip）。
- [x] 2.3 main：`config.ts`（读写 `~/.nontica/desktop.json`，缺省 merge，0600）、`log.ts`（行缓冲 + 文件追加 + 环形 500 行）、`supervisor.ts`（design §4.3 状态机：migrate → probe health 形状识别 → 复用/拉起 server → daemon；exit 事件 → degraded；restart）、`ipc.ts` + preload `contextBridge` 白名单（§4.4）、`tray.ts`（关窗口隐藏、托盘菜单、退出顺序、单实例锁）。**实现修正（真进程验收发现）**：① 状态转移表缺 `migrating → starting-daemon`（复用已有 server 的路径），supervisor 会永久卡在 `migrating` → 已补边 + 单测；② health 判据不能用 `db.user_version`（那是本机 8080 上 nginx 反代的某个服务的响应，被误当成 nontica；nontica 只返回 `{"status":"ok"}`）→ 改为「200 且 body 恰为 `{status:"ok"}`」，冒牌货 → `degraded(port-in-use)`。
- [x] 2.4 renderer：`AppShell`（头部：runtime StatusDot、托管状态、连接状态；日志抽屉）、`realtime/ws.ts`（重连退避、snapshot 处理、server 重启时重连）、`store/realtime.ts`（useSyncExternalStore，三 Map + agents，seq 去重）、`api/client.ts`。
- [x] 2.5 vitest：store 归约（snapshot 替换 / upsert / seq 去重）、supervisor 的纯函数部分（二进制路径解析、状态转移表）。（5 文件 / 65 测试；另用 vitest 在 `environment: node` 下以 `ELECTRON_RUN_AS_NODE` 驱动真实二进制做了进程级验收：AC2 冷启动 406ms → running；AC3 复用不重复拉起；AC4 错 DSN 引导；AC12 kill -9 → degraded → restart 恢复；优雅退出零残留。）

验证：
```bash
make build-desktop && pnpm -C desktop install && pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
pnpm -C desktop dev    # 冷启动：AC2；复用：AC3；错 DSN：AC4；kill -9 daemon：AC12
```
回滚点：M2 提交；`desktop/` 可整目录删除，Makefile/.gitignore 独立 revert。

## M3 任务视图与操作（R3–R5）

范围：`desktop/src/renderer/features/tasks/*`。

- [x] 3.1 `TaskList`：`DataTable` + `StatusDot` + `Badge`，活动置顶、状态筛选、选中态。
- [x] 3.2 `TaskDetail`：元信息 + 时间线 + `error` / `result`（`JsonView`）+ `SplitPane` 布局。
- [x] 3.3 `MessageStream`：`react-markdown` + `remark-gfm` + `shiki`；thinking 折叠（`Disclosure`）；tool_use/tool_result 按 `call_id` 配对为可展开行；`output_truncated` 标记；seq 排序；自动滚动 / 上滚暂停 / 「回到底部」；最近 500 条 + 向上加载（`content-visibility`）。
- [x] 3.4 `NewTaskDialog`：`AppDialog` + `FormField` + `Textarea` + `Select`（agent / thinking）+ 目录选择器（IPC）+ model 自由文本。
- [x] 3.5 操作：cancel（取消中态、按钮禁用）、steer（仅 running、toast）。
- [x] 3.6 vitest：消息去重/排序、tool 配对、取消中态推导。
**实现修正（M3 期间发现，均已修）**：
- ① **M2 遗留致命缺陷**：`package.json` 是 `"type": "module"`，electron-vite 产出 `out/main/index.js` 会被 Electron 当 ESM 加载 → 真实运行时 `ReferenceError: module is not defined in ES module scope`（用真实 Electron 45 `ELECTRON_RUN_AS_NODE=1` 实证）。M2 验收用 vitest 直 import 源码，没走 Electron 加载路径，所以漏掉。修：输出 `.cjs`（main/preload），`package.json main` → `out/main/index.cjs`；真实 Electron 已验证 `[dbg] bundle loaded → calling main → pre-whenReady`（之后因无 DISPLAY 失败，属无头环境限制）。
- ② M2 遗留：状态转移表缺 `stopped → db-unreachable`（无 DSN 时在 migrate 前短路）→ 已补边 + 单测。
- ③ **shiki 包根入口不含语言/主题对象**（`@shikijs/langs` 只导出 `languageNames` / `languageAliasNames`，`@shikijs/themes` 只导出 `themeNames`）→ 原 `loadHighlighter` 运行时 `TypeError` 被 catch 吞掉，高亮永远降级为纯 `<pre>`。worker 的测试 mock 了 shiki 没抓到。修：按子路径具名导入（`@shikijs/langs/<name>` / `@shikijs/themes/<name>`），全部动态 → 独立懒加载 chunk（core 214KB / ts 191KB / js 185KB / py 77KB / go 52KB / bash 45KB，首屏零成本）；新增 `highlighter.test.ts` **用真实 shiki** 锁定 6 语言 + 明暗主题 + innerHTML 转义安全（只允许 `pre/code/span` 标签）。
- ④ `index.js` 783KB → 1,564KB：增量是 react-markdown + remark-gfm 的 micromark/mdast 全家桶（shiki 不在其中）；本地 `file://` 加载无网络成本，接受。
- ⑤ **（2026-11-27 真机发现）点击任务行右侧详情无反应**：`App.tsx` 用 `realtimeStore.getSelectedTaskId()` 直接读 store（一次性非响应式读取），`selectTask()` 更新了 store 但 `App` 未订阅、不重渲染 → `useTask(null)` 永远拿到空态。`hooks.ts` 有 `useWsState/useLogOpen/useTask…` 唯独缺 `useSelectedTaskId`，`selectTask()` 的 `bump('task')` 没有订阅者。修：新增 `useSelectedTaskId()`（`useSyncExternalStore`），`App` 改用它。**203 个绿测试没抓到的根因**：没有任何 App 级测试覆盖「列表 → 详情」链路 → 新增 `App.test.tsx`（mock `window.nontica` + `connectRealtime`，真实 store/`@non/ui`/Provider 栈），并做了反向验证（回退修复 → 测试在第 133 行失败）。**教训**：`useSyncExternalStore` store 的字段必须经 hook 读，直接 getter 只能用于事件回调里。

验证（对照 AC5–AC10）：
```bash
pnpm -C desktop exec tsc --noEmit && pnpm -C desktop test
# CLI 建任务 → ≤1s 出现；详情流式；Ctrl+R 后续传；对话框建任务；取消 ≤5s；steer 生效
```
**后端链路实测（主会话，真实 server + daemon + pi，端口 18091）**：
- AC5：Go WS 客户端连 `/api/ws`，首帧 `ui:snapshot`；CLI `nontica task create` 后 `ui:task` 推送 `queued +8ms → dispatched +10ms → running +14ms`，pi 真实执行写出文件；零 HTTP 轮询。
- AC9：running 任务 `POST /cancel` → 200 → **3.25s 内 `cancelled`**（`cancel_requested_at` → `completed_at` 间隔 3.08s，受 daemon `cancel_poll_interval` 支配），≤5s 达标。
- 验收陷阱：隔离 `HOME` 会让 pi 找不到凭据（`No API key found`）→ 任务 178ms 内 `failed`；跑真实任务必须用真实 HOME。开发库里有大量 `test-*` 残留 runtime/agent（均为 offline，sweeper 会清），新建 agent 必须 `--runtime <在线 runtime id>` 否则无人 claim。

回滚点：M3 提交。

## M4 打包与收尾

- [x] 4.1 `@non/ui`：M2/M3 **未改动组件库**（non-ui-kit HEAD 仍为 `46274ef`，工作区 0 改动），故不涉及 `v0.6.0`。引用方式经用户决定用 **commit 哈希**而非 tag：`github:Nondirectional/non-ui-kit#46274efda9a015c5d024691b57e707a3e6120b80`（= v0.5.0）。**纠错**：规划期「远端无任何 tag」是错的——那是把 `git ls-remote` 的超时当成了空结果；经代理核实远端已有 `v0.3.0/v0.4.0/v0.5.0`。选哈希的原因：GitHub 直连在本环境间歇性挂死（`git clone` 8s 超时），而本机 `127.0.0.1:7890` 有可用 HTTP 代理，推 tag 属于对用户另一仓库的写操作，未获授权不做；哈希引用不需要任何远端写操作且不可变。**验证**（三层）：① 本机 `pnpm install`（经代理）3s 完成，装出的 `src/` 与本地仓库逐文件 `diff -rq` 一致；② lock 解析为 `codeload.github.com/.../tar.gz/46274ef…` + `sha512` integrity；③ **冷安装**（独立 `--store-dir`、无代理、`--frozen-lockfile`）31s 成功下载 565 个包 → 他人 clone 后**无需代理**即可安装。`tsc --noEmit` 0 错误，vitest 123 passed / 7 skipped。
- [x] 4.2 electron-builder 配置（`extraResources: bin → resources/bin`，Linux AppImage）；`resolveBin` 打包态分支。**实现修正（`pnpm -C desktop dist` 卡死近 30 分钟，先后 4 个错误归因均被证伪）**：真因是 `@electron/get` **缓存目录名不匹配 → `Cache miss` → 每次重新下载 110MB zip → 撞上到 GitHub CDN 的半开连接**。它期待的目录名 = `sha256("https://github.com/electron/electron/releases/download/v45.5.0/")` = `3b240e2b…a8de`，而磁盘上是别的方式命名的 `36b44cd0…` / `6ed9b994…`。修法：把（哈希已与官方 `SHASUMS256.txt` 核对一致的）zip `cp` 进期待目录 → `Cache hit` → 4s 打完。**方法论教训：破局靠的是 `DEBUG='@electron/get:*'` 的一手日志（一句 `Cache miss`），而不是逐层推断**；先前「死锁 / 无显示环境 / SHASUMS 请求挂死」全是猜测。另：`electronDownload.checksums` 的注释原先记的是被证伪的原因，已改正（它真实的作用是让**缓存命中时**也离线——`validateArtifact` 对 `SHASUMS256.txt` 硬编码 `cacheMode: Bypass`）。
- [x] 4.3 README「桌面应用」章节：`make build-desktop` → `pnpm -C desktop dev` / `dist`；Postgres 前置与首启引导说明；配置文件位置。另加 `desktopName` + `linux.syncDesktopName`（否则桌面环境无法把窗口关联到 `.desktop`，影响 D7 托盘恢复）；**应用图标有意未做**（仓库无图标资源，属独立美术工作，不在 AC 内——打包日志会有 `default Electron icon is used`，属已知取舍）。
- [x] 4.4 全量质量门（2026-11-26 23:12，全部针对当前源码重跑）：
  - Go：`go build` / `go vet` OK，`golangci-lint` **0 issues**，`go test -race -count=1 ./...`（带 `DATABASE_URL`）**8 个包全 ok、0 FAIL、0 SKIP、0 cached**：agent 1.409s / daemon 1.052s / daemonws 1.018s / execenv 1.039s / handler 1.187s / middleware 1.008s / service 1.223s / uiws 3.299s。
  - desktop：`tsc --noEmit` 0 错误；vitest **12 文件 123 passed / 7 skipped**（跳过的 7 条是 `supervisor.integration.test.ts`，默认由 `NONTICA_ACCEPT=1` 门控，避免普通 `pnpm test` 依赖二进制与 Postgres——AC13 的「全绿」成立）。
  - **进程级验收**（`make build-desktop` 以当前源码重建三二进制后，`NONTICA_ACCEPT=1` 跑那 7 条）：**7/7 通过，3.10s**，覆盖 AC2 冷启动 / AC3 复用 + AC3 反例（quant-web 形状 → `degraded(port-in-use)`）/ AC4 错 DSN 引导与恢复 / AC12 kill -9 → degraded → restart / 无子进程泄漏 + 端口释放 / daemon yaml 携带 max_concurrent 与 pi_executable；跑完无残留进程、18090 已释放。
  - `pnpm build` 通过；`pnpm dist` 产出 `release/nontica-0.1.0.AppImage`（145.4 MB），`resources/bin/` 含三二进制（server 17.1MB / nontica 11.3MB / migrate 13.8MB，均可执行）；asar 内 `main`/`preload` 为 `.cjs`，renderer 12 个 chunk（shiki 懒加载分包在位）。
  - **打包产物样式核实**（过程中我的 grep 连报两次假阴性，改用解析规则表后确认）：产物 CSS 447 条规则、281 个 class，`@non/ui` 语义类 `bg-surface` / `text-fg-muted` / `border-border-strong` / `bg-accent` / `text-accent-fg` / `bg-sidebar` 等均为独立选择器存在；`:root` 与 `.dark` 两套令牌都在（`--bg: #f9fafb` / `#0a0b0d`）。注：`@theme inline` 会把 `--color-*` 内联进工具类，产物里不保留 `--color-*:` 字面定义——以「字面变量是否存在」来判断是错误方法。
  - AC1–AC14 状态见 prd.md（AC6/7/8/10/11 的**界面交互**部分在本无头环境无法真机点验，仅由 vitest 单测 + 后端链路实测覆盖，已如实标注）。
- [x] 4.5 spec 更新（`trellis-update-spec`）：`.trellis/spec/frontend/*`（当前为空模板，写入 desktop 的目录/状态/组件约定）、`backend` 追加 WS hub 与事件钩子约定；journal 记录。 **结果**：`.trellis/spec/frontend/*` 7 个空模板全部替换为基于真实代码的规范（目录/进程边界与 IPC 命名、组件、hook、状态管理含状态转移表、类型安全、质量门与打包坑）；`backend/quality-guidelines.md` 新增「Human-side WebSocket」小节（commit→notify 钩子规则、快照顺序、投递语义、鉴权 + Origin），并同步到 layout 与 index 表。所有被引用的符号已逐一 grep 核实存在。

验证：
```bash
pnpm -C desktop dist && ls desktop/release/
```

## 风险文件 / 重点审查

- `pkg/db/queries/task_message.sql`（`RETURNING` 改动影响 `ReportTaskMessages` 契约）。
- `internal/handler/daemon.go` 多处挂钩：**通知必须在 DB 成功之后、不得改变响应语义**。
- `desktop/src/main/supervisor.ts`：进程泄漏（退出时未 kill 子进程）、端口复用误判、`SIGTERM` 超时。
- `desktop/src/renderer/store/realtime.ts`：snapshot 替换与增量事件竞态（snapshot 之后到达的旧事件）。

## 提交策略

每个里程碑一次工作提交（`feat(server): 人类侧 WS 推送` / `feat(desktop): 壳与进程托管` / `feat(desktop): 任务视图与操作` / `build(desktop): 打包与 @non/ui tag`），最后统一提交 `.trellis/` bookkeeping。
