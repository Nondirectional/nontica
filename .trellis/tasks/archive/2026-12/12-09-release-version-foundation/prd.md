# PRD — 发布地基：版本号注入与三端兼容闸门

## Goal

为 server（`cmd/server`）、daemon / CLI（`cmd/nontica`）、desktop（`desktop/`）建立**同一来源**的版本号，并让 server 成为兼容性的裁决点：它知道自己是什么版本，知道 daemon / 客户端是什么版本，能对过旧的 daemon 与客户端给出**明确、可行动**的反馈。这是后续「桌面端自动更新（③）」「daemon 自更新（④）」「pi 版本固定（⑤）」的前置条件——没有版本号，一切更新提示与闸门都无从谈起。

## Background

发布方案讨论（2026-12-09 会话）确认：三端的发布节奏应解耦，server 发得最谨慎（有 schema 迁移、只前滚）、daemon 最频繁（pi 适配 / 任务执行逻辑）、desktop 是壳。解耦的前提是**三端之间有版本契约**，而当前完全没有。线上现状：server 与唯一一台 runtime daemon 都是本任务之前的构建。

## Confirmed facts（代码库已回答，设计必须尊重）

### F1 版本号不存在
- 全仓无 `internal/version` 包、无 `ldflags -X`、无 `debug.ReadBuildInfo`；`git tag` 数量为 0。
- `internal/daemon/client.go:26` `clientVersion = "dev"` 硬编码，经 `applyHeaders`（client.go:342-345）与 WS 握手（`internal/daemon/wakeup.go:194-197`）以 `X-Client-Version` 头发出；server 侧只有 WS 路径读取（`internal/handler/daemon_ws.go:61-62` → `internal/daemonws/hub.go:290`），仅用于日志。HTTP 路径（register / claim / heartbeat / task 上报）**不读**此头。
- `.trellis/spec/backend/deployment-guidelines.md:66`：「No `nontica --version` exists — sha256 of the file is the only proof of which binary is live」。
- `cmd/server/main.go:30-36` 不解析任何 flag；`cmd/nontica/main.go:28-41` 是 cobra root，无 `version`；`cmd/migrate/main.go:32-37` 只有 `-dsn` / `-down`。

### F2 `cli_version` 语义已被 pi 版本占用
- `internal/daemon/daemon.go:256` 注册体 `CLIVersion: d.piVersion`，来自 `probePi`（`pi --version`，daemon.go:215-247）。
- `agent_runtime.cli_version` 列自 `001_init.up.sql:30` 存在，存 pi 版本；经 `runtimeResponse`（`internal/handler/handler.go:309-322`）以 `cli_version` 暴露给 `GET .../runtimes`、CLI `runtime list` 的 VERSION 列（`cmd/nontica/runtime.go:43-49`）、`ui:runtime` 帧。→ nontica 自身版本**不能复用** `cli_version`。

### F3 `/api/health` 与 desktop 复用判定耦合
- `Health`（`internal/handler/handler.go:68-78`）返回 `{"status":"ok"}`；db 不通 → 503 `{"error":"database unavailable"}`。
- desktop `isNonticaHealth`（`desktop/src/main/supervisor-logic.ts:90-94`）要求体**恰为** `status === 'ok'` 且 `db === undefined && version === undefined`——针对「本机 :8080 异己服务返回 `{"status":"ok","version":"0.1.0","db":{…}}`」的修复；`supervisor-logic.test.ts:36-39` 断言含 `version` 即 foreign。→ health 加字段**必须**同步改 desktop 判定与测试。

### F4 daemon 对 4xx 无限重试、无退避
- 注册：`registerWithRetry`（`internal/daemon/daemon.go:265-281`）对任何错误 sleep `PollInterval` 后 `for` 重试，唯一退出条件 ctx 取消。
- claim：`postJSONRetry` 3 次退避（client.go:265-281），耗尽后 `pollLoop` 按间隔无限循环（daemon.go:536-545）。心跳：失败只 warn（daemon.go:440-444）。
- `IsPermanent`（client.go:64-74）存在但在注册 / 轮询路径上不用于停止。→ 闸门返回 4xx 时**旧 daemon** 每 5s 敲门一次直到永远；本任务改不了旧 daemon，只能 server 侧限流日志。

### F5 已有但未用的协商基建
- `DaemonHeartbeatAckPayload`（`internal/protocol/messages.go:185-191`）已有 `server_capabilities`，server 每次心跳都回 `["rpc-v1"]`（`internal/handler/daemon.go:95,104,153`；WS 路径 `daemon_ws.go:115`）；daemon 侧 `handleHeartbeatAck`（`internal/daemon/wakeup.go:337-344`）**不读** `ServerCapabilities` / `Status`。
- `X-Client-Capabilities: rpc-v1` 一直在发；`daemonws.ClientIdentity` 已有 `ClientVersion` / `Capabilities` 字段（`internal/daemonws/hub.go:48-53`）。
- 心跳双通道：HTTP `POST /api/daemon/heartbeat`（每 runtime 一个循环，daemon.go:421-469）与 WS `daemon:heartbeat` 帧（wakeup.go:346-357 → `daemonws/hub.go:370` → `handler/daemon_ws.go:75`）。

### F6 构建入口（版本注入落点）
| 入口 | 位置 | 当前 flags |
|---|---|---|
| Makefile `build-cli` / `build-server` / `build-migrate` | `Makefile:21,26,31` | 无 |
| Makefile `build-desktop`（→ `desktop/bin/`，electron-builder `extraResources`，`desktop/electron-builder.yml:9-14`） | `Makefile:36-38` | 无 |
| `deploy.sh` server / migrate 交叉编译 | `scripts/deploy.sh:254-255` | `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` |
| `deploy.sh` daemon 交叉编译 | `scripts/deploy.sh:442` | 上述 + `-trimpath -ldflags='-s -w'` |

无 CI / GitHub Actions；`deploy/prod/Dockerfile` COPY-only（服务器不编译）。

### F7 server 侧扩展点
- `handler.Handler` 持有 `Cfg config.Config`（`internal/handler/handler.go:35`）；`handler.New(pool, cfg, notifier)` 唯一装配点 `cmd/server/main.go:68`。
- `config.Load()`（`internal/config/config.go:42-72`）已有「可选 env + 校验」模板：`envOr`（91-96）、`envFloat`（98-111）。
- daemon 路由组 `cmd/server/main.go:235-254`，鉴权 `appmw.DaemonAuth(cfg.DaemonToken)`（236；`internal/middleware/daemon_auth.go:14-28`）。
- `agent_runtime` 的 5 个查询全部 `SELECT *` / `RETURNING *`（`pkg/db/queries/runtime.sql`），加列自动流经；`runtimeResponse` / `newRuntimeResponse`（handler.go:309-337）与 CLI `runtimeView`（`cmd/nontica/runtime.go:10-19`）手写映射；desktop `Runtime` 类型手写（`desktop/src/shared/protocol.ts:127-139`，renderer 不渲染 `cli_version`）。
- `UpsertAgentRuntime`（runtime.sql:4-13）`ON CONFLICT (daemon_id, provider) DO UPDATE` 已更新 `device_name` / `cli_version` / `max_concurrent_tasks` / `status` / `last_seen_at`。
- 迁移零登记：`cmd/migrate/main.go:164-181` 按文件名排序、`schema_migrations` 幂等；最新 017；新迁移 = `018_*.up.sql` + `.down.sql`，`make sqlc` 后提交 generated（`database-guidelines.md:17,23-25`）。

### F8 desktop 侧现状
- `desktop/package.json:5` `"version": "0.1.0"` 是唯一版本源；`app.getVersion()` 零使用；无构建前写版本的脚本；`electron.vite.config.ts` 无 `define` 注入。唯一「关于」入口是 Electron 内置 `{ role: 'about' }`（`desktop/src/main/tray.ts:179`）。
- `DesktopConfig`（`desktop/src/main/config-merge.ts:6-16`）：`database_url, bind_addr, port, mode, remote_url, daemon_token, human_token, max_concurrent, pi_executable`；`mode: 'remote'` 时主进程不启动任何本地进程（`supervisor.ts:189-195`）。
- renderer 侧「测试连接」探针 `probe-connection.ts:29-38` 只看状态码不看体。

### F9 文档现状
- README API 表（`README.md:141` 起）**没有** `/api/health` 行；无「版本 / 兼容性」章节；server env 表在 `README.md:183-202`。
- `quality-guidelines.md` 无「新增 CLI 命令 / 新增 server env」专门条目；`index.md:19` 要求触及 deploy / 新增 server env 时读 deployment-guidelines。`deploy/prod/.env.example` 是 env 用途的唯一说明处（deployment-guidelines「Change checklist」：新 env → `config.go` + `docker-compose.prod.yml` + `.env.example` + README 四处同步）。

## Requirements

### R1 版本包与注入（D1、D2）
- R1.1 新增 `internal/version` 包：`var Version = "dev"`、`var Commit = ""`、`func String() string`；`Parse(s) (V, bool)` 严格解析 `x.y.z`（非负整数三段，不带前缀 / 后缀 / 预发布 / build metadata），`Compare(a, b) int`。
- R1.2 Makefile 新增 `VERSION` / `COMMIT` 变量：`VERSION = $(shell git describe --tags --exact-match --dirty 2>/dev/null || echo dev)`（**`--exact-match`**：距 tag 有 commit 或无 tag → `dev`；`--dirty`：工作区有改动 → `dev`），`COMMIT = $(shell git rev-parse --short HEAD 2>/dev/null)`；`LDFLAGS = -X nontica/internal/version.Version=$(VERSION) -X nontica/internal/version.Commit=$(COMMIT)`。全部 build 目标（`build`、`build-cli`、`build-server`、`build-migrate`、`build-desktop` 三条）统一使用。
- R1.3 `scripts/deploy.sh` 的三处交叉编译（254、255、442）追加同一组 `-ldflags`（daemon 处与现有 `-s -w` 合并）；版本字符串由脚本内同一函数计算，与 Makefile 规则一致。
- R1.4 三端 `--version` 输出格式一致：`nontica <version>`，commit 非空时追加 ` (commit <c>)`。`nontica --version`（cobra `root.Version`，同时提供 `nontica version` 子命令）；`nontica-server --version|-v` 与 `nontica-migrate --version|-v` 在 `main()` 最前、**读 env / 连库之前**用最小化 `os.Args` 判断处理（server 不引入 flag 包，不改启动路径）。

### R2 daemon 上报真实版本（D3）
- R2.1 `internal/daemon/client.go:26` 的 `clientVersion` 常量替换为 `version.Version`（HTTP `applyHeaders` 与 WS 握手 `wakeup.go:196` 两处随之生效）。
- R2.2 `protocol.DaemonRegisterRequest` 新增 `DaemonVersion string \`json:"daemon_version,omitempty"\``；`daemon.registerRequest()`（daemon.go:252-263）填 `version.Version`。
- R2.3 迁移 `018_runtime_daemon_version`：`agent_runtime` 新增 `daemon_version TEXT`（可空；旧 daemon 不发该字段 → NULL）；`down` 为 `ALTER TABLE agent_runtime DROP COLUMN IF EXISTS daemon_version`。`UpsertAgentRuntime` 的 INSERT / UPDATE 加 `daemon_version`；`make sqlc` 并提交 generated。
- R2.4 `runtimeResponse` 新增 `DaemonVersion *string \`json:"daemon_version,omitempty"\``；CLI `runtime list` 新增 `DAEMON` 列（NULL → `-`），`VERSION` 列继续显示 pi 版本；desktop `Runtime` 类型加 `daemon_version?: string | null`（本任务不要求渲染）。

### R3 server 闸门（D4、D7、D8）
- R3.1 `config.Config` 新增四个可选字符串字段，来自 env：`NONTICA_MIN_DAEMON_VERSION`、`NONTICA_LATEST_DAEMON_VERSION`、`NONTICA_MIN_CLIENT_VERSION`、`NONTICA_LATEST_CLIENT_VERSION`。`Load()` 对每个非空值调用 `version.Parse`，失败则返回错误（启动失败）；全空（默认）= 所有闸门关闭。
- R3.2 新增中间件 `appmw.DaemonVersionGate(min string, log)`，挂在 `/api/daemon` 组、**在 `DaemonAuth` 之后**（未鉴权请求先 401，不泄露闸门配置）：读 `X-Client-Version`；min 为空 → 放行；头缺失或 `Parse` 失败（含 `dev`）→ 放行 + warn（同一 `daemon_version` 原始值每 60s 最多一条）；`Compare(v, min) < 0` → **426** `{"error":"daemon version <v> is too old; minimum is <min>"}`，并对同一 `<v>` 每 60s 最多一条 warn。覆盖该组全部 16 条路由（含 WS 握手）。
- R3.3 `DaemonHeartbeat`（HTTP，handler/daemon.go:84-156）与 `handleWSHeartbeat`（daemon_ws.go）的 ack 新增 `LatestDaemonVersion string \`json:"latest_daemon_version,omitempty"\``（取 `Cfg.LatestDaemonVersion`）。两条通道行为一致。
- R3.4 server 启动日志打一行 `version` / `commit` / 四个闸门值（Info 级）。

### R4 daemon 对闸门的反应（D4）
- R4.1 新增 `ErrUpgradeRequired` 哨兵错误（`internal/daemon/client.go`）：HTTP 响应 426 → 返回该错误（带 body 文案与 `Retry-After` 解析值，缺省 60s）。
- R4.2 `registerWithRetry`（daemon.go:265-281）识别 `ErrUpgradeRequired` → 打**一次** Error 日志（含 server 文案与升级命令 `make deploy-daemon` / 「联系管理员升级 daemon」），进入升级等待：sleep `retryAfter`（缺省 60s）后重试注册；**不返回错误、不退出进程**。
- R4.3 `pollLoop` 的 claim 路径（daemon.go:536-545）识别 `ErrUpgradeRequired` → 释放槽位、打一次 Error、sleep `retryAfter` 后继续；`postJSONRetry` 对 426 **不**做 3 次快速重试（直接返回）。
- R4.4 WS 握手收到 426（`wakeup.go` dial 处）→ 与 R4.2 同样的等待逻辑后再拨；等待期间 HTTP 轮询仍在（它也会被 426 → R4.3），不会出现「静默无日志」。
- R4.5 心跳 ack 处理（`wakeup.go:337-344`）：若 `LatestDaemonVersion` 非空、自身 `Version` 可解析且 `Compare(self, latest) < 0` → 打**一次** Info「daemon <self> 有新版本 <latest>」（以 `(self, latest)` 去重，变化后再打一次）；`dev` 构建不提示。

### R5 health 与客户端提示（D5）
- R5.1 `Health` 响应改为结构体：`{"status":"ok","service":"nontica","version":"0.2.0","min_client_version":"…","latest_client_version":"…"}`；`service` 恒为 `"nontica"`（身份键），`min_*` / `latest_*` 空时 `omitempty`。503 分支保持 `{"error":"database unavailable"}` 不变（desktop 现有测试依赖）。
- R5.2 desktop `isNonticaHealth`（`supervisor-logic.ts:90-94`）改为两段式：有 `service` 键 → `service === 'nontica'`；无 `service` 键 → 回退旧规则（`status === 'ok' && db === undefined && version === undefined`）。更新 `supervisor-logic.test.ts`：现有 6 组断言全部保留；新增「带 `service` + `version` + `min_client_version` → nontica」「`service` 为其他值 → foreign」。
- R5.3 desktop 版本来源：electron-vite `define` 注入 `__VERSION__`（主进程与渲染进程共用，声明文件 `desktop/src/shared/version.ts` 导出常量），值 `process.env.NONTICA_VERSION ?? 'dev'`；**禁止**在横幅比较中使用 `app.getVersion()`。
- R5.4 desktop **远程模式**：主进程在状态变为 `remote` 后请求 `<remote_url>/api/health`（复用现有 HTTP 客户端与 `human_token`），把 `{version, min_client_version, latest_client_version}` 放进 `SupervisorStatus` 下发；渲染进程在 `__VERSION__` 可解析且 `Compare(__VERSION__, min) < 0` 时于顶栏下方显示一条横幅「桌面端过旧（当前 <v>），请升级到 ≥ <min>」，不阻止任何操作；`dev` 不显示。本机托管模式不发此请求。
- R5.5 版本比较逻辑放 `desktop/src/shared/version.ts`（纯函数，与 Go `version.Parse/Compare` 同规则，vitest 覆盖）。

### R6 desktop 打包版本对齐（D6）
- R6.1 新增 `desktop/scripts/set-version.mjs`：读 `NONTICA_VERSION`（由 Makefile / 调用方传入；未传则用 `git describe --tags --exact-match --dirty || dev`），`npm version --no-git-tag-version <v>` 写入 `package.json`；`pnpm dist` 脚本改为 `node scripts/set-version.mjs && electron-vite build && node scripts/check-bin-version.mjs && electron-builder …`，并保证结束后 `git checkout -- package.json`（失败也还原）。
- R6.2 新增 `desktop/scripts/check-bin-version.mjs`：执行 `desktop/bin/nontica-server --version`，解析首行第二段，必须等于 `package.json` 的 version（`dev == dev` 也算相等），否则非零退出并说明两边的值。`nontica-server` 不存在时直接失败（提示先 `make build-desktop`）。
- R6.3 `pnpm dev` 不跑 set-version（`package.json` 保持 `0.1.0` 占位），`NONTICA_VERSION` 未设时 `__VERSION__` 为 `dev`。
- R6.4 Electron 内置「关于」对话框（`tray.ts:179`）显示的仍是 `app.getVersion()`（打包态 = 真版本，开发态 = 占位）；本任务不新建「关于」页面。

### R7 部署与文档
- R7.1 `deploy/prod/docker-compose.prod.yml` 的 `server.environment` 透传四个新 env（`${NONTICA_MIN_DAEMON_VERSION:-}` 形式）；`deploy/prod/.env.example` 新增四项说明（默认留空）；`README.md` server env 表新增四行；`README.md` API 表补 `GET /api/health` 行（响应形状 + 503 分支）；README 新增「版本与兼容性」小节：tag 命名（`x.y.z` 无 `v`）、`dev` 语义、闸门规则、**上线顺序**（先 daemon 后 server，见 D7）。
- R7.2 `.trellis/spec/backend/deployment-guidelines.md`：删除「No `nontica --version` exists」痛点句，改为「`nontica --version` 是换入后核对版本的依据」；「Change checklist」补「新 env 四处同步」已覆盖，无需改。
- R7.3 `quality-guidelines.md` 新增小节「版本与兼容闸门」：`version.Parse` 严格规则、`dev` 永远放行、新 daemon API 路由自动落在闸门之后、心跳 ack 新字段须 `omitempty`。
- R7.4 `scripts/deploy.sh` 的 `deploy-daemon` 健康验证追加：`journalctl` 行若含 `daemon_version=<v>`，须等于本地 `VERSION`（`dev` 构建跳过此核对）。

## Acceptance Criteria

| # | 验证方式 | 通过标准 |
|---|---|---|
| AC1 | `go test ./internal/version/` | `Parse` 接受 `0.2.0` / `10.0.1`，拒绝 `v0.2.0` / `0.2` / `0.2.0-1` / `0.2.0+build` / `dev` / 空；`Compare("0.2.0","0.10.0") < 0`、`Compare("1.0.0","1.0.0") == 0` |
| AC2 | 在无 tag 的仓库 `make build-cli && ./bin/nontica --version` | 输出 `nontica dev (commit <sha>)` |
| AC3 | `git tag 9.9.9 && make build-cli && ./bin/nontica --version && git tag -d 9.9.9` | 输出 `nontica 9.9.9 (commit <sha>)`；在 tag 上再改动文件（不提交）重编 → `dev` |
| AC4 | `make build-server && DATABASE_URL= ./bin/nontica-server --version`（不设 DATABASE_URL） | 输出版本行并以 0 退出；**不**报 `DATABASE_URL is required` |
| AC5 | `internal/config` 单测 | 四个 env 各自填非法值（`0.2`、`abc`）→ `Load()` 返回错误且文案含 env 名；填 `0.2.0` → 对应字段为该值 |
| AC6 | `internal/middleware` 单测（`httptest`） | min=`0.2.0`：头 `0.1.0` → 426 且 body 含 `minimum is 0.2.0`；头 `0.2.0` / `0.3.0` → 放行；头 `dev` → 放行；无头 → 放行；min 空 → 头 `0.1.0` 也放行 |
| AC7 | `internal/handler` DB 测试（需 `DATABASE_URL`） | `POST /api/daemon/register` 带 `daemon_version:"0.2.0"` → `GET .../runtimes` 返回 `daemon_version:"0.2.0"`；不带 → 字段缺省；`cli_version` 仍为 pi 版本 |
| AC8 | `internal/handler` DB 测试 | `NONTICA_LATEST_DAEMON_VERSION=0.3.0` 时 HTTP heartbeat ack 与 WS heartbeat ack 都含 `latest_daemon_version:"0.3.0"`；未设 → 键缺省 |
| AC9 | `GET /api/health`（`httptest`，db 通 / 不通两例） | 通 → 200 体恰为 `{"status":"ok","service":"nontica","version":"<V>"}`（min / latest 未设时无这两个键）；不通 → 503 `{"error":"database unavailable"}` |
| AC10 | `internal/daemon` 单测（`httptest` 假 server） | register 返回 426 → `registerWithRetry` 不返回错误、打一次 Error、≥ 60s 后才发第二次 register（用可注入的 sleep / 时钟断言）；heartbeat ack 带 `latest_daemon_version:"9.9.9"` 且自身 `0.1.0` → 恰一条 Info，重复 ack 不再打；自身 `dev` → 不打 |
| AC11 | `go test ./...` + `golangci-lint run ./...` + `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/` + `GOOS=windows` | 全绿，0 lint |
| AC12 | `make sqlc` 后 `git diff --exit-code pkg/db/generated`（先 migrate 到 018 再生成） | generated 已提交且与 schema 一致；`make migrate` 在已应用 017 的库上只应用 018；`make migrate-down` 撤销 018 且可重跑 up |
| AC13 | `pnpm -C desktop test` | `supervisor-logic.test.ts` 现有 6 组断言不变全过；新增「`{status:'ok',service:'nontica',version:'0.2.0',min_client_version:'0.1.0'}` → nontica」「`{status:'ok',service:'other'}` → foreign」；`version.test.ts` 覆盖 Parse/Compare 与 Go 同规则的 8 组边界 |
| AC14 | `make build-desktop && cd desktop && NONTICA_VERSION=0.0.0 pnpm dist`（故意不等） | `check-bin-version.mjs` 非零退出，文案列出 `nontica-server --version` 的值与 `package.json` 的值；`package.json` 已被还原为 `0.1.0`（`git diff --quiet desktop/package.json`） |
| AC15 | `make build-desktop && cd desktop && pnpm dist`（在 tag `9.9.9` 上） | 产物 `desktop/release/nontica-9.9.9.AppImage` 存在；`package.json` 还原为 `0.1.0`；`pnpm typecheck` 通过 |
| AC16 | desktop vitest：横幅纯函数 | `(app='0.1.0', min='0.2.0') → 显示`；`(app='dev', min='0.2.0') → 不显示`；`(app='0.2.0', min='') → 不显示`；`(app='0.2.0', min='0.1.0') → 不显示` |
| AC17 | `rg -n 'app\.getVersion' desktop/src` | 只剩 `tray.ts` 的 about（或零命中）；横幅比较代码不含 `getVersion` |
| AC18 | `bash -n scripts/deploy.sh && shellcheck scripts/deploy.sh && rg '\$[A-Za-z_][A-zA-Z0-9_]*[^\x00-\x7F]' scripts/deploy.sh`（后者须无输出） | 全过；`rg -n 'ldflags' scripts/deploy.sh Makefile` 命中 ≥ 4 处且均含 `internal/version.Version` |
| AC19 | 文档：`rg -n 'NONTICA_MIN_DAEMON_VERSION' README.md deploy/prod/.env.example deploy/prod/docker-compose.prod.yml internal/config/config.go` | 四处都有；`rg -n '/api/health' README.md` 在 API 表内有行；`rg -n 'No .nontica --version. exists' .trellis/spec` 无输出 |
| AC20 | 手工（本机，本机托管模式）：`make build-desktop && pnpm -C desktop dev`，端口 8080 无其他服务 | 状态到 running（新版 health 带 `service` 键被正确识别为 nontica）；顶栏不出现横幅 |

## Out of Scope

- 桌面端自动更新（electron-updater）——后续任务③。
- daemon 自更新（下载 / 校验 / 换入 / 重启）——后续任务④；本任务只打通 `latest_daemon_version` 的传递与日志提示。
- pi 版本固定与下发——后续任务⑤。
- server 部署流程本身的改造（自动打 tag、迁移 diff 提示）——后续任务②；本任务只在 `deploy.sh` 编译命令里补 ldflags、在 deploy-daemon 健康验证里补版本核对。
- 「拒绝 `dev` daemon」开关（D7 明确不加）。
- desktop renderer 渲染 runtime 的 `daemon_version`（类型加上即可）。
- 硬拒绝客户端（D5 明确只提示）。
- 新建自定义「关于」页面。

## Decisions（探索期记录，已折叠进 Requirements）

- **D1** 版本号来源 = git tag，格式恒 `x.y.z`，tag 名不带 `v`。→ R1.2、R1.1
- **D2** 非发布构建一律 `dev`；commit 独立字段。→ R1.1、R1.2、R1.4
- **D3** daemon 版本 = 请求头（闸门唯一数据源）+ 注册体字段（落库展示）双保险；`cli_version` 语义不变。→ R2
- **D4** 闸门分级：硬拒绝 426 + 软提示 `latest_daemon_version`；新 daemon 遇 426 等待不退出；旧 daemon 靠 server 日志限流。→ R3.2、R3.3、R4
- **D5** 客户端只提示不拒绝；health 加身份键，desktop 判定改「身份法」并保留旧 server 回退。→ R5
- **D6** desktop 版本构建时注入，`package.json` 保留占位；`__VERSION__` 替代 `app.getVersion()`；打包前机械校验内嵌 server 版本。→ R6
- **D7** `dev` 永远放行，不加开关。上线顺序：tag → 先 daemon → 后 server → min 仍空 → 未来按需拧紧。→ R3.2、R7.1
- **D8** 四个新 env 可选、默认空、非空须严格校验。→ R3.1、R7.1
- **D9** 三个二进制都支持 `--version`，server / migrate 用最小化 `os.Args` 判断，不引入 flag 包。→ R1.4
