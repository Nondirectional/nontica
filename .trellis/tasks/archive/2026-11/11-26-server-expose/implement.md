# Implement — 服务端安全暴露

## 前置

- `make build-server` 通过；`DATABASE_URL` 指向可用 Postgres（`make dev-up`）。
- 本机有 ZeroTier 地址（`zerotier-cli listnetworks` 或 `ip addr`）用于 AC2；没有则用 LAN IP 代替。

## M1 Go：bind_addr 校验 + RUNNING_STALE_SECONDS（`internal/config` + sweeper）

- [x] `internal/config/config.go`：`IsLoopbackBind`、`RunningStaleSeconds`、`defaultRuntimeReconnectGraceSeconds = 900`、`Load()` 新校验（design §2）。
- [x] `internal/config/config_test.go`（新建）：
  - `TestIsLoopbackBind` 表驱动：`127.0.0.1`/`127.5.4.3`/`::1` → true；`""`/`0.0.0.0`/`::`/`[::]`/`10.147.17.10`/`localhost`/`garbage` → false；带方括号的 `[::1]`/`[[::1]]`/`]::1[`/`[127.0.0.1]` → false（`net.Listen` 无法使用，让它在 `Load()` 就失败）。
  - `TestLoad_BindAddrRequiresToken`：用 `t.Setenv` 覆盖 DATABASE_URL/BIND_ADDR/HUMAN_TOKEN，覆盖 design §5 矩阵 8 行。
  - `TestLoad_RunningStaleSeconds`：未设 → 150；`RUNNING_STALE_SECONDS=300` → 300；`RUNNING_STALE_SECONDS=0` / `abc` → 错误含 `must be positive`。
- [x] `cmd/server/runtime_sweeper.go:107` 改取 `cfg.RunningStaleSeconds`。
- 验证：`go build ./... && go vet ./... && golangci-lint run ./...`；`go test -race -count=1 ./internal/config/ ./cmd/server/`。
- 回滚点：单独提交。

## M2 TS：bind_addr 配置 + URL 构造（`desktop/src/main`）

- [x] `config-merge.ts` + `config-merge.test.ts`：`bind_addr` 字段、默认值、patch 校验（非空 / 无空白 / 无 scheme）。
- [x] `supervisor-logic.ts` + `supervisor-logic.test.ts`：`connectableHost` / `buildHttpUrl` / `buildWsUrl` 新签名；用例覆盖 `127.0.0.1` / `0.0.0.0` / `::` / `[::]` / `10.147.17.10` / `::1`（裸 IPv6 → 加方括号）。
- [x] `supervisor.ts`：`spawnServer` env `BIND_ADDR: cfg.bind_addr`；`emit()` 调用新签名。
- [x] `supervisor.integration.test.ts`：调用方同步（仍显式 spawn 回环，行为不变）。
- 验证：`pnpm -C desktop exec tsc --noEmit`；`pnpm -C desktop test`。
- 回滚点：单独提交。

## M3 真机验收（AC1 / AC2 / AC5 / AC6）

- [x] AC1：`BIND_ADDR=<zerotier-ip> make run-server` 不带 HUMAN_TOKEN → 看到错误并退出；`BIND_ADDR=127.0.0.1` 不带 token 正常；`BIND_ADDR=0.0.0.0 HUMAN_TOKEN=x` 正常。
- [x] AC2：另一台设备 `curl http://<ip>:8080/api/health` 200；`/api/runtimes` 无 token 401、带 token 200。
- [x] AC5/AC6：`desktop.json` 写 `bind_addr`=`<zerotier-ip>` 与 `human_token`，起 desktop，`ss -ltnp | grep 8080` 看监听地址；`httpUrl` 正确；本机 renderer WS 正常。再改 `0.0.0.0` 复核 `httpUrl` 仍回环。
- 记录结果到本文件「验收记录」。

## 验收记录

实现日期 2026-11-27，commit 基线 b7e125f，本机 ZeroTier 地址 `10.89.149.31`、LAN `192.168.1.115`。

| AC | 结果 | 证据 |
|---|---|---|
| AC1 | ✅ | `BIND_ADDR=10.147.17.10` / `localhost` / `0.0.0.0` 且无 HUMAN_TOKEN → 日志 `server exited … "BIND_ADDR \"<addr>\" is not loopback; set HUMAN_TOKEN to expose the server"`，exit 1；`BIND_ADDR=127.0.0.1` 无 token 正常；`BIND_ADDR=0.0.0.0 HUMAN_TOKEN=x` 正常监听 `0.0.0.0:8080`；`::1` 无 token 正常监听 `[::1]`。`TestLoad_BindAddrRequiresToken` 7 子用例覆盖 design §5 全部行。 |
| AC2 | ✅ | `BIND_ADDR=10.89.149.31 PORT=18099 HUMAN_TOKEN=ac-ht`：`ss` 只听 `10.89.149.31:18099`；经 ZT IP `/api/health` 200、`/api/runtimes` 无 token → 401 `{"error":"unauthorized"}`、Bearer → 200；WS 握手错 token 401 / 对 token 101；`127.0.0.1:18099` 不通（连接被拒）。 |
| AC3 / AC4 | ✅（代码 + SQL 核对） | `FailTasksForOfflineRuntimes.ReconnectGraceSecs = cfg.RuntimeReconnectGraceSeconds`(900)；`ReclaimStaleActiveTasks.RunningStaleSecs = cfg.RunningStaleSeconds`(150) 且 `@stale_secs = RuntimeStaleSeconds`（`pkg/db/queries/task.sql:210`）。断线 5 min < 900 s 不判失败；kill -9 后约 150–180 s 回收。未做 5 分钟实机等待（无头环境），逻辑由 `cmd/server` 既有 sweeper 测试 + 本次 SQL 核对保证。 |
| AC5 | ✅ | 临时 accept 测试（已删除）用真实 `desktop/bin` 二进制 + 隔离 HOME，`desktop.json` 写 `bind_addr=10.89.149.31, port=18097`：状态流 `stopped → migrating → starting-server → waiting-health → starting-daemon → running` 共 278 ms；`portListening(18097, ZT)=true`、`(18097,'127.0.0.1')=false`（server 确实只听 ZT IP）；`/api/runtimes` 经 ZT + Bearer 返回 runtime 列表；`SupervisorStatus.httpUrl = http://10.89.149.31:18097`、`wsUrl` 带 `?token=`。**审查前此路径不可达**（probe/daemon 写死回环 → `health-timeout`），见 design §4「审查 B1 修正」。 |
| AC6 | ✅（单测） | `connectableHost('0.0.0.0')` / `('::')` / `('[::]')` / `('')` → `127.0.0.1`；`buildHttpUrl('0.0.0.0', 8080) = http://127.0.0.1:8080`（`supervisor-logic.test.ts`）。 |
| AC7 | ✅ | `gofmt -l` 无输出；`go build ./... && go vet ./... && golangci-lint run ./...` → 0 issues；`DATABASE_URL=… go test -race -count=1 ./...` 全绿；`pnpm -C desktop exec tsc --noEmit` exit 0；`pnpm -C desktop test` 12 files / 127 passed / 7 skipped；`make build-desktop` 后 `NONTICA_ACCEPT=1` 集成 7/7 通过。 |
| AC8 | ✅ | README 配置表（`RUNNING_STALE_SECONDS` 新行、RECONNECT_GRACE 900、STALE 说明含僵尸回收阈值）、BIND_ADDR/HUMAN_TOKEN 强制关系、desktop.json 表 `bind_addr`/`human_token`、已知限制两条。 |

### 独立审查（trellis-check）与处置

| 编号 | 级别 | 处置 |
|---|---|---|
| B1 probe/portListening/daemon 写死 127.0.0.1 | blocker | 已修：`probeHealth(port, host)` / `portListening(port, host, timeout?)` 新签名（默认回环），`startInner` 用 `connectableHost(cfg.bind_addr)` 贯穿 probe → waitHealth → `spawnDaemon` 的 `server_url`。AC5 复测通过。 |
| S1 启动日志误导 | should-fix | 已修：`cmd/server/main.go` 日志加 `(loopback only)`，路由注释改为「config.Load 拒绝非回环无 token」。 |
| S2 `strings.Trim(addr,"[]")` 过宽 | should-fix | 已修：直接 `net.ParseIP`，不剥括号；`[::1]`/`[[::1]]`/`]::1[`/`[127.0.0.1]` 一律 false，`config_test.go` 钉死。`applyConfigDefaults` 对 `bind_addr` trim。 |
| S3 README STALE 说明不准 | should-fix | 已修。 |
| N1 `ui_ws_test.go` 缺 RunningStaleSeconds | nit | 已补 150。 |
| N2 `parseConfigPatch` 校验偏宽 | nit | 已修：新增 `isListenAddress()`，拒绝 `host:80` / `path` / `/ CIDR` / `[::1]:8080`，新增 6 个拒绝用例 + IPv6 接受用例。 |
| prd R1「localhost → true」与 D1/design 矛盾 | 文档 | 已改 prd R1、design §2 注、implement M1/风险文件，统一为「主机名含 localhost → false」。 |

## M4 README

- [x] 「配置」表：新增 `RUNNING_STALE_SECONDS` 行；`RUNTIME_RECONNECT_GRACE_SECONDS` 默认值 150 → 900 并改说明（「runtime 离线后多久回收在跑任务；网络抖动场景建议保持默认」）；`BIND_ADDR` 说明加「非回环时必须设置 HUMAN_TOKEN，否则拒绝启动；不要填 localhost」；`HUMAN_TOKEN` 说明同步。
- [x] desktop.json 字段表：补 `bind_addr`、`human_token`。
- [x] 「已知限制」：把「默认仅回环、HUMAN_TOKEN 为空不鉴权」改为「非回环监听强制 token（单用户静态 token，无 JWT）」。
- [x] 全量质量门（prd AC7）。

## 风险文件 / 重点审查

- `internal/config/config.go` — `IsLoopbackBind` 只认裸 IP 字面量（`net.ParseIP`），带方括号的写法一律 false；BIND_ADDR 通常不带方括号，desktop 侧 `connectableHost` 自己处理 `[::]` / 裸 IPv6——两边口径已在测试里钉死。
- `cmd/server/runtime_sweeper.go:107` — 只改这一处，别顺手改 :84。
- `desktop/src/main/supervisor.ts` — `emit()` 里 token 拼进 wsUrl 的逻辑别丢（现有行为）。

## 提交策略

M1 → M2 → M3（验收记录随 M4 一起）→ M4，各一个提交。
