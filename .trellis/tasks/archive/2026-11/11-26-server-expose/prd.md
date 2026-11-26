# 服务端安全暴露：bind_addr 可配 + 非回环强制 human token + 断线宽限解耦

父任务：`.trellis/tasks/11-26-remote-control/`（D1–D5 见其 prd）。无前置；是 B（desktop 远程客户端）的前置。

## Goal

让目标机上的 nontica-server 能安全地被另一台 ZeroTier 设备访问：监听地址可配（默认仍只听回环）、一旦监听非回环地址就必须显式配置 human token（否则拒绝启动）、断线宽限独立可调；desktop 托管时通过设置页即可完成这套配置。

## Background（已核实，commit b7e125f）

- `internal/config/config.go:27-30`：`defaultBindAddr = "127.0.0.1"`、`defaultPort = 8080`、`defaultRuntimeStaleSeconds = 150`、`defaultRuntimeReconnectGraceSeconds = 150`；`Load()` 只校验 DATABASE_URL 非空。
- `internal/middleware/human_auth.go:13-31` `HumanAuth(token string)`：token 为空直接放行（dev 便利），非空校验 Bearer / `?token=`。
- `internal/middleware/human_auth_ws.go`：`HumanAuthWS(token)` 同样空 token 放行，另接受 `?token=`。
- `cmd/server/main.go`：路由按 token 配置挂 HumanAuth / HumanAuthWS；`/api/health` 无鉴权（健康检查用）。
- `desktop/src/main/supervisor.ts:326` 写死 `BIND_ADDR: '127.0.0.1'`（spawn server 时的 env）。
- `cmd/server/runtime_sweeper.go:84`（`FailTasksForOfflineRuntimes.ReconnectGraceSecs`）与 `:107`（`ReclaimStaleActiveTasks.RunningStaleSecs`）**同取** `cfg.RuntimeReconnectGraceSeconds`：当前一个 150s 同时决定「runtime 掉线后多久判任务失败」与「运行中任务多久没心跳判僵尸」。前者应该宽（网络抖动别误杀），后者应该紧（daemon 真死了要尽快回收）——两个语义相反的参数被绑成了一个。
- README「配置」表：`:92` BIND_ADDR、`:95` HUMAN_TOKEN、`:96` RUNTIME_STALE_SECONDS、`:97` RUNTIME_RECONNECT_GRACE_SECONDS；`:68` 说明 HUMAN_TOKEN 空时不鉴权。

## Decisions

| # | 决策 | 来源 |
|---|---|---|
| D1 | BIND_ADDR 非回环（含 `0.0.0.0`、`::`、具体 LAN/ZeroTier IP、主机名）且 HUMAN_TOKEN 为空 → `Load()` 返回错误，server 拒绝启动。默认行为（回环 + 空 token）不变 | 父任务 D3 |
| D2 | 不对 DAEMON_TOKEN 做同样强制：`DaemonAuth` 本身 fail-closed（空 token 全拒），且同机 daemon 走回环 | 父任务 D4 |
| D3 | 断线宽限解耦：新增 `RUNNING_STALE_SECONDS`（运行中任务无心跳多久判僵尸，默认 150s，即现状值）；`RUNTIME_RECONNECT_GRACE_SECONDS` 默认从 150s 提到 **900s**（与父任务 AC4「断 5 分钟恢复不误判」留余量）。`RUNTIME_STALE_SECONDS` 保持 150s（只决定 runtime 翻 offline 的时机，影响 UI 真实性不影响任务） | 父任务 AC4 |
| D4 | desktop：`DesktopConfig` 加 `bind_addr`（默认 `127.0.0.1`）与 `human_token` 复用；`spawnServer` 传 `BIND_ADDR`；`buildWsUrl/buildHttpUrl` 在 bind_addr 是**可连接**地址（非 `0.0.0.0`/`::`）时用它，否则仍回环 | 正确性 |
| D5 | 设置页由 B 承载；本任务只保证配置字段与 env 传递正确、`desktop.json` 可手编生效 | 控制范围 |

## Requirements

### R1 监听地址与 token 强制（Go）

- `internal/config/config.go`：新增导出 `func IsLoopbackBind(addr string) bool`——`net.ParseIP` 成功且 `IsLoopback()` → true（`127.0.0.1`、`127.5.4.3`、`::1`）；`""`/`0.0.0.0`/`::`/非回环 IP/解析失败 → false。**主机名（含 `localhost`、`*.localhost`）→ false**：`net.Listen` 对 `localhost` 的解析取决于 `/etc/hosts`，可能落到非回环地址，保守起见要求 token（见 D1、design §2 注与 §5 矩阵）。
- `Load()`：在 DATABASE_URL 校验后新增 `if !IsLoopbackBind(cfg.BindAddr) && cfg.HumanToken == "" { return Config{}, fmt.Errorf("BIND_ADDR %q is not loopback; set HUMAN_TOKEN to expose the server", cfg.BindAddr) }`。
- 括号形式：BIND_ADDR 是不带方括号的 IP 字面量（Go `net.Listen` 对 `[::1]:8080` 这种写法会报 `missing port`）。`IsLoopbackBind` 直接 `net.ParseIP`，不剥括号：`[::1]`、`[[::1]]`、`]::1[`、`[127.0.0.1]` 一律 false——让错误配置在 `Load()` 就被拒，而不是等到 `Listen` 才失败。
- 错误文案用英文 key（与现有 `"DATABASE_URL is required"` 风格一致）；README 配置表加一句中文说明。

### R2 断线宽限解耦（Go）

- `Config` 新增 `RunningStaleSeconds float64`，env `RUNNING_STALE_SECONDS`，默认 150。
- `cmd/server/runtime_sweeper.go:107` `RunningStaleSecs` 改取 `cfg.RunningStaleSeconds`。
- `defaultRuntimeReconnectGraceSeconds` 改为 900。
- README `:96-97` 表格补一行 `RUNNING_STALE_SECONDS`，并更新 RECONNECT_GRACE 的默认值与说明。

### R3 desktop 配置传递（TS）

- `desktop/src/main/config-merge.ts`：`DesktopConfig`/`PublicDesktopConfig`/`DesktopConfigPatch` 加 `bind_addr: string`，默认 `'127.0.0.1'`；`parseConfigPatch` 校验非空字符串且不含空白（允许 hostname / IPv4 / `[::]` 形式）。
- `desktop/src/main/supervisor.ts:326`：`BIND_ADDR: cfg.bind_addr`。
- `desktop/src/main/supervisor-logic.ts:188-197`：`buildWsUrl(bindAddr, port, token)` / `buildHttpUrl(bindAddr, port)`，`bindAddr` 为 `0.0.0.0`/`::`/`[::]`/`''` 时用 `127.0.0.1`，否则用 `bindAddr`（IPv6 字面量加方括号）。
- 两者被 `supervisor.ts` 的 `emit()` 与 integration test 调用——调用方同步改。
- README desktop.json 字段表（:145-154）加 `bind_addr`、`human_token` 行。

### R4 测试

- Go：`internal/config/config_test.go`（新建）覆盖 `IsLoopbackBind` 表驱动 + `Load()` 四象限（回环/非回环 × token 空/非空）+ `RUNNING_STALE_SECONDS` 解析与非法值报错。
- TS：`config-merge.test.ts` 补 bind_addr 默认值/patch 校验；`supervisor-logic.test.ts` 补 `buildWsUrl/buildHttpUrl` 对 `127.0.0.1`/`0.0.0.0`/`10.147.17.10`/`::1`/`[::]` 的输出。
- `NONTICA_ACCEPT=1` 集成测试：spawn 仍传 `BIND_ADDR: '127.0.0.1'`（显式回环，行为不变），应继续全绿。

## Acceptance Criteria

- [ ] AC1 `BIND_ADDR=10.147.17.10` 且 HUMAN_TOKEN 为空 → server 启动即报 `BIND_ADDR "10.147.17.10" is not loopback; set HUMAN_TOKEN to expose the server` 并退出；`BIND_ADDR=127.0.0.1` 不带 token 照常启动；`BIND_ADDR=0.0.0.0 HUMAN_TOKEN=x` 正常启动。
- [ ] AC2 非回环 + token：另一台 ZeroTier 设备 `curl http://<ip>:8080/api/health` 返回 200；`curl /api/runtimes` 无 token → 401；带 `Authorization: Bearer <token>` → 200。
- [ ] AC3 ZeroTier 断 5 分钟后恢复，daemon 重连并心跳：之前 running 的任务**不**被 `FailTasksForOfflineRuntimes` 判失败（RECONNECT_GRACE 900s），runtime 在 UI 上先 offline 后 online（STALE 150s）。
- [ ] AC4 daemon 被 `kill -9`（不再心跳）：任务在 ~150s（RUNNING_STALE）内被 `ReclaimStaleActiveTasks` 回收 → `failed`，不会等 900s。
- [ ] AC5 desktop：`desktop.json` 写 `"bind_addr": "<zerotier-ip>", "human_token": "…"` → 托管 server 以该地址监听（`ss -ltnp` 可见），`SupervisorStatus.httpUrl` 为 `http://<zerotier-ip>:8080`，本机 renderer 可正常连 WS（`bind_addr` 可连接时 renderer 走该地址）。
- [ ] AC6 desktop：`bind_addr` 为 `0.0.0.0` → server 监听 `0.0.0.0`，但 `httpUrl` 仍为 `http://127.0.0.1:8080`（renderer 可连）。
- [ ] AC7 质量门：`go build ./... && go vet ./... && golangci-lint run ./...` 0 issues；`DATABASE_URL=… go test -race -count=1 ./...` 全绿；`pnpm -C desktop exec tsc --noEmit` 0 错误、`pnpm -C desktop test` 全绿；`NONTICA_ACCEPT=1` 集成 7 例全过。
- [ ] AC8 README：配置表新增 RUNNING_STALE_SECONDS、RECONNECT_GRACE 默认值更新、BIND_ADDR/HUMAN_TOKEN 的强制关系说明；desktop.json 表补 bind_addr/human_token；「已知限制」里「默认仅回环、HUMAN_TOKEN 为空不鉴权」的表述更新为「非回环强制 token」。

## Out of Scope

- TLS（ZeroTier 自带加密）。
- 多用户 / JWT。
- 设置页 UI（由 B 的 R5 承载；本任务的 D4 只到配置字段与 env 传递）。
- daemon 侧重连参数（daemon 自己的 WS 重连/心跳参数不在本任务）。

## Open Questions

- 无。
