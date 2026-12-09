# Implement — 发布地基：版本号注入与三端兼容闸门

对应 `prd.md` R1–R7 / AC1–AC20，`design.md` §1–§10。按阶段推进；每个阶段末跑该阶段的验证命令，全绿再进下一阶段。阶段之间无硬依赖的（如 Go 侧与 desktop 侧）可并行派发。

## 阶段总览

| 阶段 | 内容 | 依赖 | 验证 |
|---|---|---|---|
| P0 | `internal/version` 包 + 单测 | — | AC1 |
| P1 | Makefile / deploy.sh 注入；三端 `--version` | P0 | AC2、AC3、AC4、AC18 |
| P2 | 协议字段 + 迁移 018 + sqlc + handler 映射 | P0 | AC7、AC12 |
| P3 | server：config 四 env + `DaemonVersionGate` + ack `latest_daemon_version` + health + 启动日志 | P0、P2 | AC5、AC6、AC8、AC9 |
| P4 | daemon：`ErrUpgradeRequired` + register / poll / WS 等待 + 软提示去重 | P2、P3（联调） | AC10 |
| P5 | desktop：`version.ts` + `isNonticaHealth` 身份法 + 远程 health + 横幅 + 打包脚本 | P1（内嵌二进制） | AC13、AC14、AC15、AC16、AC17 |
| P6 | 部署文件 + 文档 + spec | P3、P5 | AC19 |
| P7 | 全量质量门 + 手工验证 | 全部 | AC11、AC20 |

## P0 — `internal/version`

- [ ] 新建 `internal/version/version.go`：
  - `var Version = "dev"`、`var Commit = ""`
  - `type V struct{ Major, Minor, Patch uint64 }`
  - `Parse(s string) (V, bool)`：`strings.Split(s, ".")` 恰 3 段；每段 `strconv.ParseUint(seg, 10, 64)`；拒绝空段、前导零（`len>1 && seg[0]=='0'`）、含符号、含空白（任何 `ParseUint` 失败即拒绝）
  - `Compare(a, b V) int`
  - `(v V) String() string`
  - `String() string`：`Version == ""` → `"dev"`
  - `Line(name string) string`：`"<name> <Version>"`，`Commit != ""` 追加 `" (commit <Commit>)"`
  - `IsVersionFlag(args []string) bool`：任一为 `--version` 或 `-v`
- [ ] 新建 `internal/version/version_test.go`：AC1 全部用例 + `Line` 两例 + `IsVersionFlag` 三例（空 / 含 `--version` / 含 `-v` / 含 `--version=1` 应为 false）
- 验证：`go test ./internal/version/`

## P1 — 构建注入与 `--version`

- [ ] `Makefile`：
  - 顶部加 `VERSION ?= $(shell …)`（design §2.1 的 `case` 写法）、`COMMIT ?= …`、`LDFLAGS := …`、`GOBUILD := $(GO) build -ldflags '$(LDFLAGS)'`
  - `build` / `build-cli` / `build-server` / `build-migrate` / `build-desktop`（三条）改用 `$(GOBUILD)`
  - `.PHONY` 加 `version`；新增 `version:` 目标 `@echo $(VERSION)`（供 `deploy.sh` 之外的脚本与人工核对）
- [ ] `cmd/nontica/main.go` `newRootCmd`：`root.Version = version.Line("nontica")`；`root.SetVersionTemplate("{{.Version}}\n")`（cobra 默认模板是 `{{.Name}} version {{.Version}}`，我们的 `Line` 已含名字）
- [ ] `cmd/server/main.go` `main()` 第一行：`if version.IsVersionFlag(os.Args[1:]) { fmt.Println(version.Line("nontica-server")); return }`
- [ ] `cmd/migrate/main.go` `main()` 第一行：同上，`nontica-migrate`。**在 `flag.Parse()` 之前**。
- [ ] `scripts/deploy.sh`：新增 `compute_version` / `compute_ldflags`（design §2.2）；`cmd_deploy` 两条编译加 `-ldflags "$(compute_ldflags)"`；`deploy_daemon` 的 `-ldflags='-s -w'` 改 `-ldflags "-s -w $(compute_ldflags)"`，编译前 `info "版本：$(compute_version)"`。`wait_daemon_registered` 的版本核对在 P4 完成后再加（依赖 daemon 日志字段）。
- 验证：
  - `make build-cli && ./bin/nontica --version && ./bin/nontica version` → 两命令输出一致，含 `(commit …)`
  - `make build-server && env -u DATABASE_URL ./bin/nontica-server --version; echo exit=$?` → 版本行 + `exit=0`
  - `make build-migrate && ./bin/nontica-migrate -v` → 版本行
  - AC3 的 tag 流程（`git tag 9.9.9` → `make build-cli` → `./bin/nontica --version` 为 `9.9.9` → `touch` 任一 go 文件 → 重编 → `dev` → `git tag -d 9.9.9`，**记得 `git checkout` 那个 touch**）
  - `bash -n scripts/deploy.sh && shellcheck scripts/deploy.sh && ! rg '\$[A-Za-z_][A-zA-Z0-9_]*[^\x00-\x7F]' scripts/deploy.sh`
  - `rg -n 'ldflags' scripts/deploy.sh Makefile` ≥ 4 处且含 `internal/version.Version`

## P2 — 协议、迁移、数据层

- [ ] `internal/protocol/messages.go`：`DaemonRegisterRequest.DaemonVersion`（`json:"daemon_version,omitempty"`）、`DaemonHeartbeatAckPayload.LatestDaemonVersion`（`json:"latest_daemon_version,omitempty"`）
- [ ] `pkg/db/migrations/018_runtime_daemon_version.up.sql` / `.down.sql`（design §4.1，头部注释说明来源任务与可空理由）
- [ ] `pkg/db/queries/runtime.sql` `UpsertAgentRuntime`：INSERT 列与 VALUES 加 `daemon_version`，`DO UPDATE SET` 加 `daemon_version = EXCLUDED.daemon_version`
- [ ] `make migrate`（本地 5433 Postgres；若未起先 `make dev-up`）→ `make sqlc` → 检查 `pkg/db/generated/runtime.sql.go` 的 `UpsertAgentRuntimeParams` 含 `DaemonVersion pgtype.Text`
- [ ] `internal/handler/daemon.go` `DaemonRegister`：Params 加 `DaemonVersion: pgtype.Text{String: req.DaemonVersion, Valid: req.DaemonVersion != ""}`
- [ ] `internal/handler/handler.go`：`runtimeResponse` 加 `DaemonVersion *string \`json:"daemon_version,omitempty"\``；`newRuntimeResponse` 加 `DaemonVersion: textPtr(rt.DaemonVersion)`
- [ ] `cmd/nontica/runtime.go`：`runtimeView` 加 `DaemonVersion *string \`json:"daemon_version"\``；表头与行格式加 `DAEMON` 列（放 `VERSION` 之前），`valueOr(runtime.DaemonVersion, "-")`；列宽调整后跑一次看对齐
- [ ] `desktop/src/shared/protocol.ts` `Runtime` 加 `daemon_version?: string | null`（注释：nontica 版本，`cli_version` 是 pi 版本）
- [ ] `internal/handler` 新增 DB 测试 `daemon_register_version_test.go`：注册带 / 不带 `daemon_version` → `ListRuntimes` 断言（AC7）；确认 `cli_version` 仍为传入值
- 验证：`make migrate-down && make migrate`（可逆）；`make sqlc && git diff --exit-code pkg/db/generated`（先生成再比对，确认已提交）；`DATABASE_URL=… go test -race -count=1 ./internal/handler/ -run 'Register|Runtime' -v` 看到 `--- PASS` 而非 `--- SKIP`；`go test ./cmd/nontica/`

## P3 — server 闸门

- [ ] `internal/config/config.go`：`Config` 加四字段；`Load()` 用新 `envVersion(key)`（空 → `""`；非空 → `version.Parse` 失败返回 `fmt.Errorf("%s: %q is not x.y.z", key, raw)`）；import `nontica/internal/version`（config 依赖 version，方向正确：version 是叶子包）
- [ ] `internal/config/config_test.go` 新增 `TestLoad_VersionEnv`：AC5（四个 env 各一组合法 / 非法；非法时错误文案含 env 名；`t.Setenv` 隔离）
- [ ] `internal/middleware/daemon_version_gate.go`：`DaemonVersionGate(min string, log *slog.Logger)`；决策表见 design §5.2；426 响应 `Content-Type: application/json`、`Retry-After: 60`、`X-Nontica-Min-Daemon-Version: <min>`、body `{"error":"daemon version <v> is too old; minimum is <min>"}`；限流用 `sync.Map[string]*int64`
- [ ] `internal/middleware/daemon_version_gate_test.go`：AC6 全部行 + 限流行为（同一旧版本连打 3 次只产生 1 条日志——用 `slog.New` 包一个 `bytes.Buffer` handler 计数）+ 426 响应头断言
- [ ] `cmd/server/main.go`：`/api/daemon` 组 `DaemonAuth` 之后 `r.Use(appmw.DaemonVersionGate(cfg.MinDaemonVersion, slog.Default()))`；`run()` 在 `config.Load()` 后加启动日志（design §5.4）
- [ ] `internal/handler/daemon.go` `DaemonHeartbeat` ok 分支（149-154）ack 加 `LatestDaemonVersion: h.Cfg.LatestDaemonVersion`（`gone` 分支不加）；`internal/handler/daemon_ws.go` `handleWSHeartbeat` 返回的 ack 同样加
- [ ] `internal/handler/handler.go` `Health`：改结构体 `healthResponse`（design §5.3）；503 分支不动
- [ ] 测试：
  - `internal/handler/handler_test.go`（或新建 `health_test.go`）：AC9 两例（db 通 → 体含 `service:"nontica"` 与 `version`、无 `min_client_version` 键；`h.Cfg.MinClientVersion = "0.1.0"` 时出现该键；db 不通 → 503 原文案）——db 不通用关闭的 pool 或一个会失败的 `Ping` 桩；若 `Handler.Svc.Pool` 无法桩，用 `pgxpool` 指向一个已 `Close` 的池
  - `internal/handler/daemon_test.go` 新增 heartbeat ack 用例（AC8）：`h.Cfg.LatestDaemonVersion = "0.3.0"` → HTTP ack 与 WS `handleWSHeartbeat` 返回值都含 `latest_daemon_version:"0.3.0"`；置空 → 键缺省（`json.Marshal` 后 `!strings.Contains(body, "latest_daemon_version")`）
- 验证：`go test ./internal/config/ ./internal/middleware/`；`DATABASE_URL=… go test -race -count=1 ./internal/handler/ -run 'Health|Heartbeat' -v`；`go vet ./...`

## P4 — daemon 反应

- [ ] `internal/daemon/client.go`：
  - `clientVersion` 常量删除，`applyHeaders` 改 `req.Header.Set("X-Client-Version", version.Version)`
  - 新增 `ErrUpgradeRequired` 哨兵 + `*upgradeRequiredError`（design §6.1：`Version` 取 `X-Nontica-Min-Daemon-Version` 头、`Message` 取 body `error`（解析失败用原文）、`RetryAfter` 取 `Retry-After` 秒数缺省 60s）
  - `doJSON`（所有请求汇合点）在 `resp.StatusCode == 426` 时返回该错误（在通用非 2xx 分支之前）
  - `IsPermanent` 不改（426 自然为 permanent → `postJSONRetry` 不重试）
- [ ] `internal/daemon/wakeup.go:196`：`headers.Set("X-Client-Version", version.Version)`
- [ ] `internal/daemon/daemon.go`：
  - `registerRequest()` 加 `DaemonVersion: version.Version`
  - `registerWithRetry` 按 design §6.2 改（`upgradeLogged` 去重；`sleepWithContext(ctx, up.RetryAfter)`；不返回）
  - `pollLoop` claim 失败分支加 `errors.As(err, &up)`（design §6.3；`Daemon` 加 `upgradeWaitLogged atomic.Bool`）
  - `registerWithRetry` 成功日志 `daemon registered` 加 `"daemon_version", version.String()` 字段（供 deploy.sh 核对）
- [ ] `internal/daemon/wakeup.go`：
  - `runTaskWakeupConnection` dial 失败分支加 426 识别（design §6.4），返回 `*upgradeRequiredError`
  - `taskWakeupLoop` 对 `ErrUpgradeRequired`：打一次 Error（`upgradeLogged` 局部变量）后沿用现有退避 `continue`
  - `handleHeartbeatAck` 末尾调 `d.noteUpgradeAvailable(ack.LatestDaemonVersion)`；新增该方法（design §6.5；`Daemon` 加 `upgradeNoteMu sync.Mutex` + `upgradeNoteKey string`）
- [ ] `internal/daemon/client_test.go`：现有 `TestApplyHeaders`（31-34 行附近）把 `clientVersion` 断言改为 `version.Version`；新增 `TestDoJSON_426`：`httptest` 返回 426 + 头 → `errors.Is(err, ErrUpgradeRequired)`，`*upgradeRequiredError` 字段正确；无 `Retry-After` → 60s；`postJSONRetry` 对 426 只发 1 次请求
- [ ] 新增 `internal/daemon/upgrade_wait_test.go`：AC10——用 `httptest` 假 server 对 `/register` 返回 426，`registerWithRetry` 跑在一个可取消 ctx：断言 (a) 不返回错误（b) 日志 buffer 中 `version rejected` 恰 1 条 (c) 用 `Retry-After: 1` 让等待缩短，1.5s 内收到 ≥2 次 register 请求。`noteUpgradeAvailable` 单测：`self=0.1.0, latest=9.9.9` → 1 条 info；重复 → 仍 1 条；`latest` 变 → 2 条；`Version="dev"` → 0 条（用包级变量赋值 + `t.Cleanup` 还原）
- [ ] `scripts/deploy.sh` `wait_daemon_registered`：匹配到 `daemon registered` 后，若 `$(compute_version) != dev` 且该行不含 `daemon_version=<version>` → `warn`（文案：daemon 已注册但版本不符，可能推错二进制；可用 `ROLLBACK=previous` 回退）
- 验证：`go test -race -count=1 ./internal/daemon/`；`CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/`；`bash -n scripts/deploy.sh && shellcheck scripts/deploy.sh`

## P5 — desktop

- [ ] `desktop/src/shared/version.ts`（design §7.1）+ `version.test.ts`：Parse / Compare 与 Go 同规则 8 组边界（含 `01.2.0` 拒绝、`1.2.3.4` 拒绝、空拒绝）；`clientUpgradeNotice` 四例（AC16）
- [ ] `desktop/electron.vite.config.ts`：`main` / `preload` / `renderer` 三段各加 `define: { __VERSION__: JSON.stringify(process.env.NONTICA_VERSION ?? 'dev') }`
- [ ] `desktop/src/shared/version.ts` 顶部 `declare const __VERSION__: string`；若 `tsconfig` 报重复声明检查 `src/renderer/src/*.d.ts`
- [ ] `desktop/src/main/supervisor-logic.ts` `isNonticaHealth` 改身份法（design §7.2）；`supervisor-logic.test.ts` 新增 2 组用例（AC13），现有 6 组不动
- [ ] `desktop/src/shared/types.ts` `SupervisorStatus` 加 `remoteHealth?: RemoteHealth | null`；导出 `RemoteHealth` 接口
- [ ] `desktop/src/main/supervisor.ts`：remote 分支 `setState('remote')` 后 `void this.fetchRemoteHealth()`；实现（design §7.3：`fetch` + `AbortSignal.timeout(5000)` + Bearer；成功且 `service === 'nontica'` → 存，否则 `null`）；`statusObject()` remote 分支带 `remoteHealth: this.remoteHealth`；`restart()` / `start()` 重进 remote 时清空旧值再拉
- [ ] `desktop/src/renderer/src/App.tsx`：顶栏下方横幅（design §7.4；`useMemo` 依赖 `status`）；样式 token 对齐 `WindowToolbar.tsx` / `Badge` 已用的颜色类，不新造
- [ ] `desktop/scripts/set-version.mjs`、`check-bin-version.mjs`、`restore-package-json.mjs`（design §7.5）；`package.json` `scripts.dist` 改为链式 + 新增 `postdist`；`.gitignore` 加 `/desktop/package.json.bak`
- [ ] `desktop/src/main/supervisor-logic.test.ts` 或新建 `remote-health.test.ts`：`fetchRemoteHealth` 的解析逻辑抽成纯函数 `parseRemoteHealth(body): RemoteHealth | null` 放 `supervisor-logic.ts`，单测：合法体 → 对象；`service` 不符 → null；缺 `version` → null；非对象 → null
- 验证：
  - `pnpm -C desktop typecheck && pnpm -C desktop test`
  - `rg -n 'app\.getVersion' desktop/src`（AC17）
  - AC14：`make build-desktop && cd desktop && NONTICA_VERSION=0.0.0 pnpm dist` → 非零退出、文案列出两边版本、`git diff --quiet desktop/package.json`
  - AC15：`git tag 9.9.9 && make build-desktop && pnpm -C desktop dist` → `desktop/release/nontica-9.9.9.AppImage` 存在、`package.json` 还原、`git tag -d 9.9.9`
  - AC20：`pnpm -C desktop dev`（本机托管，8080 空闲）→ 状态 running（新 health 被识别）；顶栏无横幅

## P6 — 部署文件与文档

- [ ] `deploy/prod/docker-compose.prod.yml` `server.environment` 加四行 `${NONTICA_MIN_DAEMON_VERSION:-}` 等
- [ ] `deploy/prod/.env.example` 加四项（注释：用途、留空 = 关闭、格式 `x.y.z`、**升级顺序「先 daemon 后 server，再拧 min」**）
- [ ] `deploy/prod/README.md`「重复部署」节后加一小节「版本闸门」：四个 env 的含义与操作顺序
- [ ] `README.md`：
  - API 表补 `GET /api/health` 行（响应形状、503 分支、无鉴权、CORS）
  - server env 表加四行
  - `nontica --version` 加入快速开始的 CLI 列表附近
  - 新增「版本与兼容性」小节（design §8 兼容矩阵的精简版 + 上线顺序 + `dev` 语义 + 已知回退「旧 desktop 探新 server 报端口被占用」）
- [ ] `.trellis/spec/backend/deployment-guidelines.md`：删「No `nontica --version` exists …」句改为「`nontica --version` / 注册日志 `daemon_version=` 是换入后核对版本的依据」；deploy-daemon rules 补「版本核对为 warn 不 die」；Change checklist 的 env 条目已覆盖
- [ ] `.trellis/spec/backend/quality-guidelines.md` 新增小节「版本与兼容闸门（since 12-09-release-version-foundation）」：`version.Parse` 严格规则与理由、`dev` 永远放行、daemon 组中间件顺序（Auth → Gate）、心跳 ack 新字段必须 `omitempty`、desktop `isNonticaHealth` 身份法与旧 server 回退
- [ ] `.trellis/spec/backend/index.md` Pre-Development Checklist 加一行：「改 daemon 线协议 / 加 daemon 路由 / 动 `/api/health`？→ 读 Quality §版本与兼容闸门」
- 验证：AC19 的四条 `rg`

## P7 — 全量质量门

- [ ] `go build ./... && go vet ./... && golangci-lint run ./...`
- [ ] `DATABASE_URL=… go test -race -count=1 ./...`；先 `-v -run TestClaimTasksForRuntimes_Concurrent ./internal/service/` 确认 `--- PASS`（spec「Green must mean the DB tests RAN」）
- [ ] `CGO_ENABLED=0 GOOS=darwin go vet ./cmd/nontica/ && CGO_ENABLED=0 GOOS=windows go vet ./cmd/nontica/`
- [ ] `pnpm -C desktop typecheck && pnpm -C desktop test`
- [ ] `bash -n scripts/deploy.sh && shellcheck scripts/deploy.sh && ! rg '\$[A-Za-z_][A-zA-Z0-9_]*[^\x00-\x7F]' scripts/deploy.sh`
- [ ] `git status` 确认 `desktop/package.json` 未被修改、无 `package.json.bak` 残留、无测试用 tag 残留（`git tag`）
- [ ] 逐条对照 AC1–AC20 打勾，结果写入任务 `notes`（或 journal）

## 风险文件与回滚点

| 文件 | 风险 | 回滚方式 |
|---|---|---|
| `Makefile` | `$(shell …)` 写错导致所有 build 目标失败 | 单文件 `git checkout`；P1 验证首条即可暴露 |
| `scripts/deploy.sh` | UTF-8 `$var（` 规则 / `shellcheck` | 单文件回滚；P1 与 P4 各有 gate |
| `pkg/db/migrations/018_*` + `generated` | 迁移不可逆 / sqlc 未重生成 | `make migrate-down`；`git checkout pkg/db/generated && make sqlc` |
| `internal/handler/handler.go` `Health` | 破坏 desktop 旧版 | design §8 已评估为可接受的一次性摩擦；回滚 = 还原该函数 |
| `desktop/src/main/supervisor-logic.ts` | 身份法误判 | 现有 6 组测试是护栏；回滚单文件 |
| `desktop/package.json` scripts | `postdist` 未还原 | AC14 / AC15 都断言 `git diff --quiet`；`.bak` 已 gitignore |

## 派发建议

- P0–P4（Go 侧）一个 worker；P5（desktop）另一个 worker，二者仅通过「内嵌二进制 `--version` 输出格式」耦合（`nontica <v> (commit <c>)`，首行第二段 = 版本）——该契约已由 `version.Line` 定死，P5 的 `check-bin-version.mjs` 只依赖这个格式。
- P6 文档在两侧完成后由主会话直接做（需要通读全部改动）。
- P7 由主会话跑，不派发。

## As-built 验收记录（2026-12-09，主会话 P7）

| AC | 状态 | 证据 |
|---|---|---|
| AC1 | ✓ | `go test ./internal/version/`；`TestParse` 拒绝 `v0.2.0` / `0.2` / `0.2.0-1` / `0.2.0+b` / `dev` / 空 / `01.2.0`；`Compare("0.2.0","0.10.0")<0` |
| AC2 | ✓ | `./bin/nontica --version` → `nontica dev (commit 6a738dc)`；`nontica version` 同输出 |
| AC3 | ✓ | 干净 worktree（`git add -A` 快照提交）6 场景：无 tag→dev；tag→9.9.9；tag 上改已跟踪文件→dev；还原→9.9.9；距 tag 1 commit→dev；tag 跟移→9.9.10 |
| AC4 | ✓ | `env -u DATABASE_URL ./bin/nontica-server --version` → 版本行，exit=0 |
| AC5–AC10 | ✓ | 见 Go worker 报告：`TestLoad_VersionEnv` / `TestDaemonVersionGate_*` / `TestDaemonRegisterStoresDaemonVersion`（DB PASS 非 SKIP）/ `TestHeartbeatAckLatestDaemonVersion` / `TestHealth_*` / `TestRegisterWithRetry_WaitsOn426` + `TestNoteUpgradeAvailable` |
| AC11 | ✓ | `go test -race ./...` 11 包 ok、0 FAIL；golangci-lint 本任务文件 0 issue（剩余 12 个 govet shadow 全在其他任务的 `extension_assets*` / `assets_issue_tools_node_test` / `issue_test`，stash 对比确认） |
| AC12 | ✓ | `make migrate-down && make migrate` 可逆；generated 已重生成 |
| AC13 | ✓ | vitest 726 passed；现有 6 组 `isNonticaHealth` 断言未改 + 新增 2 组 |
| AC14 | ✓ | 新二进制就位后复跑：`nontica-server --version = dev，package.json = 0.0.0` → exit 1，`package.json` 已还原，无 `.bak` |
| AC15 | ◐ | 注入链全程验证（`make build-desktop VERSION=9.9.9` → `set-version` 写 9.9.9 → `check-bin-version` 相等放行 → renderer bundle 含 `"9.9.9"` → 还原）；**electron-builder 阶段在本机（macOS）不可跑**：`electron-builder.yml` 只列了 linux-x64 校验和（README「只保证 Linux AppImage」），属项目既有支持范围，非本任务。产物名断言待 Linux |
| AC16 | ✓ | `version.test.ts` 四例 |
| AC17 | ✓ | `rg 'app\.getVersion' desktop/src` 零命中 |
| AC18 | ✓ | `bash -n` + shellcheck + UTF-8 扫描；`rg ldflags` 8 处均含 `internal/version` |
| AC19 | ✓ | 四处 `NONTICA_MIN_DAEMON_VERSION`；README API 表 `/api/health` 行；旧痛点句已删 |
| AC20 | ✓ | 隔离 HOME + 真实二进制 + 真实 Postgres：状态 `running`、`serverOwned=true`、无 `port-in-use`、health 体恰为 `{status,service,version}`、runtime `online` 且 `daemon_version=dev`、`cli_version` 为 pi 版本 |

**design 偏差（均已回写 design.md）**：① pnpm 失败不跑 `postdist` → `dist.mjs` 编排器兜底还原；② `IsPermanent` 对 `*upgradeRequiredError` 需显式判 true（否则 `postJSONRetry` 快速重试 3 次）；③ 闸门对 `min` 构造时解析一次，不可解析 fail-open；④ `taskWakeupLoop` 426 等待取 `max(RetryAfter, 退避)`。

**顺手修复**：`desktop/src/main/supervisor.integration.test.ts` 的 `thisDaemonOnline` 仍打 `/api/runtimes`（11-29 起是 404）→ 改走 workspace 作用域路由。该套件其余失败是预存的脚手架竞态（见 frontend quality-guidelines「Known stale」）。

**环境限制记录**：`git describe --dirty` 不看未跟踪文件 → 打 tag 前 `git status` 必须全空（已写 README）。
